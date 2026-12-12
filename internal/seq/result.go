package seq

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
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
	// Prints are the lines print(...) / log(...) wrote, in order (firmware with sequence_print); PrintsDropped counts
	// the ones past the 64 the pod keeps.
	Prints        []Print `json:"prints"`
	PrintsDropped int     `json:"prints_dropped"`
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

	// The safety sections (firmware with sequence_safety), each present only when the program uses it:
	// Monitors has one entry per monitor(), SafeState says what the safe_state block did (nil when it did
	// not run), Link the run's connection supervision and MaxDuration the outputs that had a max_duration.
	Monitors  []Monitor  `json:"monitors"`
	SafeState *SafeState `json:"safe_state"`
	// Tasks (firmware with sequence_tasks): one entry per `with task(...)`, in source order.
	Tasks       []Task        `json:"tasks"`
	Link        *Link         `json:"link"`
	MaxDuration []MaxDuration `json:"max_duration"`

	// lineMap turns a line the pod reported into the file and line when the source holds helpers from other files.
	lineMap func(line int) (file string, n int, mapped bool)
}

// SetLineMap makes the rendering name the file and line of a pod line, as Source.Where does (nil: the pod's lines are
// lines of the one file).
func (r *Result) SetLineMap(f func(line int) (string, int, bool)) { r.lineMap = f }

// at is "FILE:LINE" for a line of the run: the helper's file for a mapped line, else file.
func (r *Result) at(file string, line int) string {
	if r.lineMap != nil {
		if f, n, ok := r.lineMap(line); ok {
			return fmt.Sprintf("%s:%d", relPath(f), n)
		}
	}
	return fmt.Sprintf("%s:%d", file, line)
}

// lineWords is "line N", or "FILE:LINE" for a mapped line.
func (r *Result) lineWords(line int) string {
	if r.lineMap != nil {
		if f, n, ok := r.lineMap(line); ok {
			return fmt.Sprintf("%s:%d", relPath(f), n)
		}
	}
	return fmt.Sprintf("line %d", line)
}

// lineCell is a line number as the steps table shows it: the number, or FILE:LINE for a mapped line.
func (r *Result) lineCell(line int) string {
	if r.lineMap != nil {
		if f, n, ok := r.lineMap(line); ok {
			return fmt.Sprintf("%s:%d", relPath(f), n)
		}
	}
	return strconv.Itoa(line)
}

// Monitor is one monitor(...) of the run (the SDK's MonitorStats). Times are microseconds since t0. Min and
// Max hold one value per read of the condition (a GPIO read is 0 or 1, an ADC read volts).
type Monitor struct {
	M              int       `json:"m"`
	Name           string    `json:"name"`
	Line           int       `json:"line"`
	EveryUS        float64   `json:"every_us"`
	OnFail         string    `json:"on_fail"`
	Confirm        int       `json:"confirm"`
	StartUS        *float64  `json:"start_us"`
	EndUS          *float64  `json:"end_us"`
	Samples        int       `json:"samples"`
	Violations     int       `json:"violations"`
	ReadErrors     int       `json:"read_errors"`
	FirstViolation *float64  `json:"first_violation_us"`
	FirstValue     []float64 `json:"first_value"`
	Min            []float64 `json:"min"`
	Max            []float64 `json:"max"`
	MaxGapUS       *float64  `json:"max_gap_us"`
	Slipped        int       `json:"slipped"`
	MaxSlipUS      *float64  `json:"max_slip_us"`
	Tripped        bool      `json:"tripped"`
	ReactionUS     *float64  `json:"reaction_us"`
	ReadNS         []int64   `json:"read_ns"`
}

// SafeState is the result's safe_state object: why the safe state ran and how fast. Reason is monitor, link,
// abort, timeout, max_duration, max_misses or fault; Monitor is the tripping monitor's index.
type SafeState struct {
	Reason        string   `json:"reason"`
	Monitor       *int     `json:"monitor"`
	TriggerUS     *float64 `json:"trigger_us"`
	FirstEffectUS *float64 `json:"first_effect_us"`
	ReactionUS    *float64 `json:"reaction_us"`
	OK            *bool    `json:"ok"`
	FailedSteps   int      `json:"failed_steps"`
	Ignored       int      `json:"ignored"`
}

