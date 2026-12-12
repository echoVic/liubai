package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"liubai/locales"

	"github.com/egoist/mygo"
)

// agentTestRequest is a request of the command from Claude Code, in the
// protocol the desktop speaks.
func agentTestRequest(command string, args AgentArgs) agentRequest {
	return agentRequest{V: agentProtocol, Command: command, Agent: "Claude Code", Args: args}
}

// agentTestAnswer is the result of a request the desktop served. The test
// fails when it refused.
func agentTestAnswer(t *testing.T, d *Desktop, command string, args AgentArgs) any {
	t.Helper()
	got := d.handleAgent(agentTestRequest(command, args))
	if !got.OK || got.Error != nil || got.SchemaVersion != agentProtocol || got.Result == nil {
		t.Fatalf("%s: response = %+v, error %+v", command, got, got.Error)
	}
	return got.Result
}

// agentTestRefusal is the failure of a request the desktop refused. The test
// fails when it served it.
func agentTestRefusal(t *testing.T, d *Desktop, command string, args AgentArgs) AgentFailure {
	t.Helper()
	got := d.handleAgent(agentTestRequest(command, args))
	if got.OK || got.Result != nil || got.Error == nil || got.SchemaVersion != agentProtocol {
		t.Fatalf("%s: response = %+v, want a refusal", command, got)
	}
	return *got.Error
}

