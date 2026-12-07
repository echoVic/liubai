package main

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// agentLauncherNote follows "# " or "rem " on the second line of each
// launcher Liubai writes. That line tells Liubai's launchers from files of
// the same name that belong to other programs.
const agentLauncherNote = "liubai-launcher: written by Liubai and rewritten each time it starts; edits are lost."

// agentManagedFile marks a skill folder as Liubai's. It holds the version of
// the Liubai that wrote the skill.
const agentManagedFile = ".liubai-managed"

// agentSkillDescription tells an agent when to use the skill, in the words
// the user may say it in, Chinese ones too, which are not to be translated.
// It stays on one line, where the marker that the i18n check skips can be.
const agentSkillDescription = `Use when the user wants to search, read, write down or organize notes in Liubai (留白), their Markdown notes app and personal knowledge base, e.g. "查一下我在留白里的笔记", "记到留白里", "整理我的知识库", "search my notes", "save this to my notes". Keywords: 留白, Liubai, 笔记, 知识库, 草稿, 标签, 双链.` // i18n-ignore

// agentSkillTemplate is the SKILL.md that Liubai installs, <command> standing
// for the command that the agent runs. The skill only sends the agent to the
// guide, which comes with the program and so is always the running Liubai's.
// The description is in single quotes: ": " may not appear in a plain YAML
// value.
const agentSkillTemplate = `---
name: liubai
description: '` + agentSkillDescription + `'
---

# Liubai

Liubai keeps the user's notes. Before anything else, run

    <command> skill

and follow the guide it prints. Always run the command exactly as written above.
`

// agentSkill is an agent that Liubai installs its skill for. The agent is
// there when its own folder in the home folder (Detect) is, and reads skills
// from Skills.
type agentSkill struct {
	Name, Detect, Skills string
	PowerShell           bool // on Windows it runs commands with PowerShell, not Git Bash
}

// agentSkills are the agents Liubai installs its skill for. Codex reads
// ~/.codex/skills too: one copy, in ~/.agents/skills, keeps it from listing
// the skill twice.
var agentSkills = []agentSkill{
	{Name: "Claude Code", Detect: ".claude", Skills: filepath.Join(".claude", "skills")},
	{Name: "Codex", Detect: ".codex", Skills: filepath.Join(".agents", "skills"), PowerShell: true},
}

// agentInstaller installs the liubai command and the agents' skills into the
// home folder Home, for the Liubai whose program is Exe, of version Version,
// on the system GOOS. It only ever changes or deletes what Liubai wrote, and
// only in the home folder once links are followed: a launcher whose second
// line is Liubai's note, and a skill folder (not a link) that holds Liubai's
// mark.
type agentInstaller struct {
	Home, Exe, GOOS, Version string
	Getenv                   func(string) string // the user's environment variables (os.Getenv); nil for none
}

// getenv is the value of the environment variable name, "" when it has none.
func (i agentInstaller) getenv(name string) string {
	if i.Getenv == nil {
		return ""
	}
	return i.Getenv(name)
}

// AgentInstallStatus is what the Agent page of the settings says of the
// installation.
type AgentInstallStatus struct {
	Command      string   `json:"command"`      // the launcher Liubai wrote; on Windows liubai.cmd, which a terminal runs
	CommandTaken string   `json:"commandTaken"` // a launcher's place that another program holds
	Agents       []string `json:"agents"`       // the agents with Liubai's skill: "Claude Code", "Codex"
}

// agentLauncher is a file of the liubai command, and what Liubai writes in it.
type agentLauncher struct{ path, content string }

// shLauncher is the liubai command as an sh script: for every shell off
// Windows, and for Git Bash on it.
func (i agentInstaller) shLauncher() agentLauncher {
	return agentLauncher{
		filepath.Join(i.Home, ".local", "bin", "liubai"),
		"#!/bin/sh\n# " + agentLauncherNote + "\nexec " + shQuote(i.shPath(i.Exe)) + " --cli \"$@\"\n",
	}
}

// cmdLauncher is the liubai command as a batch file, for PowerShell and cmd
// on Windows. A batch file has CRLF line ends.
func (i agentInstaller) cmdLauncher() agentLauncher {
	return agentLauncher{
		filepath.Join(i.Home, ".local", "bin", "liubai.cmd"),
		"@echo off\r\nrem " + agentLauncherNote + "\r\n\"" + i.cmdPath(i.Exe) + "\" --cli %*\r\n",
	}
}

