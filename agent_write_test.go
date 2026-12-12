package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// applyTextChanges applies changes to s the way the editor does: the offsets
// of every change count UTF-16 code units in s, before any change is applied.
func applyTextChanges(s string, cs []TextChange) string {
	units := utf16.Encode([]rune(s))
	sorted := slices.Clone(cs)
	slices.SortFunc(sorted, func(a, b TextChange) int { return b.From - a.From })
	for _, c := range sorted {
		units = slices.Concat(units[:c.From], utf16.Encode([]rune(c.Insert)), units[c.To:])
	}
	return string(utf16.Decode(units))
}

// agentTestApply makes the change req asks for, with titles in English, and
// fails the test when it is refused.
func agentTestApply(t *testing.T, w *Workspace, req AgentApplyRequest) AgentResult {
	t.Helper()
	result, err := w.AgentApply(req, "en")
	if err != nil {
		t.Fatalf("%s: %v", req.Command, err)
	}
	if result.Reply == nil {
		t.Fatalf("%s gave no reply", req.Command)
	}
	return result
}

// agentTestRevision is a revision as the command passes it.
func agentTestRevision(n int) *int { return &n }

// agentTestGet is the document id as the workspace holds it now.
func agentTestGet(t *testing.T, w *Workspace, id string) Document {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		t.Fatalf("document %s is not in the workspace", id)
	}
	return *d
}

// agentTestBlockLog keeps w from writing its log: a file stands where the
// log's folder goes.
func agentTestBlockLog(t *testing.T, w *Workspace) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, "agent"), []byte("a file, not a folder"), 0600); err != nil {
		t.Fatal(err)
	}
}

// agentTestAge dates the last change to document id long ago and saves it, so
// that a change made now shows in its time. It returns the document as it is
// then.
func agentTestAge(t *testing.T, w *Workspace, id string) Document {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		t.Fatalf("document %s is not in the workspace", id)
	}
	d.Updated = 1_000
	if err := w.persist(d); err != nil {
		t.Fatal(err)
	}
	return *d
}

// agentTestAsShown is what the page holds of d: a page that holds the same
// can go on saving d.
func agentTestAsShown(d Document) Document {
	return Document{
		ID: d.ID, Title: d.Title, CustomTitle: d.CustomTitle, GeneratedTitleSuffix: d.GeneratedTitleSuffix,
		Content: d.Content, Path: d.Path, Updated: d.Updated, Revision: d.Revision, Position: d.Position,
		Conflict: d.Conflict, Status: d.Status, StatusCode: d.StatusCode,
	}
}

func TestAgentNewCreatesDraftWithoutSwitching(t *testing.T) {
	w := agentTestWorkspace(t)
	shown := w.current
	result := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{
		Title: "会议记录", Tags: []string{"工作"}, Content: "# 议题\n",
	}})
	content := "---\ntags: [\"工作\"]\n---\n\n# 议题\n"
	d := agentTestGet(t, w, result.Reply.ID)
	if d.Title != "会议记录" || !d.CustomTitle || d.Content != content {
		t.Fatalf("draft = title %q (custom %v), content %q", d.Title, d.CustomTitle, d.Content)
	}
	if tags := summaryOf(&d).Tags; !reflect.DeepEqual(tags, []string{"工作"}) {
		t.Fatalf("tags = %v, want [工作]", tags)
	}
	if w.current != shown {
		t.Fatal("new switched the document the user sees")
	}
	changes := w.AgentChanges()
	if len(changes) != 1 || changes[0].Action != "new" || changes[0].Agent != "Codex" || changes[0].Title != "会议记录" || changes[0].ID != result.Reply.Change {
		t.Fatalf("log = %+v, want the new draft by Codex as change %q", changes, result.Reply.Change)
	}
	want := agentChangeDoc{ID: d.ID, Title: "会议记录", Created: true, After: agentStateHash(&Document{Title: "会议记录", Content: content})}
	if got := w.agentLog[0].Docs; !reflect.DeepEqual(got, []agentChangeDoc{want}) {
		t.Fatalf("logged documents = %+v, want %+v", got, want)
	}
	if *result.Reply != (AgentReply{ID: d.ID, Title: "会议记录", Change: result.Reply.Change}) {
		t.Fatalf("reply = %+v", *result.Reply)
	}
	if len(result.Recent) != 1 || result.Recent[0].ID != d.ID || result.Recent[0].Title != "会议记录" || !reflect.DeepEqual(result.Recent[0].Tags, []string{"工作"}) {
		t.Fatalf("recent = %+v, want the new draft for the sidebar", result.Recent)
	}
	if result.State != nil {
		t.Fatal("new must not hand the page another current document")
	}
	// The page goes through the lists, so they print as arrays even when empty.
	if got := string(agentTestJSON(t, result)); !strings.Contains(got, `"edits":[]`) || !strings.Contains(got, `"deleted":[]`) {
		t.Fatalf("result = %s, want empty edits and deleted as []", got)
	}

	// Without a title, the draft is titled from its text like any other, in
	// the language asked for.
	untitled := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Content: "```\ncode only\n```"}})
	if d := agentTestGet(t, w, untitled.Reply.ID); d.CustomTitle || untitled.Reply.Title != "Untitled Document" ||
		untitled.Recent[0].Title != "Untitled Document" || w.AgentChanges()[0].Title != "Untitled Document" {
		t.Fatalf("untitled draft: reply %+v, recent %+v", untitled.Reply, untitled.Recent)
	}

	// Without text or title there is nothing to create.
	count := len(w.docs)
	for _, args := range []AgentArgs{{}, {Content: " \n\t", Title: "  "}, {Tags: []string{"工作"}}} {
		if _, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "new", Args: args}, "en"); agentTestErrorKey(err) != "bAgentNoContent" {
			t.Errorf("new with %+v: error %v, want bAgentNoContent", args, err)
		}
	}
	if len(w.docs) != count || len(w.AgentChanges()) != 2 {
		t.Fatalf("refused new drafts left %d documents and %d changes", len(w.docs), len(w.AgentChanges()))
	}
}

