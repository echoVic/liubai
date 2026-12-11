package main

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// agentTestUndo undoes the change id with titles in English, and fails the
// test when that does not work.
func agentTestUndo(t *testing.T, w *Workspace, id string) AgentResult {
	t.Helper()
	result, err := w.UndoAgentChange(id, "en")
	if err != nil {
		t.Fatalf("undo %s: %v", id, err)
	}
	return result
}

// agentTestUndone reports whether the log marks the change id as undone.
func agentTestUndone(w *Workspace, id string) bool {
	for _, c := range w.AgentChanges() {
		if c.ID == id {
			return !c.Undone.IsZero()
		}
	}
	return false
}

// agentTestCopies lists the recovery copies in w.
func agentTestCopies(w *Workspace) []Document {
	w.mu.Lock()
	defer w.mu.Unlock()
	var copies []Document
	for _, d := range w.docs {
		if d.GeneratedTitleSuffix == "recovery" {
			copies = append(copies, *d)
		}
	}
	return copies
}

// agentTestPicture puts a picture in the draft id and returns the Markdown
// that shows it and the file that holds it.
func agentTestPicture(t *testing.T, w *Workspace, id string) (markdown, file string) {
	t.Helper()
	im, err := w.ImportImage(id, "a.png", base64.StdEncoding.EncodeToString(tinyPNG()))
	if err != nil {
		t.Fatal(err)
	}
	return "![图](" + im.Destination + ")", filepath.Join(w.root, "assets", id, strings.TrimPrefix(im.Destination, "liubai-asset:"))
}

// agentTestTrashed has an agent delete a draft with a picture in it. It
// returns the draft as it was, the file the picture had, the change, and the
// folder in the trash that now holds both.
func agentTestTrashed(t *testing.T, w *Workspace) (d Document, file, change, folder string) {
	t.Helper()
	d = agentTestDoc(t, w, "第二篇", "")
	var picture string
	picture, file = agentTestPicture(t, w, d.ID)
	if _, err := w.Update(Edit{ID: d.ID, Revision: d.Revision, Content: "正文\n\n" + picture}); err != nil {
		t.Fatal(err)
	}
	d = agentTestGet(t, w, d.ID)
	change = agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: d.ID}}).Reply.Change
	folder = filepath.Join(w.root, "trash", w.agentLog[len(w.agentLog)-1].Docs[0].Trash)
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the picture did not go to the trash: %v", err)
	}
	return d, file, change, folder
}

func TestUndoRestoresUntouchedDocuments(t *testing.T) {
	const original = "---\ntags: [读书]\n---\n# 读书笔记\n\n第一段"
	for _, command := range []string{"append", "write", "tag"} {
		t.Run(command, func(t *testing.T) {
			w := agentTestWorkspace(t)
			d := agentTestDoc(t, w, "", original)
			args := map[string]AgentArgs{
				"append": {ID: d.ID, Content: "第二段"},
				"write":  {ID: d.ID, Revision: agentTestRevision(d.Revision), Content: "# 改写的标题\n\n改写的正文"},
				"tag":    {ID: d.ID, Add: []string{"工作"}, Remove: []string{"读书"}},
			}[command]
			change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: command, Args: args})
			changed := agentTestGet(t, w, d.ID)
			result := agentTestUndo(t, w, change.Reply.Change)
			got := agentTestGet(t, w, d.ID)
			if got.Content != original || got.Title != "读书笔记" || got.CustomTitle {
				t.Fatalf("after the undo = %q titled %q (custom %v), want it as before the %s", got.Content, got.Title, got.CustomTitle, command)
			}
			// The undo saves the text as the user does, so the revision moves on.
			if got.Revision != changed.Revision+1 {
				t.Fatalf("revision %d, want %d", got.Revision, changed.Revision+1)
			}
			if want := []AgentUndoDoc{{ID: d.ID, Title: "读书笔记", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
				t.Fatalf("undo = %+v, want %+v", result.Undo, want)
			}
			if len(result.Edits) != 1 || result.Edits[0].ID != d.ID || applyTextChanges(changed.Content, result.Edits[0].Changes) != original {
				t.Fatalf("edits = %+v, want one that takes the editor's text back", result.Edits)
			}
			if shown := result.Edits[0].Document; shown.Content != original || shown.Revision != got.Revision || shown.Title != "读书笔记" {
				t.Fatalf("edited document = %+v", shown)
			}
			if len(result.Recent) != 1 || result.Recent[0].ID != d.ID || result.Recent[0].Title != "读书笔记" ||
				len(result.Deleted) != 0 || result.State != nil || result.Reply != nil {
				t.Fatalf("result = %+v", result)
			}
			// The change is marked, and the undo is no change of its own.
			if changes := w.AgentChanges(); len(changes) != 1 || changes[0].Undone.IsZero() {
				t.Fatalf("log = %+v, want the %s alone, undone", changes, command)
			}
			if copies := agentTestCopies(w); len(copies) != 0 {
				t.Fatalf("recovery copies %+v of a document that did not change", copies)
			}
		})
	}

	t.Run("appends merged into one change", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "", original)
		first := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "第二段"}})
		second := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "第三段"}})
		if second.Reply.Change != first.Reply.Change {
			t.Fatalf("the appends were logged as %s and %s, want one change", first.Reply.Change, second.Reply.Change)
		}
		result := agentTestUndo(t, w, first.Reply.Change)
		if got := agentTestGet(t, w, d.ID).Content; got != original || result.Undo[0].Result != "restored" {
			t.Fatalf("after the undo = %q, %+v, want the text from before both appends", got, result.Undo)
		}
	})

	t.Run("new", func(t *testing.T) {
		w := agentTestWorkspace(t)
		other := agentTestDoc(t, w, "", "# 另一篇")
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "会议记录", Content: "# 议题\n"}})
		id := change.Reply.ID
		// The user opens it, but writes nothing in it.
		if _, err := w.Activate(id); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		if _, ok := w.docs[id]; ok {
			t.Fatal("the new draft is still listed")
		}
		if trashed, _ := filepath.Glob(filepath.Join(w.root, "trash", "*-"+id, "draft.json")); len(trashed) != 1 {
			t.Fatalf("trash = %v, want the new draft there", trashed)
		}
		if want := []AgentUndoDoc{{ID: id, Title: "会议记录", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		// The user saw it, so the page shows another, as for a delete.
		if !reflect.DeepEqual(result.Deleted, []string{id}) || result.State == nil || result.State.Current.ID != other.ID || w.current != other.ID {
			t.Fatalf("deleted %v, state %+v, want %s gone and %s shown", result.Deleted, result.State, id, other.ID)
		}
		if len(result.Edits) != 0 || len(result.Recent) != 0 {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("delete", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d, file, change, folder := agentTestTrashed(t, w)
		result := agentTestUndo(t, w, change)
		if got := agentTestGet(t, w, d.ID); got.Title != d.Title || got.Content != d.Content || got.Revision != d.Revision {
			t.Fatalf("back = %+v, want %+v", got, d)
		}
		for _, path := range []string{file, filepath.Join(w.root, "drafts", d.ID+".json")} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("not back: %v", err)
			}
		}
		if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the trash folder is still there: %v", err)
		}
		if want := []AgentUndoDoc{{ID: d.ID, Title: "第二篇", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if len(result.Recent) != 1 || result.Recent[0].ID != d.ID || result.Recent[0].Title != "第二篇" ||
			len(result.Edits) != 0 || len(result.Deleted) != 0 || result.State != nil {
			t.Fatalf("result = %+v, want the document back in the sidebar", result)
		}
		if got := string(agentTestJSON(t, result)); !strings.Contains(got, `"undo":[{"id":"`+d.ID+`","title":"第二篇","result":"restored"}]`) {
			t.Fatalf("result = %s", got)
		}
		// The trash folder is named to the second, so the document can go to
		// the trash again within it only once the folder is gone.
		agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: d.ID}})
	})
}

