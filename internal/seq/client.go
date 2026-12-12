package seq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/embeddedci-com/benchpod-cli/internal/errcatalog"
	"github.com/embeddedci-com/benchpod-cli/internal/sensors"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// Commander sends one JSON command and returns its reply data: a *tcpclient.Client (one connection
// per command), a *tcpclient.Session (one connection for all) or the embeddedci.com client.
type Commander interface {
	Command(ctx context.Context, req map[string]any) (json.RawMessage, error)
}

// Param is a sequence parameter, as the pod reports it after a compile.
type Param struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

// CompileInfo is the pod's answer to the last compile chunk.
type CompileInfo struct {
	Compiled  bool    `json:"compiled"`
	ProgBytes int     `json:"prog_bytes"`
	Steps     int     `json:"steps"`
	Params    []Param `json:"params"`
	// ProgHash names the compiled program (firmware with sequence_safety, "" from older firmware): the run
	// sends it, and a pod that holds another program by then answers BP0106 instead of running that one.
	ProgHash string `json:"prog_hash"`
}

func call(ctx context.Context, c Commander, req map[string]any) (map[string]json.RawMessage, error) {
	req["cmd"] = "sequence"
	raw, err := c.Command(ctx, req)
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("unexpected reply %s", strings.TrimSpace(string(raw)))
		}
	}
	return out, nil
}

// CompileRequests are the compile commands for src, in order. The source goes out in chunks small
// enough for a command over embeddedci.com (1280 bytes with the envelope).
func CompileRequests(src *Source, dryRun bool) ([]map[string]any, error) {
	data := []byte(src.Text)
	total := len(data)
	if total == 0 {
		return nil, errors.New("the sequence is empty")
	}
	probe := map[string]any{"cmd": "sequence", "op": "compile", "offset": total, "total": total, "line_offset": src.LineOffset}
	if dryRun {
		probe["dry_run"] = true
	}
	size, err := sensors.ChunkSize(probe, sensors.MaxCommandBytes-sensors.CommandReserveBytes)
	if err != nil {
		return nil, err
	}
	var reqs []map[string]any
	for off := 0; off < total; {
		end := min(off+size, total)
		req := map[string]any{"cmd": "sequence", "op": "compile", "offset": off, "total": total,
			"line_offset": src.LineOffset, "data_b64": b64(data[off:end])}
		if dryRun {
			req["dry_run"] = true
		}
		reqs = append(reqs, req)
		off = end
	}
	return reqs, nil
}

// Compile uploads src and has the pod compile it. With dryRun the pod keeps nothing.
func Compile(ctx context.Context, c Commander, src *Source, dryRun bool) (*CompileInfo, error) {
	reqs, err := CompileRequests(src, dryRun)
	if err != nil {
		return nil, err
	}
	var last map[string]json.RawMessage
	for _, req := range reqs {
		if last, err = call(ctx, c, req); err != nil {
			return nil, err
		}
	}
	var info CompileInfo
	b, _ := json.Marshal(last)
	if err := json.Unmarshal(b, &info); err != nil {
		return nil, fmt.Errorf("unexpected compile reply: %w", err)
	}
	if !info.Compiled {
		return nil, errors.New("the pod did not finish compiling: the last chunk did not complete the source")
	}
	return &info, nil
}

// RunOptions is one run.
type RunOptions struct {
	Args     map[string]any // the sequence's parameters
	Wiring   map[string]any // name to LA channel; nil: the pod uses its stored default profile
	Capture  *CaptureOption // record the pins during the run (the capture option); nil: none
	TimeoutS float64        // the pod stops the run after this long (0: the pod's default, 60 s)
	// The timing options (firmware API.md "Timing levels"); the zero value sends none.
	Require      string // "bounded": refuse the run when a body step would run best effort
	TriggerOut   string // a pin: a 1 us pulse at t0
	MarkSteps    string // a pin: toggles with every body step
	AllowOverlap bool   // schedule conflicts run, and the later step is marked
	// start_on (firmware API.md "Waiting for an edge"): t0 is an edge on a pin. StartOn is nil for none.
	StartOn        *StartOn
	StartTimeoutMS int // how long to wait for the edge (0: the pod's default, 10 s)
	// The safety options (firmware API.md "Safety"; features revision 36, sequence_safety).
	SafeStateOn   string        // "emergency" (the pod's default) or "any_fault"
	LinkTimeoutMS *int          // the heartbeat: 0 off, else 200 to 600000; nil sends none (the pod's default: off)
	MaxMisses     *int          // timing miss MaxMisses + 1 stops the body and trips safe_state
	MissIgnore    []int         // steps whose misses do not count
	ProgHash      string        // the program this client compiled (CompileInfo.ProgHash); "" names none
	Async         bool          // start, then poll; needs a Commander that keeps one connection
	Poll          time.Duration // status poll interval of an async run (default 100 ms)
	// Interrupt delivers Ctrl-C: the run is aborted (the pod runs finally) and its result read.
	// A second delivery stops waiting for it.
	Interrupt <-chan struct{}
}

