package seq

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestLinePin(t *testing.T) {
	names := map[string]int{"READY": 6, "WAKE": 2}
	cases := []struct {
		line string
		la   int
		lv   int
		ok   bool
	}{
		{`        bp.gpio("READY").high()`, 6, 1, true},
		{`bp.gpio('wake').low()`, 2, 0, true},
		{`bp.gpio(3).set(1)`, 3, 1, true},
		{`gpio.high("LA4")`, 4, 1, true},
		{`bp.gpio("WAKE").pulse(100 * us)`, 2, -1, true},
		{`bp.trigger_out("WAKE")`, 2, 1, true},
		{`bp.trigger_out("WAKE", polarity="low")`, 2, 0, true},
		{`bp.trigger_out("WAKE", level=0)`, 2, 0, true},
		{`bp.gpio(pin).high()`, 0, 0, false},
		{`bp.gpio("NOPE").high()`, 0, 0, false},
		{`sleep(1 * ms)`, 0, 0, false},
	}
	for _, c := range cases {
		p, ok := LinePin(c.line, names)
		if ok != c.ok || (ok && (p.LA != c.la || p.Level != c.lv)) {
			t.Errorf("%s: %+v %v", c.line, p, ok)
		}
	}
}

func i64(v int64) *int64     { return &v }
func f64(v float64) *float64 { return &v }

// a capture at 1 MS/s with t0 at sample 100: LA6 rises at sample 100.5 (0.5 us late... edge at
// index 101 is placed at 100.5 -> 0.5 us), falls at sample 1101.
func fakeCapture() (*Result, *Samples) {
	r := &Result{
		Status:  "done",
		Capture: &CaptureInfo{LARateHz: 1e6, LASamples: 2000, LAT0Sample: 100, T0UncertaintyNS: 100},
		Steps: []Step{
			{I: 0, Line: 5, Cmd: "gpio", Sec: "body", PlannedUS: i64(0), EffectUS: f64(0)},
			{I: 1, Line: 7, Cmd: "gpio", Sec: "body", PlannedUS: i64(1000), EffectUS: f64(1000)},
			{I: 2, Line: 9, Cmd: "la_step", Sec: "body", PlannedUS: i64(2000), IssuedUS: i64(2010)},
			{I: 3, Line: 11, Cmd: "gpio", Sec: "finally", PlannedUS: i64(3000)},
			{I: 4, Line: 12, Cmd: "spi_xfer", Sec: "body", PlannedUS: i64(3000)},
		},
	}
	s := &Samples{LARateHz: 1e6, LA: [][2]int64{
		{0, 0}, {101, 1 << 5}, {1101, 0}, // LA6 high for 1000 us
		{2103, 1 << 1}, {2153, 0}, // LA2 pulse 50 us, 3 us late
	}}
	s.LA = [][2]int64{{0, 0}, {101, 1 << 5}, {1101, 0}, {2103, 1 << 1}, {2153, 0}}
	return r, s
}

func TestMeasure(t *testing.T) {
	r, s := fakeCapture()
	pins := map[int]StepPin{5: {LA: 6, Level: 1}, 7: {LA: 6, Level: 0}, 9: {LA: 2, Level: -1}, 11: {LA: 6, Level: 0}}
	if n := r.Measure(s, pins); n != 3 {
		t.Fatalf("measured %d", n)
	}
	near := func(p *float64, want float64) bool { return p != nil && math.Abs(*p-want) < 1e-6 }
	if !near(r.Steps[0].MeasuredUS, 0.5) || !near(r.Steps[0].ErrorUS, 0.5) {
		t.Errorf("step 0: %v %v", r.Steps[0].MeasuredUS, r.Steps[0].ErrorUS)
	}
	if !near(r.Steps[1].MeasuredUS, 1000.5) {
		t.Errorf("step 1: %v", r.Steps[1].MeasuredUS)
	}
	if !near(r.Steps[2].MeasuredUS, 2002.5) || !near(r.Steps[2].ErrorUS, 2.5) || !near(r.Steps[2].WidthUS, 50) {
		t.Errorf("step 2: %v %v %v", r.Steps[2].MeasuredUS, r.Steps[2].ErrorUS, r.Steps[2].WidthUS)
	}
	// finally steps and other commands stay unmeasured
	if r.Steps[3].MeasuredUS != nil || r.Steps[4].MeasuredUS != nil {
		t.Error("finally or spi step measured")
	}
}

