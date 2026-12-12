package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const agentTestDay = 24 * time.Hour

// agentTestBase is when the changes of a test start. It is recent enough that
// opening the workspace again does not purge them as old.
func agentTestBase() time.Time {
	return time.Now().Add(-time.Hour).Truncate(time.Millisecond)
}

// agentTestClock sets the time at which w records its changes and returns a
// function that moves it: at(d) is d after base.
func agentTestClock(w *Workspace, base time.Time) (at func(d time.Duration)) {
	at = func(d time.Duration) { w.now = func() time.Time { return base.Add(d) } }
	at(0)
	return at
}

// agentTestState is the state hash of a document titled 读书笔记 that holds
// content.
func agentTestState(content string) string {
	return agentStateHash(&Document{Title: "读书笔记", Content: content})
}

// agentTestChange is a change by agent to the document doc that takes it from
// the state with content before to the state with content after.
func agentTestChange(action, agent, doc, before, after string) agentChange {
	return agentChange{Agent: agent, Action: action, Docs: []agentChangeDoc{{
		ID: doc, Title: "读书笔记", Before: agentTestState(before), After: agentTestState(after),
	}}}
}

// agentTestRecord records c and fails the test when that does not work.
func agentTestRecord(t *testing.T, w *Workspace, c agentChange, before map[string]string) string {
	t.Helper()
	id, err := w.recordAgentChange(c, before)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// agentTestSameView compares two views, with their times as instants.
func agentTestSameView(a, b AgentChangeView) bool {
	time1, time2, undone1, undone2 := a.Time, b.Time, a.Undone, b.Undone
	a.Time, a.Undone, b.Time, b.Undone = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return a == b && time1.Equal(time2) && undone1.Equal(undone2)
}

func TestAgentChangeSurvivesReopen(t *testing.T) {
	w := agentTestWorkspace(t)
	id := agentTestRecord(t, w, agentTestChange("write", "Claude Code", "d1", "旧内容", "新内容"), map[string]string{"d1": "旧内容"})

	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.AgentChanges()
	if len(got) != 1 || got[0].ID != id || got[0].Agent != "Claude Code" || got[0].Action != "write" || got[0].Title != "读书笔记" {
		t.Fatalf("changes after reopening = %+v, want the write %s by Claude Code", got, id)
	}
	if before, ok := reopened.agentBefore(id, "d1"); !ok || before != "旧内容" {
		t.Fatalf("agentBefore = %q, %v, want the text before the change", before, ok)
	}
	if before, ok := reopened.agentBefore(id, "d2"); ok {
		t.Fatalf("agentBefore for a document the change did not keep = %q, want none", before)
	}
	if before, ok := reopened.agentBefore("no-such-change", "d1"); ok {
		t.Fatalf("agentBefore for a missing change = %q, want none", before)
	}
}

func TestAgentChangeIsStoredByTimeInPrivateFiles(t *testing.T) {
	w := agentTestWorkspace(t)
	base := agentTestBase()
	at := agentTestClock(w, base)
	first := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
	at(time.Second)
	second := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "b", "c"), map[string]string{"d1": "中间内容"})

	// The ID is the milliseconds and 8 random hex digits, so sorting the names
	// sorts the changes by time.
	if !regexp.MustCompile(`^\d{13}-[0-9a-f]{8}$`).MatchString(first) || !strings.HasPrefix(first, fmt.Sprintf("%013d-", base.UnixMilli())) {
		t.Fatalf("id = %q, want the milliseconds of the change, a dash and 8 hex digits", first)
	}
	if first >= second {
		t.Fatalf("ids %q and %q do not sort by time", first, second)
	}
	if got := w.agentLog[0].Time; got != base.UnixMilli() {
		t.Fatalf("time = %d, want %d, the clock of the workspace", got, base.UnixMilli())
	}

	meta := filepath.Join(w.root, "agent", first+".json")
	folder := filepath.Join(w.root, "agent", first)
	text := filepath.Join(folder, "d1.md")
	if b, err := os.ReadFile(text); err != nil || string(b) != "旧内容" {
		t.Fatalf("text before the change = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" { // Windows has no permission bits
		for path, want := range map[string]os.FileMode{meta: 0600, text: 0600, folder: 0700} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: mode %v, %v, want %v", path, info.Mode().Perm(), err, want)
			}
		}
	}
}

