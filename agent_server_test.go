package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// agentTestShortDir is a folder of the test's own, removed after it. A socket
// path has a short limit (see agentSocketPath), which the path of t.TempDir()
// goes past on macOS.
func agentTestShortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "lb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// agentTestSocket is a path for the test's socket.
func agentTestSocket(t *testing.T) string {
	return filepath.Join(agentTestShortDir(t), "agent.sock")
}

// agentTestEcho answers a request with its command.
func agentTestEcho(req agentRequest) agentResponse {
	return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: req.Command}
}

// agentTestReject refuses in English, as Liubai refuses in the language of its
// interface.
func agentTestReject(err error) agentResponse { return agentRefusal(err, "en") }

// agentTestListen serves handle at path until the test ends.
func agentTestListen(t *testing.T, path string, handle func(agentRequest) agentResponse) *agentServer {
	t.Helper()
	s, err := listenAgent(path, handle, agentTestReject)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// agentTestCall sends line to the socket at path and returns all that comes
// back until the server closes the connection. A line without its newline is
// the last: the client stops sending after it.
func agentTestCall(t *testing.T, path, line string) string {
	t.Helper()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(conn, line); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(line, "\n") {
		if err := conn.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	var reply bytes.Buffer
	if _, err := io.Copy(&reply, conn); err != nil {
		t.Fatalf("after %d bytes (%.200q): %v", reply.Len(), reply.String(), err)
	}
	return reply.String()
}

// agentTestReply is a reply as the liubai command reads it.
type agentTestReply struct {
	SchemaVersion int             `json:"schemaVersion"`
	OK            bool            `json:"ok"`
	Result        json.RawMessage `json:"result"`
	Error         *AgentFailure   `json:"error"`
}

// agentTestParse reads reply, which must be one line of JSON.
func agentTestParse(t *testing.T, reply string) agentTestReply {
	t.Helper()
	if strings.Count(reply, "\n") != 1 || !strings.HasSuffix(reply, "\n") {
		t.Fatalf("reply %.200q is not one line", reply)
	}
	var r agentTestReply
	if err := json.Unmarshal([]byte(reply), &r); err != nil {
		t.Fatalf("reply %.200q: %v", reply, err)
	}
	return r
}

// agentTestSocketLimit is the longest path a socket can have here, in bytes.
func agentTestSocketLimit() int {
	if runtime.GOOS == "darwin" {
		return 103
	}
	return 107
}

// agentTestDesktop is an app whose page is ready, with agents let in, and
// with the interface in Chinese. Its data folder is short enough to hold the
// socket.
func agentTestDesktop(t *testing.T) *Desktop {
	t.Helper()
	w, err := openWorkspace(agentTestShortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "zh-Hans"
	if err := w.SetAgentEnabled(true); err != nil {
		t.Fatal(err)
	}
	d := &Desktop{w: w, native: newDesktopIntegration(w)}
	d.pageReady.Store(true)
	t.Cleanup(func() {
		d.stopAgent()
		d.native.cancel()
	})
	return d
}

func TestAgentServerRoundTrip(t *testing.T) {
	path := agentTestSocket(t)
	requests := make(chan agentRequest, 2)
	agentTestListen(t, path, func(req agentRequest) agentResponse {
		requests <- req
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: "> " + req.Command + " & <b>"}
	})
	reply := agentTestCall(t, path, `{"v":1,"command":"list","agent":"Codex","args":{"tag":"读书"}}`+"\n")
	r := agentTestParse(t, reply)
	var result string
	if !r.OK || r.SchemaVersion != agentProtocol || r.Error != nil || json.Unmarshal(r.Result, &result) != nil || result != "> list & <b>" {
		t.Fatalf("reply = %q", reply)
	}
	// Markdown goes back as it is: no escapes for <, > and &.
	if !strings.Contains(reply, `"> list & <b>"`) {
		t.Errorf("reply %q escapes the markdown", reply)
	}
	if req := <-requests; req.V != 1 || req.Command != "list" || req.Agent != "Codex" || req.Args.Tag != "读书" {
		t.Errorf("the handler got %+v", req)
	}
	// A client that stops sending after its request needs no newline.
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"tags"}`)); !r.OK || string(r.Result) != `"> tags & <b>"` {
		t.Errorf("a request without its newline: %+v", r)
	}
}

func TestAgentServerReplacesStaleSocket(t *testing.T) {
	path := agentTestSocket(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	// A Liubai that crashed leaves its socket behind, with nobody listening.
	ln.SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("a closed socket leaves no file behind here: %v", err)
		}
		t.Fatal(err)
	}
	agentTestListen(t, path, agentTestEcho)
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
		t.Errorf("the new server answers %+v", r)
	}
}

func TestAgentServerRefusesWhenAnotherIsListening(t *testing.T) {
	path := agentTestSocket(t)
	agentTestListen(t, path, agentTestEcho)
	if s, err := listenAgent(path, agentTestEcho, agentTestReject); err == nil {
		_ = s.Close()
		t.Fatal("a second server took the socket of a live one")
	}
	// The first one goes on answering.
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
		t.Errorf("the first server answers %+v", r)
	}
	// Only a refusal says that nobody listens: a socket that keeps the caller
	// out is not taken for one left over either.
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return // no mode keeps the caller out
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if s, err := listenAgent(path, agentTestEcho, agentTestReject); err == nil {
		_ = s.Close()
		t.Error("a second server took the socket of a live one it could not reach")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
		t.Errorf("the first server answers %+v", r)
	}
}

func TestAgentServerLeavesOtherFilesAlone(t *testing.T) {
	// Only a socket that nobody answers on is a socket left over. A connection
	// is refused to more than that, so the refusal alone does not tell: on
	// Linux to a plain file too, and to a link to a socket left over.
	for _, tc := range []struct {
		name  string
		make  func(path string) error
		check func(path string) bool
	}{
		{"a file", func(path string) error { return os.WriteFile(path, []byte("notes"), 0600) }, func(path string) bool {
			b, err := os.ReadFile(path)
			return err == nil && string(b) == "notes"
		}},
		{"a folder", func(path string) error { return os.Mkdir(path, 0700) }, func(path string) bool {
			info, err := os.Lstat(path)
			return err == nil && info.IsDir()
		}},
	} {
		path := agentTestSocket(t)
		if err := tc.make(path); err != nil {
			t.Fatal(err)
		}
		if s, err := listenAgent(path, agentTestEcho, agentTestReject); err == nil {
			_ = s.Close()
			t.Errorf("%s at the socket's path: listenAgent took its place", tc.name)
		}
		if !tc.check(path) {
			t.Errorf("%s at the socket's path did not stay as it was", tc.name)
		}
	}
	path := agentTestSocket(t)
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path + ".old", Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	_ = old.Close()
	if err := os.Symlink(path+".old", path); err != nil {
		t.Logf("no link to try: %v", err) // Windows may not let the user make one
		return
	}
	if s, err := listenAgent(path, agentTestEcho, agentTestReject); err == nil {
		_ = s.Close()
		t.Error("a link to a socket left over: listenAgent took its place")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Type() != os.ModeSymlink {
		t.Errorf("a link to a socket left over did not stay as it was: %v", err)
	}
}

func TestAgentServerSocketIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows the socket has the access of the data folder")
	}
	path := agentTestSocket(t)
	agentTestListen(t, path, agentTestEcho)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0600 {
		t.Errorf("socket mode = %v, want a socket only its owner can use", info.Mode())
	}
}

func TestAgentServerRejectsOversizedRequest(t *testing.T) {
	defer func(n int) { agentMaxRequest = n }(agentMaxRequest)
	agentMaxRequest = 64
	path := agentTestSocket(t)
	handled := make(chan agentRequest, 8)
	agentTestListen(t, path, func(req agentRequest) agentResponse {
		handled <- req
		return agentTestEcho(req)
	})
	// request is a request line of n bytes, its newline included.
	request := func(n int) string {
		head, tail := `{"v":1,"command":"list","agent":"`, "\"}\n"
		return head + strings.Repeat("a", n-len(head)-len(tail)) + tail
	}
	if r := agentTestParse(t, agentTestCall(t, path, request(64))); !r.OK {
		t.Errorf("a request of 64 bytes: %+v", r)
	}
	if len(handled) != 1 {
		t.Fatalf("the handler took %d requests of 64 bytes, want 1", len(handled))
	}
	<-handled
	want := AgentFailure{Code: "invalid", Message: "Document exceeds 8 MB or has invalid encoding"}
	for _, line := range []string{
		request(65),
		// Read to its end, so that the client is done sending and reads the answer.
		request(1 << 20),
		strings.Repeat("a", 100),
	} {
		r := agentTestParse(t, agentTestCall(t, path, line))
		if r.OK || r.Error == nil || *r.Error != want {
			t.Errorf("a request of %d bytes: %+v, want %+v", len(line), r, want)
		}
	}
	if len(handled) != 0 {
		t.Errorf("the handler took %d requests that are too long", len(handled))
	}
}

func TestAgentServerRejectsUnparsableRequest(t *testing.T) {
	path := agentTestSocket(t)
	handled := make(chan agentRequest, 8)
	agentTestListen(t, path, func(req agentRequest) agentResponse {
		handled <- req
		return agentTestEcho(req)
	})
	want := AgentFailure{Code: "usage", Message: "Usage: liubai help"}
	// A request is one line: the second half of one on two lines is not read.
	for _, line := range []string{"list\n", "\n", `{"v":1,"command":` + "\n" + `"list"}` + "\n", `{"v":"1"}` + "\n", "[1]\n"} {
		r := agentTestParse(t, agentTestCall(t, path, line))
		if r.OK || r.Error == nil || *r.Error != want {
			t.Errorf("%q: %+v, want %+v", line, r, want)
		}
	}
	if len(handled) != 0 {
		t.Errorf("the handler took %d lines that are not requests", len(handled))
	}
}

func TestAgentServerAcceptsLargeRequest(t *testing.T) {
	path := agentTestSocket(t)
	// More than 1 MiB of Chinese text, far past the 64 KiB a line of
	// bufio.Scanner may have.
	text := strings.Repeat("留白里写下的长文稿，", 40000)
	got := make(chan string, 1)
	agentTestListen(t, path, func(req agentRequest) agentResponse {
		got <- req.Args.Content
		return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: AgentDocument{ID: req.Args.ID, Content: text}}
	})
	b, err := json.Marshal(agentRequest{V: agentProtocol, Command: "append", Args: AgentArgs{ID: "abc", Content: text}})
	if err != nil {
		t.Fatal(err)
	}
	reply := agentTestCall(t, path, string(b)+"\n")
	if content := <-got; content != text {
		t.Errorf("the handler got %d bytes of text, want %d", len(content), len(text))
	}
	var doc AgentDocument
	if r := agentTestParse(t, reply); !r.OK || json.Unmarshal(r.Result, &doc) != nil || doc.ID != "abc" || doc.Content != text {
		t.Errorf("the reply carried %d bytes of text, want %d", len(doc.Content), len(text))
	}
}

