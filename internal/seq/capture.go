package seq

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ── the capture option ──────────────────────────────────────────────────────────────────────────

// CaptureOption is what `seq run --capture` asks for: the run option capture (API.md "Capture
// during a run").
type CaptureOption struct {
	LA     []int   // LA channels the run is about (the pod records all 14)
	ADC    string  // "" no ADC, else a source: ext, cal1, cal2 or current_in
	RateHz float64 // LA sample rate, 0: the pod picks
}

// JSON is the pod's capture object.
func (c *CaptureOption) JSON() map[string]any {
	m := map[string]any{}
	if len(c.LA) > 0 {
		la := make([]any, len(c.LA))
		for i, n := range c.LA {
			la[i] = fmt.Sprintf("LA%d", n)
		}
		m["la"] = la
	}
	if c.ADC != "" {
		m["adc"] = map[string]any{"source": c.ADC}
	}
	if c.RateHz > 0 {
		m["rate_hz"] = int(c.RateHz)
	}
	return m
}

// CaptureInfo is the result's capture object.
type CaptureInfo struct {
	LA              []json.RawMessage `json:"la"`
	LARateHz        float64           `json:"la_rate_hz"`
	LASamples       int               `json:"la_samples"`
	LAT0Sample      float64           `json:"la_t0_sample"`
	ADCRateHz       float64           `json:"adc_rate_hz"`
	ADCSamples      int               `json:"adc_samples"`
	T0UncertaintyNS float64           `json:"t0_uncertainty_ns"`
	Truncated       bool              `json:"truncated"`
	Error           *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"error"`
}

// nothingKept are the capture errors that leave no samples on the pod.
var nothingKept = map[string]bool{"overflow": true, "not_written": true, "arm": true, "start": true, "skipped": true}

// Readable says there are samples to read back.
func (c *CaptureInfo) Readable() bool {
	if c == nil || (c.LASamples == 0 && c.ADCSamples == 0) {
		return false
	}
	return c.Error == nil || !nothingKept[c.Error.Reason]
}

// ── reading the samples ─────────────────────────────────────────────────────────────────────────

// Chunker sends a command whose reply is several lines and returns them (a *tcpclient.Client or
// *tcpclient.Session; not embeddedci.com).
type Chunker interface {
	Chunks(ctx context.Context, req map[string]any) ([]json.RawMessage, error)
}

// Samples is what capture_read returns.
type Samples struct {
	LARateHz  float64
	ADCRateHz float64
	ADC       []int      // counts
	LA        [][2]int64 // [index, word]: the word holds until the next pair
	LAUpto    int64
}

// ReadCapture reads the run's samples with capture_read.
func ReadCapture(ctx context.Context, c Chunker) (*Samples, error) {
	lines, err := c.Chunks(ctx, map[string]any{"cmd": "capture_read", "offset": 0})
	if err != nil {
		return nil, err
	}
	return ParseSamples(lines)
}

// ParseSamples decodes the reply lines of capture_read.
func ParseSamples(lines []json.RawMessage) (*Samples, error) {
	s := &Samples{}
	for _, raw := range lines {
		var l struct {
			ADCRate float64         `json:"adc_sample_rate_hz"`
			LARate  float64         `json:"la_sample_rate_hz"`
			B64     *string         `json:"b64"`
			Data    json.RawMessage `json:"data"`
			La      bool            `json:"la"`
			Edges   [][2]int64      `json:"la_edges"`
			Upto    int64           `json:"la_upto"`
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("capture_read: %w", err)
		}
		if l.ADCRate > 0 {
			s.ADCRateHz = l.ADCRate
		}
		if l.LARate > 0 {
			s.LARateHz = l.LARate
		}
		if l.B64 != nil {
			b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(*l.B64, "="))
			if err != nil || len(b)%2 != 0 {
				return nil, fmt.Errorf("capture_read: bad sample data")
			}
			for i := 0; i < len(b); i += 2 {
				s.ADC = append(s.ADC, int(b[i])|int(b[i+1])<<8)
			}
		} else if len(l.Data) > 0 && string(l.Data) != "null" {
			var d []int
			if err := json.Unmarshal(l.Data, &d); err == nil {
				s.ADC = append(s.ADC, d...)
			}
		}
		s.LA = append(s.LA, l.Edges...)
		if l.Upto > s.LAUpto {
			s.LAUpto = l.Upto
		}
	}
	return s, nil
}

// Edge is a level change on one LA channel: microseconds since t0 and the new level.
type Edge struct {
	US    float64
	Level int
}

// Edges lists the changes on LA channel ch (1 to 14) in microseconds since t0. An edge between
// sample i-1 and i is placed at i-0.5.
func (s *Samples) Edges(ch int, t0Sample float64) []Edge {
	if ch < 1 || ch > 14 || s.LARateHz <= 0 {
		return nil
	}
	var out []Edge
	prev := -1
	for _, p := range s.LA {
		lv := int(p[1]>>(ch-1)) & 1
		if prev >= 0 && lv != prev {
			out = append(out, Edge{US: (float64(p[0]) - 0.5 - t0Sample) / s.LARateHz * 1e6, Level: lv})
		}
		prev = lv
	}
	return out
}

// ── which pin a step drives ─────────────────────────────────────────────────────────────────────

// StepPin is the LA channel a source line drives and the level it makes: Level -1 when the line
// does not say (any edge).
type StepPin struct {
	LA    int
	Level int
}

const argRe = `("[^"]*"|'[^']*'|\d+)`

var (
	gpioMethodRe = regexp.MustCompile(`\bgpio\s*\(\s*` + argRe + `\s*\)\s*\.\s*(high|low|set|pulse|open_drain)\b(?:\s*\(([^)]*)\))?`)
	gpioFuncRe   = regexp.MustCompile(`\bgpio\s*\.\s*(high|low|set|pulse|open_drain)\s*\(\s*` + argRe + `\s*(?:,([^)]*))?\)`)
	trigRe       = regexp.MustCompile(`\b(trigger_out|la_step)\s*\(\s*` + argRe + `\s*(?:,([^)]*))?\)`)
	levelKwRe    = regexp.MustCompile(`\blevel\s*=\s*(\w+)`)
	polarityRe   = regexp.MustCompile(`\bpolarity\s*=\s*["']low["']`)
)

func lit(s string) int {
	switch strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "level=")) {
	case "0", "False":
		return 0
	case "1", "True":
		return 1
	}
	return -1
}