func TestAgentChangesExpireAfterThirtyDays(t *testing.T) {
	w := agentTestWorkspace(t)
	now := time.Now().Truncate(time.Millisecond)
	at := agentTestClock(w, now)
	ages := []struct {
		name string
		age  time.Duration
		kept bool
	}{
		{"31 days", 31 * agentTestDay, false},
		{"a millisecond over 30 days", 30*agentTestDay + time.Millisecond, false},
		{"30 days", 30 * agentTestDay, true},
		{"29 days", 29 * agentTestDay, true},
	}
	ids := make([]string, len(ages))
	for i, tc := range ages {
		at(-tc.age)
		ids[i] = agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": tc.name})
	}

	if err := purgeAgentChanges(w.root, now); err != nil {
		t.Fatal(err)
	}
	for i, tc := range ages {
		for _, path := range []string{filepath.Join(w.root, "agent", ids[i]+".json"), filepath.Join(w.root, "agent", ids[i])} {
			_, err := os.Stat(path)
			if tc.kept && err != nil || !tc.kept && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("an entry %s old: stat %s = %v, want it kept: %v", tc.name, filepath.Base(path), err, tc.kept)
			}
		}
	}
	if left := loadAgentChanges(w.root); len(left) != 2 || left[0].ID != ids[2] || left[1].ID != ids[3] {
		t.Fatalf("changes left = %+v, want the 30 and 29 days old", left)
	}
}

func TestAgentChangeOpeningTheWorkspacePurgesOldChanges(t *testing.T) {
	w := agentTestWorkspace(t)
	at := agentTestClock(w, time.Now().Truncate(time.Millisecond))
	at(-31 * agentTestDay)
	old := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
	at(-29 * agentTestDay)
	recent := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "b", "c"), map[string]string{"d1": "新内容"})

	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.AgentChanges(); len(got) != 1 || got[0].ID != recent {
		t.Fatalf("changes after reopening = %+v, want only %s", got, recent)
	}
	for _, path := range []string{filepath.Join(w.root, "agent", old+".json"), filepath.Join(w.root, "agent", old)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s of a change over 30 days old is still there: %v", filepath.Base(path), err)
		}
	}
}

func TestAgentChangesPurgeTriesAgainForWhatItCouldNotDelete(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits to stop a folder from being emptied")
	}
	w := agentTestWorkspace(t)
	now := time.Now().Truncate(time.Millisecond)
	at := agentTestClock(w, now)
	at(-40 * agentTestDay)
	stuck := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
	at(-35 * agentTestDay)
	old := agentTestRecord(t, w, agentTestChange("write", "Codex", "d2", "a", "b"), map[string]string{"d2": "旧内容"})

	folder := filepath.Join(w.root, "agent", stuck)
	if err := os.Chmod(folder, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0700) })
	if f, err := os.Create(filepath.Join(folder, "probe")); err == nil {
		f.Close()
		t.Skip("the folder can still be written to after chmod 0500, as it can be for root")
	}

	err := purgeAgentChanges(w.root, now)
	if err == nil {
		t.Error("purge reported no error although a folder could not be deleted")
	}
	// The entry it could not delete does not hold up the one after it...
	for _, path := range []string{filepath.Join(w.root, "agent", old+".json"), filepath.Join(w.root, "agent", old)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s of the second old entry is still there: %v", filepath.Base(path), err)
		}
	}
	// ...and keeps its file, which is how the next start finds it again. Without
	// the file, the texts left in the folder would never be purged.
	if _, err := os.Stat(filepath.Join(w.root, "agent", stuck+".json")); err != nil {
		t.Errorf("the entry whose texts could not be deleted lost its file: %v", err)
	}
}

