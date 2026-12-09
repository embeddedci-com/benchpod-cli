package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

const seqPulseFile = `from embeddedci import on_pod

@on_pod
def pulse(bp, width=1 * ms):
    try:
        bp.gpio("READY").high()
        sleep(width)
    finally:
        bp.gpio("READY").low()
`

const seqResult = `{"ok":true,"run_id":7,"status":"done","value":null,"steps":[` +
	`{"i":0,"line":5,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"ok":true,"ran":true},` +
	`{"i":1,"line":8,"cmd":"gpio","sec":"body","planned_us":1000,"issued_us":1004,"end_us":1040,"late_us":4,"ok":true,"ran":true}],"faults":[],"checks":[]}`

// seqFake is a pod's sequence command with a scripted result.
type seqFake struct {
	src        []byte
	result     string
	compileErr error
	runErr     error
	status     string // the pod's status reply; "" answers nothing (an error)
	reqs       []map[string]any
}

func (f *seqFake) Command(_ context.Context, req map[string]any) (json.RawMessage, error) {
	f.reqs = append(f.reqs, req)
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
		if f.compileErr != nil {
			return nil, f.compileErr
		}
		return json.RawMessage(`{"compiled":true,"prog_bytes":64,"steps":2,"params":[{"name":"width","required":false}]}`), nil
	case "run":
		if f.runErr != nil {
			return nil, f.runErr
		}
		return seqSlice(f.result, 0), nil
	case "result":
		return seqSlice(f.result, req["offset"].(int)), nil
	}
	return nil, fmt.Errorf("op %v", req["op"])
}

func seqSlice(res string, off int) json.RawMessage {
	end := min(off+600, len(res))
	d, _ := json.Marshal(res[off:end])
	return json.RawMessage(fmt.Sprintf(`{"run_id":7,"status":"done","total":%d,"offset":%d,"data":%s}`, len(res), off, d))
}

func useSeqFake(t *testing.T, f *seqFake) {
	t.Helper()
	saved := seqOpen
	t.Cleanup(func() { seqOpen = saved })
	seqOpen = func(*globalFlags, string, bool) (seq.Commander, string, func(), error) {
		return f, "benchpod-30a9f1", func() {}, nil
	}
}

func writeSeqFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rig.py")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSeqRunHuman(t *testing.T) {
	f := &seqFake{result: seqResult}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	var out, warn bytes.Buffer
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{args: []string{"width=2ms"}}, &out, &warn, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// the pod got the def without its decorator, and the file's line numbers
	if !strings.HasPrefix(string(f.src), "def pulse(bp, width=1 * ms):\n") || f.reqs[0]["line_offset"] != 3 {
		t.Fatalf("source %q, offset %v", f.src, f.reqs[0]["line_offset"])
	}
	run := f.reqs[len(f.reqs)-1]
	if run["op"] != "run" {
		// a short result needs no further result read
		t.Fatalf("last request %v", run)
	}
	args := run["args"].(map[string]any)
	if args["width"] != 0.002 || run["wiring"] != nil || run["timeout_s"] != nil {
		t.Fatalf("%v", run)
	}
	for _, want := range []string{"on benchpod-30a9f1", "LINE", "gpio", "1.000 ms", "1.004 ms", "done: 2 steps, 0 faults"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}

func TestSeqRunJSONIsRawResult(t *testing.T) {
	f := &seqFake{result: seqResult}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{jsonOut: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != seqResult {
		t.Fatalf("%s", out.String())
	}
}

func TestSeqRunFailedExitsOne(t *testing.T) {
	failed := strings.Replace(seqResult, `"faults":[]`, `"faults":[{"cat":"command","step":1,"line":8,"code":"BP0031","message":"busy"}]`, 1)
	failed = strings.Replace(failed, `"status":"done"`, `"status":"failed"`, 1)
	useSeqFake(t, &seqFake{result: failed})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &out, &bytes.Buffer{}, nil)
	var quiet *silentExit
	if err == nil || !asSilent(err, &quiet) || quiet.code != exitError {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out.String(), "failed: 2 steps, 1 faults") || !strings.Contains(out.String(), ":8: busy (BP0031)") {
		t.Fatalf("%s", out.String())
	}
}

