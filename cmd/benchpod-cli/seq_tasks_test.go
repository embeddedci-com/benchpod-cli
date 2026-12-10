package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
)

const seqTaskFile = `from embeddedci import on_pod

@on_pod
def beat(bp):
    bp.gpio("RUN").high()
    with task(name="heartbeat"):
        bp.gpio("HB").high()
        sleep(500 * us)
        bp.gpio("HB").low()
    sleep(1 * ms)
    bp.gpio("RUN").low()
`

const seqTaskResult = `{"ok":false,"run_id":5,"status":"failed","value":null,"steps":[` +
	`{"i":0,"line":5,"cmd":"gpio","sec":"body","planned_us":0,"issued_us":3,"end_us":40,"late_us":3,"ok":true,"ran":true,"level":"hard"},` +
	`{"i":3,"line":10,"cmd":"gpio","sec":"body","planned_us":1000,"issued_us":1013,"end_us":1050,"late_us":13,"ok":true,"ran":true,"level":"bounded","collided_with":{"task":1,"i":5}},` +
	`{"i":5,"line":7,"cmd":"gpio","sec":"body","task":1,"planned_us":0,"issued_us":4,"end_us":40,"late_us":4,"ok":false,"ran":true,"level":"bounded"}],` +
	`"faults":[{"cat":"wait_timeout","step":5,"line":7,"message":"no edge"}],"checks":[],` +
	`"tasks":[{"task":1,"name":"heartbeat","line":6,"start_us":0,"end_us":1500.5,"end":"failed"},` +
	`{"task":2,"name":null,"line":9,"start_us":10,"end_us":1500.5,"end":"cancelled"}]}`

func TestSeqResultShowsTasksAndCollisions(t *testing.T) {
	r, err := seq.ParseResult([]byte(seqTaskResult))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r.Render(&out, "beat.py", "pod", false)
	text := out.String()
	for _, want := range []string{
		"TASK", "heartbeat", "body",
		"waited for step 5 of task 1",
		"tasks:", "OUTCOME", "failed", "cancelled", "1.500 ms",
		"[wait_timeout, step 5, task heartbeat]",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if r.Steps[2].Task != 1 || r.Steps[1].CollidedWith == nil || r.Steps[1].CollidedWith.I != 5 {
		t.Errorf("steps not parsed: %+v", r.Steps)
	}
	// a run without tasks has no task column or section
	p, _ := seq.ParseResult([]byte(seqResult))
	out.Reset()
	p.Render(&out, "x.py", "pod", false)
	if strings.Contains(out.String(), "TASK") || strings.Contains(out.String(), "tasks:") {
		t.Errorf("task output for a run without tasks:\n%s", out.String())
	}
	if got := seqJSON(&seq.Outcome{Result: r, Raw: json.RawMessage(seqTaskResult)}, false); !strings.Contains(got, `"tasks":[`) {
		t.Error("JSON lacks tasks")
	}
}

func TestSeqRunAndCheckRefuseTasksOnAPodWithoutTheFeature(t *testing.T) {
	p := writeSeqFile(t, seqTaskFile)
	f := &safetyFake{status: `{"features_rev":36}`}
	useSafetyFake(t, f)
	if err := runSeqRun(&globalFlags{}, p+"::beat", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err == nil {
		t.Fatal("run: no error")
	} else if _, ok := err.(*updatePodError); !ok || !strings.Contains(err.Error(), "sequence_tasks") {
		t.Fatalf("run: %v", err)
	}
	if err := runSeqCheck(&globalFlags{}, p+"::beat", false, &bytes.Buffer{}); err == nil {
		t.Fatal("check: no error")
	} else if _, ok := err.(*updatePodError); !ok {
		t.Fatalf("check: %v", err)
	}
	if f.compiles != 0 || len(f.runs) != 0 {
		t.Error("nothing is sent to a pod without the feature")
	}
	// revision 37 goes through
	g := &safetyFake{status: `{"features_rev":37}`}
	useSafetyFake(t, g)
	if err := runSeqRun(&globalFlags{}, p+"::beat", seqRunFlags{verbose: true}, &bytes.Buffer{}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if len(g.runs) != 1 {
		t.Errorf("runs = %d", len(g.runs))
	}
}