func TestAgentAppendMatchesQuickNote(t *testing.T) {
	w := agentTestWorkspace(t)
	before := "# 读书笔记\n\n第一段"
	target := agentTestDoc(t, w, "", before)
	twin := agentTestDoc(t, w, "", before)
	result := agentTestApply(t, w, AgentApplyRequest{Agent: "Claude Code", Command: "append", Args: AgentArgs{
		ID: target.ID, Content: "第二段 😀", Tags: []string{"读书"},
	}})
	quick, err := w.AppendCapture(CaptureRequest{TargetID: twin.ID, Revision: -1, Text: "第二段 😀", Tags: []string{"读书"}})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\ntags: [\"读书\"]\n---\n\n# 读书笔记\n\n第一段\n\n第二段 😀"
	after := agentTestGet(t, w, target.ID)
	if after.Content != want || quick.Document.Content != want {
		t.Fatalf("append = %q, quick note = %q, want %q", after.Content, quick.Document.Content, want)
	}
	if *result.Reply != (AgentReply{ID: target.ID, Title: "读书笔记", Revision: 1, Change: result.Reply.Change}) || after.Revision != 1 {
		t.Fatalf("reply = %+v, revision %d", *result.Reply, after.Revision)
	}
	if len(result.Edits) != 1 || result.Edits[0].ID != target.ID || applyTextChanges(before, result.Edits[0].Changes) != want {
		t.Fatalf("edits = %+v, want one that takes the editor's text to the new one", result.Edits)
	}
	if edited := result.Edits[0].Document; edited.Content != want || edited.Revision != 1 || edited.Title != "读书笔记" {
		t.Fatalf("edited document = %+v", edited)
	}
	if len(result.Recent) != 1 || result.Recent[0].ID != target.ID || !reflect.DeepEqual(result.Recent[0].Tags, []string{"读书"}) {
		t.Fatalf("recent = %+v", result.Recent)
	}
	if text, ok := w.agentBefore(result.Reply.Change, target.ID); !ok || text != before {
		t.Fatalf("text kept from before the append = %q, %v, want %q", text, ok, before)
	}
	wantDoc := agentChangeDoc{
		ID: target.ID, Title: "读书笔记", BeforeTitle: "读书笔记",
		Before: agentStateHash(&Document{Title: "读书笔记", Content: before}), After: agentStateHash(&Document{Title: "读书笔记", Content: want}),
	}
	if len(w.agentLog) != 1 || w.agentLog[0].Action != "append" || w.agentLog[0].Agent != "Claude Code" || !reflect.DeepEqual(w.agentLog[0].Docs, []agentChangeDoc{wantDoc}) {
		t.Fatalf("log = %+v, want the append by Claude Code with %+v", w.agentLog, wantDoc)
	}

	// The next append soon after joins the same entry, which still holds the
	// text from before the first one.
	again := agentTestApply(t, w, AgentApplyRequest{Agent: "Claude Code", Command: "append", Args: AgentArgs{ID: target.ID, Content: "第三段"}})
	latest := agentTestGet(t, w, target.ID).Content
	if latest != want+"\n\n第三段" || len(again.Edits) != 1 || applyTextChanges(want, again.Edits[0].Changes) != latest {
		t.Fatalf("second append = %q, edits %+v", latest, again.Edits)
	}
	if changes := w.AgentChanges(); again.Reply.Change != result.Reply.Change || len(changes) != 1 || changes[0].Count != 2 {
		t.Fatalf("second append logged as %q in %+v, want it merged into %q", again.Reply.Change, changes, result.Reply.Change)
	}
	if text, _ := w.agentBefore(again.Reply.Change, target.ID); text != before {
		t.Fatalf("merged entry keeps %q, want %q", text, before)
	}
}

func TestAgentWriteChecksRevision(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "", "# 周报\n\n本周完成了 A 和 B。")
	// The user adds a line the agent has not read.
	saved, err := w.Update(Edit{ID: d.ID, Revision: d.Revision, Content: d.Content + "\n用户补充"})
	if err != nil {
		t.Fatal(err)
	}
	write := func(revision *int, content string) (AgentResult, error) {
		return w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{ID: d.ID, Revision: revision, Content: content}}, "en")
	}
	for _, tc := range []struct {
		name     string
		revision *int
		content  string
		key      string
	}{
		{"a stale revision", agentTestRevision(d.Revision), "# 周报\n\n改写", "bDocumentChanged"},
		{"no revision", nil, "# 周报\n\n改写", "bAgentRevisionRequired"},
		{"no text", agentTestRevision(saved.Revision), "", "bAgentNoContent"},
		{"only blank lines", agentTestRevision(saved.Revision), " \n\n", "bAgentNoContent"},
	} {
		if _, err := write(tc.revision, tc.content); agentTestErrorKey(err) != tc.key {
			t.Errorf("write with %s: error %v, want %s", tc.name, err, tc.key)
		}
		if got := agentTestGet(t, w, d.ID); got.Content != saved.Content || got.Revision != saved.Revision {
			t.Fatalf("write with %s changed the document to %q (revision %d)", tc.name, got.Content, got.Revision)
		}
	}
	if changes := w.AgentChanges(); len(changes) != 0 {
		t.Fatalf("refused writes were logged: %+v", changes)
	}

	rewritten := "# 周报\n\n本周完成了 A、B 和 C 😀。\n用户补充"
	result, err := write(agentTestRevision(saved.Revision), rewritten)
	if err != nil {
		t.Fatal(err)
	}
	after := agentTestGet(t, w, d.ID)
	if after.Content != rewritten || after.Revision != saved.Revision+1 || result.Reply.Revision != after.Revision || result.Reply.Title != "周报" {
		t.Fatalf("write = %q (revision %d), reply %+v", after.Content, after.Revision, result.Reply)
	}
	// Only the span that changed is replaced, so the user's cursor elsewhere stays put.
	if len(result.Edits) != 1 || !reflect.DeepEqual(result.Edits[0].Changes, []TextChange{{13, 17, "、B 和 C 😀"}}) ||
		applyTextChanges(saved.Content, result.Edits[0].Changes) != rewritten {
		t.Fatalf("edits = %+v, want the one span that changed, in UTF-16 offsets", result.Edits)
	}
	if text, ok := w.agentBefore(result.Reply.Change, d.ID); !ok || text != saved.Content {
		t.Fatalf("text kept from before the write = %q, %v", text, ok)
	}
	if changes := w.AgentChanges(); len(changes) != 1 || changes[0].Action != "write" || changes[0].ID != result.Reply.Change {
		t.Fatalf("log = %+v", changes)
	}

	// Writing the same text again changes and logs nothing.
	same, err := write(agentTestRevision(after.Revision), rewritten)
	if err != nil || same.Reply == nil || same.Reply.Change != "" || len(same.Edits) != 0 || len(same.Recent) != 0 {
		t.Fatalf("the same text: %+v, %v", same, err)
	}
	if got := agentTestGet(t, w, d.ID); got.Revision != after.Revision || len(w.AgentChanges()) != 1 {
		t.Fatalf("writing the same text moved the revision to %d or was logged", got.Revision)
	}
	// A stale revision is refused even when the text happens to be the same.
	if _, err := write(agentTestRevision(saved.Revision), rewritten); agentTestErrorKey(err) != "bDocumentChanged" {
		t.Fatalf("the same text with a stale revision: %v, want bDocumentChanged", err)
	}
}

