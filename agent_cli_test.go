package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// cliTestEnv is the environment of a liubai command whose Liubai keeps its
// documents in a short temporary folder of its own (see agentTestShortDir).
// Its standard input is a terminal, no agent runs it, it speaks English, and
// opening Liubai fails. dials and launches count its attempts at both.
func cliTestEnv(t *testing.T) (env cliEnv, dials, launches *atomic.Int32) {
	t.Helper()
	dials, launches = new(atomic.Int32), new(atomic.Int32)
	env = cliEnv{
		Stdin:    strings.NewReader(""),
		StdinTTY: true,
		Stdout:   io.Discard,
		Getenv:   func(string) string { return "" },
		Root:     agentTestShortDir(t),
		Dial: func(path string) (net.Conn, error) {
			dials.Add(1)
			return net.DialTimeout("unix", path, 2*time.Second)
		},
		Launch: func() error {
			launches.Add(1)
			return errors.New("a test opens no Liubai")
		},
		Wait:   time.Second,
		Locale: "en",
	}
	return env, dials, launches
}

// cliTestRun runs the liubai command with args in env, and returns its exit
// code and what it printed.
func cliTestRun(t *testing.T, env cliEnv, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	env.Stdout = &out
	code := runCLI(args, env)
	return code, out.String()
}

// cliTestFailure is the failure the command printed, which must be one line of
// JSON. The test fails when the command printed a success.
func cliTestFailure(t *testing.T, out string) AgentFailure {
	t.Helper()
	r := agentTestParse(t, out)
	if r.OK || r.Error == nil || r.SchemaVersion != agentProtocol {
		t.Fatalf("output %.300q is no failure", out)
	}
	return *r.Error
}

// cliTestServe is a Liubai at env's data folder that answers with handle until
// the test ends.
func cliTestServe(t *testing.T, env cliEnv, handle func(agentRequest) agentResponse) {
	t.Helper()
	agentTestListen(t, agentSocketPath(env.Root), handle)
}

// cliTestOpener is a Launch that returns at once and opens a Liubai at path,
// answering with handle, delay later: Liubai opens its socket some time after
// it starts. launches counts the calls.
func cliTestOpener(t *testing.T, path string, delay time.Duration, launches *atomic.Int32, handle func(agentRequest) agentResponse) func() error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var servers []*agentServer
	t.Cleanup(func() {
		wg.Wait()
		for _, s := range servers {
			_ = s.Close()
		}
	})
	return func() error {
		launches.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(delay)
			s, err := listenAgent(path, handle, agentTestReject)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			servers = append(servers, s)
			mu.Unlock()
		}()
		return nil
	}
}

// cliTestRaw is a server at path that reads a request line, then does what
// answer does, and hangs up.
func cliTestRaw(t *testing.T, path string, answer func(net.Conn)) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(conn).ReadBytes('\n')
			answer(conn)
			_ = conn.Close()
		}
	}()
}

// cliTestDialError is a dial that the system refused with errno.
func cliTestDialError(errno syscall.Errno) error {
	return &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", errno)}
}

// cliTestUnread is standard input that must not be read.
type cliTestUnread struct{ t *testing.T }

func (r cliTestUnread) Read([]byte) (int, error) {
	r.t.Error("standard input was read")
	return 0, io.EOF
}

// cliTestEndless is standard input that never ends.
type cliTestEndless struct{}

