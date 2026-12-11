package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
	"github.com/embeddedci-com/benchpod-cli/internal/seq/engine"
)

const seqCallsFile = `from embeddedci import on_pod

def pulse(bp, pin, width=10 * us):
    bp.gpio(pin).high()
    sleep(width)
    bp.gpio(pin).low()

def settle(bp, src="ext"):
    v = bp.adc_read(src)
    return v * 2

@on_pod
def boot(bp, n=3):
    for i in range(n):
        pulse(bp, "STROBE", width=100 * us)
    v = settle(bp)
    check(v > 3.0, "rail low")
    return settle(bp, "cal1")
`

func TestSeqSourceFindsTheOnlyOnPodFunction(t *testing.T) {
	p := writeSeqFile(t, seqCallsFile)
	file, src, err := seqSource(p)
	if err != nil || file != p || src.Name != "boot" || strings.Join(src.Helpers, ",") != "pulse,settle" {
		t.Fatalf("%q %+v %v", file, src, err)
	}
	// FILE.py::FUNCTION still works, and names a function the file's decorators do not
	if _, src, err = seqSource(p + "::settle"); err != nil || src.Name != "settle" || len(src.Helpers) != 0 {
		t.Fatalf("%+v %v", src, err)
	}
	two := writeSeqFile(t, "@on_pod\ndef a(bp):\n    pass\n\n@on_pod\ndef b(bp):\n    pass\n")
	if _, _, err = seqSource(two); err == nil || !strings.Contains(err.Error(), "2 @on_pod functions (a, b)") {
		t.Fatalf("two: %v", err)
	}
	if _, ok := err.(*usageError); !ok {
		t.Errorf("a usage error (exit 2) was expected, got %T", err)
	}
	none := writeSeqFile(t, "def a(bp):\n    pass\n")
	if _, _, err = seqSource(none); err == nil || !strings.Contains(err.Error(), "no @on_pod function") {
		t.Fatalf("none: %v", err)
	}
}

func TestSeqRunTargetTakesAFileWithoutFunction(t *testing.T) {
	f := &seqRunFlags{captureLA: "*"}
	got, err := seqRunTarget(f, []string{"1,2", "rig.py"})
	if err != nil || got != "rig.py" || f.captureLA != "1,2" {
		t.Fatalf("%q %q %v", got, f.captureLA, err)
	}
	if got, err = seqRunTarget(&seqRunFlags{}, []string{"rig.py::boot"}); err != nil || got != "rig.py::boot" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err = seqRunTarget(&seqRunFlags{}, nil); err == nil {
		t.Error("no target: no error")
	}
}

