package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	agentLogKeep  = 30 * 24 * time.Hour // how long a change stays in the log
	agentLogMerge = 10 * time.Minute    // appends this close together make one entry
)

// agentChange is one entry of the log of what agents changed. The data folder
// keeps it in agent/<ID>.json, and the full text each document had before the
// change in agent/<ID>/<document ID>.md. The ID is the milliseconds of the
// change and eight random hex digits, so sorting the names sorts by time.
type agentChange struct {
	ID       string           `json:"id"`
	Time     int64            `json:"time"` // unix ms of the latest change it covers
	Agent    string           `json:"agent"`
	Action   string           `json:"action"`          // new | append | write | tag | delete | rename
	Count    int              `json:"count,omitempty"` // appends merged into this entry
	Docs     []agentChangeDoc `json:"docs"`            // Docs[0] is the document the command named
	OldTitle string           `json:"oldTitle,omitempty"`
	NewTitle string           `json:"newTitle,omitempty"`
	Undone   int64            `json:"undone,omitempty"` // unix ms of the undo
}

// agentChangeDoc is what a change did to one document.
type agentChangeDoc struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Path         string `json:"path,omitempty"`
	Created      bool   `json:"created,omitempty"`
	Trash        string `json:"trash,omitempty"` // folder under trash/, for delete
	BeforeTitle  string `json:"beforeTitle,omitempty"`
	BeforeCustom bool   `json:"beforeCustom,omitempty"`
	BeforeSuffix string `json:"beforeSuffix,omitempty"` // GeneratedTitleSuffix before, for rename
	Before       string `json:"before,omitempty"`       // agentStateHash before
	After        string `json:"after,omitempty"`        // agentStateHash after
}

// AgentChangeView is an entry of the log as the Agent page lists it. Undone is
// the zero time for a change that was not undone. Links counts the documents
// whose links a rename updated, and Count the appends merged into an entry.
type AgentChangeView struct {
	ID, Agent, Action, Title, OldTitle, NewTitle string
	Time, Undone                                 time.Time
	Links, Count                                 int
}

// agentStateHash identifies what undoing a change compares: the title and the
// content of a document. Revisions are left out, so a state is still the same
// after the workspace is opened again.
func agentStateHash(d *Document) string {
	return digest([]byte(d.Title + "\x00" + d.Content))
}

// continuesAgentChange reports whether c, made at ms, goes on with last, the
// newest entry: the same agent appending to the same document again within ten
// minutes, with the document as that entry left it.
func continuesAgentChange(last, c agentChange, ms int64) bool {
	return last.Action == "append" && c.Action == "append" && last.Agent == c.Agent &&
		last.Undone == 0 && ms-last.Time < agentLogMerge.Milliseconds() &&
		last.Docs[0].ID == c.Docs[0].ID && last.Docs[0].After == c.Docs[0].Before
}

// recordAgentChange logs a change that was made and returns the ID of its
// entry. before holds the full text each document had before the change, by
// document ID. An append that goes on with the newest entry (see
// continuesAgentChange) is merged into it instead, and keeps no text of its
// own: the entry returned is then the one it was merged into. The caller holds
// w.mu.
func (w *Workspace) recordAgentChange(c agentChange, before map[string]string) (string, error) {
	if len(c.Docs) == 0 {
		return "", errors.New("an agent change must name a document")
	}
	ms := w.clock().UnixMilli()
	if n := len(w.agentLog); n > 0 && continuesAgentChange(w.agentLog[n-1], c, ms) {
		merged := w.agentLog[n-1]
		merged.Docs = slices.Clone(merged.Docs) // the entry stays as it was if the write fails
		merged.Docs[0].After = c.Docs[0].After
		merged.Time = ms
		merged.Count++
		if err := w.writeAgentChange(merged); err != nil {
			return "", err
		}
		w.agentLog[n-1] = merged
		return merged.ID, nil
	}
	c.ID = fmt.Sprintf("%013d-%s", ms, uid()[:8])
	c.Time = ms
	if c.Action == "append" {
		c.Count = max(c.Count, 1)
	}
	if err := w.keepAgentChange(c, before); err != nil {
		return "", err
	}
	w.agentLog = append(w.agentLog, c)
	return c.ID, nil
}

