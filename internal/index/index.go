package index

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	langpkg "github.com/XDwanj/gx/internal/lang"
	"github.com/XDwanj/gx/internal/language"
	"github.com/XDwanj/gx/internal/util/git"

	ignore "github.com/sabhiram/go-gitignore"
)

const IndexVersion = 10

const (
	verboseProgressEveryFiles = 25
	verboseSlowFileThreshold  = 250 * time.Millisecond
	sqliteDriverName          = "sqlite"
	sqliteBusyTimeoutMillis   = 5_000
	cacheFileExtension        = ".sqlite3"
	gitDirName                = ".git"
	gitIgnoreFileName         = ".gitignore"
	dotIgnoreFileName         = ".ignore"
	gxIgnoreFileName          = ".gx-ignore"
)

type Index struct {
	Root    string
	Entries map[string]FileData
}

type LoadOptions struct {
	Verbose          bool
	ShowSkippedHints bool
	Stderr           io.Writer
}

type debugLogger struct {
	enabled bool
	stderr  io.Writer
}

type fileCandidate struct {
	AbsPath  string
	RelPath  string
	Info     os.FileInfo
	Language string
}

type walkState struct {
	patterns []string
	matcher  *ignore.GitIgnore
}

func LoadOrBuild(root string) (*Index, error) {
	return LoadOrBuildWithOptions(root, LoadOptions{})
}

func LoadOrBuildWithOptions(root string, options LoadOptions) (*Index, error) {
	cleanRoot := filepath.Clean(root)
	cachePath := CachePathFor(cleanRoot)
	logger := newDebugLogger(options)
	showHints := options.ShowSkippedHints || options.Verbose
	logger.Printf("index root=%s", cleanRoot)
	logger.Printf("index cache=%s", cachePath)

	entries, err := loadEntries(cachePath)
	if err != nil {
		logger.Printf("cache load miss or rebuild required: %v", err)
		idx := &Index{
			Root:    cleanRoot,
			Entries: map[string]FileData{},
		}
		logger.Printf("starting full index crawl")
		missingLanguages, crawlErr := idx.fullCrawl(logger)
		if crawlErr != nil {
			return nil, crawlErr
		}
		if showHints {
			printSkippedLanguageHints(logger.stderr, missingLanguages)
		}
		logger.Printf("finished full index crawl with %d entries", len(idx.Entries))
		if saveErr := saveStore(cleanRoot, idx.Entries); saveErr != nil {
			return nil, saveErr
		}
		logger.Printf("saved index cache with %d entries", len(idx.Entries))
		return idx, nil
	}

	idx := &Index{
		Root:    cleanRoot,
		Entries: entries,
	}
	if idx.Entries == nil {
		idx.Entries = map[string]FileData{}
	}

	deleted, updated, missingLanguages, syncErr := idx.syncWithDisk(logger)
	if syncErr != nil {
		return nil, syncErr
	}
	if showHints {
		printSkippedLanguageHints(logger.stderr, missingLanguages)
	}

	if len(deleted) == 0 && len(updated) == 0 {
		logger.Printf("using cached index with %d entries", len(idx.Entries))
		return idx, nil
	}

	logger.Printf("saving incremental index diff (deleted=%d, updated=%d, total=%d)", len(deleted), len(updated), len(idx.Entries))
	if saveErr := applyStoreDiff(cleanRoot, deleted, updated); saveErr != nil {
		return nil, saveErr
	}
	return idx, nil
}

func CachePathFor(root string) string {
	return filepath.Join(cacheDir(), "indexes", sanitizeRoot(root)+cacheFileExtension)
}

func cacheDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return filepath.Join(".cache", "gx")
	}
	return filepath.Join(base, "gx")
}

func NewFileEntry(modifiedAt time.Time, languageName string) FileEntry {
	return FileEntry{
		MTimeSecs:  modifiedAt.Unix(),
		MTimeNanos: int64(modifiedAt.Nanosecond()),
		Language:   languageName,
	}
}

func (entry FileEntry) MTime() time.Time {
	return time.Unix(entry.MTimeSecs, entry.MTimeNanos)
}

