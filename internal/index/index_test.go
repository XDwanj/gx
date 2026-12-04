package index

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeGoFile(t *testing.T, root string, name string, body string) {
	t.Helper()
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadOrBuildIndexesGoFiles(t *testing.T) {
	root := t.TempDir()
	writeGoFile(t, root, "main.go", "package main\n\nfunc Hello() {}\n")
	idx, err := LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}
	data, ok := idx.Entries["main.go"]
	if !ok {
		t.Fatalf("main.go missing from entries: %+v", idx.Entries)
	}
	if len(data.Symbols) != 1 || data.Symbols[0].Name != "Hello" {
		t.Fatalf("symbols %+v", data.Symbols)
	}
}

func TestLoadOrBuildIncrementalUpdate(t *testing.T) {
	root := t.TempDir()
	writeGoFile(t, root, "main.go", "package main\n\nfunc Hello() {}\n")
	if _, err := LoadOrBuild(root); err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}
	writeGoFile(t, root, "main.go", "package main\n\nfunc Hello() {}\nfunc World() {}\n")
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(root, "main.go"), future, future); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild after change: %v", err)
	}
	if len(idx.Entries["main.go"].Symbols) != 2 {
		t.Fatalf("changed file should be re-indexed, symbols %+v", idx.Entries["main.go"].Symbols)
	}
}

func TestLoadOrBuildRespectsGitignore(t *testing.T) {
	root := t.TempDir()
	writeGoFile(t, root, "main.go", "package main\n\nfunc Hello() {}\n")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeGoFile(t, root, "ignored.go", "package main\n\nfunc Ignored() {}\n")
	idx, err := LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}
	if _, ok := idx.Entries["ignored.go"]; ok {
		t.Fatal("gitignored file should not be indexed")
	}
	if _, ok := idx.Entries["main.go"]; !ok {
		t.Fatal("main.go should be indexed")
	}
}

func TestLoadOrBuildIndexesGitTrackedIgnoredFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	writeGoFile(t, root, ".gitignore", "ignored_dir/\n")
	writeGoFile(t, root, "main.go", "package main\n\nfunc Main() {}\n")
	writeGoFile(t, root, "ignored_dir/tracked.go", "package ignored\n\nfunc Tracked() {}\n")
	writeGoFile(t, root, "ignored_dir/untracked.go", "package ignored\n\nfunc Untracked() {}\n")
	runGit("add", "main.go", ".gitignore")
	runGit("add", "-f", "ignored_dir/tracked.go")

	idx, err := LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}
	trackedRel := filepath.Join("ignored_dir", "tracked.go")
	untrackedRel := filepath.Join("ignored_dir", "untracked.go")
	if _, ok := idx.Entries[trackedRel]; !ok {
		t.Fatalf("git-tracked file under ignored dir should be indexed, got %+v", idx.Entries)
	}
	if _, ok := idx.Entries[untrackedRel]; ok {
		t.Fatalf("untracked file under ignored dir should remain excluded")
	}

	matcher := NewIgnoreMatcher(root)
	if matcher.Matches(trackedRel, false) {
		t.Fatalf("IgnoreMatcher should not hide git-tracked file %s", trackedRel)
	}
	if !matcher.Matches(untrackedRel, false) {
		t.Fatalf("IgnoreMatcher should match untracked ignored file %s", untrackedRel)
	}
}

func TestLoadOrBuildSkippedHintsGatedByOption(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	root := t.TempDir()
	writeGoFile(t, root, "main.go", "package main\n\nfunc Hello() {}\n")
	writeGoFile(t, root, "helper.cpp", "int add(int a, int b) { return a + b; }\n")

	var quietStderr bytes.Buffer
	if _, err := LoadOrBuildWithOptions(root, LoadOptions{Stderr: &quietStderr}); err != nil {
		t.Fatalf("LoadOrBuildWithOptions (quiet): %v", err)
	}
	if strings.Contains(quietStderr.String(), "skipping") {
		t.Fatalf("default query load should not print skipping hints, got %q", quietStderr.String())
	}

	var preindexStderr bytes.Buffer
	if _, err := LoadOrBuildWithOptions(root, LoadOptions{
		ShowSkippedHints: true,
		Stderr:           &preindexStderr,
	}); err != nil {
		t.Fatalf("LoadOrBuildWithOptions (hints): %v", err)
	}
	if !strings.Contains(preindexStderr.String(), "skipping .cpp files") {
		t.Fatalf("ShowSkippedHints should print cpp hint, got %q", preindexStderr.String())
	}
}
