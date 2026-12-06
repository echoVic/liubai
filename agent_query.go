package main

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
)

// AgentItem is one document in a list that the liubai command prints.
type AgentItem struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Tags    []string `json:"tags"`
	Updated string   `json:"updated"`
	Excerpt string   `json:"excerpt"`
	Path    string   `json:"path,omitempty"`
}

// AgentList is a page of documents. Total counts every match, so a page that
// holds fewer is Truncated.
type AgentList struct {
	Items     []AgentItem `json:"items"`
	Total     int         `json:"total"`
	Truncated bool        `json:"truncated"`
	Status    string      `json:"status,omitempty"` // backlinks: "unnamed" | "ambiguous"
}

// AgentDocument is a whole document, front matter included.
type AgentDocument struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Tags     []string `json:"tags"`
	Updated  string   `json:"updated"`
	Revision int      `json:"revision"`
	Path     string   `json:"path,omitempty"`
	Content  string   `json:"content"`
}

const (
	agentDefaultLimit = 20
	agentMaxLimit     = 100
)

// agentTime is a time as the command prints it: RFC 3339 in the local zone.
func agentTime(ms int64) string { return time.UnixMilli(ms).Format(time.RFC3339) }

// agentLimit is how many rows a list shows for a requested number of them.
func agentLimit(n int) int {
	if n < 1 {
		return agentDefaultLimit
	}
	return min(n, agentMaxLimit)
}

// agentLocale is the language to title documents in: the caller's, or the
// interface's own when the caller names none, as for FilterDocuments.
func agentLocale(locale string) string {
	if locale == "" {
		return i18n.Locale()
	}
	return locale
}

// agentTags are the tags in the front matter of d. They are never nil, so that
// they print as [].
func agentTags(d *Document) []string {
	if tags := summaryOf(d).Tags; tags != nil {
		return tags
	}
	return []string{}
}

// agentItemOf is how a list shows doc, with the title it has in locale.
func agentItemOf(doc Document, locale string) AgentItem {
	return AgentItem{
		ID: doc.ID, Title: documentIn(doc, locale).Title, Tags: agentTags(&doc),
		Updated: agentTime(doc.Updated), Excerpt: filterExcerpt(doc), Path: doc.Path,
	}
}

// agentListOf lists the first documents of docs, which are in the order to
// show, as many as limit allows. total counts every match, not only docs.
func agentListOf(docs []Document, total, limit int, locale string) AgentList {
	docs = docs[:min(len(docs), agentLimit(limit))]
	list := AgentList{Items: make([]AgentItem, 0, len(docs)), Total: total, Truncated: total > len(docs)}
	for _, doc := range docs {
		list.Items = append(list.Items, agentItemOf(doc, locale))
	}
	return list
}

// agentPick returns the documents of docs that have these IDs, in the order of
// ids.
func agentPick(docs []Document, ids []string) []Document {
	at := make(map[string]int, len(docs))
	for i := range docs {
		at[docs[i].ID] = i
	}
	picked := make([]Document, 0, len(ids))
	for _, id := range ids {
		if i, ok := at[id]; ok {
			picked = append(picked, docs[i])
		}
	}
	return picked
}

// agentFilterArgs checks and cleans a query and a tag the way FilterDocuments
// does, so that the same input is refused for the same reason.
func agentFilterArgs(query, tag string) (string, string, error) {
	query, err := normalizeSearchQuery(query)
	if err != nil {
		return "", "", err
	}
	tag = strings.TrimSpace(tag)
	if !utf8.ValidString(tag) || utf8.RuneCountInString(tag) > 80 || strings.ContainsFunc(tag, unicode.IsControl) {
		return "", "", messageError("bFilterInvalidTag", nil)
	}
	return query, tag, nil
}

// AgentList lists documents, newest first, optionally only those with a tag.
// It is a search without text.
func (w *Workspace) AgentList(tag string, limit int, locale string) (AgentList, error) {
	return w.AgentSearch("", tag, limit, locale)
}

// AgentSearch finds documents by the rules and in the order of FilterDocuments.
func (w *Workspace) AgentSearch(query, tag string, limit int, locale string) (AgentList, error) {
	query, tag, err := agentFilterArgs(query, tag)
	if err != nil {
		return AgentList{Items: []AgentItem{}}, err
	}
	locale = agentLocale(locale)
	docs := w.searchSnapshot()
	found := filterDocuments(docs, query, tag, locale)
	var ids []string
	total := found.Total
	if query == "" && tag == "" {
		// Without a filter, every document is in Recent and Items is empty.
		for _, summary := range found.Recent {
			ids = append(ids, summary.ID)
		}
		total = len(ids)
	} else {
		for _, item := range found.Items {
			ids = append(ids, item.Document.ID)
		}
	}
	return agentListOf(agentPick(docs, ids), total, limit, locale), nil
}

// AgentTags lists every tag in use with the number of documents that have it.
func (w *Workspace) AgentTags(locale string) []TagSummary {
	return filterDocuments(w.searchSnapshot(), "", "", agentLocale(locale)).Tags
}

// AgentBacklinks lists the documents that link to the document id. Status says
// why there are none when the document's title cannot be linked to.
func (w *Workspace) AgentBacklinks(id string, limit int, locale string) (AgentList, error) {
	locale = agentLocale(locale)
	docs := w.searchSnapshot()
	found, err := wikiBacklinkDocuments(docs, id, locale)
	if err != nil {
		return AgentList{Items: []AgentItem{}}, err
	}
	ids := make([]string, 0, len(found.Items))
	for _, item := range found.Items {
		ids = append(ids, item.ID)
	}
	list := agentListOf(agentPick(docs, ids), found.Total, limit, locale)
	if found.Status != BacklinkReady {
		list.Status = string(found.Status)
	}
	return list, nil
}

// AgentResolve lists the documents that [[title]] links to: there may be none
// or several.
func (w *Workspace) AgentResolve(title, locale string) (AgentList, error) {
	name, ok := wikiName(title)
	if !ok {
		return AgentList{Items: []AgentItem{}}, messageError("bWikiInvalidName", nil)
	}
	var found []Document
	for _, doc := range w.searchSnapshot() {
		if linked, ok := wikiTitle(doc); ok && linked == name {
			found = append(found, doc)
		}
	}
	wikiSortDocuments(found)
	return agentListOf(found, len(found), agentMaxLimit, agentLocale(locale)), nil
}

// AgentRead returns the document id as the workspace holds it: for an opened
// file, the working copy rather than what is on disk.
func (w *Workspace) AgentRead(id, locale string) (AgentDocument, error) {
	locale = agentLocale(locale)
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return AgentDocument{}, messageError("bDocumentMissing", nil)
	}
	return AgentDocument{
		ID: d.ID, Title: documentIn(*d, locale).Title, Tags: agentTags(d), Updated: agentTime(d.Updated),
		Revision: d.Revision, Path: d.Path, Content: d.Content,
	}, nil
}