func TestAgentWriteRefusesChangedFile(t *testing.T) {
	w := agentTestWorkspace(t)
	p, file := openFile(t, w, "note.md", "磁盘原文\n")
	rewrite(t, p, "另一个应用写的\n")
	for _, tc := range []struct {
		command string
		args    AgentArgs
	}{
		{"write", AgentArgs{ID: file.ID, Revision: agentTestRevision(file.Revision), Content: "Agent 的改写\n"}},
		{"append", AgentArgs{ID: file.ID, Content: "Agent 的追加"}},
		{"tag", AgentArgs{ID: file.ID, Add: []string{"工作"}}},
	} {
		if _, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: tc.command, Args: tc.args}, "en"); agentTestErrorKey(err) != "bDiskChanged" {
			t.Errorf("%s: error %v, want bDiskChanged", tc.command, err)
		}
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "另一个应用写的\n" {
		t.Fatalf("file = %q, %v: the other app's text must stay", b, err)
	}
	if got := agentTestGet(t, w, file.ID); got.Content != "磁盘原文\n" || got.Revision != file.Revision {
		t.Fatalf("document = %q (revision %d)", got.Content, got.Revision)
	}
	if changes := w.AgentChanges(); len(changes) != 0 {
		t.Fatalf("refused changes were logged: %+v", changes)
	}
}