func TestUndoKeepsLaterEditsAsRecoveryCopy(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "周报", "")
	picture, _ := agentTestPicture(t, w, d.ID)
	earlier := "本周完成了 A。\n\n" + picture
	saved, err := w.Update(Edit{ID: d.ID, Revision: d.Revision, Content: earlier})
	if err != nil {
		t.Fatal(err)
	}
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
		ID: d.ID, Revision: agentTestRevision(saved.Revision), Content: "Agent 改写的周报",
	}})
	// The user goes on from what the agent wrote.
	written := agentTestGet(t, w, d.ID)
	mine, err := w.Update(Edit{ID: d.ID, Revision: written.Revision, Content: written.Content + "\n用户补充"})
	if err != nil {
		t.Fatal(err)
	}
	result := agentTestUndo(t, w, change.Reply.Change)
	if got := agentTestGet(t, w, d.ID); got.Content != mine.Content || got.Revision != mine.Revision || got.Title != "周报" {
		t.Fatalf("document = %q titled %q (revision %d), want the user's text kept", got.Content, got.Title, got.Revision)
	}
	copies := agentTestCopies(w)
	if len(copies) != 1 {
		t.Fatalf("recovery copies = %+v, want one", copies)
	}
	backup := copies[0]
	if shown := documentIn(backup, "en"); shown.Title != "周报 · Recovery Copy" || backup.Content != earlier || backup.Path != "" || backup.StatusCode != "draftSaved" {
		t.Fatalf("recovery copy = %q titled %q, path %q, status %s", backup.Content, shown.Title, backup.Path, backup.StatusCode)
	}
	// The copy has a picture of its own, as copies made by Reload do.
	if _, err := os.Stat(filepath.Join(w.root, "assets", backup.ID, digest(tinyPNG())[:24]+".png")); err != nil {
		t.Fatalf("the copy's picture: %v", err)
	}
	if want := []AgentUndoDoc{{ID: d.ID, Title: "周报", Result: "recovery", Copy: "周报 · Recovery Copy"}}; !reflect.DeepEqual(result.Undo, want) {
		t.Fatalf("undo = %+v, want %+v", result.Undo, want)
	}
	if len(result.Recent) != 1 || result.Recent[0].ID != backup.ID || result.Recent[0].Title != "周报 · Recovery Copy" ||
		len(result.Edits) != 0 || len(result.Deleted) != 0 || result.State != nil {
		t.Fatalf("result = %+v, want the copy in the sidebar and no edit", result)
	}
	if got := string(agentTestJSON(t, result.Undo)); !strings.Contains(got, `"copy":"周报 · Recovery Copy"`) {
		t.Fatalf("undo = %s", got)
	}
}