func TestSeqRunRefusesCallsOnAPodWithoutTheFeature(t *testing.T) {
	p := writeSeqFile(t, seqCallsFile)
	f := &safetyFake{status: `{"features_rev":44}`}
	useSafetyFake(t, f)
	for name, run := range map[string]func() error{
		"run": func() error {
			return runSeqRun(&globalFlags{}, p, seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
		},
		"check": func() error { return runSeqCheck(&globalFlags{}, p, false, &bytes.Buffer{}) },
	} {
		err := run()
		if _, ok := err.(*updatePodError); !ok || !strings.Contains(err.Error(), "sequence_calls") || !strings.Contains(err.Error(), "pulse, settle") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if f.compiles != 0 || len(f.runs) != 0 {
		t.Error("nothing is sent to a pod without the feature")
	}
	// a lone function runs on that pod, and a pod with the feature takes the calls
	lone := writeSeqFile(t, "@on_pod\ndef solo(bp):\n    bp.gpio(1).high()\n")
	g := &safetyFake{status: `{"features_rev":44}`}
	useSafetyFake(t, g)
	if err := runSeqRun(&globalFlags{}, lone, seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil || len(g.runs) != 1 {
		t.Fatalf("lone: %v, runs %d", err, len(g.runs))
	}
	h := &safetyFake{status: `{"features_rev":45}`}
	useSafetyFake(t, h)
	if err := runSeqRun(&globalFlags{}, p, seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil || len(h.runs) != 1 {
		t.Fatalf("calls: %v, runs %d", err, len(h.runs))
	}
}

// engineTakesCalls: the embedded WASM compiler is built from a firmware with sequence_calls.
func engineTakesCalls(t *testing.T) *engine.Engine {
	t.Helper()
	eng, err := engine.New(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close(context.Background()) })
	doc, err := eng.Compile(context.Background(), "def h(bp):\n    bp.gpio(1).high()\n\ndef s(bp):\n    h(bp)\n", 0)
	if err != nil || doc["ok"] != true {
		t.Skip("the embedded sequence engine is older than firmware sequence_calls (rev 45)")
	}
	return eng
}

func TestSeqCheckOfflineCompilesCallsAndReportsTheHelpersLine(t *testing.T) {
	engineTakesCalls(t)
	p := writeSeqFile(t, seqCallsFile)
	var out bytes.Buffer
	if err := runSeqCheckOn(&globalFlags{}, p, false, false, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// an error inside a helper names the helper's line in the file
	bad := strings.Replace(seqCallsFile, "    bp.gpio(pin).high()\n", "    bp.gpio(pin).high()\n    bp.nope()\n", 1)
	p = writeSeqFile(t, bad)
	err := runSeqCheckOn(&globalFlags{}, p, false, false, &out)
	if err == nil || !strings.Contains(err.Error(), ":5:") || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("want the helper's line 5: %v", err)
	}
	// the pod's refusals read the same way
	rec := writeSeqFile(t, "def h(bp):\n    h(bp)\n\n@on_pod\ndef top(bp):\n    h(bp)\n")
	if err = runSeqCheckOn(&globalFlags{}, rec, false, false, &out); err == nil || !strings.Contains(err.Error(), "calls itself") {
		t.Fatalf("recursion: %v", err)
	}
	_ = seq.MaxFunctions
}

const seqPrintFile = `@on_pod
def sweep(bp):
    v = bp.adc_read("ext")
    print("ext", v)
`

const seqPrintResult = `{"ok":true,"run_id":3,"status":"done","value":null,"steps":[],"faults":[],"checks":[],` +
	`"prints":[{"line":4,"sec":"body","t_us":41,"text":"ext 3.3"},{"line":9,"sec":"task","task":1,"t_us":1043.5,"text":"hb"}],"prints_dropped":6}`

func TestSeqResultShowsPrints(t *testing.T) {
	r, err := seq.ParseResult([]byte(seqPrintResult))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r.Render(&out, "rig.py", "pod", false)
	text := out.String()
	for _, want := range []string{"print rig.py:4: 41 us [body] ext 3.3", "print rig.py:9: 1.044 ms [task 1] hb", "6 more lines were not kept"} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	p, _ := seq.ParseResult([]byte(seqResult))
	out.Reset()
	p.Render(&out, "x.py", "pod", false)
	if strings.Contains(out.String(), "print") {
		t.Errorf("print output for a run without prints:\n%s", out.String())
	}
}

func TestSeqRunRefusesPrintOnAPodWithoutTheFeature(t *testing.T) {
	p := writeSeqFile(t, seqPrintFile)
	f := &safetyFake{status: `{"features_rev":45}`}
	useSafetyFake(t, f)
	err := runSeqRun(&globalFlags{}, p, seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, ok := err.(*updatePodError); !ok || !strings.Contains(err.Error(), "sequence_print") || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("run: %v", err)
	}
	if f.compiles != 0 || len(f.runs) != 0 {
		t.Error("nothing is sent to a pod without the feature")
	}
	g := &safetyFake{status: `{"features_rev":46}`}
	useSafetyFake(t, g)
	if err := runSeqRun(&globalFlags{}, p, seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil || len(g.runs) != 1 {
		t.Fatalf("%v, runs %d", err, len(g.runs))
	}
}
