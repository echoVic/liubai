package main

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// agentTestApp is the program of the Liubai that the tests install for.
const agentTestApp = "/Applications/Liubai.app/Contents/MacOS/Liubai"

// agentTestTranslocated is that program as macOS runs it from a temporary
// copy (App Translocation), as it does an app opened where it was downloaded.
const agentTestTranslocated = "/private/var/folders/x1/abc/T/AppTranslocation/0A1B2C3D-4E5F-6071-8293-A4B5C6D7E8F9/d/Liubai.app/Contents/MacOS/Liubai"

// agentTestNote follows "# " or "rem " on the second line of each launcher.
const agentTestNote = "liubai-launcher: written by Liubai and rewritten each time it starts; edits are lost."

// agentTestDescription says when an agent uses the skill.
const agentTestDescription = `Use when the user wants to search, read, write down or organize notes in Liubai (留白), their Markdown notes app and personal knowledge base, e.g. "查一下我在留白里的笔记", "记到留白里", "整理我的知识库", "search my notes", "save this to my notes". Keywords: 留白, Liubai, 笔记, 知识库, 草稿, 标签, 双链.`

// agentTestSkill is the SKILL.md that has an agent run command. The
// description is in single quotes: a plain YAML value may not hold ": ".
func agentTestSkill(command string) string {
	return "---\nname: liubai\ndescription: '" + agentTestDescription + "'\n---\n\n# Liubai\n\n" +
		"Liubai keeps the user's notes. Before anything else, run\n\n    " + command + " skill\n\n" +
		"and follow the guide it prints. Always run the command exactly as written above.\n"
}