// Link is the result's link object: the heartbeat (TimeoutMS 0: off), when the last command of the run's
// connection arrived and, when the link was lost, how ("closed" or "timeout") and when.
type Link struct {
	TimeoutMS  int      `json:"timeout_ms"`
	LastSeenUS *float64 `json:"last_seen_us"`
	Lost       *string  `json:"lost"`
	LostUS     *float64 `json:"lost_us"`
}

// MaxDuration is one output that had a max_duration and was set during the run. Output is LA13, dac:cal1,
// rail:5v or current_out.
type MaxDuration struct {
	I        int      `json:"i"`
	Line     int      `json:"line"`
	Output   string   `json:"output"`
	LimitUS  *float64 `json:"limit_us"`
	SetUS    *float64 `json:"set_us"`
	ResetUS  *float64 `json:"reset_us"`
	LateUS   *float64 `json:"late_us"`
	Expired  bool     `json:"expired"`
	AtRunEnd bool     `json:"at_run_end"`
	ResetOK  *bool    `json:"reset_ok"`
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
	// Run health (firmware with sequence_safety): Misses counts the timing misses (a bounded step late past its
	// bound, a hard step off its plan), MaxMisses is the run option, LoadPct the pod's busy share of the body,
	// MonitorNS the monitors' CPU time, Yields how often the pod gave the network and watchdog a tick between
	// closely spaced steps and Yield how those and the pings went.
	Misses    *int       `json:"misses"`
	MaxMisses *int       `json:"max_misses"`
	LoadPct   *float64   `json:"load_pct"`
	MonitorNS *int64     `json:"monitor_ns"`
	Yields    *int       `json:"yields"`
	Yield     *YieldInfo `json:"yield"`
}

// YieldInfo is timing.yield: tick ticks given away, mon_sleep sleeps to the next monitor sample, served pings and
// sequence status or abort lines answered during the run, busy other commands that had to wait (a sync run answers
// them after its end) and busy_kind the last of them (15 a command other than ping, 14 one on a sync run's own
// connection, 13 more pings than one answer, 12 commands held aside). ServeMaxNS is the longest answer.
type YieldInfo struct {
	Tick       int    `json:"tick"`
	MonSleep   int    `json:"mon_sleep"`
	Served     int    `json:"served"`
	Busy       int    `json:"busy"`
	BusyKind   int    `json:"busy_kind"`
	ServeMaxNS *int64 `json:"serve_max_ns"`
}

// FPGABroken is timing.fpga.broken, present only when a hard step did not hold its plan: steps off the plan,
// with check flags raised, not applied or failed, and the largest miss in nanoseconds.
type FPGABroken struct {
	OffPlan    int   `json:"off_plan"`
	Flags      int   `json:"flags"`
	NotApplied int   `json:"not_applied"`
	Failed     int   `json:"failed"`
	OffMaxNS   int64 `json:"off_max_ns"`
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
	// LeadMinNS is the least time from reaching a hard step to its edge, at step LeadMinStep; Broken is set only
	// when a hard step did not hold its plan (firmware with sequence_safety).
	LeadMinNS   *int64      `json:"lead_min_ns"`
	LeadMinStep *int        `json:"lead_min_step"`
	Broken      *FPGABroken `json:"broken"`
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

	// Tasks (firmware with sequence_tasks): Task is 0 for a step of the body, else the number (1 to 3) of the
	// task it belongs to; CollidedWith is the step of another cursor this one had to wait for.
	Task         int      `json:"task"`
	CollidedWith *StepRef `json:"collided_with"`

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
	// MaxMissesExceeded: the timing miss after the run option max_misses; it fails the run.
	MaxMissesExceeded bool `json:"max_misses_exceeded"`
}

