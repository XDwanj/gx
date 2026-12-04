package index

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/XDwanj/gx/internal/language"
	"github.com/XDwanj/gx/internal/util/git"
)

type IgnoreMatcher struct {
	root    string
	states  map[string]walkState
	tracked map[string]struct{}
}

func NewIgnoreMatcher(root string) *IgnoreMatcher {
	cleanRoot := filepath.Clean(root)
	return &IgnoreMatcher{
		root: cleanRoot,
		states: map[string]walkState{
			cleanRoot: buildWalkState("", cleanRoot, walkState{}),
		},
		tracked: git.TrackedFiles(cleanRoot),
	}
}

func (matcher *IgnoreMatcher) Matches(relPath string, isDir bool) bool {
	if matcher == nil {
		return false
	}

	cleanRelPath := filepath.Clean(relPath)
	if !isDir && matcher.isTracked(cleanRelPath) {
		return false
	}

	state, ok := matcher.stateForPath(cleanRelPath)
	if !ok {
		return false
	}
	return state.matches(cleanRelPath, isDir)
}

func (matcher *IgnoreMatcher) isTracked(relPath string) bool {
	if len(matcher.tracked) == 0 {
		return false
	}
	_, ok := matcher.tracked[relPath]
	return ok
}

func (matcher *IgnoreMatcher) stateForPath(relPath string) (walkState, bool) {
	dir := matcher.root
	if relPath != "." {
		dir = filepath.Join(matcher.root, filepath.Dir(relPath))
	}
	return matcher.stateForDir(dir)
}

func (matcher *IgnoreMatcher) stateForDir(dir string) (walkState, bool) {
	cleanDir := filepath.Clean(dir)
	if state, ok := matcher.states[cleanDir]; ok {
		return state, true
	}
	if cleanDir == matcher.root {
		return matcher.states[matcher.root], true
	}

	parentState, ok := matcher.stateForDir(filepath.Dir(cleanDir))
	if !ok {
		return walkState{}, false
	}

	info, err := os.Stat(cleanDir)
	if err != nil || !info.IsDir() {
		return walkState{}, false
	}

	relScope, err := filepath.Rel(matcher.root, cleanDir)
	if err != nil {
		return walkState{}, false
	}
	if relScope == "." {
		relScope = ""
	}

	state := buildWalkState(relScope, cleanDir, parentState)
	matcher.states[cleanDir] = state
	return state, true
}

func LoadFileData(root string, relPath string) (FileData, bool, error) {
	cleanRoot := filepath.Clean(root)
	cleanRelPath := filepath.Clean(relPath)
	absPath := filepath.Join(cleanRoot, cleanRelPath)

	info, err := os.Stat(absPath)
	if err != nil {
		return FileData{}, false, err
	}
	if info.IsDir() {
		return FileData{}, false, nil
	}

	languageName := language.DetectLanguage(absPath)
	if languageName == "" && strings.TrimPrefix(filepath.Ext(absPath), ".") != "" {
		return FileData{}, false, nil
	}

	source, err := os.ReadFile(absPath)
	if err != nil {
		return FileData{}, true, err
	}

	if languageName == "" {
		languageName = language.DetectLanguageFromSource(absPath, source)
		if languageName == "" {
			return FileData{}, false, nil
		}
	}

	symbols, err := language.ParseAndExtract(languageName, source, absPath)
	if err != nil {
		return FileData{}, true, err
	}

	return FileData{
		Meta:    NewFileEntry(info.ModTime(), languageName),
		Symbols: toIndexSymbols(symbols),
	}, true, nil
}