func TestAgentAppendsMergeWhileUntouched(t *testing.T) {
	appendTo := func(agent, doc, before, after string) agentChange {
		return agentTestChange("append", agent, doc, before, after)
	}
	for _, tc := range []struct {
		name   string
		first  agentChange
		undone bool // the first change is undone before the second
		gap    time.Duration
		second agentChange
		merged bool
	}{
		{"the same agent appends again", appendTo("Claude Code", "d1", "s0", "s1"), false, 2 * time.Minute, appendTo("Claude Code", "d1", "s1", "s2"), true},
		{"just under ten minutes later", appendTo("Claude Code", "d1", "s0", "s1"), false, 10*time.Minute - time.Millisecond, appendTo("Claude Code", "d1", "s1", "s2"), true},
		{"ten minutes later", appendTo("Claude Code", "d1", "s0", "s1"), false, 10 * time.Minute, appendTo("Claude Code", "d1", "s1", "s2"), false},
		{"eleven minutes later", appendTo("Claude Code", "d1", "s0", "s1"), false, 11 * time.Minute, appendTo("Claude Code", "d1", "s1", "s2"), false},
		{"another agent", appendTo("Claude Code", "d1", "s0", "s1"), false, 2 * time.Minute, appendTo("Codex", "d1", "s1", "s2"), false},
		{"the user edited it in between", appendTo("Claude Code", "d1", "s0", "s1"), false, 2 * time.Minute, appendTo("Claude Code", "d1", "s9", "s2"), false},
		{"another document", appendTo("Claude Code", "d1", "s0", "s1"), false, 2 * time.Minute, appendTo("Claude Code", "d2", "s1", "s2"), false},
		{"after a rewrite", agentTestChange("write", "Claude Code", "d1", "s0", "s1"), false, 2 * time.Minute, appendTo("Claude Code", "d1", "s1", "s2"), false},
		{"a rewrite after an append", appendTo("Claude Code", "d1", "s0", "s1"), false, 2 * time.Minute, agentTestChange("write", "Claude Code", "d1", "s1", "s2"), false},
		{"after the first was undone", appendTo("Claude Code", "d1", "s0", "s1"), true, 2 * time.Minute, appendTo("Claude Code", "d1", "s1", "s2"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := agentTestWorkspace(t)
			at := agentTestClock(w, agentTestBase())
			firstDoc, secondDoc := tc.first.Docs[0].ID, tc.second.Docs[0].ID
			first := agentTestRecord(t, w, tc.first, map[string]string{firstDoc: "before the first"})
			if tc.undone {
				if err := w.markAgentUndone(first, w.now()); err != nil {
					t.Fatal(err)
				}
			}
			at(tc.gap)
			second := agentTestRecord(t, w, tc.second, map[string]string{secondDoc: "before the second"})

			entries := len(w.AgentChanges())
			if tc.merged {
				if second != first || entries != 1 {
					t.Fatalf("second change = %s with %d entries, want it merged into %s", second, entries, first)
				}
				if before, _ := w.agentBefore(first, firstDoc); before != "before the first" {
					t.Fatalf("text before the merged change = %q, want the one before the first append", before)
				}
				return
			}
			if second == first || entries != 2 {
				t.Fatalf("second change = %s with %d entries, want a new entry beside %s", second, entries, first)
			}
			if before, _ := w.agentBefore(second, secondDoc); before != "before the second" {
				t.Fatalf("text before the new entry = %q, want its own", before)
			}
		})
	}
}