// HasTiming says a timing option is set: the pod needs the sequence_timing feature (a pod without
// it would run the program and ignore the option).
func (o RunOptions) HasTiming() bool { return len(o.timingFields()) > 0 }

func (o RunOptions) timingFields() map[string]any {
	m := map[string]any{}
	if o.Require != "" {
		m["require"] = o.Require
	}
	if o.TriggerOut != "" {
		m["trigger_out"] = o.TriggerOut
	}
	if o.MarkSteps != "" {
		m["mark_steps"] = o.MarkSteps
	}
	if o.AllowOverlap {
		m["allow_overlap"] = true
	}
	return m
}

// HasSafety says a safety option is set: the pod needs the sequence_safety feature.
func (o RunOptions) HasSafety() bool {
	return o.SafeStateOn != "" || o.LinkTimeoutMS != nil || o.MaxMisses != nil || len(o.MissIgnore) > 0
}

// Link timeouts of an async run that sets none (the SDK's defaults): the heartbeat is the status poll, so
// over embeddedci.com, where a poll takes longer, it is longer.
const (
	LinkTimeoutLocalMS = 2000
	LinkTimeoutCloudMS = 10000
)

// StartOn is the start_on run option: the run is prepared and armed, then t0 is this edge.
type StartOn struct {
	LA   string // a pin: LA6 or a wiring name
	Edge string // rising, falling or edge (either)
}

// ParseStartOn reads --start-on's value: PIN or PIN:EDGE, where PIN is an LA channel number, LA<n> or a
// wiring name and EDGE is rising (the default), falling or edge.
func ParseStartOn(v string) (*StartOn, error) {
	v = strings.TrimSpace(v)
	pin, edge := v, "rising"
	if i := strings.LastIndex(v, ":"); i >= 0 {
		pin, edge = strings.TrimSpace(v[:i]), strings.ToLower(strings.TrimSpace(v[i+1:]))
	}
	switch edge {
	case "rising", "falling", "edge":
	default:
		return nil, fmt.Errorf("--start-on edge is rising, falling or edge, not %q", edge)
	}
	if pin == "" || strings.ContainsAny(pin, " \t\"") {
		return nil, fmt.Errorf("--start-on takes a pin and an optional edge, such as 6, LA6:falling or TRIG:edge, not %q", v)
	}
	if n, err := strconv.Atoi(pin); err == nil {
		if n < 1 || n > 14 {
			return nil, fmt.Errorf("--start-on: LA channel %d is not 1 to 14", n)
		}
		pin = "LA" + pin
	}
	return &StartOn{LA: pin, Edge: edge}, nil
}

// HasWait says an edge-wait option is set: the pod needs the sequence_wait feature.
func (o RunOptions) HasWait() bool { return o.StartOn != nil }

// Outcome is a finished run.
type Outcome struct {
	Result      *Result
	Raw         json.RawMessage // the result JSON as the pod sent it
	Interrupted bool            // the run was aborted by Interrupt
	// RanToEnd: Interrupt was delivered but the pod finished the run on its own (firmware that does not
	// stop a synchronous run when its connection closes; an --async run can always be stopped).
	RanToEnd bool
}

const (
	// abortWait is how long to wait for a run to wind down after an abort.
	abortWait = 30 * time.Second
	// slack is added to the run's own timeout for the round trips around it.
	slack          = 15 * time.Second
	defaultTimeout = 60 * time.Second
)

type runner struct {
	c Commander
	o RunOptions
}

