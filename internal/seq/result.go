package seq

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"
)

// Result is the pod's result JSON of a run.
type Result struct {
	OK     *bool           `json:"ok"`
	RunID  uint64          `json:"run_id"`
	Status string          `json:"status"` // done, failed or aborted
	Value  json.RawMessage `json:"value"`
	Steps  []Step          `json:"steps"`
	Faults []Fault         `json:"faults"`
	Checks []Check         `json:"checks"`
	// Timing summarizes the bounded and hard steps; TriggerOut is the trigger_out option's pulse; MarkSteps the
	// mark_steps pin. nil when the pod reports none (firmware without timing levels).
	Timing     *Timing     `json:"timing"`
	TriggerOut *TriggerOut `json:"trigger_out"`
	MarkSteps  *struct {
		LA int `json:"la"`
	} `json:"mark_steps"`
	// Capture is the run's capture report (a run with the capture option).
	Capture *CaptureInfo `json:"capture"`
	// T0Source is "timer" (the run started when the pod was ready) or "start_on" (t0 is an edge); StartOn is
	// that edge's report and T0EdgeFPGATS where it falls on the FPGA counter (firmware with sequence_wait).
	// StepsCut counts the occurrences at the end of Steps that did not fit the reply; StepsTruncated
	// summarizes the occurrences of a looping run the pod did not list (firmware with sequence_flow).
	StepsCut       int             `json:"steps_cut"`
	StepsTruncated *StepsTruncated `json:"steps_truncated"`
	T0Source       string          `json:"t0_source"`
	StartOn        *StartOnInfo    `json:"start_on"`
	T0EdgeFPGATS   *int64          `json:"t0_edge_fpga_ts"`
}

// StepsTruncated is steps_truncated: the pod lists the first 128 occurrences, then each step's last one;
// Dropped were left out and PerStep has the counts of every step that ran more than once.
type StepsTruncated struct {
	Dropped int        `json:"dropped"`
	PerStep []StepStat `json:"per_step"`
}

// StepStat is one step's totals over all its occurrences (late in nanoseconds).
type StepStat struct {
	I          int     `json:"i"`
	Count      int     `json:"count"`
	Faults     int     `json:"faults"`
	LateMinNS  int64   `json:"late_min_ns"`
	LateMaxNS  int64   `json:"late_max_ns"`
	LateMeanNS float64 `json:"late_mean_ns"`
}

// StartOnInfo is the result's start_on object: the edge the run started on. Seen is false when no edge
// came within the timeout (a start_timeout fault, nothing ran). Times are microseconds.
type StartOnInfo struct {
	LA         int      `json:"la"`
	Edge       string   `json:"edge"`
	TimeoutUS  int64    `json:"timeout_us"`
	Seen       bool     `json:"seen"`
	WaitedUS   *float64 `json:"waited_us"`
	SeenLateUS *float64 `json:"seen_late_us"`
}

// Timing is the run's summary of its bounded and hard steps.
type Timing struct {
	BoundedSteps int `json:"bounded_steps"`
	// HardSteps counts the steps that ran hard (BoundedSteps counts the bounded ones only); FPGA is the
	// FPGA clock summary of a run with hard steps, nil when the pod could not sync it (the hard steps
	// then ran bounded) or reports none.
	HardSteps   int         `json:"hard_steps"`
	FPGA        *FPGATiming `json:"fpga"`
	MaxLateUS   float64     `json:"max_late_us"`
	MaxLateStep int         `json:"max_late_step"`
	MaxMaskedNS int64       `json:"max_masked_ns"`
	MaxPostNS   int64       `json:"max_post_ns"`
	// LateDecisions counts the decisions that came later than planned (the pod moved the timeline instead of
	// running the next step late); LateDecisionMaxUS is the largest (firmware with sequence_flow).
	LateDecisions     int     `json:"late_decisions"`
	LateDecisionMaxUS float64 `json:"late_decision_max_us"`
}

