package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

const seqSafetyFile = `from embeddedci import on_pod

@on_pod
def charge(bp):
    with setup():
        bp.power_on("5v")
    with safe_state():
        bp.gpio("CHG_EN").low()
    try:
        monitor(bp.gpio("ESTOP").read() == 0, every=100 * us, on_fail="safe_state", name="estop")
        bp.gpio("CHG_EN").high(max_duration=50 * ms)
        sleep(40 * ms)
    finally:
        bp.power_off("5v")
`

const seqSafetyResult = `{"ok":false,"run_id":9,"status":"failed","value":null,"steps":[` +
	`{"i":0,"line":12,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"ok":true,"ran":true,"level":"bounded"},` +
	`{"i":1,"line":8,"cmd":"gpio","sec":"safe_state","planned_us":0,"issued_us":1244,"end_us":1280,"ok":true,"ran":true,"level":"bounded"}],` +
	`"faults":[{"cat":"monitor","step":-1,"line":10,"message":"monitor estop saw ESTOP high"},` +
	`{"cat":"max_duration","step":0,"line":12,"message":"LA13 held past 50 ms"},` +
	`{"cat":"connection","step":-1,"line":0,"message":"the link was lost"}],"checks":[],` +
	`"timing":{"bounded_steps":2,"hard_steps":1,"max_late_us":3,"max_late_step":0,"max_masked_ns":900,"max_post_ns":0,` +
	`"fpga":{"clk_hz":24000000,"t0_ts":1,"ppm":3.5,"lead_min_ns":4200,"lead_min_step":0,"broken":{"off_plan":1,"flags":0,"not_applied":0,"failed":0,"off_max_ns":120}},` +
	`"misses":2,"max_misses":3,"load_pct":12.5,"monitor_ns":310000,"yields":4,` +
	`"yield":{"tick":4,"mon_sleep":9,"served":6,"busy":1,"busy_kind":15,"serve_max_ns":330000}},` +
	`"monitors":[{"m":0,"name":"estop","line":10,"every_us":100,"on_fail":"safe_state","confirm":2,"start_us":0,"end_us":41250,"samples":412,"violations":2,` +
	`"read_errors":0,"first_violation_us":41200.5,"first_value":[1],"min":[0],"max":[1],"max_gap_us":450,"slipped":3,"max_slip_us":38,"tripped":true,"reaction_us":44}],` +
	`"safe_state":{"reason":"monitor","monitor":0,"trigger_us":41250,"first_effect_us":41294,"reaction_us":44,"ok":false,"failed_steps":1,"ignored":2},` +
	`"link":{"timeout_ms":2000,"last_seen_us":40100,"lost":"timeout","lost_us":42100},` +
	`"max_duration":[{"i":0,"line":12,"output":"LA13","limit_us":50000,"set_us":1000,"reset_us":51000,"late_us":13,"expired":true,"at_run_end":false,"reset_ok":true}]}`