func TestAgentWriteSavesOpenedFiles(t *testing.T) {
	requirePermissionChecks(t)
	w := agentTestWorkspace(t)
	p, file := openFile(t, w, "note.md", "原文\n")
	result := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
		ID: file.ID, Revision: agentTestRevision(file.Revision), Content: "改写\n",
	}})
	if b, err := os.ReadFile(p); err != nil || string(b) != "改写\n" || result.Reply.Warning != "" {
		t.Fatalf("file = %q, %v; warning %q", b, err, result.Reply.Warning)
	}

	// A file that cannot be written keeps the text in its draft, and the
	// reply says so.
	locked := filepath.Join(t.TempDir(), "read-only.md")
	if err := os.WriteFile(locked, []byte("只读原文\n"), 0400); err != nil {
		t.Fatal(err)
	}
	state, err := w.Open(locked)
	if err != nil {
		t.Fatal(err)
	}
	result = agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
		ID: state.Current.ID, Revision: agentTestRevision(state.Current.Revision), Content: "改写\n",
	}})
	if result.Reply.Warning != "The file is read-only. Your changes are kept in the draft." {
		t.Fatalf("warning = %q", result.Reply.Warning)
	}
	if b, err := os.ReadFile(locked); err != nil || string(b) != "只读原文\n" {
		t.Fatalf("read-only file = %q, %v", b, err)
	}
	if got := agentTestGet(t, w, state.Current.ID); got.Content != "改写\n" || len(w.AgentChanges()) != 2 {
		t.Fatalf("draft = %q with %d changes logged, want the text kept and the change logged", got.Content, len(w.AgentChanges()))
	}
}

