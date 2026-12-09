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
	reqs       []map[string]any
}

func (f *seqFake) Command(_ context.Context, req map[string]any) (json.RawMessage, error) {
	f.reqs = append(f.reqs, req)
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
