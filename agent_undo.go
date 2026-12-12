package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AgentUndoDoc is what undoing a change did to a document. Title is the title
// the document has after the undo, or the one in the log when the document is
// gone. Copy is the title of the recovery copy that keeps the text from
// before the change, when the document changed since.
type AgentUndoDoc struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Result string `json:"result"`         // restored | recovery | kept | missing | title-changed | file-missing
	Copy   string `json:"copy,omitempty"` // title of the recovery copy
}

// UndoAgentChange undoes the change id from the log and marks it undone, so
// that it is not undone twice. A document that is as the change left it goes
// back to how it was before; one that changed since keeps what it has, so
// that nothing written since is lost (see undoNew, undoRevise, undoDelete and
// undoRename). Undo says what became of the document, and Edits, Recent,
// Deleted and State tell the page, as they do for a change. The user asks for
// the undo, and the page saves their typing before it calls this, so it does
// not wait for the user to stop typing. The undo is not logged. Titles are in
// locale, or in the interface's language when it is empty.
func (w *Workspace) UndoAgentChange(id, locale string) (AgentResult, error) {
	locale = agentLocale(locale)
	w.mu.Lock()
	defer w.mu.Unlock()
	i, err := w.agentChangeIndex(id)
	if err != nil {
		return AgentResult{}, err
	}
	c := w.agentLog[i]
	if c.Undone != 0 {
		return AgentResult{}, messageError("bAgentAlreadyUndone", nil)
	}
	current := w.current
	result := newAgentResult()
	var undone AgentUndoDoc
	switch c.Action {
	case "new":
		undone, err = w.undoNew(c.Docs[0], &result, locale)
	case "append", "write", "tag":
		undone, err = w.undoRevise(c, &result, locale)
	case "delete":
		undone, err = w.undoDelete(c.Docs[0], &result, locale)
	case "rename":
		undone, err = w.undoRename(c, &result, locale)
	default:
		err = fmt.Errorf("agent change %s: cannot undo %q", c.ID, c.Action)
	}
	if err != nil {
		return AgentResult{}, err // nothing changed, so the change can be undone later
	}
	result.Undo = []AgentUndoDoc{undone}
	if w.current != current {
		state := valueIn(w.snapshot(), locale).(WorkspaceState)
		result.State = &state
	}
	// The documents stay as the undo left them even when the mark cannot be
	// written, and the result goes back without an error: the user asked for
	// them as they are now, and the page needs the edits to keep in step.
	// markAgentUndone keeps the mark in memory all the same, so the change can
	// be undone a second time only once the workspace is opened again, and
	// that undo changes nothing: a new document this undo took away is gone
	// and a deleted one it put back is listed ("restored"), a text it put
	// back is as before ("restored"), a title it put back stays as it is
	// ("title-changed", or "restored" when the text gives the new title), and
	// what it left alone is left alone again. The one exception is a text
	// this undo kept in a recovery copy: it goes to a second copy.
	_ = w.markAgentUndone(c.ID, w.clock())
	return result, nil
}

// undoneAs is what the undo says it did to the document doc of a change: the
// title is the one d has now in locale, or the one in the log when d is gone.
func undoneAs(d *Document, doc agentChangeDoc, result, locale string) AgentUndoDoc {
	title := doc.Title
	if d != nil {
		title = documentIn(*d, locale).Title
	}
	return AgentUndoDoc{ID: doc.ID, Title: title, Result: result}
}

// undoNew moves a draft an agent created to the trash, as deleting it does. A
// draft that changed since stays ("kept"): what was written in it would go
// too, and there is no text from before to keep. One that is gone already
// counts as undone.
func (w *Workspace) undoNew(doc agentChangeDoc, result *AgentResult, locale string) (AgentUndoDoc, error) {
	d := w.docs[doc.ID]
	if d == nil {
		return undoneAs(nil, doc, "restored", locale), nil
	}
	if agentStateHash(d) != doc.After {
		return undoneAs(d, doc, "kept", locale), nil
	}
	undone := undoneAs(d, doc, "restored", locale)
	// An error that comes with the folder is about the positions or the
	// index: the draft is in the trash all the same.
	if folder, err := w.deleteLocked(d); folder == "" {
		return AgentUndoDoc{}, err
	}
	result.Deleted = append(result.Deleted, d.ID)
	return undone, nil
}

// undoRevise puts back the text a document had before an agent appended to,
// rewrote or retagged it. That is a save like the user's, so an opened file
// is written too. A document that changed since, or is gone, keeps what it
// has, and the text from before goes to a recovery copy beside it; one that
// is as it was before the change already needs nothing. Nothing changes when
// the log no longer has that text ("missing").
func (w *Workspace) undoRevise(c agentChange, result *AgentResult, locale string) (AgentUndoDoc, error) {
	doc := c.Docs[0]
	d := w.docs[doc.ID]
	if d != nil && agentStateHash(d) == doc.Before {
		return undoneAs(d, doc, "restored", locale), nil
	}
	text, ok := w.agentBefore(c.ID, doc.ID)
	if !ok {
		return undoneAs(d, doc, "missing", locale), nil
	}
	if d == nil || agentStateHash(d) != doc.After {
		backup, err := w.recoveryCopy(d, doc.BeforeTitle, text)
		if err != nil {
			return AgentUndoDoc{}, err
		}
		shown := documentIn(*backup, locale)
		result.Recent = append(result.Recent, summaryOf(&shown))
		undone := undoneAs(d, doc, "recovery", locale)
		undone.Copy = shown.Title
		return undone, nil
	}
	prev := d.Content
	if _, err := w.updateLocked(Edit{ID: d.ID, Revision: d.Revision, Content: text, Position: d.Position}); err != nil {
		return AgentUndoDoc{}, err
	}
	shown := documentIn(*d, locale)
	result.Edits = append(result.Edits, AgentEdit{ID: d.ID, Changes: textChangesBetween(prev, d.Content), Document: shown})
	result.Recent = append(result.Recent, summaryOf(&shown))
	return undoneAs(d, doc, "restored", locale), nil
}