func (cliTestEndless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestCLIParsesCommands(t *testing.T) {
	env, _, launches := cliTestEnv(t)
	env.Getenv = func(name string) string { return map[string]string{"CODEX_THREAD_ID": "t"}[name] }
	requests := make(chan agentRequest, 1)
	cliTestServe(t, env, func(req agentRequest) agentResponse {
		requests <- req
		return agentTestEcho(req)
	})
	file := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(file, []byte("文件里的正文"), 0600); err != nil {
		t.Fatal(err)
	}
	revision := 3
	for _, tc := range []struct {
		args  []string
		stdin string // standard input, which is no terminal when it holds something
		want  AgentArgs
	}{
		{[]string{"search", "读书", "笔记", "--tag", "工作", "--limit", "5"}, "", AgentArgs{Query: "读书 笔记", Tag: "工作", Limit: 5}},
		{[]string{"tag", "abc", "--add", "a", "--add=b", "--remove", "c"}, "", AgentArgs{ID: "abc", Add: []string{"a", "b"}, Remove: []string{"c"}}},
		{[]string{"rename", "abc", "新", "标题"}, "", AgentArgs{ID: "abc", Title: "新 标题"}},
		{[]string{"write", "abc", "--revision", "3"}, "x", AgentArgs{ID: "abc", Revision: &revision, Content: "x"}},
		// Options go anywhere after the command; after --, nothing is one.
		{[]string{"list", "--limit=7", "--tag", "读书"}, "", AgentArgs{Tag: "读书", Limit: 7}},
		{[]string{"resolve", "--limit", "2", "周", "报"}, "", AgentArgs{Title: "周 报", Limit: 2}},
		{[]string{"search", "--", "--tag", "x"}, "", AgentArgs{Query: "--tag x"}},
		{[]string{"backlinks", "--limit", "100", "abc"}, "", AgentArgs{ID: "abc", Limit: 100}},
		// new and append give tags, and take their text from --file before
		// standard input.
		{[]string{"new", "--title", "会议记录", "--tag", "工作", "--tag=周报", "--file", file}, "", AgentArgs{Title: "会议记录", Tags: []string{"工作", "周报"}, Content: "文件里的正文"}},
		{[]string{"append", "abc", "--file=" + file}, "标准输入", AgentArgs{ID: "abc", Content: "文件里的正文"}},
		{[]string{"append", "--tag", "工作", "abc"}, "追加的正文", AgentArgs{ID: "abc", Tags: []string{"工作"}, Content: "追加的正文"}},
		{[]string{"read", "abc"}, "", AgentArgs{ID: "abc"}},
		{[]string{"delete", "abc"}, "", AgentArgs{ID: "abc"}},
		{[]string{"tags"}, "", AgentArgs{}},
		{[]string{"list"}, "", AgentArgs{}},
	} {
		env.Stdin, env.StdinTTY = strings.NewReader(tc.stdin), tc.stdin == ""
		code, out := cliTestRun(t, env, tc.args...)
		if want := `{"schemaVersion":1,"ok":true,"result":"` + tc.args[0] + `"}` + "\n"; code != 0 || out != want {
			t.Errorf("%q: exit %d, output %q; want 0 and %q", tc.args, code, out, want)
			select { // what reached Liubai all the same, so that the next request finds room
			case <-requests:
			default:
			}
			continue
		}
		req := <-requests
		if req.V != agentProtocol || req.Command != tc.args[0] || req.Agent != "Codex" || !reflect.DeepEqual(req.Args, tc.want) {
			t.Errorf("%q: Liubai got %+v with args %+v, want args %+v", tc.args, req, req.Args, tc.want)
		}
	}
	if n := launches.Load(); n != 0 {
		t.Errorf("Liubai was opened %d times while it was running", n)
	}
}

func TestCLIUsageErrors(t *testing.T) {
	env, dials, launches := cliTestEnv(t)
	usage := func(command string) string { return "Usage: " + agentUsage[command] }
	unknown := func(command string) string {
		return "Unknown command: " + command + ". Run liubai help to see all commands."
	}
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"read"}, usage("read")},
		{[]string{"write", "abc"}, "write needs --revision; get it from liubai read."},
		{[]string{"frobnicate"}, unknown("frobnicate")},
		{[]string{"list", "--bogus"}, usage("list")},
		{[]string{"list", "--limit", "x"}, usage("list")},
		{[]string{"frobnicate", "--bogus"}, unknown("frobnicate")},
		// An option without its value, given twice where it is one, or of
		// another command.
		{[]string{"list", "--tag"}, usage("list")},
		{[]string{"list", "--tag", "a", "--tag", "b"}, usage("list")},
		{[]string{"append", "abc", "--file", "a", "--file", "b"}, usage("append")},
		{[]string{"read", "abc", "--tag", "x"}, usage("read")},
		{[]string{"write", "abc", "--revision", "3.5"}, usage("write")},
		// Only a whole option of the usage line is an option.
		{[]string{"new", "--title <title>] [--tag=x"}, usage("new")},
		{[]string{"list", "--=x"}, usage("list")},
		// Arguments too many or too few.
		{[]string{"read", "abc", "def"}, usage("read")},
		{[]string{"tags", "x"}, usage("tags")},
		{[]string{"new", "会议记录"}, usage("new")},
		{[]string{"rename", "abc"}, usage("rename")},
		{[]string{"tag", "abc"}, usage("tag")},
		{[]string{"search"}, usage("search")},
	} {
		code, out := cliTestRun(t, env, tc.args...)
		if failure := cliTestFailure(t, out); code != 1 || failure != (AgentFailure{Code: "usage", Message: tc.message}) {
			t.Errorf("%q: exit %d, %+v; want 1 and usage %q", tc.args, code, failure, tc.message)
		}
	}
	// The message is in the language of Liubai's interface.
	env.Locale = "zh-Hans"
	code, out := cliTestRun(t, env, "list", "--bogus")
	if failure := cliTestFailure(t, out); code != 1 || failure.Message != "用法："+agentUsage["list"] {
		t.Errorf("in zh-Hans: exit %d, %+v", code, failure)
	}
	if d, l := dials.Load(), launches.Load(); d != 0 || l != 0 {
		t.Errorf("usage errors dialed Liubai %d times and opened it %d times", d, l)
	}
}