func (idx *Index) fullCrawl(logger *debugLogger) (map[string]struct{}, error) {
	missingLanguages := map[string]struct{}{}
	installedCache := map[string]bool{}
	processedCount := 0

	err := walk(idx.Root, func(candidate fileCandidate) error {
		languageName := detectCandidateLanguage(candidate.AbsPath)
		if languageName == "" {
			return nil
		}
		if !isLanguageInstalledCached(installedCache, languageName) {
			missingLanguages[languageName] = struct{}{}
			logger.Printf("skipping %s: %s grammar not installed", candidate.RelPath, languageName)
			return nil
		}

		processedCount++
		logger.Printf("indexing %s (%s)", candidate.RelPath, languageName)

		source, readErr := os.ReadFile(candidate.AbsPath)
		if readErr != nil {
			_, _ = fmt.Fprintf(logger.stderr, "gx: warning: failed to read %s: %v\n", candidate.AbsPath, readErr)
			return nil
		}

		startedAt := time.Now()
		symbols, parseErr := language.ParseAndExtract(languageName, source, candidate.AbsPath)
		if parseErr != nil {
			if language.IsNotInstalled(parseErr) {
				missingLanguages[languageName] = struct{}{}
				logger.Printf("skipping %s: %v", candidate.RelPath, parseErr)
				return nil
			}
			// 记录解析失败/超时文件的 mtime，避免后续查询反复全量重扫同一文件。
			idx.Entries[candidate.RelPath] = FileData{
				Meta:    NewFileEntry(candidate.Info.ModTime(), languageName),
				Symbols: []Symbol{},
			}
			logger.Printf("failed to parse %s: %v", candidate.RelPath, parseErr)
			return nil
		}

		idx.Entries[candidate.RelPath] = FileData{
			Meta:    NewFileEntry(candidate.Info.ModTime(), languageName),
			Symbols: toIndexSymbols(symbols),
		}
		logIndexedFile(logger, candidate.RelPath, time.Since(startedAt), len(symbols))
		logIndexProgress(logger, processedCount, len(idx.Entries), "full crawl")
		return nil
	})
	return missingLanguages, err
}

func (idx *Index) syncWithDisk(logger *debugLogger) ([]string, map[string]FileData, map[string]struct{}, error) {
	onDisk := make(map[string]fileCandidate, len(idx.Entries))
	missingLanguages := map[string]struct{}{}
	installedCache := map[string]bool{}

	if err := walk(idx.Root, func(candidate fileCandidate) error {
		languageName := detectCandidateLanguage(candidate.AbsPath)
		if languageName == "" {
			return nil
		}
		if !isLanguageInstalledCached(installedCache, languageName) {
			missingLanguages[languageName] = struct{}{}
			return nil
		}
		candidate.Language = languageName
		onDisk[candidate.RelPath] = candidate
		return nil
	}); err != nil {
		return nil, nil, nil, err
	}

	deleted := make([]string, 0)
	for path := range idx.Entries {
		if _, ok := onDisk[path]; !ok {
			delete(idx.Entries, path)
			deleted = append(deleted, path)
		}
	}

	updated := map[string]FileData{}
	processedCount := 0
	for relPath, candidate := range onDisk {
		data, ok := idx.Entries[relPath]
		if ok && data.Meta.Language == candidate.Language && sameModTime(data.Meta.MTime(), candidate.Info.ModTime()) {
			continue
		}

		source, err := os.ReadFile(candidate.AbsPath)
		if err != nil {
			logger.Printf("failed to read %s: %v", relPath, err)
			continue
		}

		processedCount++
		logger.Printf("re-indexing %s (%s)", relPath, candidate.Language)
		startedAt := time.Now()
		symbols, err := language.ParseAndExtract(candidate.Language, source, candidate.AbsPath)
		if err != nil {
			if language.IsNotInstalled(err) {
				missingLanguages[candidate.Language] = struct{}{}
				continue
			}
			// 记录解析失败/超时文件的 mtime，直到文件变更后再重试。
			entry := FileData{
				Meta:    NewFileEntry(candidate.Info.ModTime(), candidate.Language),
				Symbols: []Symbol{},
			}
			idx.Entries[relPath] = entry
			updated[relPath] = entry
			logger.Printf("failed to parse %s: %v", relPath, err)
			continue
		}

		entry := FileData{
			Meta:    NewFileEntry(candidate.Info.ModTime(), candidate.Language),
			Symbols: toIndexSymbols(symbols),
		}
		idx.Entries[relPath] = entry
		updated[relPath] = entry
		logIndexedFile(logger, relPath, time.Since(startedAt), len(symbols))
		logIndexProgress(logger, processedCount, len(idx.Entries), "incremental update")
	}

	return deleted, updated, missingLanguages, nil
}