func TestHandleAgentWireFormat(t *testing.T) {
	var req agentRequest
	line := `{"v":1,"command":"write","agent":"Codex","args":{"id":"x","revision":0,"content":"> 引用 & <b>"}}`
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		t.Fatal(err)
	}
	if req.V != 1 || req.Command != "write" || req.Agent != "Codex" || req.Args.ID != "x" || req.Args.Content != "> 引用 & <b>" ||
		req.Args.Revision == nil || *req.Args.Revision != 0 {
		t.Fatalf("request = %+v", req)
	}
	for _, tc := range []struct {
		name     string
		response agentResponse
		want     string
	}{
		{"success", agentResponse{SchemaVersion: 1, OK: true, Result: &AgentReply{ID: "a", Title: "T"}},
			`{"schemaVersion":1,"ok":true,"result":{"id":"a","title":"T"}}`},
		{"failure", agentResponse{SchemaVersion: 1, Error: &AgentFailure{Code: "busy", Message: "m"}},
			`{"schemaVersion":1,"ok":false,"error":{"code":"busy","message":"m"}}`},
	} {
		if got := string(agentTestJSON(t, tc.response)); got != tc.want {
			t.Errorf("%s response = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestHandleAgentKnowsTheSocketCommands(t *testing.T) {
	// Task 8's help prints these lines, and its parser accepts these options.
	want := map[string]string{
		"list":      "liubai list [--tag <tag>] [--limit <n>]",
		"search":    "liubai search <text> [--tag <tag>] [--limit <n>]",
		"tags":      "liubai tags",
		"backlinks": "liubai backlinks <id> [--limit <n>]",
		"resolve":   "liubai resolve <title> [--limit <n>]",
		"read":      "liubai read <id>",
		"new":       "liubai new [--title <title>] [--tag <tag>]... [--file <path>]",
		"append":    "liubai append <id> [--tag <tag>]... [--file <path>]",
		"write":     "liubai write <id> --revision <n> [--file <path>]",
		"rename":    "liubai rename <id> <title>",
		"tag":       "liubai tag <id> [--add <tag>]... [--remove <tag>]...",
		"delete":    "liubai delete <id>",
	}
	if !reflect.DeepEqual(agentUsage, want) {
		t.Fatalf("agentUsage = %v, want %v", agentUsage, want)
	}
	// Every one of them is a command of the desktop: without arguments it is
	// served or asks for them, and is never unknown.
	d := &Desktop{w: agentTestWorkspace(t)}
	for command := range want {
		got := d.handleAgent(agentTestRequest(command, AgentArgs{}))
		if got.Error != nil && strings.HasPrefix(got.Error.Message, "Unknown command") {
			t.Errorf("%s is unknown to the desktop: %+v", command, got.Error)
		}
	}
}

func TestHandleAgentChecksProtocolVersion(t *testing.T) {
	d := &Desktop{w: agentTestWorkspace(t)}
	for _, v := range []int{0, 2, -1} {
		got := d.handleAgent(agentRequest{V: v, Command: "list", Agent: "Claude Code"})
		if got.OK || got.Result != nil || got.SchemaVersion != agentProtocol || got.Error == nil {
			t.Fatalf("version %d: response = %+v, want a refusal", v, got)
		}
		if got.Error.Code != "version_mismatch" || got.Error.Message != "Liubai has been updated. Restart Liubai and try again." {
			t.Errorf("version %d: error = %+v", v, *got.Error)
		}
	}
	// The version comes first: another Liubai may know other commands.
	if got := d.handleAgent(agentRequest{V: 2, Command: "frobnicate"}); got.Error == nil || got.Error.Code != "version_mismatch" {
		t.Errorf("an unknown command of another version: %+v", got)
	}
	if got := d.handleAgent(agentRequest{V: agentProtocol, Command: "list"}); !got.OK || got.SchemaVersion != agentProtocol || got.Error != nil {
		t.Errorf("the current version: %+v", got)
	}
}

func TestHandleAgentValidatesArguments(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	doc := agentTestDoc(t, w, "目标", "目标的正文")
	docs := len(w.docs)
	id, blank := doc.ID, " \n\t　"
	usage := func(command string) string { return "Usage: " + agentUsage[command] }
	const noRevision = "write needs --revision; get it from liubai read."
	const noContent = "Pass the text on standard input or with --file."
	unknown := func(command string) string {
		return "Unknown command: " + command + ". Run liubai help to see all commands."
	}
	for _, tc := range []struct {
		name    string
		command string
		args    AgentArgs
		key     string
		message string
	}{
		{"read without an ID", "read", AgentArgs{}, "bAgentUsage", usage("read")},
		{"read with a blank ID", "read", AgentArgs{ID: blank}, "bAgentUsage", usage("read")},
		{"backlinks without an ID", "backlinks", AgentArgs{Limit: 5}, "bAgentUsage", usage("backlinks")},
		{"append without an ID", "append", AgentArgs{Content: "追加"}, "bAgentUsage", usage("append")},
		{"write without an ID", "write", AgentArgs{Revision: agentTestRevision(0), Content: "新正文"}, "bAgentUsage", usage("write")},
		{"tag without an ID", "tag", AgentArgs{Add: []string{"工作"}}, "bAgentUsage", usage("tag")},
		{"delete without an ID", "delete", AgentArgs{}, "bAgentUsage", usage("delete")},
		{"rename without an ID", "rename", AgentArgs{Title: "新标题"}, "bAgentUsage", usage("rename")},
		{"search without a query", "search", AgentArgs{Tag: "工作"}, "bAgentUsage", usage("search")},
		{"search with a blank query", "search", AgentArgs{Query: "  "}, "bAgentUsage", usage("search")},
		{"resolve without a title", "resolve", AgentArgs{}, "bAgentUsage", usage("resolve")},
		{"resolve with a blank title", "resolve", AgentArgs{Title: blank}, "bAgentUsage", usage("resolve")},
		{"rename without a title", "rename", AgentArgs{ID: id}, "bAgentUsage", usage("rename")},
		{"rename with a blank title", "rename", AgentArgs{ID: id, Title: blank}, "bAgentUsage", usage("rename")},
		{"tag without tags", "tag", AgentArgs{ID: id}, "bAgentUsage", usage("tag")},
		{"tag with blank tags", "tag", AgentArgs{ID: id, Add: []string{" "}, Remove: []string{""}}, "bAgentUsage", usage("tag")},
		{"write without a revision", "write", AgentArgs{ID: id, Content: "新正文"}, "bAgentRevisionRequired", noRevision},
		{"write with nothing but an ID", "write", AgentArgs{ID: id}, "bAgentRevisionRequired", noRevision},
		{"write without text", "write", AgentArgs{ID: id, Revision: agentTestRevision(doc.Revision)}, "bAgentNoContent", noContent},
		{"write with blank text", "write", AgentArgs{ID: id, Revision: agentTestRevision(doc.Revision), Content: blank}, "bAgentNoContent", noContent},
		{"append without text", "append", AgentArgs{ID: id, Tags: []string{"工作"}}, "bAgentNoContent", noContent},
		{"new without text or title", "new", AgentArgs{Tags: []string{"工作"}}, "bAgentNoContent", noContent},
		{"new with blank text and title", "new", AgentArgs{Title: blank, Content: blank}, "bAgentNoContent", noContent},
		// skill and help are the liubai command's own, so Liubai does not know them.
		{"an unknown command", "frobnicate", AgentArgs{ID: id}, "bAgentUnknownCommand", unknown("frobnicate")},
		{"skill", "skill", AgentArgs{}, "bAgentUnknownCommand", unknown("skill")},
		{"help", "help", AgentArgs{}, "bAgentUnknownCommand", unknown("help")},
		{"no command", "", AgentArgs{}, "bAgentUnknownCommand", unknown("")},
	} {
		err := checkAgentArgs(tc.command, tc.args)
		var catalog *catalogError
		if !errors.As(err, &catalog) || catalog.Key != tc.key {
			t.Errorf("%s: checkAgentArgs = %v, want %s", tc.name, err, tc.key)
		} else if tc.key == "bAgentUsage" && catalog.Args["usage"] != agentUsage[tc.command] {
			t.Errorf("%s: usage = %v, want %q", tc.name, catalog.Args["usage"], agentUsage[tc.command])
		}
		failure := agentTestRefusal(t, d, tc.command, tc.args)
		if failure.Code != "usage" || failure.Message != tc.message {
			t.Errorf("%s: failure = %+v, want usage %q", tc.name, failure, tc.message)
		}
	}
	if changes := w.AgentChanges(); len(w.docs) != docs || len(changes) != 0 {
		t.Fatalf("refused requests left %d documents (was %d) and %d changes", len(w.docs), docs, len(changes))
	}

	// What is enough: a revision of 0 is a revision, and a draft may be made
	// from a title alone.
	for _, tc := range []struct {
		command string
		args    AgentArgs
	}{
		{"list", AgentArgs{}}, {"list", AgentArgs{Tag: "工作", Limit: 500}}, {"tags", AgentArgs{}},
		{"search", AgentArgs{Query: "读书"}}, {"backlinks", AgentArgs{ID: id}}, {"resolve", AgentArgs{Title: "周报"}},
		{"read", AgentArgs{ID: id}}, {"new", AgentArgs{Content: "正文"}}, {"new", AgentArgs{Title: "只有标题"}},
		{"append", AgentArgs{ID: id, Content: "追加"}}, {"write", AgentArgs{ID: id, Revision: agentTestRevision(0), Content: "新正文"}},
		{"rename", AgentArgs{ID: id, Title: "新标题"}}, {"tag", AgentArgs{ID: id, Add: []string{"工作"}}},
		{"tag", AgentArgs{ID: id, Remove: []string{"工作"}}}, {"delete", AgentArgs{ID: id}},
	} {
		if err := checkAgentArgs(tc.command, tc.args); err != nil {
			t.Errorf("%s %+v: checkAgentArgs = %v, want the arguments to be enough", tc.command, tc.args, err)
		}
	}
}

func TestHandleAgentQueries(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	report := agentTestDoc(t, w, "周报", "本周的事")
	notes := agentTestDoc(t, w, "", "---\ntags: [读书]\n---\n读书笔记，见 [[周报]]")
	later := agentTestDoc(t, w, "", "另见 [[周报]]，读书心得")
	// A new workspace starts with an empty draft, which goes once another
	// document is shown.
	if _, err := w.Activate(report.ID); err != nil {
		t.Fatal(err)
	}
	agentTestSetUpdated(t, w, report.ID, 1000)
	agentTestSetUpdated(t, w, notes.ID, 2000)
	agentTestSetUpdated(t, w, later.ID, 3000)
	listed := func(command string, args AgentArgs) AgentList {
		t.Helper()
		list, ok := agentTestAnswer(t, d, command, args).(AgentList)
		if !ok {
			t.Fatalf("%s answered with something other than an AgentList", command)
		}
		return list
	}
	check := func(what string, list AgentList, ids []string, total int, truncated bool) {
		t.Helper()
		if got := agentTestIDs(list); !reflect.DeepEqual(got, ids) || list.Total != total || list.Truncated != truncated {
			t.Errorf("%s = ids %v, total %d, truncated %v; want %v, %d, %v", what, got, list.Total, list.Truncated, ids, total, truncated)
		}
	}

	check("list", listed("list", AgentArgs{}), []string{later.ID, notes.ID, report.ID}, 3, false)
	check("list with a limit", listed("list", AgentArgs{Limit: 2}), []string{later.ID, notes.ID}, 3, true)
	check("list with a tag", listed("list", AgentArgs{Tag: "读书"}), []string{notes.ID}, 1, false)
	found := listed("search", AgentArgs{Query: "读书"})
	if got := slices.Sorted(slices.Values(agentTestIDs(found))); !reflect.DeepEqual(got, slices.Sorted(slices.Values([]string{later.ID, notes.ID}))) || found.Total != 2 || found.Truncated {
		t.Errorf("search = %+v, want %s and %s", found, later.ID, notes.ID)
	}
	check("search with a tag", listed("search", AgentArgs{Query: "读书", Tag: "读书"}), []string{notes.ID}, 1, false)
	if cut := listed("search", AgentArgs{Query: "读书", Limit: 1}); len(cut.Items) != 1 || cut.Total != 2 || !cut.Truncated {
		t.Errorf("search with a limit = %+v, want one of two", cut)
	}
	check("backlinks", listed("backlinks", AgentArgs{ID: report.ID}), []string{later.ID, notes.ID}, 2, false)
	check("backlinks with a limit", listed("backlinks", AgentArgs{ID: report.ID, Limit: 1}), []string{later.ID}, 2, true)
	check("resolve", listed("resolve", AgentArgs{Title: "周报"}), []string{report.ID}, 1, false)

	if got := string(agentTestJSON(t, agentTestAnswer(t, d, "tags", AgentArgs{}))); got != `{"tags":[{"name":"读书","count":1}]}` {
		t.Errorf("tags = %s", got)
	}
	empty := &Desktop{w: agentTestWorkspace(t)}
	if got := string(agentTestJSON(t, agentTestAnswer(t, empty, "tags", AgentArgs{}))); got != `{"tags":[]}` {
		t.Errorf("tags without any = %s, want an empty array", got)
	}

	doc, ok := agentTestAnswer(t, d, "read", AgentArgs{ID: report.ID}).(AgentDocument)
	if !ok || doc.ID != report.ID || doc.Title != "周报" || doc.Content != "本周的事" || doc.Revision != report.Revision || doc.Tags == nil || len(doc.Tags) != 0 {
		t.Errorf("read = %+v (%v), want the document with its content", doc, ok)
	}

	// Titles that several documents have: resolve lists them, up to the limit.
	agentTestDoc(t, w, "周报", "另一篇周报")
	if got := listed("resolve", AgentArgs{Title: "周报", Limit: 1}); len(got.Items) != 1 || got.Total != 2 || !got.Truncated {
		t.Errorf("resolve with a limit = %+v, want one of two", got)
	}

	for _, tc := range []struct {
		name    string
		command string
		args    AgentArgs
		code    string
	}{
		{"read of an unknown document", "read", AgentArgs{ID: "no-such-document"}, "not_found"},
		{"backlinks of an unknown document", "backlinks", AgentArgs{ID: "no-such-document"}, "not_found"},
		{"search with a line break", "search", AgentArgs{Query: "第一行\n第二行"}, "invalid"},
		{"list with an invalid tag", "list", AgentArgs{Tag: strings.Repeat("字", 81)}, "invalid"},
		{"search with an invalid tag", "search", AgentArgs{Query: "读书", Tag: "a\x01b"}, "invalid"},
		{"resolve of a title that cannot be linked", "resolve", AgentArgs{Title: "a|b"}, "invalid"},
	} {
		if failure := agentTestRefusal(t, d, tc.command, tc.args); failure.Code != tc.code || failure.Message == "" {
			t.Errorf("%s: failure = %+v, want %s", tc.name, failure, tc.code)
		}
	}
	if failure := agentTestRefusal(t, d, "read", AgentArgs{ID: "no-such-document"}); failure.Message != "Document does not exist" {
		t.Errorf("message = %q", failure.Message)
	}
}

func TestHandleAgentReadsAndWrites(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	reply := func(command string, args AgentArgs) *AgentReply {
		t.Helper()
		got, ok := agentTestAnswer(t, d, command, args).(*AgentReply)
		if !ok || got == nil || got.ID == "" {
			t.Fatalf("%s answered with %+v, want a reply", command, got)
		}
		return got
	}
	read := func(id string) AgentDocument {
		t.Helper()
		doc, ok := agentTestAnswer(t, d, "read", AgentArgs{ID: id}).(AgentDocument)
		if !ok {
			t.Fatal("read answered with something other than an AgentDocument")
		}
		return doc
	}

	created := reply("new", AgentArgs{Title: "会议记录", Content: "# 会议\n\n第一段", Tags: []string{"工作"}})
	if created.Title != "会议记录" || created.Change == "" {
		t.Fatalf("new = %+v", created)
	}
	id := created.ID
	// Only the sidebar shows it: the document the user has open stays.
	if current := w.State().Current.ID; current == id {
		t.Fatal("new showed the draft")
	}
	text := "---\ntags: [\"工作\"]\n---\n\n# 会议\n\n第一段"
	if doc := read(id); doc.Content != text || doc.Title != "会议记录" || !reflect.DeepEqual(doc.Tags, []string{"工作"}) {
		t.Fatalf("read after new = %+v", doc)
	}
	list, _ := agentTestAnswer(t, d, "list", AgentArgs{}).(AgentList)
	if !slices.Contains(agentTestIDs(list), id) {
		t.Fatalf("list = %v, want it to hold %s", agentTestIDs(list), id)
	}

	reply("append", AgentArgs{ID: id, Content: "第二段"})
	text += "\n\n第二段"
	doc := read(id)
	if doc.Content != text {
		t.Fatalf("read after append = %q, want %q", doc.Content, text)
	}
	text = strings.Replace(text, "第一段", "改写后的第一段", 1)
	if written := reply("write", AgentArgs{ID: id, Revision: agentTestRevision(doc.Revision), Content: text}); written.Revision != doc.Revision+1 {
		t.Fatalf("write = %+v, want revision %d", written, doc.Revision+1)
	}
	if doc = read(id); doc.Content != text {
		t.Fatalf("read after write = %q, want %q", doc.Content, text)
	}
	if renamed := reply("rename", AgentArgs{ID: id, Title: "周会记录"}); renamed.Title != "周会记录" || renamed.Links == nil {
		t.Fatalf("rename = %+v", renamed)
	}
	reply("tag", AgentArgs{ID: id, Add: []string{"归档"}, Remove: []string{"工作"}})
	if doc = read(id); doc.Title != "周会记录" || !reflect.DeepEqual(doc.Tags, []string{"归档"}) {
		t.Fatalf("read after rename and tag = %+v", doc)
	}
	if deleted := reply("delete", AgentArgs{ID: id}); deleted.Title != "周会记录" || deleted.Change == "" {
		t.Fatalf("delete = %+v", deleted)
	}
	list, _ = agentTestAnswer(t, d, "list", AgentArgs{}).(AgentList)
	if slices.Contains(agentTestIDs(list), id) {
		t.Fatalf("list = %v, want it without the deleted %s", agentTestIDs(list), id)
	}
	if failure := agentTestRefusal(t, d, "read", AgentArgs{ID: id}); failure.Code != "not_found" {
		t.Fatalf("read of the deleted document: %+v", failure)
	}

	// Every change is logged with the agent that asked for it, newest first.
	var actions []string
	for _, change := range w.AgentChanges() {
		if change.Agent != "Claude Code" {
			t.Errorf("change %+v was made by %q, want Claude Code", change, change.Agent)
		}
		actions = append(actions, change.Action)
	}
	if want := []string{"delete", "tag", "rename", "write", "append", "new"}; !reflect.DeepEqual(actions, want) {
		t.Fatalf("logged actions = %v, want %v", actions, want)
	}
}

func TestHandleAgentReportsWhatTheWorkspaceRefuses(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	first := agentTestDoc(t, w, "甲", "甲的正文")
	agentTestDoc(t, w, "乙", "乙的正文")
	_, file := openFile(t, w, "note.md", "文件正文\n")
	saved, err := w.Update(Edit{ID: first.ID, Revision: first.Revision, Content: "甲的正文，用户又写了一句"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		command string
		args    AgentArgs
		code    string
		message string
	}{
		{"append to an unknown document", "append", AgentArgs{ID: "no-such-document", Content: "x"}, "not_found", "Document does not exist"},
		{"delete of an unknown document", "delete", AgentArgs{ID: "no-such-document"}, "not_found", "Document does not exist"},
		{"write with a stale revision", "write", AgentArgs{ID: first.ID, Revision: agentTestRevision(first.Revision), Content: "改写"}, "stale_revision", ""},
		{"rename to a title another document has", "rename", AgentArgs{ID: first.ID, Title: "乙"}, "title_taken", "Another document is already titled “乙”."},
		{"rename of an opened file", "rename", AgentArgs{ID: file.ID, Title: "新名字"}, "cannot_rename_file", ""},
		{"tag with an invalid tag", "tag", AgentArgs{ID: first.ID, Add: []string{"a\x01b"}}, "invalid", ""},
		{"append of something too large", "append", AgentArgs{ID: first.ID, Content: strings.Repeat("a", maxDocument)}, "invalid", ""},
	} {
		failure := agentTestRefusal(t, d, tc.command, tc.args)
		if failure.Code != tc.code || failure.Message == "" || (tc.message != "" && failure.Message != tc.message) {
			t.Errorf("%s: failure = %+v, want %s %q", tc.name, failure, tc.code, tc.message)
		}
	}
	if got := agentTestGet(t, w, first.ID); got.Content != saved.Content || got.Revision != saved.Revision || got.Title != "甲" {
		t.Fatalf("refused changes left the document as %+v", got)
	}
	if changes := w.AgentChanges(); len(changes) != 0 {
		t.Fatalf("refused changes were logged: %+v", changes)
	}

	// An error nobody foresaw, here a log that cannot be written, is a
	// failure with what went wrong.
	agentTestBlockLog(t, w)
	docs := len(w.docs)
	if failure := agentTestRefusal(t, d, "new", AgentArgs{Content: "不会留下"}); failure.Code != "failed" || failure.Message == "" {
		t.Fatalf("new with a log that cannot be written: %+v, want failed", failure)
	}
	if len(w.docs) != docs {
		t.Fatalf("the refused draft stayed: %d documents, want %d", len(w.docs), docs)
	}
}

func TestHandleAgentGoesThroughThePageOnlyWhenItIsReady(t *testing.T) {
	w := agentTestWorkspace(t)
	// A window that has no page stands in for the app's. Calling its page
	// fails, as the workspace's answer never does for an unknown document, so
	// the failure tells which way a change went. Only changes that are refused
	// are made here: a change that stands tells the window, which a test must
	// not touch.
	window := &mygo.Window{}
	for _, tc := range []struct {
		name    string
		native  bool
		win     *mygo.Window
		ready   bool
		viaPage bool
	}{
		{"the app has no integration", false, window, true, false},
		{"the app has no window", true, nil, true, false},
		{"the page has not asked for the state", true, window, false, false},
		{"the page is ready", true, window, true, true},
	} {
		d := &Desktop{w: w, win: tc.win}
		if tc.native {
			d.native = newDesktopIntegration(w)
			defer d.native.cancel()
		}
		d.pageReady.Store(tc.ready)
		if got := d.agentPageReady(); got != tc.viaPage {
			t.Errorf("%s: agentPageReady = %v, want %v", tc.name, got, tc.viaPage)
		}
		code := "not_found"
		if tc.viaPage {
			code = "failed"
		}
		if failure := agentTestRefusal(t, d, "delete", AgentArgs{ID: "no-such-document"}); failure.Code != code {
			t.Errorf("%s: delete of an unknown document = %+v, want %s", tc.name, failure, code)
		}
		// The workspace names the change it cannot find; the page does not.
		undone := d.undoAgentChange("no-such-change")
		if undone.Error == nil || undone.Error.Code != "failed" || strings.Contains(undone.Error.Message, "no-such-change") == tc.viaPage {
			t.Errorf("%s: undo of an unknown change = %+v, want it made %s", tc.name, undone.Error, map[bool]string{false: "in the workspace", true: "through the page"}[tc.viaPage])
		}
		if tc.viaPage {
			docs := len(w.docs)
			if failure := agentTestRefusal(t, d, "new", AgentArgs{Content: "# 页面不在"}); failure.Code != "failed" || failure.Message == "" || len(w.docs) != docs {
				t.Errorf("%s: new = %+v with %d documents, want a failure and no new document (was %d)", tc.name, failure, len(w.docs), docs)
			}
		}
	}
}

func TestHandleAgentCallsThePageByName(t *testing.T) {
	// The page defines these functions (window.liubaiAgentApply and
	// window.liubaiAgentUndo) and takes the request as the one binding does.
	got, err := agentPageCall("liubaiAgentApply", AgentApplyRequest{
		Agent: "Claude Code", Command: "write", Args: AgentArgs{ID: "x", Revision: agentTestRevision(0), Content: "a\nb 字"},
	})
	if want := `window.liubaiAgentApply({"agent":"Claude Code","command":"write","args":{"id":"x","revision":0,"content":"a\nb 字"}})`; err != nil || got != want {
		t.Errorf("apply call = %s (%v), want %s", got, err, want)
	}
	if got, err := agentPageCall("liubaiAgentUndo", "1796575544267-fb222380"); err != nil || got != `window.liubaiAgentUndo("1796575544267-fb222380")` {
		t.Errorf("undo call = %s (%v)", got, err)
	}
}

func TestHandleAgentAnswersAChangeFromItsResult(t *testing.T) {
	reply := &AgentReply{ID: "a", Title: "T", Change: "c"}
	failure := &AgentFailure{Code: "busy", Message: "m"}

	served := agentChangeResponse(AgentResult{Reply: reply}, "en")
	if !served.OK || served.Result != any(reply) || served.Error != nil || served.SchemaVersion != agentProtocol {
		t.Errorf("a reply: %+v", served)
	}
	// The page answers a change it could not make with the failure.
	refused := agentChangeResponse(AgentResult{Error: failure}, "en")
	if refused.OK || refused.Result != nil || refused.Error != failure || refused.SchemaVersion != agentProtocol {
		t.Errorf("a failure: %+v", refused)
	}
	// An answer with neither says nothing about the change, so it is no success.
	silent := agentChangeResponse(AgentResult{}, "en")
	if silent.OK || silent.Result != nil || silent.Error == nil || silent.Error.Code != "failed" || silent.Error.Message == "" {
		t.Errorf("no reply and no failure: %+v", silent)
	}
}

func TestHandleAgentBindingsReportFailuresInTheResult(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	// A failure is data, so that the page gets its code and message; the
	// lists in it are arrays, so that the page can go through them.
	for name, got := range map[string]AgentResult{
		"AgentApply":      d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: "no-such-document"}}),
		"UndoAgentChange": d.UndoAgentChange("no-such-change"),
	} {
		if got.Reply != nil || got.Error == nil || got.Error.Message == "" {
			t.Errorf("%s: result = %+v, want a failure", name, got)
		}
		if data := string(agentTestJSON(t, got)); !strings.Contains(data, `"edits":[]`) || !strings.Contains(data, `"recent":[]`) || !strings.Contains(data, `"deleted":[]`) {
			t.Errorf("%s: result = %s, want empty lists as arrays", name, data)
		}
	}
	if got := d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: "no-such-document"}}); got.Error.Code != "not_found" {
		t.Errorf("AgentApply of an unknown document: %+v", got.Error)
	}
	if got := d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "frobnicate"}); got.Error == nil || got.Error.Code != "usage" {
		t.Errorf("AgentApply of an unknown command: %+v", got.Error)
	}
	// Undo is not a command of the liubai command, so a change that was undone
	// already is a failure like any other.
	if got := d.UndoAgentChange("no-such-change"); got.Error.Code != "failed" {
		t.Errorf("UndoAgentChange of an unknown change: %+v", got.Error)
	}

	// Without a page the changes are made in the workspace, and the settings
	// page undoes them there too.
	made := func(content string) *AgentReply {
		t.Helper()
		got := d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Content: content}})
		if got.Error != nil || got.Reply == nil || got.Reply.Change == "" || len(got.Recent) != 1 {
			t.Fatalf("AgentApply of new: %+v", got)
		}
		return got.Reply
	}
	first, second := made("# 第一篇"), made("# 第二篇")
	for name, undo := range map[string]struct {
		reply *AgentReply
		do    func(string) AgentResult
	}{
		"UndoAgentChange": {first, d.UndoAgentChange},
		"undoAgentChange": {second, d.undoAgentChange},
	} {
		got := undo.do(undo.reply.Change)
		if got.Error != nil || len(got.Undo) != 1 || got.Undo[0].ID != undo.reply.ID || got.Undo[0].Result != "restored" || !reflect.DeepEqual(got.Deleted, []string{undo.reply.ID}) {
			t.Errorf("%s: result = %+v", name, got)
		}
		if again := undo.do(undo.reply.Change); again.Error == nil || again.Error.Code != "failed" || again.Error.Message != "This change has already been undone." {
			t.Errorf("%s again: %+v, want the change to be undone already", name, again.Error)
		}
	}
	for _, change := range w.AgentChanges() {
		if change.Undone.IsZero() {
			t.Errorf("change %+v was not marked undone", change)
		}
	}
}

