package seq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// fakePod plays the pod's sequence command: compile chunks, run (sync or async), status, result
// slices of 600 bytes, abort.
type fakePod struct {
	mu       sync.Mutex
	reqs     []map[string]any
	src      []byte
	result   string
	runsFor  int  // status answers "running" this many times in an async run
	blockRun bool // a sync run blocks until its context ends (a long run)
	running  bool
	aborted  bool
	sliceMax int
	stuck    bool  // abort does not stop the run
	survive  bool  // a blocked sync run ignores the lost connection and runs to its end (firmware without link-loss handling)
	failWith error // returned for compile when the source holds "BAD"
}

func (p *fakePod) Command(ctx context.Context, req map[string]any) (json.RawMessage, error) {
	b, _ := json.Marshal(req)
	if len(b) > 1280 {
		return nil, fmt.Errorf("command of %d bytes is over the cloud's 1280", len(b))
	}
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	if req["cmd"] != "sequence" {
		return nil, fmt.Errorf("cmd %v", req["cmd"])
	}
	switch req["op"] {
	case "compile":
		raw, err := base64.StdEncoding.DecodeString(req["data_b64"].(string))
		if err != nil {
			return nil, err
		}
		off := req["offset"].(int)
		p.mu.Lock()
		defer p.mu.Unlock()
		if off != len(p.src) {
			return nil, fmt.Errorf("chunk at %d, have %d", off, len(p.src))
		}
		p.src = append(p.src, raw...)
		if len(p.src) < req["total"].(int) {
			return json.RawMessage(fmt.Sprintf(`{"received":%d,"compiled":false}`, len(p.src))), nil
		}
		if strings.Contains(string(p.src), "BAD") && p.failWith != nil {
			return nil, p.failWith
		}
		return json.RawMessage(fmt.Sprintf(`{"received":%d,"compiled":true,"prog_bytes":40,"steps":3,"params":[{"name":"width","required":false}]}`, len(p.src))), nil
	case "run":
		p.mu.Lock()
		p.aborted = false
		p.mu.Unlock()
		if req["async"] == true {
			p.mu.Lock()
			p.running = true
			p.mu.Unlock()
			return json.RawMessage(`{"started":true,"run_id":7,"status":"running"}`), nil
		}
		if p.blockRun {
			p.mu.Lock()
			p.running = true
			p.mu.Unlock()
			<-ctx.Done() // the connection drops: the pod aborts
			p.mu.Lock()
			p.running, p.aborted = false, !p.survive
			p.mu.Unlock()
			return nil, ctx.Err()
		}
		return p.slice(7, 0), nil
	case "status":
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.running && p.runsFor > 0 {
			p.runsFor--
			return json.RawMessage(`{"program":true,"running":true,"done":false,"run_id":7,"status":"running"}`), nil
		}
		if p.running && !p.aborted {
			p.running = false
		}
		return json.RawMessage(`{"program":true,"running":false,"done":true,"run_id":7,"status":"done"}`), nil
	case "abort":
		p.mu.Lock()
		defer p.mu.Unlock()
		was := p.running
		if p.stuck {
			return json.RawMessage(`{"aborted":true}`), nil
		}
		p.aborted = true
		p.running = false
		if was {
			p.result = strings.Replace(p.result, `"status":"done"`, `"status":"aborted"`, 1)
		}
		return json.RawMessage(fmt.Sprintf(`{"aborted":%v}`, was)), nil
	case "result":
		return p.slice(7, req["offset"].(int)), nil
	}
	return nil, fmt.Errorf("op %v", req["op"])
}

func (p *fakePod) slice(id, off int) json.RawMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.sliceMax
	if n == 0 {
		n = 600
	}
	end := min(off+n, len(p.result))
	data := rawJSONString(p.result[off:end])
	return json.RawMessage(fmt.Sprintf(`{"run_id":%d,"status":"done","total":%d,"offset":%d,"data":%s}`, id, len(p.result), off, data))
}