func TestSeqResultShowsTheSafetySections(t *testing.T) {
	r, err := seq.ParseResult([]byte(seqSafetyResult))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r.Render(&out, "charge.py", "pod", false)
	text := out.String()
	for _, want := range []string{
		"monitors:", "estop", "safe_state", "confirm 2", "3 slipped (max 38 us)", "tripped, reaction 44 us", "41.200 ms",
		"safe_state: ran (monitor 0), trigger 41.250 ms, first effect 41.294 ms, reaction 44 us, 1 step failed, 2 later trips ignored",
		"link: timeout 2000 ms, last command seen 40.100 ms, LOST (timeout) at 42.100 ms",
		"max_duration:", "LA13", "50.000 ms", "expired",
		"run health: 2 misses (max_misses 3), pod load 12.5 %, monitors used 310.0 us",
		"yield: 4 ticks, 9 monitor sleeps, 6 answered during the run, 1 commands waited (kind 15), longest answer 330.0 us",
		"hard lead: at least 4.2 us from reaching a step to its edge (step 0)",
		"hard steps off their plan: 1 off plan (up to 120 ns)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	// A bench-owned fault (the safe state's own step, the link) is an error; the DUT's alone is a failure.
	if v, _ := r.Verdict(); v != "error" {
		t.Errorf("verdict = %s, want error (connection fault)", v)
	}
	r2, _ := seq.ParseResult([]byte(`{"ok":false,"status":"failed","steps":[],"checks":[],"faults":[` +
		`{"cat":"monitor","step":-1,"message":"m"},{"cat":"max_duration","step":0,"message":"d"}]}`))
	if v, _ := r2.Verdict(); v != "failed" {
		t.Errorf("monitor and max_duration faults give %s, want failed", v)
	}
	r3, _ := seq.ParseResult([]byte(`{"ok":false,"status":"failed","steps":[],"checks":[],"faults":[{"cat":"safe_state","step":1,"message":"s"}]}`))
	if v, _ := r3.Verdict(); v != "error" {
		t.Errorf("a failed safe_state step gives %s, want error", v)
	}
	r4, _ := seq.ParseResult([]byte(`{"ok":true,"status":"done","steps":[],"checks":[],"faults":[{"cat":"timing","step":1,"message":"late","max_misses_exceeded":true}]}`))
	if v, _ := r4.Verdict(); v == "passed" {
		t.Error("the miss after max_misses must fail the run")
	}
	r5, _ := seq.ParseResult([]byte(`{"ok":true,"status":"done","steps":[],"checks":[],"faults":[{"cat":"timing","step":1,"message":"gap","monitor_gap":true}]}`))
	if v, _ := r5.Verdict(); v != "passed" {
		t.Errorf("a monitor_gap warning gives %s, want passed", v)
	}
}

func TestSeqJSONKeepsTheSafetySections(t *testing.T) {
	r, _ := seq.ParseResult([]byte(seqSafetyResult))
	got := seqJSON(&seq.Outcome{Result: r, Raw: json.RawMessage(seqSafetyResult)}, false)
	for _, k := range []string{`"monitors"`, `"safe_state":{`, `"link":{`, `"max_duration":[`, `"lead_min_ns"`, `"yield":{`, `"broken"`} {
		if !strings.Contains(got, k) {
			t.Errorf("JSON lacks %s", k)
		}
	}
}

// safetyFake is a pod with the safety feature: it records the run requests and can refuse the first run's
// prog_hash (another client compiled meanwhile).
type safetyFake struct {
	status     string
	src        []byte
	hash       string
	compiles   int
	runs       []map[string]any
	noProgramN int // the first N runs answer BP0106
	pollsLeft  int
	noHash     bool // firmware without sequence_safety sends no prog_hash
}

func (f *safetyFake) Command(_ context.Context, req map[string]any) (json.RawMessage, error) {
	if req["cmd"] == "status" {
		if f.status == "" {
			return nil, fmt.Errorf("no status")
		}
		return json.RawMessage(f.status), nil
	}
	switch req["op"] {
	case "compile":
		raw, _ := base64.StdEncoding.DecodeString(req["data_b64"].(string))
		f.src = append(f.src, raw...)
		if len(f.src) < req["total"].(int) {
			return json.RawMessage(`{"compiled":false}`), nil
		}
		f.src = nil
		f.compiles++
		f.hash = fmt.Sprintf("00000000000000%02d", f.compiles)
		if f.noHash {
			return json.RawMessage(`{"compiled":true,"prog_bytes":64,"steps":2,"params":[]}`), nil
		}
		return json.RawMessage(`{"compiled":true,"prog_bytes":64,"steps":2,"params":[],"prog_hash":"` + f.hash + `"}`), nil
	case "run":
		f.runs = append(f.runs, req)
		if f.noProgramN > 0 {
			f.noProgramN--
			return nil, tcpclient.RefusalError("no program", "BP0106", nil)
		}
		if req["async"] == true {
			f.pollsLeft = 1
			return json.RawMessage(`{"started":true,"run_id":7,"status":"running"}`), nil
		}
		return seqSlice(seqResult, 0), nil
	case "status":
		done := f.pollsLeft == 0
		f.pollsLeft--
		return json.RawMessage(fmt.Sprintf(`{"running":%t,"done":%t,"run_id":7,"status":"done"}`, !done, done)), nil
	case "result":
		return seqSlice(seqResult, req["offset"].(int)), nil
	}
	return nil, fmt.Errorf("op %v", req["op"])
}

func useSafetyFake(t *testing.T, f *safetyFake) {
	t.Helper()
	saved := seqOpen
	t.Cleanup(func() { seqOpen = saved })
	seqOpen = func(*globalFlags, string, bool) (seq.Commander, string, func(), error) {
		return f, "benchpod-30a9f1", func() {}, nil
	}
}

func lastSafetyRun(t *testing.T, f *safetyFake) map[string]any {
	t.Helper()
	if len(f.runs) == 0 {
		t.Fatal("no run request was sent")
	}
	return f.runs[len(f.runs)-1]
}

func TestSeqRunSendsTheSafetyOptionsAndProgHash(t *testing.T) {
	f := &safetyFake{status: `{"features_rev":36}`}
	useSafetyFake(t, f)
	p := writeSeqFile(t, seqSafetyFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::charge", seqRunFlags{verbose: true, async: true, safeStateOn: "any_fault"}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	req := lastSafetyRun(t, f)
	if req["safe_state_on"] != "any_fault" {
		t.Errorf("safe_state_on = %v", req["safe_state_on"])
	}
	if req["link_timeout_ms"] != 2000 {
		t.Errorf("an async LAN run has the 2 s heartbeat by default, got %v", req["link_timeout_ms"])
	}
	if req["prog_hash"] != f.hash || f.hash == "" {
		t.Errorf("prog_hash = %v, want %q", req["prog_hash"], f.hash)
	}
	// explicit link timeout, including 0 (off)
	for _, d := range []struct {
		flags seqRunFlags
		want  any
	}{
		{seqRunFlags{verbose: true, async: true, linkTimeoutSet: true, linkTimeout: 500 * 1e6}, 500},
		{seqRunFlags{verbose: true, async: true, linkTimeoutSet: true}, 0},
	} {
		if err := runSeqRun(&globalFlags{}, p+"::charge", d.flags, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
			t.Fatal(err)
		}
		if got := lastSafetyRun(t, f)["link_timeout_ms"]; got != d.want {
			t.Errorf("link_timeout_ms = %v, want %v", got, d.want)
		}
	}
	// a sync run has no heartbeat unless it is asked for (and then it is refused: nothing would feed it)
	if err := runSeqRun(&globalFlags{}, p+"::charge", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := lastSafetyRun(t, f)["link_timeout_ms"]; ok {
		t.Error("a sync run must not get a link timeout")
	}
	err := runSeqRun(&globalFlags{}, p+"::charge", seqRunFlags{verbose: true, linkTimeoutSet: true, linkTimeout: 2 * 1e9}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, ok := err.(*usageError); !ok || !strings.Contains(err.Error(), "--async") {
		t.Errorf("--link-timeout without --async: %v", err)
	}
	err = runSeqRun(&globalFlags{}, p+"::charge", seqRunFlags{verbose: true, async: true, linkTimeoutSet: true, linkTimeout: 100 * 1e6}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, ok := err.(*usageError); !ok {
		t.Errorf("--link-timeout 100ms: %v", err)
	}
	err = runSeqRun(&globalFlags{}, p+"::charge", seqRunFlags{verbose: true, safeStateOn: "always"}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, ok := err.(*usageError); !ok {
		t.Errorf("--safe-state-on always: %v", err)
	}
}

func TestSeqRunWithoutTheFeature(t *testing.T) {
	p := writeSeqFile(t, seqSafetyFile)
	f := &safetyFake{status: `{"features_rev":35}`, noHash: true}
	useSafetyFake(t, f)
	// the source uses safe_state, monitor and max_duration
	err := runSeqRun(&globalFlags{}, p+"::charge", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, ok := err.(*updatePodError); !ok {
		t.Fatalf("a program with safe_state on a rev 35 pod: %v", err)
	}
	if f.compiles != 0 || len(f.runs) != 0 {
		t.Error("nothing is sent to a pod without the feature")
	}
	// a plain program with --safe-state-on
	plain := writeSeqFile(t, seqPulseFile)
	err = runSeqRun(&globalFlags{}, plain+"::pulse", seqRunFlags{verbose: true, safeStateOn: "any_fault"}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, ok := err.(*updatePodError); !ok {
		t.Fatalf("--safe-state-on on a rev 35 pod: %v", err)
	}
	// a plain async run on that pod sends no heartbeat (the pod would ignore it, and the SDK sends none either)
	if err := runSeqRun(&globalFlags{}, plain+"::pulse", seqRunFlags{verbose: true, async: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := lastSafetyRun(t, f)["link_timeout_ms"]; ok {
		t.Error("no link_timeout_ms for a pod without sequence_safety")
	}
	if _, ok := lastSafetyRun(t, f)["prog_hash"]; ok {
		t.Error("no prog_hash when the pod sent none")
	}
}

func TestSeqRunRecompilesOnBP0106(t *testing.T) {
	f := &safetyFake{status: `{"features_rev":36}`, noProgramN: 1}
	useSafetyFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if f.compiles != 2 || len(f.runs) != 2 {
		t.Fatalf("compiles %d, runs %d: want a second compile and run", f.compiles, len(f.runs))
	}
	if f.runs[0]["prog_hash"] == f.runs[1]["prog_hash"] {
		t.Error("the second run must name the new program")
	}
	// it asks only once
	g := &safetyFake{status: `{"features_rev":36}`, noProgramN: 5}
	useSafetyFake(t, g)
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err == nil {
		t.Fatal("a pod that keeps refusing is an error")
	}
	if len(g.runs) != 2 {
		t.Errorf("runs = %d, want 2", len(g.runs))
	}
}

func TestSeqPollIsAQuarterOfTheLinkTimeoutAtMost(t *testing.T) {
	f := &safetyFake{status: `{"features_rev":36}`}
	ms := 200
	o := seq.RunOptions{Async: true, LinkTimeoutMS: &ms, Poll: 1e9}
	if _, err := seq.Run(context.Background(), f, o); err != nil {
		t.Fatal(err)
	}
	if lastSafetyRun(t, f)["link_timeout_ms"] != 200 {
		t.Error("link_timeout_ms not sent")
	}
}

func TestUsesSafety(t *testing.T) {
	for src, want := range map[string]string{
		"with safe_state():\n  pass":            "`with safe_state():`",
		"monitor(bp.gpio(1).read() == 0)":       "`monitor(...)`",
		"bp.gpio(1).high(max_duration=5 * ms)":  "`max_duration=`",
		"bp.gpio(1).high()\nsleep(1 * ms)":      "",
		"# the monitor of the old version\nx=1": "",
	} {
		if got := usesSafety(src); got != want {
			t.Errorf("usesSafety(%q) = %q, want %q", src, got, want)
		}
	}
}
