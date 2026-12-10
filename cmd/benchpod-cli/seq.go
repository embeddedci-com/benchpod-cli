package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/cloudpod"
	"github.com/embeddedci-com/benchpod-cli/internal/errcatalog"
	"github.com/embeddedci-com/benchpod-cli/internal/features"
	"github.com/embeddedci-com/benchpod-cli/internal/seq"
	"github.com/embeddedci-com/benchpod-cli/internal/seq/engine"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
	"github.com/spf13/cobra"
)

// ── seq ─────────────────────────────────────────────────────────────────────
//
// Timed sequences: a Python function (a small subset of the language) the pod compiles and runs
// on its own clock, so each step starts at its deadline however slow the network is. The protocol
// (the `sequence` command, firmware API.md "Timed sequences") lives in internal/seq.

// seqCompileTimeout bounds a connection and a compile. A pod without sequences answers BP0002, which
// has the update-the-pod exit code.
const seqCompileTimeout = 30 * time.Second

// silentExit is an exit code whose explanation was already printed (a failed run).
type silentExit struct{ code int }

func (e *silentExit) Error() string { return fmt.Sprintf("exit %d", e.code) }

func newSeqCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "seq",
		Short: "Run a timed sequence on the pod: a Python function whose steps start at their deadlines",
		Long: "A sequence is a Python function (a small subset of Python) that the pod compiles and runs on\n" +
			"its own clock, so the gaps between steps are set by the pod and not by the network.\n" +
			"`benchpod seq check` compiles one without running it; `benchpod seq run` runs it and prints\n" +
			"when each step was planned and when it started; `benchpod seq show` prints a saved run.",
	}
	cmd.AddCommand(newSeqRunCmd(g), newSeqCheckCmd(g), newSeqShowCmd(g))
	return cmd
}

type seqRunFlags struct {
	args         []string
	async        bool
	jsonOut      bool
	require      string
	triggerOut   string
	markSteps    string
	allowOverlap bool
	startOn      string        // --start-on PIN[:EDGE]: t0 is that edge on the pin
	startTimeout time.Duration // --start-timeout: how long to wait for it (0: the pod's default, 10 s)
	safeStateOn  string        // --safe-state-on emergency|any_fault
	linkTimeout  time.Duration // --link-timeout: the heartbeat of an async run (0 off; unset: 2 s LAN/USB, 10 s cloud)

	linkTimeoutSet bool // --link-timeout was given

	capture     bool   // --capture: record the pins during the run
	captureLA   string // --capture=LIST: the channels (numbers, laN or wiring names); "" the ones the program drives
	captureADC  string // --capture-adc SRC
	captureRate float64
	save        string // --save FILE
}

