package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// agentTestRename renames the document id to title as an agent does, with
// titles in English, and fails the test when it is refused.
func agentTestRename(t *testing.T, w *Workspace, id, title string) AgentResult {
	t.Helper()
	return agentTestApply(t, w, AgentApplyRequest{Agent: "Claude Code", Command: "rename", Args: AgentArgs{ID: id, Title: title}})
}

// agentTestEditIDs are the IDs of the documents edits change, in their order.
func agentTestEditIDs(edits []AgentEdit) []string {
	ids := []string{}
	for _, edit := range edits {
		ids = append(ids, edit.ID)
	}
	return ids
}

func TestAgentRenameRewriteWikiLinks(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		n        int
	}{
		{"见 [[草稿 3]] 和 [[草稿 3]]", "见 [[周报]] 和 [[周报]]", 2},
		// An embed keeps its mark; the spaces inside the brackets go.
		{"![[草稿 3]]\n[[ 草稿 3 ]]", "![[周报]]\n[[周报]]", 2},
		// Offsets count bytes, after characters of any width.
		{"😀[[草稿 3]]😀[[草稿 3]]", "😀[[周报]]😀[[周报]]", 2},
		// Links to other names, code and front matter stay as they are.
		{"[[草稿 30]] [[草稿]] [[其他]]", "[[草稿 30]] [[草稿]] [[其他]]", 0},
		{"```\n[[草稿 3]]\n```\n`[[草稿 3]]`", "```\n[[草稿 3]]\n```\n`[[草稿 3]]`", 0},
		{"---\nsee: \"[[草稿 3]]\"\n---\n[[草稿 3]]", "---\nsee: \"[[草稿 3]]\"\n---\n[[周报]]", 1},
		{"", "", 0},
	} {
		got, n := rewriteWikiLinks(tc.in, "草稿 3", "周报")
		if got != tc.want || n != tc.n {
			t.Errorf("rewriteWikiLinks(%q) = %q, %d; want %q, %d", tc.in, got, n, tc.want, tc.n)
		}
	}
}

