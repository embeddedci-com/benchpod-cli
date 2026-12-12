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
	"reflect"
	"strings"
	"testing"
	"time"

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
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, args: []string{"width=2ms"}}, &out, &warn, nil)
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
	for _, want := range []string{"on benchpod-30a9f1", "LINE", "gpio", "1.000 ms", "1.004 ms", "PASSED", "2 steps"} {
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
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, jsonOut: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	// the pod's result unchanged, plus the verdict and the schema number
	var got, want map[string]any
	if json.Unmarshal(out.Bytes(), &got) != nil || json.Unmarshal([]byte(seqResult), &want) != nil {
		t.Fatalf("%s", out.String())
	}
	if got["verdict"] != "passed" || got["schema"] != 1.0 {
		t.Fatalf("the json always has the verdict and the schema: %s", out.String())
	}
	delete(got, "verdict")
	delete(got, "schema")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s", out.String())
	}
}

func TestSeqRunFailedExitsOne(t *testing.T) {
	failed := strings.Replace(seqResult, `"faults":[]`, `"faults":[{"cat":"command","step":1,"line":8,"code":"BP0031","message":"busy"}]`, 1)
	failed = strings.Replace(failed, `"status":"done"`, `"status":"failed"`, 1)
	useSeqFake(t, &seqFake{result: failed})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil)
	var quiet *silentExit
	if err == nil || !asSilent(err, &quiet) || quiet.code != exitError {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out.String(), "FAILED") || !strings.Contains(out.String(), "2 steps, 1 fault") || !strings.Contains(out.String(), ":8: busy (BP0031)") {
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
			return runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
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
	noDecorator := writeSeqFile(t, "def a(bp):\n    pass\n")
	for _, target := range []string{noDecorator, p + "::missing", p + "::"} {
		err := runSeqCheck(&globalFlags{}, target, false, &bytes.Buffer{})
		if exitCode(err) != exitUsage {
			t.Errorf("%s: exit %d: %v", target, exitCode(err), err)
		}
	}
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, args: []string{"oops"}}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitUsage {
		t.Errorf("bad --arg: %v", err)
	}
}

func TestSeqBusyIsExitBusy(t *testing.T) {
	useSeqFake(t, &seqFake{compileErr: tcpclient.RefusalError("", "BP0105", nil)})
	p := writeSeqFile(t, seqPulseFile)
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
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
	if err := runSeqRun(g, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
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
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"LINE  SECTION  COMMAND   LEVEL", "bounded", "best_effort", "chained", "0.1 us", "3.2 us",
		"bounded: 2 steps, worst late 3.2 us (step 1), interrupts off up to 12.1 us",
		"trigger_out: LA9 pulse reached the pin -0.4 us from t0, in step 0's write",
		"mark_steps: LA10 toggled",
		"warning: ", ":6: step 1 ran 3.2 us late; its bound is 2 us [timing, step 1]",
		"PASSED", "4 steps, 1 warning",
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
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil); err != nil {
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
	flags := seqRunFlags{verbose: true, require: "bounded", triggerOut: "9", markSteps: "SCOPE", allowOverlap: true}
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
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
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
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, require: "bounded"}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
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
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, require: "bounded"}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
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
			p + ":6: Two steps need fpga at the same time (line 6): 1 us after step 0 (BP0110)\n  fix: leave more time between the two steps, or run with --allow-overlap"},
		{"BP0111", map[string]any{"step": 2.0, "line": 8.0, "level": "best_effort", "required": "bounded", "detail": "adc_read is not split"},
			p + ":8: Step 2 (line 8) would run best_effort, the program requires bounded: adc_read is not split (BP0111)\n  fix: follow the fix in the error (a bounded or hard command, more time around the step), or run without --require"},
	} {
		useSeqFake(t, &seqFake{runErr: tcpclient.RefusalError("", c.code, c.args)})
		err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
		if err == nil || err.Error() != c.want {
			t.Fatalf("%s: err = %v\nwant %s", c.code, err, c.want)
		}
		if exitCode(err) != exitUsage {
			t.Errorf("%s: exit %d", c.code, exitCode(err))
		}
	}
}

