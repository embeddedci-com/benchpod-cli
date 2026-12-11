package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// L26: the 4.1.0 constructs have their own feature gates, found on code and not on comments or strings.

func runSeqOn(t *testing.T, rev, body string) (*safetyFake, error) {
	t.Helper()
	f := &safetyFake{status: `{"features_rev":` + rev + `}`}
	useSafetyFake(t, f)
	err := runSeqRun(&globalFlags{}, writeSeqFile(t, body), seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil)
	return f, err
}

func TestSeqRunGatesFaultSetsStimulusAndCaptureSteps(t *testing.T) {
	for _, c := range []struct{ name, rev, feature, body string }{
		{"fault set", "38", "sequence_faults", "@on_pod\ndef f(bp):\n    with fault_set(\"bad\"):\n        bp.gpio(1).high()\n"},
		{"stimulus", "39", "sequence_stimulus", "@on_pod\ndef f(bp):\n    stimulus(\"env.temperature_c\", seg_const(1, 1))\n"},
		{"dac stimulus", "40", "sequence_stimulus_dac", "@on_pod\ndef f(bp):\n    stimulus(\"3v3\", seg_const(1, 1))\n"},
		{"capture step", "41", "sequence_capture_step", "@on_pod\ndef f(bp):\n    bp.capture(la=[1], rate_hz=1000000)\n"},
	} {
		f, err := runSeqOn(t, c.rev, c.body)
		if _, ok := err.(*updatePodError); !ok || !strings.Contains(err.Error(), c.feature) {
			t.Errorf("%s on revision %s: %v", c.name, c.rev, err)
		}
		if f.compiles != 0 || len(f.runs) != 0 {
			t.Errorf("%s: nothing is sent to a pod without the feature", c.name)
		}
	}
	// a pod that has them runs the program
	f, err := runSeqOn(t, "46", "@on_pod\ndef f(bp):\n    with fault_set(\"bad\"):\n        bp.gpio(1).high()\n")
	if err != nil || len(f.runs) != 1 {
		t.Fatalf("%v, runs %d", err, len(f.runs))
	}
}

func TestSeqGatesIgnoreCommentsAndStrings(t *testing.T) {
	body := "@on_pod\ndef f(bp):\n    # with fault_set(\"x\"): and bp.capture(la=[1]) and with task(name=\"t\"):\n    bp.gpio(1).high()  # if x: for y in z: monitor(a)\n    label = \"stimulus(x) with deadline(1)\"\n"
	f, err := runSeqOn(t, "30", body)
	if _, ok := err.(*updatePodError); ok {
		t.Fatalf("a comment or a string was taken for a construct: %v", err)
	}
	_ = f
	for _, text := range []string{"# if x:\nbp.gpio(1).high()\n", "bp.gpio(1).high()  # with deadline(1):\n", "s = \"for i in range(3)\"\n"} {
		if what := usesFlow(text); what != "" {
			t.Errorf("usesFlow(%q) = %q", text, what)
		}
	}
	if what := usesSafety("x = \"monitor(a)\"  # with safe_state():\n"); what != "" {
		t.Errorf("usesSafety: %q", what)
	}
	if usesFlow("if x:\n    pass\n") == "" {
		t.Error("a real if is still flow")
	}
}

// L22: a named profile that sets nothing a run can use is refused, not replaced by the pod's default profile; the
// supply and the UART speed travel with the pin names, as in the Python SDK.
func TestSeqWiringProfileWithNoPinsAndTheSupplyAndBaud(t *testing.T) {
	saved := loadPodWiring
	t.Cleanup(func() { loadPodWiring = saved })
	var w *podWiring
	loadPodWiring = func(*globalFlags, io.Writer) *podWiring { return w }
	g := &globalFlags{wiringProfile: "bench"}

	w = &podWiring{}
	if m, err := seqWiring(g, &bytes.Buffer{}); err == nil || m != nil || !strings.Contains(err.Error(), "default profile") {
		t.Fatalf("an empty profile: %v %v", m, err)
	}
	sup, rx, baud := "external", 5, 57600
	w = &podWiring{Supply: &sup, UartRx: &rx, UartBaud: &baud}
	m, err := seqWiring(g, &bytes.Buffer{})
	if err != nil || m["supply"] != "external" || m["uart_rx"] != 5 || m["uart_baud"] != "57600" {
		t.Fatalf("%v %v", m, err)
	}
	w = &podWiring{Supply: &sup}
	if m, err := seqWiring(g, &bytes.Buffer{}); err != nil || m["supply"] != "external" || m["uart_baud"] != nil {
		t.Fatalf("supply only: %v %v", m, err)
	}
}

func TestSeqGatesAllowSpaceBeforeTheParenthesis(t *testing.T) {
	for _, c := range []struct {
		re  *regexp.Regexp
		src string
	}{
		{faultSetRe, `    with fault_set ("bad"):`},
		{stimulusRe, `    stimulus ("t1.temp", data([0], [20]))`},
		{captureStepRe, `    bp.capture (la=[13])`},
		{taskRe, `    with task ("w"):`},
		{safetyRe, `    with safe_state ():`},
		{flowRe, `    with deadline (10 * ms):`},
		{waitForRe, `    bp.wait_for (rising(3))`},
	} {
		if !c.re.MatchString(c.src) {
			t.Errorf("%s does not match %q", c.re, c.src)
		}
	}
}

func TestNoProgramIsNotRetriedAfterAResend(t *testing.T) {
	refusal := &tcpclient.PodError{Cmd: "sequence", Code: "BP0106"}
	if !retryAfterNoProgram(refusal) {
		t.Error("a BP0106 answer to a request sent once is retried")
	}
	_, err := tcpclient.Resending(context.Background(), map[string]any{"cmd": "sequence", "op": "run", "req_id": "a"},
		func(ctx context.Context, req map[string]any) (json.RawMessage, error) {
			return json.RawMessage(`{"repeat":true,"ok":false,"code":"BP0106"}`), nil
		}, "x")
	if retryAfterNoProgram(err) {
		t.Errorf("a BP0106 answer that came as a repeat reply must not start the run again: %v", err)
	}
}
