package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testFile is a file named name in dir, holding content, opened for reading
// and writing.
func testFile(t *testing.T, dir, name, content string) *os.File {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// The program gets --cli and the words as they came, & | " % and Chinese
// ones too, reads and writes the helper's own files, and its exit code is
// the helper's.
func TestRunPassesEverythingThrough(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the program is an sh script; TestAgentLaunchersOnWindows runs the helper on Windows")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, app)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\"\ncat\necho to standard error >&2\nexit 3\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stdin := testFile(t, dir, "in", "from standard input\n")
	stdout, stderr := testFile(t, dir, "out", ""), testFile(t, dir, "err", "")
	code := run(program, []string{"search", "R&D", "a|b", "a b", `say "hi"`, "%PATH%", "读书笔记"}, stdin, stdout, stderr)
	if code != 3 {
		t.Errorf("exit code %d, want 3", code)
	}
	for _, f := range []struct{ name, want string }{
		{"out", "--cli\nsearch\nR&D\na|b\na b\nsay \"hi\"\n%PATH%\n读书笔记\nfrom standard input\n"},
		{"err", "to standard error\n"},
	} {
		if b, err := os.ReadFile(filepath.Join(dir, f.name)); err != nil || string(b) != f.want {
			t.Errorf("%s: %q (%v), want %q", f.name, b, err, f.want)
		}
	}
}

// Without Liubai to start, the helper answers as the command does when it
// cannot reach Liubai: one line of JSON, and exit code 2.
func TestRunWithoutLiubai(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, app)
	stdout := testFile(t, dir, "out", "")
	if code := run(program, []string{"read", "abc"}, nil, stdout, nil); code != 2 {
		t.Errorf("exit code %d, want 2", code)
	}
	b, err := os.ReadFile(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		SchemaVersion int  `json:"schemaVersion"`
		OK            bool `json:"ok"`
		Error         struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	line, rest, _ := strings.Cut(string(b), "\n")
	if err := json.Unmarshal([]byte(line), &reply); err != nil || rest != "" {
		t.Fatalf("printed %q: %v", b, err)
	}
	if reply.SchemaVersion != 1 || reply.OK || reply.Error.Code != "unavailable" || !strings.Contains(reply.Error.Message, program) {
		t.Errorf("printed %q, want an unavailable failure that names %s", b, program)
	}
}

// jsonString's strings read back as they were, whatever they hold.
func TestJSONString(t *testing.T) {
	for _, s := range []string{"", "plain", `C:\Users\a\Liubai.exe`, `say "hi"`, "tab\tnew line\n\x00\x1f", "读书笔记", "\u2028", "bad \xff byte"} {
		var got string
		if err := json.Unmarshal([]byte(jsonString(s)), &got); err != nil {
			t.Errorf("jsonString(%q) = %s: %v", s, jsonString(s), err)
			continue
		}
		if want := strings.ToValidUTF8(s, "\uFFFD"); got != want {
			t.Errorf("jsonString(%q) reads back as %q, want %q", s, got, want)
		}
	}
}