// seqCapFake is a seqFake that also answers capture_read.
type seqCapFake struct {
	*seqFake
	lines []json.RawMessage
}

func (f *seqCapFake) Chunks(_ context.Context, req map[string]any) ([]json.RawMessage, error) {
	f.reqs = append(f.reqs, req)
	return f.lines, nil
}

func capResult() string {
	// the steps sit on the file's lines 6 (high) and 9 (low)
	r := strings.Replace(seqResult, `"line":5`, `"line":6`, 1)
	r = strings.Replace(r, `"line":8`, `"line":9`, 1)
	r = strings.Replace(r, `"planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"ok":true`,
		`"planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"effect_us":0.2,"ok":true`, 1)
	r = strings.Replace(r, `"planned_us":1000,"issued_us":1004,"end_us":1040,"late_us":4,"ok":true`,
		`"planned_us":1000,"issued_us":1004,"end_us":1040,"late_us":4,"effect_us":1000.2,"ok":true`, 1)
	return strings.Replace(r, `"checks":[]}`, `"checks":[],"capture":{"la":[6],"la_rate_hz":1000000,"la_samples":2000,"la_t0_sample":100,"t0_uncertainty_ns":100,"truncated":false,"error":null}}`, 1)
}

func useSeqCapFake(t *testing.T, f *seqCapFake) {
	t.Helper()
	saved, savedW := seqOpen, loadPodWiring
	t.Cleanup(func() { seqOpen, loadPodWiring = saved, savedW })
	seqOpen = func(*globalFlags, string, bool) (seq.Commander, string, func(), error) {
		return f, "benchpod-30a9f1", func() {}, nil
	}
	loadPodWiring = func(*globalFlags, io.Writer) *podWiring {
		w := &podWiring{}
		w.Signals = append(w.Signals, struct {
			Name string `json:"name"`
			LA   int    `json:"la"`
		}{"READY", 6})
		return w
	}
}

func TestSeqRunCaptureMeasuresSteps(t *testing.T) {
	f := &seqCapFake{seqFake: &seqFake{result: capResult()}, lines: []json.RawMessage{
		json.RawMessage(`{"status":"ok","la_sample_rate_hz":1000000,"la":true,"la_edges":[[0,0],[101,32],[1101,0]],"la_upto":2000,"more":false}`),
	}}
	useSeqCapFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	save := filepath.Join(t.TempDir(), "run.vcd")
	var out, warn bytes.Buffer
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, capture: true, save: save}, &out, &warn, nil)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out.String(), warn.String())
	}
	var run map[string]any
	for _, r := range f.reqs {
		if r["op"] == "run" {
			run = r
		}
	}
	cap, _ := json.Marshal(run["capture"])
	if string(cap) != `{"la":["LA6"]}` {
		t.Fatalf("capture option %s", cap)
	}
	for _, want := range []string{"LEVEL", "MEASURED", "ERROR", "+0.50 us", "1000.50 us", "capture: 2000 LA samples at 1 MS/s", "PASSED"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
	vcd, err := os.ReadFile(save)
	if err != nil || !strings.Contains(string(vcd), "$var wire 1 ! LA6 $end") {
		t.Fatalf("vcd %v %s", err, vcd)
	}
}