func newSeqRunCmd(g *globalFlags) *cobra.Command {
	var f seqRunFlags
	cmd := &cobra.Command{
		Use:   "run FILE.py::FUNCTION",
		Short: "Compile a function and run it on the pod, each step at its deadline",
		Long: "Find FUNCTION in FILE.py (a decorator such as @on_pod above it is skipped), have the pod compile\n" +
			"it and run it. Time 0 is the first step of the timed body; sleep(...) and at(...) set when\n" +
			"the next step starts. The result lists every step with its planned and issued time and how\n" +
			"late it started.\n\n" +
			"--arg name=value gives a parameter of the function: JSON when it parses (3, true, \"text\"),\n" +
			"a time with a unit (1ms, 250us, 2s) as seconds, else text. The global --timeout is how long\n" +
			"the pod lets the run take (default 60 s, up to 600 s). The wiring profile is the pod's default,\n" +
			"or the one --wiring-profile names: its pin names can be used in the sequence.\n\n" +
			"Ctrl-C aborts the run: the pod stops the body, runs the finally block and the result is\n" +
			"printed. A run without --async is stopped by closing the connection, which only firmware with\n" +
			"link-loss handling acts on; older firmware runs the body to its end first (the CLI says so).\n" +
			"--async starts the run and polls it over one connection instead of waiting for the answer, and\n" +
			"an abort always reaches it: use it for long bodies.\n\n" +
			"Each body step runs at a timing level, shown in the LEVEL column: hard (a timer edge applies\n" +
			"FPGA frames armed before the deadline, within one FPGA clock, 41.7 ns; gpio steps about 41 us or\n" +
			"more apart, gateware 70 and later), bounded (only an FPGA write\n" +
			"the pod prepared before the run happens at the deadline, within 2 us: gpio on one pin,\n" +
			"gpio.pulse and trigger_out) or best_effort (the whole command runs at its deadline).\n" +
			"--require bounded refuses a program with a best-effort step and --require hard one that would not run\n" +
			"hard (BP0111). A hard step that misses its guarantee fails the run. --trigger-out PIN gives\n" +
			"a 1 us pulse on PIN at t0 for a scope or logic analyzer, --mark-steps PIN toggles PIN with every\n" +
			"body step, and --allow-overlap runs steps that collide on one resource (BP0110) and marks them.\n" +
			"A PIN is an LA channel number, LA5 or a wiring name. A bounded step that starts more than 2 us\n" +
			"late is a warning, not a failure.\n\n" +
			"A sequence can wait for the DUT with bp.wait_for(rising(\"ACK\"), timeout=10 * ms) (falling and edge\n" +
			"too): the steps after it are timed from the edge on the FPGA clock, the first at least 60 us\n" +
			"after it (2.06 ms when the timeout is over 100 ms). The table shows the edge each wait saw and how long\n" +
			"it waited; no edge in time is a wait_timeout fault. --start-on PIN[:rising|falling|edge] makes t0 an\n" +
			"external edge: the pod prepares and arms the run, then waits for it for --start-timeout (default 10 s),\n" +
			"and a missing edge is a start_timeout fault with nothing run. It cannot be combined with --trigger-out or\n" +
			"--capture (BP0113). Both need pod firmware with sequence_wait.\n\n" +
			"Safety (pod firmware with sequence_safety): a sequence can hold a `with safe_state():` block that runs\n" +
			"on an emergency before finally, `monitor(...)` conditions the pod checks while the body runs, and\n" +
			"`max_duration=` limits on outputs. The result then shows monitors, safe_state, link and max_duration\n" +
			"sections. By default only a monitor with on_fail=\"safe_state\", the connection, abort, timeout and\n" +
			"max_duration run the safe state; --safe-state-on any_fault runs it for every fault that stops the body.\n" +
			"An --async run also has a heartbeat: the pod trips (safe_state, then finally) when no command arrives\n" +
			"on the run's connection for --link-timeout (200ms to 10m, 0 turns it off; default 2s over LAN and USB,\n" +
			"10s over embeddedci.com). A closed connection always trips. A run without --async sends no commands\n" +
			"while it runs, so it has no heartbeat.\n\n" +
			"Exit codes: 0 the run is done with no fault, 1 it failed or was aborted, 2 the\n" +
			"source does not compile or the program is refused at its line (the error is printed as\n" +
			"FILE:LINE:COL: message with the fix; BP0110 and BP0111 are of this kind), and\n" +
			"the usual 3 to 7 for a pod that refuses, is busy (BP0105, another sequence runs), is\n" +
			"unreachable or too old.",
		Example: "  # a 1 ms pulse on a named pin\n" +
			"  benchpod seq run pulse.py::pulse --arg width=1ms\n\n" +
			"  # pulse.py:\n" +
			"  #   def pulse(bp, width=1 * ms):\n" +
			"  #       try:\n" +
			"  #           bp.gpio(\"READY\").high()\n" +
			"  #           sleep(width)\n" +
			"  #       finally:\n" +
			"  #           bp.gpio(\"READY\").low()",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := seqRunTarget(&f, args)
			if err != nil {
				return err
			}
			f.capture = f.capture || f.captureADC != ""
			f.linkTimeoutSet = cmd.Flags().Changed("link-timeout")
			if !f.capture && (f.save != "" || f.captureRate > 0) {
				return usageErrorf("--save and --capture-rate need --capture or --capture-adc")
			}
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return fmt.Errorf("seq run: open output: %w", err)
			}
			defer closeOut()
			intr, stop := interruptChan()
			defer stop()
			return runSeqRun(g, target, f, out, cmd.ErrOrStderr(), intr)
		},
	}
	cmd.Flags().StringArrayVar(&f.args, "arg", nil, "a parameter of the function as name=value, repeatable (1ms, 250us and 2s are seconds)")
	cmd.Flags().BoolVar(&f.async, "async", false, "start the run and poll it, instead of waiting for the pod's answer")
	cmd.Flags().BoolVar(&f.jsonOut, "json", false, "print the pod's result as JSON (with --capture, each step also has measured_us, error_us and measured_width_us)")
	cmd.Flags().StringVar(&f.require, "require", "", "refuse the run when a body step would not run at this timing level (bounded or hard)")
	cmd.Flags().StringVar(&f.triggerOut, "trigger-out", "", "a pin (LA channel, LA5 or a wiring name) that gets a 1 us pulse at t0")
	cmd.Flags().StringVar(&f.markSteps, "mark-steps", "", "a pin that toggles with every body step")
	cmd.Flags().BoolVar(&f.allowOverlap, "allow-overlap", false, "run steps that collide on one resource and mark them, instead of refusing the run")
	cmd.Flags().StringVar(&f.startOn, "start-on", "", "start the run on an edge: PIN or PIN:EDGE (6, LA6:falling, TRIG:edge; EDGE is rising, falling or edge)")
	cmd.Flags().DurationVar(&f.startTimeout, "start-timeout", 0, "how long --start-on waits for its edge, e.g. 500ms or 30s (default 10s, at most 10m)")
	cmd.Flags().StringVar(&f.safeStateOn, "safe-state-on", "", "which faults run the sequence's safe_state block: emergency (default) or any_fault")
	cmd.Flags().DurationVar(&f.linkTimeout, "link-timeout", 0, "an --async run's heartbeat: the pod runs safe_state when no command arrives for this long, e.g. 2s; 0 is off (default 2s LAN/USB, 10s cloud)")
	cmd.Flags().StringVar(&f.captureLA, "capture", "", "record the pins during the run and show when each step really happened; =LIST names the LA channels (1,2,READY), default the pins the program drives")
	cmd.Flags().Lookup("capture").NoOptDefVal = "*"
	cmd.Flags().StringVar(&f.captureADC, "capture-adc", "", "also record the ADC from this source: ext, cal1, cal2 or current_in")
	cmd.Flags().Var(newFrequencyValue(0, &f.captureRate), "capture-rate", "LA sample rate of the capture, e.g. 12MHz (default: the fastest that holds the run)")
	cmd.Flags().StringVar(&f.save, "save", "", "write the capture to FILE (a VCD of the LA channels; the ADC counts go to FILE.adc.csv)")
	return cmd
}