func TestAgentRenameRewritesLinks(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "本周要点")
	b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]] 和 [[草稿 3]]")
	d := agentTestDoc(t, w, "", "```\n[[草稿 3]]\n```\n`[[草稿 3]]`")
	p, c := openFile(t, w, "c.md", "[[草稿 3]]\n")
	result := agentTestRename(t, w, a.ID, "周报")

	renamed := agentTestGet(t, w, a.ID)
	if renamed.Title != "周报" || !renamed.CustomTitle || renamed.GeneratedTitleSuffix != "" || renamed.Content != a.Content || renamed.Revision != a.Revision {
		t.Fatalf("renamed = title %q (custom %v), content %q, revision %d", renamed.Title, renamed.CustomTitle, renamed.Content, renamed.Revision)
	}
	after := map[string]string{b.ID: "# 引用\n见 [[周报]] 和 [[周报]]", c.ID: "[[周报]]\n"}
	for id, want := range after {
		if got := agentTestGet(t, w, id).Content; got != want {
			t.Fatalf("relinked = %q, want %q", got, want)
		}
	}
	if file, err := os.ReadFile(p); err != nil || string(file) != "[[周报]]\n" {
		t.Fatalf("file = %q, %v: the link on disk must follow", file, err)
	}
	// What only looks like a link, in code, stays.
	if got := agentTestGet(t, w, d.ID); got.Content != d.Content || got.Revision != d.Revision {
		t.Fatalf("code changed to %q (revision %d)", got.Content, got.Revision)
	}

	links := result.Reply.Links
	if links == nil || links.Note != "" || len(links.Skipped) != 0 || len(links.Updated) != 2 {
		t.Fatalf("links = %+v, want b and c updated", links)
	}
	for _, ref := range links.Updated {
		if want := map[string]string{b.ID: "引用", c.ID: "c.md"}[ref.ID]; ref.Title != want {
			t.Fatalf("updated %+v, want b titled 引用 and c titled c.md", links.Updated)
		}
	}

	if len(w.agentLog) != 1 {
		t.Fatalf("log = %+v, want one entry", w.agentLog)
	}
	logged := w.agentLog[0]
	if logged.Action != "rename" || logged.Agent != "Claude Code" || logged.OldTitle != "草稿 3" || logged.NewTitle != "周报" || logged.ID != result.Reply.Change || len(logged.Docs) != 3 {
		t.Fatalf("log entry = %+v", logged)
	}
	wantRenamed := agentChangeDoc{
		ID: a.ID, Title: "周报", BeforeTitle: "草稿 3", BeforeCustom: true,
		Before: agentStateHash(&a), After: agentStateHash(&renamed),
	}
	if logged.Docs[0] != wantRenamed {
		t.Fatalf("renamed document logged as %+v, want %+v", logged.Docs[0], wantRenamed)
	}
	wantLinked := map[string]agentChangeDoc{
		b.ID: {ID: b.ID, Title: "引用", BeforeTitle: "引用", Before: agentStateHash(&b), After: agentStateHash(&Document{Title: "引用", Content: after[b.ID]})},
		c.ID: {ID: c.ID, Title: "c.md", Path: c.Path, BeforeTitle: "c.md", Before: agentStateHash(&c), After: agentStateHash(&Document{Title: "c.md", Content: after[c.ID]})},
	}
	for _, doc := range logged.Docs[1:] {
		if doc != wantLinked[doc.ID] {
			t.Fatalf("relinked document logged as %+v, want %+v", doc, wantLinked[doc.ID])
		}
		text, ok := w.agentBefore(logged.ID, doc.ID)
		if want := map[string]string{b.ID: b.Content, c.ID: c.Content}[doc.ID]; !ok || text != want {
			t.Fatalf("text kept from before the links changed = %q, %v; want %q", text, ok, want)
		}
	}
	if _, ok := w.agentBefore(logged.ID, a.ID); ok {
		t.Fatal("the renamed document kept a text, but its text did not change")
	}
	if changes := w.AgentChanges(); len(changes) != 1 || changes[0].Links != 2 || changes[0].Title != "周报" {
		t.Fatalf("listed as %+v, want links updated in 2 documents", changes)
	}

	// The page changes the title of the renamed document and the text of the
	// others in place.
	if ids := agentTestEditIDs(result.Edits); len(ids) != 3 || ids[0] != a.ID || !slices.Contains(ids, b.ID) || !slices.Contains(ids, c.ID) {
		t.Fatalf("edits for %v, want a first, then b and c", ids)
	}
	if own := result.Edits[0]; len(own.Changes) != 0 || own.Document.Title != "周报" || own.Document.Revision != a.Revision {
		t.Fatalf("edit of the renamed document = %+v", own)
	}
	if got := string(agentTestJSON(t, result.Edits[0])); !strings.Contains(got, `"changes":[]`) {
		t.Fatalf("edit = %s, want its changes as []", got)
	}
	before := map[string]string{b.ID: b.Content, c.ID: c.Content}
	for _, edit := range result.Edits[1:] {
		if applyTextChanges(before[edit.ID], edit.Changes) != after[edit.ID] || edit.Document.Content != after[edit.ID] {
			t.Fatalf("edit %+v does not take %q to %q", edit, before[edit.ID], after[edit.ID])
		}
	}
	if *result.Reply != (AgentReply{ID: a.ID, Title: "周报", Revision: a.Revision, Change: logged.ID, Links: links}) {
		t.Fatalf("reply = %+v", *result.Reply)
	}
	recent := []string{}
	for _, summary := range result.Recent {
		recent = append(recent, summary.ID)
	}
	if len(recent) != 3 || recent[0] != a.ID || result.Recent[0].Title != "周报" || !slices.Contains(recent, b.ID) || !slices.Contains(recent, c.ID) {
		t.Fatalf("recent = %+v, want a, b and c", result.Recent)
	}
}

// A link from the renamed document to itself follows too, and the document is
// logged once, with its text from before.
func TestAgentRenameRewritesLinksInItself(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "目录：[[草稿 3]]")
	result := agentTestRename(t, w, a.ID, "周报")
	after := agentTestGet(t, w, a.ID)
	if after.Content != "目录：[[周报]]" || after.Title != "周报" || result.Reply.Revision != after.Revision {
		t.Fatalf("renamed = %q titled %q, reply %+v", after.Content, after.Title, result.Reply)
	}
	if want := []AgentRef{{ID: a.ID, Title: "周报"}}; !reflect.DeepEqual(result.Reply.Links.Updated, want) {
		t.Fatalf("updated = %+v, want %+v", result.Reply.Links.Updated, want)
	}
	if len(result.Edits) != 1 || applyTextChanges(a.Content, result.Edits[0].Changes) != after.Content || result.Edits[0].Document.Title != "周报" {
		t.Fatalf("edits = %+v, want one that retitles a and changes its link", result.Edits)
	}
	want := agentChangeDoc{ID: a.ID, Title: "周报", BeforeTitle: "草稿 3", BeforeCustom: true, Before: agentStateHash(&a), After: agentStateHash(&after)}
	if len(w.agentLog) != 1 || !reflect.DeepEqual(w.agentLog[0].Docs, []agentChangeDoc{want}) {
		t.Fatalf("log = %+v, want a once: %+v", w.agentLog, want)
	}
	if text, ok := w.agentBefore(result.Reply.Change, a.ID); !ok || text != a.Content {
		t.Fatalf("text kept from before = %q, %v", text, ok)
	}
}