func asSilent(err error, target **silentExit) bool {
	s, ok := err.(*silentExit)
	if ok {
		*target = s
	}
	return ok
}

func TestSeqCompileErrorIsFileLineAndUsageExit(t *testing.T) {
	pe := tcpclient.RefusalError("", "BP0099", map[string]any{"line": float64(7), "col": float64(5),
		"message": "`if` is not supported yet", "fix": "write the steps in a row"})
	useSeqFake(t, &seqFake{compileErr: pe})
	p := writeSeqFile(t, seqPulseFile)
	for _, run := range []func() error{
		func() error {
			return runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
		},
		func() error { return runSeqCheck(&globalFlags{}, p+"::pulse", false, &bytes.Buffer{}) },
	} {
		err := run()
		want := p + ":7:5: `if` is not supported yet (BP0099)\n  fix: write the steps in a row"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v", err)
		}
		if exitCode(err) != exitUsage {
			t.Fatalf("exit %d", exitCode(err))
		}
	}
}

func TestSeqCheck(t *testing.T) {
	f := &seqFake{}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqCheck(&globalFlags{}, p+"::pulse", false, &out); err != nil {
		t.Fatal(err)
	}
	if f.reqs[0]["dry_run"] != true {
		t.Fatalf("check must be a dry run: %v", f.reqs[0])
	}
	if !strings.Contains(out.String(), "compiles on benchpod-30a9f1 (2 steps, 64 program bytes)") || !strings.Contains(out.String(), "parameters (--arg name=value): width") {
		t.Fatalf("%s", out.String())
	}
	for _, r := range f.reqs {
		if r["op"] != "compile" {
			t.Fatalf("check sent %v", r["op"])
		}
	}
	out.Reset()
	if err := runSeqCheck(&globalFlags{}, p+"::pulse", true, &out); err != nil {
		t.Fatal(err)
	}
	var j map[string]any
	if err := json.Unmarshal(out.Bytes(), &j); err != nil || j["ok"] != true || j["steps"] != 2.0 {
		t.Fatalf("%s %v", out.String(), err)
	}
}

func TestSeqCheckJSONError(t *testing.T) {
	useSeqFake(t, &seqFake{compileErr: tcpclient.RefusalError("", "BP0097", map[string]any{"line": float64(6), "col": float64(3), "message": "bad"})})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	err := runSeqCheck(&globalFlags{}, p+"::pulse", true, &out)
	if exitCode(err) != exitUsage {
		t.Fatalf("%v", err)
	}
	var j map[string]any
	if json.Unmarshal(out.Bytes(), &j) != nil || j["ok"] != false || j["line"] != 6.0 || j["col"] != 3.0 {
		t.Fatalf("%s", out.String())
	}
}

func TestSeqUsageErrors(t *testing.T) {
	useSeqFake(t, &seqFake{})
	p := writeSeqFile(t, seqPulseFile)
	for _, target := range []string{p, p + "::missing", p + "::"} {
		err := runSeqCheck(&globalFlags{}, target, false, &bytes.Buffer{})
		if exitCode(err) != exitUsage {
			t.Errorf("%s: exit %d: %v", target, exitCode(err), err)
		}
	}
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{args: []string{"oops"}}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitUsage {
		t.Errorf("bad --arg: %v", err)
	}
}

