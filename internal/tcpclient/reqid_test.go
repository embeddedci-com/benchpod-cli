package tcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

const reqidResult = `{"ok":true,"run_id":7,"status":"done","steps":[]}`

// idPod records req_id like the firmware: a repeat is answered, not run again. drops[cmd][n] says where the
// n-th copy of that command (1-based) loses its connection: "before" (closed on receipt, not run) or "after"
// (run, outcome recorded, closed with no reply).
type idPod struct {
	mu          sync.Mutex
	ln          net.Listener
	rev         int
	drops       map[string]map[int]string
	runningOnce bool // the repeat of a sequence run says "running" once
	lines       []map[string]any
	executed    []map[string]any
	seen        map[string]int
	table       map[string]map[string]any
	accepted    int
}

func newIDPod(t *testing.T, rev int, drops map[string]map[int]string) *idPod {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	p := &idPod{ln: ln, rev: rev, drops: drops, seen: map[string]int{}, table: map[string]map[string]any{}}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.accepted++
			p.mu.Unlock()
			go p.serve(conn)
		}
	}()
	ForgetRequestIDs()
	return p
}

func (p *idPod) addr() string { return p.ln.Addr().String() }

func (p *idPod) serve(conn net.Conn) {
	defer conn.Close()
	rd := bufio.NewReader(conn)
	for {
		raw, err := rd.ReadBytes('\n')
		if err != nil {
			return
		}
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		reply, ok := p.handle(req)
		if !ok {
			return
		}
		b, _ := json.Marshal(reply)
		_, _ = conn.Write(append(b, '\n'))
	}
}

func (p *idPod) handle(req map[string]any) (map[string]any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lines = append(p.lines, req)
	cmd, _ := req["cmd"].(string)
	op, _ := req["op"].(string)
	ok := func(data any) map[string]any { return map[string]any{"status": "ok", "data": data} }
	switch {
	case cmd == "status":
		return ok(map[string]any{"features_rev": p.rev, "api": 2, "min_client_api": 2}), true
	case cmd == "sequence" && op == "status":
		return ok(map[string]any{"done": true, "run_id": req["run_id"]}), true
	case cmd == "sequence" && op == "result":
		return ok(map[string]any{"total": len(reqidResult), "offset": 0, "data": reqidResult}), true
	}
	p.seen[cmd]++
	where := p.drops[cmd][p.seen[cmd]]
	id, _ := req["req_id"].(string)
	if rec, found := p.table[id]; found && id != "" {
		if p.runningOnce && rec["state"] == "running" {
			rec["state"] = "done"
			return ok(map[string]any{"repeat": true, "state": "running", "ok": nil, "run_id": rec["run_id"]}), true
		}
		d := map[string]any{"repeat": true, "state": "done", "ok": rec["ok"], "run_id": rec["run_id"]}
		if c, has := rec["code"]; has {
			d["code"] = c
		}
		return ok(d), true
	}
	if where == "before" {
		return nil, false
	}
	p.executed = append(p.executed, req)
	var out map[string]any
	rec := map[string]any{"state": "done", "ok": true, "run_id": 0}
	switch {
	case cmd == "bad":
		out = map[string]any{"status": "error", "code": "BP0005"}
		rec["ok"], rec["code"] = false, "BP0005"
	case cmd == "sequence":
		rec["run_id"] = 7
		if p.runningOnce && where == "after" {
			rec["state"] = "running"
		}
		if req["async"] == true {
			out = ok(map[string]any{"started": true, "run_id": 7})
		} else {
			out = ok(map[string]any{"total": len(reqidResult), "offset": 0, "data": reqidResult})
		}
	default:
		out = ok(nil)
	}
	if id != "" {
		p.table[id] = rec
	}
	if where == "after" {
		return nil, false
	}
	return out, true
}

func (p *idPod) ids(cmd string) []any {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []any
	for _, l := range p.lines {
		if l["cmd"] == cmd {
			out = append(out, l["req_id"])
		}
	}
	return out
}

func idClient(t *testing.T, p *idPod) *Client {
	t.Helper()
	c := &Client{Addr: p.addr(), DialTimeout: 2 * time.Second, NoLeaseJoin: true}
	if _, err := c.Command(testContext(t), map[string]any{"cmd": "status"}); err != nil {
		t.Fatal(err)
	}
	return c
}

func fastResends(t *testing.T) {
	old := resendPause
	resendPause = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	oldPoll := repeatPoll
	repeatPoll = time.Millisecond
	t.Cleanup(func() { resendPause, repeatPoll = old, oldPoll })
}