func TestAgentRenameKeepsLinksWhenAmbiguousOrInvalid(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "正文")
	agentTestDoc(t, w, "", "# 草稿 3\n同名的另一篇")
	b := agentTestDoc(t, w, "", "# 引用\n[[草稿 3]] [[周报]]")
	check := func(result AgentResult, id, title, note string) {
		t.Helper()
		if got := agentTestGet(t, w, id); got.Title != title || !got.CustomTitle {
			t.Fatalf("title = %q (custom %v), want %q", got.Title, got.CustomTitle, title)
		}
		if got := agentTestGet(t, w, b.ID); got.Content != b.Content || got.Revision != b.Revision {
			t.Fatalf("links changed to %q (revision %d)", got.Content, got.Revision)
		}
		if links := result.Reply.Links; links == nil || links.Note != note || len(links.Updated) != 0 || len(links.Skipped) != 0 {
			t.Fatalf("links = %+v, want none changed, noted %q", links, note)
		}
		if ids := agentTestEditIDs(result.Edits); !reflect.DeepEqual(ids, []string{id}) || len(result.Edits[0].Changes) != 0 || result.Edits[0].Document.Title != title {
			t.Fatalf("edits = %+v, want only the new title", result.Edits)
		}
		if logged := w.agentLog[len(w.agentLog)-1]; logged.ID != result.Reply.Change || logged.Action != "rename" || logged.NewTitle != title || len(logged.Docs) != 1 {
			t.Fatalf("log entry = %+v, want the rename alone", logged)
		}
	}

	// Another document is titled 草稿 3 too, so [[草稿 3]] is not only a's.
	// The user typing in b does not hold the rename up, since b stays as it is.
	result := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "rename", Args: AgentArgs{ID: a.ID, Title: "周报"}, CurrentID: b.ID, Editing: true})
	check(result, a.ID, "周报", "ambiguous")
	if got := string(agentTestJSON(t, result.Reply.Links)); got != `{"updated":[],"skipped":[],"note":"ambiguous"}` {
		t.Fatalf("links = %s", got)
	}
	// [[a|b]] would not be a link to it.
	check(agentTestRename(t, w, a.ID, "a|b"), a.ID, "a|b", "invalid-name")
	// A draft titled from nothing has no links to it.
	untitled := agentTestDoc(t, w, "", "```\ncode only\n```")
	check(agentTestRename(t, w, untitled.ID, "代码"), untitled.ID, "代码", "unnamed")
	if changes := w.AgentChanges(); len(changes) != 3 || changes[0].OldTitle != "Untitled Document" || changes[0].Links != 0 {
		t.Fatalf("log = %+v", changes)
	}
}