// seqRunTarget finds FILE.py::FUNCTION among the arguments. `--capture 1,2 f.py::fn` parses the
// channel list as a first argument (the flag's value is optional), so it is taken as the list.
func seqRunTarget(f *seqRunFlags, args []string) (string, error) {
	var target string
	for _, a := range args {
		switch {
		case strings.Contains(a, "::") && target == "":
			target = a
		case f.captureLA == "*" && !strings.Contains(a, "::"):
			f.captureLA = a
		default:
			return "", usageErrorf("seq run takes FILE.py::FUNCTION (give a capture channel list as --capture=LIST)")
		}
	}
	if target == "" {
		return "", usageErrorf("seq run takes FILE.py::FUNCTION")
	}
	f.capture = f.captureLA != ""
	return target, nil
}

func newSeqCheckCmd(g *globalFlags) *cobra.Command {
	var jsonOut, onPod bool
	cmd := &cobra.Command{
		Use:   "check FILE.py::FUNCTION",
		Short: "Compile a function on the pod without running it: errors with their file line",
		Long: "Compile FUNCTION and report its steps and parameters, or the error as FILE:LINE:COL: message\n" +
			"with the fix. Nothing runs and no pod is needed: the compiler is the pod's own, built into this program.\n" +
			"With --pod the connected pod does the compile instead (a dry run: no pin moves, the pod keeps no\n" +
			"program). Exit code 2 for a source error.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return fmt.Errorf("seq check: open output: %w", err)
			}
			defer closeOut()
			return runSeqCheckOn(g, args[0], jsonOut, onPod, out)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the answer as JSON")
	cmd.Flags().BoolVar(&onPod, "pod", false, "ask the connected pod to compile instead of compiling here")
	return cmd
}

// interruptChan delivers each Ctrl-C (or SIGTERM) on the channel.
func interruptChan() (<-chan struct{}, func()) {
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	ch := make(chan struct{}, 2)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sig:
				select {
				case ch <- struct{}{}:
				default:
				}
			case <-done:
				return
			}
		}
	}()
	return ch, func() { signal.Stop(sig); close(done) }
}

// seqOpen connects to the pod. A run polled with --async needs one connection for everything: the
// pod aborts a run when the connection that started it closes. A variable so tests can replace it.
var seqOpen = func(g *globalFlags, what string, async bool) (seq.Commander, string, func(), error) {
	spec, err := g.networkTarget(what)
	if err != nil {
		return nil, "", nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), seqCompileTimeout)
	defer cancel()
	t, err := openPodTarget(ctx, spec)
	if err != nil {
		return nil, "", nil, fmt.Errorf("%s: %w", what, err)
	}
	if c, ok := t.client.(*tcpclient.Client); ok && async {
		s, err := c.Open(ctx)
		if err != nil {
			return nil, "", nil, fmt.Errorf("%s: %w", what, err)
		}
		return s, t.where(), func() { _ = s.Close() }, nil
	}
	return t.client, t.where(), func() {}, nil
}

// seqSource reads FILE.py::FUNCTION.
func seqSource(target string) (file string, src *seq.Source, err error) {
	file, fn, err := seq.SplitTarget(target)
	if err != nil {
		return "", nil, &usageError{err: err}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", file, err)
	}
	src, err = seq.Extract(string(raw), fn)
	if err != nil {
		var we *seq.SourceWordError
		if errors.As(err, &we) {
			msg := fmt.Sprintf("%s:%d:%d: %s", file, we.FileLine(), we.Col, we.Message)
			if we.Fix != "" {
				msg += "\n  fix: " + we.Fix
			}
			return "", nil, &usageError{err: errors.New(msg)}
		}
		return "", nil, &usageError{err: fmt.Errorf("%s: %w", file, err)}
	}
	return file, src, nil
}

// seqErr words an error of a sequence command for the user: a source error as FILE:LINE:COL:
// message and the fix (exit 2), a refusal that names a step's line with that line.
func seqErr(what, file string, err error) error {
	loc, ok := seq.Locate(err)
	if !ok {
		if pe, isPod := tcpclient.AsPodError(err); isPod {
			if startOn := startOnRefusal(pe); startOn != "" {
				return &shownRefusal{msg: what + ": the pod refused: " + startOn, pe: pe}
			}
			return refusedError(what, pe)
		}
		return fmt.Errorf("%s: %w", what, err)
	}
	if loc.IsCompileError() {
		return &usageError{err: errors.New(loc.Format(file))}
	}
	pe, _ := tcpclient.AsPodError(err)
	coded, _ := codedRefusal(pe)
	return &shownRefusal{msg: fmt.Sprintf("%s:%d: %s", file, loc.Line, coded), pe: pe}
}