func isLanguageInstalledCached(cache map[string]bool, languageName string) bool {
	if installed, ok := cache[languageName]; ok {
		return installed
	}
	installed := langpkg.IsInstalled(languageName)
	cache[languageName] = installed
	return installed
}

func printSkippedLanguageHints(stderr io.Writer, missingLanguages map[string]struct{}) {
	if len(missingLanguages) == 0 {
		return
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	names := make([]string, 0, len(missingLanguages))
	for name := range missingLanguages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, languageName := range names {
		_, _ = fmt.Fprintf(stderr, "gx: skipping .%s files — enable with: gx lang enable %s\n", language.PrimaryExtension(languageName), languageName)
	}
}

func newDebugLogger(options LoadOptions) *debugLogger {
	stderr := options.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	return &debugLogger{
		enabled: options.Verbose,
		stderr:  stderr,
	}
}

func (logger *debugLogger) Printf(format string, args ...any) {
	if !logger.enabled {
		return
	}
	_, _ = fmt.Fprintf(logger.stderr, "gx: debug: "+format+"\n", args...)
}

func logIndexedFile(logger *debugLogger, relPath string, duration time.Duration, symbolCount int) {
	if duration < verboseSlowFileThreshold {
		return
	}
	logger.Printf("indexed %s in %s (%d symbols)", relPath, duration.Round(time.Millisecond), symbolCount)
}

func logIndexProgress(logger *debugLogger, processedCount int, entryCount int, stage string) {
	if processedCount == 0 || processedCount%verboseProgressEveryFiles != 0 {
		return
	}
	logger.Printf("%s progress: processed %d files, %d indexed entries", stage, processedCount, entryCount)
}

func detectCandidateLanguage(path string) string {
	if languageName := language.DetectLanguage(path); languageName != "" {
		return languageName
	}
	if strings.TrimPrefix(filepath.Ext(path), ".") != "" {
		return ""
	}

	line, err := readFirstLine(path)
	if err != nil {
		return ""
	}
	return language.DetectLanguageFromSource(path, line)
}

func readFirstLine(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	line, err := bufio.NewReader(file).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return nil, err
	}
	return line, nil
}

func walk(root string, visit func(fileCandidate) error) error {
	cleanRoot := filepath.Clean(root)
	rootState := buildWalkState("", cleanRoot, walkState{})
	seenDirs := map[string]struct{}{
		cleanRoot: {},
	}
	visited := map[string]struct{}{}
	wrappedVisit := func(candidate fileCandidate) error {
		visited[candidate.RelPath] = struct{}{}
		return visit(candidate)
	}
	if err := walkDirectory(cleanRoot, cleanRoot, "", rootState, seenDirs, wrappedVisit); err != nil {
		return err
	}

	tracked := git.TrackedFiles(cleanRoot)
	if len(tracked) == 0 {
		return nil
	}

	gxIgnoreCache := map[string]bool{}
	for relPath := range tracked {
		if _, already := visited[relPath]; already {
			continue
		}
		if hasGXIgnoreAncestor(cleanRoot, relPath, gxIgnoreCache) {
			continue
		}
		absPath := filepath.Join(cleanRoot, relPath)
		info, _, isDir, ok := resolveWalkEntry(absPath)
		if !ok || isDir {
			continue
		}
		if err := visit(fileCandidate{
			AbsPath: absPath,
			RelPath: relPath,
			Info:    info,
		}); err != nil {
			return err
		}
	}
	return nil
}

func hasGXIgnoreAncestor(root string, relPath string, cache map[string]bool) bool {
	dir := filepath.Dir(relPath)
	if dir == "." || dir == "" {
		return false
	}
	if ignored, ok := cache[dir]; ok {
		return ignored
	}
	if hasGXIgnoreAncestor(root, dir, cache) {
		cache[dir] = true
		return true
	}
	ignored := fileExists(filepath.Join(root, dir, gxIgnoreFileName))
	cache[dir] = ignored
	return ignored
}

