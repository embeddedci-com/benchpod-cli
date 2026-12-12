package seq

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
)

// SavedFormat is the "format" member of a run saved by the Python SDK (SequenceResult.save, the
// seq/<n>-<name>.seq.json.gz files of a test run folder).
const SavedFormat = "embeddedci-sequence-run"

// savedMaxVersion is the newest file version this reader knows.
const savedMaxVersion = 1

// SavedRun is a run saved by the SDK, read for display: the result in the pod's own shape (so Render
// prints it like a live run) and what the saved file adds around it.
type SavedRun struct {
	Result *Result
	// Doc is the saved document, decompressed, as it was in the file.
	Doc []byte
	// File is the source file the program came from (as the SDK saved it), Name the function.
	File, Name string
	Firmware   string
	SDK        string
	Simulated  bool
	// Verdict and VerdictReason are what the SDK's fault policy made of the run (they can differ from the
	// verdict the default policy gives the same result).
	Verdict, VerdictReason string
	// Attempts is the number of earlier attempts of a retried run.
	Attempts int
}

// ReadSaved reads a saved run: gzip-compressed (the .seq.json.gz convention) or plain JSON.
func ReadSaved(r io.Reader) (*SavedRun, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("not a saved sequence run (%v)", err)
		}
		if data, err = io.ReadAll(zr); err != nil {
			return nil, fmt.Errorf("not a saved sequence run (%v)", err)
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("not a saved sequence run (%v)", err)
	}
	if f, _ := doc["format"].(string); f != SavedFormat {
		return nil, fmt.Errorf("not a saved sequence run (format %q, want %q)", f, SavedFormat)
	}
	if v, _ := doc["version"].(float64); v > savedMaxVersion {
		return nil, fmt.Errorf("saved by a newer SDK (file version %v); update the CLI", v)
	}
	pod := savedToPod(doc)
	raw, err := json.Marshal(pod)
	if err != nil {
		return nil, err
	}
	res, err := ParseResult(raw)
	if err != nil {
		return nil, err
	}
	// Measured runs: the capture's matches are saved per step, in seconds.
	for i, st := range sliceOf(doc["steps"]) {
		if i >= len(res.Steps) {
			break
		}
		if v, ok := secondsAsUS(st, "measured"); ok {
			res.Steps[i].MeasuredUS = &v
		}
		if v, ok := secondsAsUS(st, "error"); ok {
			res.Steps[i].ErrorUS = &v
		}
		if v, ok := secondsAsUS(st, "measured_width"); ok {
			res.Steps[i].WidthUS = &v
		}
	}
	if c, ok := pod["capture"]; ok {
		cb, _ := json.Marshal(c)
		var ci CaptureInfo
		if json.Unmarshal(cb, &ci) == nil {
			res.Capture = &ci
		}
	}
	prog := mapOf(doc["program"])
	run := &SavedRun{Result: res, Doc: data}
	run.File, _ = prog["filename"].(string)
	if lm, ok := prog["linemap"].(map[string]any); ok && len(lm) > 0 && run.Result != nil {
		// a program with helpers from other files: the saved lines are lines of its text, the SDK kept the map
		m := map[int]Loc{}
		for k, v := range lm {
			n, err := strconv.Atoi(k)
			pair, _ := v.([]any)
			if err != nil || len(pair) != 2 {
				continue
			}
			f, _ := pair[0].(string)
			l, _ := pair[1].(float64)
			m[n] = Loc{f, int(l)}
		}
		run.Result.SetLineMap(func(line int) (string, int, bool) {
			if l, ok := m[line]; ok {
				return l.File, l.Line, true
			}
			return "", line, false
		})
	}
	run.Name, _ = prog["name"].(string)
	run.Firmware, _ = doc["firmware"].(string)
	run.SDK, _ = doc["sdk"].(string)
	run.Simulated, _ = doc["simulated"].(bool)
	run.Verdict, _ = doc["verdict"].(string)
	run.VerdictReason, _ = doc["verdict_reason"].(string)
	run.Attempts = len(sliceOf(doc["attempts"]))
	return run, nil
}