func TestAgentTagAddsAndRemoves(t *testing.T) {
	w := agentTestWorkspace(t)
	before := "---\ntitle: x # keep\ntags: [a, b]\n---\n正文"
	d := agentTestDoc(t, w, "", before)
	tag := func(id string, add, remove []string) (AgentResult, error) {
		return w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "tag", Args: AgentArgs{ID: id, Add: add, Remove: remove}}, "en")
	}
	result, err := tag(d.ID, []string{"c"}, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\ntitle: x # keep\ntags: [\"b\",\"c\"]\n---\n正文"
	after := agentTestGet(t, w, d.ID)
	if after.Content != want || !reflect.DeepEqual(summaryOf(&after).Tags, []string{"b", "c"}) {
		t.Fatalf("tagged = %q, want %q", after.Content, want)
	}
	if after.Revision != d.Revision+1 || len(result.Edits) != 1 || applyTextChanges(before, result.Edits[0].Changes) != want {
		t.Fatalf("revision %d, edits %+v", after.Revision, result.Edits)
	}
	if text, ok := w.agentBefore(result.Reply.Change, d.ID); !ok || text != before {
		t.Fatalf("text kept from before the tags changed = %q, %v", text, ok)
	}
	if changes := w.AgentChanges(); len(changes) != 1 || changes[0].Action != "tag" {
		t.Fatalf("log = %+v", changes)
	}

	// Removing a tag the document does not have changes and logs nothing.
	same, err := tag(d.ID, nil, []string{"没有这个"})
	if err != nil || same.Reply.Change != "" || len(same.Edits) != 0 || agentTestGet(t, w, d.ID).Revision != after.Revision || len(w.AgentChanges()) != 1 {
		t.Fatalf("removing a missing tag: %+v, %v", same, err)
	}

	// Without tags left the property goes; the other properties stay.
	if _, err := tag(d.ID, nil, []string{"#b", " c "}); err != nil {
		t.Fatal(err)
	}
	if got := agentTestGet(t, w, d.ID).Content; got != "---\ntitle: x # keep\n---\n正文" {
		t.Fatalf("after removing every tag = %q", got)
	}

	// Front matter that held only the tags goes too, with the blank line after it.
	only := agentTestDoc(t, w, "", "---\ntags: [a]\n---\n\n正文")
	if _, err := tag(only.ID, nil, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if got := agentTestGet(t, w, only.ID).Content; got != "正文" {
		t.Fatalf("after removing the only tag = %q, want 正文", got)
	}
}

func TestAgentTagRemovalKeepsEverythingElse(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"---\ntags: [a, b]\n---\nbody", "---\ntags: [\"b\"]\n---\nbody"},
		{"---\n  x: 1\n  tags: [a, b]\n---\nbody", "---\n  x: 1\n  tags: [\"b\"]\n---\nbody"},
		{"---\ntags:\n  - a   # why\n  - b\nz: 1\n---\nbody", "---\ntags: [\"b\"]\n# why\nz: 1\n---\nbody"},
		{"---\ntags: [\"#a\", a, b] # 说明\n---\nbody", "---\ntags: [\"b\"] # 说明\n---\nbody"},
		{"---\nx: 1\ntags: a\n---\nbody", "---\nx: 1\n---\nbody"},
		// Comments are never dropped, so the front matter stays for them.
		{"---\ntags: [a] # 说明\nx: 1\n---\nbody", "---\n# 说明\nx: 1\n---\nbody"},
		{"---\n# 说明\ntags: [a]\n---\nbody", "---\n# 说明\n---\nbody"},
		{"---\ntags: [a]\n---\n\nbody", "body"},
		{"---\ntags: [a]\n\n---\nbody", "body"},
		{"---\ntags: [a]\n---", ""},
		// Nothing to remove.
		{"---\ntags: [b]\n---\nbody", "---\ntags: [b]\n---\nbody"},
		{"---\nx: 1\n---\nbody", "---\nx: 1\n---\nbody"},
		{"body only", "body only"},
		{"---\nno front matter after all", "---\nno front matter after all"},
	} {
		got, err := removeTags(tc.in, []string{"a"})
		if err != nil || got != tc.want {
			t.Errorf("removeTags(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	// Properties captureTags will not rewrite are refused the same way.
	for _, in := range []string{
		"---\ntags: [a\n---\nbody",
		"---\n{tags: [a]}\n---\nbody",
		"---\ntags: {a: 1}\n---\nbody",
		"---\ntags: [&x a]\ny: *x\n---\nbody",
		"---\ntags: [a]\ntags: [b]\n---\nbody",
	} {
		if got, err := removeTags(in, []string{"a"}); agentTestErrorKey(err) != "bCaptureTagsMetadata" || got != in {
			t.Errorf("removeTags(%q) = %q, %v; want it refused with bCaptureTagsMetadata", in, got, err)
		}
	}
	if _, err := removeTags("---\ntags: [a]\n---\nbody", []string{"bad\ntag"}); agentTestErrorKey(err) != "bCaptureInvalidTags" {
		t.Errorf("an invalid tag to remove: %v, want bCaptureInvalidTags", err)
	}
}

func TestAgentDeleteMovesToTrash(t *testing.T) {
	w := agentTestWorkspace(t)
	first := agentTestDoc(t, w, "第一篇", "第一篇的正文")
	second := agentTestDoc(t, w, "", "# 第二篇\n正文")
	third := agentTestDoc(t, w, "", "第三篇")
	if _, err := w.Activate(first.ID); err != nil { // the empty draft of a new workspace goes
		t.Fatal(err)
	}
	remove := func(id string) AgentResult {
		t.Helper()
		return agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: id}})
	}

	// A document the user does not see goes to the trash; the page keeps its own.
	result := remove(second.ID)
	if _, ok := w.docs[second.ID]; ok {
		t.Fatal("the deleted document is still listed")
	}
	logged := w.agentLog[len(w.agentLog)-1]
	trash := logged.Docs[0].Trash
	if want := (agentChangeDoc{ID: second.ID, Title: "第二篇", Trash: trash, BeforeTitle: "第二篇"}); logged.Action != "delete" || !reflect.DeepEqual(logged.Docs, []agentChangeDoc{want}) {
		t.Fatalf("log = %+v, want %+v", logged, want)
	}
	if _, err := os.Stat(filepath.Join(w.root, "trash", trash, "draft.json")); err != nil || !strings.HasSuffix(trash, "-"+second.ID) {
		t.Fatalf("trash folder %q: %v", trash, err)
	}
	if *result.Reply != (AgentReply{ID: second.ID, Title: "第二篇", Change: logged.ID}) || !reflect.DeepEqual(result.Deleted, []string{second.ID}) ||
		result.State != nil || len(result.Edits) != 0 || len(result.Recent) != 0 || w.current != first.ID {
		t.Fatalf("deleting a hidden document: %+v", result)
	}
	if got := string(agentTestJSON(t, result)); !strings.Contains(got, `"edits":[]`) || !strings.Contains(got, `"recent":[]`) {
		t.Fatalf("result = %s, want empty edits and recent as []", got)
	}

	// Deleting the document the user sees shows another, as the sidebar does.
	result = remove(first.ID)
	if result.State == nil || result.State.Current.ID != third.ID || w.current != third.ID || !reflect.DeepEqual(result.Deleted, []string{first.ID}) {
		t.Fatalf("deleting the current document: state %+v, deleted %v", result.State, result.Deleted)
	}

	// The last document gives way to an empty draft, titled in the language asked for.
	result = remove(third.ID)
	if result.State == nil || result.State.Current.ID == third.ID || result.State.Current.Content != "" ||
		result.State.Current.Title != "Untitled Document" || len(w.docs) != 1 {
		t.Fatalf("deleting the last document: state %+v", result.State)
	}

	// An opened file leaves the sidebar; the file stays where it is.
	p, file := openFile(t, w, "note.md", "文件正文\n")
	remove(file.ID)
	if b, err := os.ReadFile(p); err != nil || string(b) != "文件正文\n" {
		t.Fatalf("file = %q, %v", b, err)
	}
	if logged := w.agentLog[len(w.agentLog)-1].Docs[0]; logged.Path != file.Path || logged.Title != "note.md" || logged.BeforeTitle != "note.md" {
		t.Fatalf("logged file = %+v, want its path %q", logged, file.Path)
	}
}

