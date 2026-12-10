package seq

import (
	"fmt"
	"io"
	"text/tabwriter"
)

// Task is one `with task(name=, join=)` of the run (firmware with sequence_tasks). Times are microseconds
// since t0. End is done (its last step ran), cancelled (the body ended first without join=True, or another
// cursor's fault stopped it) or failed (its own fault stopped every cursor).
type Task struct {
	Task    int      `json:"task"`
	Name    *string  `json:"name"`
	Line    int      `json:"line"`
	StartUS *float64 `json:"start_us"`
	EndUS   *float64 `json:"end_us"`
	End     string   `json:"end"`
}

// StepRef names a step of a cursor: Task is 0 for the body, else the task's number.
type StepRef struct {
	Task int `json:"task"`
	I    int `json:"i"`
}

func (s StepRef) String() string {
	if s.Task == 0 {
		return fmt.Sprintf("%d of the body", s.I)
	}
	return fmt.Sprintf("%d of task %d", s.I, s.Task)
}

func (r *Result) hasTasks() bool {
	if len(r.Tasks) > 0 {
		return true
	}
	for _, s := range r.Steps {
		if s.Task != 0 {
			return true
		}
	}
	return false
}

// taskName is the task's name for the table, "task N" when it has none, "body" for 0.
func (r *Result) taskName(n int) string {
	if n == 0 {
		return "body"
	}
	for _, t := range r.Tasks {
		if t.Task == n && t.Name != nil && *t.Name != "" {
			return *t.Name
		}
	}
	return fmt.Sprintf("task %d", n)
}

func taskHead(tasked bool) string {
	if !tasked {
		return ""
	}
	return "TASK\t"
}

func (r *Result) taskCell(tasked bool, s Step) string {
	if !tasked {
		return ""
	}
	return r.taskName(s.Task) + "\t"
}

// faultTask is ", task NAME" for a fault in a step of a task, "" otherwise.
func (r *Result) faultTask(f Fault) string {
	if f.Step < 0 {
		return ""
	}
	for _, s := range r.Steps {
		if s.I == f.Step && s.Task != 0 {
			return ", task " + r.taskName(s.Task)
		}
	}
	return ""
}

// renderTasks prints one row per task: its name, line, start, end and how it ended.
func (r *Result) renderTasks(w io.Writer) {
	if len(r.Tasks) == 0 {
		return
	}
	fmt.Fprintln(w, "tasks:")
	tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  TASK\tNAME\tLINE\tSTART\tEND\tOUTCOME\t")
	for _, t := range r.Tasks {
		name := "-"
		if t.Name != nil && *t.Name != "" {
			name = *t.Name
		}
		fmt.Fprintf(tw, "  %d\t%s\t%d\t%s\t%s\t%s\n", t.Task, name, t.Line, usP(t.StartUS), usP(t.EndUS), dash(t.End))
	}
	tw.Flush()
}