// agentTestInstaller installs for Liubai 0.8.0 on macOS into a home folder of
// the test's own, which holds the folders named, such as ".claude".
func agentTestInstaller(t *testing.T, folders ...string) agentInstaller {
	t.Helper()
	home := t.TempDir()
	for _, f := range folders {
		if err := os.MkdirAll(filepath.Join(home, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return agentInstaller{Home: home, Exe: agentTestApp, GOOS: "darwin", Version: "0.8.0"}
}

// agentTestPlaces are where the installer writes in i's home folder: the sh
// launcher, and the skill folders of Claude Code and Codex.
func agentTestPlaces(i agentInstaller) (launcher, claude, codex string) {
	return filepath.Join(i.Home, ".local", "bin", "liubai"),
		filepath.Join(i.Home, ".claude", "skills", "liubai"),
		filepath.Join(i.Home, ".agents", "skills", "liubai")
}

// agentTestShWord is how a skill names the sh launcher at path. A path of
// this system is a plain word of sh but on Windows, whose paths have
// backslashes: the tests install for macOS there too.
func agentTestShWord(path string) string {
	if runtime.GOOS == "windows" {
		return shWord(path)
	}
	return path
}

// agentTestRead is the content of the file at path.
func agentTestRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// agentTestWrite puts content at path, making the folders on the way.
func agentTestWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// agentTestGone fails the test when anything is at path.
func agentTestGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is there (%v)", path, err)
	}
}

// agentTestNames are the names in the folder dir.
func agentTestNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// agentTestTree is everything under root: a folder as "/", a file as its
// content.
func agentTestTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || e.IsDir() {
			tree[rel] = "/"
			return err
		}
		b, err := os.ReadFile(path)
		tree[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// agentTestSymlink makes a link at link to target, or skips the test where
// the system does not let it.
func agentTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

// agentTestUntouched runs Install, Refresh and Remove, and fails the test when
// one of them changes what is in the folder dir.
func agentTestUntouched(t *testing.T, i agentInstaller, dir string) {
	t.Helper()
	before := agentTestTree(t, dir)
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
		if after := agentTestTree(t, dir); !reflect.DeepEqual(after, before) {
			t.Errorf("%s changed %s: %q, was %q", step.name, dir, after, before)
		}
	}
}

func TestAgentInstallForDetectedAgents(t *testing.T) {
	i := agentTestInstaller(t, ".claude")
	launcher, claude, codex := agentTestPlaces(i)
	status, err := i.Install()
	if err != nil {
		t.Fatal(err)
	}
	want := "#!/bin/sh\n# " + agentTestNote + "\nexec '" + agentTestApp + "' --cli \"$@\"\n"
	if got := agentTestRead(t, launcher); got != want {
		t.Errorf("launcher:\n%s\nwant:\n%s", got, want)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(launcher); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("launcher mode: %v, %v; want 0755", info.Mode(), err)
		}
	}
	// The skill runs the launcher, by its whole path, which needs no quotes.
	skill := agentTestRead(t, filepath.Join(claude, "SKILL.md"))
	if want := agentTestSkill(agentTestShWord(launcher)); skill != want {
		t.Errorf("Claude Code's skill:\n%s\nwant:\n%s", skill, want)
	}
	// Agents read its front matter as YAML.
	front, _, _ := strings.Cut(strings.TrimPrefix(skill, "---\n"), "\n---\n")
	var meta struct{ Name, Description string }
	if err := yaml.Unmarshal([]byte(front), &meta); err != nil || meta.Name != "liubai" || meta.Description != agentTestDescription {
		t.Errorf("front matter as YAML: %+v, %v", meta, err)
	}
	if got := agentTestRead(t, filepath.Join(claude, ".liubai-managed")); got != "0.8.0" {
		t.Errorf("the skill's mark says %q, want 0.8.0", got)
	}
	// What was written went in place whole: nothing is left beside it.
	if got := agentTestNames(t, claude); !slices.Equal(got, []string{".liubai-managed", "SKILL.md"}) {
		t.Errorf("the skill's folder holds %q", got)
	}
	if got := agentTestNames(t, filepath.Dir(launcher)); !slices.Equal(got, []string{"liubai"}) {
		t.Errorf("the launcher's folder holds %q", got)
	}
	// Codex is not there: nothing of it is made.
	agentTestGone(t, filepath.Join(i.Home, ".agents"))
	if want := (AgentInstallStatus{Command: launcher, Agents: []string{"Claude Code"}}); !reflect.DeepEqual(status, want) {
		t.Errorf("status %+v, want %+v", status, want)
	}
	if got := i.Status(); !reflect.DeepEqual(got, status) {
		t.Errorf("Status() = %+v, Install gave %+v", got, status)
	}

	// Codex comes later: installing again gives it the skill too, making the
	// folder it reads skills from.
	if err := os.Mkdir(filepath.Join(i.Home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if status, err = i.Install(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, filepath.Join(codex, "SKILL.md")), agentTestSkill(agentTestShWord(launcher)); got != want {
		t.Errorf("Codex's skill:\n%s\nwant:\n%s", got, want)
	}
	if !slices.Equal(status.Agents, []string{"Claude Code", "Codex"}) || status.Command != launcher || status.CommandTaken != "" {
		t.Errorf("status %+v, want both agents", status)
	}
}

// Installing and removing go through the desktop, which lets agents in and
// turns them away with them.
func TestAgentInstallTurnsAgentsOnAndRemoveOff(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := &Desktop{w: agentTestWorkspace(t), agentHome: home, agentExe: agentTestApp}
	launcher, claude, _ := agentTestPlaces(agentInstaller{Home: home})
	status, err := d.installAgent()
	if err != nil || !d.w.AgentEnabled() || !slices.Equal(status.Agents, []string{"Claude Code"}) {
		t.Fatalf("install: %+v, %v; agents let in: %v", status, err, d.w.AgentEnabled())
	}
	if got := agentTestRead(t, launcher); !strings.Contains(got, "exec '"+agentTestApp+"' --cli") {
		t.Errorf("launcher:\n%s", got)
	}
	if err := d.removeAgent(); err != nil || d.w.AgentEnabled() {
		t.Fatalf("remove: %v; agents let in: %v", err, d.w.AgentEnabled())
	}
	agentTestGone(t, launcher)
	agentTestGone(t, claude)

	// Agents are turned away first: when that cannot be saved, nothing is
	// removed and they are still let in.
	if _, err := d.installAgent(); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(d.w.root, "workspace.json")
	if err := os.RemoveAll(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(index, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := d.removeAgent(); err == nil {
		t.Fatal("removed with a setting that could not be saved")
	}
	if !d.w.AgentEnabled() {
		t.Error("agents were turned away though that could not be saved")
	}
	agentTestRead(t, launcher)
	agentTestRead(t, filepath.Join(claude, "SKILL.md"))
}

func TestAgentInstallLeavesForeignFiles(t *testing.T) {
	t.Run("launcher", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude")
		launcher, claude, _ := agentTestPlaces(i)
		const theirs = "#!/bin/sh\n# another liubai\nexec /opt/liubai/bin/liubai \"$@\"\n"
		agentTestWrite(t, launcher, theirs)
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if got := agentTestRead(t, launcher); got != theirs {
			t.Errorf("the other program's launcher became:\n%s", got)
		}
		if status.Command != "" || status.CommandTaken != launcher {
			t.Errorf("status %+v, want the launcher's place taken", status)
		}
		// The skill runs Liubai's program itself, whose path needs no quotes.
		if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill(agentTestApp+" --cli"); got != want {
			t.Errorf("skill:\n%s\nwant:\n%s", got, want)
		}
		// Starting Liubai leaves it alone too.
		if err := i.Refresh(); err != nil {
			t.Fatal(err)
		}
		if got := agentTestRead(t, launcher); got != theirs {
			t.Errorf("starting rewrote the other program's launcher:\n%s", got)
		}
	})
	t.Run("skill", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude")
		_, claude, _ := agentTestPlaces(i)
		const theirs = "---\nname: liubai\ndescription: the user's own\n---\n"
		agentTestWrite(t, filepath.Join(claude, "SKILL.md"), theirs)
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if err := i.Refresh(); err != nil {
			t.Fatal(err)
		}
		if got := agentTestRead(t, filepath.Join(claude, "SKILL.md")); got != theirs {
			t.Errorf("the user's skill became:\n%s", got)
		}
		agentTestGone(t, filepath.Join(claude, ".liubai-managed"))
		if slices.Contains(status.Agents, "Claude Code") || slices.Contains(i.Status().Agents, "Claude Code") {
			t.Errorf("status %+v lists the user's skill as Liubai's", status)
		}
	})
}

// A skill folder that is a link is not Liubai's, wherever it leads. A skills
// folder may be a link, as dotfiles make them, but Liubai writes and deletes
// through it only when it leads into the home folder.
func TestAgentSkillFoldersBehindLinks(t *testing.T) {
	t.Run("skill folder", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude")
		_, claude, _ := agentTestPlaces(i)
		elsewhere := filepath.Join(t.TempDir(), "liubai")
		agentTestWrite(t, filepath.Join(elsewhere, "SKILL.md"), "elsewhere")
		agentTestWrite(t, filepath.Join(elsewhere, ".liubai-managed"), "0.1.0")
		agentTestSymlink(t, elsewhere, claude)
		before := agentTestTree(t, elsewhere)
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if err := i.Refresh(); err != nil {
			t.Fatal(err)
		}
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(claude); err != nil || info.Mode().Type() != fs.ModeSymlink {
			t.Errorf("the link is gone or changed: %v", err)
		}
		if after := agentTestTree(t, elsewhere); !reflect.DeepEqual(after, before) {
			t.Errorf("what the link leads to changed: %q, was %q", after, before)
		}
		if len(status.Agents) != 0 {
			t.Errorf("status %+v lists a skill behind a link", status)
		}
	})
	t.Run("skills folder in the home folder", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude", "dotfiles/claude-skills")
		_, claude, _ := agentTestPlaces(i)
		agentTestSymlink(t, filepath.Join(i.Home, "dotfiles", "claude-skills"), filepath.Dir(claude))
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(status.Agents, []string{"Claude Code"}) {
			t.Errorf("status %+v, want Claude Code's skill installed through the link", status)
		}
		agentTestRead(t, filepath.Join(i.Home, "dotfiles", "claude-skills", "liubai", "SKILL.md"))
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		agentTestGone(t, filepath.Join(i.Home, "dotfiles", "claude-skills", "liubai"))
		if info, err := os.Lstat(filepath.Dir(claude)); err != nil || info.Mode().Type() != fs.ModeSymlink {
			t.Errorf("the link to the skills folder is gone or changed: %v", err)
		}
	})
	t.Run("skills folder out of the home folder", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude")
		_, claude, _ := agentTestPlaces(i)
		shared := t.TempDir()
		agentTestSymlink(t, shared, filepath.Dir(claude))
		logged := &agentTestLog{}
		defer log.SetOutput(log.Writer())
		log.SetOutput(logged)
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if names := agentTestNames(t, shared); len(names) != 0 || len(status.Agents) != 0 {
			t.Errorf("installed out of the home folder: %q, status %+v", names, status)
		}
		// The page only shows the agent missing; the log says why.
		if got := logged.String(); !strings.Contains(got, "Claude Code") || !strings.Contains(got, filepath.Dir(claude)) {
			t.Errorf("the log = %q, want the agent skipped and its skills folder", got)
		}
		// A skill of Liubai's there, as another user's Liubai may have put it,
		// is not this one's to delete.
		agentTestWrite(t, filepath.Join(shared, "liubai", "SKILL.md"), "another user's")
		agentTestWrite(t, filepath.Join(shared, "liubai", ".liubai-managed"), "0.8.0")
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		if got := agentTestRead(t, filepath.Join(shared, "liubai", "SKILL.md")); got != "another user's" {
			t.Errorf("the skill out of the home folder became %q", got)
		}
	})
}