func TestAgentRenameRejects(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "正文")
	agentTestDoc(t, w, "周报", "另一篇")
	agentTestDoc(t, w, "", "# 会议\n标题来自这一行")
	_, file := openFile(t, w, "note.md", "文件正文\n")
	for _, tc := range []struct{ name, id, title, key string }{
		{"an opened file", file.ID, "新名字", "bRenameExistingFile"},
		{"the title of another document", a.ID, "周报", "bAgentTitleTaken"},
		{"a title another document has from its heading", a.ID, " 会议 ", "bAgentTitleTaken"},
		{"a blank title", a.ID, "  ", "bNameRequired"},
		{"a document that is not there", "missing", "新名字", "bDocumentMissing"},
	} {
		if _, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "rename", Args: AgentArgs{ID: tc.id, Title: tc.title}}, "en"); agentTestErrorKey(err) != tc.key {
			t.Errorf("renaming to %s: error %v, want %s", tc.name, err, tc.key)
		}
	}
	_, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "rename", Args: AgentArgs{ID: a.ID, Title: "周报"}}, "en")
	if got := errorIn(err, "en"); got != "Another document is already titled “周报”." {
		t.Errorf("message = %q", got)
	}
	if got := errorIn(err, "zh-Hans"); got != "已经有文稿叫「周报」" {
		t.Errorf("message = %q", got)
	}
	if got := agentTestGet(t, w, a.ID); got.Title != "草稿 3" || got.Revision != a.Revision {
		t.Fatalf("refused renames changed the draft to %q (revision %d)", got.Title, got.Revision)
	}
	if got := agentTestGet(t, w, file.ID); got.Title != "note.md" || got.CustomTitle {
		t.Fatalf("the file was renamed to %q", got.Title)
	}
	if len(w.agentLog) != 0 {
		t.Fatalf("refused renames were logged: %+v", w.agentLog)
	}

	// A draft's own title is not another's; renaming to it changes and logs
	// nothing.
	same := agentTestRename(t, w, a.ID, " 草稿 3 ")
	if same.Reply.Change != "" || same.Reply.Title != "草稿 3" || len(same.Edits) != 0 || len(same.Recent) != 0 || len(w.agentLog) != 0 {
		t.Fatalf("renaming to the same title: %+v", same)
	}
}

func TestAgentRenameBusyWhenALinkingDocIsBeingEdited(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "正文")
	b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
	for _, typing := range []Document{b, a} {
		_, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "rename", Args: AgentArgs{ID: a.ID, Title: "周报"}, CurrentID: typing.ID, Editing: true}, "en")
		var catalog *catalogError
		if !errors.As(err, &catalog) || catalog.Key != "bAgentBusy" || catalog.Args["title"] != typing.Title {
			t.Errorf("typing in %s: error %v, want bAgentBusy naming it", typing.Title, err)
		}
	}
	if got := agentTestGet(t, w, a.ID); got.Title != "草稿 3" {
		t.Fatalf("the title changed to %q while the user typed", got.Title)
	}
	if got := agentTestGet(t, w, b.ID); got.Content != b.Content || got.Revision != b.Revision {
		t.Fatalf("the document being typed in changed to %q (revision %d)", got.Content, got.Revision)
	}
	if len(w.agentLog) != 0 {
		t.Fatalf("busy renames were logged: %+v", w.agentLog)
	}
}

func TestAgentRenameSkipsChangedFile(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "正文")
	b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
	p, c := openFile(t, w, "c.md", "[[草稿 3]]\n")
	rewrite(t, p, "另一个应用写的 [[草稿 3]]\n")
	result := agentTestRename(t, w, a.ID, "周报")
	if want := []AgentSkip{{ID: c.ID, Title: "c.md", Reason: "disk_changed"}}; !reflect.DeepEqual(result.Reply.Links.Skipped, want) {
		t.Fatalf("skipped = %+v, want %+v", result.Reply.Links.Skipped, want)
	}
	if want := []AgentRef{{ID: b.ID, Title: "引用"}}; !reflect.DeepEqual(result.Reply.Links.Updated, want) {
		t.Fatalf("updated = %+v, want %+v", result.Reply.Links.Updated, want)
	}
	if got := agentTestGet(t, w, b.ID).Content; got != "# 引用\n见 [[周报]]" {
		t.Fatalf("b = %q", got)
	}
	if file, err := os.ReadFile(p); err != nil || string(file) != "另一个应用写的 [[草稿 3]]\n" {
		t.Fatalf("file = %q, %v: the other app's text must stay", file, err)
	}
	if got := agentTestGet(t, w, c.ID); got.Content != c.Content || got.Revision != c.Revision {
		t.Fatalf("c = %q (revision %d)", got.Content, got.Revision)
	}
	if ids := agentTestEditIDs(result.Edits); !reflect.DeepEqual(ids, []string{a.ID, b.ID}) || len(result.Recent) != 2 {
		t.Fatalf("edits for %v, recent %+v: c did not change", ids, result.Recent)
	}
	if docs := w.agentLog[0].Docs; len(docs) != 2 || docs[1].ID != b.ID {
		t.Fatalf("logged documents = %+v, want a and b", docs)
	}
}