// Run runs the compiled program on the pod and returns its result.
func Run(ctx context.Context, c Commander, o RunOptions) (*Outcome, error) {
	if o.Poll <= 0 {
		o.Poll = 100 * time.Millisecond
	}
	// The poll is the heartbeat of --link-timeout: keep it under a quarter of it, as the SDK does.
	if o.LinkTimeoutMS != nil && *o.LinkTimeoutMS > 0 && o.Poll > time.Duration(*o.LinkTimeoutMS)*time.Millisecond/4 {
		o.Poll = time.Duration(*o.LinkTimeoutMS) * time.Millisecond / 4
	}
	r := &runner{c: c, o: o}
	req := map[string]any{"op": "run"}
	if len(o.Args) > 0 {
		req["args"] = o.Args
	}
	if len(o.Wiring) > 0 {
		req["wiring"] = o.Wiring
	}
	if o.TimeoutS > 0 {
		req["timeout_s"] = o.TimeoutS
	}
	for k, v := range o.timingFields() {
		req[k] = v
	}
	if o.StartOn != nil {
		req["start_on"] = map[string]any{"la": o.StartOn.LA, "edge": o.StartOn.Edge}
		if o.StartTimeoutMS > 0 {
			req["start_timeout_ms"] = o.StartTimeoutMS
		}
	}
	if o.SafeStateOn != "" {
		req["safe_state_on"] = o.SafeStateOn
	}
	if o.LinkTimeoutMS != nil {
		req["link_timeout_ms"] = *o.LinkTimeoutMS
	}
	if o.MaxMisses != nil {
		req["max_misses"] = *o.MaxMisses
	}
	if len(o.MissIgnore) > 0 {
		req["miss_ignore"] = o.MissIgnore
	}
	if o.ProgHash != "" {
		req["prog_hash"] = o.ProgHash
	}
	if o.Capture != nil {
		req["capture"] = o.Capture.JSON()
	}
	limit := defaultTimeout
	if o.TimeoutS > 0 {
		limit = time.Duration(o.TimeoutS * float64(time.Second))
	}
	limit += slack
	if o.StartOn != nil { // timeout_s counts from the wait for the edge; the wait itself comes before it
		start := 10 * time.Second
		if o.StartTimeoutMS > 0 {
			start = time.Duration(o.StartTimeoutMS) * time.Millisecond
		}
		limit += start
	}
	if o.Async {
		req["async"] = true
		return r.async(ctx, req, limit)
	}
	return r.sync(ctx, req, limit)
}

type runReply struct {
	RunID  uint64 `json:"run_id"`
	Status string `json:"status"`
	Total  int    `json:"total"`
	Offset int    `json:"offset"`
	// Data is the JSON string of a result slice, undecoded: the pod cuts the text at a byte count, so a
	// slice can end inside a character, and Go's decoder would turn those bytes into U+FFFD (3 bytes).
	Data json.RawMessage `json:"data"`
}

// dataBytes is the slice's text exactly as the pod cut it.
func (r *runReply) dataBytes() ([]byte, error) {
	if len(r.Data) == 0 || string(r.Data) == "null" {
		return nil, nil
	}
	return unquoteBytes(r.Data)
}

// unquoteBytes reads a JSON string literal into bytes without checking them for UTF-8: bytes of a
// character the pod cut in two are kept as they are, so the next slice completes them.
func unquoteBytes(raw []byte) ([]byte, error) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, fmt.Errorf("the result slice is not a string: %.40s", raw)
	}
	in := raw[1 : len(raw)-1]
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(in) {
			return nil, errors.New("the result slice ends in a backslash")
		}
		switch in[i] {
		case '"', '\\', '/':
			out = append(out, in[i])
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			if i+4 >= len(in) {
				return nil, errors.New("the result slice has a short \\u escape")
			}
			n, err := strconv.ParseUint(string(in[i+1:i+5]), 16, 32)
			if err != nil {
				return nil, fmt.Errorf("the result slice has a bad \\u escape: %w", err)
			}
			i += 4
			r := rune(n)
			if r >= 0xD800 && r < 0xDC00 && i+6 < len(in) && in[i+1] == '\\' && in[i+2] == 'u' {
				if lo, err := strconv.ParseUint(string(in[i+3:i+7]), 16, 32); err == nil && lo >= 0xDC00 && lo < 0xE000 {
					r = 0x10000 + (r-0xD800)<<10 + (rune(lo) - 0xDC00)
					i += 6
				}
			}
			out = utf8.AppendRune(out, r)
		default:
			return nil, fmt.Errorf("the result slice has a bad escape \\%c", in[i])
		}
	}
	return out, nil
}

func decode(m map[string]json.RawMessage, into any) error {
	b, _ := json.Marshal(m)
	return json.Unmarshal(b, into)
}

