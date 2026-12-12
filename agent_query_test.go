package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"liubai/locales"
)

// agentTestWorkspace opens a workspace in a temporary folder, with English as
// its interface language.
func agentTestWorkspace(t *testing.T) *Workspace {
	t.Helper()
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	return w
}

// agentTestDoc adds a draft with content to w without showing it. A title that
// is not empty becomes the draft's own title.
func agentTestDoc(t *testing.T, w *Workspace, title, content string) Document {
	t.Helper()
	w.mu.Lock()
	d, err := w.newLocked(content)
	w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if title != "" {
		if _, err := w.Rename(d.ID, title); err != nil {
			t.Fatal(err)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return *w.docs[d.ID]
}

// agentTestSetUpdated fixes when a document last changed, so that the order a
// test expects does not depend on the clock.
func agentTestSetUpdated(t *testing.T, w *Workspace, id string, ms int64) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		t.Fatalf("document %q is not in the workspace", id)
	}
	d.Updated = ms
}

func agentTestIDs(list AgentList) []string {
	ids := []string{}
	for _, item := range list.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

func agentTestErrorKey(err error) string {
	var catalog *catalogError
	if errors.As(err, &catalog) {
		return catalog.Key
	}
	return ""
}

func agentTestJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAgentListSortsAndFiltersByTag(t *testing.T) {
	w := agentTestWorkspace(t)
	middle := agentTestDoc(t, w, "", "# 中间的笔记\n\n一些正文")
	tagged := agentTestDoc(t, w, "", "---\ntags: [读书]\n---\n# 读书笔记\n\n《三体》第一章")
	oldest := agentTestDoc(t, w, "", "# 最旧的笔记")
	// A new workspace starts with an empty draft; it goes once another
	// document is shown, as it does for the user.
	if _, err := w.Activate(middle.ID); err != nil {
		t.Fatal(err)
	}
	// The order is neither the order of creation nor the order of the IDs.
	base := time.Date(2026, 12, 6, 9, 30, 15, 0, time.Local).UnixMilli()
	agentTestSetUpdated(t, w, middle.ID, base+60_000)
	agentTestSetUpdated(t, w, tagged.ID, base+120_987)
	agentTestSetUpdated(t, w, oldest.ID, base)

	got, err := w.AgentList("", 0, "en")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{tagged.ID, middle.ID, oldest.ID}; !reflect.DeepEqual(agentTestIDs(got), want) || got.Total != 3 || got.Truncated || got.Status != "" {
		t.Fatalf("list = %+v, want ids %v, total 3, not truncated", got, want)
	}
	first := got.Items[0]
	updated, err := time.Parse(time.RFC3339, first.Updated)
	wantTime := time.UnixMilli(base + 120_987)
	_, wantOffset := wantTime.Zone()
	_, offset := updated.Zone()
	if err != nil || !updated.Equal(wantTime.Truncate(time.Second)) || offset != wantOffset {
		t.Fatalf("updated = %q (%v), want %v to the second, in the local zone", first.Updated, err, wantTime)
	}
	if first.Title != "读书笔记" || !reflect.DeepEqual(first.Tags, []string{"读书"}) || first.Excerpt != "# 读书笔记 《三体》第一章" || first.Path != "" {
		t.Fatalf("first item = %+v", first)
	}
	if untagged := got.Items[1]; untagged.Title != "中间的笔记" || untagged.Tags == nil || len(untagged.Tags) != 0 {
		t.Fatalf("an untagged document needs an empty tags array: %#v", untagged)
	}

	for _, tc := range []struct {
		tag   string
		limit int
		ids   []string
		total int
		cut   bool
	}{
		{"读书", 0, []string{tagged.ID}, 1, false},
		{" 读书 ", 0, []string{tagged.ID}, 1, false},
		{"读书", 1, []string{tagged.ID}, 1, false},
		{"没有这个标签", 0, []string{}, 0, false},
		{"", 1, []string{tagged.ID}, 3, true},
		{"", 2, []string{tagged.ID, middle.ID}, 3, true},
		{"", 3, []string{tagged.ID, middle.ID, oldest.ID}, 3, false},
	} {
		got, err := w.AgentList(tc.tag, tc.limit, "en")
		if err != nil {
			t.Fatalf("tag %q limit %d: %v", tc.tag, tc.limit, err)
		}
		if !reflect.DeepEqual(agentTestIDs(got), tc.ids) || got.Total != tc.total || got.Truncated != tc.cut {
			t.Errorf("tag %q limit %d: %+v, want ids %v, total %d, truncated %v", tc.tag, tc.limit, got, tc.ids, tc.total, tc.cut)
		}
	}

	// Documents changed at the same time are ordered by ID.
	agentTestSetUpdated(t, w, oldest.ID, base+60_000)
	tied := []string{middle.ID, oldest.ID}
	slices.Sort(tied)
	got, err = w.AgentList("", 0, "en")
	if err != nil {
		t.Fatal(err)
	}
	if want := append([]string{tagged.ID}, tied...); !reflect.DeepEqual(agentTestIDs(got), want) {
		t.Fatalf("tied documents are listed as %v, want %v", agentTestIDs(got), want)
	}

	// Empty lists and tags print as [] and a draft has no path.
	none, err := w.AgentList("没有这个标签", 0, "en")
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(none); string(data) != `{"items":[],"total":0,"truncated":false}` {
		t.Fatalf("empty list = %s", data)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(agentTestJSON(t, got.Items[1]), &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["path"]; ok || string(fields["tags"]) != "[]" {
		t.Fatalf("item fields = %v, want tags [] and no path", fields)
	}

	if _, err := w.AgentList("a\tb", 0, "en"); agentTestErrorKey(err) != "bFilterInvalidTag" {
		t.Fatalf("a tag with a control character: %v", err)
	}
}

func TestAgentListCapsAtOneHundred(t *testing.T) {
	// All of them have the same title, so [[Note]] resolves to every one.
	docs := make([]Document, 130)
	for i := range docs {
		docs[i] = Document{ID: fmt.Sprintf("doc-%03d", i), Title: "Note", CustomTitle: true, Content: "needle", Updated: int64(i + 1)}
	}
	w := searchMemoryWorkspace(docs...)
	for _, tc := range []struct{ limit, items int }{{0, 20}, {-4, 20}, {1, 1}, {100, 100}, {101, 100}, {math.MaxInt, 100}} {
		list, err := w.AgentList("", tc.limit, "en")
		if err != nil {
			t.Fatal(err)
		}
		search, err := w.AgentSearch("needle", "", tc.limit, "en")
		if err != nil {
			t.Fatal(err)
		}
		resolve, err := w.AgentResolve("Note", tc.limit, "en")
		if err != nil {
			t.Fatal(err)
		}
		for name, got := range map[string]AgentList{"list": list, "search": search, "resolve": resolve} {
			if len(got.Items) != tc.items || got.Total != 130 || !got.Truncated {
				t.Errorf("%s with limit %d: %d items, total %d, truncated %v", name, tc.limit, len(got.Items), got.Total, got.Truncated)
				continue
			}
			if last := got.Items[len(got.Items)-1].ID; got.Items[0].ID != "doc-129" || last != fmt.Sprintf("doc-%03d", 130-tc.items) {
				t.Errorf("%s with limit %d runs from %s to %s", name, tc.limit, got.Items[0].ID, last)
			}
		}
	}
}

func TestAgentLimitClamps(t *testing.T) {
	for _, tc := range []struct{ n, want int }{
		{math.MinInt, 20}, {-1, 20}, {0, 20}, {1, 1}, {20, 20}, {99, 99}, {100, 100}, {101, 100}, {math.MaxInt, 100},
	} {
		if got := agentLimit(tc.n); got != tc.want {
			t.Errorf("agentLimit(%d) = %d, want %d", tc.n, got, tc.want)
		}
	}
}

func TestAgentTimeIsLocalRFC3339(t *testing.T) {
	for _, ms := range []int64{0, 1_700_000_000_123, time.Date(2026, 7, 1, 23, 59, 59, 999_000_000, time.Local).UnixMilli()} {
		got := agentTime(ms)
		parsed, err := time.Parse(time.RFC3339, got)
		want := time.UnixMilli(ms)
		_, wantOffset := want.Zone()
		_, offset := parsed.Zone()
		if err != nil || !parsed.Equal(want.Truncate(time.Second)) || offset != wantOffset {
			t.Errorf("agentTime(%d) = %q (%v), want %v to the second, in the local zone", ms, got, err, want)
		}
	}
}

func TestAgentSearchMatchesSidebarFilter(t *testing.T) {
	w := agentTestWorkspace(t)
	// Only the first draft has the text in its title; the others have it in the body.
	byTitle := agentTestDoc(t, w, "苹果酱", "做法见另一篇")
	tagged := agentTestDoc(t, w, "", "---\ntags: [读书]\n---\n# 读书笔记\n\n一个苹果掉下来")
	plain := agentTestDoc(t, w, "", "今天\n\n苹果和梨\n")
	agentTestDoc(t, w, "", "香蕉")
	if _, err := w.Activate(byTitle.ID); err != nil {
		t.Fatal(err)
	}
	// A title match leads even when it is the oldest; the rest are newest first.
	agentTestSetUpdated(t, w, byTitle.ID, 1000)
	agentTestSetUpdated(t, w, tagged.ID, 2000)
	agentTestSetUpdated(t, w, plain.ID, 3000)

	for _, tc := range []struct {
		tag  string
		want []string
	}{
		{"", []string{byTitle.ID, plain.ID, tagged.ID}},
		{"读书", []string{tagged.ID}},
		{"没有这个标签", []string{}},
	} {
		sidebar, err := w.FilterDocuments(DocumentFilterRequest{Query: "苹果", Tag: tc.tag}, "en")
		if err != nil {
			t.Fatal(err)
		}
		sidebarIDs := []string{}
		for _, item := range sidebar.Items {
			sidebarIDs = append(sidebarIDs, item.Document.ID)
		}
		got, err := w.AgentSearch("苹果", tc.tag, 0, "en")
		if err != nil {
			t.Fatal(err)
		}
		if ids := agentTestIDs(got); !reflect.DeepEqual(ids, sidebarIDs) || !reflect.DeepEqual(ids, tc.want) || got.Total != sidebar.Total || got.Truncated != sidebar.Truncated {
			t.Errorf("tag %q: agent %v (total %d, truncated %v), sidebar %v (total %d, truncated %v), want %v",
				tc.tag, ids, got.Total, got.Truncated, sidebarIDs, sidebar.Total, sidebar.Truncated, tc.want)
		}
	}

	// Unlike the sidebar, a search result still shows each excerpt and the tags.
	got, err := w.AgentSearch("苹果", "", 0, "en")
	if err != nil {
		t.Fatal(err)
	}
	if got.Items[0].Title != "苹果酱" || got.Items[1].Excerpt != "今天 苹果和梨" || got.Items[2].Excerpt != "# 读书笔记 一个苹果掉下来" ||
		!reflect.DeepEqual(got.Items[2].Tags, []string{"读书"}) || got.Items[1].Tags == nil {
		t.Fatalf("items = %+v", got.Items)
	}
	if got, err = w.AgentSearch("苹果", "", 2, "en"); err != nil || !reflect.DeepEqual(agentTestIDs(got), []string{byTitle.ID, plain.ID}) || got.Total != 3 || !got.Truncated {
		t.Fatalf("limit 2: %+v (%v)", got, err)
	}

	// The same input is refused for the same reason as in the sidebar.
	for _, tc := range []struct{ query, tag, key string }{
		{"a\nb", "", "bSearchQueryLineBreak"},
		{strings.Repeat("长", 129), "", "bSearchQueryTooLong"},
		{"\xff", "", "bSearchInvalidQuery"},
		{"苹果", "a\tb", "bFilterInvalidTag"},
		{"苹果", "a\u0085b", "bFilterInvalidTag"},
		{"苹果", " \xff ", "bFilterInvalidTag"},
		{"苹果", strings.Repeat("签", 81), "bFilterInvalidTag"},
	} {
		got, err := w.AgentSearch(tc.query, tc.tag, 0, "en")
		_, sidebarErr := w.FilterDocuments(DocumentFilterRequest{Query: tc.query, Tag: tc.tag}, "en")
		if agentTestErrorKey(err) != tc.key || agentTestErrorKey(sidebarErr) != tc.key || got.Items == nil || got.Total != 0 {
			t.Errorf("query %q tag %q: error %v (sidebar %v), result %+v, want key %s", tc.query, tc.tag, err, sidebarErr, got, tc.key)
		}
	}
}

func TestAgentTagsCountsDocuments(t *testing.T) {
	w := agentTestWorkspace(t)
	if got := w.AgentTags("en"); got == nil || len(got) != 0 || string(agentTestJSON(t, got)) != "[]" {
		t.Fatalf("no document has tags: %#v", got)
	}
	agentTestDoc(t, w, "", "---\ntags: [读书, 工作]\n---\n一")
	agentTestDoc(t, w, "", "---\ntags: [读书]\n---\n二")
	agentTestDoc(t, w, "", "三")
	sidebar, err := w.FilterDocuments(DocumentFilterRequest{}, "en")
	if err != nil {
		t.Fatal(err)
	}
	got := w.AgentTags("en")
	if want := []TagSummary{{"工作", 1}, {"读书", 2}}; !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, sidebar.Tags) {
		t.Fatalf("tags = %+v, sidebar %+v, want %+v", got, sidebar.Tags, want)
	}
}

func TestAgentBacklinksAndResolve(t *testing.T) {
	w := agentTestWorkspace(t)
	a := agentTestDoc(t, w, "周报", "本周的事")
	b := agentTestDoc(t, w, "", "见 [[周报]]")
	agentTestSetUpdated(t, w, a.ID, 1000)
	agentTestSetUpdated(t, w, b.ID, 2000)

	backlinks, err := w.AgentBacklinks(a.ID, 0, "en")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(agentTestIDs(backlinks), []string{b.ID}) || backlinks.Total != 1 || backlinks.Truncated || backlinks.Status != "" {
		t.Fatalf("backlinks = %+v, want only %s", backlinks, b.ID)
	}
	if item := backlinks.Items[0]; item.Title != "见 [[周报]]" || item.Excerpt != "见 [[周报]]" || item.Tags == nil || item.Path != "" {
		t.Fatalf("backlink item = %+v", item)
	}
	if data := agentTestJSON(t, backlinks); strings.Contains(string(data), "status") {
		t.Fatalf("a ready list has no status: %s", data)
	}
	resolved, err := w.AgentResolve("周报", 0, "en")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(agentTestIDs(resolved), []string{a.ID}) || resolved.Total != 1 || resolved.Truncated || resolved.Status != "" {
		t.Fatalf("resolve = %+v, want only %s", resolved, a.ID)
	}
	if item := resolved.Items[0]; item.Title != "周报" || item.Excerpt != "本周的事" || item.Tags == nil {
		t.Fatalf("resolved item = %+v", item)
	}

	// A document whose title is no link name has no backlinks to show.
	unnamed, err := w.AgentBacklinks(b.ID, 0, "en")
	if err != nil || unnamed.Status != "unnamed" || unnamed.Items == nil || len(unnamed.Items) != 0 || unnamed.Total != 0 {
		t.Fatalf("unnamed = %+v (%v)", unnamed, err)
	}
	if data := agentTestJSON(t, unnamed); !strings.Contains(string(data), `"status":"unnamed"`) {
		t.Fatalf("unnamed list = %s", data)
	}

	// Backlinks are listed newest first and keep their total when cut short.
	d := agentTestDoc(t, w, "", "另见 [[周报]]")
	agentTestSetUpdated(t, w, d.ID, 3000)
	for _, tc := range []struct {
		limit int
		ids   []string
		cut   bool
	}{{0, []string{d.ID, b.ID}, false}, {1, []string{d.ID}, true}} {
		got, err := w.AgentBacklinks(a.ID, tc.limit, "en")
		if err != nil || !reflect.DeepEqual(agentTestIDs(got), tc.ids) || got.Total != 2 || got.Truncated != tc.cut {
			t.Fatalf("backlinks with limit %d = %+v (%v), want %v of 2", tc.limit, got, err, tc.ids)
		}
	}

	// A second document with the same title makes the link ambiguous.
	c := agentTestDoc(t, w, "周报", "另一篇周报")
	agentTestSetUpdated(t, w, c.ID, 4000)
	for _, id := range []string{a.ID, c.ID} {
		got, err := w.AgentBacklinks(id, 0, "en")
		if err != nil || got.Status != "ambiguous" || got.Items == nil || len(got.Items) != 0 || got.Total != 0 || got.Truncated {
			t.Fatalf("backlinks of %s = %+v (%v), want ambiguous", id, got, err)
		}
	}
	for _, title := range []string{"周报", "  周报  ", "\u3000周报\u00a0"} {
		resolved, err = w.AgentResolve(title, 0, "en")
		if err != nil || !reflect.DeepEqual(agentTestIDs(resolved), []string{c.ID, a.ID}) || resolved.Total != 2 || resolved.Truncated {
			t.Fatalf("resolve %q = %+v (%v), want %s then %s", title, resolved, err, c.ID, a.ID)
		}
	}
	// Like the other lists, resolve shows as many as the limit allows and keeps its total.
	e := agentTestDoc(t, w, "周报", "第三篇周报")
	agentTestSetUpdated(t, w, e.ID, 5000)
	for _, tc := range []struct {
		limit int
		ids   []string
		cut   bool
	}{
		{0, []string{e.ID, c.ID, a.ID}, false},
		{-1, []string{e.ID, c.ID, a.ID}, false},
		{2, []string{e.ID, c.ID}, true},
		{3, []string{e.ID, c.ID, a.ID}, false},
		{1, []string{e.ID}, true},
	} {
		got, err := w.AgentResolve("周报", tc.limit, "en")
		if err != nil || !reflect.DeepEqual(agentTestIDs(got), tc.ids) || got.Total != 3 || got.Truncated != tc.cut {
			t.Fatalf("resolve with limit %d = %+v (%v), want %v of 3", tc.limit, got, err, tc.ids)
		}
	}
	if resolved, err = w.AgentResolve("没有这篇", 0, "en"); err != nil || resolved.Items == nil || len(resolved.Items) != 0 || resolved.Total != 0 {
		t.Fatalf("resolve of an unknown title = %+v (%v)", resolved, err)
	}

	for _, title := range []string{"a|b", "a[b", "", "  ", "a\nb"} {
		got, err := w.AgentResolve(title, 0, "en")
		if agentTestErrorKey(err) != "bWikiInvalidName" || got.Items == nil {
			t.Errorf("resolve %q: result %+v, error %v, want bWikiInvalidName", title, got, err)
		}
	}
	got, err := w.AgentBacklinks("no-such-document", 0, "en")
	if agentTestErrorKey(err) != "bDocumentMissing" || got.Items == nil {
		t.Fatalf("backlinks of a missing document: %+v, %v", got, err)
	}
}

func TestAgentReadReturnsTheDocument(t *testing.T) {
	w := agentTestWorkspace(t)
	draft := agentTestDoc(t, w, "", "初稿")
	content := "---\ntags: [读书, 工作]\n---\n# 书评\n\n> 引用 <b>粗</b> & 更多\n\n[[周报]]\n"
	saved, err := w.Update(Edit{ID: draft.ID, Revision: draft.Revision, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision == 0 {
		t.Fatal("the revision should have moved on")
	}
	got, err := w.AgentRead(draft.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	want := AgentDocument{
		ID: draft.ID, Title: "书评", Tags: []string{"读书", "工作"}, Revision: saved.Revision, Path: "", Content: content,
		Updated: time.UnixMilli(saved.Updated).Format(time.RFC3339),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read = %+v, want %+v", got, want)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(agentTestJSON(t, got), &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["path"]; ok {
		t.Fatalf("a draft has no path: %v", fields)
	}

	// A document without tags still reports an empty array.
	plain := agentTestDoc(t, w, "", "没有标签")
	if got, err = w.AgentRead(plain.ID, "en"); err != nil || got.Tags == nil || len(got.Tags) != 0 || string(agentTestJSON(t, got.Tags)) != "[]" {
		t.Fatalf("tags of an untagged document: %#v (%v)", got.Tags, err)
	}

	// An opened file reports where it lives, under the name of the file.
	fileContent := "---\ntags: [文件]\n---\n文件正文\n"
	_, file := openFile(t, w, "note.md", fileContent)
	if file.Path == "" {
		t.Fatal("an opened file has a path")
	}
	got, err = w.AgentRead(file.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	want = AgentDocument{
		ID: file.ID, Title: "note.md", Tags: []string{"文件"}, Revision: file.Revision, Path: file.Path, Content: fileContent,
		Updated: time.UnixMilli(file.Updated).Format(time.RFC3339),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read of a file = %+v, want %+v", got, want)
	}

	got, err = w.AgentRead("no-such-document", "en")
	if agentTestErrorKey(err) != "bDocumentMissing" || !reflect.DeepEqual(got, AgentDocument{}) {
		t.Fatalf("read of a missing document: %+v, %v", got, err)
	}
}

// Untitled drafts and recovery copies are titled in the language the caller
// names, like the sidebar's titles.
func TestAgentLocalizedTitles(t *testing.T) {
	w := searchMemoryWorkspace(
		Document{ID: "generated", Title: "未命名文稿", Content: "```\ncode only\n```", Updated: 3},
		Document{ID: "recovery", Title: "中😀.md · 恢复副本", GeneratedTitleSuffix: "recovery", Content: "[[Target]]", Updated: 2},
		Document{ID: "target", Title: "Target", CustomTitle: true, Updated: 1},
	)
	titles := func(list AgentList, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, item := range list.Items {
			names = append(names, item.Title)
		}
		return strings.Join(names, "|")
	}
	read := func(id, locale string) string {
		t.Helper()
		doc, err := w.AgentRead(id, locale)
		if err != nil {
			t.Fatal(err)
		}
		return doc.Title
	}
	for _, tc := range []struct{ locale, generated, recovery string }{
		{"en", "Untitled Document", "中😀.md · Recovery Copy"},
		{"zh-Hans", "未命名文稿", "中😀.md · 恢复副本"},
	} {
		if got, want := titles(w.AgentList("", 0, tc.locale)), tc.generated+"|"+tc.recovery+"|Target"; got != want {
			t.Errorf("%s list = %q, want %q", tc.locale, got, want)
		}
		if got := titles(w.AgentSearch("code", "", 0, tc.locale)); got != tc.generated {
			t.Errorf("%s search = %q, want %q", tc.locale, got, tc.generated)
		}
		if got := titles(w.AgentBacklinks("target", 0, tc.locale)); got != tc.recovery {
			t.Errorf("%s backlinks = %q, want %q", tc.locale, got, tc.recovery)
		}
		if got := read("generated", tc.locale); got != tc.generated {
			t.Errorf("%s read of the untitled draft = %q, want %q", tc.locale, got, tc.generated)
		}
		if got := read("recovery", tc.locale); got != tc.recovery {
			t.Errorf("%s read of the recovery copy = %q, want %q", tc.locale, got, tc.recovery)
		}
	}
	// The title that is shown is also the title that is searched.
	if got := titles(w.AgentSearch("Untitled", "", 0, "en")); got != "Untitled Document" {
		t.Errorf("search for the English title = %q", got)
	}
	if got := titles(w.AgentSearch("Untitled", "", 0, "zh-Hans")); got != "" {
		t.Errorf("search for the English title in Chinese = %q", got)
	}
	// Without a language, the interface's own is used.
	if got := read("generated", ""); got != locales.BUntitled() {
		t.Errorf("read in the default language = %q, want %q", got, locales.BUntitled())
	}
	if got := titles(w.AgentList("", 0, "")); !strings.HasPrefix(got, locales.BUntitled()+"|") {
		t.Errorf("list in the default language = %q", got)
	}
}