func TestSeqRunCaptureJSONHasMeasured(t *testing.T) {
	f := &seqCapFake{seqFake: &seqFake{result: capResult()}, lines: []json.RawMessage{
		json.RawMessage(`{"status":"ok","la_sample_rate_hz":1000000,"la":true,"la_edges":[[0,0],[101,32],[1101,0]],"la_upto":2000,"more":false}`),
	}}
	useSeqCapFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, capture: true, jsonOut: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Verdict string `json:"verdict"`
		Steps   []struct {
			M *float64 `json:"measured_us"`
			E *float64 `json:"error_us"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Verdict != "passed" || doc.Steps[0].M == nil || *doc.Steps[0].E != 0.5 {
		t.Fatalf("%s", out.String())
	}
}

func TestSeqRunCaptureNeedsFirmware(t *testing.T) {
	// a pod without sequence_capture ignores the option: no capture in the result
	useSeqCapFake(t, &seqCapFake{seqFake: &seqFake{result: seqResult}})
	p := writeSeqFile(t, seqPulseFile)
	var out, warn bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, capture: true}, &out, &warn, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "sequence_capture") || strings.Contains(out.String(), "MEASURED") {
		t.Fatalf("%s | %s", warn.String(), out.String())
	}
}

func TestSeqCaptureOptions(t *testing.T) {
	useSeqCapFake(t, &seqCapFake{seqFake: &seqFake{}})
	_, src, err := seqSource(writeSeqFile(t, seqPulseFile) + "::pulse")
	if err != nil {
		t.Fatal(err)
	}
	o, _, err := seqCaptureOption(&globalFlags{}, src, seqRunFlags{verbose: true, captureLA: "1,ready", captureADC: "cal1", captureRate: 6e6}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(o.JSON())
	if string(b) != `{"adc":{"source":"cal1"},"la":["LA1","LA6"],"rate_hz":6000000}` {
		t.Fatal(string(b))
	}
	if _, _, err := seqCaptureOption(&globalFlags{}, src, seqRunFlags{verbose: true, captureADC: "bogus"}, io.Discard); err == nil {
		t.Fatal("bad adc source accepted")
	}
	if _, _, err := seqCaptureOption(&globalFlags{}, src, seqRunFlags{verbose: true, captureLA: "99"}, io.Discard); err == nil {
		t.Fatal("bad channel accepted")
	}
	// ADC only: no LA channels
	o, _, _ = seqCaptureOption(&globalFlags{}, src, seqRunFlags{verbose: true, captureADC: "ext"}, io.Discard)
	if len(o.LA) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestSeqRunTarget(t *testing.T) {
	f := &seqRunFlags{verbose: true, captureLA: "*"}
	tgt, err := seqRunTarget(f, []string{"1,2", "a.py::fn"})
	if err != nil || tgt != "a.py::fn" || f.captureLA != "1,2" || !f.capture {
		t.Fatalf("%v %v %+v", tgt, err, f)
	}
	if _, err := seqRunTarget(&seqRunFlags{verbose: true}, []string{"a.py::fn", "b.py::fn"}); err == nil {
		t.Fatal("two targets")
	}
}

const seqHardResult = `{"ok":true,"run_id":9,"status":"done","value":null,"steps":[` +
	`{"i":0,"line":5,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":0,"end_us":4,"late_us":0,"ok":true,"level":"hard","resource":"fpga","effect_us":0.03,"masked_ns":0,"late_ns":30,"fpga_ts":720},` +
	`{"i":1,"line":6,"cmd":"gpio","sec":"body","planned_us":100,"issued_us":100,"end_us":104,"late_us":0,"ok":true,"level":"hard","resource":"fpga","effect_us":100.0,"masked_ns":0,"late_ns":-40,"fpga_ts":3120}],` +
	`"faults":[],"checks":[],"timing":{"bounded_steps":0,"hard_steps":2,"max_late_us":0.04,"max_late_step":1,"max_masked_ns":0,` +
	`"fpga":{"clk_hz":24000000,"t0_ts":720,"ppm":39.2,"arm_ns":9000,"status_ns":15000,"slack_ns":3000,"prep_ns":2000,"check_ns":500,"gap_ns":8000}}}`

func TestSeqRunShowsHardStepsAndTheFPGASummary(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqHardResult})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"hard", "30 ns", "-40 ns", "hard: 2 steps, worst late 40 ns, 39.2 ppm", "PASSED", "2 steps"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "bounded:") {
		t.Errorf("no bounded steps ran:\n%s", text)
	}
}

const seqBrokenResult = `{"ok":true,"run_id":10,"status":"done","value":null,"steps":[` +
	`{"i":0,"line":5,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":0,"end_us":4,"late_us":0,"ok":true,"level":"hard","resource":"fpga","effect_us":0.12,"masked_ns":0,"late_ns":120,"fpga_ts":720,"guarantee_broken":true},` +
	`{"i":1,"line":6,"cmd":"gpio","sec":"body","planned_us":100,"issued_us":103,"end_us":107,"late_us":3,"ok":true,"level":"hard","resource":"fpga","effect_us":103.2,"masked_ns":9000,"late_ns":3200,"ran_bounded":true,"guarantee_broken":true}],` +
	`"faults":[{"cat":"timing","step":0,"line":5,"code":"","message":"hard step 0 landed 120 ns off its plan (the FPGA timestamp); the guarantee is 84 ns","guarantee_broken":true},` +
	`{"cat":"timing","step":1,"line":6,"code":"","message":"hard step 1 was not applied by the strobe; it ran bounded, 3.2 us late","guarantee_broken":true}],"checks":[],` +
	`"timing":{"bounded_steps":0,"hard_steps":2,"max_late_us":3.2,"max_late_step":1,"max_masked_ns":9000,"fpga":null}}`

func TestSeqRunFailsOnABrokenHardGuarantee(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqBrokenResult})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true}, &out, &bytes.Buffer{}, nil)
	if exitCode(err) != exitError {
		t.Fatalf("exit %d: %v\n%s", exitCode(err), err, out.String())
	}
	text := out.String()
	for _, want := range []string{"fault: ", "[timing, step 0]", "guarantee broken", "ran bounded",
		"ERROR", "2 steps, 2 faults", "timing: hard step 0 landed 120 ns off its plan",
		"hard: 2 steps, worst late 120 ns, FPGA clock not synced"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	// a late bounded step (no guarantee_broken) stays a warning
	r, perr := seq.ParseResult([]byte(seqTimingResult))
	if perr != nil || !r.Passed() {
		t.Error("a late bounded step must not fail the run")
	}
}