// startOnRefusal words BP0113 for start_on, which has no step ("Step -1 (line 0)"): the reason, the pod's
// detail and its fix. "" for any other refusal.
func startOnRefusal(pe *tcpclient.PodError) string {
	if !strings.EqualFold(strings.TrimSpace(pe.Code), "BP0113") {
		return ""
	}
	if step, ok := pe.Args["step"].(float64); !ok || step != -1 {
		return ""
	}
	reason, _ := pe.Args["reason"].(string)
	detail, _ := pe.Args["detail"].(string)
	fix, _ := pe.Args["fix"].(string)
	text := fmt.Sprintf("BP0113: start_on cannot wait for its edge (%s): %s", reason, strings.TrimSpace(detail))
	if strings.TrimSpace(fix) != "" {
		text += "; " + strings.TrimSpace(fix)
	}
	return text + " (" + errcatalog.DocsURL("BP0113") + ")"
}

// runSeqCheck is the pod's dry-run compile (`seq check --pod`).
func runSeqCheck(g *globalFlags, target string, jsonOut bool, out io.Writer) error {
	return runSeqCheckOn(g, target, jsonOut, true, out)
}

// runSeqCheckOn compiles on this computer (the pod's compiler built as WebAssembly, no pod needed) or, with
// onPod, asks the pod for a dry-run compile.
func runSeqCheckOn(g *globalFlags, target string, jsonOut, onPod bool, out io.Writer) error {
	file, src, err := seqSource(target)
	if err != nil {
		return err
	}
	if !onPod {
		return seqCheckOffline(file, target, src, jsonOut, out)
	}
	c, where, closeConn, err := seqOpen(g, "seq check", false)
	if err != nil {
		return err
	}
	defer closeConn()
	if strings.Contains(src.Text, "wait_for") {
		if err := requireSeqWait(c, g.effectiveTimeout(seqCompileTimeout), "bp.wait_for"); err != nil {
			return err
		}
	}
	if what := usesFlow(src.Text); what != "" {
		if err := requireSeqFlow(c, g.effectiveTimeout(seqCompileTimeout), what); err != nil {
			return err
		}
	}
	if err := requireSeqTasks(c, g.effectiveTimeout(seqCompileTimeout), src.Text); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), g.effectiveTimeout(seqCompileTimeout))
	defer cancel()
	info, err := seq.Compile(ctx, c, src, true)
	if err != nil {
		if jsonOut {
			if loc, ok := seq.Locate(err); ok && loc.IsCompileError() {
				b, _ := json.Marshal(map[string]any{"ok": false, "file": file, "code": loc.Code, "line": loc.Line,
					"col": loc.Col, "message": loc.Message, "fix": loc.Fix})
				fmt.Fprintln(out, string(b))
			}
		}
		return seqErr("seq check", file, err)
	}
	if jsonOut {
		params := info.Params
		if params == nil {
			params = []seq.Param{}
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "file": file, "steps": info.Steps, "prog_bytes": info.ProgBytes, "params": params})
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "%s: compiles on %s (%d steps, %d program bytes)\n", target, where, info.Steps, info.ProgBytes)
	if len(info.Params) > 0 {
		var ps []string
		for _, p := range info.Params {
			if p.Required {
				ps = append(ps, p.Name+" (required)")
			} else {
				ps = append(ps, p.Name)
			}
		}
		fmt.Fprintf(out, "parameters (--arg name=value): %s\n", strings.Join(ps, ", "))
	}
	return nil
}

// seqWiring is the pin names of the wiring profile --wiring-profile names, as name to LA channel
// for the run request. nil without that flag: the pod then uses its own default profile.
func seqWiring(g *globalFlags, warn io.Writer) (map[string]any, error) {
	if g.wiringProfile == "" {
		return nil, nil
	}
	w := loadPodWiring(g, warn)
	m := wiringNames(w)
	if len(m) == 0 {
		fmt.Fprintf(warn, "Warning: wiring profile %s names no pins; the sequence can use channel numbers only\n", g.wiringProfile)
		return nil, nil
	}
	if b, _ := json.Marshal(m); len(b) > 480 {
		return nil, usageErrorf("wiring profile %s has too many pin names to send with a run (%d bytes of 480)", g.wiringProfile, len(b))
	}
	return m, nil
}

// wiringNames lists a profile's roles and signal names with their LA channel.
func wiringNames(w *podWiring) map[string]any {
	if w == nil {
		return nil
	}
	m := map[string]any{}
	for role, la := range map[string]*int{"swd_swclk": w.SwdSwclk, "swd_swdio": w.SwdSwdio,
		"jtag_tck": w.JtagTck, "jtag_tms": w.JtagTms, "jtag_tdi": w.JtagTdi, "jtag_tdo": w.JtagTdo, "jtag_trst": w.JtagTrst,
		"i2c_sda": w.I2cSda, "i2c_scl": w.I2cScl, "spi_sclk": w.SpiSclk, "spi_mosi": w.SpiMosi,
		"spi_miso": w.SpiMiso, "spi_cs": w.SpiCs, "uart_rx": w.UartRx, "uart_tx": w.UartTx} {
		if la != nil {
			m[role] = *la
		}
	}
	for _, s := range w.Signals {
		if s.Name != "" && s.LA >= 1 {
			m[s.Name] = s.LA
		}
	}
	return m
}