// agentTestLog is a log the server's goroutines write while the test reads it.
type agentTestLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *agentTestLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *agentTestLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestAgentServerSurvivesAPanickingHandler(t *testing.T) {
	logged := &agentTestLog{}
	defer log.SetOutput(log.Writer())
	log.SetOutput(logged)
	path := agentTestSocket(t)
	agentTestListen(t, path, func(req agentRequest) agentResponse {
		if req.Command == "read" {
			panic("a bug the request reached")
		}
		return agentTestEcho(req)
	})
	want := AgentFailure{Code: "failed", Message: "panic: a bug the request reached"}
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"read"}`+"\n")); r.OK || r.Error == nil || *r.Error != want {
		t.Errorf("a request whose handler panics: %+v, want %+v", r, want)
	}
	// The log says what went wrong, and where.
	if got := logged.String(); !strings.Contains(got, `"read": panic: a bug the request reached`) || !strings.Contains(got, "TestAgentServerSurvivesAPanickingHandler") {
		t.Errorf("the log of the panic = %q, want its value and its stack", got)
	}
	// The same server goes on answering.
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
		t.Errorf("the next request: %+v", r)
	}
}

func TestAgentServerTimesOutOnlyTheRequest(t *testing.T) {
	defer func(d time.Duration) { agentReadTimeout = d }(agentReadTimeout)
	agentReadTimeout = 200 * time.Millisecond
	path := agentTestSocket(t)
	agentTestListen(t, path, func(req agentRequest) agentResponse {
		// Longer than the client has to send: a change that waits for the page.
		time.Sleep(600 * time.Millisecond)
		return agentTestEcho(req)
	})
	// A client that sends nothing is let go.
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if b, err := io.ReadAll(conn); err != nil || len(b) != 0 {
		t.Errorf("a client that sent nothing got %q, %v; want the connection closed", b, err)
	}
	// An answer that takes longer still goes back.
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
		t.Errorf("a slow answer: %+v", r)
	}
}

func TestAgentServerCloseRemovesOnlyItsOwnSocket(t *testing.T) {
	path := agentTestSocket(t)
	s, err := listenAgent(path, agentTestEcho, agentTestReject)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Close left the socket: %v", err)
	}
	if conn, err := net.Dial("unix", path); err == nil {
		conn.Close()
		t.Error("a closed server took a connection")
	}
	if err := s.Close(); err != nil {
		t.Errorf("closing again = %v", err)
	}
	// A socket put at the path since is another server's.
	s, err = listenAgent(path, agentTestEcho, agentTestReject)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	agentTestListen(t, path, agentTestEcho)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
		t.Errorf("closing the first server took the second one's socket: %+v", r)
	}
}

func TestAgentSocketPathFallsBackWhenLong(t *testing.T) {
	limit := agentTestSocketLimit()
	// rootOf is a data folder of n bytes, its last name made of fill.
	rootOf := func(n int, fill string) string {
		base := filepath.Join(os.TempDir(), "Liubai") + string(filepath.Separator)
		return base + strings.Repeat(fill, n-len(base))
	}
	sock := string(filepath.Separator) + "agent.sock"
	// agent.sock stays in the data folder up to the limit.
	for _, root := range []string{filepath.Join(os.TempDir(), "Liubai"), rootOf(limit-len(sock), "a")} {
		if got := agentSocketPath(root); got != root+sock {
			t.Errorf("agentSocketPath(%q) = %q, want %q", root, got, root+sock)
		}
	}
	for _, root := range []string{rootOf(limit-len(sock)+1, "a"), rootOf(200, "a")} {
		got := agentSocketPath(root)
		if want := filepath.Join(os.TempDir(), "liubai-"+digest([]byte(root))[:16]+".sock"); got != want {
			t.Errorf("agentSocketPath of %d bytes = %q, want %q", len(root), got, want)
		}
		if len(got) > limit {
			t.Errorf("agentSocketPath of %d bytes = %q, %d bytes, past the limit of %d", len(root), got, len(got), limit)
		}
		if again := agentSocketPath(root); again != got {
			t.Errorf("agentSocketPath of %d bytes gave %q, then %q", len(root), got, again)
		}
	}
	if a, b := agentSocketPath(rootOf(200, "a")), agentSocketPath(rootOf(200, "b")); a == b {
		t.Errorf("two data folders share the socket %q", a)
	}
}

func TestAgentSocketPathListensAtTheLimit(t *testing.T) {
	limit := agentTestSocketLimit()
	// A data folder whose agent.sock is as long as a socket path may be.
	dir := agentTestShortDir(t)
	n := limit - len(filepath.Join(dir, "d", "agent.sock")) + 1
	if n < 1 {
		t.Skipf("the temporary folder %q leaves no room", dir)
	}
	root := filepath.Join(dir, strings.Repeat("d", n))
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{root, root + "d"} {
		path := agentSocketPath(root)
		agentTestListen(t, path, agentTestEcho)
		if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"list"}`+"\n")); !r.OK {
			t.Errorf("the socket at %q answers %+v", path, r)
		}
	}
}