func TestSeqJSONKeepsTheHardFields(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqHardResult})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, jsonOut: true}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"fpga_ts":720`, `"hard_steps":2`, `"fpga":{"clk_hz":24000000`, `"level":"hard"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}

func TestSeqRequireHardIsSentAndNeedsTheFeature(t *testing.T) {
	f := &seqFake{result: seqHardResult, status: `{"features_rev":33}`}
	useSeqFake(t, f)
	p := writeSeqFile(t, seqPulseFile)
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, require: "hard"}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	var run map[string]any
	for _, r := range f.reqs {
		if r["op"] == "run" {
			run = r
		}
	}
	if run["require"] != "hard" {
		t.Fatalf("%v", run)
	}
	old := &seqFake{result: seqHardResult, status: `{"features_rev":32}`}
	useSeqFake(t, old)
	err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{verbose: true, require: "hard"}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitUpdatePod || !strings.Contains(err.Error(), "sequence_hard") {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	for _, r := range old.reqs {
		if r["op"] == "run" {
			t.Fatalf("the run was sent: %v", r)
		}
	}
}

func TestSeqTimeoutOverTheLongestRunIsRefused(t *testing.T) {
	f := &seqFake{result: seqFlowResult}
	useSeqFake(t, f)
	p := writeSeqFile(t, "def f(bp):\n    bp.gpio(1).high()\n")
	err := runSeqRun(&globalFlags{timeout: 601 * time.Second}, p+"::f", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if exitCode(err) != exitUsage || !strings.Contains(err.Error(), "600s") && !strings.Contains(err.Error(), "10m0s") {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	if len(f.reqs) != 0 {
		t.Fatalf("something was sent: %v", f.reqs)
	}
}

func TestSeqCheckOfflineNeedsNoPod(t *testing.T) {
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	// no useSeqFake: nothing may connect
	if err := runSeqCheckOn(&globalFlags{}, p+"::pulse", false, false, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "pulse") || !strings.Contains(out.String(), "compiles (") || !strings.Contains(out.String(), "width") {
		t.Fatalf("%s", out.String())
	}
	bad := writeSeqFile(t, "def f(bp):\n    time.sleep(1)\n")
	err := runSeqCheckOn(&globalFlags{}, bad+"::f", false, false, &bytes.Buffer{})
	if exitCode(err) != exitUsage || !strings.Contains(err.Error(), bad+":2:") {
		t.Fatalf("a source error is FILE:LINE:COL with the usage exit: %v", err)
	}
}

func TestSeqCheckSuggestsAMisspelledArgument(t *testing.T) {
	p := writeSeqFile(t, "@on_pod\ndef f(bp):\n    bp.gpio(3).pulse(widht_us=10 * ms)\n")
	err := runSeqCheckOn(&globalFlags{}, p, false, false, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "did you mean `width`?") {
		t.Fatalf("the fix has no suggestion: %v", err)
	}
}

func TestSeqCheckTranslatesTheSDKWords(t *testing.T) {
	p := writeSeqFile(t, "def f(bp):\n    with prepare():\n        bp.power_on('3v3')\n    with task(name=\"hb\"):\n        bp.gpio(3).high()\n    assert 1 < 2, \"ok\"\n")
	if err := runSeqCheckOn(&globalFlags{}, p+"::f", false, false, &bytes.Buffer{}); err != nil {
		t.Fatalf("prepare, a waiting task and assert compile: %v", err)
	}
}

func TestSeqVerdictExitCodes(t *testing.T) {
	mk := func(raw string) *seq.Result {
		r, err := seq.ParseResult([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []struct {
		raw  string
		want int
	}{
		{`{"status":"done","steps":[],"faults":[],"checks":[]}`, 0},
		{`{"status":"failed","steps":[],"faults":[{"cat":"bus","step":0,"line":3,"message":"NACK"}],"checks":[]}`, exitError},
		{`{"status":"failed","steps":[],"faults":[{"cat":"connection","step":-1,"line":0,"message":"link lost"}],"checks":[]}`, exitBenchError},
		{`{"status":"aborted","steps":[],"faults":[],"checks":[]}`, exitInconclusive},
	} {
		got := 0
		if err := seqVerdictExit(mk(c.raw)); err != nil {
			got = err.(*silentExit).code
		}
		if got != c.want {
			t.Errorf("%s: exit %d, want %d", c.raw, got, c.want)
		}
	}
}

func TestSeqRunDefaultOutputHasOneClosingLineAndNoDiagnostics(t *testing.T) {
	useSeqFake(t, &seqFake{result: seqResult})
	p := writeSeqFile(t, seqPulseFile)
	var out bytes.Buffer
	if err := runSeqRun(&globalFlags{}, p+"::pulse", seqRunFlags{}, &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	text := strings.TrimRight(out.String(), "\n")
	last := text[strings.LastIndex(text, "\n")+1:]
	if !strings.HasPrefix(last, "PASSED  ") || !strings.Contains(last, "(run 7): 2 steps, worst late") {
		t.Fatalf("closing line: %q", last)
	}
	if strings.Contains(text, "worst lateness:") || strings.Contains(text, "verdict:") {
		t.Fatalf("diagnostics belong behind -v:\n%s", text)
	}
}

func TestSeqIsAnAliasOfSequence(t *testing.T) {
	root := newRootCmd()
	c, _, err := root.Find([]string{"seq", "check"})
	if err != nil || c.Name() != "check" || c.Parent().Name() != "sequence" {
		t.Fatalf("seq must reach sequence check: %v %v", c, err)
	}
}