var seqPinPattern = regexp.MustCompile(`^[0-9]+$`)

// normalized checks the timing flags: --require takes bounded or hard, a pin is an LA channel number, LA<n> or a wiring name.
func (f seqRunFlags) normalized() (seqRunFlags, error) {
	switch f.safeStateOn {
	case "", "emergency", "any_fault":
	default:
		return f, usageErrorf("--safe-state-on takes emergency or any_fault, not %q", f.safeStateOn)
	}
	if f.linkTimeoutSet {
		switch {
		case f.linkTimeout < 0 || (f.linkTimeout > 0 && f.linkTimeout < 200*time.Millisecond) || f.linkTimeout > 10*time.Minute:
			return f, usageErrorf("--link-timeout is 200ms to 10m, or 0 for off, not %s", f.linkTimeout)
		case f.linkTimeout > 0 && !f.async:
			return f, usageErrorf("--link-timeout is the heartbeat of an --async run: a run without --async sends no commands while it runs, so the pod would trip it; add --async")
		}
	}
	switch f.require {
	case "", "bounded", "hard":
	default:
		return f, usageErrorf("--require takes bounded or hard, not %q", f.require)
	}
	for name, p := range map[string]*string{"--trigger-out": &f.triggerOut, "--mark-steps": &f.markSteps} {
		*p = strings.TrimSpace(*p)
		if seqPinPattern.MatchString(*p) {
			*p = "LA" + *p
		}
		if strings.ContainsAny(*p, " \t\"") {
			return f, usageErrorf("%s takes a pin: an LA channel number, LA5 or a wiring name, not %q", name, *p)
		}
	}
	if f.startOn == "" {
		if f.startTimeout != 0 {
			return f, usageErrorf("--start-timeout is how long --start-on waits for its edge: give --start-on too")
		}
		return f, nil
	}
	if _, err := seq.ParseStartOn(f.startOn); err != nil {
		return f, usageErrorf("%v", err)
	}
	if f.startTimeout < 0 || f.startTimeout > 10*time.Minute || (f.startTimeout > 0 && f.startTimeout < time.Millisecond) {
		return f, usageErrorf("--start-timeout is 1ms to 10m, not %s", f.startTimeout)
	}
	if f.triggerOut != "" {
		return f, usageErrorf("--start-on cannot be combined with --trigger-out: t0 is the external edge, not the pod's own (BP0113)")
	}
	if f.capture || f.captureADC != "" {
		return f, usageErrorf("--start-on cannot be combined with --capture: a run's capture cannot start on an edge yet (BP0113); capture without --start-on, or use bp.wait_for in the body")
	}
	return f, nil
}

// requireSeqWait refuses ahead when the pod's features table has no sequence_wait: a pod without it would
// not know bp.wait_for or ignore --start-on. A status that cannot be read is not a reason to stop.
func requireSeqWait(c seq.Commander, limit time.Duration, what string) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	raw, err := c.Command(ctx, features.StatusRequest())
	if err != nil {
		return nil
	}
	if ok, err := features.Has(raw, "sequence_wait"); err == nil && !ok {
		return &updatePodError{msg: what + " needs pod firmware that can wait for an edge (sequence_wait): update the pod with `benchpod flash-self`, or run without it"}
	}
	return nil
}

// flowRe finds the control flow and serial waits that need sequence_flow (features revision 35): if, for, while at the
// start of a line, a deadline block, break and continue, and the UART and CAN waits.
var flowRe = regexp.MustCompile(`(?m)^\s*(if|for|while|break|continue)\b|\bwith\s+deadline\(|\buart\.wait_for\(|\bcan\.wait_for\(`)

// usesFlow names the first construct of src that needs sequence_flow, "" when none.
func usesFlow(text string) string {
	m := flowRe.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	switch {
	case m[1] != "":
		return "`" + m[1] + "`"
	case strings.Contains(m[0], "deadline"):
		return "`with deadline(...)`"
	case strings.Contains(m[0], "uart"):
		return "`bp.uart.wait_for`"
	}
	return "`bp.can.wait_for`"
}

// requireSeqFlow refuses ahead when the pod's features table has no sequence_flow: a pod without it would
// compile the program and refuse the control flow itself. A status that cannot be read is not a reason to stop.
func requireSeqFlow(c seq.Commander, limit time.Duration, what string) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	raw, err := c.Command(ctx, features.StatusRequest())
	if err != nil {
		return nil
	}
	if ok, err := features.Has(raw, "sequence_flow"); err == nil && !ok {
		return &updatePodError{msg: what + " needs pod firmware with control flow and serial waits in sequences (sequence_flow): update the pod with `benchpod flash-self`, or write the sequence without it"}
	}
	return nil
}

var taskRe = regexp.MustCompile(`\bwith\s+task\(`)

// requireSeqTasks refuses ahead when the source has a `with task(...)` block and the pod's features table has no
// sequence_tasks (revision 37). A status that cannot be read is not a reason to stop.
func requireSeqTasks(c seq.Commander, limit time.Duration, text string) error {
	if !taskRe.MatchString(text) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	raw, err := c.Command(ctx, features.StatusRequest())
	if err != nil {
		return nil
	}
	if ok, err := features.Has(raw, "sequence_tasks"); err == nil && !ok {
		return &updatePodError{msg: "`with task(...)` needs pod firmware with sequence tasks (sequence_tasks, features revision 37): update the pod with `benchpod flash-self`, or write the sequence without tasks"}
	}
	return nil
}

