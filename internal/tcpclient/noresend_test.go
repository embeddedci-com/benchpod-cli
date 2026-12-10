package tcpclient

import (
	"bufio"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
)

// A pod that reads a `sequence run` line and drops the connection without a reply may have started the run:
// the client reports the error and never sends the line again (on this connection or a new one), since a
// second run would drive the hardware twice. The SDK's resend allowlist (status, result and compile only) is
// the same rule; this client has no resend at all.
func TestSequenceRunIsNeverSentTwiceAfterADroppedConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var runs atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					var req map[string]any
					_ = json.Unmarshal(sc.Bytes(), &req)
					if req["cmd"] == "sequence" && req["op"] == "run" {
						runs.Add(1)
						return // drop it: no reply
					}
					_, _ = conn.Write([]byte(`{"status":"ok","data":{}}` + "\n"))
				}
			}(conn)
		}
	}()
	run := map[string]any{"cmd": "sequence", "op": "run"}

	if _, err := (&Client{Addr: ln.Addr().String()}).Command(testContext(t), run); err == nil {
		t.Fatal("a dropped connection is an error")
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("Client.Command sent the run %d times", n)
	}

	s, err := (&Client{Addr: ln.Addr().String()}).Open(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Command(testContext(t), run); err == nil {
		t.Fatal("a dropped connection is an error")
	}
	if _, err := s.Command(testContext(t), run); err == nil {
		t.Fatal("a broken session stays broken")
	}
	if n := runs.Load(); n != 2 {
		t.Errorf("after the session's run the pod saw %d runs in all, want 2", n)
	}
}