func TestUndoKeepsEditedNewDocument(t *testing.T) {
	w := agentTestWorkspace(t)
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "会议记录", Content: "# 议题\n"}})
	d := agentTestGet(t, w, change.Reply.ID)
	mine, err := w.Update(Edit{ID: d.ID, Revision: d.Revision, Content: d.Content + "用户写的结论\n"})
	if err != nil {
		t.Fatal(err)
	}
	result := agentTestUndo(t, w, change.Reply.Change)
	if got := agentTestGet(t, w, d.ID); got.Content != mine.Content || got.Revision != mine.Revision {
		t.Fatalf("document = %q, want the user's text kept", got.Content)
	}
	if want := []AgentUndoDoc{{ID: d.ID, Title: "会议记录", Result: "kept"}}; !reflect.DeepEqual(result.Undo, want) {
		t.Fatalf("undo = %+v, want %+v", result.Undo, want)
	}
	if len(result.Deleted) != 0 || len(result.Edits) != 0 || len(result.Recent) != 0 || result.State != nil {
		t.Fatalf("result = %+v", result)
	}
	if trashed, _ := filepath.Glob(filepath.Join(w.root, "trash", "*-"+d.ID)); len(trashed) != 0 {
		t.Fatalf("trash = %v", trashed)
	}
	if !agentTestUndone(w, change.Reply.Change) {
		t.Fatal("the change is not marked undone")
	}
}

func TestUndoRenameRevertsTitleAndLinks(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "本周要点")
	b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
	change := agentTestRename(t, w, a.ID, "周报")
	linked := agentTestGet(t, w, b.ID)
	if linked.Content != "# 引用\n见 [[周报]]" {
		t.Fatalf("b = %q", linked.Content)
	}
	// The user links to the new title once more.
	mine, err := w.Update(Edit{ID: b.ID, Revision: linked.Revision, Content: linked.Content + "\n另一处 [[周报]]"})
	if err != nil {
		t.Fatal(err)
	}
	count := len(w.docs)
	result := agentTestUndo(t, w, change.Reply.Change)
	if got := agentTestGet(t, w, a.ID); got.Title != "草稿 3" || !got.CustomTitle || got.Content != a.Content || got.Revision != a.Revision {
		t.Fatalf("a = %q titled %q (custom %v, revision %d)", got.Content, got.Title, got.CustomTitle, got.Revision)
	}
	want := "# 引用\n见 [[草稿 3]]\n另一处 [[草稿 3]]"
	if got := agentTestGet(t, w, b.ID).Content; got != want {
		t.Fatalf("b = %q, want %q", got, want)
	}
	// Only links changed in b, so nothing of it needs a recovery copy.
	if len(w.docs) != count || len(agentTestCopies(w)) != 0 {
		t.Fatalf("%d documents, %d before the undo", len(w.docs), count)
	}
	if want := []AgentUndoDoc{{ID: a.ID, Title: "草稿 3", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
		t.Fatalf("undo = %+v, want %+v", result.Undo, want)
	}
	if ids := agentTestEditIDs(result.Edits); !reflect.DeepEqual(ids, []string{a.ID, b.ID}) {
		t.Fatalf("edits for %v, want a and then b", ids)
	}
	if own := result.Edits[0]; own.Changes == nil || len(own.Changes) != 0 || own.Document.Title != "草稿 3" {
		t.Fatalf("edit of a = %+v, want its title alone", own)
	}
	if edit := result.Edits[1]; applyTextChanges(mine.Content, edit.Changes) != want || edit.Document.Content != want {
		t.Fatalf("edit of b = %+v, want one that takes %q to %q", edit, mine.Content, want)
	}
	if len(result.Recent) != 2 || result.Recent[0].ID != a.ID || result.Recent[0].Title != "草稿 3" || result.Recent[1].ID != b.ID {
		t.Fatalf("recent = %+v, want a and b", result.Recent)
	}
}

