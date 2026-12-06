//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

	// The Liubai answers every command with a document, a second late when
	// slow is set, and keeps what it was asked and when.
	root := agentTestShortDir(t)
	type asking struct {
		args AgentArgs
		at   time.Time
	}
	var (
		mu    sync.Mutex
		asked []asking
		slow  atomic.Bool
	)
	agentTestListen(t, agentSocketPath(root), func(req agentRequest) agentResponse {
		mu.Lock()
		asked = append(asked, asking{req.Args, time.Now()})
		mu.Unlock()
		if slow.Load() {
			time.Sleep(time.Second)
		}
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: "abc", Title: "读书笔记"}}
	})
	// askedAfter is what Liubai was asked after its first n questions.
	askedAfter := func(n int) []asking {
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
		n := questions()
		if out, err := run(env, "cmd", "/c", cmd, "resolve", "读书笔记"); err != nil {
			t.Fatalf("resolve: %v\nprinted %q", err, out)
		}
		if got := askedAfter(n); len(got) != 1 || got[0].args.Title != "读书笔记" {
			t.Errorf("Liubai was asked %+v, want the title 读书笔记", got)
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
	// For the record: Liubai's program itself, a GUI program, run from
	// PowerShell, with Liubai answering a second late. Does PowerShell wait
	// for it, and take what it prints? That goes to a file, not a pipe: Go
	// would wait for a pipe as long as the program holds it, even after
	// PowerShell has returned.
	t.Run("program itself from PowerShell", func(t *testing.T) {
		slow.Store(true)
		defer slow.Store(false)
		for _, shell := range []string{"powershell", "pwsh"} {
			if _, err := exec.LookPath(shell); err != nil {
				t.Logf("%s: none here", shell)
				continue
			}
			// Not t.TempDir: the program may hold the file still, and what is
			// left in the system's temporary folder is no failure.
			dir, err := os.MkdirTemp("", "lbout")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			name := filepath.Join(dir, "out.txt")
			f, err := os.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			c := exec.Command(shell, "-NoProfile", "-Command", "& '"+strings.ReplaceAll(exe, "'", "''")+"' --cli read abc")
			c.Env, c.Stdout, c.Stderr = env, f, f
			n := questions()
			start := time.Now()
			err = c.Run()
			took := time.Since(start)
			f.Close()
			printed, _ := os.ReadFile(name)
			t.Logf("%s returned after %v with exit code %d (%v), having printed %q", shell, took.Round(time.Millisecond), c.ProcessState.ExitCode(), err, printed)
			time.Sleep(2 * time.Second)
			later, _ := os.ReadFile(name)
			var at []string
			for _, a := range askedAfter(n) {
				at = append(at, a.at.Sub(start).Round(time.Millisecond).String())
			}
			t.Logf("%s: Liubai was asked at %v after the start, and answered a second later; two seconds after PowerShell returned, the file held %q", shell, at, later)
		}
	})
	// For the record: PowerShell passes a word without spaces as it is, and
	// liubai.cmd runs through cmd, which takes & for its own. So R&D may
	// reach Liubai as R, and cmd run D, which is no command: cmd only says
	// so. It runs in an empty folder, where no D is either.
	t.Run("ampersand through liubai.cmd", func(t *testing.T) {
		for _, shell := range []string{"powershell", "pwsh"} {
			if _, err := exec.LookPath(shell); err != nil {
				t.Logf("%s: none here", shell)
				continue
			}
			c := exec.Command(shell, "-NoProfile", "-Command", "& '"+strings.ReplaceAll(cmd, "'", "''")+"' search 'R&D'")
			c.Env, c.Dir = env, t.TempDir()
			n := questions()
			out, err := c.CombinedOutput()
			reached := "nothing reached Liubai"
			if got := askedAfter(n); len(got) > 0 {
				var queries []string
				for _, a := range got {
					queries = append(queries, a.args.Query)
				}
				reached = fmt.Sprintf("Liubai was asked to search for %q", queries)
			}
			t.Logf("%s, liubai.cmd search 'R&D': %s; exit code %d (%v); printed %q", shell, reached, c.ProcessState.ExitCode(), err, out)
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
	// steps runs Install, Refresh and Remove, checking after each that what
	// is in the folder shared is as it was.
	steps := func(t *testing.T, i agentInstaller, shared string) {
		t.Helper()
		before := agentTestTree(t, shared)
		for _, step := range []struct {
			name string
			run  func() error
		}{
			{"Install", func() error { _, err := i.Install(); return err }},
			{"Refresh", i.Refresh},
			{"Remove", i.Remove},
		} {
			if err := step.run(); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
			if after := agentTestTree(t, shared); !reflect.DeepEqual(after, before) {
				t.Errorf("%s changed what the junction leads to: %q, was %q", step.name, after, before)
			}
		}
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
		steps(t, i, shared)
		if got := i.Status(); len(got.Agents) != 0 {
			t.Errorf("status %+v lists the skill out of the home folder", got)
		}
	})
	t.Run("launcher folder out of the home folder", func(t *testing.T) {
		home, shared := t.TempDir(), t.TempDir()
		i := installer(home)
		junction(t, filepath.Join(home, ".local", "bin"), shared)
		cmd := filepath.Join(home, ".local", "bin", "liubai.cmd")
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if names := agentTestNames(t, shared); len(names) != 0 || status.Command != "" || status.CommandTaken != cmd {
			t.Errorf("installed out of the home folder: %q, status %+v", names, status)
		}
		agentTestWrite(t, filepath.Join(shared, "liubai.cmd"), "@echo off\r\nrem "+agentTestNote+"\r\n\"D:\\Liubai\\Liubai.exe\" --cli %*\r\n")
		agentTestWrite(t, filepath.Join(shared, "liubai"), "#!/bin/sh\n# "+agentTestNote+"\nexec 'D:/Liubai/Liubai.exe' --cli \"$@\"\n")
		steps(t, i, shared)
		if got := i.Status(); got.Command != "" || got.CommandTaken != cmd {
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
		want := AgentInstallStatus{Command: filepath.Join(users, "a", ".local", "bin", "liubai.cmd"), Agents: []string{"Claude Code"}}
		if !reflect.DeepEqual(status, want) {
			t.Errorf("status %+v, want %+v", status, want)
		}
		agentTestRead(t, filepath.Join(profiles, "a", ".claude", "skills", "liubai", "SKILL.md"))
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		agentTestGone(t, filepath.Join(profiles, "a", ".claude", "skills", "liubai"))
		agentTestGone(t, filepath.Join(profiles, "a", ".local", "bin", "liubai.cmd"))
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