// A launcher's folder that a link leads out of the home folder holds no
// launcher of this Liubai's: one there, as another user's Liubai may have put
// it, is neither rewritten nor deleted, and the skills run Liubai's program
// itself.
func TestAgentInstallLeavesLaunchersOutOfHome(t *testing.T) {
	for _, linked := range []string{".local", filepath.Join(".local", "bin")} {
		t.Run(linked, func(t *testing.T) {
			i := agentTestInstaller(t, ".claude")
			launcher, claude, _ := agentTestPlaces(i)
			shared := t.TempDir()
			agentTestSymlink(t, shared, filepath.Join(i.Home, linked))
			// Through the link, the launcher's place is in shared.
			there, err := filepath.Rel(filepath.Join(i.Home, linked), launcher)
			if err != nil {
				t.Fatal(err)
			}
			there = filepath.Join(shared, there)
			taken := AgentInstallStatus{CommandTaken: launcher, Agents: []string{"Claude Code"}}
			status, err := i.Install()
			if err != nil {
				t.Fatal(err)
			}
			if names := agentTestNames(t, shared); len(names) != 0 {
				t.Errorf("installed out of the home folder: %q", names)
			}
			if !reflect.DeepEqual(status, taken) {
				t.Errorf("status %+v, want %+v", status, taken)
			}
			if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill(i.Exe+" --cli"); got != want {
				t.Errorf("the skill:\n%s\nwant:\n%s", got, want)
			}

			agentTestWrite(t, there, "#!/bin/sh\n# "+agentTestNote+"\nexec '/Users/b/Applications/Liubai.app/Contents/MacOS/Liubai' --cli \"$@\"\n")
			agentTestUntouched(t, i, shared)
			if got := i.Status(); got.Command != "" || got.CommandTaken != launcher {
				t.Errorf("status %+v, want the launcher's place taken", got)
			}
		})
	}
	// A link that leads nowhere may come to lead anywhere: its place is taken
	// too, and nothing is made where it points.
	t.Run("link to nothing", func(t *testing.T) {
		i := agentTestInstaller(t)
		launcher, _, _ := agentTestPlaces(i)
		nowhere := filepath.Join(t.TempDir(), "bin")
		agentTestSymlink(t, nowhere, filepath.Dir(launcher))
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if status.Command != "" || status.CommandTaken != launcher {
			t.Errorf("status %+v, want the launcher's place taken", status)
		}
		agentTestGone(t, nowhere)
	})
}

