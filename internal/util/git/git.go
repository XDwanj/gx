package git

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
)

func FindProjectRoot(start string) string {
	current := filepath.Clean(start)
	for {
		if exists(filepath.Join(current, ".git")) {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(start)
		}
		current = parent
	}
}

// TrackedFiles 返回 root 目录下所有已被 git 追踪的文件相对路径（规范化为当前平台分隔符）。
// 非 git 仓库或 git 不可用时返回 nil。
func TrackedFiles(root string) map[string]struct{} {
	cleanRoot := filepath.Clean(root)
	if !isInsideGitRepo(cleanRoot) {
		return nil
	}

	cmd := exec.Command("git", "-C", cleanRoot, "ls-files", "-z")
	output, err := cmd.Output()
	if err != nil || len(output) == 0 {
		return nil
	}

	parts := bytes.Split(output, []byte{0})
	tracked := make(map[string]struct{}, len(parts))
	for _, raw := range parts {
		if len(raw) == 0 {
			continue
		}
		rel := filepath.Clean(filepath.FromSlash(string(raw)))
		if rel == "." || rel == "" {
			continue
		}
		tracked[rel] = struct{}{}
	}
	return tracked
}

func isInsideGitRepo(start string) bool {
	current := filepath.Clean(start)
	for {
		if exists(filepath.Join(current, ".git")) {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		current = parent
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
