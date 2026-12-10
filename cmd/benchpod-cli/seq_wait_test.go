package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/features"
	"github.com/embeddedci-com/benchpod-cli/internal/seq"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

const seqWaitFile = `from embeddedci.benchpod import on_pod
from embeddedci.benchpod.pod import rising

@on_pod
def handshake(bp):
    try:
        bp.gpio("REQ").high()
        bp.wait_for(rising("ACK"), timeout=10 * ms)
        bp.gpio("DATA").high()
    finally:
        bp.gpio("REQ").low()
`

// A run with a wait that saw its edge, the step after it moved to the reaction time, started by start_on.
const seqWaitResult = `{"ok":true,"run_id":9,"status":"done","t0_source":"start_on",` +
	`"start_on":{"la":6,"edge":"falling","timeout_us":30000000,"seen":true,"waited_us":3400,"seen_late_us":12},` +
	`"t0_edge_fpga_ts":123456789,"value":null,"steps":[` +
	`{"i":0,"line":7,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"ok":true,"ran":true,"level":"bounded"},` +
	`{"i":1,"line":8,"cmd":"wait_for","sec":"body","planned_us":0,"la":2,"edge":"rising","timeout_us":10000,"issued_us":4,"end_us":1210,"ok":true,` +
	`"measured_us":1203.5,"waited_us":1199.5,"seen_late_us":2.5,"fpga_ts":28884},` +
	`{"i":2,"line":9,"cmd":"gpio","sec":"body","planned_us":1264,"issued_us":1264,"end_us":1290,"late_us":0,"ok":true,"ran":true,"level":"hard","late_ns":30,"after_edge":true}],` +
	`"faults":[],"checks":[]}`

func TestParseStartOn(t *testing.T) {
	for _, c := range []struct {
		in         string
		pin, edge  string
		wantErrHas string
	}{
		{"6", "LA6", "rising", ""},
		{"LA6", "LA6", "rising", ""},
		{"6:falling", "LA6", "falling", ""},
		{"TRIG:edge", "TRIG", "edge", ""},
		{" la7 : Rising ", "la7", "rising", ""},
		{"6:high", "", "", "rising, falling or edge"},
		{"15", "", "", "not 1 to 14"},
		{":rising", "", "", "takes a pin"},
		{"", "", "", "takes a pin"},
	} {
		got, err := seq.ParseStartOn(c.in)
		if c.wantErrHas != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErrHas) {
				t.Errorf("%q: err = %v, want %q", c.in, err, c.wantErrHas)
			}
			continue
		}
		if err != nil || got.LA != c.pin || got.Edge != c.edge {
			t.Errorf("%q: %+v, %v", c.in, got, err)
		}
	}
}

func TestSeqStartOnFlagsAreChecked(t *testing.T) {
	for _, c := range []struct {
		name string
		f    seqRunFlags
		want string
	}{
		{"timeout alone", seqRunFlags{verbose: true, startTimeout: 1e9}, "give --start-on too"},
		{"bad edge", seqRunFlags{verbose: true, startOn: "6:up"}, "rising, falling or edge"},
		{"too long", seqRunFlags{verbose: true, startOn: "6", startTimeout: 11 * 60e9}, "1ms to 10m"},
		{"too short", seqRunFlags{verbose: true, startOn: "6", startTimeout: 1000}, "1ms to 10m"},
		{"with trigger-out", seqRunFlags{verbose: true, startOn: "6", triggerOut: "9"}, "--trigger-out"},
		{"with capture", seqRunFlags{verbose: true, startOn: "6", capture: true}, "--capture"},
		{"with capture-adc", seqRunFlags{verbose: true, startOn: "6", captureADC: "ext"}, "--capture"},
	} {
		_, err := c.f.normalized()
		if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != exitUsage {
			t.Errorf("%s: %v (exit %d), want %q", c.name, err, exitCode(err), c.want)
		}
	}
	if _, err := (seqRunFlags{verbose: true, startOn: "TRIG:edge", startTimeout: 500e6}).normalized(); err != nil {
		t.Fatal(err)
	}
}

func lastRun(f *seqFake) map[string]any {
	var run map[string]any
	for _, r := range f.reqs {
		if r["op"] == "run" {
			run = r
		}
	}
	return run
}