// requireSeqTiming refuses ahead when the pod's features table has no sequence_timing: a pod
// without it would run the program and ignore the timing options. A status that cannot be read is
// not a reason to stop: the run reports its own refusal.
func requireSeqTiming(c seq.Commander, limit time.Duration, require string) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	raw, err := c.Command(ctx, features.StatusRequest())
	if err != nil {
		return nil
	}
	if ok, err := features.Has(raw, "sequence_timing"); err == nil && !ok {
		return &updatePodError{msg: "--require, --trigger-out, --mark-steps and --allow-overlap need pod firmware with timing levels (sequence_timing): update the pod with `benchpod flash-self`, or run without them"}
	}
	if require == "hard" {
		if ok, err := features.Has(raw, "sequence_hard"); err == nil && !ok {
			return &updatePodError{msg: "--require hard needs pod firmware with hard timing (sequence_hard): update the pod with `benchpod flash-self`, or use --require bounded"}
		}
	}
	return nil
}

// safetyRe finds what needs sequence_safety (features revision 36) in a program: a safe_state block, a monitor
// and a max_duration limit.
var safetyRe = regexp.MustCompile(`\bwith\s+safe_state\(|\bmonitor\(|\bmax_duration\s*=`)

// usesSafety names the first construct of src that needs sequence_safety, "" when none.
func usesSafety(text string) string {
	m := safetyRe.FindString(text)
	switch {
	case m == "":
		return ""
	case strings.Contains(m, "safe_state"):
		return "`with safe_state():`"
	case strings.Contains(m, "monitor"):
		return "`monitor(...)`"
	}
	return "`max_duration=`"
}

// podHasSafety reads the pod's features table: has is whether it has sequence_safety, known false when the
// status cannot be read (the caller then stays with what the pod answers itself).
func podHasSafety(c seq.Commander, limit time.Duration) (has, known bool) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	raw, err := c.Command(ctx, features.StatusRequest())
	if err != nil {
		return false, false
	}
	ok, err := features.Has(raw, "sequence_safety")
	if err != nil {
		return false, false
	}
	return ok, true
}

// seqMaxRunTimeout is the longest body the pod runs (timeout_s up to 600; a larger value is ignored and 60 s is used).
const seqMaxRunTimeout = 600 * time.Second