// ResolvePin turns a pin argument (a name in quotes, "LA5" or a number) into an LA channel.
func ResolvePin(arg string, names map[string]int) (int, bool) {
	arg = strings.TrimSpace(arg)
	if n, err := strconv.Atoi(arg); err == nil {
		return n, n >= 1 && n <= 14
	}
	arg = strings.Trim(arg, `"'`)
	if n, ok := names[arg]; ok {
		return n, true
	}
	for k, n := range names {
		if strings.EqualFold(k, arg) {
			return n, true
		}
	}
	if len(arg) > 2 && strings.EqualFold(arg[:2], "la") {
		if n, err := strconv.Atoi(arg[2:]); err == nil && n >= 1 && n <= 14 {
			return n, true
		}
	}
	return 0, false
}

// LinePin reads one source line for a gpio, gpio.pulse, la_step or trigger_out call on a pin it
// can name. ok is false for every other line.
func LinePin(line string, names map[string]int) (StepPin, bool) {
	var arg, method, rest string
	if m := gpioMethodRe.FindStringSubmatch(line); m != nil {
		arg, method, rest = m[1], m[2], m[3]
	} else if m := gpioFuncRe.FindStringSubmatch(line); m != nil {
		method, arg, rest = m[1], m[2], m[3]
	} else if m := trigRe.FindStringSubmatch(line); m != nil {
		method, arg, rest = m[1], m[2], m[3]
	} else {
		return StepPin{}, false
	}
	la, ok := ResolvePin(arg, names)
	if !ok {
		return StepPin{}, false
	}
	p := StepPin{LA: la, Level: -1}
	switch method {
	case "high":
		p.Level = 1
	case "low":
		p.Level = 0
	case "set":
		p.Level = lit(rest)
		if i := strings.LastIndex(rest, ","); i >= 0 && p.Level < 0 {
			p.Level = lit(rest[i+1:])
		}
	case "open_drain":
		p.Level = 1
		if strings.TrimSpace(rest) != "" {
			p.Level = lit(rest)
		}
	case "trigger_out":
		low := polarityRe.MatchString(rest)
		p.Level = 1
		if m := levelKwRe.FindStringSubmatch(rest); m != nil {
			p.Level = lit(m[1])
		} else if strings.TrimSpace(rest) == "" {
			p.Level = 1
		}
		if low && p.Level >= 0 {
			p.Level = 1 - p.Level
		}
	default: // pulse, la_step
	}
	return p, true
}