func TestCLIOutputKeepsMarkdownLiteral(t *testing.T) {
	env, _, _ := cliTestEnv(t)
	cliTestServe(t, env, func(req agentRequest) agentResponse {
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: req.Args.ID, Title: "读书笔记", Tags: []string{"读书"}, Content: "> 引用 & <b>"}}
	})
	code, out := cliTestRun(t, env, "read", "abc")
	if code != 0 || !strings.Contains(out, `"content":"> 引用 & <b>"`) || strings.Contains(out, `\u003e`) ||
		strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Errorf("exit %d, output %q; want the markdown as it is, on one line", code, out)
	}
	// So is what the command says itself.
	for _, args := range [][]string{{"list", "--bogus"}, {"help"}} {
		_, out := cliTestRun(t, env, args...)
		if !strings.Contains(out, "[--tag <tag>]") || strings.Contains(out, `\u003c`) || strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
			t.Errorf("%q: output %q; want <tag> as it is, on one line", args, out)
		}
	}
}

func TestCLINormalizesContent(t *testing.T) {
	env, dials, _ := cliTestEnv(t)
	got := make(chan string, 1)
	cliTestServe(t, env, func(req agentRequest) agentResponse {
		got <- req.Args.Content
		return agentTestEcho(req)
	})
	env.Stdin, env.StdinTTY = strings.NewReader("\ufeffa\r\nb"), false
	if code, out := cliTestRun(t, env, "append", "abc"); code != 0 {
		t.Fatalf("exit %d, output %q", code, out)
	}
	if text := <-got; text != "a\nb" {
		t.Errorf("Liubai got %q from standard input, want %q", text, "a\nb")
	}
	dir := t.TempDir()
	file := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A file as Windows tools write it.
	env.StdinTTY = true
	if code, out := cliTestRun(t, env, "new", "--file", file("windows.md", []byte("\ufeff第一行\r\n第二行\r\n"))); code != 0 {
		t.Fatalf("exit %d, output %q", code, out)
	}
	if text := <-got; text != "第一行\n第二行\n" {
		t.Errorf("Liubai got %q from the file, want %q", text, "第一行\n第二行\n")
	}
	// Text that is not UTF-8, here UTF-16 with its byte order mark, or that is
	// longer than a document can be, never reaches Liubai; nor does a file
	// that cannot be read.
	dialed := dials.Load()
	invalid := AgentFailure{Code: "invalid", Message: "Document exceeds 8 MB or has invalid encoding"}
	for _, tc := range []struct {
		name  string
		args  []string
		stdin io.Reader
		code  string
	}{
		{"UTF-16", []string{"append", "abc", "--file", file("utf16.md", []byte{0xff, 0xfe, 'a', 0})}, nil, "invalid"},
		{"endless", []string{"append", "abc"}, cliTestEndless{}, "invalid"},
		{"missing", []string{"append", "abc", "--file", filepath.Join(dir, "missing.md")}, nil, "failed"},
	} {
		env.Stdin, env.StdinTTY = tc.stdin, tc.stdin == nil
		code, out := cliTestRun(t, env, tc.args...)
		failure := cliTestFailure(t, out)
		if code != 2 || failure.Code != tc.code || tc.code == "invalid" && failure != invalid {
			t.Errorf("%s: exit %d, %+v; want 2 and %s", tc.name, code, failure, tc.code)
		}
	}
	if n := dials.Load(); n != dialed {
		t.Errorf("text that cannot be used dialed Liubai %d times", n-dialed)
	}

	for _, tc := range []struct {
		name, in, want string
		ok             bool
	}{
		{"one mark goes", "\ufeff\ufeffa", "\ufeffa", true},
		{"a lone CR stays", "a\rb\r\n\r\n", "a\rb\n\n", true},
		{"a document's most", strings.Repeat("a", maxDocument), strings.Repeat("a", maxDocument), true},
		{"a byte more", strings.Repeat("a", maxDocument+1), "", false},
		// The limit is on the text Liubai keeps.
		{"longer with CRLF", "\ufeff" + strings.Repeat("a\r\n", maxDocument/2), strings.Repeat("a\n", maxDocument/2), true},
		{"not UTF-8", "a\xffb", "", false},
	} {
		got, err := normalizeAgentText([]byte(tc.in))
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("%s: normalizeAgentText gave %.40q, %v", tc.name, got, err)
		}
		if !tc.ok && (err == nil || agentFailure(err, "en").Code != "invalid") {
			t.Errorf("%s: normalizeAgentText gave %v, want invalid", tc.name, err)
		}
	}
}