func TestMeasureOutsideWindowAndWrongDirection(t *testing.T) {
	r, s := fakeCapture()
	// step 0 wants a falling edge near 0: the only edge there is rising
	pins := map[int]StepPin{5: {LA: 6, Level: 0}, 7: {LA: 6, Level: 1}}
	if n := r.Measure(s, pins); n != 0 {
		t.Fatalf("measured %d", n)
	}
	if r.Steps[0].MeasuredUS != nil || r.Steps[1].MeasuredUS != nil {
		t.Error("measured something")
	}
}

func TestParseSamplesAndVCD(t *testing.T) {
	lines := []json.RawMessage{
		json.RawMessage(`{"status":"ok","adc_sample_rate_hz":400000,"la_sample_rate_hz":1000000,"b64":"AQACAA","more":true}`),
		json.RawMessage(`{"status":"chunk","la":true,"la_edges":[[0,0],[101,32]],"la_upto":200,"more":false}`),
	}
	s, err := ParseSamples(lines)
	if err != nil {
		t.Fatal(err)
	}
	if s.LARateHz != 1e6 || s.ADCRateHz != 4e5 || len(s.ADC) != 2 || s.ADC[0] != 1 || s.ADC[1] != 2 || len(s.LA) != 2 {
		t.Fatalf("%+v", s)
	}
	e := s.Edges(6, 100)
	if len(e) != 1 || e[0].Level != 1 || math.Abs(e[0].US-0.5) > 1e-9 {
		t.Fatalf("edges %+v", e)
	}
	var b bytes.Buffer
	if err := s.WriteVCD(&b, []int{6}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"$var wire 1 ! LA6 $end", "#0\n0!", "#101000\n1!"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("vcd lacks %q:\n%s", want, b.String())
		}
	}
}

func TestVerdict(t *testing.T) {
	no := false
	cases := []struct {
		r    Result
		want string
	}{
		{Result{Status: "done"}, "passed"},
		{Result{Status: "done", Faults: []Fault{{Cat: "timing", Message: "late"}, {Cat: "capture"}}}, "passed"},
		{Result{Status: "failed", Faults: []Fault{{Cat: "step_error", Message: "x"}}}, "error"},
		{Result{Status: "failed", Faults: []Fault{{Cat: "expect", Message: "x"}}}, "failed"},
		{Result{Status: "done", Checks: []Check{{Line: 3, OK: false}}}, "failed"},
		{Result{Status: "aborted"}, "inconclusive"},
		{Result{Status: "done", OK: &no}, "failed"},
	}
	for _, c := range cases {
		if v, _ := c.r.Verdict(); v != c.want {
			t.Errorf("%+v: %s", c.r, v)
		}
	}
}

func TestCaptureOptionJSON(t *testing.T) {
	b, _ := json.Marshal((&CaptureOption{LA: []int{1, 6}, ADC: "ext", RateHz: 6e6}).JSON())
	if string(b) != `{"adc":{"source":"ext"},"la":["LA1","LA6"],"rate_hz":6000000}` {
		t.Fatal(string(b))
	}
}

func TestReadable(t *testing.T) {
	c := &CaptureInfo{LASamples: 10}
	if !c.Readable() {
		t.Error("plain")
	}
	c.Error = &struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}{Reason: "overflow"}
	if c.Readable() {
		t.Error("overflow keeps nothing")
	}
}
