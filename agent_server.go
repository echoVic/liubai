package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"syscall"
	"time"
)

// agentMaxRequest is the longest request line Liubai reads, in bytes: four
// times the longest document, room for the escapes JSON adds to its text.
// Tests make it shorter.
var agentMaxRequest = 32 << 20

// agentReadTimeout is how long a client has to send its request. The answer
// has no limit, as a change that goes through the page may take a while.
var agentReadTimeout = 30 * time.Second

// agentSocketPath is the socket the liubai command reaches Liubai through:
// agent.sock in the data folder root. A socket's path has a limit, 103 bytes
// on macOS and 107 elsewhere; past it, the socket is in the temporary folder,
// under a name that comes from root.
func agentSocketPath(root string) string {
	path := filepath.Join(root, "agent.sock")
	limit := 107
	if runtime.GOOS == "darwin" {
		limit = 103
	}
	if len(path) <= limit {
		return path
	}
	return filepath.Join(os.TempDir(), "liubai-"+digest([]byte(root))[:16]+".sock")
}

// agentServer answers the liubai command on a socket only the user can reach.
type agentServer struct {
	ln          *net.UnixListener
	path        string
	file        os.FileInfo // the socket file as listening made it
	maxRequest  int
	readTimeout time.Duration
	closeOnce   sync.Once
	closeErr    error
}

// listenAgent serves requests at path, one line each way, until Close. handle
// answers a request, and reject a line that is none — too long (invalid) or
// not JSON (usage) — or a panic recovered from handle. A socket left at path
// by a Liubai that did not quit is replaced; anything else there stays, and is
// an error.
func listenAgent(path string, handle func(agentRequest) agentResponse, reject func(error) agentResponse) (*agentServer, error) {
	if err := clearAgentSocket(path); err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// Close removes the file itself, and only while it is still this one.
	ln.SetUnlinkOnClose(false)
	s := &agentServer{ln: ln, path: path, maxRequest: agentMaxRequest, readTimeout: agentReadTimeout}
	s.file, err = os.Lstat(path)
	if err == nil && runtime.GOOS != "windows" {
		// On Windows the socket has the access of the data folder, the user's own.
		err = os.Chmod(path, 0600)
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	go s.serve(handle, reject)
	return s, nil
}

// clearAgentSocket makes room at path for a socket. A socket nobody answers on
// is left over from a Liubai that did not quit, and is removed. A socket that
// answers belongs to a Liubai that runs, and what is not a socket is not
// Liubai's to remove: both are errors.
//
// A plain file is never taken for a socket: on Linux a connection to one is
// refused as to a socket left over, but its mode is no os.ModeSocket. On
// Windows, Go gives os.ModeSocket to a socket's file, a reparse point tagged
// IO_REPARSE_TAG_AF_UNIX, and to nothing else, so the rule holds there too.
func clearAgentSocket(path string) error {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("another Liubai is listening on %s", path)
	}
	info, statErr := os.Lstat(path)
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		return nil
	case statErr != nil:
		return statErr
	case info.Mode().Type() != os.ModeSocket:
		return fmt.Errorf("%s is in the way of Liubai's socket", path)
	case !agentRefused(err):
		return err
	}
	return os.Remove(path)
}

// agentRefused reports whether a connection failed because nobody listens on
// the socket. Windows reports that as WSAECONNREFUSED (10061), which its
// syscall.ECONNREFUSED is not.
func agentRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061))
}

// serve answers each connection in a goroutine of its own, until Close.
func (s *agentServer) serve(handle func(agentRequest) agentResponse, reject func(error) agentResponse) {
	var wait time.Duration
	for {
		conn, err := s.ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Out of files, say: wait a little and try again, as net/http does.
			wait = min(max(2*wait, 5*time.Millisecond), time.Second)
			time.Sleep(wait)
			continue
		}
		wait = 0
		go s.answer(conn, handle, reject)
	}
}

// answer reads a request from conn and writes one line back: handle's answer,
// or reject's to a line too long, not JSON, or a recovered panic in handle. A
// client that sends no line in time, or none at all, gets no answer.
func (s *agentServer) answer(conn net.Conn, handle func(agentRequest) agentResponse, reject func(error) agentResponse) {
	defer conn.Close()
	// Only the request has a time limit: the answer may wait for the page.
	_ = conn.SetReadDeadline(time.Now().Add(s.readTimeout))
	line, err := readAgentLine(conn, s.maxRequest)
	var resp agentResponse
	switch {
	case errors.Is(err, errAgentTooLong):
		resp = reject(messageError("bInvalidDocument", nil))
	case err != nil:
		return
	default:
		var req agentRequest
		if json.Unmarshal(line, &req) != nil {
			resp = reject(messageError("bAgentUsage", map[string]any{"usage": "liubai help"}))
		} else {
			resp = agentAnswer(req, handle, reject)
		}
	}
	b, err := agentLine(resp)
	if err != nil {
		b, _ = agentLine(reject(err))
	}
	_, _ = conn.Write(b)
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
}

// agentAnswer is handle's answer to req. A panic in handle, a bug the request
// reached, is logged and answered with reject's failure rather than ending
// Liubai, as MyGo does with a bound call's and the -web server with a
// request's. Like theirs, this trusts handle to unlock with defer what it
// locks.
func agentAnswer(req agentRequest, handle func(agentRequest) agentResponse, reject func(error) agentResponse) (resp agentResponse) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("agent request %q: panic: %v\n%s", req.Command, r, debug.Stack())
			resp = reject(fmt.Errorf("panic: %v", r))
		}
	}()
	return handle(req)
}

// errAgentTooLong is a request line longer than the server reads.
var errAgentTooLong = errors.New("the request is too long")

// readAgentLine reads a line from r, its newline included; a client that stops
// sending may leave the newline out. A line longer than limit bytes is read to
// its end all the same, so that the client is done sending and reads the
// answer, and gives errAgentTooLong.
func readAgentLine(r io.Reader, limit int) ([]byte, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	n := 0
	for {
		chunk, err := br.ReadSlice('\n')
		n += len(chunk)
		if n <= limit {
			line = append(line, chunk...)
		} else {
			line = nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if n > limit {
			return nil, errAgentTooLong
		}
		if err == io.EOF && n > 0 {
			err = nil
		}
		return line, err
	}
}

// agentLine is resp as one line of JSON. Markdown keeps its <, > and &, which
// the liubai command prints as they are.
func agentLine(resp agentResponse) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(resp)
	return b.Bytes(), err
}

// Close stops taking connections; one being answered still gets its answer. It
// removes the socket file while that is the one listenAgent made: a Liubai
// started since may have put its own there. Closing again does nothing.
func (s *agentServer) Close() error {
	s.closeOnce.Do(func() {
		// Before the listener closes: while it holds the file, no other file
		// can have the same identity.
		if info, err := os.Lstat(s.path); err == nil && os.SameFile(info, s.file) {
			if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				s.closeErr = err
			}
		}
		s.closeErr = errors.Join(s.closeErr, s.ln.Close())
	})
	return s.closeErr
}

// AgentEnabled reports whether the user lets agents use Liubai: the liubai
// command is installed, and Liubai opens the socket it reaches Liubai through.
func (w *Workspace) AgentEnabled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.agentEnabled
}

// SetAgentEnabled lets agents use Liubai or turns them away, from now on and
// at later launches. A choice that cannot be saved is not taken.
func (w *Workspace) SetAgentEnabled(on bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	old := w.agentEnabled
	w.agentEnabled = on
	if err := w.saveIndex(); err != nil {
		w.agentEnabled = old
		return err
	}
	return nil
}