// keepAgentChange writes the texts of a new entry and then the entry, which
// exists once its file does. When anything fails, it leaves no folder behind.
func (w *Workspace) keepAgentChange(c agentChange, before map[string]string) (err error) {
	folder := filepath.Join(w.root, "agent", c.ID)
	defer func() {
		if err != nil {
			_ = os.RemoveAll(folder)
		}
	}()
	if len(before) > 0 {
		if err = os.MkdirAll(folder, 0700); err != nil {
			return err
		}
		for doc, text := range before {
			if err = atomicWrite(filepath.Join(folder, doc+".md"), []byte(text), 0600); err != nil {
				return err
			}
		}
	}
	return w.writeAgentChange(c)
}

// writeAgentChange writes the file of an entry, replacing the one it has.
func (w *Workspace) writeAgentChange(c agentChange) error {
	dir := filepath.Join(w.root, "agent")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, c.ID+".json"), b, 0600)
}

// agentBefore returns the full text the document doc had before the change, if
// the log kept it. The caller holds w.mu.
func (w *Workspace) agentBefore(change, doc string) (string, bool) {
	b, err := readLimited(filepath.Join(w.root, "agent", change, doc+".md"), maxDocument)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// agentChangeIndex is where the entry id is in the log. The caller holds w.mu.
func (w *Workspace) agentChangeIndex(id string) (int, error) {
	if i := slices.IndexFunc(w.agentLog, func(c agentChange) bool { return c.ID == id }); i >= 0 {
		return i, nil
	}
	return -1, fmt.Errorf("agent change %s: %w", id, os.ErrNotExist)
}

// markAgentUndone marks the entry id as undone at the time at, so that it is
// not undone twice. The entry is marked in memory even when its file cannot
// be written, since the undo stands by then (see UndoAgentChange). The
// caller holds w.mu.
func (w *Workspace) markAgentUndone(id string, at time.Time) error {
	i, err := w.agentChangeIndex(id)
	if err != nil {
		return err
	}
	w.agentLog[i].Undone = at.UnixMilli()
	return w.writeAgentChange(w.agentLog[i])
}

// clock is the time by the clock of the log: w.now, or time.Now when it is nil.
func (w *Workspace) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// safeAgentChangeID reports whether id has the "<digits>-<8 lowercase hex>"
// shape that recordAgentChange makes, so loadAgentChanges and purgeAgentChanges
// never act on a path traversal name like "..".
func safeAgentChangeID(id string) bool {
	dash := strings.IndexByte(id, '-')
	if dash < 13 || len(id)-dash-1 != 8 {
		return false
	}
	for i := 0; i < dash; i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	for i := dash + 1; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// loadAgentChanges reads the log from the data folder root, oldest first. A
// file that cannot be read, or that is not an entry of its own name with a
// document, is skipped and left where it is.
func loadAgentChanges(root string) []agentChange {
	dir := filepath.Join(root, "agent")
	entries, _ := os.ReadDir(dir) // sorted by name, which is by time
	var log []agentChange
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || entry.IsDir() || !safeAgentChangeID(id) {
			continue
		}
		b, err := readLimited(filepath.Join(dir, entry.Name()), 64<<20)
		var c agentChange
		if err != nil || json.Unmarshal(b, &c) != nil || c.ID != id || len(c.Docs) == 0 {
			continue
		}
		log = append(log, c)
	}
	return log
}

// purgeAgentChanges deletes the entries whose latest change is more than 30
// days before now, with their folders. It keeps files it cannot read.
func purgeAgentChanges(root string, now time.Time) error {
	cutoff := now.Add(-agentLogKeep).UnixMilli()
	var errs []error
	for _, c := range loadAgentChanges(root) {
		if c.Time >= cutoff {
			continue
		}
		// The texts go first: an entry left without them is purged next time.
		if err := os.RemoveAll(filepath.Join(root, "agent", c.ID)); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.Remove(filepath.Join(root, "agent", c.ID+".json")); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// AgentChanges lists the log for the Agent page, newest first.
func (w *Workspace) AgentChanges() []AgentChangeView {
	w.mu.Lock()
	defer w.mu.Unlock()
	views := make([]AgentChangeView, 0, len(w.agentLog))
	for _, c := range slices.Backward(w.agentLog) {
		v := AgentChangeView{
			ID: c.ID, Agent: c.Agent, Action: c.Action, Title: c.Docs[0].Title,
			OldTitle: c.OldTitle, NewTitle: c.NewTitle, Time: time.UnixMilli(c.Time), Count: c.Count,
		}
		if c.Undone != 0 {
			v.Undone = time.UnixMilli(c.Undone)
		}
		if c.Action == "rename" {
			v.Links = len(c.Docs) - 1
		}
		views = append(views, v)
	}
	return views
}