// A title the text gave goes back to being given by the text, whose heading
// may have changed since the rename made the title the draft's own. The links
// follow it there, so they still name the draft once it is saved again.
func TestUndoRenameGivesAnAutomaticTitleBackAsTheTextHasIt(t *testing.T) {
	for _, tc := range []struct {
		name, heading string
		other         string // the title of a draft written since, if any
		title, link   string // the draft's title after the undo, and b's link
	}{
		{"the heading as it was", "草稿 3", "", "草稿 3", "草稿 3"},
		{"a new heading", "第三周", "", "第三周", "第三周"},
		// [[第三周]] would name both drafts, so b keeps its link.
		{"a new heading another draft has", "第三周", "第三周", "第三周", "周报"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := agentTestWorkspace(t)
			a := agentTestDoc(t, w, "", "# 草稿 3\n本周要点")
			b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
			change := agentTestRename(t, w, a.ID, "周报")
			if renamed := agentTestGet(t, w, a.ID); renamed.Title != "周报" || !renamed.CustomTitle {
				t.Fatalf("renamed to %q (custom %v)", renamed.Title, renamed.CustomTitle)
			}
			if tc.heading != "草稿 3" {
				renamed := agentTestGet(t, w, a.ID)
				if _, err := w.Update(Edit{ID: a.ID, Revision: renamed.Revision, Content: "# " + tc.heading + "\n本周要点"}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.other != "" {
				agentTestDoc(t, w, tc.other, "另一篇")
			}
			result := agentTestUndo(t, w, change.Reply.Change)
			got := agentTestGet(t, w, a.ID)
			if got.Title != tc.title || got.CustomTitle || got.GeneratedTitleSuffix != "" {
				t.Fatalf("a titled %q (custom %v, suffix %q), want %q from its text", got.Title, got.CustomTitle, got.GeneratedTitleSuffix, tc.title)
			}
			if want := []AgentUndoDoc{{ID: a.ID, Title: tc.title, Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
				t.Fatalf("undo = %+v, want %+v", result.Undo, want)
			}
			if want := "# 引用\n见 [[" + tc.link + "]]"; agentTestGet(t, w, b.ID).Content != want {
				t.Fatalf("b = %q, want %q", agentTestGet(t, w, b.ID).Content, want)
			}
			edited := []string{a.ID}
			if tc.link == tc.title {
				edited = append(edited, b.ID)
			}
			if ids := agentTestEditIDs(result.Edits); !reflect.DeepEqual(ids, edited) {
				t.Fatalf("edits for %v, want %v", ids, edited)
			}
			// The next save gives the draft the same title, which b's link
			// still names.
			if _, err := w.Update(Edit{ID: a.ID, Revision: got.Revision, Content: got.Content + "\n补充"}); err != nil {
				t.Fatal(err)
			}
			if title, ok := wikiTitle(agentTestGet(t, w, a.ID)); !ok || title != tc.title {
				t.Fatalf("after a save, a is linked to as %q (%v), want %q", title, ok, tc.title)
			}
		})
	}
}

func TestUndoRenameAfterTitleChanged(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "草稿 3", "本周要点")
	b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
	change := agentTestRename(t, w, a.ID, "周报")
	if _, err := w.Rename(a.ID, "月报"); err != nil {
		t.Fatal(err)
	}
	before := []Document{agentTestGet(t, w, a.ID), agentTestGet(t, w, b.ID)}
	result := agentTestUndo(t, w, change.Reply.Change)
	if want := []AgentUndoDoc{{ID: a.ID, Title: "月报", Result: "title-changed"}}; !reflect.DeepEqual(result.Undo, want) {
		t.Fatalf("undo = %+v, want %+v", result.Undo, want)
	}
	for _, doc := range before {
		if got := agentTestAsShown(agentTestGet(t, w, doc.ID)); !reflect.DeepEqual(got, agentTestAsShown(doc)) {
			t.Fatalf("document = %+v, want it as it was: %+v", got, agentTestAsShown(doc))
		}
	}
	if len(result.Edits) != 0 || len(result.Recent) != 0 || !agentTestUndone(w, change.Reply.Change) {
		t.Fatalf("result = %+v, want nothing changed and the change marked undone", result)
	}

	// A file is titled by its name, which the undo does not change.
	t.Run("a draft saved as a file of that name", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "草稿 3", "本周要点")
		change := agentTestRename(t, w, d.ID, "周报.md")
		if _, err := w.SaveAs(d.ID, filepath.Join(t.TempDir(), "周报.md")); err != nil {
			t.Fatal(err)
		}
		before := agentTestGet(t, w, d.ID)
		result := agentTestUndo(t, w, change.Reply.Change)
		if got := agentTestGet(t, w, d.ID); got.Title != "周报.md" || got.Path != before.Path || result.Undo[0].Result != "title-changed" {
			t.Fatalf("file titled %q at %q, undo %+v", got.Title, got.Path, result.Undo)
		}
	})
}

// The title goes back in any case; the links follow back only by the rule
// they followed by: [[周报]] named the draft alone, and [[草稿 3]] will.
func TestUndoRenameLeavesLinksWhenTheyCannotFollow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		since func(t *testing.T, w *Workspace)
	}{
		{"the old title is another's now", func(t *testing.T, w *Workspace) { agentTestDoc(t, w, "草稿 3", "另一篇") }},
		{"the new title is not its own alone", func(t *testing.T, w *Workspace) { agentTestDoc(t, w, "周报", "另一篇") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := agentTestWorkspace(t)
			a := agentTestDoc(t, w, "草稿 3", "本周要点")
			b := agentTestDoc(t, w, "", "# 引用\n见 [[草稿 3]]")
			change := agentTestRename(t, w, a.ID, "周报")
			linked := agentTestGet(t, w, b.ID)
			tc.since(t, w)
			result := agentTestUndo(t, w, change.Reply.Change)
			if got := agentTestGet(t, w, a.ID); got.Title != "草稿 3" || !got.CustomTitle || result.Undo[0].Result != "restored" {
				t.Fatalf("a titled %q (custom %v), undo %+v", got.Title, got.CustomTitle, result.Undo)
			}
			if got := agentTestGet(t, w, b.ID); got.Content != linked.Content || got.Revision != linked.Revision {
				t.Fatalf("b = %q (revision %d), want its links left as they are", got.Content, got.Revision)
			}
			if ids := agentTestEditIDs(result.Edits); !reflect.DeepEqual(ids, []string{a.ID}) {
				t.Fatalf("edits for %v, want a's title alone", ids)
			}
		})
	}

	t.Run("a draft without a name", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "", "```\ncode only\n```")
		change := agentTestRename(t, w, d.ID, "代码")
		b := agentTestDoc(t, w, "", "# 引用\n见 [[代码]]")
		result := agentTestUndo(t, w, change.Reply.Change)
		if got := agentTestGet(t, w, d.ID); got.CustomTitle || documentIn(got, "en").Title != "Untitled Document" || result.Undo[0].Title != "Untitled Document" {
			t.Fatalf("draft titled %q (custom %v), undo %+v", got.Title, got.CustomTitle, result.Undo)
		}
		// [[Untitled Document]] would not link to it, so b keeps its link.
		if got := agentTestGet(t, w, b.ID); got.Content != b.Content || got.Revision != b.Revision {
			t.Fatalf("b = %q (revision %d)", got.Content, got.Revision)
		}
	})

	// A recovery copy gets its suffix back, even after the workspace is
	// opened again.
	t.Run("a recovery copy", func(t *testing.T) {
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
		change := agentTestRename(t, w, d.ID, "整理后的笔记")
		if logged := w.agentLog[0].Docs[0]; logged.BeforeTitle != "笔记.md · 恢复副本" || logged.BeforeSuffix != "recovery" || logged.BeforeCustom {
			t.Fatalf("logged = %+v", logged)
		}
		reopened, err := openWorkspace(w.root)
		if err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, reopened, change.Reply.Change)
		if got := agentTestGet(t, reopened, d.ID); got.Title != "笔记.md · 恢复副本" || got.GeneratedTitleSuffix != "recovery" || got.CustomTitle {
			t.Fatalf("copy titled %q (suffix %q, custom %v)", got.Title, got.GeneratedTitleSuffix, got.CustomTitle)
		}
		if want := []AgentUndoDoc{{ID: d.ID, Title: "笔记.md · Recovery Copy", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
	})
}