func TestAgentAppendsKeepTheFirstBeforeText(t *testing.T) {
	w := agentTestWorkspace(t)
	base := agentTestBase()
	at := agentTestClock(w, base)
	first := agentTestRecord(t, w, agentTestChange("append", "Claude Code", "d1", "s0", "s1"), map[string]string{"d1": "s0 text"})
	at(9 * time.Minute)
	second := agentTestRecord(t, w, agentTestChange("append", "Claude Code", "d1", "s1", "s2"), map[string]string{"d1": "s1 text"})
	// Ten minutes count from the latest append, not from the first.
	at(18 * time.Minute)
	third := agentTestRecord(t, w, agentTestChange("append", "Claude Code", "d1", "s2", "s3"), map[string]string{"d1": "s2 text"})
	if second != first || third != first {
		t.Fatalf("ids = %s, %s, %s, want one entry for all three appends", first, second, third)
	}

	check := func(label string, w *Workspace) {
		t.Helper()
		got := w.AgentChanges()
		if len(got) != 1 || got[0].ID != first || got[0].Count != 3 || !got[0].Time.Equal(base.Add(18*time.Minute)) {
			t.Fatalf("%s: changes = %+v, want %s with 3 appends at the latest one", label, got, first)
		}
		if doc := w.agentLog[0].Docs[0]; doc.Before != agentTestState("s0") || doc.After != agentTestState("s3") {
			t.Fatalf("%s: states = %+v, want from before the first append to after the last", label, doc)
		}
		if before, ok := w.agentBefore(first, "d1"); !ok || before != "s0 text" {
			t.Fatalf("%s: text before = %q, %v, want the one before the first append", label, before, ok)
		}
	}
	check("in memory", w)
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	check("after reopening", reopened)

	// The entry goes on merging once the workspace is opened again, which needs
	// its latest time and state from the file.
	reopened.now = func() time.Time { return base.Add(19 * time.Minute) }
	if again := agentTestRecord(t, reopened, agentTestChange("append", "Claude Code", "d1", "s3", "s4"), map[string]string{"d1": "s3 text"}); again != first {
		t.Fatalf("append after reopening = %s, want it merged into %s", again, first)
	}
	if got := reopened.AgentChanges(); len(got) != 1 || got[0].Count != 4 {
		t.Fatalf("changes after the append = %+v, want %s with 4 appends", got, first)
	}

	// Only the first append kept a text: the merged ones add no file.
	if entries, err := os.ReadDir(filepath.Join(w.root, "agent")); err != nil || len(entries) != 2 {
		t.Fatalf("agent folder = %v, %v, want the entry and its folder", entries, err)
	}
	if entries, err := os.ReadDir(filepath.Join(w.root, "agent", first)); err != nil || len(entries) != 1 {
		t.Fatalf("folder of the entry = %v, %v, want the one text", entries, err)
	}
}

func TestAgentAppendsMergeOnlyIntoTheLatestChange(t *testing.T) {
	w := agentTestWorkspace(t)
	at := agentTestClock(w, agentTestBase())
	first := agentTestRecord(t, w, agentTestChange("append", "Claude Code", "d1", "s0", "s1"), map[string]string{"d1": "s0 text"})
	at(time.Minute)
	other := agentTestRecord(t, w, agentTestChange("write", "Claude Code", "d2", "t0", "t1"), map[string]string{"d2": "t0 text"})
	at(2 * time.Minute)
	// The document is as the first append left it, but another change came after.
	again := agentTestRecord(t, w, agentTestChange("append", "Claude Code", "d1", "s1", "s2"), map[string]string{"d1": "s1 text"})
	if again == first || again == other || len(w.AgentChanges()) != 3 {
		t.Fatalf("third change = %s with %d entries, want an entry of its own", again, len(w.AgentChanges()))
	}
	if before, _ := w.agentBefore(first, "d1"); before != "s0 text" {
		t.Fatalf("text before the first append = %q, want it unchanged", before)
	}
}

