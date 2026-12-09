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
}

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
	if r.Status != "done" || len(r.Faults) > 0 || (r.OK != nil && !*r.OK) {
		return false
	}
	for _, c := range r.Checks {
		if !c.OK {
			return false
		}
	}
	return true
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
		fmt.Fprintln(tw, "  LINE\tSECTION\tCOMMAND\tPLANNED\tISSUED\tLATE\t")
		var worst int64
		for _, s := range r.Steps {
			planned, issued, late := us(s.PlannedUS), us(s.IssuedUS), us(s.LateUS)
			note := ""
			switch {
			case s.Ran != nil && !*s.Ran:
				planned, issued, late, note = us(s.PlannedUS), "not run", "-", ""
			case s.OK != nil && !*s.OK:
				note = "failed"
			}
			if s.LateUS != nil && *s.LateUS > worst {
				worst = *s.LateUS
			}
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Line, dash(s.Sec), s.Cmd, planned, issued, late, note)
		}
		tw.Flush()
		fmt.Fprintf(w, "worst lateness: %s\n", FormatUS(worst))
	}
	for _, f := range r.Faults {
		loc := ""
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d: ", file, f.Line)
		}
		code := ""
		if f.Code != "" {
			code = " (" + f.Code + ")"
		}
		fmt.Fprintf(w, "fault: %s%s%s [%s, step %d]\n", loc, f.Message, code, dash(f.Cat), f.Step)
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
	fmt.Fprintf(w, "%s: %d steps, %d faults%s\n", verdict, len(r.Steps), len(r.Faults), extra)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