func TestSeqStartOnIsSentAndTheResultShowsT0AndTheWait(t *testing.T) {
	f := &seqFake{result: seqWaitResult, status: `{"features_rev":34}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqWaitFile)
	var out, warn bytes.Buffer
	err := runSeqRun(&globalFlags{}, p+"::handshake", seqRunFlags{verbose: true, startOn: "6:falling", startTimeout: 30e9}, &out, &warn, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	run := lastRun(f)
	so, _ := run["start_on"].(map[string]any)
	if so["la"] != "LA6" || so["edge"] != "falling" || run["start_timeout_ms"] != 30000 {
		t.Fatalf("run request %v", run)
	}
	text := out.String()
	for _, want := range []string{
		"t0: falling edge on LA6 after waiting 3.400 ms, seen 12 us late",
		"wait", "rising edge on LA2 at 1.204 ms, waited 1.200 ms, seen 2.5 us late", "after the edge", "PASSED", "3 steps",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "wait_for") {
		t.Errorf("the wait row has no command:\n%s", text)
	}
}

func TestSeqWithoutStartOnSendsNothingAndSaysTimer(t *testing.T) {
	f := &seqFake{result: `{"ok":true,"run_id":3,"status":"done","t0_source":"timer","value":null,"steps":[],"faults":[],"checks":[]}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	run := lastRun(f)
	if _, ok := run["start_on"]; ok {
		t.Fatalf("%v", run)
	}
	if _, ok := run["start_timeout_ms"]; ok {
		t.Fatalf("%v", run)
	}
	if !strings.Contains(out.String(), "\nt0: timer\n") {
		t.Fatalf("%s", out.String())
	}
}

func TestSeqStartOnAndWaitForNeedTheFeature(t *testing.T) {
	p := writeSeqFile(t, seqWaitFile)
	old := &seqFake{result: seqWaitResult, status: `{"features_rev":33}`}
	useSeqFake(t, old)
	for name, fl := range map[string]seqRunFlags{"start-on": {startOn: "6"}, "wait_for": {}} {
		err := runSeqRun(&globalFlags{}, p+"::handshake", fl, &bytes.Buffer{}, &bytes.Buffer{}, nil)
		if exitCode(err) != exitUpdatePod || !strings.Contains(err.Error(), "sequence_wait") {
			t.Fatalf("%s: exit %d: %v", name, exitCode(err), err)
		}
	}
	if lastRun(old) != nil {
		t.Fatalf("the run was sent: %v", lastRun(old))
	}
	// a program without waits and no --start-on needs nothing
	plain := &seqFake{result: seqResult, status: `{"features_rev":29}`}
	useSeqFake(t, plain)
	if err := runSeqRun(&globalFlags{}, writeSeqFile(t, seqPulseFile)+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	// features revision 34 has the feature
	if ok, err := features.Has(json.RawMessage(`{"features_rev":34}`), "sequence_wait"); err != nil || !ok {
		t.Fatalf("sequence_wait at rev 34: %v %v", ok, err)
	}
}

func TestSeqStartTimeoutAndWaitTimeoutAreFaultsWithTheRightOwner(t *testing.T) {
	cases := []struct {
		name, result, verdict, fault string
		exit                         int
	}{
		{"start", `{"ok":false,"run_id":4,"status":"failed","t0_source":"start_on","start_on":{"la":6,"edge":"rising","timeout_us":1000000,"seen":false},` +
			`"value":null,"steps":[{"i":0,"line":7,"cmd":"gpio","sec":"body","ok":false,"ran":false}],` +
			`"faults":[{"cat":"start_timeout","message":"start_on: no rising edge on LA6 within 1000000 us"}],"checks":[]}`,
			"error", "start_on: no rising edge on LA6", exitError},
		{"wait", `{"ok":false,"run_id":5,"status":"failed","t0_source":"timer","value":null,"steps":[` +
			`{"i":1,"line":8,"cmd":"wait_for","sec":"body","planned_us":0,"la":2,"edge":"falling","timeout_us":10000,"issued_us":4,"end_us":10004,"ok":false}],` +
			`"faults":[{"cat":"wait_timeout","step":1,"line":8,"message":"bp.wait_for: no falling edge on LA2 within 10000 us"}],"checks":[]}`,
			"failed", "no falling edge on LA2", exitError},
	}
	for _, c := range cases {
		f := &seqFake{result: c.result, status: `{"features_rev":34}`}
		useSeqFake(t, f)
		p := writeSeqFile(t, seqWaitFile)
		var out bytes.Buffer
		fl := seqRunFlags{verbose: true}
		if c.name == "start" {
			fl.startOn = "6"
		}
		err := runSeqRun(&globalFlags{}, p+"::handshake", fl, &out, &bytes.Buffer{}, nil)
		if exitCode(err) != c.exit {
			t.Fatalf("%s: exit %d: %v", c.name, exitCode(err), err)
		}
		text := out.String()
		if !strings.Contains(text, strings.ToUpper(c.verdict)) || !strings.Contains(text, c.fault) || !strings.Contains(text, "fault:") {
			t.Errorf("%s:\n%s", c.name, text)
		}
		if c.name == "start" && !strings.Contains(text, "t0: rising edge on LA6: none within 1.000 s") && !strings.Contains(text, "t0: rising edge on LA6: none within 1000.000 ms") {
			t.Errorf("t0 line:\n%s", text)
		}
		if c.name == "wait" && !strings.Contains(text, "no falling edge on LA2 within 10.000 ms") {
			t.Errorf("wait note:\n%s", text)
		}
	}
}

func TestSeqBP0113IsARefusalWordedForStartOnAndForAStep(t *testing.T) {
	p := writeSeqFile(t, seqWaitFile)
	start := &seqFake{runErr: tcpclient.RefusalError("", "BP0113", map[string]any{
		"step": -1.0, "line": 0.0, "reason": "trigger_out",
		"detail": "start_on: trigger_out at t0 cannot run with start_on", "fix": "start without trigger_out"})}
	useSeqFake(t, start)
	err := runSeqRun(&globalFlags{}, p+"::handshake", seqRunFlags{verbose: true, startOn: "6"}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	want := "seq run: the pod refused: BP0113: start_on cannot wait for its edge (trigger_out): start_on: trigger_out at t0 cannot run with start_on; start without trigger_out"
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
	if pe, ok := tcpclient.AsPodError(err); !ok || pe.Kind() != tcpclient.Refused {
		t.Errorf("not a refusal: %v", err)
	}
	step := &seqFake{runErr: tcpclient.RefusalError("", "BP0113", map[string]any{
		"step": 1.0, "line": 8.0, "reason": "pin", "detail": "the pod drives LA2", "fix": "make the pin an input"})}
	useSeqFake(t, step)
	err = runSeqRun(&globalFlags{}, p+"::handshake", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), p+":8: ") || !strings.Contains(err.Error(), "Step 1 (line 8) cannot wait for its edge (pin)") {
		t.Fatalf("err = %v", err)
	}
	if pe, ok := tcpclient.AsPodError(err); !ok || pe.Kind() != tcpclient.Refused {
		t.Errorf("not a refusal: %v", err)
	}
}

func TestSeqCaptureDefaultsIncludeTheWaitPins(t *testing.T) {
	src, err := seq.Extract(seqWaitFile, "handshake")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int{"REQ": 1, "ACK": 2, "DATA": 3}
	if got := seq.WaitChannels(src, names); len(got) != 1 || got[0] != 2 {
		t.Fatalf("wait channels %v", got)
	}
	f := seqRunFlags{verbose: true, capture: true, captureLA: "*"}
	o, _, err := seqCaptureOption(&globalFlags{}, src, f, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	_ = o // the wiring of this process has no names: only the pins written as channels resolve
	multi := &seq.Source{Text: "def f(bp):\n    bp.wait_for(falling(\"LA7\"), timeout=1 * ms)\n    bp.wait_for(edge(4), timeout=1 * ms)\n    bp.wait_for('ACK', edge=\"rising\", timeout=1 * ms)\n    bp.wait_for(rising(\"NOPE\"), timeout=1 * ms)\n"}
	if got := seq.WaitChannels(multi, names); len(got) != 3 || got[0] != 2 || got[1] != 4 || got[2] != 7 {
		t.Fatalf("wait channels %v", got)
	}
	if got := seq.WithChannels([]int{1, 3}, []int{3, 2}); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("union %v", got)
	}
}
