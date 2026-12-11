//go:build windows

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	probeCallTimeout = 3 * time.Second
	probeMaxFails    = 3
)

type probeConnTrace struct {
	id        int64
	accepted  time.Time
	readN     int
	readErr   error
	writeN    int
	writeErr  error
	closeDone bool
	closeErr  error
}

type probeRawServer struct {
	ln          *net.UnixListener
	acceptCount atomic.Int64
	mu          sync.Mutex
	traces      []*probeConnTrace
	wg          sync.WaitGroup
}

func startProbeRawServer(t *testing.T, path string, closeWrite bool) (*probeRawServer, error) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	srv := &probeRawServer{ln: ln}
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		reply := []byte(`{"schemaVersion":1,"ok":true,"result":"list"}` + "\n")
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			id := srv.acceptCount.Add(1)
			tr := &probeConnTrace{id: id, accepted: time.Now()}
			srv.mu.Lock()
			srv.traces = append(srv.traces, tr)
			srv.mu.Unlock()
			srv.wg.Add(1)
			go func(c net.Conn, tr *probeConnTrace) {
				defer srv.wg.Done()
				_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
				line, rerr := readAgentLine(c, agentMaxRequest)
				var wn int
				var werr error
				if rerr == nil {
					wn, werr = c.Write(reply)
					if closeWrite {
						if uc, ok := c.(*net.UnixConn); ok {
							_ = uc.CloseWrite()
						}
					}
				}
				cerr := c.Close()
				srv.mu.Lock()
				tr.readN = len(line)
				tr.readErr = rerr
				tr.writeN = wn
				tr.writeErr = werr
				tr.closeDone = true
				tr.closeErr = cerr
				srv.mu.Unlock()
			}(conn, tr)
		}
	}()
	return srv, nil
}

func (s *probeRawServer) close(path string) {
	if s == nil {
		return
	}
	_ = s.ln.Close()
	s.wg.Wait()
	_ = os.Remove(path)
}

