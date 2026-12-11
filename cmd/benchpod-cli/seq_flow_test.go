package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
)

const seqFlowFile = `from embeddedci.benchpod import on_pod
from embeddedci.benchpod.pod import deadline

@on_pod
def ramp(bp):
    for i in range(3):
        bp.gpio("REQ").pulse(5 * us)
        sleep(10 * ms)
    with deadline(5 * ms):
        while bp.gpio("ACK").read() == 0:
            sleep(100 * us)
    bp.uart.wait_for(b"OK", timeout=1 * s)
`

// Three passes of one loop step, a deadline that ran out, a UART wait, a late decision and a truncated list.
const seqFlowResult = `{"ok":true,"run_id":5,"status":"done","value":null,"steps_cut":2,` +
	`"steps_truncated":{"dropped":900,"per_step":[{"i":1,"count":1000,"faults":0,"late_min_ns":900,"late_max_ns":4100,"late_mean_ns":2000}]},` +
	`"timing":{"bounded_steps":3,"hard_steps":0,"max_late_us":4.1,"max_late_step":1,"late_decisions":2,"late_decision_max_us":35.5},` +
	`"steps":[` +
	`{"i":1,"line":6,"cmd":"gpio","sec":"body","iter":[0],"planned_us":0,"issued_us":2,"end_us":30,"late_us":2,"ok":true,"ran":true,"level":"bounded"},` +
	`{"i":1,"line":6,"cmd":"gpio","sec":"body","iter":[1],"planned_us":10000,"issued_us":10002,"end_us":10030,"late_us":2,"ok":true,"ran":true,"level":"bounded"},` +
	`{"i":1,"line":6,"cmd":"gpio","sec":"body","iter":[2],"anchor_us":35.5,"after_decision":true,"planned_us":20000,"issued_us":20002,"end_us":20030,"late_us":2,"ok":true,"ran":true,"level":"bounded"},` +
	`{"i":4,"line":9,"cmd":"deadline","sec":"body","ok":true,"waited_us":5000,"expired":true},` +
	`{"i":6,"line":11,"cmd":"uart.wait_for","sec":"body","la":3,"edge":"uart","timeout_us":1000000,"issued_us":1,"end_us":900,"ok":true,"measured_us":850.5,"waited_us":849.5}],` +
	`"faults":[],"checks":[]}`