// cmdPath is path as a batch file names it, with %% for each % of the path.
// cmd reads a batch file in the console's code page, which is rarely UTF-8,
// and puts the values of variables in after reading it. So a path with
// characters out of ASCII, as when the user's name is Chinese, is named
// through %LOCALAPPDATA%, where Liubai installs, or %USERPROFILE%, when the
// rest of it is ASCII. Any other such path is written as it is, in UTF-8,
// and reaches cmd whole only when the console's code page is UTF-8 (65001).
func (i agentInstaller) cmdPath(path string) string {
	if !agentASCII(path) {
		for _, name := range []string{"LOCALAPPDATA", "USERPROFILE"} {
			if rest, ok := windowsRel(i.getenv(name), path); ok && agentASCII(rest) {
				return "%" + name + `%\` + strings.ReplaceAll(rest, "%", "%%")
			}
		}
	}
	return strings.ReplaceAll(path, "%", "%%")
}

// windowsRel is what follows the folder dir in path, two Windows paths whose
// letters Windows compares regardless of case; ok is false when path is not
// in dir.
func windowsRel(dir, path string) (rest string, ok bool) {
	dir = strings.TrimRight(strings.ReplaceAll(dir, "/", `\`), `\`)
	path = strings.ReplaceAll(path, "/", `\`)
	if dir == "" || len(path) <= len(dir)+1 || path[len(dir)] != '\\' || !strings.EqualFold(path[:len(dir)], dir) {
		return "", false
	}
	return path[len(dir)+1:], true
}

// agentASCII reports whether s is all ASCII.
func agentASCII(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) < 0
}

// launchers are the files of the liubai command on this system, first the one
// a terminal runs.
func (i agentInstaller) launchers() []agentLauncher {
	if i.GOOS == "windows" {
		return []agentLauncher{i.cmdLauncher(), i.shLauncher()}
	}
	return []agentLauncher{i.shLauncher()}
}

// shPath is path as an sh script takes it here: C:/… on Windows, whose sh is
// Git Bash's.
func (i agentInstaller) shPath(path string) string {
	if i.GOOS == "windows" {
		return strings.ReplaceAll(path, `\`, "/")
	}
	return path
}

// launcherState tells what is in a launcher's place: nothing ("absent"), a
// launcher Liubai wrote ("ours"), or anything else ("taken"), which Liubai
// leaves alone. A link is never Liubai's, nor is what cannot be read, nor
// anything in a folder that a link leads out of the home folder to: another
// user's Liubai may have written it.
func (i agentInstaller) launcherState(path string) string {
	if !i.inHome(filepath.Dir(path)) {
		return "taken"
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "absent"
	case err != nil || !info.Mode().IsRegular():
		return "taken"
	}
	f, err := os.Open(path)
	if err != nil {
		return "taken"
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 512))
	lines := strings.SplitN(string(head), "\n", 3)
	if len(lines) > 1 && (strings.HasPrefix(lines[1], "# liubai-launcher") || strings.HasPrefix(lines[1], "rem liubai-launcher")) {
		return "ours"
	}
	return "taken"
}

// writeLauncher puts l in its place, unless it is there as it should be.
func writeLauncher(l agentLauncher) error {
	if b, err := os.ReadFile(l.path); err == nil && string(b) == l.content {
		return os.Chmod(l.path, 0o755) // a launcher that cannot be run is no command
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	// In one step: a launcher left half written would be no longer Liubai's.
	return atomicWrite(l.path, []byte(l.content), 0o755)
}

// command is what the skill of agent a has it run: the launcher when it is
// Liubai's, and Liubai's program with --cli otherwise. The path goes in quotes
// only when it must: Codex keeps the user's "always allow" for a command only
// when its name is not quoted (see the guide).
func (i agentInstaller) command(a agentSkill) string {
	if i.GOOS == "windows" && a.PowerShell {
		if l := i.cmdLauncher(); i.launcherState(l.path) == "ours" {
			return psWord(l.path)
		}
		return psWord(i.Exe) + " --cli"
	}
	if l := i.shLauncher(); i.launcherState(l.path) == "ours" {
		return shWord(i.shPath(l.path))
	}
	return shWord(i.shPath(i.Exe)) + " --cli"
}

// skillDir is the folder of agent a's skill, and whether Liubai may write and
// delete there. The skills folder may be a link, as dotfiles make them, but
// only to a folder in the home folder: Liubai writes and deletes nothing out
// of it.
func (i agentInstaller) skillDir(a agentSkill) (string, bool) {
	skills := filepath.Join(i.Home, a.Skills)
	return filepath.Join(skills, "liubai"), i.inHome(skills)
}

// inHome reports whether path is in the home folder once the links on the way
// are followed, Windows junctions too, as far as it exists: what does not
// exist yet, Liubai makes in the folder above it. A link that cannot be
// followed may lead anywhere, so out of it too.
func (i agentInstaller) inHome(path string) bool {
	home, ok := agentReal(i.Home)
	if !ok {
		return false
	}
	for {
		_, err := os.Lstat(path)
		if err == nil {
			break
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, fs.ErrNotExist) || parent == path {
			return false
		}
		path = parent
	}
	resolved, ok := agentReal(path)
	if !ok {
		return false
	}
	rel, err := filepath.Rel(home, resolved)
	return err == nil && filepath.IsLocal(rel)
}

// agentReal is agentRealPath(path), and whether it is where the system goes
// by path: it is not when the system follows a link otherwise than Liubai,
// as Windows may a ".." in a link's target, and then Liubai cannot tell
// where writing there goes.
func agentReal(path string) (string, bool) {
	resolved, err := agentRealPath(path)
	if err != nil {
		return "", false
	}
	there, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	here, err := os.Stat(resolved)
	return resolved, err == nil && os.SameFile(there, here)
}

// agentRealPath is path, an absolute path, with each link on the way
// followed: symbolic links, and the junctions of Windows (mklink /J), which Go
// reports as irregular files and filepath.EvalSymlinks leaves as they are.
// Like EvalSymlinks, it fails for a path that does not exist, and for a link
// it cannot follow.
func agentRealPath(path string) (string, error) {
	resolved, err := agentResolve(path)
	if err != nil {
		return "", err
	}
	// With no link left, EvalSymlinks only spells the names as they are on
	// disk: on Windows, in their case and long form, as the home folder's.
	return filepath.EvalSymlinks(resolved)
}

// agentResolve follows the links in path, an absolute path, one part at a
// time, as filepath.EvalSymlinks and the system do: a ".." goes up from where
// the parts before it lead, even when one of them is a link.
func agentResolve(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New(path + " is not an absolute path")
	}
	root := agentRootLen(path)
	dest, links := path[:root], 0
	for start, end := root, root; start < len(path); start = end {
		for start < len(path) && os.IsPathSeparator(path[start]) {
			start++
		}
		end = start
		for end < len(path) && !os.IsPathSeparator(path[end]) {
			end++
		}
		switch part := path[start:end]; part {
		case "", ".":
			continue
		case "..":
			dest = agentUp(dest, root)
			continue
		default:
			if !os.IsPathSeparator(dest[len(dest)-1]) {
				dest += string(filepath.Separator)
			}
			dest += part
		}
		info, err := os.Lstat(dest)
		if err != nil {
			return "", err
		}
		// A junction is irregular and no folder; a folder may be irregular
		// too, as OneDrive's are, and is no link.
		if mode := info.Mode(); mode&fs.ModeSymlink == 0 && (mode&fs.ModeIrregular == 0 || mode.IsDir()) {
			if !mode.IsDir() && end < len(path) {
				return "", errors.New(dest + " is not a folder")
			}
			continue
		}
		if links++; links > 255 {
			return "", errors.New(dest + ": too many links")
		}
		target, err := os.Readlink(dest)
		if err != nil {
			// The link is there, whatever err says: not fs.ErrNotExist.
			return "", errors.New(dest + " is a link that cannot be followed: " + err.Error())
		}
		// The rest of the path goes on from where the link leads.
		switch {
		case filepath.IsAbs(target):
			path = target + path[end:]
			root = agentRootLen(path)
			dest, end = path[:root], root
		case filepath.VolumeName(target) != "":
			// C:x is in the current folder of drive C:, which Liubai does not know.
			return "", errors.New(dest + " leads to " + target)
		case target != "" && os.IsPathSeparator(target[0]):
			// \x is on the link's drive.
			path = filepath.VolumeName(dest) + target + path[end:]
			root = agentRootLen(path)
			dest, end = path[:root], root
		default:
			path = target + path[end:]
			dest, end = agentUp(dest, root), 0
		}
	}
	return filepath.Clean(dest), nil
}

// agentRootLen is the length of the root of path, an absolute path: "/", or on
// Windows a volume and the separator after it, such as C:\.
func agentRootLen(path string) int {
	n := len(filepath.VolumeName(path))
	if n < len(path) && os.IsPathSeparator(path[n]) {
		n++
	}
	return n
}

// agentUp is the folder above dest, whose root is dest[:root]; the root's own
// is the root.
func agentUp(dest string, root int) string {
	i := len(dest) - 1
	for i >= root && !os.IsPathSeparator(dest[i]) {
		i--
	}
	return dest[:max(i, root)]
}

// managedSkill reports whether dir is a skill folder that Liubai wrote, a
// folder (not a link) holding Liubai's mark, and the version of the Liubai
// that wrote it: "" when the mark cannot be read, which makes it older than
// any.
func managedSkill(dir string) (version string, ok bool) {
	if info, err := os.Lstat(dir); err != nil || info.Mode().Type() != fs.ModeDir {
		return "", false
	}
	mark := filepath.Join(dir, agentManagedFile)
	if info, err := os.Lstat(mark); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	b, err := readLimited(mark, 64)
	if err != nil {
		return "", true
	}
	return strings.TrimSpace(string(b)), true
}

// writeSkill writes the skill of agent a: into a new folder when install is
// set and there is none, and over Liubai's own when an older Liubai wrote it,
// or this version did and it says something else, as when Liubai has moved
// since. A folder that is not Liubai's, and one a newer Liubai wrote, are left
// as they are.
func (i agentInstaller) writeSkill(a agentSkill, install bool) error {
	dir, ok := i.skillDir(a)
	if !ok {
		return nil
	}
	mark, file := filepath.Join(dir, agentManagedFile), filepath.Join(dir, "SKILL.md")
	skill := strings.Replace(agentSkillTemplate, "<command>", i.command(a), 1)
	version, managed := managedSkill(dir)
	_, err := os.Lstat(dir)
	switch {
	case install && errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		// Liubai's from now on, and older than any version until the skill
		// is written: a skill left half written is written again.
		if err := atomicWrite(mark, nil, 0o644); err != nil {
			return err
		}
	case !managed:
		return nil
	case compareVersions(version, i.Version) > 0:
		return nil
	case compareVersions(version, i.Version) == 0:
		if b, err := readLimited(file, int64(len(skill))); err == nil && string(b) == skill {
			return nil
		}
	}
	if err := atomicWrite(file, []byte(skill), 0o644); err != nil {
		return err
	}
	return atomicWrite(mark, []byte(i.Version), 0o644)
}

// ready is why the installer cannot work: it does not know the home folder,
// or, when it needs it, the program.
func (i agentInstaller) ready(program bool) error {
	switch {
	case !filepath.IsAbs(i.Home):
		return errors.New("the home folder is not known")
	case program && i.Exe == "":
		return errors.New("Liubai's program is not known")
	}
	return nil
}

// Install writes the liubai command, and the skill of each agent that is
// there, making the agent's skills folder if need be. A launcher's place
// that another program holds is left alone, and the skills run Liubai's
// program itself then. A skill folder that is not Liubai's is left alone too,
// and Liubai's own is rewritten unless it says what this Liubai would or a
// newer Liubai wrote it.
func (i agentInstaller) Install() (AgentInstallStatus, error) {
	if err := i.ready(true); err != nil {
		return AgentInstallStatus{Agents: []string{}}, err
	}
	for _, l := range i.launchers() {
		if i.launcherState(l.path) == "taken" {
			continue
		}
		if err := writeLauncher(l); err != nil {
			return i.Status(), err
		}
	}
	for _, a := range agentSkills {
		if info, err := os.Stat(filepath.Join(i.Home, a.Detect)); err != nil || !info.IsDir() {
			continue
		}
		if err := i.writeSkill(a, true); err != nil {
			return i.Status(), err
		}
	}
	return i.Status(), nil
}

// Refresh brings what Install wrote up to date as Liubai starts, since Liubai
// may have moved or been updated. It rewrites the launchers, unless another
// program holds their place, and Liubai's skills that do not say what this
// Liubai would, unless a newer Liubai wrote them; a skill the user deleted
// stays deleted. A Liubai that macOS runs from a temporary copy (App
// Translocation) writes nothing: the copy is gone once it quits.
func (i agentInstaller) Refresh() error {
	if strings.Contains(i.Exe, "/AppTranslocation/") {
		return nil
	}
	if err := i.ready(true); err != nil {
		return err
	}
	var errs []error
	for _, l := range i.launchers() {
		if i.launcherState(l.path) != "taken" {
			errs = append(errs, writeLauncher(l))
		}
	}
	for _, a := range agentSkills {
		errs = append(errs, i.writeSkill(a, false))
	}
	return errors.Join(errs...)
}

// Remove deletes the launchers and the skills that Liubai wrote, and nothing
// else: neither a file of the same name without Liubai's note, nor a skill
// folder without Liubai's mark, nor one out of the home folder.
func (i agentInstaller) Remove() error {
	if err := i.ready(false); err != nil {
		return err
	}
	var errs []error
	for _, l := range i.launchers() {
		if i.launcherState(l.path) == "ours" {
			errs = append(errs, os.Remove(l.path))
		}
	}
	for _, a := range agentSkills {
		if dir, ok := i.skillDir(a); ok {
			if _, managed := managedSkill(dir); managed {
				errs = append(errs, os.RemoveAll(dir))
			}
		}
	}
	return errors.Join(errs...)
}

// Status is what is installed now.
func (i agentInstaller) Status() AgentInstallStatus {
	s := AgentInstallStatus{Agents: []string{}}
	if i.ready(false) != nil {
		return s
	}
	for _, l := range i.launchers() {
		switch i.launcherState(l.path) {
		case "ours":
			s.Command = cmp.Or(s.Command, l.path)
		case "taken":
			s.CommandTaken = cmp.Or(s.CommandTaken, l.path)
		}
	}
	for _, a := range agentSkills {
		if dir, ok := i.skillDir(a); ok {
			if _, managed := managedSkill(dir); managed {
				s.Agents = append(s.Agents, a.Name)
			}
		}
	}
	return s
}

// compareVersions compares two versions such as 0.10.2 field by field, as
// numbers: -1 when a is older than b, 1 when it is newer, 0 when they are the
// same. No version ("") is older than any, and a missing field counts as 0.
func compareVersions(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return -1
	case b == "":
		return 1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for k := range max(len(as), len(bs)) {
		if c := cmp.Compare(versionField(as, k), versionField(bs, k)); c != 0 {
			return c
		}
	}
	return 0
}

// versionField is the kth field of a version as a number: the digits it
// starts with, 0 for none.
func versionField(fields []string, k int) int {
	if k >= len(fields) {
		return 0
	}
	digits := fields[k]
	if end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
		digits = digits[:end]
	}
	n, _ := strconv.Atoi(digits)
	return n
}

// shQuote is s in single quotes, one word for sh whatever it holds.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shWord is s as one word for sh: as it is when sh, bash and zsh take none of
// its characters for anything else, and in single quotes otherwise.
func shWord(s string) string {
	if agentPlain(s, "/._-:+@%,=") {
		return s
	}
	return shQuote(s)
}

// psWord is path as the command of a line of PowerShell: as it is when
// PowerShell takes none of its characters for anything else, and otherwise in
// single quotes after the call operator, each quote of the path doubled.
// PowerShell takes the typographic single quotes for quotes too.
func psWord(path string) string {
	if agentPlain(path, `\/._-:+`) {
		return path
	}
	var b strings.Builder
	for _, r := range path {
		b.WriteRune(r)
		if strings.ContainsRune("'‘’‚‛", r) {
			b.WriteRune(r)
		}
	}
	return "& '" + b.String() + "'"
}

// agentPlain reports whether s is only letters, digits and the punctuation in
// plain.
func agentPlain(s, plain string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(plain, r)
	}) < 0
}