// FPGATiming is timing.fpga: the FPGA's clock (24 MHz) against the sequence clock in ppm, where t0 falls
// on its counter, and the executor's own times over the hard steps in nanoseconds.
type FPGATiming struct {
	ClkHz    int64   `json:"clk_hz"`
	T0TS     int64   `json:"t0_ts"`
	PPM      float64 `json:"ppm"`
	ArmNS    *int64  `json:"arm_ns"`
	StatusNS *int64  `json:"status_ns"`
	SlackNS  *int64  `json:"slack_ns"`
	PrepNS   *int64  `json:"prep_ns"`
	CheckNS  *int64  `json:"check_ns"`
	GapNS    *int64  `json:"gap_ns"`
}

// TriggerOut is the pulse of the trigger_out run option: times in microseconds since t0 (negative:
// before it). WithStep is the step whose write carried the pulse, nil when it went alone.
type TriggerOut struct {
	LA       int      `json:"la"`
	IssuedUS *int64   `json:"issued_us"`
	EffectUS *float64 `json:"effect_us"`
	LateNS   *int64   `json:"late_ns"`
	OK       *bool    `json:"ok"`
	WithStep *int     `json:"with_step"`
}

// Step is one command the run issued. Times are microseconds since the start of its section.
type Step struct {
	I         int             `json:"i"`
	Line      int             `json:"line"`
	Cmd       string          `json:"cmd"`
	Sec       string          `json:"sec"`
	PlannedUS *int64          `json:"planned_us"`
	IssuedUS  *int64          `json:"issued_us"`
	EndUS     *int64          `json:"end_us"`
	LateUS    *int64          `json:"late_us"`
	EffectUS  *float64        `json:"effect_us"`
	OK        *bool           `json:"ok"`
	Ran       *bool           `json:"ran"`
	Data      json.RawMessage `json:"data"`
	// Timing level fields (firmware with sequence_timing): hard, bounded or best_effort for a body step,
	// the pod resource, and for a bounded or hard step the time the change reached the pin (EffectUS),
	// how long interrupts were off (MaskedNS, 0 for a hard step) and how late its write started
	// (LateNS; for a hard step, the edge against the plan on the FPGA's timestamp).
	Level        string `json:"level"`
	Resource     string `json:"resource"`
	MaskedNS     *int64 `json:"masked_ns"`
	LateNS       *int64 `json:"late_ns"`
	ConflictWith *int   `json:"conflict_with"`
	Trigger      bool   `json:"trigger"`
	Chained      bool   `json:"chained"`
	Unsplit      bool   `json:"unsplit"`
	// Hard steps (firmware with sequence_hard): the effect on the FPGA counter in 24 MHz clocks (the
	// scale of timing.fpga.t0_ts), an arm that failed so the step ran bounded and late, and a missed
	// guarantee (off its plan by more than one FPGA clock, deferred, not applied as armed).
	FPGATS          *int64 `json:"fpga_ts"`
	RanBounded      bool   `json:"ran_bounded"`
	GuaranteeBroken bool   `json:"guarantee_broken"`
	// A bp.wait_for step (Cmd "wait_for", firmware with sequence_wait): the pin and edge it watched, its timeout,
	// when the edge happened (EdgeUS, microseconds since t0; "measured_us" in the pod's JSON), how long the wait
	// took (WaitedUS), how late the pod saw it (SeenLateUS: the steps after it moved by that much) and whether the
	// edge's time is the pod's poll time because the FPGA sync edges failed (EdgeFromPoll). AfterEdge marks the
	// first step after a wait (or start_on's edge) that moved to the reaction time.
	LA           *int     `json:"la"`
	Edge         string   `json:"edge"`
	TimeoutUS    *int64   `json:"timeout_us"`
	EdgeUS       *float64 `json:"measured_us"`
	WaitedUS     *float64 `json:"waited_us"`
	SeenLateUS   *float64 `json:"seen_late_us"`
	EdgeFromPoll bool     `json:"edge_from_poll"`
	AfterEdge    bool     `json:"after_edge"`

	// Control flow (firmware with sequence_flow): Iter is the iteration numbers of the loops around the
	// step, outermost first (empty outside a loop); AnchorUS how far jumps and late decisions moved the
	// timeline before it (microseconds, omitted when 0); AfterDecision a step moved to 20 us after a decision;
	// Expired a deadline or polled wait that ran out. Cmd "deadline" is a with deadline() block, "wait_for" without
	// a pin a polled wait, "uart.wait_for" and "can.wait_for" the serial waits.
	Iter          []int    `json:"iter"`
	AnchorUS      *float64 `json:"anchor_us"`
	AfterDecision bool     `json:"after_decision"`
	Expired       bool     `json:"expired"`

	// Set by Measure from the capture (microseconds since t0): when the effect was seen, its
	// difference from the plan, and a pulse's width.
	MeasuredUS *float64 `json:"-"`
	ErrorUS    *float64 `json:"-"`
	WidthUS    *float64 `json:"-"`
}