// rawJSONString quotes s like the pod does: only quote, backslash and control characters are escaped, and
// bytes of a character cut in two stay as they are (json.Marshal would turn them into \ufffd).
func rawJSONString(s string) []byte {
	b := []byte{'"'}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c == '\n':
			b = append(b, '\\', 'n')
		case c < 0x20:
			b = append(b, fmt.Sprintf(`\u%04x`, c)...)
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

func (p *fakePod) ops() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, r := range p.reqs {
		out = append(out, r["op"].(string))
	}
	return out
}

// bigResult is a result JSON of a few slices: n steps.
func bigResult(n int, status string) string {
	var steps []string
	for i := 0; i < n; i++ {
		steps = append(steps, fmt.Sprintf(`{"i":%d,"line":%d,"cmd":"gpio","sec":"body","planned_us":%d,"issued_us":%d,"end_us":%d,"late_us":3,"ok":true,"ran":true}`, i, 5+i, i*1000, i*1000+3, i*1000+40))
	}
	return fmt.Sprintf(`{"ok":true,"run_id":7,"status":%q,"value":3.71,"steps":[%s],"faults":[],"checks":[]}`, status, strings.Join(steps, ","))
}

func TestCompileChunks(t *testing.T) {
	src := &Source{Text: "def f(bp):\n" + strings.Repeat("    bp.gpio(\"A\").high()\n", 400), LineOffset: 41}
	pod := &fakePod{}
	info, err := Compile(context.Background(), pod, src, true)
	if err != nil {
		t.Fatal(err)
	}
	if string(pod.src) != src.Text {
		t.Fatalf("the pod got %d bytes, sent %d", len(pod.src), len(src.Text))
	}
	if len(pod.reqs) < 8 {
		t.Fatalf("only %d chunks for %d bytes", len(pod.reqs), len(src.Text))
	}
	for i, r := range pod.reqs {
		if r["line_offset"] != 41 || r["dry_run"] != true || r["total"] != len(src.Text) {
			t.Errorf("chunk %d: %v", i, r)
		}
	}
	if !info.Compiled || info.Steps != 3 || len(info.Params) != 1 || info.Params[0].Name != "width" {
		t.Fatalf("%+v", info)
	}

	// a short source is one chunk, and a real compile has no dry_run
	pod = &fakePod{}
	if _, err := Compile(context.Background(), pod, &Source{Text: "def f(bp):\n    pass\n"}, false); err != nil {
		t.Fatal(err)
	}
	if len(pod.reqs) != 1 || pod.reqs[0]["dry_run"] != nil {
		t.Fatalf("%v", pod.reqs)
	}
}

func TestCompileErrorMapsToFileLine(t *testing.T) {
	pe := tcpclient.RefusalError("", "BP0097", map[string]any{"line": float64(12), "col": float64(9), "message": "unexpected `if`", "fix": "branches are not supported yet"})
	pod := &fakePod{failWith: pe}
	_, err := Compile(context.Background(), pod, &Source{Text: "BAD\n", LineOffset: 10}, true)
	loc, ok := Locate(err)
	if !ok || !loc.IsCompileError() || loc.Line != 12 || loc.Col != 9 {
		t.Fatalf("%+v %v", loc, ok)
	}
	want := "rig.py:12:9: unexpected `if` (BP0097)\n  fix: branches are not supported yet"
	if got := loc.Format("rig.py"); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}

	// no col, detail instead of message, the fix from the catalog
	pe = tcpclient.RefusalError("", "BP0100", map[string]any{"line": float64(7), "step": float64(2), "detail": "width must be a time"}).(*tcpclient.PodError)
	loc, ok = Locate(pe)
	if !ok || loc.Step != 2 || loc.Format("a.py") != "a.py:7: width must be a time (BP0100)"+fixSuffix(loc) {
		t.Fatalf("%q", loc.Format("a.py"))
	}

	// a busy refusal names no line: not a source error
	if _, ok := Locate(tcpclient.RefusalError("", "BP0105", nil)); ok {
		t.Fatal("BP0105 located")
	}
	// a gate refusal that names the step's line is located but is not a compile error
	loc, ok = Locate(tcpclient.RefusalError("", "BP0001", map[string]any{"line": float64(9)}))
	if !ok || loc.IsCompileError() || loc.Line != 9 {
		t.Fatalf("%+v %v", loc, ok)
	}
}