func TestUndoReportsWhatIsGone(t *testing.T) {
	t.Run("a trash folder that is gone", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "旧稿", "正文")
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: d.ID}})
		if err := os.RemoveAll(filepath.Join(w.root, "trash", w.agentLog[0].Docs[0].Trash)); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		if want := []AgentUndoDoc{{ID: d.ID, Title: "旧稿", Result: "missing"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if _, ok := w.docs[d.ID]; ok || len(result.Recent) != 0 || !agentTestUndone(w, change.Reply.Change) {
			t.Fatalf("result = %+v", result)
		}
	})

	// The log names a folder in the trash; a path, even one that leads there,
	// is not read from.
	t.Run("a trash folder that is not the document's", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "旧稿", "正文")
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: d.ID}})
		trash := w.agentLog[0].Docs[0].Trash
		w.agentLog[0].Docs[0].Trash = "../trash/" + trash
		result := agentTestUndo(t, w, change.Reply.Change)
		if want := []AgentUndoDoc{{ID: d.ID, Title: "旧稿", Result: "missing"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if _, err := os.Stat(filepath.Join(w.root, "trash", trash, "draft.json")); err != nil {
			t.Fatalf("the document left the trash: %v", err)
		}
	})

	t.Run("a text that is gone", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "", "# 读书笔记\n第一段")
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "第二段"}})
		appended := agentTestGet(t, w, d.ID)
		if err := os.RemoveAll(filepath.Join(w.root, "agent", change.Reply.Change)); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		if want := []AgentUndoDoc{{ID: d.ID, Title: "读书笔记", Result: "missing"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if got := agentTestGet(t, w, d.ID); got.Content != appended.Content || got.Revision != appended.Revision || len(agentTestCopies(w)) != 0 {
			t.Fatalf("document = %q (revision %d), want it left as it is", got.Content, got.Revision)
		}
	})

	t.Run("a renamed draft that is gone", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "草稿 3", "正文")
		change := agentTestRename(t, w, d.ID, "周报")
		if _, err := w.Delete(d.ID); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		if want := []AgentUndoDoc{{ID: d.ID, Title: "周报", Result: "missing"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
	})

	t.Run("a new draft that is gone", func(t *testing.T) {
		w := agentTestWorkspace(t)
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "会议记录", Content: "正文"}})
		if _, err := w.Delete(change.Reply.ID); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		if want := []AgentUndoDoc{{ID: change.Reply.ID, Title: "会议记录", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if len(result.Deleted) != 0 || result.State != nil {
			t.Fatalf("result = %+v", result)
		}
	})

	// The pictures went to the trash with the document, so the copy keeps
	// the text alone.
	t.Run("a rewritten document that is gone", func(t *testing.T) {
		w := agentTestWorkspace(t)
		d := agentTestDoc(t, w, "周报", "")
		picture, _ := agentTestPicture(t, w, d.ID)
		earlier := "本周完成了 A。\n\n" + picture
		saved, err := w.Update(Edit{ID: d.ID, Revision: d.Revision, Content: earlier})
		if err != nil {
			t.Fatal(err)
		}
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
			ID: d.ID, Revision: agentTestRevision(saved.Revision), Content: "Agent 改写的周报",
		}})
		if _, err := w.Delete(d.ID); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		copies := agentTestCopies(w)
		if len(copies) != 1 || copies[0].Content != earlier || documentIn(copies[0], "en").Title != "周报 · Recovery Copy" {
			t.Fatalf("recovery copies = %+v, want one with the text from before", copies)
		}
		if _, err := os.Stat(filepath.Join(w.root, "assets", copies[0].ID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the copy has pictures: %v", err)
		}
		if want := []AgentUndoDoc{{ID: d.ID, Title: "周报", Result: "recovery", Copy: "周报 · Recovery Copy"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if len(result.Recent) != 1 || result.Recent[0].ID != copies[0].ID {
			t.Fatalf("recent = %+v, want the copy", result.Recent)
		}
	})

	t.Run("an opened file that is gone", func(t *testing.T) {
		w := agentTestWorkspace(t)
		p, file := openFile(t, w, "note.md", "文件正文\n")
		change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: file.ID}})
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		result := agentTestUndo(t, w, change.Reply.Change)
		if want := []AgentUndoDoc{{ID: file.ID, Title: "note.md", Result: "file-missing"}}; !reflect.DeepEqual(result.Undo, want) {
			t.Fatalf("undo = %+v, want %+v", result.Undo, want)
		}
		if got := agentTestGet(t, w, file.ID); got.Path != file.Path || got.Content != "文件正文\n" {
			t.Fatalf("document = %+v, want it back in the sidebar", got)
		}
		if len(result.Recent) != 1 || result.Recent[0].ID != file.ID {
			t.Fatalf("recent = %+v", result.Recent)
		}
	})
}