// timingCat is the fault category of a bounded step that started later than its bound: a
// warning, the step ran and the run's status does not change. With GuaranteeBroken (a hard step
// that missed its guarantee) it fails the run.
const timingCat = "timing"

// Fault is why a run failed.
type Fault struct {
	Cat     string `json:"cat"`
	Step    int    `json:"step"`
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// GuaranteeBroken: a hard step landed off its plan by more than one FPGA clock, was deferred,
	// collided, replaced, not applied as armed, or ran bounded. It fails the run.
	GuaranteeBroken bool `json:"guarantee_broken"`
}

// Check is one check() of the sequence.
type Check struct {
	Line    int    `json:"line"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// ParseResult decodes the result JSON.
func ParseResult(raw []byte) (*Result, error) {
	var r Result
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("the result is not JSON: %w", err)
	}
	return &r, nil
}

// failing says a fault fails the run under the default policy: timing, capture and unsplit faults
// are warnings (the step ran), except a timing fault of a hard step that broke its guarantee.
func failing(f Fault) bool {
	switch f.Cat {
	case "timing":
		return f.GuaranteeBroken
	case "capture", "unsplit":
		return false
	}
	return true
}

// benchOwned is a fault of the bench (the pod or the link), not of the device under test.
func benchOwned(f Fault) bool {
	switch f.Cat {
	case "step_error", "connection", "start_timeout":
		return true
	case timingCat:
		return true // only a broken hard guarantee gets here (failing); a late bounded step is a warning
	}
	return false
}

// Verdict is passed, failed (a fault of the device under test or a failed check), error (a fault
// of the bench) or inconclusive (the run stopped early with no failing fault). The reason is empty
// for passed.
func (r *Result) Verdict() (verdict, reason string) {
	for _, f := range r.Faults {
		if failing(f) && benchOwned(f) {
			return "error", fmt.Sprintf("%s: %s", dash(f.Cat), f.Message)
		}
	}
	for _, f := range r.Faults {
		if failing(f) {
			return "failed", fmt.Sprintf("%s: %s", dash(f.Cat), f.Message)
		}
	}
	for _, c := range r.Checks {
		if !c.OK {
			return "failed", fmt.Sprintf("check at line %d: %s", c.Line, c.Message)
		}
	}
	if r.OK != nil && !*r.OK {
		return "failed", "the pod reported the run as not ok"
	}
	if r.Status != "done" {
		return "inconclusive", fmt.Sprintf("the run ended %s with no failing fault; the steps after the stop did not run", r.Status)
	}
	return "passed", ""
}

// Passed is true for a run whose verdict is passed.
func (r *Result) Passed() bool {
	v, _ := r.Verdict()
	return v == "passed"
}

// failures counts the faults that fail a run: a timing fault is a warning.
func (r *Result) failures() int {
	n := 0
	for _, f := range r.Faults {
		if failing(f) {
			n++
		}
	}
	return n
}

// level is the LEVEL column of a step: what the pod reported, best_effort for an older pod's step
// that ran its whole command, "-" for a setup step.
func (s Step) level() string {
	switch {
	case s.IsWait() || s.IsDeadline():
		return "wait"
	case s.Level != "":
		return s.Level
	case s.Unsplit && s.Sec != "setup":
		return "best_effort"
	}
	return "-"
}

// IsWait says the step is a bp.wait_for.
func (s Step) IsWait() bool {
	return s.Cmd == "wait_for" || s.Cmd == "uart.wait_for" || s.Cmd == "can.wait_for"
}

// IsDeadline says the entry is a with deadline() block.
func (s Step) IsDeadline() bool { return s.Cmd == "deadline" }

// iterText is the ITER column: "2" or "1.0" for nested loops, "-" outside a loop.
func (s Step) iterText() string {
	if len(s.Iter) == 0 {
		return "-"
	}
	parts := make([]string, len(s.Iter))
	for i, n := range s.Iter {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, ".")
}

// edgeWord is an edge as words: "rising edge", "either edge".
func edgeWord(e string) string {
	if e == "edge" {
		return "either edge"
	}
	if e == "" {
		e = "rising"
	}
	return e + " edge"
}

// FormatFloatUS is a time in microseconds with a fraction as "250.5 us" or "1.250 ms".
func FormatFloatUS(us float64) string {
	if math.Abs(us) >= 1000 {
		return fmt.Sprintf("%.3f ms", us/1000)
	}
	if us == math.Trunc(us) {
		return fmt.Sprintf("%.0f us", us)
	}
	return fmt.Sprintf("%.1f us", us)
}

// waitNotes are the notes of a wait step (its edge and how long it waited) and of a step after one.
func (s Step) waitNotes() []string {
	var notes []string
	if s.AfterEdge {
		notes = append(notes, "after the edge")
	}
	if s.AfterDecision {
		notes = append(notes, "after a decision")
	}
	if s.AnchorUS != nil && *s.AnchorUS != 0 {
		notes = append(notes, "timeline moved "+FormatFloatUS(*s.AnchorUS))
	}
	if s.IsDeadline() {
		n := "deadline"
		if s.Expired {
			n += " ran out"
		} else {
			n += " not reached"
		}
		if s.WaitedUS != nil {
			n += ", waited " + FormatFloatUS(*s.WaitedUS)
		}
		return append(notes, n)
	}
	if !s.IsWait() {
		return notes
	}
	switch s.Cmd {
	case "uart.wait_for", "can.wait_for":
		what := "UART bytes"
		if s.Cmd == "can.wait_for" {
			what = "CAN frame"
		}
		switch {
		case s.EdgeUS != nil:
			n := fmt.Sprintf("%s seen at %s", what, FormatFloatUS(*s.EdgeUS))
			if s.WaitedUS != nil {
				n += ", waited " + FormatFloatUS(*s.WaitedUS)
			}
			if s.EdgeFromPoll {
				n += " (poll time)"
			}
			return append(notes, n)
		case s.OK != nil && !*s.OK && (s.Ran == nil || *s.Ran):
			n := "no " + what
			if s.TimeoutUS != nil {
				n += " within " + FormatUS(*s.TimeoutUS)
			}
			return append(notes, n)
		}
		return notes
	case "wait_for":
		if s.LA == nil {
			switch {
			case s.OK != nil && !*s.OK && (s.Ran == nil || *s.Ran):
				return append(notes, "condition not met within the timeout")
			case s.WaitedUS != nil:
				return append(notes, "condition met, waited "+FormatFloatUS(*s.WaitedUS))
			}
			return notes
		}
	}
	switch {
	case s.EdgeUS != nil:
		n := fmt.Sprintf("%s on LA%d at %s", edgeWord(s.Edge), derefInt(s.LA), FormatFloatUS(*s.EdgeUS))
		if s.EdgeFromPoll {
			n += " (poll time)"
		}
		if s.WaitedUS != nil {
			n += ", waited " + FormatFloatUS(*s.WaitedUS)
		}
		if s.SeenLateUS != nil {
			n += ", seen " + FormatFloatUS(*s.SeenLateUS) + " late"
		}
		notes = append(notes, n)
	case s.OK != nil && !*s.OK && (s.Ran == nil || *s.Ran):
		n := "no " + edgeWord(s.Edge) + " on LA" + fmt.Sprint(derefInt(s.LA))
		if s.TimeoutUS != nil {
			n += " within " + FormatUS(*s.TimeoutUS)
		}
		notes = append(notes, n)
	}
	return notes
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// t0Line says what t0 was: "t0: timer", or the edge the run started on and how long the pod waited for it.
func (r *Result) t0Line() string {
	if r.StartOn == nil {
		if r.T0Source == "" {
			return ""
		}
		return "t0: " + r.T0Source
	}
	so := r.StartOn
	if !so.Seen {
		return fmt.Sprintf("t0: %s on LA%d: none within %s", edgeWord(so.Edge), so.LA, FormatUS(so.TimeoutUS))
	}
	line := fmt.Sprintf("t0: %s on LA%d", edgeWord(so.Edge), so.LA)
	if so.WaitedUS != nil {
		line += " after waiting " + FormatFloatUS(*so.WaitedUS)
	}
	if so.SeenLateUS != nil {
		line += ", seen " + FormatFloatUS(*so.SeenLateUS) + " late"
	}
	return line
}

// FormatUS is a time in microseconds as "250 us" or "1.250 ms".
func FormatUS(us int64) string {
	if us > -1000 && us < 1000 {
		return fmt.Sprintf("%d us", us)
	}
	return fmt.Sprintf("%.3f ms", float64(us)/1000)
}

func us(p *int64) string {
	if p == nil {
		return "-"
	}
	return FormatUS(*p)
}

// Render prints the run for a person: the steps table, faults, checks, the value, a verdict.
// file names the source in fault lines; where names the pod.
func (r *Result) Render(w io.Writer, file, where string, interrupted bool) {
	fmt.Fprintf(w, "%s run %d on %s\n", file, r.RunID, where)
	if line := r.t0Line(); line != "" {
		fmt.Fprintln(w, line)
	}
	if len(r.Steps) > 0 {
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		flow := r.hasIterations()
		head := "  LINE\tSECTION\tCOMMAND\t"
		if flow {
			head += "ITER\t"
		}
		head += "LEVEL\tPLANNED\tISSUED\tLATE\t"
		if r.Capture != nil {
			head += "MEASURED\tERROR\t"
		}
		fmt.Fprintln(tw, head)
		var worst int64
		for _, s := range r.Steps {
			planned, issued, late := us(s.PlannedUS), us(s.IssuedUS), us(s.LateUS)
			if s.LateNS != nil && s.LateUS != nil {
				late = fmt.Sprintf("%.1f us", float64(*s.LateNS)/1000)
				if s.Level == "hard" && !s.RanBounded {
					late = fmt.Sprintf("%d ns", *s.LateNS) // a hard step is judged in tens of ns
				}
			}
			var notes []string
			switch {
			case s.Ran != nil && !*s.Ran:
				issued, late = "not run", "-"
			case s.OK != nil && !*s.OK:
				notes = append(notes, "failed")
			}
			notes = append(notes, s.waitNotes()...)
			if s.RanBounded {
				notes = append(notes, "ran bounded")
			}
			if s.GuaranteeBroken {
				notes = append(notes, "guarantee broken")
			}
			if s.Chained {
				notes = append(notes, "chained")
			}
			if s.Trigger {
				notes = append(notes, "trigger")
			}
			if s.ConflictWith != nil {
				notes = append(notes, fmt.Sprintf("overlaps step %d", *s.ConflictWith))
			}
			if s.LateUS != nil && *s.LateUS > worst {
				worst = *s.LateUS
			}
			if r.Capture != nil {
				if w := widthNote(s.WidthUS); w != "" {
					notes = append(notes, w)
				}
				fmt.Fprintf(tw, "  %d\t%s\t%s\t%s%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Line, dash(s.Sec), s.Cmd, iterCell(flow, s), s.level(), planned, issued, late,
					usF(s.MeasuredUS, false), usF(s.ErrorUS, true), strings.Join(notes, ", "))
				continue
			}
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s%s\t%s\t%s\t%s\t%s\n", s.Line, dash(s.Sec), s.Cmd, iterCell(flow, s), s.level(), planned, issued, late, strings.Join(notes, ", "))
		}
		tw.Flush()
		fmt.Fprintf(w, "worst lateness: %s\n", FormatUS(worst))
		r.renderTruncated(w)
	}
	r.renderTiming(w)
	r.renderCapture(w)
	warnings := 0
	for _, f := range r.Faults {
		loc := ""
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d: ", file, f.Line)
		}
		code := ""
		if f.Code != "" {
			code = " (" + f.Code + ")"
		}
		label := "fault"
		if !failing(f) {
			label = "warning"
			warnings++
		}
		fmt.Fprintf(w, "%s: %s%s%s [%s, step %d]\n", label, loc, f.Message, code, dash(f.Cat), f.Step)
	}
	for _, c := range r.Checks {
		state := "ok"
		if !c.OK {
			state = "FAILED"
		}
		fmt.Fprintf(w, "check %s:%d: %s: %s\n", file, c.Line, state, c.Message)
	}
	if v := strings.TrimSpace(string(r.Value)); v != "" && v != "null" {
		fmt.Fprintf(w, "value: %s\n", v)
	}
	extra := ""
	if interrupted {
		extra = " (interrupted: the pod aborted the run and ran its finally block)"
	}
	warned := ""
	if warnings > 0 {
		warned = fmt.Sprintf(", %d %s", warnings, plural(warnings, "warning", "warnings"))
	}
	summary := r.Status
	if r.Passed() {
		summary = "done"
	} else if summary == "done" {
		summary = "failed"
	}
	fmt.Fprintf(w, "%s: %d steps, %d faults%s%s\n", summary, len(r.Steps), r.failures(), warned, extra)
	if v, reason := r.Verdict(); reason != "" {
		fmt.Fprintf(w, "verdict: %s (%s)\n", v, reason)
	} else {
		fmt.Fprintf(w, "verdict: %s\n", v)
	}
}

// hasIterations says some step ran inside a loop (the table gets an ITER column).
func (r *Result) hasIterations() bool {
	for _, s := range r.Steps {
		if len(s.Iter) > 0 {
			return true
		}
	}
	return false
}

func iterCell(flow bool, s Step) string {
	if !flow {
		return ""
	}
	return s.iterText() + "\t"
}

// renderTruncated says how many occurrences the pod did not list and what they did: per step, the count,
// faults and late min / mean / max.
func (r *Result) renderTruncated(w io.Writer) {
	if r.StepsCut > 0 {
		fmt.Fprintf(w, "note: %d %s at the end did not fit the reply and are not listed\n", r.StepsCut, plural(r.StepsCut, "occurrence", "occurrences"))
	}
	t := r.StepsTruncated
	if t == nil || t.Dropped == 0 {
		return
	}
	fmt.Fprintf(w, "truncated: the pod listed the first occurrences and each step's last; %d %s not listed (faults and checks cover all)\n",
		t.Dropped, plural(t.Dropped, "occurrence is", "occurrences are"))
	for _, p := range t.PerStep {
		fmt.Fprintf(w, "  step %d: x %d, %d %s, late %.1f / %.1f / %.1f us (min / mean / max)\n", p.I, p.Count, p.Faults,
			plural(p.Faults, "fault", "faults"), float64(p.LateMinNS)/1000, p.LateMeanNS/1000, float64(p.LateMaxNS)/1000)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// renderTiming prints what the pod reported about timing levels: the bounded steps' summary, the
// trigger_out pulse and the mark_steps pin. Nothing for a pod that reports none.
func (r *Result) renderTiming(w io.Writer) {
	if t := r.Timing; t != nil && t.HardSteps > 0 {
		line := fmt.Sprintf("hard: %d %s, worst late %s", t.HardSteps, plural(t.HardSteps, "step", "steps"), r.worstHardLate())
		if f := t.FPGA; f != nil {
			line += fmt.Sprintf(", %.1f ppm", f.PPM)
		} else {
			line += ", FPGA clock not synced (the steps ran bounded)"
		}
		fmt.Fprintln(w, line)
	}
	if t := r.Timing; t != nil && t.BoundedSteps > 0 {
		fmt.Fprintf(w, "bounded: %d %s, worst late %.1f us (step %d), interrupts off up to %.1f us\n",
			t.BoundedSteps, plural(t.BoundedSteps, "step", "steps"), t.MaxLateUS, t.MaxLateStep, float64(t.MaxMaskedNS)/1000)
	}
	if t := r.Timing; t != nil && t.LateDecisions > 0 {
		fmt.Fprintf(w, "late decisions: %d, worst %s (the timeline moved instead of running a step late)\n", t.LateDecisions, FormatFloatUS(t.LateDecisionMaxUS))
	}
	if o := r.TriggerOut; o != nil {
		line := fmt.Sprintf("trigger_out: LA%d", o.LA)
		if o.EffectUS != nil {
			line += fmt.Sprintf(" pulse reached the pin %.1f us from t0", *o.EffectUS)
		}
		if o.WithStep != nil {
			line += fmt.Sprintf(", in step %d's write", *o.WithStep)
		}
		if o.OK != nil && !*o.OK {
			line += " (failed)"
		}
		fmt.Fprintln(w, line)
	}
	if m := r.MarkSteps; m != nil {
		fmt.Fprintf(w, "mark_steps: LA%d toggled with every body step\n", m.LA)
	}
}

// worstHardLate is the largest absolute lateness of the hard steps that ran hard, in ns ("-" when none).
func (r *Result) worstHardLate() string {
	var worst int64
	found := false
	for _, s := range r.Steps {
		if s.Level != "hard" || s.RanBounded || s.LateNS == nil {
			continue
		}
		v := *s.LateNS
		if v < 0 {
			v = -v
		}
		if !found || v > worst {
			worst, found = v, true
		}
	}
	if !found {
		return "-"
	}
	return fmt.Sprintf("%d ns", worst)
}

// usF is a time in microseconds as "1000.30 us" (or ms), signed for an error; "-" when None.
func usF(p *float64, signed bool) string {
	if p == nil {
		return "-"
	}
	sign := ""
	if signed && *p >= 0 {
		sign = "+"
	}
	if math.Abs(*p) >= 10000 {
		return fmt.Sprintf("%s%.3f ms", sign, *p/1000)
	}
	return fmt.Sprintf("%s%.2f us", sign, *p)
}

func widthNote(w *float64) string {
	if w == nil {
		return ""
	}
	return "width " + usF(w, false)
}

func (r *Result) renderCapture(w io.Writer) {
	c := r.Capture
	if c == nil {
		return
	}
	line := "capture:"
	if c.LASamples > 0 {
		line += fmt.Sprintf(" %d LA samples at %.3g MS/s", c.LASamples, c.LARateHz/1e6)
	}
	if c.ADCSamples > 0 {
		line += fmt.Sprintf(" %d ADC samples at %.3g kS/s", c.ADCSamples, c.ADCRateHz/1e3)
	}
	if c.LASamples > 0 {
		line += fmt.Sprintf(", t0 at sample %.2f (+-%.0f ns)", c.LAT0Sample, c.T0UncertaintyNS)
	}
	if c.Truncated {
		line += ", truncated"
	}
	fmt.Fprintln(w, line)
	if c.Error != nil {
		fmt.Fprintf(w, "capture error: %s: %s\n", c.Error.Reason, c.Error.Message)
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