// undoDelete brings a document an agent deleted back from the trash, with its
// pictures. One whose draft the trash no longer has is "missing". One that
// cannot come back is an error, and stays in the trash with its pictures, to
// be undone later. An opened file comes back to the sidebar even when it is no
// longer on disk ("file-missing").
func (w *Workspace) undoDelete(doc agentChangeDoc, result *AgentResult, locale string) (AgentUndoDoc, error) {
	if doc.Path != "" {
		if existing := w.docFor(doc.Path); existing != nil && existing.ID != doc.ID {
			return undoneAs(existing, doc, "kept", locale), nil
		}
	}
	d, err := w.restoreTrashed(doc.Trash, doc.ID)
	if d == nil {
		if errors.Is(err, os.ErrNotExist) {
			return undoneAs(nil, doc, "missing", locale), nil
		}
		return AgentUndoDoc{}, err
	}
	// The only error that comes with the document is that its emptied folder
	// in the trash could not be removed: the document is back all the same.
	shown := documentIn(*d, locale)
	result.Recent = append(result.Recent, summaryOf(&shown))
	if d.Path != "" {
		if _, err := os.Stat(d.Path); errors.Is(err, os.ErrNotExist) {
			return undoneAs(d, doc, "file-missing", locale), nil
		}
	}
	return undoneAs(d, doc, "restored", locale), nil
}

// undoRename gives a draft an agent renamed the title it had before, unless
// the title changed again since ("title-changed") or the draft is gone
// ("missing"). A title of its own, or one with a suffix, goes back as it was,
// with whether it was its own and its suffix. A title its text gave goes back
// to being given by the text, as updateLocked gives it: the rename made the
// title the draft's own, so the heading may have changed since, and the title
// from before would last only until the next save. With the heading as it
// was, that is the title from before. The links that followed the rename
// follow back to the title the draft has now, by the rule they followed by
// (see relinkNote): [[new title]] must name the draft alone, and so must the
// title it has now. Otherwise the title goes back and the links stay. Only
// the links change in the documents that have them, so what was written in
// them since stays.
func (w *Workspace) undoRename(c agentChange, result *AgentResult, locale string) (AgentUndoDoc, error) {
	doc := c.Docs[0]
	d := w.docs[doc.ID]
	if d == nil {
		return undoneAs(nil, doc, "missing", locale), nil
	}
	if d.Path != "" || d.Title != c.NewTitle {
		return undoneAs(d, doc, "title-changed", locale), nil
	}
	title := doc.BeforeTitle
	if !doc.BeforeCustom && doc.BeforeSuffix == "" {
		title = inferredTitle(d.Content)
	}
	before := *d
	forward := w.relinkNote(d, title)
	d.Title, d.CustomTitle, d.GeneratedTitleSuffix = title, doc.BeforeCustom, doc.BeforeSuffix
	relink := forward == "" && w.relinkNote(d, c.NewTitle) == ""
	if err := w.persist(d); err != nil {
		*d = before
		return AgentUndoDoc{}, err
	}
	var edits []AgentEdit
	if relink {
		edits, _, _ = w.relinkLocked(c.NewTitle, title, locale)
	}
	result.addRetitled(retitleEdits(documentIn(*d, locale), edits))
	return undoneAs(d, doc, "restored", locale), nil
}

// restoreTrashed brings the document id back from the folder in the trash
// that deleteLocked moved it to, with its pictures, and lists it again. A
// document that is listed already stays as it is. Without the document, an
// error that wraps os.ErrNotExist says the trash no longer has its draft, and
// any other says it could not come back: the folder then holds the draft and
// the pictures as it did. The only error that comes with the document is that
// the emptied folder could not be removed. The caller holds w.mu.
func (w *Workspace) restoreTrashed(folder, id string) (*Document, error) {
	if d := w.docs[id]; d != nil {
		return d, nil
	}
	// trash names the folder after the document.
	if !safeID(id) || filepath.Base(folder) != folder || !strings.HasSuffix(folder, "-"+id) {
		return nil, fmt.Errorf("trash folder %q of %s: %w", folder, id, os.ErrNotExist)
	}
	b, err := readLimited(filepath.Join(w.root, "trash", folder, "draft.json"), 64<<20)
	if err != nil {
		return nil, err
	}
	d := &Document{}
	if json.Unmarshal(b, d) != nil || d.ID != id || len(d.Content) > maxDocument {
		return nil, fmt.Errorf("trash folder %q holds no draft of %s that can be read", folder, id)
	}
	moved, err := w.untrash(folder, id)
	if !moved {
		return nil, err
	}
	w.docs[id] = d
	return d, err
}
