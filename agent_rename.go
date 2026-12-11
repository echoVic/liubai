package main

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

// AgentRef is a document a change touched.
type AgentRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// AgentSkip is a document whose links a rename left as they were, and why.
type AgentSkip struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Reason string `json:"reason"` // "disk_changed" | "failed"
}

// AgentLinks is what a rename did to the links to the document it renamed.
// Note says why it left them all as they were.
type AgentLinks struct {
	Updated []AgentRef  `json:"updated"`
	Skipped []AgentSkip `json:"skipped"`
	Note    string      `json:"note,omitempty"` // "unnamed" | "ambiguous" | "invalid-name"
}

// newAgentLinks is links whose lists print as [] until something is in them.
func newAgentLinks(note string) AgentLinks {
	return AgentLinks{Updated: []AgentRef{}, Skipped: []AgentSkip{}, Note: note}
}

// agentRename gives the draft the command names a title of its own and, when
// they can follow (see relinkNote), points the links to its old title at the
// new one. Nothing changes while the user types in the draft or in a document
// whose links would change.
func (w *Workspace) agentRename(req AgentApplyRequest, locale string) (AgentResult, error) {
	d := w.docs[req.Args.ID]
	if d == nil {
		return AgentResult{}, messageError("bDocumentMissing", nil)
	}
	if d.Path != "" {
		return AgentResult{}, messageError("bRenameExistingFile", nil)
	}
	title := strings.TrimSpace(req.Args.Title)
	if title == "" {
		return AgentResult{}, messageError("bNameRequired", nil)
	}
	for _, other := range w.docs {
		// [[title]] would then link to both.
		if other != d && other.Title == title {
			return AgentResult{}, messageError("bAgentTitleTaken", map[string]any{"title": title})
		}
	}
	note := w.relinkNote(d, title)
	var linking []*Document
	if note == "" && d.Title != title {
		linking = w.wikiLinkersLocked(d.Title)
	}
	if err := agentBusy(req, locale, append([]*Document{d}, linking...)...); err != nil {
		return AgentResult{}, err
	}
	if d.Title == title && d.CustomTitle && d.GeneratedTitleSuffix == "" {
		// Nothing changes, so there is nothing to log or show.
		result := newAgentResult()
		links := newAgentLinks("")
		result.Reply = &AgentReply{ID: d.ID, Title: documentIn(*d, locale).Title, Revision: d.Revision, Links: &links}
		return result, nil
	}
	// The documents as they are now, to put back if the change cannot stand.
	before := *d
	linked := make(map[string]Document, len(linking))
	for _, l := range linking {
		linked[l.ID] = *l
	}
	d.Title, d.CustomTitle, d.GeneratedTitleSuffix = title, true, ""
	if err := w.persist(d); err != nil {
		*d = before
		return AgentResult{}, err
	}
	links := newAgentLinks(note)
	var edits []AgentEdit
	var texts map[string]string
	if note == "" {
		edits, links, texts = w.relinkLocked(before.Title, title, locale)
	}
	shown := documentIn(*d, locale)
	own, others := retitleEdits(shown, edits)
	docs := []agentChangeDoc{{
		ID: d.ID, Title: shown.Title, BeforeTitle: before.Title, BeforeCustom: before.CustomTitle,
		BeforeSuffix: before.GeneratedTitleSuffix, Before: agentStateHash(&before), After: agentStateHash(d),
	}}
	for _, edit := range others {
		doc, prev := w.docs[edit.ID], linked[edit.ID]
		docs = append(docs, agentChangeDoc{
			ID: doc.ID, Title: edit.Document.Title, Path: doc.Path, BeforeTitle: prev.Title, BeforeCustom: prev.CustomTitle,
			Before: agentStateHash(&prev), After: agentStateHash(doc),
		})
	}
	change, err := w.recordAgentChange(agentChange{
		Agent: req.Agent, Action: "rename", Docs: docs, OldTitle: documentIn(before, locale).Title, NewTitle: title,
	}, texts)
	if err != nil {
		// No change stands without its entry in the log.
		errs := []error{err}
		for _, edit := range slices.Backward(others) {
			errs = append(errs, w.agentRestore(w.docs[edit.ID], linked[edit.ID]))
		}
		errs = append(errs, w.agentRestore(d, before))
		return AgentResult{}, errors.Join(errs...)
	}
	result := newAgentResult()
	result.Reply = &AgentReply{ID: d.ID, Title: shown.Title, Revision: d.Revision, Change: change, Links: &links}
	result.addRetitled(own, others)
	return result, nil
}

// retitleEdits splits the edits relinkLocked made when the draft shown was
// retitled. own comes first: the page retitles the draft by it, and it
// changes no text unless the draft links to itself. others are the edits of
// the other documents.
func retitleEdits(shown Document, edits []AgentEdit) (own AgentEdit, others []AgentEdit) {
	own = AgentEdit{ID: shown.ID, Changes: []TextChange{}, Document: shown}
	for _, edit := range edits {
		if edit.ID == shown.ID {
			own.Changes = edit.Changes
		} else {
			others = append(others, edit)
		}
	}
	return own, others
}