// A file that cannot be written is left as it was, not changed in its draft
// alone.
func TestAgentRenameSkipsFileThatCannotBeWritten(t *testing.T) {
	requirePermissionChecks(t)
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "正文")
	locked := filepath.Join(t.TempDir(), "locked.md")
	if err := os.WriteFile(locked, []byte("[[草稿 3]]\n"), 0400); err != nil {
		t.Fatal(err)
	}
	state, err := w.Open(locked)
	if err != nil {
		t.Fatal(err)
	}
	file := state.Current
	result := agentTestRename(t, w, a.ID, "周报")
	if want := []AgentSkip{{ID: file.ID, Title: "locked.md", Reason: "failed"}}; !reflect.DeepEqual(result.Reply.Links.Skipped, want) || len(result.Reply.Links.Updated) != 0 {
		t.Fatalf("links = %+v, want %+v skipped", result.Reply.Links, want)
	}
	if b, err := os.ReadFile(locked); err != nil || string(b) != "[[草稿 3]]\n" {
		t.Fatalf("file = %q, %v", b, err)
	}
	if got := agentTestAsShown(agentTestGet(t, w, file.ID)); !reflect.DeepEqual(got, agentTestAsShown(file)) {
		t.Fatalf("file's document = %+v, want it as it was: %+v", got, agentTestAsShown(file))
	}
	if got := agentTestGet(t, w, a.ID).Title; got != "周报" || len(result.Edits) != 1 || len(w.agentLog[0].Docs) != 1 {
		t.Fatalf("title %q, edits %+v, log %+v", got, result.Edits, w.agentLog)
	}
}

// A rename that cannot be logged is undone: the title, the links and the
// files go back, with the revisions the page holds.
func TestAgentRenameThatCannotBeLoggedIsUndone(t *testing.T) {
	w := agentTestWorkspace(t)
	// The title comes from the heading, and the draft links to itself.
	a := agentTestDoc(t, w, "", "# 草稿 3\n见 [[草稿 3]]")
	b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
	p, c := openFile(t, w, "c.md", "[[草稿 3]]\n")
	before := map[string]Document{}
	for _, id := range []string{a.ID, b.ID, c.ID} {
		before[id] = agentTestAge(t, w, id)
	}
	if before[a.ID].Title != "草稿 3" || before[a.ID].CustomTitle {
		t.Fatalf("a = %+v, want its title from its heading", before[a.ID])
	}
	agentTestBlockLog(t, w)
	result, err := w.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "rename", Args: AgentArgs{ID: a.ID, Title: "周报"}}, "en")
	if err == nil || result.Reply != nil {
		t.Fatalf("result %+v, error %v: a rename that cannot be logged must fail", result, err)
	}
	for id, doc := range before {
		if got := agentTestAsShown(agentTestGet(t, w, id)); !reflect.DeepEqual(got, agentTestAsShown(doc)) {
			t.Fatalf("document = %+v, want it as the page saw it: %+v", got, agentTestAsShown(doc))
		}
	}
	if file, err := os.ReadFile(p); err != nil || string(file) != "[[草稿 3]]\n" {
		t.Fatalf("file = %q, %v, want the text from before", file, err)
	}
	if len(w.agentLog) != 0 {
		t.Fatalf("%d changes logged", len(w.agentLog))
	}
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	for id, doc := range before {
		got := reopened.docs[id]
		if got == nil || got.Title != doc.Title || got.CustomTitle != doc.CustomTitle || got.Content != doc.Content || got.Revision != doc.Revision || got.Updated != doc.Updated {
			t.Fatalf("after reopening: %+v, want %+v", got, doc)
		}
	}
	// The page still holds the revisions it saw, so its next saves go in.
	for _, doc := range before {
		if _, err := w.Update(Edit{ID: doc.ID, Revision: doc.Revision, Content: doc.Content + "接着写\n", Position: doc.Position}); err != nil {
			t.Fatalf("the page's next save of %s: %v", doc.Title, err)
		}
	}
}

func TestAgentRenameSkipsLinksWhenNewTitleDoesNotRoundTripAsLink(t *testing.T) {
	for _, bad := range []string{`foo\`, `foo\\\`} {
		t.Run(bad, func(t *testing.T) {
			w := agentTestWorkspace(t)
			target := agentTestDoc(t, w, "目标", "目标正文")
			linker := agentTestDoc(t, w, "引用者", "参见 [[目标]]。")
			res := agentTestRename(t, w, target.ID, bad)
			if res.Reply == nil || res.Reply.Links == nil || res.Reply.Links.Note != "invalid-name" {
				t.Fatalf("links = %+v, want note invalid-name", res.Reply)
			}
			if got := agentTestGet(t, w, linker.ID).Content; got != "参见 [[目标]]。" {
				t.Fatalf("linker content = %q, want links untouched", got)
			}
		})
	}
}