// Check is one check() of the sequence.
// Print is one print(...) / log(...) line of the run. TUS is microseconds since the body's start (setup and finally:
// since the section's start); Sec is setup, body, finally or task (then Task is the task's number).
type Print struct {
	Line int     `json:"line"`
	Sec  string  `json:"sec"`
	Task int     `json:"task"`
	TUS  float64 `json:"t_us"`
	Text string  `json:"text"`
}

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
		return f.GuaranteeBroken || f.MaxMissesExceeded
	case "capture", "unsplit":
		return false
	}
	return true
}

// benchOwned is a fault of the bench (the pod or the link), not of the device under test.
func benchOwned(f Fault) bool {
	switch f.Cat {
	case "step_error", "connection", "start_timeout", "safe_state":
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
			return "failed", fmt.Sprintf("check at %s: %s", r.lineWords(c.Line), c.Message)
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
	r.RenderV(w, file, where, interrupted, true)
}

// RenderV is Render with the executor's diagnostics (the t0 line, the timing summary, the truncation note) only
// when verbose: the default output is the table, the faults and one closing line.
func (r *Result) RenderV(w io.Writer, file, where string, interrupted, verbose bool) {
	fmt.Fprintf(w, "%s run %d on %s\n", file, r.RunID, where)
	if line := r.t0Line(); line != "" && verbose {
		fmt.Fprintln(w, line)
	}
	if len(r.Steps) > 0 {
		var rows [][]string
		flow := r.hasIterations()
		tasked := r.hasTasks()
		head := "  LINE\tSECTION\t" + taskHead(tasked) + "COMMAND\t"
		if flow {
			head += "ITER\t"
		}
		head += "LEVEL\tPLANNED\tISSUED\tLATE\t"
		if r.Capture != nil {
			head += "MEASURED\tERROR\t"
		}
		rows = append(rows, strings.Split(strings.TrimSuffix(head, "\t"), "\t"))
		var worst float64
		for _, s := range r.ordered() {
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
			if s.CollidedWith != nil {
				notes = append(notes, "waited for step "+s.CollidedWith.String())
			}
			if l, ok := s.lateUSFloat(); ok && l > worst {
				worst = l
			}
			if r.Capture != nil {
				if w := widthNote(s.WidthUS); w != "" {
					notes = append(notes, w)
				}
				rows = append(rows, strings.Split(fmt.Sprintf("  %s\t%s\t%s%s\t%s%s\t%s\t%s\t%s\t%s\t%s\t%s", r.lineCell(s.Line), secName(s.Sec), r.taskCell(tasked, s), s.Cmd, iterCell(flow, s), s.level(), planned, issued, late,
					usF(s.MeasuredUS, false), usF(s.ErrorUS, true), strings.Join(notes, ", ")), "\t"))
				continue
			}
			rows = append(rows, strings.Split(fmt.Sprintf("  %s\t%s\t%s%s\t%s%s\t%s\t%s\t%s\t%s", r.lineCell(s.Line), secName(s.Sec), r.taskCell(tasked, s), s.Cmd, iterCell(flow, s), s.level(), planned, issued, late, strings.Join(notes, ", ")), "\t"))
		}
		rightAlign(rows, "PLANNED", "ISSUED", "LATE", "MEASURED", "ERROR")
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, row := range rows {
			fmt.Fprintln(tw, strings.Join(row, "\t"))
		}
		tw.Flush()
		if verbose {
			fmt.Fprintf(w, "worst lateness: %s\n", FormatFloatUS(worst))
			r.renderTruncated(w)
		}
	}
	r.renderTasks(w)
	if verbose {
		r.renderTiming(w)
	}
	r.renderSafety(w)
	r.renderCapture(w)
	warnings := 0
	for _, f := range r.Faults {
		loc := ""
		if f.Line > 0 {
			loc = r.at(file, f.Line) + ": "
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
		step := ""
		if f.Step >= 0 {
			step = fmt.Sprintf(", step %d", f.Step)
		}
		fmt.Fprintf(w, "%s: %s%s%s [%s%s%s]\n", label, loc, PodWords(f.Message), code, dash(f.Cat), step, r.faultTask(f))
	}
	for _, c := range r.Checks {
		state := "ok"
		if !c.OK {
			state = "FAILED"
		}
		fmt.Fprintf(w, "check %s: %s: %s\n", r.at(file, c.Line), state, c.Message)
	}
	for _, p := range r.Prints {
		where := secName(p.Sec)
		if p.Sec == "task" {
			where = fmt.Sprintf("task %d", p.Task)
		}
		fmt.Fprintf(w, "print %s: %s [%s] %s\n", r.at(file, p.Line), FormatFloatUS(p.TUS), where, p.Text)
	}
	if r.PrintsDropped > 0 {
		fmt.Fprintf(w, "print: %d more lines were not kept (the pod keeps 64 a run)\n", r.PrintsDropped)
	}
	if v := strings.TrimSpace(string(r.Value)); v != "" && v != "null" {
		fmt.Fprintf(w, "value: %s\n", v)
	}
	extra := ""
	if interrupted {
		extra = " (interrupted: the pod aborted the run and ran its finally block)"
	}
	fmt.Fprintln(w, r.closingLine(file, where, warnings, extra))
}

// lateUSFloat is the step's lateness in microseconds, from late_ns when the pod gave it.
func (s Step) lateUSFloat() (float64, bool) {
	if s.LateNS != nil {
		return float64(*s.LateNS) / 1000, true
	}
	if s.LateUS != nil {
		return float64(*s.LateUS), true
	}
	return 0, false
}

// ordered is the steps by time: section (setup, body, finally), then planned time, then step index. The pod
// lists them in the order they finished; an entry with no planned time (a deadline block) stays behind the
// entry before it.
func (r *Result) ordered() []Step {
	type keyed struct {
		s       Step
		sec     int
		planned int64
		pos     int
	}
	rank := map[string]int{"setup": 0, "body": 1, "finally": 2}
	ks := make([]keyed, len(r.Steps))
	var prev int64
	for i, s := range r.Steps {
		pl := prev
		if s.PlannedUS != nil {
			pl = *s.PlannedUS
		}
		ks[i] = keyed{s, rank[s.Sec], pl, i}
		if i+1 < len(r.Steps) && r.Steps[i+1].Sec != s.Sec {
			prev = 0
		} else {
			prev = pl
		}
	}
	sort.SliceStable(ks, func(a, b int) bool {
		if ks[a].sec != ks[b].sec {
			return ks[a].sec < ks[b].sec
		}
		if ks[a].planned != ks[b].planned {
			return ks[a].planned < ks[b].planned
		}
		if ks[a].s.I != ks[b].s.I {
			return ks[a].s.I < ks[b].s.I
		}
		return ks[a].pos < ks[b].pos
	})
	out := make([]Step, len(ks))
	for i, k := range ks {
		out[i] = k.s
	}
	return out
}

// levelCount is how many occurrences ran at a level and how many different steps they were. A truncated
// list (steps_truncated) still lists each step's last occurrence; its total comes from per_step.
func (r *Result) levelCount(level string) (runs, steps int) {
	listed := map[int]int{}
	for _, s := range r.Steps {
		if s.Level == level && !s.IsWait() && !s.IsDeadline() {
			listed[s.I]++
		}
	}
	total := map[int]int{}
	if t := r.StepsTruncated; t != nil {
		for _, st := range t.PerStep {
			total[st.I] = st.Count
		}
	}
	for i, n := range listed {
		if c := total[i]; c > n {
			n = c
		}
		runs += n
	}
	return runs, len(listed)
}

// countText is "3 steps" or, when loops ran steps more than once, "11 runs of 3 steps".
func countText(runs, steps int) string {
	if runs == steps {
		return fmt.Sprintf("%d %s", steps, plural(steps, "step", "steps"))
	}
	return fmt.Sprintf("%d %s of %d %s", runs, plural(runs, "run", "runs"), steps, plural(steps, "step", "steps"))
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
		runs, steps := r.levelCount("hard")
		if runs == 0 {
			runs, steps = t.HardSteps, t.HardSteps
		}
		line := fmt.Sprintf("hard: %s, worst late %s", countText(runs, steps), r.worstHardLate())
		if f := t.FPGA; f != nil {
			line += fmt.Sprintf(", %.1f ppm", f.PPM)
		} else {
			line += ", FPGA clock not synced (the steps ran bounded)"
		}
		fmt.Fprintln(w, line)
		if f := t.FPGA; f != nil {
			if f.LeadMinNS != nil {
				lead := fmt.Sprintf("hard lead: at least %.1f us from reaching a step to its edge", float64(*f.LeadMinNS)/1000)
				if f.LeadMinStep != nil {
					lead += fmt.Sprintf(" (step %d)", *f.LeadMinStep)
				}
				fmt.Fprintln(w, lead)
			}
			if b := f.Broken; b != nil {
				fmt.Fprintf(w, "hard steps off their plan: %d off plan (up to %d ns), %d with flags, %d not applied, %d failed\n",
					b.OffPlan, b.OffMaxNS, b.Flags, b.NotApplied, b.Failed)
			}
		}
	}
	if t := r.Timing; t != nil && t.BoundedSteps > 0 {
		runs, steps := r.levelCount("bounded")
		if runs == 0 {
			runs, steps = t.BoundedSteps, t.BoundedSteps
		}
		fmt.Fprintf(w, "bounded: %s, worst late %.1f us (step %d), interrupts off up to %.1f us\n",
			countText(runs, steps), t.MaxLateUS, t.MaxLateStep, float64(t.MaxMaskedNS)/1000)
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

// secName is a section as the SDK names it: the pod's `setup` is `prepare` (`with prepare():`).
func secName(sec string) string {
	if sec == "setup" {
		return "prepare"
	}
	return dash(sec)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// rightAlign pads the cells of the named columns on the left, so times line up on their last digit.
func rightAlign(rows [][]string, names ...string) {
	if len(rows) == 0 {
		return
	}
	for ci, h := range rows[0] {
		match := false
		for _, n := range names {
			if strings.TrimSpace(h) == n {
				match = true
			}
		}
		if !match {
			continue
		}
		width := 0
		for _, row := range rows {
			if ci < len(row) && len(row[ci]) > width {
				width = len(row[ci])
			}
		}
		for _, row := range rows {
			if ci < len(row) {
				row[ci] = strings.Repeat(" ", width-len(row[ci])) + row[ci]
			}
		}
	}
}

// closingLine is the one last line: the verdict, what ran and what went wrong, for example
//
//	PASSED  pulse.py::pulse on benchpod-30a9f1 (run 7): 4 steps, 1 warning, worst late 3.2 us (#1)
//	FAILED  pulse.py::pulse on benchpod-30a9f1 (run 7): 2 steps, 1 fault; bus: NACK
func (r *Result) closingLine(file, where string, warnings int, extra string) string {
	v, reason := r.Verdict()
	word := strings.ToUpper(v)
	if v == "error" {
		word = "ERROR"
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("%d %s", len(r.Steps), plural(len(r.Steps), "step", "steps")))
	if n := r.failures(); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, plural(n, "fault", "faults")))
	}
	if warnings > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", warnings, plural(warnings, "warning", "warnings")))
	}
	var worst float64
	worstStep := -1
	for i, s := range r.ordered() {
		if l, ok := s.lateUSFloat(); ok && l > worst {
			worst, worstStep = l, i
		}
	}
	if worstStep >= 0 {
		parts = append(parts, fmt.Sprintf("worst late %s (#%d)", FormatFloatUS(worst), r.ordered()[worstStep].I))
	}
	line := fmt.Sprintf("%-8s%s on %s (run %d): %s", word, file, where, r.RunID, strings.Join(parts, ", "))
	if reason != "" {
		line += "; " + reason
	}
	return line + extra
}