func TestHandleAgentBindingsTellTheWindowOfAChange(t *testing.T) {
	w := agentTestWorkspace(t)
	// The integration's worker does not run here, so a signal stays queued.
	d := &Desktop{w: w, native: newDesktopIntegration(w)}
	defer d.native.cancel()
	signalled := func() bool {
		select {
		case <-d.native.wake:
			return true
		default:
			return false
		}
	}
	id := w.State().Current.ID
	if got := d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: "no-such-document", Content: "段落"}}); got.Error == nil || signalled() {
		t.Fatalf("a refused change: %+v, want a failure that leaves the window alone", got.Error)
	}
	// A change to the open document, and its undo, tell the window, which
	// then shows whether that document is edited, as after Delete or Reload.
	appended := d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "append", Args: AgentArgs{ID: id, Content: "段落"}})
	if appended.Error != nil || appended.Reply == nil || !signalled() {
		t.Fatalf("append: %+v; the window was not told", appended.Error)
	}
	if undone := d.UndoAgentChange(appended.Reply.Change); undone.Error != nil || !signalled() {
		t.Fatalf("undo: %+v; the window was not told", undone.Error)
	}
}

func TestHandleAgentAnswersInTheInterfaceLanguage(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	settings := &settingsWindow{desktop: d}
	if d.locale() != "en" || settings.locale() != "en" {
		t.Fatalf("locale = %q, settings %q, want en", d.locale(), settings.locale())
	}
	w.mu.Lock()
	w.localePreference = "zh-Hans"
	w.mu.Unlock()
	if d.locale() != "zh-Hans" || settings.locale() != "zh-Hans" {
		t.Fatalf("locale = %q, settings %q, want zh-Hans", d.locale(), settings.locale())
	}
	if got := agentTestRefusal(t, d, "read", AgentArgs{}); got.Message != "用法：liubai read <id>" {
		t.Errorf("usage error = %q", got.Message)
	}
	if got := d.handleAgent(agentRequest{V: 2, Command: "list"}); got.Error == nil || got.Error.Message != "留白已经更新，请重启留白后再试" {
		t.Errorf("version mismatch = %+v", got.Error)
	}
	// So are the titles of what the command answers with.
	untitled, ok := agentTestAnswer(t, d, "new", AgentArgs{Content: "```\n只有代码\n```"}).(*AgentReply)
	if !ok || untitled.Title != locales.In("zh-Hans").BUntitled() {
		t.Errorf("new = %+v, want a title of %q", untitled, locales.In("zh-Hans").BUntitled())
	}
	if got := d.AgentApply(AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: "no-such-document"}}); got.Error == nil || got.Error.Message != "文稿不存在" {
		t.Errorf("AgentApply failure = %+v", got.Error)
	}
}