// savedToPod rewrites a saved document into the pod's result JSON (microseconds and nanoseconds,
// "sec" for the section, one member per time with its unit in the name), the shape Result reads. Each
// time is looked up under the names the SDK has used for it (seconds as "late", "late_s"; or the pod's
// own "late_us"), so a renamed field in a newer file does not break the reader.
func savedToPod(doc map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"status", "run_id", "value", "faults", "checks", "t0_source", "steps_cut", "t0_edge_fpga_ts", "mark_steps"} {
		if v, ok := doc[k]; ok {
			out[k] = v
		}
	}
	if mk, ok := doc["mark_steps"]; ok && mk != nil {
		if _, isMap := mk.(map[string]any); !isMap {
			out["mark_steps"] = map[string]any{"la": mk}
		}
	}
	names := taskNames(doc)
	var steps []any
	for _, s := range sliceOf(doc["steps"]) {
		steps = append(steps, podStep(s, names))
	}
	out["steps"] = steps
	var faults []any
	for _, f := range sliceOf(doc["faults"]) {
		f = copyMap(f)
		if _, has := f["task"]; has {
			f["task"] = taskNumber(f["task"], names)
		}
		faults = append(faults, f)
	}
	out["faults"] = faults
	if t := mapOf(doc["timing"]); t != nil {
		out["timing"] = podTiming(t)
	}
	if t := mapOf(doc["trigger_out"]); t != nil {
		out["trigger_out"] = convert(t, []tm{{"issued", "issued_us", 1e6, true}, {"effect", "effect_us", 1e6, false}}, "ok", "la", "late_ns", "with_step")
	}
	if t := mapOf(doc["start_on"]); t != nil {
		out["start_on"] = convert(t, []tm{{"timeout", "timeout_us", 1e6, true}, {"waited", "waited_us", 1e6, false}, {"seen_late", "seen_late_us", 1e6, false}}, "la", "edge", "seen")
	}
	if t := mapOf(doc["steps_truncated"]); t != nil {
		out["steps_truncated"] = podTruncated(t)
	}
	if t := mapOf(doc["capture"]); t != nil {
		c := map[string]any{}
		for _, k := range []string{"la", "la_rate_hz", "la_samples", "la_t0_sample", "adc_rate_hz", "adc_samples", "t0_uncertainty_ns", "truncated", "error"} {
			if v, ok := t[k]; ok {
				c[k] = v
			}
		}
		if e, ok := t["read_error"].(string); ok && e != "" && c["error"] == nil {
			c["error"] = map[string]any{"reason": "read", "message": e}
		}
		out["capture"] = c
	}
	var mons []any
	for _, m := range sliceOf(doc["monitors"]) {
		mons = append(mons, convert(m, []tm{
			{"every", "every_us", 1e6, false}, {"start", "start_us", 1e6, false}, {"end", "end_us", 1e6, false},
			{"first_violation", "first_violation_us", 1e6, false}, {"max_gap", "max_gap_us", 1e6, false},
			{"max_slip", "max_slip_us", 1e6, false}, {"reaction", "reaction_us", 1e6, false}},
			"m", "name", "line", "on_fail", "confirm", "samples", "violations", "read_errors", "first_value", "min", "max", "slipped", "tripped"))
	}
	out["monitors"] = mons
	if t := mapOf(doc["safe_state"]); t != nil {
		out["safe_state"] = convert(t, []tm{{"trigger", "trigger_us", 1e6, false}, {"first_effect", "first_effect_us", 1e6, false}, {"reaction", "reaction_us", 1e6, false}},
			"reason", "monitor", "ok", "failed_steps", "ignored")
	}
	if t := mapOf(doc["link"]); t != nil {
		out["link"] = convert(t, []tm{{"timeout", "timeout_ms", 1e3, true}, {"last_seen", "last_seen_us", 1e6, false}, {"lost_at", "lost_us", 1e6, false}}, "lost")
	}
	var md []any
	for _, m := range sliceOf(doc["max_duration"]) {
		md = append(md, convert(m, []tm{{"limit", "limit_us", 1e6, false}, {"set", "set_us", 1e6, false}, {"reset", "reset_us", 1e6, false}, {"late", "late_us", 1e6, false}},
			"i", "line", "output", "expired", "at_run_end", "reset_ok"))
	}
	out["max_duration"] = md
	var tasks []any
	for _, t := range sliceOf(doc["tasks"]) {
		c := convert(t, []tm{{"start", "start_us", 1e6, false}, {"end", "end_us", 1e6, false}}, "task", "name", "line")
		if v, ok := t["outcome"]; ok {
			c["end"] = v
		}
		tasks = append(tasks, c)
	}
	out["tasks"] = tasks
	return out
}

// tm is one time member: the saved name, the pod's name, the factor from seconds and whether the pod's
// number is a whole integer.
type tm struct {
	saved, pod string
	factor     float64
	integer    bool
}

// convert copies the plain members and converts the time members.
func convert(src map[string]any, times []tm, plain ...string) map[string]any {
	out := map[string]any{}
	for _, k := range plain {
		if v, ok := src[k]; ok {
			out[k] = v
		}
	}
	for _, t := range times {
		if v, ok := seconds(src, t.saved); ok {
			out[t.pod] = scaled(v, t.factor, t.integer)
		}
	}
	return out
}