func TestSeqTableShowsIterationsDeadlinesWaitsAndTruncation(t *testing.T) {
	f := &seqFake{result: seqFlowResult, status: `{"features_rev":35}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqFlowFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::ramp", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"ITER", "deadline ran out, waited 5.000 ms", "UART bytes seen at 850.5 us, waited 849.5 us",
		"after a decision", "bounded: 1000 runs of 1 step", // per_step's total, not the 3 listed
		"2 occurrences at the end did not fit the reply",
		"900 occurrences are not listed", "step 1: x 1000, 0 faults, late 0.9 / 2.0 / 4.1 us",
		"late decisions: 2, worst 35.5 us",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "timeline moved 35.5") {
		t.Errorf("anchor note is noise:\n%s", text)
	}
	// rows are by time: step 6 of the first body (iter 0,1,2) come before the deadline entry
	if strings.Index(text, "10.000 ms") > strings.Index(text, "deadline ran out") {
		t.Errorf("rows not ordered by time:\n%s", text)
	}
	// a run with no loops has no ITER column
	f2 := &seqFake{result: seqWaitResult, status: `{"features_rev":35}`}
	useSeqFake(t, f2)
	var out2 bytes.Buffer
	if err := runSeqRun(&globalFlags{}, writeSeqFile(t, seqWaitFile)+"::handshake", seqRunFlags{verbose: true}, &out2, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out2.String(), "ITER") {
		t.Errorf("ITER column without loops:\n%s", out2.String())
	}
}

func TestSeqDeadlineFaultFailsTheRunAsTheDUT(t *testing.T) {
	r, err := seq.ParseResult([]byte(`{"ok":false,"status":"failed","steps":[],"checks":[],` +
		`"faults":[{"cat":"deadline","step":4,"line":9,"message":"the deadline ran out"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := r.Verdict(); v != "failed" {
		t.Fatalf("verdict %s", v)
	}
}

func TestSeqFlowAndSerialWaitsNeedTheFeature(t *testing.T) {
	f := &seqFake{result: seqFlowResult, status: `{"features_rev":34}`}
	useSeqFake(t, f)
	err := runSeqRun(&globalFlags{}, writeSeqFile(t, seqFlowFile)+"::ramp", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitUpdatePod || !strings.Contains(err.Error(), "sequence_flow") || !strings.Contains(err.Error(), "for") {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	if lastRun(f) != nil {
		t.Fatalf("the run was sent: %v", lastRun(f))
	}
	if sentCompile(f) {
		t.Fatal("the source was sent to the pod: a pod without sequence_flow would answer with its own BP0099 (exit 2), not \"update the pod\" (exit 7)")
	}
	// seq check is refused the same way, before the dry-run compile
	f = &seqFake{result: seqFlowResult, status: `{"features_rev":34}`}
	useSeqFake(t, f)
	err = runSeqCheck(&globalFlags{}, writeSeqFile(t, seqFlowFile)+"::ramp", false, &bytes.Buffer{})
	if exitCode(err) != exitUpdatePod || !strings.Contains(err.Error(), "sequence_flow") || sentCompile(f) {
		t.Fatalf("seq check: exit %d: %v (compile sent: %v)", exitCode(err), err, sentCompile(f))
	}
	for src, want := range map[string]string{
		"    with deadline(1 * ms):\n": "deadline", "    bp.uart.wait_for(b'x', timeout=1)\n": "uart.wait_for",
		"    bp.can.wait_for(1, timeout=1)\n": "can.wait_for", "    if x:\n": "`if`", "    pass\n": "",
		// a polled wait needs sequence_flow; an edge wait only sequence_wait
		"    bp.wait_for(bp.gpio(\"ACK\").read() == 1, timeout=1 * ms, every=100 * us)\n":   "polled",
		"    pod.wait_for(ready(), timeout=1 * ms)\n":                                       "polled",
		"    bp.wait_for(rising(\"ACK\"), timeout=1 * ms)\n":                                "",
		"    bp.wait_for(edge(4), timeout=1 * ms)\n":                                        "",
		"    bp.wait_for('A(CK', edge=\"rising\", timeout=1 * ms)\n":                        "",
		"    bp.wait_for(falling(\"LA7\"), timeout=1)\n    bp.wait_for(x > 2, timeout=1)\n": "polled",
	} {
		got := usesFlow(src)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("usesFlow(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestSeqRowsAreOrderedByPlannedTimeAndLatenessIsConsistent(t *testing.T) {
	r, err := seq.ParseResult([]byte(`{"ok":true,"status":"done","checks":[],"faults":[],` +
		`"timing":{"hard_steps":3,"bounded_steps":2},"steps":[` +
		`{"i":8,"line":9,"cmd":"gpio","sec":"body","iter":[1],"planned_us":3000,"issued_us":3000,"late_us":0,"late_ns":100,"level":"bounded","ok":true,"ran":true},` +
		`{"i":3,"line":5,"cmd":"gpio","sec":"body","iter":[0],"planned_us":1000,"issued_us":1000,"late_us":0,"late_ns":100,"level":"bounded","ok":true,"ran":true},` +
		`{"i":3,"line":5,"cmd":"gpio","sec":"body","iter":[1],"planned_us":2000,"level":"hard","late_ns":30,"ok":true,"ran":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r.Render(&out, "f.py", "pod", false)
	s := out.String()
	if !(strings.Index(s, "1.000 ms") < strings.Index(s, "2.000 ms") && strings.Index(s, "2.000 ms") < strings.Index(s, "3.000 ms")) {
		t.Errorf("not ordered:\n%s", s)
	}
	for _, want := range []string{"worst lateness: 0.1 us", "bounded: 2 steps", "hard: 1 step"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q:\n%s", want, s)
		}
	}
}

func sentCompile(f *seqFake) bool {
	for _, r := range f.reqs {
		if r["op"] == "compile" {
			return true
		}
	}
	return false
}

// A polled bp.wait_for(condition) needs sequence_flow: a pod with sequence_wait only is refused before anything is sent.
func TestSeqPolledWaitForNeedsSequenceFlow(t *testing.T) {
	f := &seqFake{result: seqFlowResult, status: `{"features_rev":34}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, "def poll(bp):\n    bp.wait_for(bp.gpio(\"ACK\").read() == 1, timeout=5 * ms, every=100 * us)\n")
	err := runSeqCheck(&globalFlags{}, p+"::poll", false, &bytes.Buffer{})
	if exitCode(err) != exitUpdatePod || !strings.Contains(err.Error(), "sequence_flow") || sentCompile(f) {
		t.Fatalf("exit %d: %v (compile sent: %v)", exitCode(err), err, sentCompile(f))
	}
}