// A deletion that the workspace cannot save is not logged, so it is undone.
func TestAgentDeleteThatCannotBeSavedIsUndone(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "", "保留的正文")
	if _, err := w.Activate(d.ID); err != nil {
		t.Fatal(err)
	}
	// A folder where the index goes keeps it from being saved.
	index := filepath.Join(w.root, "workspace.json")
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(index, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: d.ID}}, "en"); err == nil {
		t.Fatal("a deletion that could not be saved succeeded")
	}
	if got := agentTestGet(t, w, d.ID); got.Content != "保留的正文" || w.current != d.ID || len(w.docs) != 1 || len(w.agentLog) != 0 {
		t.Fatalf("%d documents, current %s, %d changes logged", len(w.docs), w.current, len(w.agentLog))
	}
	if _, err := os.Stat(filepath.Join(w.root, "drafts", d.ID+".json")); err != nil {
		t.Fatalf("the draft is not back: %v", err)
	}
}

func TestAgentBusyWhenEditingTarget(t *testing.T) {
	w := agentTestWorkspace(t)
	typing := agentTestDoc(t, w, "", "# 正在写的\n正文")
	other := agentTestDoc(t, w, "", "# 另一篇\n正文")
	for _, req := range []AgentApplyRequest{
		{Command: "append", Args: AgentArgs{ID: typing.ID, Content: "追加"}},
		{Command: "write", Args: AgentArgs{ID: typing.ID, Revision: agentTestRevision(typing.Revision), Content: "改写"}},
		{Command: "tag", Args: AgentArgs{ID: typing.ID, Add: []string{"工作"}}},
		{Command: "delete", Args: AgentArgs{ID: typing.ID}},
	} {
		req.Agent, req.CurrentID, req.Editing = "Codex", typing.ID, true
		_, err := w.AgentApply(req, "en")
		var catalog *catalogError
		if !errors.As(err, &catalog) || catalog.Key != "bAgentBusy" || catalog.Args["title"] != "正在写的" {
			t.Errorf("%s: error %v, want bAgentBusy naming 正在写的", req.Command, err)
		}
		if got := errorIn(err, "en"); got != "The user is editing “正在写的”. Try again in a few seconds." {
			t.Errorf("%s: message %q", req.Command, got)
		}
	}
	if got := agentTestGet(t, w, typing.ID); got.Content != typing.Content || got.Revision != typing.Revision {
		t.Fatalf("the document being typed in changed: %q (revision %d)", got.Content, got.Revision)
	}
	if changes := w.AgentChanges(); len(changes) != 0 {
		t.Fatalf("busy changes were logged: %+v", changes)
	}

	// Another document can change while the user types in this one, and this
	// one can once the user stops.
	agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: other.ID, Content: "追加"}, CurrentID: typing.ID, Editing: true})
	agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: typing.ID, Content: "追加"}, CurrentID: typing.ID})
	if got := agentTestGet(t, w, typing.ID).Content; got != typing.Content+"\n\n追加" {
		t.Fatalf("after the user stopped typing = %q", got)
	}
}