func scaled(seconds, factor float64, integer bool) any {
	v := seconds * factor
	if integer {
		return int64(math.Round(v))
	}
	return math.Round(v*1000) / 1000
}

// seconds reads a time of the saved document in seconds: "name" or "name_s" in seconds, "name_ms",
// "name_us" or "name_ns" in that unit.
func seconds(m map[string]any, name string) (float64, bool) {
	for _, c := range []struct {
		suffix string
		scale  float64
	}{{"", 1}, {"_s", 1}, {"_ms", 1e-3}, {"_us", 1e-6}, {"_ns", 1e-9}} {
		if v, ok := m[name+c.suffix].(float64); ok {
			return v * c.scale, true
		}
	}
	return 0, false
}

func secondsAsUS(m map[string]any, name string) (float64, bool) {
	v, ok := seconds(m, name)
	if !ok {
		return 0, false
	}
	return math.Round(v*1e9) / 1e3, true
}

func podStep(s map[string]any, names map[string]int) map[string]any {
	out := convert(s, []tm{
		{"planned", "planned_us", 1e6, true}, {"issued", "issued_us", 1e6, true}, {"end", "end_us", 1e6, true},
		{"late", "late_us", 1e6, true}, {"effect", "effect_us", 1e6, false}, {"timeout", "timeout_us", 1e6, true},
		{"edge_time", "measured_us", 1e6, false}, {"waited", "waited_us", 1e6, false}, {"seen_late", "seen_late_us", 1e6, false},
		{"anchor", "anchor_us", 1e6, false}, {"masked", "masked_ns", 1e9, true}},
		"i", "line", "cmd", "ok", "data", "level", "resource", "late_ns", "conflict_with", "trigger", "chained", "unsplit",
		"fpga_ts", "ran_bounded", "guarantee_broken", "la", "edge", "edge_from_poll", "after_edge", "iter", "after_decision", "expired", "collided_with")
	if v, ok := s["section"]; ok {
		out["sec"] = v
	} else if v, ok := s["sec"]; ok {
		out["sec"] = v
	}
	if v, ok := s["task"]; ok {
		out["task"] = taskNumber(v, names)
	}
	if cw := mapOf(s["collided_with"]); cw != nil {
		cw = copyMap(cw)
		cw["task"] = taskNumber(cw["task"], names)
		out["collided_with"] = cw
	}
	return out
}

// taskNames maps a task's name to its number (1 to 3, source order) for a file that names the task
// of a step or fault instead of numbering it.
func taskNames(doc map[string]any) map[string]int {
	names := map[string]int{}
	for i, t := range sliceOf(doc["tasks"]) {
		n := i + 1
		if v, ok := t["task"].(float64); ok {
			n = int(v)
		}
		if s, ok := t["name"].(string); ok && s != "" {
			names[s] = n
		}
	}
	return names
}

func taskNumber(v any, names map[string]int) any {
	switch t := v.(type) {
	case string:
		if n, ok := names[t]; ok {
			return n
		}
		return 0
	case nil:
		return 0
	}
	return v
}

func podTiming(t map[string]any) map[string]any {
	out := convert(t, []tm{
		{"max_late", "max_late_us", 1e6, false}, {"max_masked", "max_masked_ns", 1e9, true}, {"max_post", "max_post_ns", 1e9, true},
		{"late_decision_max", "late_decision_max_us", 1e6, false}},
		"bounded_steps", "hard_steps", "max_late_step", "late_decisions", "misses", "max_misses", "load_pct", "monitor_ns", "yields", "fpga")
	if v, ok := t["yield_info"]; ok {
		out["yield"] = v
	} else if v, ok := t["yield"]; ok {
		out["yield"] = v
	}
	return out
}

func podTruncated(t map[string]any) map[string]any {
	out := map[string]any{"dropped": t["dropped"]}
	var per []any
	for _, p := range sliceOf(t["per_step"]) {
		c := convert(p, nil, "i", "count", "faults")
		if v, ok := seconds(p, "late_min"); ok {
			c["late_min_ns"] = scaled(v, 1e9, true)
		}
		if v, ok := seconds(p, "late_max"); ok {
			c["late_max_ns"] = scaled(v, 1e9, true)
		}
		if v, ok := seconds(p, "late_mean"); ok {
			c["late_mean_ns"] = v * 1e9
		}
		per = append(per, c)
	}
	out["per_step"] = per
	return out
}

func sliceOf(v any) []map[string]any {
	var out []map[string]any
	list, _ := v.([]any)
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func mapOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Where names a saved run for the header line of Render: "a saved run (firmware 4.0.12)".
func (s *SavedRun) Where() string {
	switch {
	case s.Simulated:
		return "a saved run (simulated)"
	case s.Firmware != "":
		return "a saved run (firmware " + s.Firmware + ")"
	}
	return "a saved run"
}
