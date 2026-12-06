//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	run := func(env []string, name string, args ...string) (string, error) {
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
	reads := func(t *testing.T, env []string, name string, args ...string) {
		t.Helper()
		out, err := run(env, name, args...)
		if err != nil {
			t.Fatalf("%s %q: %v\nprinted %q", name, args, err, out)
		}
		if got, err := title(out); err != nil || got != "读书笔记" {
			t.Errorf("%s %q printed %q: title %q (%v), want 读书笔记", name, args, out, got, err)
		}
	}
	// powerShell is the line Codex runs to have PowerShell run the batch file
	// at path: it sets PowerShell's output to UTF-8 first.
	powerShell := func(path string) []string {
		return []string{"powershell", "-NoProfile", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; & '" + strings.ReplaceAll(path, "'", "''") + "' read abc"}
	}

	t.Run("cmd", func(t *testing.T) {
		reads(t, env, "cmd", "/c", cmd, "read", "abc")
		// The words reach Liubai as they were typed, Chinese too.
		if out, err := run(env, "cmd", "/c", cmd, "resolve", "读书笔记"); err != nil {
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
		reads(t, env, bash, "-c", shQuote(filepath.ToSlash(sh))+" read abc")
	})
	t.Run("PowerShell", func(t *testing.T) {
		ps := powerShell(cmd)
		reads(t, env, ps[0], ps[1:]...)
		// Without the UTF-8 statement, for the record: what comes back may not
		// be UTF-8.
		out, err := run(env, "powershell", "-NoProfile", "-Command", "& '"+strings.ReplaceAll(cmd, "'", "''")+"' read abc")
		got, perr := title(out)
		t.Logf("PowerShell without the UTF-8 statement printed %q (valid UTF-8: %v, error: %v): title %q (%v)", out, utf8.ValidString(out), err, got, perr)
	})
	// Liubai as it installs for a user whose name is Chinese, in
	// %LOCALAPPDATA%\Programs\Liubai. cmd reads a batch file in the console's
	// code page, which is rarely UTF-8, so liubai.cmd names the program
	// through %LOCALAPPDATA%: only the commands run here have it in a folder
	// named in Chinese.
	t.Run("program under a Chinese user name", func(t *testing.T) {
		profile := filepath.Join(t.TempDir(), "张三")
		local := filepath.Join(profile, "AppData", "Local")
		program := filepath.Join(local, "Programs", "Liubai", "Liubai.exe")
		agentTestWrite(t, program, agentTestRead(t, exe))
		vars := map[string]string{"LOCALAPPDATA": local, "USERPROFILE": profile}
		i := agentInstaller{Home: profile, Exe: program, GOOS: "windows", Version: "0.8.0", Getenv: func(name string) string { return vars[name] }}
		if _, err := i.Install(); err != nil {
			t.Fatal(err)
		}
		otherSh := filepath.Join(profile, ".local", "bin", "liubai")
		if b := agentTestRead(t, otherSh+".cmd"); !agentASCII(b) || !strings.Contains(b, `"%LOCALAPPDATA%\Programs\Liubai\Liubai.exe" --cli %*`) {
			t.Fatalf("liubai.cmd:\n%s", b)
		}
		childEnv := append(slices.Clip(env), "LOCALAPPDATA="+local)
		reads(t, childEnv, "cmd", "/c", otherSh+".cmd", "read", "abc")
		ps := powerShell(otherSh + ".cmd")
		reads(t, childEnv, ps[0], ps[1:]...)
		// For the record: the sh launcher names the program as it is, in
		// UTF-8.
		if bash := agentTestGitBash(); bash != "" {
			out, err := run(childEnv, bash, "-c", shQuote(filepath.ToSlash(otherSh))+" read abc")
			got, perr := title(out)
			t.Logf("Git Bash, Liubai in %s: title %q (%v); printed %q, error: %v", filepath.Dir(program), got, perr, out, err)
		}
	})
	// For the record: Liubai in a folder named in Chinese out of both
	// %LOCALAPPDATA% and %USERPROFILE%, which liubai.cmd names as it is, in
	// UTF-8, and cmd reads in the console's code page.
	t.Run("program in a Chinese folder of its own", func(t *testing.T) {
		program := filepath.Join(t.TempDir(), "软件", "Liubai.exe")
		agentTestWrite(t, program, agentTestRead(t, exe))
		otherHome := t.TempDir()
		if _, err := (agentInstaller{Home: otherHome, Exe: program, GOOS: "windows", Version: "0.8.0"}).Install(); err != nil {
			t.Fatal(err)
		}
		otherCmd := filepath.Join(otherHome, ".local", "bin", "liubai.cmd")
		codePage, err := run(env, "cmd", "/c", "chcp")
		t.Logf("cmd: %s (%v)", strings.TrimSpace(codePage), err)
		for _, r := range [][]string{{"cmd", "/c", otherCmd, "read", "abc"}, powerShell(otherCmd)} {
			out, err := run(env, r[0], r[1:]...)
			got, perr := title(out)
			t.Logf("%s, Liubai in %s: title %q (%v); printed %q, error: %v", r[0], filepath.Dir(program), got, perr, out, err)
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
