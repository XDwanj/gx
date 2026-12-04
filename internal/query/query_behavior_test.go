package query

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XDwanj/gx/internal/index"
	langpkg "github.com/XDwanj/gx/internal/lang"
)

func enableLanguagesForTest(t *testing.T, names ...string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var out, errBuf bytes.Buffer
	if err := langpkg.Add(&out, &errBuf, names); err != nil {
		t.Fatalf("enable languages %v: %v", names, err)
	}
}

func TestDefinitionDefaultFormatAndJSON(t *testing.T) {
	enableLanguagesForTest(t, "go")
	root := t.TempDir()
	source := `package demo

// Greet says hello.
func Greet(name string) string {
	msg := "hello " + name
	return msg
}
`
	filePath := filepath.Join(root, "greet.go")
	if err := os.WriteFile(filePath, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := index.LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}

	const symbolName = "Greet"
	var textOut, textErr bytes.Buffer
	textSvc := NewService(root, &textOut, &textErr, false, false)
	if defErr := textSvc.Definition(idx, Intent{Name: symbolName}, Scope{}, Page{Limit: 5}, 200); defErr != nil {
		t.Fatalf("Definition text: %v", defErr)
	}
	gotText := textOut.String()
	wantHeader := "greet.go:3-7\n"
	if !strings.HasPrefix(gotText, wantHeader) {
		t.Fatalf("expected header %q, got:\n%s", wantHeader, gotText)
	}
	if !strings.Contains(gotText, "3 | // Greet says hello.\n") || !strings.Contains(gotText, "5 | \tmsg := \"hello \" + name\n") {
		t.Fatalf("expected numbered source lines, got:\n%s", gotText)
	}
	if strings.Contains(gotText, `\n`) {
		t.Fatalf("default definition output must not escape newlines:\n%s", gotText)
	}

	var truncOut, truncErr bytes.Buffer
	truncSvc := NewService(root, &truncOut, &truncErr, false, false)
	if defErr := truncSvc.Definition(idx, Intent{Name: symbolName}, Scope{}, Page{Limit: 5}, 2); defErr != nil {
		t.Fatalf("Definition truncated: %v", defErr)
	}
	if !strings.HasPrefix(truncOut.String(), "greet.go:3-4 (truncated, 5 lines total)\n") {
		t.Fatalf("expected truncation header, got:\n%s", truncOut.String())
	}

	var jsonOut, jsonErr bytes.Buffer
	jsonSvc := NewService(root, &jsonOut, &jsonErr, true, false)
	if defErr := jsonSvc.Definition(idx, Intent{Name: symbolName}, Scope{}, Page{Limit: 5}, 200); defErr != nil {
		t.Fatalf("Definition json: %v", defErr)
	}
	var decoded struct {
		Rows []DefinitionResult `json:"rows"`
	}
	if unmarshalErr := json.Unmarshal(jsonOut.Bytes(), &decoded); unmarshalErr != nil {
		t.Fatalf("invalid json: %v\n%s", unmarshalErr, jsonOut.String())
	}
	if len(decoded.Rows) != 1 || decoded.Rows[0].Line != 3 || decoded.Rows[0].EndLine != 7 {
		t.Fatalf("unexpected json rows: %+v", decoded.Rows)
	}
}