func TestCLIPassesLongDocuments(t *testing.T) {
	env, _, _ := cliTestEnv(t)
	// More than 1 MiB of Chinese text, far past the 64 KiB a line of
	// bufio.Scanner may have.
	text := strings.Repeat("留白里写下的长文稿，", 40000)
	got := make(chan string, 1)
	cliTestServe(t, env, func(req agentRequest) agentResponse {
		got <- req.Args.Content
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: req.Args.ID, Tags: []string{}, Content: text}}
	})
	env.Stdin, env.StdinTTY = strings.NewReader(text), false
	code, out := cliTestRun(t, env, "append", "abc")
	if code != 0 {
		t.Fatalf("exit %d, output %.300q", code, out)
	}
	if content := <-got; content != text {
		t.Errorf("Liubai got %d bytes of text, want %d", len(content), len(text))
	}
	var doc AgentDocument
	if r := agentTestParse(t, out); code != 0 || !r.OK || json.Unmarshal(r.Result, &doc) != nil || doc.Content != text {
		t.Errorf("exit %d; the output carried %d bytes of text, want %d", code, len(doc.Content), len(text))
	}
}

func TestCLIStdinTerminalNeedsFile(t *testing.T) {
	env, dials, _ := cliTestEnv(t)
	requests := make(chan agentRequest, 1)
	cliTestServe(t, env, func(req agentRequest) agentResponse {
		requests <- req
		return agentTestEcho(req)
	})
	// A terminal is never read: the command would wait for typing that never
	// comes.
	env.Stdin, env.StdinTTY = cliTestUnread{t}, true
	code, out := cliTestRun(t, env, "append", "abc")
	want := AgentFailure{Code: "usage", Message: "Pass the text on standard input or with --file."}
	if failure := cliTestFailure(t, out); code != 1 || failure != want || dials.Load() != 0 {
		t.Errorf("append from a terminal: exit %d, %+v, %d dials; want 1, %+v and none", code, failure, dials.Load(), want)
	}
	// A new draft may have a title and no text.
	code, out = cliTestRun(t, env, "new", "--title", "x")
	if code != 0 {
		t.Fatalf("new with a title from a terminal: exit %d, output %q", code, out)
	}
	if req := <-requests; req.Args.Title != "x" || req.Args.Content != "" {
		t.Errorf("Liubai got %+v, want the title x and no text", req.Args)
	}
}

func TestCLIBlockedDoesNotLaunch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dials    []error // what each dial gives; the last one goes on
		code     string
		launches int32
	}{
		{"EACCES", []error{cliTestDialError(syscall.EACCES)}, "blocked", 0},
		{"EPERM", []error{cliTestDialError(syscall.EPERM)}, "blocked", 0},
		// Liubai is not running, and once it is the sandbox keeps the command
		// out.
		{"blocked once opened", []error{cliTestDialError(syscall.ENOENT), cliTestDialError(syscall.EPERM)}, "blocked", 1},
		// What the command cannot tell opens nothing either.
		{"anything else", []error{errors.New("anything else")}, "unavailable", 0},
	} {
		env, dials, launches := cliTestEnv(t)
		env.Launch = func() error {
			launches.Add(1)
			return nil
		}
		env.Dial = func(string) (net.Conn, error) {
			n := int(dials.Add(1))
			return nil, tc.dials[min(n, len(tc.dials))-1]
		}
		code, out := cliTestRun(t, env, "list")
		if failure := cliTestFailure(t, out); code != 2 || failure.Code != tc.code || launches.Load() != tc.launches {
			t.Errorf("%s: exit %d, %+v, %d launches; want 2, %s and %d", tc.name, code, failure, launches.Load(), tc.code, tc.launches)
		}
	}
	// The message says what to do, in the language of Liubai's interface.
	env, _, _ := cliTestEnv(t)
	env.Dial = func(string) (net.Conn, error) { return nil, cliTestDialError(syscall.EPERM) }
	for locale, message := range map[string]string{
		"en":      "The agent’s sandbox blocked the connection to Liubai. Run this command outside the sandbox.",
		"zh-Hans": "连接留白被 Agent 的沙箱拦下了，请在沙箱外运行这条命令",
	} {
		env.Locale = locale
		if _, out := cliTestRun(t, env, "list"); cliTestFailure(t, out) != (AgentFailure{Code: "blocked", Message: message}) {
			t.Errorf("in %s: output %q, want the message %q", locale, out, message)
		}
	}
}

