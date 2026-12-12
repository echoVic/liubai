//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAgentLaunchersOnWindows runs Liubai's command as agents on Windows run
// it: liubai-cli.exe from PowerShell, as Codex does, and the sh launcher from
// Git Bash, as Claude Code does. Liubai is built as its release is, a GUI
// program (mygo's cmd/mygo/build.go links with -H=windowsgui), and
// liubai-cli.exe, a console program, beside it. LIUBAI_DATA_DIR points the
// command at a Liubai of the test's own, which answers a second late: a shell
// that does not wait for the command returns without its answer.
func TestAgentLaunchersOnWindows(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Liubai")
	}
	dir := t.TempDir()
	app, helper := filepath.Join(dir, "Liubai.exe"), filepath.Join(dir, "liubai-cli.exe")
	for _, args := range [][]string{
		{"build", "-ldflags=-H=windowsgui", "-o", app, "."},
		{"build", "-o", helper, "./cmd/liubai-cli"},
	} {
		if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	home := t.TempDir()
	if _, err := (agentInstaller{Home: home, Exe: app, GOOS: "windows", Version: "0.8.0"}).Install(); err != nil {
		t.Fatal(err)
	}
	sh := filepath.Join(home, ".local", "bin", "liubai")

	// The Liubai answers every command with a document, a second late, and
	// keeps what it was asked.
	root := agentTestShortDir(t)
	var (
		mu    sync.Mutex
		asked []AgentArgs
	)
	agentTestListen(t, agentSocketPath(root), func(req agentRequest) agentResponse {
		mu.Lock()
		asked = append(asked, req.Args)
		mu.Unlock()
		time.Sleep(time.Second)
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: "abc", Title: "读书笔记"}}
	})
	// askedAfter is what Liubai was asked after its first n questions.
	askedAfter := func(n int) []AgentArgs {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked[n:])
	}
	questions := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(asked)
	}
	env := append(os.Environ(), "LIUBAI_DATA_DIR="+root)
	// title is the title in the reply that out holds, as an agent reads it.
	title := func(out string) (string, error) {
		var r struct {
			Result struct{ Title string }
		}
		err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "\ufeff"))), &r)
		return r.Result.Title, err
	}

	// The PowerShells here: Windows PowerShell, and PowerShell 7 when it is
	// installed.
	var shells []string
	for _, shell := range []string{"powershell", "pwsh"} {
		if _, err := exec.LookPath(shell); err == nil {
			shells = append(shells, shell)
		} else {
			t.Logf("%s: none here", shell)
		}
	}
	// ps runs script with shell as Codex does, which sets PowerShell's output
	// to UTF-8 first, and gives back what it printed by the time it
	// returned, and its exit code. The output goes to a file: Go would wait
	// for a pipe as long as anything held it, after the shell had returned.
	ps := func(t *testing.T, shell, script string) (string, int) {
		t.Helper()
		name := filepath.Join(t.TempDir(), "out.txt")
		f, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(shell, "-NoProfile", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; "+script)
		c.Env, c.Stdout, c.Stderr = env, f, f
		err = c.Run()
		f.Close()
		if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
			t.Fatalf("%s: %v", shell, err)
		}
		out, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(out), c.ProcessState.ExitCode()
	}
	// call is the PowerShell that runs the program at path, as Codex's skill
	// names one whose path is not plain (psWord).
	call := func(path string) string { return "& '" + strings.ReplaceAll(path, "'", "''") + "'" }

	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			// PowerShell waits for a console program, which waits for Liubai.
			out, code := ps(t, shell, call(helper)+" read abc")
			if got, err := title(out); err != nil || got != "读书笔记" || code != 0 {
				t.Errorf("read abc: exit code %d, printed %q: title %q (%v), want 读书笔记 and 0", code, out, got, err)
			}
			// No cmd stands between: & | ^ % > are words like any other.
			for _, query := range []string{"R&D", "a|b", "x^y", "%PATH%", "a>b"} {
				n := questions()
				out, code := ps(t, shell, call(helper)+" search '"+query+"'")
				if got := askedAfter(n); len(got) != 1 || got[0].Query != query {
					t.Errorf("search %s: Liubai was asked %+v; exit code %d, printed %q", query, got, code, out)
				}
				if strings.Contains(out, "is not recognized") {
					t.Errorf("search %s ran another command: %q", query, out)
				}
			}
			n := questions()
			if out, code := ps(t, shell, call(helper)+" resolve 读书笔记"); code != 0 {
				t.Errorf("resolve 读书笔记: exit code %d, printed %q", code, out)
			}
			if got := askedAfter(n); len(got) != 1 || got[0].Title != "读书笔记" {
				t.Errorf("resolve 读书笔记: Liubai was asked %+v, want the title 读书笔记", got)
			}
			// Liubai's exit code is the helper's: 1 for a command used wrong.
			if out, code := ps(t, shell, call(helper)+" frobnicate; exit $LASTEXITCODE"); code != 1 {
				t.Errorf("frobnicate: exit code %d, want 1; printed %q", code, out)
			}
			// For the record, for Task 12: double quotes in a word, which
			// Windows PowerShell 5.1 may not pass on as they are.
			n = questions()
			out, code = ps(t, shell, call(helper)+` search 'say "hi"'`)
			var queries []string
			for _, a := range askedAfter(n) {
				queries = append(queries, a.Query)
			}
			t.Logf("%s, search 'say \"hi\"': Liubai was asked to search for %q; exit code %d; printed %q", shell, queries, code, out)
		})
	}
	// Liubai installed in a folder whose name has Chinese and a space.
	t.Run("in a Chinese folder with a space", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "留白 工具")
		for _, name := range []string{"Liubai.exe", "liubai-cli.exe"} {
			agentTestWrite(t, filepath.Join(other, name), agentTestRead(t, filepath.Join(dir, name)))
		}
		for _, shell := range shells {
			out, code := ps(t, shell, call(filepath.Join(other, "liubai-cli.exe"))+" read abc")
			if got, err := title(out); err != nil || got != "读书笔记" || code != 0 {
				t.Errorf("%s: exit code %d, printed %q: title %q (%v), want 读书笔记 and 0", shell, code, out, got, err)
			}
		}
	})
	t.Run("Git Bash", func(t *testing.T) {
		bash := agentTestGitBash()
		if bash == "" {
			t.Skip("no Git Bash here")
		}
		c := exec.Command(bash, "-c", shQuote(filepath.ToSlash(sh))+" read abc")
		c.Env = env
		var stderr bytes.Buffer
		c.Stderr = &stderr
		out, err := c.Output()
		if err != nil {
			t.Fatalf("%v; standard error %q", err, stderr.String())
		}
		if got, err := title(string(out)); err != nil || got != "读书笔记" {
			t.Errorf("printed %q: title %q (%v), want 读书笔记", out, got, err)
		}
	})
}