// agentRealPath follows symbolic links as filepath.EvalSymlinks does, and
// fails where it fails. It follows Windows junctions besides, which
// TestAgentInstallThroughJunctions checks on Windows.
func TestAgentInstallFollowsLinksAsEvalSymlinks(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"a/b/c", "a/skills2", "d/e", "d/skills2"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"abs":      filepath.Join(root, "a", "b"),      // absolute
		"d/rel":    filepath.Join("..", "a", "b", "c"), // relative, up and down
		"d/chain":  filepath.Join("..", "abs"),         // to a link
		"d/e/deep": filepath.Join("..", "chain", "c"),  // through a link to a link
		"loop1":    "loop2",
		"loop2":    "loop1",
		"dangling": "missing",
		// A ".." after a link goes up from where the link leads: d/up is a,
		// and d/up2 a/skills2, not d/skills2 as the words read.
		"d/x":   filepath.Join(root, "a", "b"),
		"d/up":  filepath.FromSlash("x/.."),
		"d/up2": filepath.FromSlash("x/../skills2"),
	} {
		agentTestSymlink(t, target, filepath.Join(root, link))
	}
	for _, p := range []string{".", "abs", "abs/c", "d/rel", "d/chain", "d/chain/c", "d/e/deep", "loop1", "dangling", "abs/missing", "d/chain/missing", "d/up", "d/up2"} {
		path := filepath.Join(root, p)
		want, wantErr := filepath.EvalSymlinks(path)
		got, err := agentRealPath(path)
		if got != want || (err == nil) != (wantErr == nil) {
			t.Errorf("agentRealPath(%s) = %q, %v; EvalSymlinks gives %q, %v", p, got, err, want, wantErr)
		}
		// agentRealPath ends with EvalSymlinks, which spells the names as on
		// disk on Windows, and elsewhere would follow what agentResolve did
		// not: agentResolve must follow every link itself.
		if runtime.GOOS != "windows" {
			if got, err := agentResolve(path); got != want || (err == nil) != (wantErr == nil) {
				t.Errorf("agentResolve(%s) = %q, %v; EvalSymlinks gives %q, %v", p, got, err, want, wantErr)
			}
		}
	}
}