func walkDirectory(root string, physicalDir string, relDir string, state walkState, seenDirs map[string]struct{}, visit func(fileCandidate) error) error {
	entries, err := os.ReadDir(physicalDir)
	if err != nil {
		return nil
	}

	for _, entry := range entries {
		name := entry.Name()
		relPath := name
		if relDir != "" {
			relPath = filepath.Join(relDir, name)
		}

		logicalPath := filepath.Join(root, relPath)
		physicalPath := filepath.Join(physicalDir, name)
		info, resolvedPath, isDir, ok := resolveWalkEntry(physicalPath)
		if !ok {
			continue
		}

		if name == gitDirName && isDir {
			continue
		}
		if state.matches(relPath, isDir) {
			continue
		}

		if isDir {
			if fileExists(filepath.Join(resolvedPath, gxIgnoreFileName)) {
				continue
			}
			if _, seen := seenDirs[resolvedPath]; seen {
				continue
			}

			seenDirs[resolvedPath] = struct{}{}
			childState := buildWalkState(relPath, resolvedPath, state)
			err := walkDirectory(root, resolvedPath, relPath, childState, seenDirs, visit)
			delete(seenDirs, resolvedPath)
			if err != nil {
				return err
			}
			continue
		}

		if err := visit(fileCandidate{
			AbsPath: logicalPath,
			RelPath: relPath,
			Info:    info,
		}); err != nil {
			return err
		}
	}

	return nil
}

func resolveWalkEntry(path string) (os.FileInfo, string, bool, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, "", false, false
	}

	resolvedPath := path
	isDir := info.IsDir()
	if info.Mode()&os.ModeSymlink != 0 {
		resolvedPath, err = filepath.EvalSymlinks(path)
		if err != nil {
			return nil, "", false, false
		}
		info, err = os.Stat(path)
		if err != nil {
			return nil, "", false, false
		}
		isDir = info.IsDir()
	}

	return info, resolvedPath, isDir, true
}

func buildWalkState(scope string, dir string, parent walkState) walkState {
	nextPatterns := parent.patterns

	nextPatterns = appendIgnoreFilePatterns(nextPatterns, scope, filepath.Join(dir, gitIgnoreFileName))
	nextPatterns = appendIgnoreFilePatterns(nextPatterns, scope, filepath.Join(dir, dotIgnoreFileName))

	if len(nextPatterns) == len(parent.patterns) {
		return parent
	}

	statePatterns := append([]string(nil), nextPatterns...)
	return walkState{
		patterns: statePatterns,
		matcher:  ignore.CompileIgnoreLines(statePatterns...),
	}
}

func appendIgnoreFilePatterns(patterns []string, scope string, path string) []string {
	lines, err := os.ReadFile(path)
	if err != nil {
		return patterns
	}

	result := patterns
	for _, line := range strings.Split(string(lines), "\n") {
		result = append(result, rewriteScopedIgnoreLine(scope, line))
	}
	return result
}

func rewriteScopedIgnoreLine(scope string, line string) string {
	if scope == "" {
		return line
	}

	trimmed := strings.TrimRight(line, "\r")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return line
	}

	negated := strings.HasPrefix(trimmed, "!")
	pattern := trimmed
	if negated {
		pattern = trimmed[1:]
	}

	if pattern == "" {
		return line
	}

	if strings.Contains(pattern, "/") {
		pattern = "/" + joinIgnoreScope(scope, strings.TrimPrefix(pattern, "/"))
	} else {
		pattern = "/" + joinIgnoreScope(scope, "**", pattern)
	}

	if negated {
		return "!" + pattern
	}
	return pattern
}

func joinIgnoreScope(parts ...string) string {
	filtered := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		filtered = append(filtered, strings.Trim(part, "/"))
	}
	return strings.Join(filtered, "/")
}

func (state walkState) matches(relPath string, isDir bool) bool {
	if state.matcher == nil {
		return false
	}

	candidate := strings.ReplaceAll(relPath, "\\", "/")
	if isDir && !strings.HasSuffix(candidate, "/") {
		candidate += "/"
	}
	return state.matcher.MatchesPath(candidate)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func sameModTime(left time.Time, right time.Time) bool {
	return left.Unix() == right.Unix() && left.Nanosecond() == right.Nanosecond()
}

func sanitizeRoot(root string) string {
	clean := filepath.Clean(root)
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_")
	return replacer.Replace(clean)
}

func toIndexSymbols(symbols []language.Symbol) []Symbol {
	result := make([]Symbol, 0, len(symbols))
	for _, symbol := range symbols {
		result = append(result, Symbol{
			Name:      symbol.Name,
			Kind:      SymbolKind(symbol.Kind),
			Signature: symbol.Signature,
			Line:      symbol.Line,
			ByteStart: symbol.ByteStart,
			ByteEnd:   symbol.ByteEnd,
			IsTest:    symbol.IsTest,
		})
	}
	return result
}