func TestSeqBusyIsExitBusy(t *testing.T) {
	useSeqFake(t, &seqFake{compileErr: tcpclient.RefusalError("", "BP0105", nil)})
	p := writeSeqFile(t, seqPulseFile)
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitBusy || !strings.Contains(err.Error(), "BP0105") {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
}

func TestSeqWiringNames(t *testing.T) {
	sda, ready := 3, 7
	w := &podWiring{I2cSda: &sda}
	w.Signals = append(w.Signals, struct {
		Name string `json:"name"`
		LA   int    `json:"la"`
	}{"READY", ready})
	m := wiringNames(w)
	if m["i2c_sda"] != 3 || m["READY"] != 7 || len(m) != 2 {
		t.Fatalf("%v", m)
	}
	// without --wiring-profile the run request has no wiring: the pod uses its default profile
	if m, err := seqWiring(&globalFlags{}, &bytes.Buffer{}); m != nil || err != nil {
		t.Fatalf("%v %v", m, err)
	}
	saved := loadPodWiring
	t.Cleanup(func() { loadPodWiring = saved })
	loadPodWiring = func(*globalFlags, io.Writer) *podWiring { return w }
	f := &seqFake{result: seqResult}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	g := &globalFlags{wiringProfile: "bench", timeout: 5e9}
	if err := runSeqRun(g, p+"::pulse", seqRunFlags{}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	run := f.reqs[len(f.reqs)-1]
	if wm, _ := run["wiring"].(map[string]any); wm["READY"] != 7 || run["timeout_s"] != 5.0 {
		t.Fatalf("%v", run)
	}
}

func TestSeqCommandsAreDocumentedAndWired(t *testing.T) {
	root := newRootCmd()
	for _, path := range [][]string{{"seq", "run"}, {"seq", "check"}} {
		c, _, err := root.Find(path)
		if err != nil || c.Name() != path[1] {
			t.Fatalf("%v: %v", path, err)
		}
	}
}

// ── timing levels ────────────────────────────────────────────────────────────

const seqTimingResult = `{"ok":true,"run_id":8,"status":"done","value":null,"steps":[` +
	`{"i":0,"line":5,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":0,"end_us":12,"late_us":0,"ok":true,"level":"bounded","resource":"fpga","effect_us":0.1,"masked_ns":12100,"late_ns":120},` +
	`{"i":1,"line":6,"cmd":"gpio","sec":"body","planned_us":11,"issued_us":11,"end_us":24,"late_us":3,"ok":true,"level":"bounded","resource":"fpga","effect_us":14.1,"masked_ns":11800,"late_ns":3200,"chained":true},` +
	`{"i":3,"line":8,"cmd":"adc_read","sec":"body","planned_us":1011,"issued_us":1011,"end_us":1500,"late_us":40,"ok":true,"unsplit":true},` +
	`{"i":4,"line":10,"cmd":"gpio","sec":"finally","planned_us":1500,"issued_us":1520,"end_us":1530,"late_us":20,"ok":true,"unsplit":true}],` +
	`"faults":[{"cat":"timing","step":1,"line":6,"code":"","message":"step 1 ran 3.2 us late; its bound is 2 us"}],"checks":[],` +
	`"timing":{"bounded_steps":2,"max_late_us":3.2,"max_late_step":1,"max_masked_ns":12100,"max_post_ns":9800},` +
	`"trigger_out":{"la":9,"with_step":0,"issued_us":-13,"effect_us":-0.4,"late_ns":120,"ok":true},"mark_steps":{"la":10}}`

func TestSeqRunShowsTheLevelColumnAndTheTimingSummary(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqTimingResult})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	// a timing fault is a warning: the run is done and the command exits 0
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"LINE  SECTION  COMMAND   LEVEL", "bounded", "best_effort", "chained", "0.1 us", "3.2 us",
		"bounded: 2 steps, worst late 3.2 us (step 1), interrupts off up to 12.1 us",
		"trigger_out: LA9 pulse reached the pin -0.4 us from t0, in step 0's write",
		"mark_steps: LA10 toggled",
		"warning: ", ":6: step 1 ran 3.2 us late; its bound is 2 us [timing, step 1]",
		"done: 4 steps, 0 faults, 1 warning",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "finally") && !strings.Contains(line, "best_effort") {
			t.Errorf("a finally step runs best effort: %q", line)
		}
	}
}