func TestUndoTwiceFails(t *testing.T) {
	w := agentTestWorkspace(t)
	base := agentTestBase()
	at := agentTestClock(w, base)
	d := agentTestDoc(t, w, "", "# 笔记\n原文")
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "追加"}})
	at(time.Minute)
	agentTestUndo(t, w, change.Reply.Change)
	if got := w.AgentChanges(); len(got) != 1 || !got[0].Undone.Equal(base.Add(time.Minute)) {
		t.Fatalf("log = %+v, want the change undone a minute after it was made, by the workspace's clock", got)
	}
	after := agentTestGet(t, w, d.ID)
	count := len(w.docs)
	_, err := w.UndoAgentChange(change.Reply.Change, "en")
	if agentTestErrorKey(err) != "bAgentAlreadyUndone" {
		t.Fatalf("error = %v, want bAgentAlreadyUndone", err)
	}
	if got := errorIn(err, "en"); got != "This change has already been undone." {
		t.Fatalf("message = %q", got)
	}
	if got := errorIn(err, "zh-Hans"); got != "这条改动已经撤回过了" {
		t.Fatalf("message = %q", got)
	}
	if got := agentTestGet(t, w, d.ID); got.Content != after.Content || got.Revision != after.Revision || len(w.docs) != count {
		t.Fatalf("the second undo changed the document to %q (revision %d)", got.Content, got.Revision)
	}
	// The mark is kept with the change.
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.UndoAgentChange(change.Reply.Change, "en"); agentTestErrorKey(err) != "bAgentAlreadyUndone" {
		t.Fatalf("after reopening: error %v, want bAgentAlreadyUndone", err)
	}
	// A change the log does not have cannot be undone.
	if _, err := w.UndoAgentChange("no-such-change", "en"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("undoing an unknown change: %v, want an error that says it does not exist", err)
	}
}

func TestUndoAfterReopen(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "", "# 周报\n原文")
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
		ID: d.ID, Revision: agentTestRevision(d.Revision), Content: "# 周报\n改写",
	}})
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	result := agentTestUndo(t, reopened, change.Reply.Change)
	if want := []AgentUndoDoc{{ID: d.ID, Title: "周报", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
		t.Fatalf("undo = %+v, want %+v", result.Undo, want)
	}
	if got := agentTestGet(t, reopened, d.ID).Content; got != "# 周报\n原文" {
		t.Fatalf("document = %q", got)
	}
}

// The documents are back before the change is marked undone, so they stay
// back when the mark cannot be written, and the mark holds in memory.
func TestUndoKeepsDocumentsWhenTheMarkCannotBeWritten(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "", "# 笔记\n原文")
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "追加"}})
	// A folder stands where the entry's file goes.
	entry := filepath.Join(w.root, "agent", change.Reply.Change+".json")
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(entry, "x"), 0700); err != nil {
		t.Fatal(err)
	}
	result, err := w.UndoAgentChange(change.Reply.Change, "en")
	if err != nil || len(result.Undo) != 1 || result.Undo[0].Result != "restored" || len(result.Edits) != 1 {
		t.Fatalf("result %+v, error %v: the undo must stand", result, err)
	}
	if got := agentTestGet(t, w, d.ID).Content; got != "# 笔记\n原文" {
		t.Fatalf("document = %q", got)
	}
	if !agentTestUndone(w, change.Reply.Change) {
		t.Fatal("the change is not marked undone")
	}
	if _, err := w.UndoAgentChange(change.Reply.Change, "en"); agentTestErrorKey(err) != "bAgentAlreadyUndone" {
		t.Fatalf("a second undo: %v, want bAgentAlreadyUndone", err)
	}
}

