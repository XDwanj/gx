package query

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/XDwanj/gx/internal/index"
	"github.com/XDwanj/gx/internal/output"
)

func (service *Service) Definition(idx *index.Index, intent Intent, scope Scope, page Page, maxLines int) error {
	if err := validateDecideIntent(intent); err != nil {
		return err
	}
	resolvedIdx, filter, err := service.resolveQueryContext(idx, scope)
	if err != nil {
		return err
	}

	matches, err := findDefinitionMatches(resolvedIdx, intent)
	if err != nil {
		return err
	}

	if filter != nil {
		filtered := make([]definitionMatch, 0)
		for _, match := range matches {
			if filter.contains(match.path) {
				filtered = append(filtered, match)
			}
		}
		matches = filtered
	}

	if len(matches) == 0 {
		return service.writeEmptyDefinition(page)
	}

	sortDefinitionMatches(matches)
	if intent.DefinedIn != "" {
		target, targetErr := service.resolveTarget(resolvedIdx, intent)
		if targetErr != nil {
			return targetErr
		}
		siblings, sibErr := service.collectSiblings(resolvedIdx, intent)
		if sibErr != nil {
			return sibErr
		}
		matches, err = service.filterDefsWithDecide(resolvedIdx, intent.Name, target, siblings, matches)
		if err != nil {
			return err
		}
		if len(matches) == 0 {
			return service.writeEmptyDefinition(page)
		}
	}
	matches, info := paginateRows(matches, page)

	results := make([]DefinitionResult, 0, len(matches))
	for _, match := range matches {
		body, startLine, ok := readBody(resolvedIdx.Root, match.path, match.symbol)
		if !ok {
			body = ""
			startLine = 0
		}
		lineCount := 0
		if body != "" {
			lineCount = strings.Count(body, "\n") + 1
		}
		shownLines := lineCount
		result := DefinitionResult{
			File: displayPath(match.path),
			Line: startLine,
			Body: body,
		}
		if lineCount > maxLines && maxLines > 0 {
			lines := strings.Split(body, "\n")
			result.Truncated = true
			result.Lines = lineCount
			result.Body = strings.Join(lines[:maxLines], "\n")
			shownLines = maxLines
		}
		if startLine > 0 && shownLines > 0 {
			result.EndLine = startLine + shownLines - 1
		}
		results = append(results, result)
	}

	service.writePageHint(info)
	if service.json {
		return output.PrintJSON(service.stdout, resultEnvelope{Rows: results, Page: resultPageFor(info)})
	}
	if len(results) == 0 {
		return nil
	}
	_, err = fmt.Fprint(service.stdout, formatDefinitionBlocks(results))
	return err
}

func (service *Service) writeEmptyDefinition(page Page) error {
	if service.json {
		return service.writeEmptyPage(page)
	}
	_, _ = fmt.Fprintln(service.stderr, "gx: no matches")
	return nil
}

// formatDefinitionBlocks 将定义结果渲染为带真实文件行号的多行代码块，
// 方便人类与 AI Agent 直接阅读和定位行号。
func formatDefinitionBlocks(results []DefinitionResult) string {
	var builder strings.Builder
	for idx, result := range results {
		if idx > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(formatDefinitionHeader(result))
		builder.WriteByte('\n')
		if result.Body == "" {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(result.Body, "\r\n", "\n"), "\n")
		if result.Line <= 0 {
			for _, line := range lines {
				builder.WriteString(line)
				builder.WriteByte('\n')
			}
			continue
		}
		endLine := result.Line + len(lines) - 1
		width := len(strconv.Itoa(endLine))
		for offset, line := range lines {
			fmt.Fprintf(&builder, "%*d | %s\n", width, result.Line+offset, line)
		}
	}
	return builder.String()
}

func formatDefinitionHeader(result DefinitionResult) string {
	var header string
	switch {
	case result.Line <= 0:
		header = result.File
	case result.EndLine > result.Line:
		header = fmt.Sprintf("%s:%d-%d", result.File, result.Line, result.EndLine)
	default:
		header = fmt.Sprintf("%s:%d", result.File, result.Line)
	}
	if result.Truncated {
		return fmt.Sprintf("%s (truncated, %d lines total)", header, result.Lines)
	}
	return header
}

func findDefinitionMatches(idx *index.Index, intent Intent) ([]definitionMatch, error) {
	matcher, err := compileNameMatcher(intent.Name)
	if err != nil {
		return nil, err
	}
	matches := make([]definitionMatch, 0)
	for path, data := range idx.Entries {
		for _, symbol := range data.Symbols {
			if !matcher.Match(symbol.Name) {
				continue
			}
			if intent.Kind != nil && symbol.Kind != *intent.Kind {
				continue
			}
			matches = append(matches, definitionMatch{path: path, symbol: symbol})
		}
	}
	return matches, nil
}

func sortDefinitionMatches(matches []definitionMatch) {
	sort.Slice(matches, func(left int, right int) bool {
		leftPriority := definitionSymbolPriority(matches[left].symbol.Kind)
		rightPriority := definitionSymbolPriority(matches[right].symbol.Kind)
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		if matches[left].path == matches[right].path {
			if matches[left].symbol.Line == matches[right].symbol.Line {
				return matches[left].symbol.Name < matches[right].symbol.Name
			}
			return matches[left].symbol.Line < matches[right].symbol.Line
		}
		return matches[left].path < matches[right].path
	})
}

func definitionSymbolPriority(kind index.SymbolKind) int {
	switch kind {
	case index.SymbolKindStruct,
		index.SymbolKindEnum,
		index.SymbolKindInterface,
		index.SymbolKindClass,
		index.SymbolKindModule,
		index.SymbolKindType,
		index.SymbolKindConst:
		return definitionPriorityTypes
	case index.SymbolKindFunc:
		return definitionPriorityCallables
	default:
		return definitionPriorityFallback
	}
}