func TestCLILaunchesWhenRefused(t *testing.T) {
	env, dials, launches := cliTestEnv(t)
	path := agentSocketPath(env.Root)
	// A Liubai that crashed left its socket behind, with nobody listening.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()
	if _, err := net.Dial("unix", path); classifyDial(err) != "absent" {
		t.Fatalf("dialing a socket left over gives %v, which is %q; want absent", err, classifyDial(err))
	}
	requests := make(chan agentRequest, 1)
	env.Launch = cliTestOpener(t, path, 300*time.Millisecond, launches, func(req agentRequest) agentResponse {
		requests <- req
		return agentTestEcho(req)
	})
	env.Wait = 5 * time.Second
	code, out := cliTestRun(t, env, "read", "abc")
	if code != 0 || out != `{"schemaVersion":1,"ok":true,"result":"read"}`+"\n" || launches.Load() != 1 {
		t.Fatalf("exit %d, output %q, %d launches; want 0, the answer and 1", code, out, launches.Load())
	}
	if req := <-requests; req.Args.ID != "abc" {
		t.Errorf("Liubai got %+v", req)
	}
	if n := dials.Load(); n < 2 {
		t.Errorf("%d dials; want another once Liubai was opened", n)
	}
}

func TestCLIWaitsForSocketAfterLaunch(t *testing.T) {
	// Liubai is starting: its process is there, its socket not yet. Opening it
	// again hands over to it at once, and the command waits for the socket.
	env, _, launches := cliTestEnv(t)
	env.Launch = cliTestOpener(t, agentSocketPath(env.Root), time.Second, launches, agentTestEcho)
	env.Wait = 5 * time.Second
	start := time.Now()
	code, out := cliTestRun(t, env, "tags")
	if code != 0 || out != `{"schemaVersion":1,"ok":true,"result":"tags"}`+"\n" || launches.Load() != 1 {
		t.Fatalf("exit %d, output %q, %d launches; want 0, the answer and 1", code, out, launches.Load())
	}
	if waited := time.Since(start); waited < time.Second {
		t.Errorf("answered after %v, before the socket opened", waited)
	}
}

func TestCLIGivesUpAfterWait(t *testing.T) {
	env, dials, launches := cliTestEnv(t)
	env.Launch = func() error {
		launches.Add(1)
		return nil
	}
	env.Wait = 500 * time.Millisecond
	start := time.Now()
	code, out := cliTestRun(t, env, "list")
	waited := time.Since(start)
	failure := cliTestFailure(t, out)
	if code != 2 || failure.Code != "unavailable" || !strings.HasPrefix(failure.Message, "Could not reach Liubai or open it.") || launches.Load() != 1 {
		t.Errorf("exit %d, %+v, %d launches; want 2, unavailable and 1", code, failure, launches.Load())
	}
	if waited < 500*time.Millisecond || waited > 5*time.Second {
		t.Errorf("gave up after %v, want about 500ms", waited)
	}
	// Every 200ms: at the start, then twice before the time is up, and once
	// when it is.
	if n := dials.Load(); n < 3 {
		t.Errorf("%d dials in 500ms", n)
	}

	// When Liubai cannot be opened at all, the command says so at once, and
	// why.
	env, dials, launches = cliTestEnv(t)
	env.Wait = 5 * time.Second
	start = time.Now()
	code, out = cliTestRun(t, env, "list")
	failure = cliTestFailure(t, out)
	if code != 2 || failure.Code != "unavailable" || !strings.Contains(failure.Message, "a test opens no Liubai") ||
		launches.Load() != 1 || dials.Load() != 1 || time.Since(start) > 2*time.Second {
		t.Errorf("exit %d, %+v, %d launches, %d dials after %v; want 2, unavailable at once", code, failure, launches.Load(), dials.Load(), time.Since(start))
	}
}