func TestAgentChangesListNewestFirst(t *testing.T) {
	w := agentTestWorkspace(t)
	if got := w.AgentChanges(); got == nil || len(got) != 0 {
		t.Fatalf("an empty log lists as %#v, want an empty slice that prints as []", got)
	}
	base := agentTestBase()
	at := agentTestClock(w, base)
	created := agentTestRecord(t, w, agentChange{Agent: "Codex", Action: "new", Docs: []agentChangeDoc{{ID: "d1", Title: "会议记录", Created: true, After: agentTestState("x")}}}, nil)
	at(time.Minute)
	renamed := agentTestRecord(t, w, agentChange{
		Agent: "Claude Code", Action: "rename", OldTitle: "草稿 3", NewTitle: "周报",
		Docs: []agentChangeDoc{{ID: "d2", Title: "周报"}, {ID: "d3", Title: "链接一"}, {ID: "d4", Title: "链接二"}},
	}, nil)
	at(2 * time.Minute)
	appended := agentTestRecord(t, w, agentTestChange("append", "Claude Code", "d1", "a", "b"), map[string]string{"d1": "a"})
	at(3 * time.Minute)
	deleted := agentTestRecord(t, w, agentChange{Action: "delete", Docs: []agentChangeDoc{{ID: "d5", Title: "旧稿", Trash: "20261206-143200-d5"}}}, nil)
	undone := base.Add(4 * time.Minute)
	if err := w.markAgentUndone(deleted, undone); err != nil {
		t.Fatal(err)
	}

	want := []AgentChangeView{
		{ID: deleted, Action: "delete", Title: "旧稿", Time: base.Add(3 * time.Minute), Undone: undone},
		{ID: appended, Agent: "Claude Code", Action: "append", Title: "读书笔记", Time: base.Add(2 * time.Minute), Count: 1},
		{ID: renamed, Agent: "Claude Code", Action: "rename", Title: "周报", OldTitle: "草稿 3", NewTitle: "周报", Time: base.Add(time.Minute), Links: 2},
		{ID: created, Agent: "Codex", Action: "new", Title: "会议记录", Time: base},
	}
	got := w.AgentChanges()
	if len(got) != len(want) {
		t.Fatalf("changes = %+v, want %d of them", got, len(want))
	}
	for i := range want {
		if !agentTestSameView(got[i], want[i]) {
			t.Errorf("change %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAgentChangeFileKeepsItsFormat(t *testing.T) {
	// A file outlives the version that wrote it, so its keys must not change.
	w := agentTestWorkspace(t)
	keys := func(id string) (entry, doc []string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(w.root, "agent", id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var file map[string]any
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(maps.Keys(file)), slices.Sorted(maps.Keys(file["docs"].([]any)[0].(map[string]any)))
	}

	full := agentTestRecord(t, w, agentChange{
		Agent: "Codex", Action: "rename", Count: 2, OldTitle: "草稿 3", NewTitle: "周报",
		Docs: []agentChangeDoc{{
			ID: "d1", Title: "周报", Path: "/a.md", Created: true, Trash: "20261206-143200-d1",
			BeforeTitle: "草稿 3", BeforeCustom: true, Before: "b", After: "a",
		}},
	}, nil)
	if err := w.markAgentUndone(full, time.Now()); err != nil {
		t.Fatal(err)
	}
	entry, doc := keys(full)
	if want := []string{"action", "agent", "count", "docs", "id", "newTitle", "oldTitle", "time", "undone"}; !slices.Equal(entry, want) {
		t.Errorf("keys of a full entry = %v, want %v", entry, want)
	}
	if want := []string{"after", "before", "beforeCustom", "beforeTitle", "created", "id", "path", "title", "trash"}; !slices.Equal(doc, want) {
		t.Errorf("keys of a full document = %v, want %v", doc, want)
	}

	minimal := agentTestRecord(t, w, agentChange{Action: "new", Docs: []agentChangeDoc{{ID: "d2"}}}, nil)
	entry, doc = keys(minimal)
	if want := []string{"action", "agent", "docs", "id", "time"}; !slices.Equal(entry, want) {
		t.Errorf("keys of a minimal entry = %v, want %v", entry, want)
	}
	if want := []string{"id", "title"}; !slices.Equal(doc, want) {
		t.Errorf("keys of a minimal document = %v, want %v", doc, want)
	}
}

func TestAgentChangeStateIsTitleAndContent(t *testing.T) {
	d := Document{Title: "周报", Content: "正文"}
	if got, want := agentStateHash(&d), digest([]byte("周报\x00正文")); got != want {
		t.Fatalf("agentStateHash = %s, want the digest of title, a NUL and content", got)
	}
	same := d
	same.Revision, same.Updated, same.Path = 7, 99, "/tmp/周报.md"
	if agentStateHash(&same) != agentStateHash(&d) {
		t.Error("the revision, time and path are not part of a state")
	}
	for name, other := range map[string]Document{
		"another title":   {Title: "周报二", Content: "正文"},
		"another content": {Title: "周报", Content: "正文二"},
		"a moved border":  {Title: "周", Content: "报\x00正文"},
	} {
		if agentStateHash(&other) == agentStateHash(&d) {
			t.Errorf("%s is the same state", name)
		}
	}
}

func TestAgentChangesSkipUnreadableEntries(t *testing.T) {
	w := agentTestWorkspace(t)
	id := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
	// None of these is a change this version can read. The two with a time of 1
	// ms after 1970 would be purged if it could, but none may be changed or
	// deleted.
	stray := map[string]string{
		"x.json":      "{",
		"wrong.json":  `{"id":"other","time":1,"agent":"Codex","action":"write","docs":[{"id":"d1","title":"t"}]}`,
		"nodocs.json": `{"id":"nodocs","time":1,"agent":"Codex","action":"write","docs":[]}`,
		"notes.txt":   "not a change",
	}
	for name, text := range stray {
		if err := os.WriteFile(filepath.Join(w.root, "agent", name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}

	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.AgentChanges(); len(got) != 1 || got[0].ID != id {
		t.Fatalf("changes = %+v, want only %s", got, id)
	}
	for name, text := range stray {
		if b, err := os.ReadFile(filepath.Join(w.root, "agent", name)); err != nil || string(b) != text {
			t.Errorf("%s = %q, %v, want it left alone", name, b, err)
		}
	}

	t.Run("a file without permission to read it", func(t *testing.T) {
		requireUnreadableMode(t)
		w := agentTestWorkspace(t)
		id := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
		locked := filepath.Join(w.root, "agent", id+".json")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(locked); err == nil {
			t.Skip("the file is still readable after chmod 0, as it is for root")
		}
		reopened, err := openWorkspace(w.root)
		if err != nil {
			t.Fatal(err)
		}
		if got := reopened.AgentChanges(); len(got) != 0 {
			t.Fatalf("changes = %+v, want none: the only file could not be read", got)
		}
		if _, err := os.Stat(locked); err != nil {
			t.Fatalf("the file that could not be read is gone: %v", err)
		}
	})
}

func TestAgentChangeIsNotKeptWhenItCannotBeWritten(t *testing.T) {
	change := agentTestChange("write", "Codex", "d1", "a", "b")
	t.Run("nowhere to keep the log", func(t *testing.T) {
		w := agentTestWorkspace(t)
		if err := os.WriteFile(filepath.Join(w.root, "agent"), []byte("a file, not a folder"), 0600); err != nil {
			t.Fatal(err)
		}
		if id, err := w.recordAgentChange(change, map[string]string{"d1": "旧内容"}); err == nil {
			t.Fatalf("recorded %s without a place to keep it", id)
		}
		if got := w.AgentChanges(); len(got) != 0 {
			t.Fatalf("the log lists %+v after the failure", got)
		}
	})
	t.Run("a text that cannot be written", func(t *testing.T) {
		w := agentTestWorkspace(t)
		// An ID with separators names a folder that does not exist.
		if id, err := w.recordAgentChange(change, map[string]string{"d1": "旧内容", "no/such/folder": "x"}); err == nil {
			t.Fatalf("recorded %s although a text could not be kept", id)
		}
		if entries, _ := os.ReadDir(filepath.Join(w.root, "agent")); len(entries) != 0 {
			t.Fatalf("the failed change left %v behind", entries)
		}
		if got := w.AgentChanges(); len(got) != 0 {
			t.Fatalf("the log lists %+v after the failure", got)
		}
	})
	t.Run("no document", func(t *testing.T) {
		w := agentTestWorkspace(t)
		if id, err := w.recordAgentChange(agentChange{Agent: "Codex", Action: "write"}, nil); err == nil {
			t.Fatalf("recorded %s for no document", id)
		}
		if got := w.AgentChanges(); len(got) != 0 {
			t.Fatalf("the log lists %+v after the failure", got)
		}
	})

	// With the log folder replaced by a file, an entry that is already there
	// cannot be written again.
	blockLog := func(t *testing.T, w *Workspace) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(w.root, "agent")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.root, "agent"), []byte("a file, not a folder"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a merge that cannot be written", func(t *testing.T) {
		w := agentTestWorkspace(t)
		base := agentTestBase()
		at := agentTestClock(w, base)
		id := agentTestRecord(t, w, agentTestChange("append", "Codex", "d1", "s0", "s1"), map[string]string{"d1": "s0 text"})
		blockLog(t, w)
		at(time.Minute)
		if got, err := w.recordAgentChange(agentTestChange("append", "Codex", "d1", "s1", "s2"), map[string]string{"d1": "s1 text"}); err == nil {
			t.Fatalf("merged into %s without a place to keep it", got)
		}
		// The append is undone then, so the entry stays as it was in memory too.
		got := w.AgentChanges()
		if len(got) != 1 || got[0].ID != id || got[0].Count != 1 || !got[0].Time.Equal(base) || w.agentLog[0].Docs[0].After != agentTestState("s1") {
			t.Fatalf("the entry changed although its write failed: %+v, %+v", got, w.agentLog)
		}
	})
	t.Run("an undo that cannot be written", func(t *testing.T) {
		w := agentTestWorkspace(t)
		id := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
		blockLog(t, w)
		at := time.Now().Truncate(time.Millisecond)
		if err := w.markAgentUndone(id, at); err == nil {
			t.Fatal("marked a change as undone without a place to keep that")
		}
		// The documents are back by then, so the entry says so in memory,
		// and the change is not undone twice.
		if got := w.AgentChanges(); len(got) != 1 || !got[0].Undone.Equal(at) {
			t.Fatalf("the entry does not say it was undone: %+v", got)
		}
	})
}

func TestAgentChangeKeepsTextsVerbatim(t *testing.T) {
	w := agentTestWorkspace(t)
	texts := map[string]string{
		"empty":    "",
		"chinese":  "# 读书笔记\n\n《三体》第一章 😀",
		"markdown": "> 引用 <b>粗体</b> & [[链接]]\n\n    code\n",
		"crlf":     "a\r\nb\r\n",
		"bom":      "\ufeff# 标题",
		// Far over 64 KiB: nothing in the log may read a text line by line.
		"long": strings.Repeat("长文稿。\n", 40000),
	}
	id := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), texts)
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range texts {
		if got, ok := reopened.agentBefore(id, name); !ok || got != want {
			t.Errorf("text %q = %d bytes, %v, want the %d bytes that were kept", name, len(got), ok, len(want))
		}
	}
}

func TestAgentChangeUndoneIsKept(t *testing.T) {
	w := agentTestWorkspace(t)
	base := agentTestBase()
	agentTestClock(w, base)
	id := agentTestRecord(t, w, agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
	if got := w.AgentChanges(); !got[0].Undone.IsZero() {
		t.Fatalf("a change that was not undone has Undone = %v", got[0].Undone)
	}

	at := base.Add(5 * time.Minute)
	if err := w.markAgentUndone(id, at); err != nil {
		t.Fatal(err)
	}
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	for label, current := range map[string]*Workspace{"in memory": w, "after reopening": reopened} {
		got := current.AgentChanges()
		if len(got) != 1 || !got[0].Undone.Equal(at) || !got[0].Time.Equal(base) {
			t.Errorf("%s: changes = %+v, want %s undone at %v, with its own time", label, got, id, at)
		}
	}
	if err := w.markAgentUndone("no-such-change", at); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("markAgentUndone of an unknown change = %v, want an error that says it does not exist", err)
	}
}

func TestAgentChangeLogCallsRunUnderTheWorkspaceLock(t *testing.T) {
	w := agentTestWorkspace(t)
	// Commands call recordAgentChange, agentBefore and markAgentUndone with the
	// workspace locked, so they must not lock it again.
	w.mu.Lock()
	done := make(chan error, 1)
	go func() {
		id, err := w.recordAgentChange(agentTestChange("write", "Codex", "d1", "a", "b"), map[string]string{"d1": "旧内容"})
		if err == nil {
			if _, ok := w.agentBefore(id, "d1"); !ok {
				err = errors.New("agentBefore found no text")
			}
		}
		if err == nil {
			err = w.markAgentUndone(id, time.Now())
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the log functions wait for the workspace lock, which their callers hold")
	}

	// AgentChanges is exported, so it takes the lock itself.
	listed := make(chan []AgentChangeView, 1)
	go func() { listed <- w.AgentChanges() }()
	select {
	case got := <-listed:
		t.Fatalf("AgentChanges returned %+v while the workspace was locked", got)
	case <-time.After(50 * time.Millisecond):
	}
	w.mu.Unlock()
	if got := <-listed; len(got) != 1 {
		t.Fatalf("AgentChanges = %+v, want the change", got)
	}
}

func TestAgentChangesIgnoreUnsafeIDsOnPurge(t *testing.T) {
	w := agentTestWorkspace(t)
	agentDir := filepath.Join(w.root, "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A crafted file named "..json" with id ".." and an old timestamp must not
	// be loaded or cause purgeAgentChanges to RemoveAll(agent/..).
	if err := os.WriteFile(filepath.Join(agentDir, "..json"), []byte(`{"id":"..","time":1,"agent":"Codex","action":"write","docs":[{"id":"d1","title":"t"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(w.root, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := purgeAgentChanges(w.root, time.Now()); err != nil {
		t.Fatalf("purgeAgentChanges: %v", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("workspace root was affected by purge: %v", err)
	}
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.AgentChanges(); len(got) != 0 {
		t.Fatalf("changes = %+v, want none", got)
	}
}