func TestAgentEnabledPersists(t *testing.T) {
	root := t.TempDir()
	reopen := func() *Workspace {
		t.Helper()
		w, err := openWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := reopen()
	if w.AgentEnabled() {
		t.Fatal("agents are let in before the user said so")
	}
	if err := w.SetAgentEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !w.AgentEnabled() || !reopen().AgentEnabled() {
		t.Fatal("letting agents in did not last")
	}
	if err := w.SetAgentEnabled(false); err != nil {
		t.Fatal(err)
	}
	if w.AgentEnabled() || reopen().AgentEnabled() {
		t.Fatal("turning agents away did not last")
	}
	// The index a newer Liubai wrote keeps the choice too.
	if err := os.WriteFile(filepath.Join(root, "workspace.json"), []byte(`{"version":2,"agent":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !reopen().AgentEnabled() {
		t.Error("the choice in a newer index was lost")
	}
	// A choice that cannot be saved is not taken.
	w = agentTestWorkspace(t)
	index := filepath.Join(w.root, "workspace.json")
	if err := os.RemoveAll(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(index, 0700); err != nil {
		t.Fatal(err)
	}
	if err := w.SetAgentEnabled(true); err == nil {
		t.Fatal("the choice was saved in place of a folder")
	}
	if w.AgentEnabled() {
		t.Error("a choice that could not be saved was taken")
	}
}

func TestAgentServerOpensWithTheDesktop(t *testing.T) {
	d := agentTestDesktop(t)
	path := agentSocketPath(d.w.root)
	open := func() bool {
		info, err := os.Lstat(path)
		return err == nil && info.Mode().Type() == os.ModeSocket
	}
	// The -web server has no integration, and the app opens no socket before
	// the page is ready or before the user lets agents in.
	native := d.native
	d.native = nil
	d.startAgent()
	d.native = native
	if open() {
		t.Fatal("the -web server opened the socket")
	}
	d.pageReady.Store(false)
	d.startAgent()
	d.pageReady.Store(true)
	if open() {
		t.Fatal("the socket opened before the page was ready")
	}
	if err := d.w.SetAgentEnabled(false); err != nil {
		t.Fatal(err)
	}
	d.startAgent()
	if open() {
		t.Fatal("the socket opened with agents turned away")
	}
	if err := d.w.SetAgentEnabled(true); err != nil {
		t.Fatal(err)
	}
	d.startAgent()
	if !open() || d.agentError() != nil {
		t.Fatalf("the socket did not open: %v", d.agentError())
	}
	// Starting again keeps the socket that is open.
	server := d.agent
	d.startAgent()
	if d.agent != server || d.agentError() != nil {
		t.Errorf("starting again: server %p, error %v; want %p and none", d.agent, d.agentError(), server)
	}
	// The desktop answers, and what the server refuses is in the language of
	// the interface.
	doc := agentTestDoc(t, d.w, "读书笔记", "# 读书笔记\n\n第一章")
	var got AgentDocument
	if r := agentTestParse(t, agentTestCall(t, path, `{"v":1,"command":"read","args":{"id":"`+doc.ID+`"}}`+"\n")); !r.OK || json.Unmarshal(r.Result, &got) != nil || got.Content != doc.Content {
		t.Errorf("read: %+v", r)
	}
	if r := agentTestParse(t, agentTestCall(t, path, "read\n")); r.Error == nil || *r.Error != (AgentFailure{Code: "usage", Message: "用法：liubai help"}) {
		t.Errorf("a line that is no request: %+v", r)
	}
	// Stopping closes it, and may be done again.
	d.stopAgent()
	d.stopAgent()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is still there: %v", err)
	}
	// Why it could not open is kept for the settings page, until it opens or
	// stops.
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	d.startAgent()
	if d.agentError() == nil || d.agent != nil {
		t.Errorf("a file in the way: error %v, server %p", d.agentError(), d.agent)
	}
	d.stopAgent()
	if d.agentError() != nil {
		t.Errorf("stopping kept the error %v", d.agentError())
	}
	d.startAgent() // fails again
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d.startAgent()
	if !open() || d.agentError() != nil {
		t.Errorf("trying again once the file is gone: open %v, error %v", open(), d.agentError())
	}
}

func TestAgentServerStartsAndStopsFromManyGoroutines(t *testing.T) {
	d := agentTestDesktop(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				d.startAgent()
				if err := d.agentError(); err != nil {
					t.Error(err)
				}
				d.stopAgent()
			}
		}()
	}
	wg.Wait()
	d.startAgent()
	if r := agentTestParse(t, agentTestCall(t, agentSocketPath(d.w.root), `{"v":1,"command":"tags"}`+"\n")); !r.OK {
		t.Errorf("tags: %+v", r)
	}
}