// A deleted document comes back with its pictures or not at all: an undo
// that cannot finish leaves both in the trash, to undo later.
func TestUndoDeleteThatCannotFinishLeavesTheTrashAsItWas(t *testing.T) {
	for _, tc := range []struct {
		name string
		// obstacle keeps the document id from coming back, and returns what
		// takes it away again.
		obstacle func(t *testing.T, w *Workspace, id, folder string) (clear func())
	}{
		{"a folder where the pictures go", func(t *testing.T, w *Workspace, id, folder string) func() {
			return agentTestFolderAt(t, filepath.Join(w.root, "assets", id))
		}},
		// The pictures move first, so they go back to the trash.
		{"a folder where the draft goes", func(t *testing.T, w *Workspace, id, folder string) func() {
			return agentTestFolderAt(t, filepath.Join(w.root, "drafts", id+".json"))
		}},
		// The draft is there, so the document is not "missing".
		{"a draft that cannot be read", func(t *testing.T, w *Workspace, id, folder string) func() {
			draft := filepath.Join(folder, "draft.json")
			b, err := os.ReadFile(draft)
			if err == nil {
				err = os.WriteFile(draft, []byte("{"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			return func() {
				if err := os.WriteFile(draft, b, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := agentTestWorkspace(t)
			d, file, change, folder := agentTestTrashed(t, w)
			clear := tc.obstacle(t, w, d.ID, folder)
			if result, err := w.UndoAgentChange(change, "en"); err == nil {
				t.Fatalf("an undo that could not bring the document back succeeded: %+v", result)
			}
			if _, ok := w.docs[d.ID]; ok {
				t.Fatal("the document is listed")
			}
			for _, path := range []string{filepath.Join(folder, "draft.json"), filepath.Join(folder, "assets", filepath.Base(file))} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("not in the trash: %v", err)
				}
			}
			if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the picture left the trash without its draft: %v", err)
			}
			if agentTestUndone(w, change) {
				t.Fatal("a failed undo marked the change undone")
			}
			clear()
			result := agentTestUndo(t, w, change)
			if want := []AgentUndoDoc{{ID: d.ID, Title: "第二篇", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
				t.Fatalf("undo = %+v, want %+v", result.Undo, want)
			}
			if got := agentTestGet(t, w, d.ID); got.Content != d.Content {
				t.Fatalf("document = %q, want %q", got.Content, d.Content)
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatalf("the picture is not back: %v", err)
			}
			if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the trash folder is still there: %v", err)
			}
		})
	}
}

// A deleted document comes back with its pictures even when the assets
// folder went with the last of them, and when its trash folder cannot be
// removed for what else is in it.
func TestUndoDeleteBringsThePicturesBack(t *testing.T) {
	for _, tc := range []struct {
		name string
		// before changes the workspace once the document is in the trash, and
		// says whether its folder stays there after the undo.
		before func(t *testing.T, w *Workspace, folder string) (stays bool)
	}{
		{"without the assets folder", func(t *testing.T, w *Workspace, folder string) bool {
			if err := os.Remove(filepath.Join(w.root, "assets")); err != nil {
				t.Fatal(err)
			}
			return false
		}},
		{"with something else in the trash folder", func(t *testing.T, w *Workspace, folder string) bool {
			if err := os.WriteFile(filepath.Join(folder, "note.txt"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			return true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := agentTestWorkspace(t)
			d, file, change, folder := agentTestTrashed(t, w)
			stays := tc.before(t, w, folder)
			result := agentTestUndo(t, w, change)
			if want := []AgentUndoDoc{{ID: d.ID, Title: "第二篇", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
				t.Fatalf("undo = %+v, want %+v", result.Undo, want)
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatalf("the picture is not back: %v", err)
			}
			if !agentTestUndone(w, change) {
				t.Fatal("the change is not marked undone")
			}
			if _, err := os.Stat(folder); stays != (err == nil) {
				t.Fatalf("the trash folder: %v, want it there %v", err, stays)
			}
		})
	}
}

// agentTestFolderAt puts a folder that is not empty at path, and returns what
// removes it.
func agentTestFolderAt(t *testing.T, path string) (clear func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "x"), 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

// A document the user already put back as it was before the change needs no
// recovery copy: the undo leaves it as it is.
func TestUndoOfATextAlreadyPutBack(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "", "# 读书笔记\n\n第一段")
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "第二段"}})
	appended := agentTestGet(t, w, d.ID)
	if _, err := w.Update(Edit{ID: d.ID, Revision: appended.Revision, Content: d.Content}); err != nil {
		t.Fatal(err)
	}
	docs := agentTestDocs(w)
	result := agentTestUndo(t, w, change.Reply.Change)
	if want := []AgentUndoDoc{{ID: d.ID, Title: "读书笔记", Result: "restored"}}; !reflect.DeepEqual(result.Undo, want) {
		t.Fatalf("undo = %+v, want %+v", result.Undo, want)
	}
	if len(result.Edits) != 0 || len(result.Recent) != 0 || len(result.Deleted) != 0 || result.State != nil {
		t.Fatalf("result = %+v, want nothing to show", result)
	}
	if got := agentTestDocs(w); !reflect.DeepEqual(got, docs) {
		t.Fatalf("documents = %+v, want them as they were: %+v", got, docs)
	}
	if !agentTestUndone(w, change.Reply.Change) {
		t.Fatal("the change is not marked undone")
	}
}

// agentTestDocs is every document in w, by ID.
func agentTestDocs(w *Workspace) map[string]Document {
	w.mu.Lock()
	defer w.mu.Unlock()
	docs := map[string]Document{}
	for id, d := range w.docs {
		docs[id] = *d
	}
	return docs
}

// When the mark is lost, the workspace opened again lets the change be undone
// once more. The first undo left nothing for the second to do.
func TestUndoAgainAfterTheMarkWasLost(t *testing.T) {
	for _, tc := range []struct {
		command string
		// change has an agent make the change, and returns its ID and what
		// the second undo says.
		change func(t *testing.T, w *Workspace) (string, AgentUndoDoc)
	}{
		{"new", func(t *testing.T, w *Workspace) (string, AgentUndoDoc) {
			change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "会议记录", Content: "# 议题\n"}})
			return change.Reply.Change, AgentUndoDoc{ID: change.Reply.ID, Title: "会议记录", Result: "restored"}
		}},
		{"append", func(t *testing.T, w *Workspace) (string, AgentUndoDoc) {
			d := agentTestDoc(t, w, "", "# 读书笔记\n\n第一段")
			change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: d.ID, Content: "第二段"}})
			return change.Reply.Change, AgentUndoDoc{ID: d.ID, Title: "读书笔记", Result: "restored"}
		}},
		{"delete", func(t *testing.T, w *Workspace) (string, AgentUndoDoc) {
			d := agentTestDoc(t, w, "旧稿", "正文")
			change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: d.ID}})
			return change.Reply.Change, AgentUndoDoc{ID: d.ID, Title: "旧稿", Result: "restored"}
		}},
		{"rename", func(t *testing.T, w *Workspace) (string, AgentUndoDoc) {
			d := agentTestDoc(t, w, "旧稿", "正文")
			change := agentTestRename(t, w, d.ID, "新稿")
			return change.Reply.Change, AgentUndoDoc{ID: d.ID, Title: "旧稿", Result: "title-changed"}
		}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			w := agentTestWorkspace(t)
			change, want := tc.change(t, w)
			agentTestUndo(t, w, change)
			docs := agentTestDocs(w)
			w.agentLog[0].Undone = 0
			result := agentTestUndo(t, w, change)
			if !reflect.DeepEqual(result.Undo, []AgentUndoDoc{want}) {
				t.Fatalf("undo = %+v, want %+v", result.Undo, want)
			}
			if got := agentTestDocs(w); !reflect.DeepEqual(got, docs) {
				t.Fatalf("documents = %+v, want them left as they were: %+v", got, docs)
			}
		})
	}
}