func (s *probeRawServer) lastTraceWait(wait time.Duration) (probeConnTrace, bool) {
	deadline := time.Now().Add(wait)
	for {
		s.mu.Lock()
		n := len(s.traces)
		var snap probeConnTrace
		if n > 0 {
			snap = *s.traces[n-1]
		}
		s.mu.Unlock()
		if n == 0 {
			return probeConnTrace{}, false
		}
		if snap.closeDone || !time.Now().Before(deadline) {
			return snap, true
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func probeDialAndReadAll(path, reqLine string, timeout time.Duration) (string, time.Duration, error) {
	start := time.Now()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return "", time.Since(start), err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, reqLine); err != nil {
		return "", time.Since(start), err
	}
	var buf bytes.Buffer
	_, err = io.Copy(&buf, conn)
	return buf.String(), time.Since(start), err
}

func probeDialAndReadLine(path, reqLine string, timeout time.Duration) (string, time.Duration, error) {
	start := time.Now()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return "", time.Since(start), err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, reqLine); err != nil {
		return "", time.Since(start), err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	return string(line), time.Since(start), err
}

func TestAgentWindowsSocketProbe(t *testing.T) {
	const reqLine = `{"v":1,"command":"list"}` + "\n"

	runRaw := func(t *testing.T, name string, closeWrite bool) {
		t.Helper()
		path := agentTestSocket(t)
		srv, err := startProbeRawServer(t, path, closeWrite)
		if err != nil {
			t.Logf("%s: listen failed: %v", name, err)
			return
		}
		defer srv.close(path)

		const total = 200
		var done, ok, fail int
		for i := 0; i < total; i++ {
			done++
			got, elapsed, err := probeDialAndReadAll(path, reqLine, probeCallTimeout)
			if err != nil {
				fail++
				tr, hasTr := srv.lastTraceWait(200 * time.Millisecond)
				t.Logf("%s fail iter=%d elapsed=%v bytes=%d prefix=%.200q err=%v accepted=%d hasTrace=%v trace=%+v",
					name, i, elapsed, len(got), got, err, srv.acceptCount.Load(), hasTr, tr)
				if fail >= probeMaxFails {
					break
				}
				continue
			}
			ok++
		}
		t.Logf("%s: done=%d ok=%d fail=%d accepted=%d", name, done, ok, fail, srv.acceptCount.Load())
	}

	t.Run("raw_readall_close", func(t *testing.T) {
		runRaw(t, "raw_readall_close", false)
	})

	t.Run("listenAgent_readall", func(t *testing.T) {
		path := agentTestSocket(t)
		var entered, exited atomic.Int64
		srv, err := listenAgent(path, func(req agentRequest) agentResponse {
			entered.Add(1)
			defer exited.Add(1)
			return agentTestEcho(req)
		}, agentTestReject)
		if err != nil {
			t.Logf("listenAgent_readall: listen failed: %v", err)
			return
		}
		defer func() { _ = srv.Close() }()

		const total = 200
		var done, ok, fail int
		for i := 0; i < total; i++ {
			done++
			got, elapsed, err := probeDialAndReadAll(path, reqLine, probeCallTimeout)
			if err != nil {
				fail++
				t.Logf("listenAgent_readall fail iter=%d elapsed=%v bytes=%d prefix=%.200q err=%v entered=%d exited=%d",
					i, elapsed, len(got), got, err, entered.Load(), exited.Load())
				if fail >= probeMaxFails {
					break
				}
				continue
			}
			ok++
		}
		t.Logf("listenAgent_readall: done=%d ok=%d fail=%d entered=%d exited=%d",
			done, ok, fail, entered.Load(), exited.Load())
	})

	t.Run("listenAgent_cliAsk", func(t *testing.T) {
		path := agentTestSocket(t)
		var entered, exited atomic.Int64
		srv, err := listenAgent(path, func(req agentRequest) agentResponse {
			entered.Add(1)
			defer exited.Add(1)
			return agentTestEcho(req)
		}, agentTestReject)
		if err != nil {
			t.Logf("listenAgent_cliAsk: listen failed: %v", err)
			return
		}
		defer func() { _ = srv.Close() }()

		const total = 200
		var done, ok, fail int
		for i := 0; i < total; i++ {
			done++
			got, elapsed, err := probeDialAndReadLine(path, reqLine, probeCallTimeout)
			if err != nil {
				fail++
				t.Logf("listenAgent_cliAsk fail iter=%d elapsed=%v bytes=%d prefix=%.200q err=%v entered=%d exited=%d",
					i, elapsed, len(got), got, err, entered.Load(), exited.Load())
				if fail >= probeMaxFails {
					break
				}
				continue
			}
			ok++
		}
		t.Logf("listenAgent_cliAsk: done=%d ok=%d fail=%d entered=%d exited=%d",
			done, ok, fail, entered.Load(), exited.Load())
	})

	t.Run("raw_readall_closewrite", func(t *testing.T) {
		runRaw(t, "raw_readall_closewrite", true)
	})

	t.Run("fresh_listener", func(t *testing.T) {
		base := agentTestShortDir(t)
		runBatch := func(mode string, readLine bool) {
			var entered, exited atomic.Int64
			const total = 100
			var done, ok, fail int
			for i := 0; i < total; i++ {
				done++
				path := filepath.Join(base, fmt.Sprintf("%s_%d.sock", mode, i))
				srv, err := listenAgent(path, func(req agentRequest) agentResponse {
					entered.Add(1)
					defer exited.Add(1)
					return agentTestEcho(req)
				}, agentTestReject)
				if err != nil {
					fail++
					t.Logf("fresh_listener(%s) listen fail iter=%d err=%v entered=%d exited=%d",
						mode, i, err, entered.Load(), exited.Load())
					if fail >= probeMaxFails {
						break
					}
					continue
				}
				var got string
				var elapsed time.Duration
				if readLine {
					got, elapsed, err = probeDialAndReadLine(path, reqLine, probeCallTimeout)
				} else {
					got, elapsed, err = probeDialAndReadAll(path, reqLine, probeCallTimeout)
				}
				_ = srv.Close()
				if err != nil {
					fail++
					t.Logf("fresh_listener(%s) fail iter=%d elapsed=%v bytes=%d prefix=%.200q err=%v entered=%d exited=%d",
						mode, i, elapsed, len(got), got, err, entered.Load(), exited.Load())
					if fail >= probeMaxFails {
						break
					}
					continue
				}
				ok++
			}
			t.Logf("fresh_listener(%s): done=%d ok=%d fail=%d entered=%d exited=%d",
				mode, done, ok, fail, entered.Load(), exited.Load())
		}
		runBatch("readall", false)
		runBatch("cliAsk", true)
	})

	t.Run("timeout_then_slow_reply", func(t *testing.T) {
		defer func(d time.Duration) { agentReadTimeout = d }(agentReadTimeout)
		agentReadTimeout = 50 * time.Millisecond
		base := agentTestShortDir(t)
		var entered, exited atomic.Int64
		var idleErrs, done, ok, fail int
		const total = 30
		for i := 0; i < total; i++ {
			done++
			path := filepath.Join(base, fmt.Sprintf("t_%d.sock", i))
			srv, err := listenAgent(path, func(req agentRequest) agentResponse {
				entered.Add(1)
				defer exited.Add(1)
				time.Sleep(150 * time.Millisecond)
				return agentTestEcho(req)
			}, agentTestReject)
			if err != nil {
				fail++
				t.Logf("timeout_then_slow_reply listen fail iter=%d err=%v", i, err)
				if fail >= probeMaxFails {
					break
				}
				continue
			}

			idleConn, idleDialErr := net.Dial("unix", path)
			if idleDialErr != nil {
				idleErrs++
				t.Logf("timeout_then_slow_reply idle dial err iter=%d err=%v", i, idleDialErr)
			} else {
				_ = idleConn.SetReadDeadline(time.Now().Add(probeCallTimeout))
				var ibuf bytes.Buffer
				_, ierr := io.Copy(&ibuf, idleConn)
				_ = idleConn.Close()
				if ierr != nil || ibuf.Len() != 0 {
					idleErrs++
					t.Logf("timeout_then_slow_reply idle read iter=%d bytes=%d err=%v", i, ibuf.Len(), ierr)
				}
			}

			readLine := i >= 15
			var got string
			var elapsed time.Duration
			if readLine {
				got, elapsed, err = probeDialAndReadLine(path, reqLine, probeCallTimeout)
			} else {
				got, elapsed, err = probeDialAndReadAll(path, reqLine, probeCallTimeout)
			}
			_ = srv.Close()
			if err != nil {
				fail++
				t.Logf("timeout_then_slow_reply fail iter=%d mode=%s elapsed=%v bytes=%d prefix=%.200q err=%v entered=%d exited=%d",
					i, map[bool]string{true: "cliAsk", false: "readall"}[readLine], elapsed, len(got), got, err, entered.Load(), exited.Load())
				if fail >= probeMaxFails {
					break
				}
				continue
			}
			ok++
		}
		t.Logf("timeout_then_slow_reply: done=%d ok=%d fail=%d idleErrs=%d entered=%d exited=%d",
			done, ok, fail, idleErrs, entered.Load(), exited.Load())
	})
}