// addRetitled adds the edits of a rename, or of its undo, for the page, and
// lists the documents they change for the sidebar: first the draft, then the
// documents whose links followed.
func (r *AgentResult) addRetitled(own AgentEdit, others []AgentEdit) {
	r.Edits = append(append(r.Edits, own), others...)
	r.Recent = append(r.Recent, summaryOf(&own.Document))
	for _, edit := range others {
		r.Recent = append(r.Recent, summaryOf(&edit.Document))
	}
}

// relinkNote says why the links to d cannot follow when d is retitled title:
// d's title is no name to link to ("unnamed"), another document has it too
// ("ambiguous"), or title cannot be one as it is ("invalid-name"). It is ""
// when they can. The caller holds w.mu.
func (w *Workspace) relinkNote(d *Document, title string) string {
	old, ok := wikiTitle(*d)
	if !ok {
		return "unnamed"
	}
	for _, other := range w.docs {
		if other != d && other.Title == old {
			if _, ok := wikiTitle(*other); ok {
				return "ambiguous"
			}
		}
	}
	if name, ok := wikiName(title); !ok || name != title {
		return "invalid-name"
	}
	if refs := wikiReferences("[[" + title + "]]"); len(refs) != 1 || refs[0].Target != title {
		return "invalid-name"
	}
	return ""
}

// wikiLinkersLocked lists the documents with links to name, newest first as
// backlinks are. The caller holds w.mu.
func (w *Workspace) wikiLinkersLocked(name string) []*Document {
	var found []*Document
	for _, d := range w.docs {
		// A link names its target as a raw substring, so a document without
		// the name cannot link to it and need not be parsed.
		if !strings.Contains(d.Content, name) {
			continue
		}
		if slices.ContainsFunc(cachedWikiReferences(d.ID, d.Content), func(ref wikiReference) bool { return ref.Target == name }) {
			found = append(found, d)
		}
	}
	slices.SortFunc(found, func(a, b *Document) int {
		return cmp.Or(cmp.Compare(b.Updated, a.Updated), strings.Compare(a.ID, b.ID))
	})
	return found
}

// relinkLocked points the links to from at to instead, in every document that
// has them, the renamed one too. It leaves as it was a file that changed on
// disk ("disk_changed") and a document that could not be saved ("failed"):
// a file keeps no links in its draft that it does not have on disk. edits
// says what changed in each document that did, and before holds the text each
// had before, by ID. Titles are in locale. It neither refuses a change while
// the user types nor logs one: its callers do both. The caller holds w.mu.
func (w *Workspace) relinkLocked(from, to, locale string) (edits []AgentEdit, links AgentLinks, before map[string]string) {
	links = newAgentLinks("")
	if from == to {
		return nil, links, nil
	}
	for _, d := range w.wikiLinkersLocked(from) {
		content, _ := rewriteWikiLinks(d.Content, from, to)
		prev := *d
		if err := w.agentReplace(d, d.Revision, content); err == nil && d.Path != "" && d.StatusCode != "fileSaved" {
			// The file did not take the links, so its draft does not keep
			// them either. Text that cannot be put back counts as changed.
			_ = w.agentRestore(d, prev)
		}
		shown := documentIn(*d, locale)
		if d.Content == prev.Content {
			reason := "failed"
			if d.Conflict {
				reason = "disk_changed"
			}
			links.Skipped = append(links.Skipped, AgentSkip{ID: d.ID, Title: shown.Title, Reason: reason})
			continue
		}
		if before == nil {
			before = map[string]string{}
		}
		before[d.ID] = prev.Content
		links.Updated = append(links.Updated, AgentRef{ID: d.ID, Title: shown.Title})
		edits = append(edits, AgentEdit{ID: d.ID, Changes: textChangesBetween(prev.Content, d.Content), Document: shown})
	}
	return edits, links, before
}

// rewriteWikiLinks points every link to from in content at to instead, and
// says how many it changed. A link is written anew as [[to]], so spaces inside
// its brackets go; an embed keeps its !, which lies outside them. What only
// looks like a link, as in code, stays.
func rewriteWikiLinks(content, from, to string) (string, int) {
	var b strings.Builder
	n, last := 0, 0
	// The links come in order and never overlap, so one pass from the front
	// rewrites them as replacing them from the back would.
	for _, ref := range wikiReferences(content) {
		if ref.Target != from {
			continue
		}
		b.WriteString(content[last:ref.From])
		b.WriteString("[[" + to + "]]")
		last = ref.To
		n++
	}
	if n == 0 {
		return content, 0
	}
	b.WriteString(content[last:])
	return b.String(), n
}
