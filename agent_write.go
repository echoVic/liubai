package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// AgentArgs are the arguments of a command of the liubai command.
type AgentArgs struct {
	ID       string   `json:"id,omitempty"`
	Query    string   `json:"query,omitempty"`
	Title    string   `json:"title,omitempty"`
	Tag      string   `json:"tag,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Add      []string `json:"add,omitempty"`
	Remove   []string `json:"remove,omitempty"`
	Limit    int      `json:"limit,omitempty"`
	Revision *int     `json:"revision,omitempty"`
	Content  string   `json:"content,omitempty"`
}

// AgentApplyRequest is a change an agent asks for, with what the page knows
// about the user's typing.
type AgentApplyRequest struct {
	Agent     string    `json:"agent"`
	Command   string    `json:"command"`
	Args      AgentArgs `json:"args"`
	CurrentID string    `json:"currentID,omitempty"` // the document open in the page
	Editing   bool      `json:"editing,omitempty"`   // the user is typing in it
}

// AgentReply is what the liubai command prints for a change.
type AgentReply struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Revision int         `json:"revision,omitempty"`
	Change   string      `json:"change,omitempty"`
	Warning  string      `json:"warning,omitempty"` // an opened file could not be written
	Links    *AgentLinks `json:"links,omitempty"`   // what a rename did to the links
}

// AgentEdit is a document whose text or title a change changed, for the page
// to show.
type AgentEdit struct {
	ID       string       `json:"id"`
	Changes  []TextChange `json:"changes"` // UTF-16 offsets into the content before
	Document Document     `json:"document"`
}

// AgentFailure is why a command failed, as the liubai command prints it.
type AgentFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// AgentResult is what a change did, for the command and for the page.
type AgentResult struct {
	Reply   *AgentReply     `json:"reply,omitempty"`
	Undo    []AgentUndoDoc  `json:"undo,omitempty"`  // what an undo did, document by document
	Error   *AgentFailure   `json:"error,omitempty"` // set by Desktop, never by Workspace
	Edits   []AgentEdit     `json:"edits"`
	Recent  []Summary       `json:"recent"` // created or changed documents, for the sidebar
	Deleted []string        `json:"deleted"`
	State   *WorkspaceState `json:"state,omitempty"` // when the current document changed
}

// newAgentResult is a result whose lists print as [] until something is in them.
func newAgentResult() AgentResult {
	return AgentResult{Edits: []AgentEdit{}, Recent: []Summary{}, Deleted: []string{}}
}

// AgentApply makes the change an agent asks for with the liubai command's new,
// append, write, rename, tag or delete, and logs it so that the user can undo
// it. It leaves alone a document the user is typing in. Titles are in locale,
// or in the interface's language when it is empty.
func (w *Workspace) AgentApply(req AgentApplyRequest, locale string) (AgentResult, error) {
	locale = agentLocale(locale)
	w.mu.Lock()
	defer w.mu.Unlock()
	switch req.Command {
	case "new":
		return w.agentNew(req, locale)
	case "append", "write", "tag":
		return w.agentRevise(req, locale)
	case "rename":
		return w.agentRename(req, locale)
	case "delete":
		return w.agentDelete(req, locale)
	}
	return AgentResult{}, messageError("bAgentUnknownCommand", map[string]any{"command": req.Command})
}

// agentBusy refuses a change to docs while the user is typing in one of them,
// so that the agent tries again in a few seconds.
func agentBusy(req AgentApplyRequest, locale string, docs ...*Document) error {
	if !req.Editing {
		return nil
	}
	for _, d := range docs {
		if d.ID == req.CurrentID {
			return messageError("bAgentBusy", map[string]any{"title": documentIn(*d, locale).Title})
		}
	}
	return nil
}

// agentTarget is the document the command names, unless the user is typing in it.
func (w *Workspace) agentTarget(req AgentApplyRequest, locale string) (*Document, error) {
	d := w.docs[req.Args.ID]
	if d == nil {
		return nil, messageError("bDocumentMissing", nil)
	}
	if err := agentBusy(req, locale, d); err != nil {
		return nil, err
	}
	return d, nil
}

// agentNew creates a draft without showing it.
func (w *Workspace) agentNew(req AgentApplyRequest, locale string) (AgentResult, error) {
	title := strings.TrimSpace(req.Args.Title)
	if title == "" && strings.TrimSpace(req.Args.Content) == "" {
		return AgentResult{}, messageError("bAgentNoContent", nil)
	}
	content, _, err := captureTags(req.Args.Content, req.Args.Tags)
	if err != nil {
		return AgentResult{}, err
	}
	if len(content) > maxDocument || !utf8.ValidString(content) {
		return AgentResult{}, messageError("bInvalidDocument", nil)
	}
	d, err := w.newLocked(content)
	if err != nil {
		return AgentResult{}, err
	}
	if title != "" {
		d.Title, d.CustomTitle = title, true
		if err := w.persist(d); err != nil {
			w.discard(d)
			return AgentResult{}, err
		}
	}
	shown := documentIn(*d, locale)
	change, err := w.recordAgentChange(agentChange{Agent: req.Agent, Action: "new", Docs: []agentChangeDoc{{
		ID: d.ID, Title: shown.Title, Created: true, After: agentStateHash(d),
	}}}, nil)
	if err != nil {
		w.discard(d) // no change stands without its entry in the log
		return AgentResult{}, err
	}
	result := newAgentResult()
	result.Reply = &AgentReply{ID: d.ID, Title: shown.Title, Revision: d.Revision, Change: change}
	result.Recent = append(result.Recent, summaryOf(&shown))
	return result, nil
}

// agentRevise appends to, rewrites or retags the document the command names.
func (w *Workspace) agentRevise(req AgentApplyRequest, locale string) (AgentResult, error) {
	args := req.Args
	if req.Command == "write" {
		if args.Revision == nil {
			return AgentResult{}, messageError("bAgentRevisionRequired", nil)
		}
		// Text that did not arrive must not empty the document.
		if strings.TrimSpace(args.Content) == "" {
			return AgentResult{}, messageError("bAgentNoContent", nil)
		}
	}
	d, err := w.agentTarget(req, locale)
	if err != nil {
		return AgentResult{}, err
	}
	before := *d
	var changes []TextChange
	switch req.Command {
	case "append":
		var appended CaptureAppendResult
		appended, err = w.appendLocked(CaptureRequest{Text: args.Content, Tags: args.Tags, TargetID: d.ID, Revision: -1})
		changes = appended.Changes
	case "write":
		err = w.agentReplace(d, *args.Revision, args.Content)
	case "tag":
		err = w.agentRetag(d, args.Add, args.Remove)
	}
	if err != nil {
		return AgentResult{}, err
	}
	result := newAgentResult()
	shown := documentIn(*d, locale)
	result.Reply = &AgentReply{ID: d.ID, Title: shown.Title, Revision: d.Revision}
	if d.Content == before.Content {
		return result, nil // nothing changed, so there is nothing to log or show
	}
	change, err := w.recordAgentChange(agentChange{Agent: req.Agent, Action: req.Command, Docs: []agentChangeDoc{{
		ID: d.ID, Title: shown.Title, Path: d.Path, BeforeTitle: before.Title, BeforeCustom: before.CustomTitle,
		Before: agentStateHash(&before), After: agentStateHash(d),
	}}}, map[string]string{d.ID: before.Content})
	if err != nil {
		return AgentResult{}, errors.Join(err, w.agentRestore(d, before))
	}
	if changes == nil {
		changes = textChangesBetween(before.Content, d.Content)
	}
	result.Reply.Change = change
	if d.Path != "" && d.StatusCode != "fileSaved" {
		result.Reply.Warning = shown.Status
	}
	result.Edits = append(result.Edits, AgentEdit{ID: d.ID, Changes: changes, Document: shown})
	result.Recent = append(result.Recent, summaryOf(&shown))
	return result, nil
}

// agentReplace gives d the text content as the user's saves do, unless an
// opened file changed on disk or revision is no longer d's. The same text
// leaves d as it is.
func (w *Workspace) agentReplace(d *Document, revision int, content string) error {
	w.check(d, false)
	if d.Conflict {
		return messageError("bDiskChanged", nil)
	}
	if revision != d.Revision {
		return messageError("bDocumentChanged", nil)
	}
	if content == d.Content {
		return nil
	}
	_, err := w.updateLocked(Edit{ID: d.ID, Revision: revision, Content: content, Position: d.Position})
	return err
}

// agentTagsOf returns the normalized tags in content's front matter, or nil
// when it has none.
func agentTagsOf(content string) []string {
	end := frontMatterEnd(content)
	if end == 0 {
		return nil
	}
	p, err := findTagsProperty(content, end)
	if err != nil || !p.found {
		return nil
	}
	tags, _ := normalizeTags(p.tags)
	return tags
}

// agentRetag adds the tags add to the front matter of d and then removes the
// tags remove. When the resulting normalized tag set is unchanged, d's content
// and formatting are left as they are.
func (w *Workspace) agentRetag(d *Document, add, remove []string) error {
	content, _, err := captureTags(d.Content, add)
	if err == nil {
		content, err = removeTags(content, remove)
	}
	if err != nil {
		return err
	}
	if slices.Equal(agentTagsOf(d.Content), agentTagsOf(content)) {
		return w.agentReplace(d, d.Revision, d.Content)
	}
	return w.agentReplace(d, d.Revision, content)
}

// agentDelete moves the document the command names to the trash, as the
// sidebar does.
func (w *Workspace) agentDelete(req AgentApplyRequest, locale string) (AgentResult, error) {
	d, err := w.agentTarget(req, locale)
	if err != nil {
		return AgentResult{}, err
	}
	current, last := w.current, len(w.docs) == 1
	_, positioned := w.positions[d.ID]
	title := documentIn(*d, locale).Title
	folder, err := w.deleteLocked(d)
	if folder == "" {
		return AgentResult{}, err
	}
	change := ""
	if err == nil {
		change, err = w.recordAgentChange(agentChange{Agent: req.Agent, Action: "delete", Docs: []agentChangeDoc{{
			ID: d.ID, Title: title, Path: d.Path, Trash: folder, BeforeTitle: d.Title, BeforeCustom: d.CustomTitle,
		}}}, nil)
	}
	if err != nil {
		return AgentResult{}, errors.Join(err, w.agentUndelete(d, folder, current, last, positioned))
	}
	result := newAgentResult()
	result.Reply = &AgentReply{ID: d.ID, Title: title, Change: change}
	result.Deleted = append(result.Deleted, d.ID)
	if w.current != current {
		state := valueIn(w.snapshot(), locale).(WorkspaceState)
		result.State = &state
	}
	return result, nil
}

// agentRestore puts d back as the page last saw it, before a change that
// cannot stand. Text that changed goes back through updateLocked, so an
// opened file is written again too. The title goes back as it was, with
// whether it is d's own, since a rename changes them and updateLocked may
// title a draft from its text; so do the revision and the time of the last
// change: a page that still holds that revision can then save as usual.
func (w *Workspace) agentRestore(d *Document, before Document) error {
	var writeErr error
	if d.Content != before.Content {
		if _, err := w.updateLocked(Edit{ID: d.ID, Revision: d.Revision, Content: before.Content, Position: before.Position}); err != nil {
			return err
		}
		if d.Path != "" && d.StatusCode != "fileSaved" {
			writeErr = fmt.Errorf("restore %s: %s", d.Path, d.StatusCode)
		}
	}
	d.Title, d.CustomTitle, d.GeneratedTitleSuffix = before.Title, before.CustomTitle, before.GeneratedTitleSuffix
	d.Revision, d.Updated = before.Revision, before.Updated
	return errors.Join(writeErr, w.persist(d))
}

// agentUndelete puts back d, which deleteLocked moved to the trash folder,
// when its deletion cannot stand: its draft and pictures, its saved position
// and the document that was current. When d was the last document, the empty
// draft that stood in for it goes.
func (w *Workspace) agentUndelete(d *Document, folder, current string, last, positioned bool) error {
	moved, err := w.untrash(folder, d.ID)
	if !moved {
		return err
	}
	if standIn := w.docs[w.current]; last && standIn != nil {
		w.discard(standIn)
	}
	w.docs[d.ID] = d
	if positioned {
		w.positions[d.ID] = d.Position
		w.positionsDirty = true
	}
	w.current = current
	return errors.Join(err, w.flushPositions(), w.saveIndex())
}

// textChangesBetween is the change that takes before to after: what lies
// between the start and the end they share. Its offsets count UTF-16 code
// units, as the editor does. There is none when the texts are the same.
func textChangesBetween(before, after string) []TextChange {
	if before == after {
		return nil
	}
	start := 0
	for start < len(before) && start < len(after) && before[start] == after[start] {
		start++
	}
	// The change starts and ends between characters, never inside one.
	for start > 0 && start < len(before) && !utf8.RuneStart(before[start]) {
		start--
	}
	end := 0
	for end < len(before)-start && end < len(after)-start && before[len(before)-1-end] == after[len(after)-1-end] {
		end++
	}
	for end > 0 && !utf8.RuneStart(before[len(before)-end]) {
		end--
	}
	from := searchUTF16Len(before[:start])
	return []TextChange{{From: from, To: from + searchUTF16Len(before[start:len(before)-end]), Insert: after[start : len(after)-end]}}
}