func TestAgentApplyRejectsUnknownCommand(t *testing.T) {
	w := agentTestWorkspace(t)
	count := len(w.docs)
	_, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "frobnicate", Args: AgentArgs{Content: "正文"}}, "en")
	var catalog *catalogError
	if !errors.As(err, &catalog) || catalog.Key != "bAgentUnknownCommand" || catalog.Args["command"] != "frobnicate" {
		t.Fatalf("error = %v, want bAgentUnknownCommand naming frobnicate", err)
	}
	if got := errorIn(err, "en"); got != "Unknown command: frobnicate. Run liubai help to see all commands." {
		t.Fatalf("message = %q", got)
	}
	if len(w.docs) != count || len(w.AgentChanges()) != 0 {
		t.Fatal("an unknown command changed the workspace")
	}
}

func TestTextChangesBetweenUsesUTF16(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		want          []TextChange
	}{
		{"你好😀a", "你好😀b", []TextChange{{4, 5, "b"}}},
		{"same", "same", nil},
		{"", "新文稿", []TextChange{{0, 0, "新文稿"}}},
		{"删掉全部", "", []TextChange{{0, 4, ""}}},
		{"ab", "aXb", []TextChange{{1, 1, "X"}}},
		{"aXb", "ab", []TextChange{{1, 2, ""}}},
		{"aaa", "aa", []TextChange{{2, 3, ""}}},
		// Characters that share their first or last bytes are replaced whole.
		{"😀", "😁", []TextChange{{0, 2, "😁"}}},
		{"x😀y", "x😁y", []TextChange{{1, 3, "😁"}}},
		{"é!", "ĩ!", []TextChange{{0, 1, "ĩ"}}},
	} {
		got := textChangesBetween(tc.before, tc.after)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("textChangesBetween(%q, %q) = %+v, want %+v", tc.before, tc.after, got, tc.want)
		}
		if applied := applyTextChanges(tc.before, got); applied != tc.after {
			t.Errorf("the changes take %q to %q, not %q", tc.before, applied, tc.after)
		}
	}
}