func runSeqRun(g *globalFlags, target string, f seqRunFlags, out, warn io.Writer, interrupt <-chan struct{}) error {
	file, src, err := seqSource(target)
	if err != nil {
		return err
	}
	args, err := seq.ParseArgs(f.args)
	if err != nil {
		return &usageError{err: err}
	}
	if f, err = f.normalized(); err != nil {
		return err
	}
	wiring, err := seqWiring(g, warn)
	if err != nil {
		return err
	}
	var capOpt *seq.CaptureOption
	var pins map[int]seq.StepPin
	if f.capture {
		capOpt, pins, err = seqCaptureOption(g, src, f, warn)
		if err != nil {
			return err
		}
	}
	c, where, closeConn, err := seqOpen(g, "seq run", f.async)
	if err != nil {
		return err
	}
	defer closeConn()
	opts := seq.RunOptions{Args: args, Wiring: wiring, Async: f.async, Interrupt: interrupt,
		Require: f.require, TriggerOut: f.triggerOut, MarkSteps: f.markSteps, AllowOverlap: f.allowOverlap, Capture: capOpt}
	if f.startOn != "" {
		opts.StartOn, _ = seq.ParseStartOn(f.startOn) // checked in normalized
		opts.StartTimeoutMS = int(f.startTimeout / time.Millisecond)
	}
	if g.timeout > seqMaxRunTimeout {
		return usageErrorf("--timeout %s is over the longest run the pod takes, %s (it would silently use 60 s)", g.timeout, seqMaxRunTimeout)
	}
	if g.timeout > 0 {
		opts.TimeoutS = g.timeout.Seconds()
	}
	// Refuse what the pod's firmware cannot do before anything is sent: a pod without the feature would answer
	// the compile with its own BP0099 (exit 2) instead of "update the pod" (exit 7).
	if opts.HasWait() || strings.Contains(src.Text, "wait_for") {
		what := "bp.wait_for"
		if opts.HasWait() {
			what = "--start-on"
		}
		if err := requireSeqWait(c, g.effectiveTimeout(seqCompileTimeout), what); err != nil {
			return err
		}
	}
	if what := usesFlow(src.Text); what != "" {
		if err := requireSeqFlow(c, g.effectiveTimeout(seqCompileTimeout), what); err != nil {
			return err
		}
	}
	if err := requireSeqTasks(c, g.effectiveTimeout(seqCompileTimeout), src.Text); err != nil {
		return err
	}
	if opts.HasTiming() {
		if err := requireSeqTiming(c, g.effectiveTimeout(seqCompileTimeout), f.require); err != nil {
			return err
		}
	}
	// The safety options. A pod without sequence_safety refuses what needs it, or would ignore an option: say so
	// first (exit 7). The heartbeat of an async run is on by default when the pod has the feature.
	what := usesSafety(src.Text)
	if f.safeStateOn != "" {
		opts.SafeStateOn = f.safeStateOn
	}
	if f.linkTimeoutSet {
		ms := int(f.linkTimeout / time.Millisecond)
		opts.LinkTimeoutMS = &ms
	}
	if what == "" && opts.HasSafety() {
		what = "--safe-state-on and --link-timeout"
	}
	hasSafety, known := false, false
	if what != "" || f.async {
		hasSafety, known = podHasSafety(c, g.effectiveTimeout(seqCompileTimeout))
	}
	if what != "" && known && !hasSafety {
		return &updatePodError{msg: what + " needs pod firmware with sequence safety (sequence_safety, features revision 36): update the pod with `benchpod flash-self`, or run without it"}
	}
	if f.async && !f.linkTimeoutSet && hasSafety {
		ms := seq.LinkTimeoutLocalMS
		if _, cloud := c.(*cloudpod.Client); cloud {
			ms = seq.LinkTimeoutCloudMS
		}
		opts.LinkTimeoutMS = &ms
	}
	cctx, cancel := context.WithTimeout(context.Background(), seqCompileTimeout)
	info, err := seq.Compile(cctx, c, src, false)
	cancel()
	if err != nil {
		return seqErr("seq run", file, err)
	}
	opts.ProgHash = info.ProgHash
	res, err := seq.Run(context.Background(), c, opts)
	if err != nil && opts.ProgHash != "" && isNoProgram(err) {
		// The pod holds one program for every client: the web app, an MCP session or another connection compiled
		// another one since this compile. Compile again and run it once more.
		cctx, cancel := context.WithTimeout(context.Background(), seqCompileTimeout)
		info, cerr := seq.Compile(cctx, c, src, false)
		cancel()
		if cerr != nil {
			return seqErr("seq run", file, cerr)
		}
		opts.ProgHash = info.ProgHash
		res, err = seq.Run(context.Background(), c, opts)
	}
	if err != nil {
		return seqErr("seq run", file, err)
	}
	if res.RanToEnd {
		fmt.Fprintln(warn, "Note: Ctrl-C did not stop the run: this pod firmware cannot stop a synchronous run, so it ran to its end (finally included). Use --async to be able to stop a run.")
	}
	if capOpt != nil {
		seqReadCapture(c, res.Result, pins, capOpt, f, warn)
	}
	if f.jsonOut {
		fmt.Fprintln(out, seqJSON(res, capOpt != nil))
	} else {
		res.Result.Render(out, target, where, res.Interrupted)
	}
	return seqVerdictExit(res.Result)
}

// seqVerdictExit is the exit code of a run: 0 for passed, 1 when the device under test failed, 10 for a bench
// fault, 11 when the run proved nothing.
func seqVerdictExit(r *seq.Result) error {
	switch v, _ := r.Verdict(); v {
	case "passed":
		return nil
	case "error":
		return &silentExit{code: exitBenchError}
	case "inconclusive":
		return &silentExit{code: exitInconclusive}
	}
	return &silentExit{code: exitError}
}

// isNoProgram says the pod refused the run with BP0106: the program it holds is not the one named by prog_hash.
func isNoProgram(err error) bool {
	pe, ok := tcpclient.AsPodError(err)
	return ok && strings.EqualFold(strings.TrimSpace(pe.Code), "BP0106")
}

// seqCaptureOption turns the capture flags into the run option, and finds which LA channel each
// source line drives so the steps can be matched to edges.
func seqCaptureOption(g *globalFlags, src *seq.Source, f seqRunFlags, warn io.Writer) (*seq.CaptureOption, map[int]seq.StepPin, error) {
	names := map[string]int{}
	for k, v := range wiringNames(loadPodWiring(g, warn)) {
		if n, ok := v.(int); ok {
			names[k] = n
		}
	}
	pins := seq.SourcePins(src, names)
	o := &seq.CaptureOption{RateHz: f.captureRate}
	switch f.captureADC {
	case "", "ext", "cal1", "cal2", "current_in":
		o.ADC = f.captureADC
	default:
		return nil, nil, usageErrorf("--capture-adc %q: use ext, cal1, cal2 or current_in", f.captureADC)
	}
	switch {
	case f.captureLA != "" && f.captureLA != "*":
		for _, a := range strings.Split(f.captureLA, ",") {
			n, ok := seq.ResolvePin(a, names)
			if !ok {
				return nil, nil, usageErrorf("--capture: %q is not an LA channel (1 to 14, laN or a wiring name)", strings.TrimSpace(a))
			}
			o.LA = append(o.LA, n)
		}
	case f.captureLA == "*" || o.ADC == "":
		o.LA = seq.WithChannels(seq.DrivenChannels(pins), seq.WaitChannels(src, names))
		if len(o.LA) == 0 {
			for n := 1; n <= 14; n++ {
				o.LA = append(o.LA, n)
			}
		}
	}
	return o, pins, nil
}