func TestEveryWriteGetsAFreshIDAndReadsDoNot(t *testing.T) {
	p := newIDPod(t, 38, nil)
	c := idClient(t, p)
	for i := 0; i < 2; i++ {
		if _, err := c.Command(testContext(t), map[string]any{"cmd": "gpio", "pin": 1}); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = c.Command(testContext(t), map[string]any{"cmd": "ping"})
	ids := p.ids("gpio")
	if len(ids) != 2 || ids[0] == nil || ids[0] == ids[1] || len(ids[0].(string)) > 64 {
		t.Errorf("ids = %v", ids)
	}
	if p.ids("ping")[0] != nil || p.ids("status")[0] != nil {
		t.Error("a read carries no id")
	}
}

func TestALostConnectionIsResentWithTheSameIDAndRunsOnce(t *testing.T) {
	fastResends(t)
	for _, where := range []string{"before", "after"} {
		p := newIDPod(t, 38, map[string]map[int]string{"gpio": {1: where}})
		c := idClient(t, p)
		data, err := c.Command(testContext(t), map[string]any{"cmd": "gpio", "pin": 3})
		if err != nil || string(data) != "null" {
			t.Fatalf("%s: %s %v", where, data, err)
		}
		ids := p.ids("gpio")
		if len(ids) != 2 || ids[0] != ids[1] || len(p.executed) != 1 {
			t.Errorf("%s: ids %v executed %d", where, ids, len(p.executed))
		}
	}
}

func TestAnErrorOutcomeStaysAnError(t *testing.T) {
	fastResends(t)
	p := newIDPod(t, 38, map[string]map[int]string{"bad": {1: "after"}})
	c := idClient(t, p)
	_, err := c.Command(testContext(t), map[string]any{"cmd": "bad"})
	if !HasCode(err, "BP0005") || len(p.executed) != 1 {
		t.Fatalf("err %v executed %d", err, len(p.executed))
	}
}

func TestASyncRunLostMidRunIsReadByItsRunID(t *testing.T) {
	fastResends(t)
	for _, running := range []bool{false, true} {
		p := newIDPod(t, 38, map[string]map[int]string{"sequence": {1: "after"}})
		p.runningOnce = running
		c := idClient(t, p)
		data, err := c.Command(testContext(t), map[string]any{"cmd": "sequence", "op": "run", "async": false})
		if err != nil {
			t.Fatal(err)
		}
		var slice struct {
			Total int    `json:"total"`
			Data  string `json:"data"`
		}
		_ = json.Unmarshal(data, &slice)
		if slice.Data != reqidResult || len(p.executed) != 1 {
			t.Errorf("running=%v: %s, executed %d", running, data, len(p.executed))
		}
	}
}

func TestAnAsyncRunLostBeforeItsReplyReturnsTheStartedRun(t *testing.T) {
	fastResends(t)
	p := newIDPod(t, 38, map[string]map[int]string{"sequence": {1: "after"}})
	c := idClient(t, p)
	data, err := c.Command(testContext(t), map[string]any{"cmd": "sequence", "op": "run", "async": true})
	if err != nil || !strings.Contains(string(data), `"run_id":7`) || len(p.executed) != 1 {
		t.Fatalf("%s %v executed %d", data, err, len(p.executed))
	}
}

func TestResendsAreBounded(t *testing.T) {
	fastResends(t)
	drops := map[int]string{}
	for i := 1; i < 20; i++ {
		drops[i] = "before"
	}
	p := newIDPod(t, 38, map[string]map[int]string{"gpio": drops})
	c := idClient(t, p)
	_, err := c.Command(testContext(t), map[string]any{"cmd": "gpio"})
	if err == nil || !IsConnectionLost(err) || !errors.Is(err, ErrUnacknowledged) || !strings.Contains(err.Error(), "unknown whether the pod got the command") {
		t.Fatalf("err %v", err)
	}
	if n := len(p.ids("gpio")); n != 1+MaxResends || len(p.executed) != 0 {
		t.Errorf("sent %d times, executed %d", n, len(p.executed))
	}
}

func TestAPodWithoutTheFeatureGetsNoIDAndNoResend(t *testing.T) {
	fastResends(t)
	p := newIDPod(t, 37, map[string]map[int]string{"gpio": {1: "after"}})
	c := idClient(t, p)
	if _, err := c.Command(testContext(t), map[string]any{"cmd": "gpio", "pin": 3}); err == nil {
		t.Fatal("a lost write on an old pod is an error")
	}
	if len(p.ids("gpio")) != 1 || p.ids("gpio")[0] != nil || len(p.executed) != 1 {
		t.Errorf("lines %v executed %d", p.ids("gpio"), len(p.executed))
	}
}

func TestASessionReconnectsAndResendsACommandWithAnID(t *testing.T) {
	fastResends(t)
	p := newIDPod(t, 38, map[string]map[int]string{"spi_xfer": {1: "after"}})
	c := idClient(t, p)
	s, err := c.Open(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Command(testContext(t), map[string]any{"cmd": "spi_xfer", "tx": "9f"}); err != nil {
		t.Fatal(err)
	}
	if len(p.executed) != 1 || len(p.ids("spi_xfer")) != 2 {
		t.Errorf("executed %d, sent %d", len(p.executed), len(p.ids("spi_xfer")))
	}
	// the session works afterwards
	if _, err := s.Command(testContext(t), map[string]any{"cmd": "spi_xfer", "tx": "00"}); err != nil {
		t.Fatal(err)
	}
}

// The pod gates a line by what it carries and by the connection it arrives on, never by a handshake of ours:
// the resend is the first line again.
func TestTheResendIsTheSameLineAsTheFirstSend(t *testing.T) {
	fastResends(t)
	p := newIDPod(t, 38, map[string]map[int]string{"gpio": {1: "after"}})
	c := idClient(t, p)
	if _, err := c.Command(testContext(t), map[string]any{"cmd": "gpio", "pin": 3}); err != nil {
		t.Fatal(err)
	}
	var sent [][]byte
	p.mu.Lock()
	for _, l := range p.lines {
		if l["cmd"] == "gpio" {
			b, _ := json.Marshal(l)
			sent = append(sent, b)
		}
	}
	p.mu.Unlock()
	if len(sent) != 2 || string(sent[0]) != string(sent[1]) || !strings.Contains(string(sent[0]), "req_id") {
		t.Errorf("lines %s", sent)
	}
}

// L25: a resent run whose first copy was refused keeps the refusal's detail when the pod's record has it, and
// says where to find it when the record is the code alone.
func TestResolveRepeatKeepsTheRefusalDetail(t *testing.T) {
	no := false
	req := map[string]any{"cmd": "sequence", "op": "run"}
	withArgs := &Repeat{Repeat: true, State: "done", OK: &no, Code: "BP0100", Args: map[string]any{"line": 7, "step": 2}}
	_, err := ResolveRepeat(testContext(t), req, withArgs, nil, "")
	var pe *PodError
	if !errors.As(err, &pe) || pe.Code != "BP0100" || pe.Args["line"] != 7 || strings.Contains(err.Error(), "keeps the code") {
		t.Fatalf("with detail: %v", err)
	}
	bare := &Repeat{Repeat: true, State: "done", OK: &no, Code: "BP0100"}
	_, err = ResolveRepeat(testContext(t), req, bare, nil, "")
	if !HasCode(err, "BP0100") || !strings.Contains(err.Error(), "keeps the code") || !strings.Contains(err.Error(), "seq check") {
		t.Fatalf("without detail: %v", err)
	}
	msgOnly := &Repeat{Repeat: true, State: "done", OK: &no, Code: "BP0100", Message: "step 2 would be refused"}
	_, err = ResolveRepeat(testContext(t), req, msgOnly, nil, "")
	if !HasCode(err, "BP0100") || !strings.Contains(err.Error(), "keeps the code") || !strings.Contains(err.Error(), "step 2 would be refused") {
		t.Fatalf("message without args: %v", err)
	}
	// other commands keep their plain refusal
	_, err = ResolveRepeat(testContext(t), map[string]any{"cmd": "bad"}, bare, nil, "")
	if !HasCode(err, "BP0100") || strings.Contains(err.Error(), "keeps the code") {
		t.Fatalf("other command: %v", err)
	}
}

// L24: a refusal that answers a request sent again is marked, so a caller does not start the action a second time.
func TestAnAnswerToAResentRequestIsMarkedResent(t *testing.T) {
	fastResends(t)
	refusal := &PodError{Cmd: "sequence", Code: "BP0106"}
	calls := 0
	send := func(ctx context.Context, req map[string]any) (json.RawMessage, error) {
		calls++
		if calls == 1 {
			return nil, MarkConnectionLost(errors.New("EOF"))
		}
		return nil, refusal
	}
	_, err := Resending(testContext(t), map[string]any{"cmd": "sequence", "req_id": "a"}, send, "x")
	if pe, ok := AsPodError(err); !ok || pe.Code != "BP0106" || !WasResent(err) {
		t.Fatalf("err %v, pod error %v, resent %v", err, ok, WasResent(err))
	}
}

func TestAnAnswerToARequestSentOnceIsNotMarkedResent(t *testing.T) {
	refusal := &PodError{Cmd: "sequence", Code: "BP0106"}
	send := func(ctx context.Context, req map[string]any) (json.RawMessage, error) { return nil, refusal }
	_, err := Resending(testContext(t), map[string]any{"cmd": "sequence", "req_id": "a"}, send, "x")
	if err == nil || WasResent(err) {
		t.Fatalf("err %v resent %v", err, WasResent(err))
	}
}

func TestARepeatReplyRefusalIsMarkedResent(t *testing.T) {
	send := func(ctx context.Context, req map[string]any) (json.RawMessage, error) {
		return json.RawMessage(`{"repeat":true,"ok":false,"code":"BP0106"}`), nil
	}
	_, err := Resending(testContext(t), map[string]any{"cmd": "sequence", "op": "run", "req_id": "a"}, send, "x")
	if pe, ok := AsPodError(err); !ok || pe.Code != "BP0106" || !WasResent(err) {
		t.Fatalf("err %v", err)
	}
}
