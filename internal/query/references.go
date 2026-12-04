package query

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/XDwanj/gx/internal/index"
	"github.com/XDwanj/gx/internal/language"
)

type referenceTarget struct {
	path string
	data index.FileData
}

func (service *Service) References(idx *index.Index, intent Intent, scope Scope, page Page, unique bool) error {
	if err := validateDecideIntent(intent); err != nil {
		return err
	}
	matcher, err := compileNameMatcher(intent.Name)
	if err != nil {
		return err
	}
	resolvedIdx, filter, err := service.resolveQueryContext(idx, scope)
	if err != nil {
		return err
	}

	targets := make([]referenceTarget, 0, len(resolvedIdx.Entries))
	for path, data := range resolvedIdx.Entries {
		if filter != nil && !filter.contains(path) {
			continue
		}
		targets = append(targets, referenceTarget{path: path, data: data})
	}
	if len(targets) == 0 {
		return service.writeEmptyPage(page)
	}

	rows, err := scanReferencesParallel(resolvedIdx.Root, targets, matcher)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return service.writeEmptyPage(page)
	}

	sort.Slice(rows, func(left int, right int) bool {
		if rows[left].File == rows[right].File {
			return rows[left].Line < rows[right].Line
		}
		return rows[left].File < rows[right].File
	})

	deduped := make([]ReferenceRow, 0, len(rows))
	for _, row := range rows {
		if len(deduped) > 0 {
			last := deduped[len(deduped)-1]
			if last.File == row.File && last.Line == row.Line {
				continue
			}
		}
		deduped = append(deduped, row)
	}

	if intent.DefinedIn != "" {
		target, err := service.resolveTarget(resolvedIdx, intent)
		if err != nil {
			return err
		}
		siblings, err := service.collectSiblings(resolvedIdx, intent)
		if err != nil {
			return err
		}
		deduped, err = service.filterReferenceRowsWithDecide(resolvedIdx, intent.Name, target, siblings, deduped)
		if err != nil {
			return err
		}
		if len(deduped) == 0 {
			return service.writeEmptyPage(page)
		}
	}

	if unique {
		seen := map[string]bool{}
		uniqueRows := make([]UniqueCallerRow, 0)
		for _, row := range deduped {
			if row.Caller == "" {
				continue
			}
			key := row.File + ":" + row.Caller
			if seen[key] {
				continue
			}
			seen[key] = true
			uniqueRows = append(uniqueRows, UniqueCallerRow{
				File:   row.File,
				Caller: row.Caller,
				Line:   row.Line,
			})
		}
		if len(uniqueRows) == 0 {
			_, _ = fmt.Fprintln(service.stderr, "gx: no callers found")
			return service.writeEmptyPage(page)
		}
		uniqueRows, info := paginateRows(uniqueRows, page)
		return service.writeRows(uniqueRows, info)
	}

	deduped, info := paginateRows(deduped, page)
	return service.writeRows(deduped, info)
}

func scanReferencesParallel(root string, targets []referenceTarget, matcher *nameMatcher) ([]ReferenceRow, error) {
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > len(targets) {
		workers = len(targets)
	}

	jobs := make(chan referenceTarget, len(targets))
	for _, target := range targets {
		jobs <- target
	}
	close(jobs)

	perWorker := make([][]ReferenceRow, workers)
	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for workerIdx := 0; workerIdx < workers; workerIdx++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			localRows := make([]ReferenceRow, 0)
			for target := range jobs {
				absPath := filepath.Join(root, target.path)
				source, readErr := os.ReadFile(absPath)
				if readErr != nil || !matcher.matchesSource(source) {
					continue
				}

				references, findErr := language.FindReferencesMatching(
					target.data.Meta.Language,
					source,
					absPath,
					matcher.Match,
				)
				if findErr != nil {
					if language.IsNotInstalled(findErr) {
						errOnce.Do(func() { firstErr = findErr })
					}
					continue
				}
				if len(references) == 0 {
					continue
				}

				lines := splitLines(source)
				display := displayPath(target.path)
				for _, reference := range references {
					context := ""
					if reference.Line-1 >= 0 && reference.Line-1 < len(lines) {
						context = strings.TrimSpace(lines[reference.Line-1])
					}
					localRows = append(localRows, ReferenceRow{
						File:    display,
						Line:    reference.Line,
						Caller:  findEnclosingSymbol(target.data.Symbols, reference.ByteOffset),
						Context: context,
					})
				}
			}
			perWorker[slot] = localRows
		}(workerIdx)
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	total := 0
	for _, batch := range perWorker {
		total += len(batch)
	}
	rows := make([]ReferenceRow, 0, total)
	for _, batch := range perWorker {
		rows = append(rows, batch...)
	}
	return rows, nil
}