// An undo that fails before it changes anything leaves the change to undo
// later.
func TestUndoChangesNothingWhenItFails(t *testing.T) {
	w := agentTestWorkspace(t)
	d := agentTestDoc(t, w, "", "# 笔记\n原文")
	change := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "write", Args: AgentArgs{
		ID: d.ID, Revision: agentTestRevision(d.Revision), Content: "# 笔记\nAgent 改写",
	}})
	written := agentTestGet(t, w, d.ID)
	// A folder where the draft goes keeps it from being saved.
	draft := filepath.Join(w.root, "drafts", d.ID+".json")
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(draft, "x"), 0700); err != nil {
		t.Fatal(err)
	}
	if result, err := w.UndoAgentChange(change.Reply.Change, "en"); err == nil {
		t.Fatalf("an undo that could not save the document succeeded: %+v", result)
	}
	if got := agentTestGet(t, w, d.ID); got.Content != written.Content || got.Revision != written.Revision {
		t.Fatalf("document = %q (revision %d), want it as the agent left it", got.Content, got.Revision)
	}
	if agentTestUndone(w, change.Reply.Change) {
		t.Fatal("a failed undo marked the change undone")
	}
	if err := os.RemoveAll(draft); err != nil {
		t.Fatal(err)
	}
	result := agentTestUndo(t, w, change.Reply.Change)
	if got := agentTestGet(t, w, d.ID).Content; got != "# 笔记\n原文" || result.Undo[0].Result != "restored" {
		t.Fatalf("document = %q, undo %+v, want the change undone once the draft can be saved", got, result.Undo)
	}
}

// Reload keeps the text the draft of a file held in a recovery copy, with
// the pictures it shows; undo makes its copies the same way.
func TestReloadRecoveryCopyKeepsTextAndPictures(t *testing.T) {
	w := agentTestWorkspace(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.png"), tinyPNG(), 0644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "note.md")
	if err := os.WriteFile(p, []byte("磁盘原文\n"), 0644); err != nil {
		t.Fatal(err)
	}
	state, err := w.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	file := state.Current
	// The draft holds text the file does not, with a picture beside the file.
	w.mu.Lock()
	w.docs[file.ID].Content = "没存进文件的一行\n\n![图](a.png)\n"
	w.mu.Unlock()
	rewrite(t, p, "磁盘上的新版本\n")
	count := len(w.docs)
	if _, err := w.Reload(file.ID); err != nil {
		t.Fatal(err)
	}
	if len(w.docs) != count+1 {
		t.Fatalf("%d documents after reloading, want %d", len(w.docs), count+1)
	}
	var backup Document
	for _, d := range w.docs {
		if d.ID != file.ID && d.GeneratedTitleSuffix == "recovery" {
			backup = *d
		}
	}
	name := digest(tinyPNG())[:24] + ".png"
	if got := documentIn(backup, "en"); got.Title != "note.md · Recovery Copy" || got.Path != "" || got.StatusCode != "draftSaved" || got.Conflict ||
		got.DiskHash != "" || got.Content != "没存进文件的一行\n\n![图](liubai-asset:"+name+")\n" {
		t.Fatalf("recovery copy = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(w.root, "assets", backup.ID, name)); err != nil {
		t.Fatalf("the copy's picture: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.root, "drafts", backup.ID+".json")); err != nil {
		t.Fatalf("the copy's draft: %v", err)
	}
	if got := agentTestGet(t, w, file.ID); got.Content != "磁盘上的新版本\n" || got.StatusCode != "fileSaved" {
		t.Fatalf("file = %q (%s), want what is on disk", got.Content, got.StatusCode)
	}
}

func TestAgentUndoDeleteKeepsReopenedFileSingle(t *testing.T) {
	w := agentTestWorkspace(t)
	p := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(p, []byte("原文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opened, err := w.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	deleted := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: opened.Current.ID}})
	reopened, err := w.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	result := agentTestUndo(t, w, deleted.Reply.Change)
	if len(result.Undo) != 1 || result.Undo[0].Result != "kept" || result.Undo[0].ID != opened.Current.ID {
		t.Fatalf("undo = %+v, want kept for deleted doc %s", result.Undo, opened.Current.ID)
	}
	count := 0
	w.mu.Lock()
	_, hasReopened := w.docs[reopened.Current.ID]
	_, hasDeleted := w.docs[opened.Current.ID]
	for _, d := range w.docs {
		if d.Path == reopened.Current.Path {
			count++
		}
	}
	w.mu.Unlock()
	if count != 1 || !hasReopened || hasDeleted {
		t.Fatalf("docs for %s = %d (reopened=%v deleted=%v), want 1 reopened only", reopened.Current.Path, count, hasReopened, hasDeleted)
	}
}