func fixSuffix(l Location) string {
	if l.Fix == "" {
		return ""
	}
	return "\n  fix: " + l.Fix
}

func TestRunSyncReassemblesSlices(t *testing.T) {
	pod := &fakePod{result: bigResult(14, "done")}
	if len(pod.result) < 1500 {
		t.Fatalf("result is only %d bytes", len(pod.result))
	}
	out, err := Run(context.Background(), pod, RunOptions{Args: map[string]any{"width": 0.001}, TimeoutS: 5,
		Wiring: map[string]any{"BOOT0": 7}})
	if err != nil {
		t.Fatal(err)
	}
	if string(out.Raw) != pod.result || len(out.Result.Steps) != 14 || out.Result.Status != "done" || !out.Result.Passed() {
		t.Fatalf("%d bytes, %+v", len(out.Raw), out.Result)
	}
	ops := pod.ops()
	want := []string{"run", "result", "result"}
	if len(ops) != 1+(len(pod.result)-1)/600 || ops[0] != "run" || ops[1] != want[1] {
		t.Fatalf("ops %v for %d bytes", ops, len(pod.result))
	}
	run := pod.reqs[0]
	if run["timeout_s"] != 5.0 || run["async"] != nil || run["wiring"] == nil || run["args"] == nil {
		t.Fatalf("%v", run)
	}
	// each result read continues where the last stopped
	for i, r := range pod.reqs[1:] {
		if r["offset"] != (i+1)*600 || r["run_id"] != uint64(7) {
			t.Errorf("read %d: %v", i, r)
		}
	}
}