// A ".." in a link's target, after another link, goes up from where that
// link leads, as the system takes it. A skills or launcher folder reached so
// is out of the home folder, though the same words read as text name a
// folder in it: nothing there is written or deleted.
func TestAgentInstallFollowsDotDotAfterLinks(t *testing.T) {
	// Install logs the skills folder it leaves out, as it should here.
	defer log.SetOutput(log.Writer())
	log.SetOutput(io.Discard)
	for _, tc := range []struct {
		name, folder string
		theirs       map[string]string // what another user's Liubai put there
	}{
		{"skills folder", ".claude/skills", map[string]string{
			"liubai/SKILL.md":        "another user's",
			"liubai/.liubai-managed": "0.7.0",
		}},
		{"launcher folder", ".local/bin", map[string]string{
			"liubai": "#!/bin/sh\n# " + agentTestNote + "\nexec '/Users/b/Applications/Liubai.app/Contents/MacOS/Liubai' --cli \"$@\"\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := agentTestInstaller(t, ".claude")
			launcher, _, _ := agentTestPlaces(i)
			out := t.TempDir()
			folder := filepath.Join(i.Home, filepath.FromSlash(tc.folder))
			other := filepath.Base(folder) + "2"
			// x leads out of the home folder, to out/a/b; the folder leads to
			// x/../<other>: out/a/<other>, which <folder>/../<other> is not.
			agentTestSymlink(t, filepath.Join(out, "a", "b"), filepath.Join(filepath.Dir(folder), "x"))
			for _, dir := range []string{filepath.Join(out, "a", "b"), filepath.Join(filepath.Dir(folder), other)} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for name, content := range tc.theirs {
				agentTestWrite(t, filepath.Join(out, "a", other, filepath.FromSlash(name)), content)
			}
			agentTestSymlink(t, filepath.FromSlash("x/../"+other), folder)
			agentTestUntouched(t, i, out)
			if _, err := i.Install(); err != nil {
				t.Fatal(err)
			}
			status := i.Status()
			if tc.folder == ".claude/skills" && len(status.Agents) != 0 {
				t.Errorf("status %+v lists the skill out of the home folder", status)
			}
			if tc.folder == ".local/bin" && (status.Command != "" || status.CommandTaken != launcher) {
				t.Errorf("status %+v, want the launcher's place taken", status)
			}
		})
	}
	// The other way round: x/../../../out leads, as the system goes, from x
	// deep in the home folder up to a folder in it, and, as text, out of it.
	// Should the system take the text's way, as Windows may, Liubai cannot
	// tell where writing there goes, and writes nothing. Either way, what is
	// out of the home folder stays as it was.
	t.Run("up past the home folder as text", func(t *testing.T) {
		base := t.TempDir()
		i := agentTestInstaller(t)
		i.Home = filepath.Join(base, "home")
		for _, dir := range []string{"dotfiles/a/b/c", "dotfiles/out", ".claude"} {
			if err := os.MkdirAll(filepath.Join(i.Home, filepath.FromSlash(dir)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		agentTestSymlink(t, filepath.Join(i.Home, "dotfiles", "a", "b", "c"), filepath.Join(i.Home, ".claude", "x"))
		agentTestSymlink(t, filepath.FromSlash("x/../../../out"), filepath.Join(i.Home, ".claude", "skills"))
		theirs := filepath.Join(base, "out")
		agentTestWrite(t, filepath.Join(theirs, "liubai", "SKILL.md"), "another user's")
		agentTestWrite(t, filepath.Join(theirs, "liubai", ".liubai-managed"), "0.7.0")
		agentTestUntouched(t, i, theirs)
	})
}

func TestAgentSkillQuotesOnlyWhenNeeded(t *testing.T) {
	i := agentTestInstaller(t, ".claude")
	i.Exe = "/Users/a/My Apps/Liubai.app/Contents/MacOS/Liubai"
	launcher, claude, _ := agentTestPlaces(i)
	agentTestWrite(t, launcher, "#!/bin/sh\necho another program\n")
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill("'/Users/a/My Apps/Liubai.app/Contents/MacOS/Liubai' --cli"); got != want {
		t.Errorf("skill:\n%s\nwant:\n%s", got, want)
	}
	// The launcher always quotes the program, a ' of its path written '\''.
	i = agentTestInstaller(t)
	i.Exe = "/Users/o'neil/Applications/Liubai.app/Contents/MacOS/Liubai"
	launcher, _, _ = agentTestPlaces(i)
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, launcher), "#!/bin/sh\n# "+agentTestNote+"\nexec '/Users/o'\\''neil/Applications/Liubai.app/Contents/MacOS/Liubai' --cli \"$@\"\n"; got != want {
		t.Errorf("launcher:\n%s\nwant:\n%s", got, want)
	}

	// sh: Claude Code everywhere, and Codex off Windows.
	for _, tc := range []struct{ path, want string }{
		{"/Users/a/.local/bin/liubai", "/Users/a/.local/bin/liubai"},
		{"C:/Users/张三/.local/bin/liubai", "C:/Users/张三/.local/bin/liubai"},
		{"/Users/a/My Apps/Liubai", "'/Users/a/My Apps/Liubai'"},
		{"/Users/o'neil/bin/liubai", `'/Users/o'\''neil/bin/liubai'`},
		{"/Users/a/$HOME/liubai", "'/Users/a/$HOME/liubai'"},
		{"/opt/[x]*/liubai", "'/opt/[x]*/liubai'"},
		{"C:/Users/RUNNER~1/liubai", "'C:/Users/RUNNER~1/liubai'"}, // ~ is a pattern in zsh's extended globs
	} {
		if got := shWord(tc.path); got != tc.want {
			t.Errorf("shWord(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
	// PowerShell: Codex on Windows.
	for _, tc := range []struct{ path, want string }{
		{`C:\Users\a\AppData\Local\Programs\Liubai\liubai-cli.exe`, `C:\Users\a\AppData\Local\Programs\Liubai\liubai-cli.exe`},
		{`C:\Users\张三\AppData\Local\Programs\Liubai\liubai-cli.exe`, `C:\Users\张三\AppData\Local\Programs\Liubai\liubai-cli.exe`},
		{`C:\Users\a b\AppData\Local\Programs\Liubai\liubai-cli.exe`, `& 'C:\Users\a b\AppData\Local\Programs\Liubai\liubai-cli.exe'`},
		{`C:\Users\o'neil\AppData\Local\Programs\Liubai\liubai-cli.exe`, `& 'C:\Users\o''neil\AppData\Local\Programs\Liubai\liubai-cli.exe'`},
		{`C:\Users\o’neil\AppData\Local\Programs\Liubai\liubai-cli.exe`, `& 'C:\Users\o’’neil\AppData\Local\Programs\Liubai\liubai-cli.exe'`},
		{`C:\Users\a,b\AppData\Local\Programs\Liubai\liubai-cli.exe`, `& 'C:\Users\a,b\AppData\Local\Programs\Liubai\liubai-cli.exe'`},
		{`C:\Users\$a\AppData\Local\Programs\Liubai\liubai-cli.exe`, `& 'C:\Users\$a\AppData\Local\Programs\Liubai\liubai-cli.exe'`},
	} {
		if got := psWord(tc.path); got != tc.want {
			t.Errorf("psWord(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestAgentRefreshUpdatesOnlyOlderManagedSkills(t *testing.T) {
	i := agentTestInstaller(t, ".claude", ".codex")
	launcher, claude, codex := agentTestPlaces(i)
	i.Version = "0.7.0"
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	// A newer Liubai wrote Codex's skill since.
	agentTestWrite(t, filepath.Join(codex, "SKILL.md"), "from 0.9.0")
	agentTestWrite(t, filepath.Join(codex, ".liubai-managed"), "0.9.0")
	agentTestWrite(t, filepath.Join(claude, "SKILL.md"), "from 0.7.0")

	// Liubai 0.8.0 starts, from another place.
	i.Version = "0.8.0"
	i.Exe = "/Users/a/Applications/Liubai.app/Contents/MacOS/Liubai"
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, launcher), "#!/bin/sh\n# "+agentTestNote+"\nexec '"+i.Exe+"' --cli \"$@\"\n"; got != want {
		t.Errorf("launcher:\n%s\nwant:\n%s", got, want)
	}
	if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill(agentTestShWord(launcher)); got != want {
		t.Errorf("the older skill:\n%s\nwant:\n%s", got, want)
	}
	if got := agentTestRead(t, filepath.Join(claude, ".liubai-managed")); got != "0.8.0" {
		t.Errorf("the older skill's mark says %q, want 0.8.0", got)
	}
	if got := agentTestRead(t, filepath.Join(codex, "SKILL.md")); got != "from 0.9.0" {
		t.Errorf("the newer skill became:\n%s", got)
	}
	if got := agentTestRead(t, filepath.Join(codex, ".liubai-managed")); got != "0.9.0" {
		t.Errorf("the newer skill's mark says %q, want 0.9.0", got)
	}

	// A skill of this version that says what Install would is not written
	// again; one that says something else is.
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(claude, "SKILL.md"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(claude, "SKILL.md")); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("a skill that says what Install would was written again (%v)", err)
	}
	agentTestWrite(t, filepath.Join(claude, "SKILL.md"), "edited")
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill(agentTestShWord(launcher)); got != want {
		t.Errorf("a skill of this version that says something else became:\n%s\nwant:\n%s", got, want)
	}

	// A skill the user deleted stays deleted, though its agent is there. The
	// launcher comes back: the skills left run it.
	if err := os.RemoveAll(claude); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, claude)
	agentTestRead(t, launcher)
	if got := i.Status(); !reflect.DeepEqual(got, AgentInstallStatus{Command: launcher, Agents: []string{"Codex"}}) {
		t.Errorf("status %+v", got)
	}
}

// A skill of this version follows what it should run: Liubai's program,
// wherever Liubai has moved, while another program holds the launcher's place,
// and the launcher once it is Liubai's again.
func TestAgentRefreshRewritesChangedSkills(t *testing.T) {
	i := agentTestInstaller(t, ".claude")
	launcher, claude, _ := agentTestPlaces(i)
	const theirs = "#!/bin/sh\necho another program\n"
	agentTestWrite(t, launcher, theirs)
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(claude, "SKILL.md")
	i.Exe = "/Users/a/Applications/Liubai.app/Contents/MacOS/Liubai"
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, skill), agentTestSkill(i.Exe+" --cli"); got != want {
		t.Errorf("after Liubai moved, the skill:\n%s\nwant:\n%s", got, want)
	}
	if got := agentTestRead(t, filepath.Join(claude, ".liubai-managed")); got != "0.8.0" {
		t.Errorf("the skill's mark says %q, want 0.8.0", got)
	}
	// The other program goes: the launcher is Liubai's again, and the skill
	// runs it.
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, skill), agentTestSkill(agentTestShWord(launcher)); got != want {
		t.Errorf("with Liubai's launcher back, the skill:\n%s\nwant:\n%s", got, want)
	}
	// Another program takes the launcher's place: the skill runs Liubai's
	// program again.
	agentTestWrite(t, launcher, theirs)
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, skill), agentTestSkill(i.Exe+" --cli"); got != want {
		t.Errorf("with the launcher taken, the skill:\n%s\nwant:\n%s", got, want)
	}
}

func TestAgentRefreshSkipsTranslocatedApp(t *testing.T) {
	i := agentTestInstaller(t, ".claude", ".codex")
	i.Version = "0.7.0"
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	before := agentTestTree(t, i.Home)
	// A newer Liubai that macOS runs from a temporary copy writes nothing: the
	// copy is gone once it quits.
	i.Version, i.Exe = "0.8.0", agentTestTranslocated
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if after := agentTestTree(t, i.Home); !reflect.DeepEqual(after, before) {
		t.Errorf("the home folder became\n%q\nwas\n%q", after, before)
	}
	// Nor into a home folder without Liubai's launcher.
	i = agentTestInstaller(t, ".claude")
	i.Exe = agentTestTranslocated
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := agentTestTree(t, i.Home); !reflect.DeepEqual(got, map[string]string{".": "/", ".claude": "/"}) {
		t.Errorf("the home folder became %q", got)
	}
}

func TestAgentRemoveDeletesOnlyOurs(t *testing.T) {
	i := agentTestInstaller(t, ".claude", ".codex")
	launcher, claude, codex := agentTestPlaces(i)
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(i.Home, ".claude", "skills", "other", "SKILL.md")
	agentTestWrite(t, other, "the user's own skill")
	if err := i.Remove(); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, launcher)
	agentTestGone(t, claude)
	agentTestGone(t, codex)
	if got := agentTestRead(t, other); got != "the user's own skill" {
		t.Errorf("the user's skill became %q", got)
	}
	if got := i.Status(); !reflect.DeepEqual(got, AgentInstallStatus{Agents: []string{}}) {
		t.Errorf("status after removing: %+v", got)
	}

	t.Run("foreign files", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude", ".codex")
		launcher, claude, codex := agentTestPlaces(i)
		const theirs = "#!/bin/sh\nexec /opt/liubai/bin/liubai \"$@\"\n"
		agentTestWrite(t, launcher, theirs)
		agentTestWrite(t, filepath.Join(codex, "SKILL.md"), "the user's own liubai skill")
		if _, err := i.Install(); err != nil {
			t.Fatal(err)
		}
		if err := i.Remove(); err != nil {
			t.Fatal(err)
		}
		if got := agentTestRead(t, launcher); got != theirs {
			t.Errorf("the other program's launcher became:\n%s", got)
		}
		if got := agentTestRead(t, filepath.Join(codex, "SKILL.md")); got != "the user's own liubai skill" {
			t.Errorf("the user's skill became %q", got)
		}
		agentTestGone(t, claude)
	})
}