// seqReadCapture reads the run's samples back, matches the steps to them and saves them. A
// failure is a warning: the run itself is done.
func seqReadCapture(c seq.Commander, res *seq.Result, pins map[int]seq.StepPin, o *seq.CaptureOption, f seqRunFlags, warn io.Writer) {
	if res.Capture == nil {
		fmt.Fprintln(warn, "Warning: the pod's result has no capture: this firmware has no sequence_capture feature (update the pod)")
		return
	}
	if !res.Capture.Readable() {
		return
	}
	ch, ok := c.(seq.Chunker)
	if !ok {
		fmt.Fprintln(warn, "Warning: the capture cannot be read over embeddedci.com; use a LAN or USB connection to measure the steps")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := seq.ReadCapture(ctx, ch)
	if err != nil {
		fmt.Fprintf(warn, "Warning: reading the capture failed: %v\n", err)
		return
	}
	res.Measure(s, pins)
	if f.save != "" {
		if err := seqSave(f.save, s, o); err != nil {
			fmt.Fprintf(warn, "Warning: %v\n", err)
		}
	}
}

func seqSave(path string, s *seq.Samples, o *seq.CaptureOption) error {
	if len(s.LA) > 0 {
		fh, err := os.Create(path)
		if err != nil {
			return fmt.Errorf("--save: %w", err)
		}
		err = s.WriteVCD(fh, o.LA)
		if cerr := fh.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("--save: %w", err)
		}
	}
	if len(s.ADC) > 0 {
		ap := strings.TrimSuffix(path, filepath.Ext(path)) + ".adc.csv"
		fh, err := os.Create(ap)
		if err != nil {
			return fmt.Errorf("--save: %w", err)
		}
		err = s.WriteADCCSV(fh)
		if cerr := fh.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("--save: %w", err)
		}
	}
	return nil
}

// seqJSON is the pod's result; with a capture each step also carries what was measured.
func seqJSON(res *seq.Outcome, capture bool) string {
	raw := strings.TrimSpace(string(res.Raw))
	var doc map[string]json.RawMessage
	if json.Unmarshal(res.Raw, &doc) != nil {
		return raw
	}
	if capture {
		var steps []map[string]json.RawMessage
		if json.Unmarshal(doc["steps"], &steps) == nil && len(steps) == len(res.Result.Steps) {
			for i, st := range res.Result.Steps {
				for k, v := range map[string]*float64{"measured_us": st.MeasuredUS, "error_us": st.ErrorUS, "measured_width_us": st.WidthUS} {
					if v != nil {
						steps[i][k], _ = json.Marshal(math.Round(*v*1000) / 1000)
					}
				}
			}
			doc["steps"], _ = json.Marshal(steps)
		}
	}
	// Always the verdict, so a script reads one field: schema 1 is this shape.
	v, reason := res.Result.Verdict()
	doc["schema"] = json.RawMessage("1")
	doc["verdict"], _ = json.Marshal(v)
	if reason != "" {
		doc["verdict_reason"], _ = json.Marshal(reason)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return string(b)
}

// seqCheckOffline compiles with the pod's compiler as WebAssembly: the same errors, no connection.
func seqCheckOffline(file, target string, src *seq.Source, jsonOut bool, out io.Writer) error {
	ctx := context.Background()
	eng, err := engine.New(ctx)
	if err != nil {
		return fmt.Errorf("seq check: %w", err)
	}
	defer eng.Close(ctx)
	doc, err := eng.Compile(ctx, src.Text, src.LineOffset)
	if err != nil {
		return fmt.Errorf("seq check: %w", err)
	}
	if ok, _ := doc["ok"].(bool); !ok {
		num := func(k string) int { f, _ := doc[k].(float64); return int(f) }
		str := func(k string) string { s, _ := doc[k].(string); return s }
		loc := seq.Location{Code: "BP0099", Line: num("line"), Col: num("col"), Step: -1,
			Message: seq.PodWords(str("message")), Fix: seq.PodWords(str("fix"))}
		if jsonOut {
			b, _ := json.Marshal(map[string]any{"ok": false, "file": file, "code": loc.Code, "line": loc.Line,
				"col": loc.Col, "message": loc.Message, "fix": loc.Fix})
			fmt.Fprintln(out, string(b))
		}
		return &usageError{err: errors.New(loc.Format(file))}
	}
	steps, _ := doc["steps"].(float64)
	var params []seq.Param
	if raw, ok := doc["params"].([]any); ok {
		for _, p := range raw {
			if m, ok := p.(map[string]any); ok {
				name, _ := m["name"].(string)
				req, _ := m["required"].(bool)
				params = append(params, seq.Param{Name: name, Required: req})
			}
		}
	}
	if jsonOut {
		if params == nil {
			params = []seq.Param{}
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "file": file, "steps": int(steps), "params": params})
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "%s: compiles (%d steps)\n", target, int(steps))
	printSeqParams(out, params)
	return nil
}

func printSeqParams(out io.Writer, params []seq.Param) {
	if len(params) == 0 {
		return
	}
	var ps []string
	for _, p := range params {
		if p.Required {
			ps = append(ps, p.Name+" (required)")
		} else {
			ps = append(ps, p.Name)
		}
	}
	fmt.Fprintf(out, "parameters (--arg name=value): %s\n", strings.Join(ps, ", "))
}