func TestCLIGivesUpWhenNoReplyComes(t *testing.T) {
	defer func(d time.Duration) { cliReplyTimeout = d }(cliReplyTimeout)
	cliReplyTimeout = 300 * time.Millisecond
	for _, tc := range []struct {
		name   string
		answer func(net.Conn)
	}{
		// Until the command hangs up, or long after it should have.
		{"no answer", func(c net.Conn) {
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, _ = c.Read(make([]byte, 1))
		}},
		{"hung up", func(net.Conn) {}},
		{"not JSON", func(c net.Conn) { _, _ = io.WriteString(c, "Liubai\n") }},
		{"half a line", func(c net.Conn) { _, _ = io.WriteString(c, `{"schemaVersion":1,"ok":tr`) }},
	} {
		env, _, launches := cliTestEnv(t)
		cliTestRaw(t, agentSocketPath(env.Root), tc.answer)
		code, out := cliTestRun(t, env, "write", "abc", "--revision", "1", "--file", os.DevNull)
		if code != 1 { // no text: the usage error comes first
			t.Fatalf("%s: exit %d, output %q", tc.name, code, out)
		}
		env.Stdin, env.StdinTTY = strings.NewReader("x"), false
		start := time.Now()
		code, out = cliTestRun(t, env, "write", "abc", "--revision", "1")
		if failure := cliTestFailure(t, out); code != 2 || failure.Code != "unavailable" || launches.Load() != 0 {
			t.Errorf("%s: exit %d, %+v, %d launches; want 2 and unavailable", tc.name, code, failure, launches.Load())
		}
		if waited := time.Since(start); waited > 3*time.Second {
			t.Errorf("%s: gave up after %v, want about %v", tc.name, waited, cliReplyTimeout)
		}
	}
}

func TestCLIExitCodeFollowsTheReply(t *testing.T) {
	env, _, _ := cliTestEnv(t)
	replies := map[string]agentResponse{
		"ok":    {SchemaVersion: agentProtocol, OK: true, Result: AgentReply{ID: "ok", Title: "周报", Revision: 2}},
		"usage": agentRefusal(messageError("bAgentUsage", map[string]any{"usage": "liubai help"}), "zh-Hans"),
		"busy":  agentRefusal(messageError("bAgentBusy", map[string]any{"title": "周报"}), "zh-Hans"),
		"newer": {SchemaVersion: 2, Error: &AgentFailure{Code: "version_mismatch", Message: "m"}},
	}
	cliTestServe(t, env, func(req agentRequest) agentResponse { return replies[req.Args.ID] })
	for id, want := range map[string]int{"ok": 0, "usage": 1, "busy": 2, "newer": 2} {
		line, err := agentLine(replies[id])
		if err != nil {
			t.Fatal(err)
		}
		// Printed as Liubai sent it, in Liubai's language.
		if code, out := cliTestRun(t, env, "read", id); code != want || out != string(line) {
			t.Errorf("%s: exit %d, output %q; want %d and %q", id, code, out, want, line)
		}
	}
}

func TestCLIHelpAndSkillNeedNoLiubai(t *testing.T) {
	env, dials, launches := cliTestEnv(t)
	var usage []string
	for _, command := range []string{"append", "backlinks", "delete", "list", "new", "read", "rename", "resolve", "search", "tag", "tags", "write"} {
		usage = append(usage, agentUsage[command])
	}
	var lines bytes.Buffer
	enc := json.NewEncoder(&lines)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(usage); err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":1,"ok":true,"result":{"usage":` + strings.TrimSuffix(lines.String(), "\n") + `,"guide":"liubai skill"}}` + "\n"
	for _, args := range [][]string{{"help"}, {}, {"-h"}, {"--help"}} {
		if code, out := cliTestRun(t, env, args...); code != 0 || out != want {
			t.Errorf("%q: exit %d, output %q; want 0 and %q", args, code, out, want)
		}
	}
	code, out := cliTestRun(t, env, "skill")
	if code != 0 || out != agentGuide || !strings.HasSuffix(out, "\n[liubai:skill] end of guide\n") {
		t.Errorf("skill: exit %d, output ending %q; want 0 and the guide", code, out[max(0, len(out)-80):])
	}
	if d, l := dials.Load(), launches.Load(); d != 0 || l != 0 {
		t.Errorf("help and skill dialed Liubai %d times and opened it %d times", d, l)
	}
}