// SourcePins maps each file line of src to the pin it drives.
func SourcePins(src *Source, names map[string]int) map[int]StepPin {
	out := map[int]StepPin{}
	for k, l := range strings.Split(src.Text, "\n") {
		if p, ok := LinePin(l, names); ok {
			out[src.LineOffset+1+k] = p
		}
	}
	return out
}

// DrivenChannels is the sorted channels the pins use.
func DrivenChannels(pins map[int]StepPin) []int {
	set := map[int]bool{}
	for _, p := range pins {
		set[p.LA] = true
	}
	var out []int
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// waitRe finds a bp.wait_for call and its first argument: rising("ACK"), falling(6), edge("LA7") or a bare
// pin as in wait_for("ACK", edge="rising", timeout=...).
var waitRe = regexp.MustCompile(`wait_for\(\s*(?:(?:rising|falling|edge)\(\s*)?(?:"([^"]+)"|'([^']+)'|([0-9]+))`)

// WaitChannels is the LA channels the bp.wait_for calls of src watch (the ones it can name), sorted.
func WaitChannels(src *Source, names map[string]int) []int {
	set := map[int]bool{}
	for _, m := range waitRe.FindAllStringSubmatch(src.Text, -1) {
		arg := m[1] + m[2] + m[3]
		if n, ok := ResolvePin(arg, names); ok {
			set[n] = true
		}
	}
	var out []int
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// WithChannels is the sorted union of two channel lists.
func WithChannels(a, b []int) []int {
	set := map[int]bool{}
	for _, n := range append(append([]int{}, a...), b...) {
		set[n] = true
	}
	var out []int
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// ── measuring ───────────────────────────────────────────────────────────────────────────────────

const (
	boundedWindowUS    = 25.0
	bestEffortBeforeUS = 50.0
	bestEffortAfterUS  = 2000.0
)

// Measure fills MeasuredUS, ErrorUS and WidthUS of the body steps that drive a pin the capture
// saw, the way the SDK does: the nearest edge of the right direction within 25 us of the step's
// effect (a best-effort step: from 50 us before its start to 2 ms after), each edge used once.
// It returns how many steps it measured.
func (r *Result) Measure(s *Samples, pins map[int]StepPin) int {
	if r.Capture == nil || s == nil || s.LARateHz <= 0 {
		return 0
	}
	t0 := r.Capture.LAT0Sample
	edges := map[int][]Edge{}
	used := map[[2]int64]bool{}
	n := 0
	for k := range r.Steps {
		st := &r.Steps[k]
		pin, ok := pins[st.Line]
		if !ok || st.Sec != "body" || st.PlannedUS == nil || (st.Ran != nil && !*st.Ran) {
			continue
		}
		if st.Cmd != "gpio" && st.Cmd != "la_step" {
			continue
		}
		if _, ok := edges[pin.LA]; !ok {
			edges[pin.LA] = s.Edges(pin.LA, t0)
		}
		e := float64(*st.PlannedUS)
		lo, hi := e-bestEffortBeforeUS, e+bestEffortAfterUS
		switch {
		case st.EffectUS != nil:
			e = *st.EffectUS
			w := math.Max(boundedWindowUS, math.Max(8/s.LARateHz*1e6, 2*r.Capture.T0UncertaintyNS/1000))
			lo, hi = e-w, e+w
		case st.IssuedUS != nil:
			e = float64(*st.IssuedUS)
			lo, hi = e-bestEffortBeforeUS, e+bestEffortAfterUS
		}
		level := -1
		if st.Cmd == "gpio" {
			level = pin.Level
		}
		best := -1
		for i, ed := range edges[pin.LA] {
			if level >= 0 && ed.Level != level {
				continue
			}
			if ed.US < lo || ed.US > hi || used[[2]int64{int64(pin.LA), int64(math.Round(ed.US * 1000))}] {
				continue
			}
			if best < 0 || math.Abs(ed.US-e) < math.Abs(edges[pin.LA][best].US-e) {
				best = i
			}
		}
		if best < 0 {
			continue
		}
		got := edges[pin.LA][best]
		used[[2]int64{int64(pin.LA), int64(math.Round(got.US * 1000))}] = true
		m := got.US
		st.MeasuredUS = &m
		er := m - float64(*st.PlannedUS)
		st.ErrorUS = &er
		if st.Cmd == "la_step" {
			for _, nx := range edges[pin.LA][best+1:] {
				if nx.Level != got.Level {
					w := nx.US - got.US
					st.WidthUS = &w
					used[[2]int64{int64(pin.LA), int64(math.Round(nx.US * 1000))}] = true
					break
				}
			}
		}
		n++
	}
	return n
}

// ── saving ──────────────────────────────────────────────────────────────────────────────────────

// WriteVCD writes the LA channels in chans (all 14 when empty) as a VCD file, timestamps in
// nanoseconds since the first sample.
func (s *Samples) WriteVCD(w io.Writer, chans []int) error {
	if len(chans) == 0 {
		for i := 1; i <= 14; i++ {
			chans = append(chans, i)
		}
	}
	bw := bufio.NewWriter(w)
	fmt.Fprintf(bw, "$timescale 1 ns $end\n$scope module benchpod $end\n")
	id := func(i int) string { return string(rune('!' + i)) }
	for i, ch := range chans {
		fmt.Fprintf(bw, "$var wire 1 %s LA%d $end\n", id(i), ch)
	}
	fmt.Fprintf(bw, "$upscope $end\n$enddefinitions $end\n")
	prev := map[int]int{}
	for _, p := range s.LA {
		ns := int64(math.Round(float64(p[0]) / s.LARateHz * 1e9))
		first := true
		for i, ch := range chans {
			lv := int(p[1]>>(ch-1)) & 1
			if old, ok := prev[ch]; ok && old == lv {
				continue
			}
			if first {
				fmt.Fprintf(bw, "#%d\n", ns)
				first = false
			}
			prev[ch] = lv
			fmt.Fprintf(bw, "%d%s\n", lv, id(i))
		}
	}
	return bw.Flush()
}

// WriteADCCSV writes the ADC counts, one per line with the time in microseconds since the first sample.
func (s *Samples) WriteADCCSV(w io.Writer) error {
	bw := bufio.NewWriter(w)
	fmt.Fprintln(bw, "t_us,counts")
	for i, c := range s.ADC {
		fmt.Fprintf(bw, "%.3f,%d\n", float64(i)/s.ADCRateHz*1e6, c)
	}
	return bw.Flush()
}