func TestAgentApplyUndoesChangesItCannotLog(t *testing.T) {
	const original = "# 原来的标题\n原来的正文"
	for _, command := range []string{"new", "append", "write", "tag", "delete"} {
		t.Run(command, func(t *testing.T) {
			w := agentTestWorkspace(t)
			d := agentTestDoc(t, w, "", original)
			// d is then the only document, so deleting it brings an empty draft in.
			if _, err := w.Activate(d.ID); err != nil {
				t.Fatal(err)
			}
			if err := w.SavePosition(d.ID, Position{Anchor: 3, Head: 3}); err != nil {
				t.Fatal(err)
			}
			before := agentTestAge(t, w, d.ID)
			agentTestBlockLog(t, w)
			args := map[string]AgentArgs{
				"new":    {Content: "新的正文"},
				"append": {ID: d.ID, Content: "追加的一段"},
				"write":  {ID: d.ID, Revision: agentTestRevision(before.Revision), Content: "# 改写\n改写的正文"},
				"tag":    {ID: d.ID, Add: []string{"工作"}},
				"delete": {ID: d.ID},
			}[command]
			result, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: command, Args: args}, "en")
			if err == nil || result.Reply != nil || result.State != nil {
				t.Fatalf("result %+v, error %v: a change that cannot be logged must fail", result, err)
			}
			if got := agentTestAsShown(agentTestGet(t, w, d.ID)); before.Title != "原来的标题" || !reflect.DeepEqual(got, agentTestAsShown(before)) {
				t.Fatalf("document = %+v, want it as the page saw it: %+v", got, agentTestAsShown(before))
			}
			if len(w.docs) != 1 || w.current != d.ID || len(w.agentLog) != 0 {
				t.Fatalf("%d documents, current %s, %d changes logged", len(w.docs), w.current, len(w.agentLog))
			}
			if _, ok := w.positions[d.ID]; !ok {
				t.Fatal("the document lost its saved position")
			}
			drafts, _ := filepath.Glob(filepath.Join(w.root, "drafts", "*.json"))
			if len(drafts) != 1 || filepath.Base(drafts[0]) != d.ID+".json" {
				t.Fatalf("drafts = %v, want only %s", drafts, d.ID)
			}
			if trashed, _ := filepath.Glob(filepath.Join(w.root, "trash", "*-"+d.ID)); len(trashed) != 0 {
				t.Fatalf("left in the trash: %v", trashed)
			}
			reopened, err := openWorkspace(w.root)
			if err != nil {
				t.Fatal(err)
			}
			if doc := reopened.docs[d.ID]; doc == nil || doc.Content != original || doc.Revision != before.Revision || doc.Updated != before.Updated || reopened.current != d.ID {
				t.Fatalf("after reopening: %+v, current %s", doc, reopened.current)
			}
			// The page still holds the revision it saw, so its next save goes in.
			if _, err := w.Update(Edit{ID: d.ID, Revision: before.Revision, Content: original + "，接着写", Position: before.Position}); err != nil {
				t.Fatalf("the page's next save: %v", err)
			}
		})
	}
	t.Run("write to a file", func(t *testing.T) {
		w := agentTestWorkspace(t)
		p, file := openFile(t, w, "note.md", "磁盘原文\n")
		before := agentTestAge(t, w, file.ID)
		agentTestBlockLog(t, w)
		_, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
			ID: file.ID, Revision: agentTestRevision(before.Revision), Content: "Agent 的改写\n",
		}}, "en")
		if err == nil {
			t.Fatal("a write that cannot be logged succeeded")
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != "磁盘原文\n" {
			t.Fatalf("file = %q, %v, want the text from before", b, err)
		}
		if got := agentTestAsShown(agentTestGet(t, w, file.ID)); before.Content != "磁盘原文\n" || before.StatusCode != "fileSaved" || !reflect.DeepEqual(got, agentTestAsShown(before)) {
			t.Fatalf("document = %+v, want it as the page saw it: %+v", got, agentTestAsShown(before))
		}
	})
	// Saving titles a draft from its text again, which would lose the title
	// of a recovery copy.
	t.Run("append to a recovery copy", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "", "恢复的正文")
		w.mu.Lock()
		recovery := w.docs[d.ID]
		recovery.Title, recovery.GeneratedTitleSuffix = "笔记.md · 恢复副本", "recovery"
		err := w.persist(recovery)
		w.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		before := agentTestAge(t, w, d.ID)
		agentTestBlockLog(t, w)
		if _, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "追加"}}, "en"); err == nil {
			t.Fatal("an append that cannot be logged succeeded")
		}
		if got := agentTestGet(t, w, d.ID); got.Content != "恢复的正文" || got.Title != "笔记.md · 恢复副本" || got.GeneratedTitleSuffix != "recovery" {
			t.Fatalf("recovery copy = %q titled %q (suffix %q)", got.Content, got.Title, got.GeneratedTitleSuffix)
		}
		if got := agentTestAsShown(agentTestGet(t, w, d.ID)); !reflect.DeepEqual(got, agentTestAsShown(before)) {
			t.Fatalf("recovery copy = %+v, want it as the page saw it: %+v", got, agentTestAsShown(before))
		}
	})
}

func TestAgentTagNoOpPreservesFormattingAndChecksDisk(t *testing.T) {
	w := agentTestWorkspace(t)
	const block = "---\ntags:\n  - 读书\n  - 笔记\n---\n\n正文\n"
	d := agentTestDoc(t, w, "读书笔记", block)
	rev := d.Revision
	res := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "tag", Args: AgentArgs{ID: d.ID, Add: []string{"读书"}}})
	if res.Reply == nil || res.Reply.Change != "" || res.Reply.Revision != rev {
		t.Fatalf("no-op tag reply = %+v, want empty change and revision %d", res.Reply, rev)
	}
	if got := agentTestGet(t, w, d.ID); got.Content != block || got.Revision != rev {
		t.Fatalf("no-op tag rewrote doc: rev %d->%d, content %q", rev, got.Revision, got.Content)
	}
	if got := w.AgentChanges(); len(got) != 0 {
		t.Fatalf("no-op tag logged %+v, want none", got)
	}

	// An opened file changed on disk is still refused even on a no-op tag.
	p, file := openFile(t, w, "note.md", block)
	rewrite(t, p, block+"\n外部修改\n")
	if _, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "tag", Args: AgentArgs{ID: file.ID, Add: []string{"读书"}}}, "en"); err == nil {
		t.Fatal("expected disk_changed error on no-op tag")
	}
}

func TestAgentRestoreReportsFileWriteBackFailure(t *testing.T) {
	requirePermissionChecks(t)
	w := agentTestWorkspace(t)
	p, file := openFile(t, w, "note.md", "原文\n")
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[file.ID]
	before := *d
	if _, err := w.updateLocked(Edit{ID: d.ID, Revision: d.Revision, Content: "改写\n"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	err := w.agentRestore(d, before)
	if err == nil {
		t.Fatal("expected agentRestore to report non-fileSaved write-back")
	}
	if d.Content != before.Content || d.Revision != before.Revision || d.Title != before.Title {
		t.Fatalf("draft fields not restored: got %+v, want %+v", *d, before)
	}
}
