package seq

import (
	"encoding/json"
	"fmt"
	"io"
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
	// Timing summarizes the bounded steps; TriggerOut is the trigger_out option's pulse; MarkSteps the
	// mark_steps pin. nil when the pod reports none (firmware without timing levels).
	Timing     *Timing     `json:"timing"`
	TriggerOut *TriggerOut `json:"trigger_out"`
	MarkSteps  *struct {
		LA int `json:"la"`
	} `json:"mark_steps"`
}

// Timing is the run's summary of its bounded steps.
type Timing struct {
	BoundedSteps int     `json:"bounded_steps"`
	MaxLateUS    float64 `json:"max_late_us"`
	MaxLateStep  int     `json:"max_late_step"`
	MaxMaskedNS  int64   `json:"max_masked_ns"`
	MaxPostNS    int64   `json:"max_post_ns"`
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
	OK        *bool           `json:"ok"`
	Ran       *bool           `json:"ran"`
	Data      json.RawMessage `json:"data"`
	// Timing level fields (firmware with sequence_timing): bounded or best_effort for a body step,
	// the pod resource, and for a bounded step the time the change reached the pin (EffectUS), how
	// long interrupts were off (MaskedNS) and how late its write started (LateNS).
	Level        string   `json:"level"`
	Resource     string   `json:"resource"`
	EffectUS     *float64 `json:"effect_us"`
	MaskedNS     *int64   `json:"masked_ns"`
	LateNS       *int64   `json:"late_ns"`
	ConflictWith *int     `json:"conflict_with"`
	Trigger      bool     `json:"trigger"`
	Chained      bool     `json:"chained"`
	Unsplit      bool     `json:"unsplit"`
}

// timingCat is the fault category of a bounded step that started later than its bound: a
// warning, the step ran and the run's status does not change.
const timingCat = "timing"

// Fault is why a run failed.
type Fault struct {
	Cat     string `json:"cat"`
	Step    int    `json:"step"`
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Message string `json:"message"`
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

// Passed is true for a run that is done with no fault and no failed check.
func (r *Result) Passed() bool {
	if r.Status != "done" || r.failures() > 0 || (r.OK != nil && !*r.OK) {
		return false
	}
	for _, c := range r.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}

// failures counts the faults that fail a run: a timing fault is a warning.
func (r *Result) failures() int {
	n := 0
	for _, f := range r.Faults {
		if f.Cat != timingCat {
			n++
		}
	}
	return n
}

// level is the LEVEL column of a step: what the pod reported, best_effort for an older pod's step
// that ran its whole command, "-" for a setup step.
func (s Step) level() string {
	switch {
	case s.Level != "":
		return s.Level
	case s.Unsplit && s.Sec != "setup":
		return "best_effort"
	}
	return "-"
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
	if len(r.Steps) > 0 {
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  LINE\tSECTION\tCOMMAND\tLEVEL\tPLANNED\tISSUED\tLATE\t")
		var worst int64
		for _, s := range r.Steps {
			planned, issued, late := us(s.PlannedUS), us(s.IssuedUS), us(s.LateUS)
			if s.LateNS != nil && s.LateUS != nil {
				late = fmt.Sprintf("%.1f us", float64(*s.LateNS)/1000)
			}
			var notes []string
			switch {
			case s.Ran != nil && !*s.Ran:
				issued, late = "not run", "-"
			case s.OK != nil && !*s.OK:
				notes = append(notes, "failed")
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
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Line, dash(s.Sec), s.Cmd, s.level(), planned, issued, late, strings.Join(notes, ", "))
		}
		tw.Flush()
		fmt.Fprintf(w, "worst lateness: %s\n", FormatUS(worst))
	}
	r.renderTiming(w)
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
		if f.Cat == timingCat {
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
	verdict := r.Status
	if r.Passed() {
		verdict = "done"
	} else if verdict == "done" {
		verdict = "failed"
	}
	extra := ""
	if interrupted {
		extra = " (interrupted: the pod aborted the run and ran its finally block)"
	}
	warned := ""
	if warnings > 0 {
		warned = fmt.Sprintf(", %d %s", warnings, plural(warnings, "warning", "warnings"))
	}
	fmt.Fprintf(w, "%s: %d steps, %d faults%s%s\n", verdict, len(r.Steps), r.failures(), warned, extra)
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
	if t := r.Timing; t != nil && t.BoundedSteps > 0 {
		fmt.Fprintf(w, "bounded: %d %s, worst late %.1f us (step %d), interrupts off up to %.1f us\n",
			t.BoundedSteps, plural(t.BoundedSteps, "step", "steps"), t.MaxLateUS, t.MaxLateStep, float64(t.MaxMaskedNS)/1000)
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

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