func (r *runner) sync(ctx context.Context, req map[string]any, limit time.Duration) (*Outcome, error) {
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	type res struct {
		m   map[string]json.RawMessage
		err error
	}
	done := make(chan res, 1)
	go func() { m, err := call(cctx, r.c, req); done <- res{m, err} }()
	select {
	case d := <-done:
		if d.err != nil {
			return nil, d.err
		}
		var rep runReply
		if err := decode(d.m, &rep); err != nil {
			return nil, fmt.Errorf("unexpected run reply: %w", err)
		}
		return r.collect(ctx, rep.RunID, &rep, false)
	case <-r.o.Interrupt:
		// Dropping the command's connection tells the pod's connection loop to abort; the abort
		// command is for the transports that keep running (embeddedci.com).
		cancel()
		<-done
		return r.abortAndCollect(0)
	}
}

func (r *runner) async(ctx context.Context, req map[string]any, limit time.Duration) (*Outcome, error) {
	m, err := call(ctx, r.c, req)
	if err != nil {
		return nil, err
	}
	var rep struct {
		Started bool   `json:"started"`
		RunID   uint64 `json:"run_id"`
	}
	if err := decode(m, &rep); err != nil || !rep.Started {
		return nil, fmt.Errorf("the pod did not start the run: %v", m)
	}
	deadline := time.Now().Add(limit)
	for {
		select {
		case <-r.o.Interrupt:
			return r.abortAndCollect(rep.RunID)
		case <-time.After(r.o.Poll):
		}
		st, err := r.status(ctx, rep.RunID)
		if err != nil {
			if r.o.SafeStateOn != "" || r.o.LinkTimeoutMS != nil {
				err = fmt.Errorf("%w (run %d: the pod trips its safe_state and finally blocks itself when it loses this connection)", err, rep.RunID)
			}
			return nil, err
		}
		if st.Done {
			return r.collect(ctx, rep.RunID, nil, false)
		}
		if time.Now().After(deadline) {
			_, _ = call(ctx, r.c, map[string]any{"op": "abort", "run_id": rep.RunID})
			return nil, fmt.Errorf("run %d is still going %s after its timeout; it was told to abort: read it with the result command", rep.RunID, slack)
		}
	}
}

type statusReply struct {
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	RunID   uint64 `json:"run_id"`
	Status  string `json:"status"`
}

func (r *runner) status(ctx context.Context, runID uint64) (*statusReply, error) {
	req := map[string]any{"op": "status"}
	if runID != 0 {
		req["run_id"] = runID
	}
	m, err := call(ctx, r.c, req)
	if err != nil {
		return nil, err
	}
	var st statusReply
	if err := decode(m, &st); err != nil {
		return nil, fmt.Errorf("unexpected status reply: %w", err)
	}
	return &st, nil
}

