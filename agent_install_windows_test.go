//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// TestAgentLaunchersOnWindows runs the liubai command as agents on Windows
// run it: liubai.cmd from cmd, and from PowerShell as Codex does, and the sh
// launcher from Git Bash as Claude Code does. Liubai is built as its release
// is, a GUI program (mygo's cmd/mygo/build.go links with -H=windowsgui), and
// LIUBAI_DATA_DIR points the command at a Liubai of the test's own, so that it
// never opens one.
func TestAgentLaunchersOnWindows(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Liubai")
	}
	exe := filepath.Join(t.TempDir(), "liubai.exe")
	if out, err := exec.Command("go", "build", "-ldflags=-H=windowsgui", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	home := t.TempDir()
	if _, err := (agentInstaller{Home: home, Exe: exe, GOOS: "windows", Version: "0.8.0"}).Install(); err != nil {
		t.Fatal(err)
	}
	sh := filepath.Join(home, ".local", "bin", "liubai")
	cmd := sh + ".cmd"

	// The Liubai answers every command with a document, and keeps the titles
	// it was asked for.
	root := agentTestShortDir(t)
	var mu sync.Mutex
	var asked []string
	agentTestListen(t, agentSocketPath(root), func(req agentRequest) agentResponse {
		mu.Lock()
		asked = append(asked, req.Args.Title)
		mu.Unlock()
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: "abc", Title: "读书笔记"}}
	})
	env := append(os.Environ(), "LIUBAI_DATA_DIR="+root)
	run := func(name string, args ...string) (string, error) {
		c := exec.Command(name, args...)
		c.Env = env
		var stderr bytes.Buffer
		c.Stderr = &stderr
		out, err := c.Output()
		if err != nil {
			err = fmt.Errorf("%w; standard error %q", err, stderr.String())
		}
		return string(out), err
	}
	// title is the title in the reply that out holds, as an agent reads it.
	title := func(out string) (string, error) {
		var r struct {
			Result struct{ Title string }
		}
		err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "\ufeff"))), &r)
		return r.Result.Title, err
	}
	reads := func(t *testing.T, name string, args ...string) {
		t.Helper()
		out, err := run(name, args...)
		if err != nil {
			t.Fatalf("%s %q: %v\nprinted %q", name, args, err, out)
		}
		if got, err := title(out); err != nil || got != "读书笔记" {
			t.Errorf("%s %q printed %q: title %q (%v), want 读书笔记", name, args, out, got, err)
		}
	}

	t.Run("cmd", func(t *testing.T) {
		reads(t, "cmd", "/c", cmd, "read", "abc")
		// The words reach Liubai as they were typed, Chinese too.
		if out, err := run("cmd", "/c", cmd, "resolve", "读书笔记"); err != nil {
			t.Fatalf("resolve: %v\nprinted %q", err, out)
		}
		mu.Lock()
		last := asked[len(asked)-1]
		mu.Unlock()
		if last != "读书笔记" {
			t.Errorf("Liubai was asked for the title %q, want 读书笔记", last)
		}
	})
	t.Run("Git Bash", func(t *testing.T) {
		bash := agentTestGitBash()
		if bash == "" {
			t.Skip("no Git Bash here")
		}
		reads(t, bash, "-c", shQuote(filepath.ToSlash(sh))+" read abc")
	})
	t.Run("PowerShell", func(t *testing.T) {
		call := "& '" + strings.ReplaceAll(cmd, "'", "''") + "' read abc"
		// What Codex runs: it sets PowerShell's output to UTF-8 first.
		reads(t, "powershell", "-NoProfile", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; "+call)
		// Without that, for the record: what comes back may not be UTF-8.
		out, err := run("powershell", "-NoProfile", "-Command", call)
		got, perr := title(out)
		t.Logf("PowerShell without the UTF-8 statement printed %q (valid UTF-8: %v, error: %v): title %q (%v)", out, utf8.ValidString(out), err, got, perr)
	})
	// For the record too: Liubai in a folder whose name is not ASCII, as
	// %LOCALAPPDATA%\Programs\Liubai is under a Chinese user name. cmd reads
	// a batch file in the console's code page, and liubai.cmd is UTF-8.
	t.Run("program in a Chinese folder", func(t *testing.T) {
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(t.TempDir(), "留白", "liubai.exe")
		agentTestWrite(t, other, string(b))
		otherHome := t.TempDir()
		if _, err := (agentInstaller{Home: otherHome, Exe: other, GOOS: "windows", Version: "0.8.0"}).Install(); err != nil {
			t.Fatal(err)
		}
		otherSh := filepath.Join(otherHome, ".local", "bin", "liubai")
		runs := [][]string{
			{"cmd", "/c", otherSh + ".cmd", "read", "abc"},
			{"powershell", "-NoProfile", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; & '" + strings.ReplaceAll(otherSh+".cmd", "'", "''") + "' read abc"},
		}
		if bash := agentTestGitBash(); bash != "" {
			runs = append(runs, []string{bash, "-c", shQuote(filepath.ToSlash(otherSh)) + " read abc"})
		}
		for _, r := range runs {
			out, err := run(r[0], r[1:]...)
			got, perr := title(out)
			t.Logf("%s, Liubai in %s: title %q (%v); printed %q, error: %v", filepath.Base(r[0]), filepath.Dir(other), got, perr, out, err)
		}
	})
}

// agentTestGitBash is the bash of Git for Windows, which Claude Code runs
// commands with, or "" when there is none. A bash in System32 is WSL's, whose
// Linux takes no C:/… paths.
func agentTestGitBash() string {
	if git, err := exec.LookPath("git"); err == nil {
		// git.exe is in cmd, bin or mingw64\bin of Git's folder; bash.exe is in its bin.
		for dir, up := filepath.Dir(git), 0; up < 3; dir, up = filepath.Dir(dir), up+1 {
			bash := filepath.Join(dir, "bin", "bash.exe")
			if info, err := os.Stat(bash); err == nil && info.Mode().IsRegular() {
				return bash
			}
		}
	}
	if bash, err := exec.LookPath("bash"); err == nil && !strings.EqualFold(filepath.Dir(bash), filepath.Join(os.Getenv("SystemRoot"), "System32")) {
		return bash
	}
	return ""
}