func TestRunAsyncPolls(t *testing.T) {
	pod := &fakePod{result: bigResult(3, "done"), runsFor: 3}
	out, err := Run(context.Background(), pod, RunOptions{Async: true, Poll: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result.Status != "done" || out.Interrupted {
		t.Fatalf("%+v", out)
	}
	if got := strings.Join(pod.ops(), " "); got != "run status status status status result" {
		t.Fatalf("ops: %s", got)
	}
	if pod.reqs[0]["async"] != true {
		t.Fatal("not async")
	}
}

func TestInterruptAsyncAborts(t *testing.T) {
	pod := &fakePod{result: bigResult(2, "done"), runsFor: 1000}
	intr := make(chan struct{})
	go func() { time.Sleep(20 * time.Millisecond); intr <- struct{}{} }()
	out, err := Run(context.Background(), pod, RunOptions{Async: true, Poll: 5 * time.Millisecond, Interrupt: intr})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Interrupted || out.Result.Status != "aborted" {
		t.Fatalf("%v %s", out.Interrupted, out.Result.Status)
	}
	if !strings.Contains(strings.Join(pod.ops(), " "), "abort") {
		t.Fatalf("ops: %v", pod.ops())
	}
}

func TestInterruptSyncDropsConnectionThenCollects(t *testing.T) {
	pod := &fakePod{result: bigResult(2, "aborted"), blockRun: true}
	intr := make(chan struct{})
	go func() { time.Sleep(20 * time.Millisecond); intr <- struct{}{} }()
	out, err := Run(context.Background(), pod, RunOptions{Poll: 5 * time.Millisecond, Interrupt: intr})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Interrupted || out.Result.Status != "aborted" || out.Result.Passed() {
		t.Fatalf("%+v", out.Result)
	}
	ops := strings.Join(pod.ops(), " ")
	if !strings.HasPrefix(ops, "run abort status") || !strings.HasSuffix(ops, "result") {
		t.Fatalf("ops: %s", ops)
	}
}

// Today's firmware does not stop a sync run when its connection closes: the run goes on to its end and its
// result says done. The CLI must not report it as aborted, and says so.
func TestInterruptSyncOnFirmwareThatIgnoresTheLinkLoss(t *testing.T) {
	pod := &fakePod{result: bigResult(2, "done"), blockRun: true, survive: true}
	intr := make(chan struct{})
	go func() { time.Sleep(20 * time.Millisecond); intr <- struct{}{} }()
	out, err := Run(context.Background(), pod, RunOptions{Poll: 5 * time.Millisecond, Interrupt: intr})
	if err != nil {
		t.Fatal(err)
	}
	if out.Interrupted || !out.RanToEnd || out.Result.Status != "done" {
		t.Fatalf("Interrupted=%v RanToEnd=%v status=%s", out.Interrupted, out.RanToEnd, out.Result.Status)
	}
}

func TestSecondInterruptGivesUp(t *testing.T) {
	pod := &fakePod{result: bigResult(2, "done"), runsFor: 1 << 30}
	// the pod never finishes winding down: a second Ctrl-C stops the wait
	pod.running, pod.stuck = true, true
	intr := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		intr <- struct{}{}
		time.Sleep(30 * time.Millisecond)
		intr <- struct{}{}
	}()
	_, err := Run(context.Background(), pod, RunOptions{Async: true, Poll: 5 * time.Millisecond, Interrupt: intr})
	if err == nil || !strings.Contains(err.Error(), "did not finish the aborted run") {
		t.Fatalf("%v", err)
	}
}

func TestRenderNamesThePrepareSection(t *testing.T) {
	raw := `{"ok":true,"run_id":4,"status":"done","steps":[
	 {"i":0,"line":5,"cmd":"power_on","sec":"setup","ok":true,"ran":true},
	 {"i":1,"line":8,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":3,"late_us":3,"ok":true,"ran":true}],
	 "prints":[{"line":6,"t_us":0,"sec":"setup","text":"ready"}]}`
	r, err := ParseResult([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	r.Render(&b, "rig.py", "benchpod-30a9f1", false)
	out := b.String()
	if !strings.Contains(out, "prepare") || strings.Contains(out, "setup") {
		t.Errorf("the prepare section is not named as the SDK names it:\n%s", out)
	}
}

func TestRenderAndVerdict(t *testing.T) {
	raw := `{"ok":false,"run_id":3,"status":"failed","value":null,"steps":[
	 {"i":0,"line":5,"cmd":"power_on","sec":"setup","ok":true,"ran":true},
	 {"i":1,"line":8,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"ok":true,"ran":true},
	 {"i":2,"line":9,"cmd":"la_step","sec":"body","planned_us":1000,"issued_us":2503,"end_us":2600,"late_us":1503,"ok":false,"ran":true}],
	 "faults":[{"cat":"command","step":2,"line":9,"code":"BP0031","message":"the pin is busy"}],
	 "checks":[{"line":11,"ok":false,"message":"rail low"}]}`
	r, err := ParseResult([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if r.Passed() {
		t.Fatal("passed")
	}
	var b strings.Builder
	r.Render(&b, "rig.py", "benchpod-30a9f1", false)
	for _, want := range []string{"rig.py run 3 on benchpod-30a9f1", "250 us", "1.503 ms", "2.503 ms", "fault: rig.py:9: the pin is busy (BP0031)", "check rig.py:11: FAILED: rail low", "FAILED", "3 steps, 1 fault"} {
		if want == "250 us" {
			want = "3 us"
		}
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
	for _, c := range []struct {
		raw  string
		pass bool
	}{
		{`{"status":"done","faults":[],"checks":[]}`, true},
		{`{"status":"aborted","faults":[]}`, false},
		{`{"status":"done","faults":[{"step":1}]}`, false},
		{`{"status":"done","ok":false}`, false},
		{`{"status":"done","checks":[{"ok":false}]}`, false},
	} {
		r, _ := ParseResult([]byte(c.raw))
		if r.Passed() != c.pass {
			t.Errorf("%s: %v", c.raw, r.Passed())
		}
	}
}

func TestFormatUS(t *testing.T) {
	for in, want := range map[int64]string{0: "0 us", 250: "250 us", 1000: "1.000 ms", 1503: "1.503 ms", -4: "-4 us"} {
		if got := FormatUS(in); got != want {
			t.Errorf("%d: %s", in, got)
		}
	}
}

func TestStartOnReachesTheRunRequest(t *testing.T) {
	so, err := ParseStartOn("TRIG:falling")
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{StartOn: so, StartTimeoutMS: 2500}
	if !opts.HasWait() || opts.HasTiming() {
		t.Fatal("start_on is a wait option, not a timing option")
	}
	if (RunOptions{}).HasWait() {
		t.Fatal("no start_on, no wait option")
	}
	pod := &fakePod{result: `{"ok":true,"run_id":7,"status":"done","steps":[],"faults":[],"checks":[]}`}
	if _, err := Run(context.Background(), pod, opts); err != nil {
		t.Fatal(err)
	}
	var run map[string]any
	for _, r := range pod.reqs {
		if r["op"] == "run" {
			run = r
		}
	}
	got, _ := run["start_on"].(map[string]any)
	if got["la"] != "TRIG" || got["edge"] != "falling" || run["start_timeout_ms"] != 2500 {
		t.Fatalf("run request %v", run)
	}
	pod = &fakePod{result: `{"ok":true,"run_id":7,"status":"done","steps":[],"faults":[],"checks":[]}`}
	if _, err := Run(context.Background(), pod, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range pod.reqs {
		if _, ok := r["start_on"]; ok {
			t.Fatalf("start_on sent without the option: %v", r)
		}
	}
}

func TestRenderShowsWaitsAndT0(t *testing.T) {
	r, err := ParseResult([]byte(`{"ok":true,"run_id":1,"status":"done","t0_source":"start_on",` +
		`"start_on":{"la":6,"edge":"edge","timeout_us":10000000,"seen":true,"waited_us":50},"steps":[` +
		`{"i":0,"line":3,"cmd":"wait_for","sec":"body","planned_us":0,"la":2,"edge":"rising","timeout_us":1000,"issued_us":3,"end_us":300,"ok":true,"measured_us":295,"waited_us":292,"edge_from_poll":true}],"faults":[],"checks":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	r.Render(&b, "f.py", "pod", false)
	for _, want := range []string{"t0: either edge on LA6 after waiting 50 us", "rising edge on LA2 at 295 us (poll time), waited 292 us"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
}

// The pod cuts the result text at a byte count, so a slice can end inside a character. The client must
// count the pod's bytes (not the replacement characters Go's decoder makes) and join them before parsing.
func TestResultSliceCutInsideACharacter(t *testing.T) {
	msg := "VBAT 3.3 V \u00b1 5 % at 25 \u00b0C, \u00e9t\u00e9 \u20ac"
	result := fmt.Sprintf(`{"ok":false,"run_id":7,"status":"failed","value":null,"steps":[],"faults":[{"cat":"expect","line":4,"message":%q}],"checks":[]}`, msg)
	for _, size := range []int{1, 2, 3, 5, 7, 13} {
		pod := &fakePod{result: result, sliceMax: size}
		out, err := Run(context.Background(), pod, RunOptions{})
		if err != nil {
			t.Fatalf("slice %d: %v", size, err)
		}
		if len(out.Result.Faults) != 1 || out.Result.Faults[0].Message != msg {
			t.Fatalf("slice %d: %+v", size, out.Result.Faults)
		}
		if string(out.Raw) != result {
			t.Fatalf("slice %d: raw result differs", size)
		}
	}
}