func TestHandleAgentBindingsAnswerInTheLocaleTheyAreGiven(t *testing.T) {
	w := agentTestWorkspace(t)
	d := &Desktop{w: w}
	missing := AgentApplyRequest{Agent: "Codex", Command: "delete", Args: AgentArgs{ID: "no-such-document"}}
	untitled := AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Content: "```\n只有代码\n```"}}
	made := d.AgentApply(untitled)
	if made.Error != nil || made.Reply == nil || d.UndoAgentChange(made.Reply.Change).Error != nil {
		t.Fatalf("setting up a change that was undone: %+v", made)
	}
	noDocument := map[string]string{"en": "Document does not exist", "zh-Hans": "文稿不存在"}
	undoneAlready := map[string]string{"en": "This change has already been undone.", "zh-Hans": "这条改动已经撤回过了"}
	titles := map[string]string{"en": locales.In("en").BUntitled(), "zh-Hans": locales.In("zh-Hans").BUntitled()}
	if titles["en"] == titles["zh-Hans"] {
		t.Fatalf("an untitled draft has the same title in both languages: %q", titles["en"])
	}
	message := func(result AgentResult) string {
		t.Helper()
		if result.Error == nil {
			t.Fatalf("result = %+v, want a failure", result)
		}
		return result.Error.Message
	}
	title := func(result AgentResult) string {
		t.Helper()
		if result.Error != nil || result.Reply == nil || len(result.Recent) != 1 || result.Recent[0].Title != result.Reply.Title {
			t.Fatalf("result = %+v, want a reply and the same title in Recent", result)
		}
		return result.Reply.Title
	}
	// newChange is a change that can be undone, of a draft with no title.
	newChange := func() string {
		t.Helper()
		result := d.AgentApply(untitled)
		if result.Error != nil || result.Reply == nil {
			t.Fatalf("new = %+v", result)
		}
		return result.Reply.Change
	}
	undoneTitle := func(result AgentResult) string {
		t.Helper()
		if result.Error != nil || len(result.Undo) != 1 {
			t.Fatalf("undo = %+v, want one document undone", result)
		}
		return result.Undo[0].Title
	}
	check := func(what, got, language string, want map[string]string) {
		t.Helper()
		if got != want[language] {
			t.Errorf("%s = %q, want %q (%s)", what, got, want[language], language)
		}
	}

	// The bound methods answer in the language of the interface, which the
	// workspace keeps. The dev server asks for the page's language, and what it
	// is given decides, whatever the interface shows.
	for _, tc := range []struct{ interfaceIn, askedFor string }{{"en", "zh-Hans"}, {"zh-Hans", "en"}} {
		w.mu.Lock()
		w.localePreference = tc.interfaceIn
		w.mu.Unlock()
		in := " (interface in " + tc.interfaceIn + ", asked for " + tc.askedFor + ")"
		check("AgentApply"+in, message(d.AgentApply(missing)), tc.interfaceIn, noDocument)
		check("agentApplyIn"+in, message(d.agentApplyIn(missing, tc.askedFor)), tc.askedFor, noDocument)
		check("UndoAgentChange"+in, message(d.UndoAgentChange(made.Reply.Change)), tc.interfaceIn, undoneAlready)
		check("undoAgentChangeIn"+in, message(d.undoAgentChangeIn(made.Reply.Change, tc.askedFor)), tc.askedFor, undoneAlready)
		// The titles of what a change made are in that language too.
		check("AgentApply title"+in, title(d.AgentApply(untitled)), tc.interfaceIn, titles)
		check("agentApplyIn title"+in, title(d.agentApplyIn(untitled, tc.askedFor)), tc.askedFor, titles)
		// So is what an undo says of the document it undid.
		check("UndoAgentChange title"+in, undoneTitle(d.UndoAgentChange(newChange())), tc.interfaceIn, titles)
		check("undoAgentChangeIn title"+in, undoneTitle(d.undoAgentChangeIn(newChange(), tc.askedFor)), tc.askedFor, titles)
	}
	// A failure keeps its code in either language.
	if got := d.agentApplyIn(missing, "zh-Hans"); got.Error.Code != "not_found" {
		t.Errorf("agentApplyIn failure = %+v, want not_found", got.Error)
	}
}

