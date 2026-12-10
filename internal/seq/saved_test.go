package seq

import (
	"strings"
	"testing"
)

// savedDoc is a minimal saved run; extra members are spliced in.
func savedDoc(steps, extra string) string {
	return `{"format":"embeddedci-sequence-run","version":1,"program":{"name":"f","filename":"t.py"},"status":"done","verdict":"passed","run_id":3,` +
		`"steps":[` + steps + `],"faults":[],"checks":[]` + extra + `}`
}

func TestReadSavedConvertsSecondsToMicroseconds(t *testing.T) {
	run, err := ReadSaved(strings.NewReader(savedDoc(
		`{"i":0,"line":3,"cmd":"gpio","section":"body","planned":0.001,"issued":0.001004,"end":0.00104,"late":4e-06,"ok":true,"late_ns":4100,"level":"bounded"}`, "")))
	if err != nil {
		t.Fatal(err)
	}
	s := run.Result.Steps[0]
	if *s.PlannedUS != 1000 || *s.IssuedUS != 1004 || *s.EndUS != 1040 || *s.LateUS != 4 || s.Sec != "body" || *s.LateNS != 4100 {
		t.Errorf("step %+v", s)
	}
	if run.Name != "f" || run.File != "t.py" || run.Result.RunID != 3 {
		t.Errorf("run %+v", run)
	}
}

// A newer SDK may spell times as name_s, name_ms or the pod's name_us, and name a step's task.
func TestReadSavedToleratesRenamedMembers(t *testing.T) {
	run, err := ReadSaved(strings.NewReader(savedDoc(
		`{"i":0,"line":3,"cmd":"gpio","section":"body","planned_s":0.002,"issued_us":2003,"end_ms":2.04,"late_us":3,"task":"beat","ok":true}`,
		`,"tasks":[{"task":1,"name":"beat","line":2,"start_s":0,"end_s":0.00204,"outcome":"done"}]`)))
	if err != nil {
		t.Fatal(err)
	}
	s := run.Result.Steps[0]
	if *s.PlannedUS != 2000 || *s.IssuedUS != 2003 || *s.EndUS != 2040 || s.Task != 1 {
		t.Errorf("step %+v", s)
	}
	if len(run.Result.Tasks) != 1 || *run.Result.Tasks[0].EndUS != 2040 || run.Result.Tasks[0].End != "done" {
		t.Errorf("tasks %+v", run.Result.Tasks)
	}
}

func TestReadSavedKeepsMeasuredTimes(t *testing.T) {
	run, err := ReadSaved(strings.NewReader(savedDoc(
		`{"i":0,"line":3,"cmd":"gpio","section":"body","planned":0.001,"issued":0.001,"late":0,"ok":true,"measured":0.0010005,"error":5e-07,"measured_width":0.0002}`,
		`,"capture":{"la_rate_hz":12000000,"la_samples":1000,"la_t0_sample":50,"la_data":{"edges":[]}}`)))
	if err != nil {
		t.Fatal(err)
	}
	s := run.Result.Steps[0]
	if s.MeasuredUS == nil || *s.MeasuredUS != 1000.5 || *s.ErrorUS != 0.5 || *s.WidthUS != 200 {
		t.Errorf("measured %v error %v width %v", s.MeasuredUS, s.ErrorUS, s.WidthUS)
	}
	if run.Result.Capture == nil || run.Result.Capture.LASamples != 1000 {
		t.Errorf("capture %+v", run.Result.Capture)
	}
}