// TestAgentInstallThroughJunctions: a junction, which mklink /J makes
// without the rights a symbolic link needs, is a link that Go reports as an
// irregular file and filepath.EvalSymlinks does not follow. Liubai follows
// it as it follows a symbolic link: it installs through one that stays in the
// home folder, and writes and deletes nothing through one that leads out.
func TestAgentInstallThroughJunctions(t *testing.T) {
	junction := func(t *testing.T, link, target string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J %s %s: %v\n%s", link, target, err, out)
		}
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("Go takes the junction %s for %v", link, info.Mode().Type())
	}
	installer := func(home string) agentInstaller {
		return agentInstaller{Home: home, Exe: `C:\Program Files\Liubai\Liubai.exe`, GOOS: "windows", Version: "0.8.0"}
	}

	t.Run("skills folder out of the home folder", func(t *testing.T) {
		home, shared := t.TempDir(), t.TempDir()
		i := installer(home)
		junction(t, filepath.Join(home, ".claude", "skills"), shared)
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if names := agentTestNames(t, shared); len(names) != 0 || len(status.Agents) != 0 {
			t.Errorf("installed out of the home folder: %q, status %+v", names, status)
		}
		// A skill of Liubai's there, as another user's Liubai may have put it,
		// is not this one's to rewrite or delete.
		agentTestWrite(t, filepath.Join(shared, "liubai", "SKILL.md"), "another user's")
		agentTestWrite(t, filepath.Join(shared, "liubai", ".liubai-managed"), "0.7.0")
		agentTestUntouched(t, i, shared)
		if got := i.Status(); len(got.Agents) != 0 {
			t.Errorf("status %+v lists the skill out of the home folder", got)
		}
	})
	t.Run("launcher folder out of the home folder", func(t *testing.T) {
		home, shared := t.TempDir(), t.TempDir()
		i := installer(home)
		junction(t, filepath.Join(home, ".local", "bin"), shared)
		launcher := filepath.Join(home, ".local", "bin", "liubai")
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if names := agentTestNames(t, shared); len(names) != 0 || status.Command != "" || status.CommandTaken != launcher {
			t.Errorf("installed out of the home folder: %q, status %+v", names, status)
		}
		agentTestWrite(t, filepath.Join(shared, "liubai.cmd"), "@echo off\r\nrem "+agentTestNote+"\r\n\"D:\\Liubai\\Liubai.exe\" --cli %*\r\n")
		agentTestWrite(t, filepath.Join(shared, "liubai"), "#!/bin/sh\n# "+agentTestNote+"\nexec 'D:/Liubai/Liubai.exe' --cli \"$@\"\n")
		agentTestUntouched(t, i, shared)
		if got := i.Status(); got.Command != "" || got.CommandTaken != launcher {
			t.Errorf("status %+v, want the launcher's place taken", got)
		}
	})
	t.Run("agent folder in the home folder", func(t *testing.T) {
		home := t.TempDir()
		claude := filepath.Join(home, "dotfiles", "claude")
		if err := os.MkdirAll(claude, 0o755); err != nil {
			t.Fatal(err)
		}
		junction(t, filepath.Join(home, ".claude"), claude)
		i := installer(home)
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(status.Agents, []string{"Claude Code"}) {
			t.Errorf("status %+v, want Claude Code's skill installed through the junction", status)
		}
		agentTestRead(t, filepath.Join(claude, "skills", "liubai", "SKILL.md"))
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		agentTestGone(t, filepath.Join(claude, "skills", "liubai"))
		if _, err := os.Lstat(filepath.Join(home, ".claude")); err != nil {
			t.Errorf("the junction is gone: %v", err)
		}
	})
	// As when the profiles' folder, C:\Users, was moved and a junction left
	// in its place.
	t.Run("home folder behind a junction", func(t *testing.T) {
		profiles := t.TempDir()
		if err := os.MkdirAll(filepath.Join(profiles, "a", ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		users := filepath.Join(t.TempDir(), "Users")
		junction(t, users, profiles)
		i := installer(filepath.Join(users, "a"))
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		want := AgentInstallStatus{Command: filepath.Join(users, "a", ".local", "bin", "liubai"), Agents: []string{"Claude Code"}}
		if !reflect.DeepEqual(status, want) {
			t.Errorf("status %+v, want %+v", status, want)
		}
		agentTestRead(t, filepath.Join(profiles, "a", ".claude", "skills", "liubai", "SKILL.md"))
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		agentTestGone(t, filepath.Join(profiles, "a", ".claude", "skills", "liubai"))
		agentTestGone(t, filepath.Join(profiles, "a", ".local", "bin", "liubai"))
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