func TestAgentFailureCodes(t *testing.T) {
	for _, tc := range []struct {
		code string
		keys []string
	}{
		{"not_found", []string{"bDocumentMissing"}},
		{"stale_revision", []string{"bDocumentChanged"}},
		{"disk_changed", []string{"bDiskChanged"}},
		{"cannot_rename_file", []string{"bRenameExistingFile"}},
		{"title_taken", []string{"bAgentTitleTaken"}},
		{"busy", []string{"bAgentBusy"}},
		{"usage", []string{"bAgentUsage", "bAgentUnknownCommand", "bAgentRevisionRequired", "bAgentNoContent"}},
		{"invalid", []string{
			"bInvalidDocument", "bNameRequired", "bCaptureEmpty", "bCaptureInvalidTags", "bCaptureTagsMetadata",
			"bFilterInvalidTag", "bWikiInvalidName",
		}},
		{"version_mismatch", []string{"bAgentVersionMismatch"}},
		// The liubai command's own, when it cannot reach Liubai.
		{"unavailable", []string{"bAgentUnavailable"}},
		{"blocked", []string{"bAgentBlocked"}},
		// Undoing is no command of the liubai command, so what it refuses is
		// no more than a failure, as is any other message nobody maps.
		{"failed", []string{"bAgentAlreadyUndone", "bUnknownTheme"}},
	} {
		for _, key := range tc.keys {
			err := messageError(key, nil)
			got := agentFailure(err, "en")
			if got == nil || got.Code != tc.code || got.Message != errorIn(err, "en") || got.Message == "" || got.Message == key {
				t.Errorf("%s: failure = %+v, want code %s and its message", key, got, tc.code)
			}
		}
	}

	// The messages normalizeSearchQuery gives are invalid whatever they are called.
	for _, query := range []string{"\xff", strings.Repeat("字", 129), "第一行\n第二行"} {
		_, err := normalizeSearchQuery(query)
		if err == nil {
			t.Fatalf("query %q was accepted", query)
		}
		if got := agentFailure(err, "en"); got.Code != "invalid" {
			t.Errorf("query %q: failure = %+v, want invalid", query, got)
		}
	}

	// Any other error is a failure that says what went wrong.
	if got := agentFailure(errors.New("disk full"), "en"); got.Code != "failed" || got.Message != "disk full" {
		t.Errorf("disk full: %+v", got)
	}
	// Of errors joined, the first one with a message of the catalog has its code.
	joined := errors.Join(messageError("bDiskChanged", nil), errors.New("restoring failed too"))
	if got := agentFailure(joined, "en"); got.Code != "disk_changed" || !strings.Contains(got.Message, "restoring failed too") {
		t.Errorf("joined errors: %+v", got)
	}
	if got := agentFailure(nil, "en"); got != nil {
		t.Errorf("no error: %+v, want no failure", got)
	}

	// The message is in the language asked for.
	busy := messageError("bAgentBusy", map[string]any{"title": "周报"})
	if en := agentFailure(busy, "en"); en.Message != "The user is editing “周报”. Try again in a few seconds." {
		t.Errorf("en message = %q", en.Message)
	}
	if zh := agentFailure(busy, "zh-Hans"); zh.Message != "用户正在编辑「周报」，过几秒再试" || zh.Code != "busy" {
		t.Errorf("zh-Hans failure = %+v", zh)
	}
}

func TestAgentUndoResponseRejectsEmptyResult(t *testing.T) {
	got := agentUndoResponse(AgentResult{}, "en")
	if got.Error == nil || got.Error.Code != "failed" || got.Error.Message != "the undo gave no reply" {
		t.Fatalf("empty result = %+v, want failed error", got)
	}
	ok := AgentResult{Undo: []AgentUndoDoc{{ID: "d1", Title: "T", Result: "restored"}}}
	if got := agentUndoResponse(ok, "en"); !reflect.DeepEqual(got, ok) {
		t.Fatalf("valid undo = %+v, want unchanged %+v", got, ok)
	}
	busy := AgentResult{Error: &AgentFailure{Code: "busy", Message: "busy"}}
	if got := agentUndoResponse(busy, "en"); !reflect.DeepEqual(got, busy) {
		t.Fatalf("error undo = %+v, want unchanged %+v", got, busy)
	}
}