func TestExplicitIgnoredFileArgumentLoadsWithoutInclude(t *testing.T) {
	enableLanguagesForTest(t, "go")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ignoredFile := filepath.Join(root, "ignored", "secret.go")
	if err := os.MkdirAll(filepath.Dir(ignoredFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignoredFile, []byte("package ignored\n\nfunc HiddenFunc() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc Visible() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := index.LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}

	var out, errBuf bytes.Buffer
	svc := NewService(root, &out, &errBuf, true, false)
	if symErr := svc.Symbols(idx, Intent{Name: "Hidden*"}, Scope{Targets: []string{ignoredFile}}, Page{Limit: 20}); symErr != nil {
		t.Fatalf("Symbols on explicit ignored file failed: %v", symErr)
	}
	if !strings.Contains(out.String(), "HiddenFunc") {
		t.Fatalf("expected HiddenFunc in output, got:\n%s", out.String())
	}
}

func TestReferencesWildcardFindsLocalAndExternalSymbols(t *testing.T) {
	enableLanguagesForTest(t, "java")
	root := t.TempDir()
	javaSource := `package com.example;

import org.springframework.data.redis.core.StringRedisTemplate;
import java.util.concurrent.TimeUnit;

public class CacheService {
    private StringRedisTemplate redisTemplate;

    public long check(String key) {
        Long ttl = redisTemplate.getExpire(key, TimeUnit.SECONDS);
        redisTemplate.expire(key, 60, TimeUnit.SECONDS);
        return getExpireTime(key) + (ttl != null ? ttl : 0);
    }

    public long getExpireTime(String key) {
        return 0L;
    }
}
`
	filePath := filepath.Join(root, "CacheService.java")
	if err := os.WriteFile(filePath, []byte(javaSource), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := index.LoadOrBuild(root)
	if err != nil {
		t.Fatalf("LoadOrBuild: %v", err)
	}

	const expirePattern = "*Expire*"
	var out, errBuf bytes.Buffer
	svc := NewService(root, &out, &errBuf, true, false)
	if refErr := svc.References(idx, Intent{Name: expirePattern}, Scope{}, Page{Limit: 50}, false); refErr != nil {
		t.Fatalf("References %s: %v", expirePattern, refErr)
	}
	var decoded struct {
		Rows []ReferenceRow `json:"rows"`
	}
	if unmarshalErr := json.Unmarshal(out.Bytes(), &decoded); unmarshalErr != nil {
		t.Fatalf("invalid json: %v\n%s", unmarshalErr, out.String())
	}
	lines := map[int]bool{}
	for _, row := range decoded.Rows {
		lines[row.Line] = true
	}
	if !lines[10] || !lines[12] || !lines[15] {
		t.Fatalf("expected external getExpire (10) and local getExpireTime (12, 15), got %+v", decoded.Rows)
	}
	if lines[11] {
		t.Fatalf("unrelated .expire(...) on line 11 must not match *Expire*: %+v", decoded.Rows)
	}

	out.Reset()
	errBuf.Reset()
	if refErr := svc.References(idx, Intent{Name: "StringRedisTemplate"}, Scope{}, Page{Limit: 50}, false); refErr != nil {
		t.Fatalf("References StringRedisTemplate: %v", refErr)
	}
	decoded.Rows = nil
	if unmarshalErr := json.Unmarshal(out.Bytes(), &decoded); unmarshalErr != nil {
		t.Fatalf("invalid json: %v\n%s", unmarshalErr, out.String())
	}
	if len(decoded.Rows) != 1 || decoded.Rows[0].Line != 7 {
		t.Fatalf("expected only field usage on line 7 (import on line 3 filtered), got %+v", decoded.Rows)
	}
}

func TestNameMatcherPrefilterSoundness(t *testing.T) {
	const expireGlob = "*Expire*"
	cases := []struct {
		pattern string
		sample  string
		want    bool
	}{
		{"getExpire", "redis.getExpire(key)", true},
		{"getExpire", "redis.expire(key)", false},
		{expireGlob, "redis.getExpire(key)", true},
		{expireGlob, "redis.expire(key)", false},
		{"{foo,bar}", "call bar()", true},
		{"{foo,bar}", "call baz()", false},
		{"*{Ali*Pay,Wechat*Pay}*", "handleWechatMiniPay()", true},
		{"*{Ali*Pay,Wechat*Pay}*", "handleWechatMini()", false},
		{"*", "anything", true},
	}

	for _, tc := range cases {
		matcher, err := compileNameMatcher(tc.pattern)
		if err != nil {
			t.Fatalf("compileNameMatcher(%q): %v", tc.pattern, err)
		}
		if got := matcher.matchesSource([]byte(tc.sample)); got != tc.want {
			t.Fatalf("pattern=%q sample=%q matchesSource=%t, want %t", tc.pattern, tc.sample, got, tc.want)
		}
	}
}