func TestCLIGuideCoversEveryCommandAndCode(t *testing.T) {
	for command, usage := range agentUsage {
		if !strings.Contains(agentGuide, "`"+usage+"`") {
			t.Errorf("the guide does not give the usage of %s: %s", command, usage)
		}
	}
	for _, code := range []string{"usage", "not_found", "busy", "stale_revision", "disk_changed", "cannot_rename_file",
		"title_taken", "invalid", "unavailable", "blocked", "version_mismatch", "failed"} {
		if !strings.Contains(agentGuide, "`"+code+"`") {
			t.Errorf("the guide does not say what to do on %s", code)
		}
	}
	for _, words := range []string{"`--file`", "<<'EOF'", "`sandbox_permissions: \"require_escalated\"`", "`justification`",
		"`prefix_rule: [\"<command path>\"]`", "`UTF8_OUTPUT_PREFIX`", "codex-rs/shell-command/src/bash.rs", "--revision", "Settings › Agent"} {
		if !strings.Contains(agentGuide, words) {
			t.Errorf("the guide does not mention %s", words)
		}
	}
	if strings.Count(agentGuide, "[liubai:skill] end of guide") != 1 || !strings.HasSuffix(agentGuide, "\n\n[liubai:skill] end of guide\n") {
		t.Errorf("the guide does not end with its own last line")
	}
}

func TestAgentName(t *testing.T) {
	for _, tc := range []struct {
		vars map[string]string
		want string
	}{
		{map[string]string{"CLAUDECODE": "1"}, "Claude Code"},
		{map[string]string{"AI_AGENT": "claude-code_2-1_agent"}, "Claude Code"},
		{map[string]string{"CODEX_THREAD_ID": "t"}, "Codex"},
		{map[string]string{}, ""},
		{map[string]string{"AI_AGENT": "cursor"}, ""},
	} {
		if got := agentName(func(name string) string { return tc.vars[name] }); got != tc.want {
			t.Errorf("agentName(%v) = %q, want %q", tc.vars, got, tc.want)
		}
	}
}

