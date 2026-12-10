package seq

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
)

// renderSafety prints the sections of firmware with sequence_safety: the monitors, the safe state, the link
// supervision, the outputs with a max_duration and the run's health. Nothing for a pod that reports none.
func (r *Result) renderSafety(w io.Writer) {
	if len(r.Monitors) > 0 {
		fmt.Fprintln(w, "monitors:")
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  M\tNAME\tLINE\tEVERY\tON_FAIL\tSAMPLES\tVIOLATIONS\tFIRST\tMIN\tMAX\t")
		for _, m := range r.Monitors {
			fmt.Fprintf(tw, "  %d\t%s\t%d\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n", m.M, dash(m.Name), m.Line, FormatFloatUS(m.EveryUS),
				dash(m.OnFail), m.Samples, m.Violations, usP(m.FirstViolation), values(m.Min), values(m.Max), strings.Join(m.notes(), ", "))
		}
		tw.Flush()
	}
	if s := r.SafeState; s != nil {
		line := "safe_state: ran (" + dash(s.Reason)
		if s.Monitor != nil {
			line += fmt.Sprintf(" %d", *s.Monitor)
		}
		line += ")"
		if s.TriggerUS != nil {
			line += ", trigger " + FormatFloatUS(*s.TriggerUS)
		}
		if s.FirstEffectUS != nil {
			line += ", first effect " + FormatFloatUS(*s.FirstEffectUS)
		}
		if s.ReactionUS != nil {
			line += ", reaction " + FormatFloatUS(*s.ReactionUS)
		}
		if s.OK != nil && !*s.OK {
			line += fmt.Sprintf(", %d %s failed", s.FailedSteps, plural(s.FailedSteps, "step", "steps"))
		}
		if s.Ignored > 0 {
			line += fmt.Sprintf(", %d later %s ignored", s.Ignored, plural(s.Ignored, "trip", "trips"))
		}
		fmt.Fprintln(w, line)
	}
	if l := r.Link; l != nil {
		line := "link: heartbeat off"
		if l.TimeoutMS > 0 {
			line = fmt.Sprintf("link: timeout %d ms", l.TimeoutMS)
		}
		if l.LastSeenUS != nil {
			line += ", last command seen " + FormatFloatUS(*l.LastSeenUS)
		}
		if l.Lost != nil {
			line += ", LOST (" + *l.Lost + ")"
			if l.LostUS != nil {
				line += " at " + FormatFloatUS(*l.LostUS)
			}
		}
		fmt.Fprintln(w, line)
	}
	if len(r.MaxDuration) > 0 {
		fmt.Fprintln(w, "max_duration:")
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  LINE\tOUTPUT\tLIMIT\tSET\tRESET\tLATE\t")
		for _, d := range r.MaxDuration {
			var notes []string
			if d.Expired {
				notes = append(notes, "expired")
			}
			if d.AtRunEnd {
				notes = append(notes, "put back at run end")
			}
			if d.ResetOK != nil && !*d.ResetOK {
				notes = append(notes, "reset failed")
			}
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\t%s\n", d.Line, dash(d.Output), usP(d.LimitUS), usP(d.SetUS), usP(d.ResetUS), usP(d.LateUS), strings.Join(notes, ", "))
		}
		tw.Flush()
	}
	t := r.Timing
	if t == nil {
		return
	}
	var parts []string
	if t.Misses != nil {
		p := fmt.Sprintf("%d %s", *t.Misses, plural(*t.Misses, "miss", "misses"))
		if t.MaxMisses != nil {
			p += fmt.Sprintf(" (max_misses %d)", *t.MaxMisses)
		}
		parts = append(parts, p)
	}
	if t.LoadPct != nil {
		parts = append(parts, fmt.Sprintf("pod load %.1f %%", *t.LoadPct))
	}
	if t.MonitorNS != nil && *t.MonitorNS > 0 {
		parts = append(parts, fmt.Sprintf("monitors used %.1f us", float64(*t.MonitorNS)/1000))
	}
	if len(parts) > 0 {
		fmt.Fprintln(w, "run health: "+strings.Join(parts, ", "))
	}
	if y := t.Yield; y != nil {
		line := fmt.Sprintf("yield: %d ticks, %d monitor sleeps, %d answered during the run", y.Tick, y.MonSleep, y.Served)
		if y.Busy > 0 {
			line += fmt.Sprintf(", %d commands waited (kind %d)", y.Busy, y.BusyKind)
		}
		if y.ServeMaxNS != nil {
			line += fmt.Sprintf(", longest answer %.1f us", float64(*y.ServeMaxNS)/1000)
		}
		fmt.Fprintln(w, line)
	}
}

// notes are the monitor's NOTES cell: what the table's columns do not say.
func (m Monitor) notes() []string {
	var n []string
	if m.Confirm > 1 {
		n = append(n, fmt.Sprintf("confirm %d", m.Confirm))
	}
	if m.ReadErrors > 0 {
		n = append(n, fmt.Sprintf("%d read errors", m.ReadErrors))
	}
	if m.Slipped > 0 {
		s := fmt.Sprintf("%d slipped", m.Slipped)
		if m.MaxSlipUS != nil {
			s += " (max " + FormatFloatUS(*m.MaxSlipUS) + ")"
		}
		n = append(n, s)
	}
	if m.MaxGapUS != nil && m.EveryUS > 0 && *m.MaxGapUS > 2*m.EveryUS {
		n = append(n, "max gap "+FormatFloatUS(*m.MaxGapUS))
	}
	if m.Tripped {
		s := "tripped"
		if m.ReactionUS != nil {
			s += ", reaction " + FormatFloatUS(*m.ReactionUS)
		}
		n = append(n, s)
	}
	return n
}

func usP(p *float64) string {
	if p == nil {
		return "-"
	}
	return FormatFloatUS(*p)
}

// values is a monitor's min or max cells (one value per read of its condition), "-" for none.
func values(v []float64) string {
	if len(v) == 0 {
		return "-"
	}
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = strconv.FormatFloat(x, 'g', 6, 64)
	}
	return strings.Join(s, "/")
}
