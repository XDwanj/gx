package query

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gobwas/glob"
)

const maxBraceExpansions = 64

type compiledGlob struct {
	raw     string
	matcher glob.Glob
}

type nameMatcher struct {
	matchers        []glob.Glob
	prefilterGroups [][][]byte
}

func compileNameMatcher(pattern string) (*nameMatcher, error) {
	patterns, err := expandNamePatterns(pattern)
	if err != nil {
		return nil, err
	}
	matchers := make([]glob.Glob, 0, len(patterns))
	for _, item := range patterns {
		matcher, compileErr := glob.Compile(item)
		if compileErr != nil {
			return nil, compileErr
		}
		matchers = append(matchers, matcher)
	}
	return &nameMatcher{
		matchers:        matchers,
		prefilterGroups: buildPrefilterGroups(patterns),
	}, nil
}

func (matcher *nameMatcher) Match(text string) bool {
	if matcher == nil {
		return true
	}
	for _, item := range matcher.matchers {
		if item.Match(text) {
			return true
		}
	}
	return false
}

// matchesSource 在 Tree-sitter 解析前用字面量子串快速过滤无关文件。
// 任意备选模式缺少可用字面量时 prefilterGroups 为空，直接放行以保证零漏检。
func (matcher *nameMatcher) matchesSource(source []byte) bool {
	if matcher == nil || len(matcher.prefilterGroups) == 0 {
		return true
	}
	for _, chunks := range matcher.prefilterGroups {
		allPresent := true
		for _, chunk := range chunks {
			if !bytes.Contains(source, chunk) {
				allPresent = false
				break
			}
		}
		if allPresent {
			return true
		}
	}
	return false
}

func buildPrefilterGroups(patterns []string) [][][]byte {
	expanded := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		alts, ok := expandBraceAlternatives(pattern, maxBraceExpansions)
		if !ok {
			return nil
		}
		expanded = append(expanded, alts...)
		if len(expanded) > maxBraceExpansions {
			return nil
		}
	}

	groups := make([][][]byte, 0, len(expanded))
	for _, item := range expanded {
		chunks := extractLiteralChunks(item)
		if len(chunks) == 0 {
			return nil
		}
		groups = append(groups, chunks)
	}
	return groups
}

func expandBraceAlternatives(pattern string, limit int) ([]string, bool) {
	openIdx := strings.IndexByte(pattern, '{')
	if openIdx < 0 {
		return []string{pattern}, true
	}

	depth := 0
	closeIdx := -1
	for i := openIdx; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				closeIdx = i
			}
		}
		if closeIdx >= 0 {
			break
		}
	}
	if closeIdx < 0 {
		return nil, false
	}

	prefix := pattern[:openIdx]
	body := pattern[openIdx+1 : closeIdx]
	suffix := pattern[closeIdx+1:]

	parts := splitTopLevelCommas(body)
	results := make([]string, 0, len(parts))
	for _, part := range parts {
		sub, ok := expandBraceAlternatives(prefix+part+suffix, limit-len(results))
		if !ok {
			return nil, false
		}
		results = append(results, sub...)
		if len(results) > limit {
			return nil, false
		}
	}
	return results, true
}

func splitTopLevelCommas(body string) []string {
	parts := make([]string, 0)
	depth := 0
	start := 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, body[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, body[start:])
	return parts
}

func extractLiteralChunks(pattern string) [][]byte {
	var chunks [][]byte
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			chunks = append(chunks, []byte(current.String()))
			current.Reset()
		}
	}

	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		switch ch {
		case '*', '?', '{', '}':
			flush()
		case '\\':
			flush()
			if i+1 < len(pattern) {
				i++
			}
		case '[':
			flush()
			end := i + 1
			if end < len(pattern) && (pattern[end] == '!' || pattern[end] == '^') {
				end++
			}
			if end < len(pattern) && pattern[end] == ']' {
				end++
			}
			for end < len(pattern) && pattern[end] != ']' {
				if pattern[end] == '\\' && end+1 < len(pattern) {
					end += 2
					continue
				}
				end++
			}
			if end >= len(pattern) {
				return chunks
			}
			i = end
		default:
			current.WriteByte(ch)
		}
	}
	flush()
	return chunks
}

func displayPath(path string) string {
	return strings.ReplaceAll(path, "\\", "/")
}

func displayScopePath(path string) string {
	if path == "" {
		return "."
	}
	return displayPath(path)
}

func normalizeRelativePath(path string, root string) string {
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(root, path)
		if err == nil {
			return filepath.Clean(rel)
		}
	}
	return filepath.Clean(path)
}

func compilePathGlob(pattern string) (glob.Glob, error) {
	return glob.Compile(displayPath(filepath.Clean(pattern)), '/')
}

func compilePathGlobs(patterns []string, root string) ([]compiledGlob, error) {
	compiled := make([]compiledGlob, 0, len(patterns))
	for _, pattern := range patterns {
		normalized := normalizeGlobPattern(pattern, root)
		if normalized == "" {
			return nil, fmt.Errorf("gx: empty path glob")
		}
		matcher, err := compilePathGlob(normalized)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, compiledGlob{
			raw:     normalized,
			matcher: matcher,
		})
	}
	return compiled, nil
}

func anyPathGlobMatches(matchers []compiledGlob, path string) bool {
	if len(matchers) == 0 {
		return false
	}
	display := displayPath(path)
	for _, matcher := range matchers {
		if matcher.matcher.Match(display) {
			return true
		}
	}
	return false
}

func hasGlobMeta(path string) bool {
	return strings.ContainsAny(path, "*?[{")
}

func normalizeGlobPattern(pattern string, root string) string {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return ""
	}
	return displayPath(normalizeRelativePath(trimmed, root))
}

func expandNamePatterns(pattern string) ([]string, error) {
	parts := strings.Split(pattern, "|")
	if len(parts) == 1 {
		return parts, nil
	}

	patterns := make([]string, 0, len(parts))
	for _, item := range parts {
		candidate := strings.TrimSpace(item)
		if candidate == "" {
			return nil, fmt.Errorf("gx: invalid name pattern %q: empty alternative", pattern)
		}
		patterns = append(patterns, candidate)
	}
	return patterns, nil
}