// abortAndCollect aborts the run (runID 0: the latest) and waits for it to wind down, then reads
// its result.
func (r *runner) abortAndCollect(runID uint64) (*Outcome, error) {
	ctx, cancel := context.WithTimeout(context.Background(), abortWait)
	defer cancel()
	go func() {
		select {
		case <-r.o.Interrupt: // a second Ctrl-C
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		abort := map[string]any{"op": "abort"}
		if runID != 0 {
			abort["run_id"] = runID
		}
		_, _ = call(ctx, r.c, abort)
		st, err := r.status(ctx, runID)
		if err == nil && st.Done {
			if runID == 0 {
				runID = st.RunID
			}
			out, err := r.collect(ctx, runID, nil, true)
			return out, err
		}
		if err == nil && runID == 0 && st.RunID != 0 {
			runID = st.RunID
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the pod did not finish the aborted run within %s: it may still be running its finally block (benchpod status shows the pod)", abortWait)
		case <-time.After(r.o.Poll):
		}
	}
}

// collect reads the whole result JSON: first is the first slice a sync run returned, else it is
// fetched from offset 0.
func (r *runner) collect(ctx context.Context, runID uint64, first *runReply, interrupted bool) (*Outcome, error) {
	var buf []byte
	total := -1
	if first != nil {
		if first.Offset != 0 {
			return nil, fmt.Errorf("the first result slice starts at byte %d, not 0", first.Offset)
		}
		b, err := first.dataBytes()
		if err != nil {
			return nil, err
		}
		buf, total = b, first.Total
	}
	for total < 0 || len(buf) < total {
		m, err := call(ctx, r.c, map[string]any{"op": "result", "run_id": runID, "offset": len(buf)})
		if err != nil {
			return nil, fmt.Errorf("reading the result of run %d: %w", runID, err)
		}
		var s runReply
		if err := decode(m, &s); err != nil {
			return nil, fmt.Errorf("unexpected result reply: %w", err)
		}
		if s.Offset != len(buf) {
			return nil, fmt.Errorf("result slice at byte %d, wanted %d", s.Offset, len(buf))
		}
		data, err := s.dataBytes()
		if err != nil {
			return nil, err
		}
		if len(data) == 0 && s.Total > len(buf) {
			return nil, fmt.Errorf("the pod sent an empty slice at byte %d of %d", len(buf), s.Total)
		}
		buf = append(buf, data...)
		total = s.Total
	}
	if len(buf) != total {
		return nil, fmt.Errorf("the result is %d bytes, the pod said %d", len(buf), total)
	}
	res, err := ParseResult(buf)
	if err != nil {
		return nil, err
	}
	// Only a result the pod marks aborted was stopped: a sync run on firmware without link-loss handling
	// goes on to its end after the connection is gone, and its result says done (or failed).
	stopped := interrupted && res.Status == "aborted"
	return &Outcome{Result: res, Raw: buf, Interrupted: stopped, RanToEnd: interrupted && !stopped}, nil
}

// Location is where in the source a pod refusal points.
type Location struct {
	Code    string
	Line    int // file line; 0 when the refusal names none
	Col     int
	Step    int // -1 when none
	Message string
	Fix     string
}

// IsCompileError says the code is one the compiler or the run's preparation gives for the source
// itself (BP0097 to BP0104, and BP0110, BP0111, BP0114 and BP0115, the schedule check, the required timing
// level, a resource two tasks share and a monitor that cannot run): a mistake in the sequence, not a pod or run state.
func (l Location) IsCompileError() bool {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(l.Code), "BP"))
	return err == nil && (n >= 97 && n <= 104 || n == 110 || n == 111 || n == 114 || n == 115)
}

func argInt(args map[string]any, key string) (int, bool) {
	switch v := args[key].(type) {
	case float64:
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		return int(n), err == nil
	case int:
		return v, true
	case string:
		n, err := strconv.Atoi(v)
		return n, err == nil
	}
	return 0, false
}

// Locate reads a pod refusal for its source position, message and fix. ok is false for an error
// that is not a refusal, or a refusal that names no line and is not a source error.
func Locate(err error) (Location, bool) {
	pe, ok := tcpclient.AsPodError(err)
	if !ok {
		return Location{}, false
	}
	l := Location{Code: strings.ToUpper(pe.Code), Step: -1}
	l.Line, _ = argInt(pe.Args, "line")
	l.Col, _ = argInt(pe.Args, "col")
	if s, ok := argInt(pe.Args, "step"); ok {
		l.Step = s
	}
	for _, k := range []string{"message", "detail"} {
		if s, _ := pe.Args[k].(string); strings.TrimSpace(s) != "" {
			l.Message = strings.TrimSpace(s)
			break
		}
	}
	// The schedule and level refusals name the steps in their message (the detail only says why).
	if e, ok := errcatalog.Lookup(pe.Code); ok && isTimingCode(l.Code) {
		l.Message = strings.TrimSpace(errcatalog.Fill(e.Message, pe.Args))
	}
	if l.Message == "" {
		l.Message = strings.TrimSpace(pe.Reason)
	}
	if s, _ := pe.Args["fix"].(string); strings.TrimSpace(s) != "" {
		l.Fix = strings.TrimSpace(s)
	} else if e, ok := errcatalog.Lookup(pe.Code); ok {
		l.Fix = strings.TrimSpace(errcatalog.Fill(e.Fix["cli"], pe.Args))
	}
	l.Fix = ArgHint(l.Message, l.Fix)
	if l.Line == 0 && !l.IsCompileError() {
		return Location{}, false
	}
	return l, true
}

func isTimingCode(code string) bool { return code == "BP0110" || code == "BP0111" }

// Format is the error as "file:LINE:COL: message" and the fix on the next line.
func (l Location) Format(file string) string {
	var b strings.Builder
	b.WriteString(file)
	if l.Line > 0 {
		fmt.Fprintf(&b, ":%d", l.Line)
		if l.Col > 0 {
			fmt.Fprintf(&b, ":%d", l.Col)
		}
	}
	fmt.Fprintf(&b, ": %s (%s)", PodWords(l.Message), l.Code)
	if l.Fix != "" {
		fmt.Fprintf(&b, "\n  fix: %s", PodWords(l.Fix))
	}
	return b.String()
}