func TestCLIClassifiesDialErrors(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{cliTestDialError(syscall.EACCES), "blocked"},
		{cliTestDialError(syscall.EPERM), "blocked"},
		{cliTestDialError(syscall.ENOENT), "absent"},
		{cliTestDialError(syscall.ECONNREFUSED), "absent"},
		{&net.OpError{Op: "dial", Net: "unix", Err: os.ErrDeadlineExceeded}, "other"},
		{errors.New("anything else"), "other"},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, []struct {
			err  error
			want string
		}{
			{cliTestDialError(10013), "blocked"}, // WSAEACCES
			{cliTestDialError(5), "blocked"},     // ERROR_ACCESS_DENIED
			{cliTestDialError(10061), "absent"},  // WSAECONNREFUSED
			{cliTestDialError(2), "absent"},      // ERROR_FILE_NOT_FOUND
			{cliTestDialError(3), "absent"},      // ERROR_PATH_NOT_FOUND
		}...)
	}
	for _, tc := range cases {
		if got := classifyDial(tc.err); got != tc.want {
			t.Errorf("classifyDial(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
	// What dialing gives: no socket is absent, and a socket the command may
	// not use is blocked.
	path := filepath.Join(agentTestShortDir(t), "agent.sock")
	if _, err := net.Dial("unix", path); classifyDial(err) != "absent" {
		t.Errorf("no socket: %v is %q, want absent", err, classifyDial(err))
	}
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return // no mode keeps the caller out
	}
	agentTestListen(t, path, agentTestEcho)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := net.Dial("unix", path); classifyDial(err) != "blocked" {
		t.Errorf("a socket kept from the caller: %v is %q, want blocked", err, classifyDial(err))
	}
}

func TestCLILocale(t *testing.T) {
	for _, preference := range []string{"zh-Hans", "en"} {
		root := t.TempDir()
		index := `{"version":1,"current":"","localePreference":"` + preference + `"}`
		if err := os.WriteFile(filepath.Join(root, "workspace.json"), []byte(index), 0600); err != nil {
			t.Fatal(err)
		}
		if got := cliLocale(root); got != preference {
			t.Errorf("Liubai set to %s: cliLocale = %q", preference, got)
		}
	}
	// Without a choice, the system's language decides: Chinese or English.
	for _, root := range []string{t.TempDir(), ""} {
		if got := cliLocale(root); got != "zh-Hans" && got != "en" {
			t.Errorf("cliLocale(%q) = %q, want zh-Hans or en", root, got)
		}
	}
	for tag, want := range map[string]string{
		"zh-Hans-CN": "zh-Hans", "zh-Hant-TW": "zh-Hans", "zh-CN": "zh-Hans", "zh": "zh-Hans",
		"en-US": "en", "en": "en", "fr-FR": "en", "ja": "en", "": "en",
	} {
		if got := cliLanguage(tag); got != want {
			t.Errorf("cliLanguage(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestCLIBinaryRunsWithoutTheApp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Liubai")
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("no go command to build Liubai with: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "liubai")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command(gobin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// Liubai's own folders, and the user's, are temporary ones.
	home, root := t.TempDir(), agentTestShortDir(t)
	env := append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+filepath.Join(home, "config"),
		"APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"),
		"LIUBAI_DATA_DIR="+root)
	command := func(ctx context.Context, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, bin, append([]string{"--cli"}, args...)...)
		cmd.Env = env
		return cmd
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := command(ctx, "help").Output()
	if r := agentTestParse(t, string(out)); err != nil || !r.OK || !strings.Contains(string(r.Result), agentUsage["read"]) {
		t.Fatalf("help: %v, output %q", err, out)
	}

	// Two commands at once, each waiting for Liubai to answer: no lock keeps
	// one of them out, as the single instance lock would.
	arrived := make(chan string, 2)
	release := make(chan struct{})
	var once sync.Once
	answer := func() { once.Do(func() { close(release) }) }
	defer answer()
	agentTestListen(t, agentSocketPath(root), func(req agentRequest) agentResponse {
		arrived <- req.Args.ID
		time.Sleep(time.Second)
		<-release
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: req.Args.ID, Title: "读书笔记", Tags: []string{}, Content: "> 引用 & <b>"}}
	})
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ids := []string{"a", "b"}
	cmds := make([]*exec.Cmd, len(ids))
	outs := make([]bytes.Buffer, len(ids))
	for i, id := range ids {
		cmds[i] = command(ctx, "read", id)
		cmds[i].Stdout = &outs[i]
		if err := cmds[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for range ids {
		select {
		case <-arrived:
		case <-time.After(20 * time.Second):
			t.Fatal("the two commands did not both reach Liubai")
		}
	}
	// While they wait, neither is an app of macOS's: the interface never
	// started.
	if runtime.GOOS == "darwin" {
		listed, err := exec.Command("lsappinfo", "list").Output()
		if err != nil || !bytes.Contains(listed, []byte("pid = ")) {
			t.Logf("lsappinfo gave nothing to look in: %v", err)
		} else {
			for _, cmd := range cmds {
				if regexp.MustCompile(`\bpid = ` + strconv.Itoa(cmd.Process.Pid) + `\b`).Match(listed) {
					t.Errorf("lsappinfo lists the liubai command (pid %d) as an app", cmd.Process.Pid)
				}
			}
		}
	}
	answer()
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("read %s: %v", ids[i], err)
			continue
		}
		var doc AgentDocument
		if r := agentTestParse(t, outs[i].String()); !r.OK || json.Unmarshal(r.Result, &doc) != nil || doc.ID != ids[i] || doc.Content != "> 引用 & <b>" {
			t.Errorf("read %s printed %q, want its own answer", ids[i], outs[i].String())
		}
	}
}

func TestCLIChecksUsageBeforeReadingText(t *testing.T) {
	env, dials, launches := cliTestEnv(t)
	env.Stdin = cliTestUnread{t}
	env.StdinTTY = false

	code, out := cliTestRun(t, env, "write", "abc", "--file", "/nonexistent/path/for/liubai-test.md")
	if failure := cliTestFailure(t, out); code != 1 || failure.Code != "usage" || !strings.Contains(failure.Message, "--revision") {
		t.Fatalf("write without revision: code %d, failure %+v", code, failure)
	}

	code, out = cliTestRun(t, env, "append")
	if failure := cliTestFailure(t, out); code != 1 || failure.Code != "usage" {
		t.Fatalf("append without id: code %d, failure %+v", code, failure)
	}
	if d, l := dials.Load(), launches.Load(); d != 0 || l != 0 {
		t.Fatalf("usage errors dialed %d times and launched %d times", d, l)
	}
}