func TestSeqRunLevelColumnOfAnOlderPod(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqResult})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "LEVEL") || strings.Contains(out.String(), "bounded:") || strings.Contains(out.String(), "warning") {
		t.Fatalf("%s", out.String())
	}
}

func TestSeqRunSendsTheTimingOptions(t *testing.T) {
	f := &seqFake{result: seqTimingResult, status: `{"features_rev":31}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	flags := seqRunFlags{require: "bounded", triggerOut: "9", markSteps: "SCOPE", allowOverlap: true}
	if err := runSeqRun(&globalFlags{}, p+"::pulse", flags, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	var run map[string]any
	for _, r := range f.reqs {
		if r["op"] == "run" {
			run = r
		}
	}
	if run["require"] != "bounded" || run["trigger_out"] != "LA9" || run["mark_steps"] != "SCOPE" || run["allow_overlap"] != true {
		t.Fatalf("%v", run)
	}
	// without the flags none of the fields is sent, and the pod is not asked for its status
	f2 := &seqFake{result: seqResult}
	useSeqFake(t, f2)
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, r := range f2.reqs {
		if r["cmd"] == "status" {
			t.Fatalf("asked for the status: %v", r)
		}
		for _, k := range []string{"require", "trigger_out", "mark_steps", "allow_overlap"} {
			if _, ok := r[k]; ok {
				t.Fatalf("%s sent without its flag: %v", k, r)
			}
		}
	}
}

func TestSeqTimingFlagsAreChecked(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqResult})
	p := writeSeqFile(t, seqPulseFile)
	for _, flags := range []seqRunFlags{{require: "soft"}, {triggerOut: `LA"1`}, {markSteps: "two words"}} {
		err := runSeqRun(&globalFlags{}, p+"::pulse", flags, &bytes.Buffer{}, &bytes.Buffer{}, nil)
		if exitCode(err) != exitUsage {
			t.Errorf("%+v: exit %d: %v", flags, exitCode(err), err)
		}
	}
}

func TestSeqTimingOptionsNeedTheFeature(t *testing.T) {
	f := &seqFake{result: seqResult, status: `{"features_rev":30}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{require: "bounded"}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitUpdatePod || !strings.Contains(err.Error(), "sequence_timing") {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	for _, r := range f.reqs {
		if r["op"] == "run" {
			t.Fatalf("the run was sent to a pod without timing levels")
		}
	}
	// a status the CLI cannot read is not a reason to stop: the run reports its own refusal
	useSeqFake(t, &seqFake{result: seqResult})
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{require: "bounded"}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSeqScheduleConflictAndLevelRefusalAreSourceErrorsAtTheLine(t *testing.T) {
	p := writeSeqFile(t, seqPulseFile)
	for _, c := range []struct {
		code string
		args map[string]any
		want string
	}{
		{"BP0110", map[string]any{"step": 1.0, "line": 6.0, "other": 0.0, "resource": "fpga", "detail": "1 us after step 0"},
			p + ":6: Step 1 (line 6) collides with step 0 on fpga: 1 us after step 0 (BP0110)\n  fix: leave more time between the two steps, or run with --allow-overlap"},
		{"BP0111", map[string]any{"step": 2.0, "line": 8.0, "level": "best_effort", "required": "bounded", "detail": "adc_read is not split"},
			p + ":8: Step 2 (line 8) would run best_effort, the program requires bounded: adc_read is not split (BP0111)\n  fix: use a command that runs bounded, or run without --require"},
	} {
		useSeqFake(t, &seqFake{runErr: tcpclient.RefusalError("", c.code, c.args)})
		err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
		if err == nil || err.Error() != c.want {
			t.Fatalf("%s: err = %v\nwant %s", c.code, err, c.want)
		}
		if exitCode(err) != exitUsage {
			t.Errorf("%s: exit %d", c.code, exitCode(err))
		}
	}
}