// On Windows, Claude Code runs commands with Git Bash, which takes the sh
// launcher and C:/… paths, and Codex with PowerShell, which runs Liubai only
// through liubai-cli.exe beside Liubai.exe: without it, Codex gets no skill.
// No liubai.cmd is written.
func TestAgentInstallOnWindows(t *testing.T) {
	i := agentTestInstaller(t, ".claude", ".codex")
	i.GOOS = "windows"
	i.Exe = `C:\Users\a\AppData\Local\Programs\Liubai\Liubai.exe` // no liubai-cli.exe beside it
	sh, claude, codex := agentTestPlaces(i)
	status, err := i.Install()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := agentTestRead(t, sh), "#!/bin/sh\n# "+agentTestNote+"\nexec 'C:/Users/a/AppData/Local/Programs/Liubai/Liubai.exe' --cli \"$@\"\n"; got != want {
		t.Errorf("sh launcher:\n%s\nwant:\n%s", got, want)
	}
	agentTestGone(t, sh+".cmd")
	if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill(shWord(strings.ReplaceAll(sh, `\`, "/"))); got != want {
		t.Errorf("Claude Code's skill:\n%s\nwant:\n%s", got, want)
	}
	agentTestGone(t, codex)
	if want := (AgentInstallStatus{Command: sh, Agents: []string{"Claude Code"}}); !reflect.DeepEqual(status, want) {
		t.Errorf("status %+v, want %+v", status, want)
	}
	// Nor does Refresh bring Codex's skill up to date without the helper; but
	// Remove deletes it, as any skill of Liubai's.
	agentTestWrite(t, filepath.Join(codex, "SKILL.md"), "from 0.7.0")
	agentTestWrite(t, filepath.Join(codex, ".liubai-managed"), "0.7.0")
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := agentTestRead(t, filepath.Join(codex, "SKILL.md")); got != "from 0.7.0" {
		t.Errorf("Refresh wrote Codex's skill without the helper:\n%s", got)
	}
	if err := i.Remove(); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, sh)
	agentTestGone(t, claude)
	agentTestGone(t, codex)

	t.Run("launcher taken", func(t *testing.T) {
		i := agentTestInstaller(t, ".claude")
		i.GOOS = "windows"
		i.Exe = `C:\Program Files\50% Off\Liubai.exe`
		sh, claude, _ := agentTestPlaces(i)
		agentTestWrite(t, sh, "#!/bin/sh\necho another program\n")
		status, err := i.Install()
		if err != nil {
			t.Fatal(err)
		}
		if status.Command != "" || status.CommandTaken != sh {
			t.Errorf("status %+v, want the sh launcher taken", status)
		}
		if got, want := agentTestRead(t, filepath.Join(claude, "SKILL.md")), agentTestSkill("'C:/Program Files/50% Off/Liubai.exe' --cli"); got != want {
			t.Errorf("Claude Code's skill:\n%s\nwant:\n%s", got, want)
		}
	})
}

// Codex's skill on Windows names liubai-cli.exe, which adds --cli itself, as
// PowerShell takes a path: bare when it can, else in quotes after the call
// operator. It names neither liubai.cmd nor Liubai.exe, whether or not the
// launcher is Liubai's.
func TestAgentInstallNamesHelperForCodex(t *testing.T) {
	// The names as on disk: no ~ of a short name, which would need quotes.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, folder string }{
		{"bare", "Liubai"},
		{"with a space", "Liubai App"},
		{"with a quote", "O'Neil"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := agentTestInstaller(t, ".claude", ".codex")
			i.GOOS = "windows"
			i.Exe = filepath.Join(dir, tc.folder, "Liubai.exe")
			helper := filepath.Join(dir, tc.folder, "liubai-cli.exe")
			agentTestWrite(t, helper, "")
			want := helper
			if tc.name != "bare" {
				want = "& '" + strings.ReplaceAll(helper, "'", "''") + "'"
			}
			sh, _, codex := agentTestPlaces(i)
			status, err := i.Install()
			if err != nil {
				t.Fatal(err)
			}
			if got := agentTestRead(t, filepath.Join(codex, "SKILL.md")); got != agentTestSkill(want) {
				t.Errorf("Codex's skill:\n%s\nwant:\n%s", got, agentTestSkill(want))
			}
			if !slices.Equal(status.Agents, []string{"Claude Code", "Codex"}) {
				t.Errorf("status %+v, want both skills", status)
			}
			// Another program takes the launcher's place: Codex's skill stays.
			agentTestWrite(t, sh, "#!/bin/sh\necho another program\n")
			if err := i.Refresh(); err != nil {
				t.Fatal(err)
			}
			if got := agentTestRead(t, filepath.Join(codex, "SKILL.md")); got != agentTestSkill(want) {
				t.Errorf("with the launcher taken, Codex's skill:\n%s\nwant:\n%s", got, agentTestSkill(want))
			}
		})
	}
}

// Liubai wrote liubai.cmd on Windows before liubai-cli.exe. Install, Refresh
// and Remove delete the one it wrote; a liubai.cmd of another program stays,
// whatever Liubai does.
func TestAgentInstallDeletesOldBatchFile(t *testing.T) {
	const old = "@echo off\r\nrem " + agentTestNote + "\r\n\"C:\\Users\\a\\AppData\\Local\\Programs\\Liubai\\Liubai.exe\" --cli %*\r\n"
	i := agentTestInstaller(t)
	i.GOOS = "windows"
	i.Exe = `C:\Users\a\AppData\Local\Programs\Liubai\Liubai.exe`
	sh, _, _ := agentTestPlaces(i)
	cmd := sh + ".cmd"
	agentTestWrite(t, cmd, old)
	if _, err := i.Install(); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, cmd)
	agentTestWrite(t, cmd, old)
	if err := i.Refresh(); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, cmd)
	agentTestWrite(t, cmd, old)
	if err := i.Remove(); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, cmd)

	// keeps runs Install, Refresh and Remove with i, and checks after each
	// that the file at path still holds content.
	keeps := func(t *testing.T, i agentInstaller, path, content string) {
		t.Helper()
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
			if got := agentTestRead(t, path); got != content {
				t.Errorf("after %s, %s became %q", step.name, path, got)
			}
		}
	}
	const theirs = "@echo off\r\necho another program\r\n"
	agentTestWrite(t, cmd, theirs)
	keeps(t, i, cmd, theirs)
	if got := i.Status(); got.Command != "" || got.CommandTaken != "" {
		t.Errorf("status %+v names liubai.cmd", got)
	}
	// Liubai never wrote liubai.cmd off Windows: one there, even with
	// Liubai's note, is not this Liubai's to delete.
	t.Run("off Windows", func(t *testing.T) {
		i := agentTestInstaller(t)
		sh, _, _ := agentTestPlaces(i)
		agentTestWrite(t, sh+".cmd", old)
		keeps(t, i, sh+".cmd", old)
	})
}

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"0.7.3", "0.8.0", -1},
		{"0.10.0", "0.9.9", 1},
		{"", "0.1", -1},
		{"0.8.0", "0.8.0", 0},
		{"", "", 0},
		{"1.0", "1.0.0", 0},
		{"0.8", "0.8.1", -1},
		{"1.2.3", "1.2.10", -1},
	} {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		if got := compareVersions(tc.b, tc.a); got != -tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.b, tc.a, got, -tc.want)
		}
	}
}
