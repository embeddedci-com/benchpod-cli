// Package seq runs timed sequences on a BenchPod: a small subset of Python, compiled and run by
// the pod on its own clock (the `sequence` command, benchpod-firmware API.md "Timed sequences").
// This file finds a function in a Python file and turns --arg values into JSON.
package seq

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxSourceBytes is the largest source the pod compiles.
const MaxSourceBytes = 16 * 1024

// Source is one function ready for the pod's compile.
type Source struct {
	Text string // the def and its body, dedented; it ends with a newline
	// LineOffset is the def's line number in the file minus one: sent as line_offset, so the pod's
	// line numbers are the file's.
	LineOffset int
}

// SplitTarget splits "file.py::func" at the last "::".
func SplitTarget(target string) (file, fn string, err error) {
	i := strings.LastIndex(target, "::")
	if i <= 0 || i+2 >= len(target) {
		return "", "", fmt.Errorf("%q is not FILE.py::FUNCTION", target)
	}
	fn = target[i+2:]
	if !identRe.MatchString(fn) {
		return "", "", fmt.Errorf("%q is not a function name", fn)
	}
	return target[:i], fn, nil
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Extract finds `def fn(` in src at any indentation and returns that def and its indented body,
// dedented. A decorator line above the def (@on_pod, @on_pod(...)) is left out.
func Extract(src, fn string) (*Source, error) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")
	defRe := regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+` + regexp.QuoteMeta(fn) + `\s*\(`)
	start, indent := -1, ""
	for i, l := range lines {
		if m := defRe.FindStringSubmatch(l); m != nil {
			start, indent = i, m[1]
			break
		}
	}
	if start < 0 {
		return nil, notFound(lines, fn)
	}
	end := start + 1
	// a signature can span lines: read to the closing parenthesis before looking at indentation
	var st scanState
	st.scan(lines[start])
	for st.open() && end < len(lines) {
		st.scan(lines[end])
		end++
	}
	last := end - 1
	body := map[int]bool{} // column 0 comment lines inside the body, sent as empty lines
	for ; end < len(lines); end++ {
		l := lines[end]
		if st.open() {
			// inside a bracket or a triple-quoted string: the line belongs to the statement, wherever it starts
			st.scan(l)
			last = end
			continue
		}
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		indented := strings.HasPrefix(l, indent) && len(l) > len(indent) && (l[len(indent)] == ' ' || l[len(indent)] == '\t')
		if strings.HasPrefix(t, "#") {
			// a comment does not end the function whatever its column; one after the last statement is not part of it
			if !indented {
				body[end] = true
			}
			continue
		}
		if !indented {
			break
		}
		st.scan(l)
		last = end
	}
	var b strings.Builder
	for i := start; i <= last; i++ {
		if body[i] {
			b.WriteByte('\n')
			continue
		}
		b.WriteString(strings.TrimPrefix(lines[i], indent))
		b.WriteByte('\n')
	}
	text := strings.TrimRight(b.String(), " \t\n") + "\n"
	text, err := Translate(text)
	if err != nil {
		if we, ok := err.(*WordError); ok {
			return nil, &SourceWordError{WordError: we, LineOffset: start}
		}
		return nil, err
	}
	if len(text) > MaxSourceBytes {
		return nil, fmt.Errorf("%s is %d bytes: the pod takes at most %d; split it into shorter sequences", fn, len(text), MaxSourceBytes)
	}
	return &Source{Text: text, LineOffset: start}, nil
}

// SourceWordError is a WordError with the def's position in the file, so the message can say FILE:LINE:COL.
type SourceWordError struct {
	*WordError
	LineOffset int
}

// FileLine is the line in the file.
func (e *SourceWordError) FileLine() int { return e.Line + e.LineOffset }

// scanState follows brackets and triple-quoted strings from one line to the next, so a line at column 0
// inside either is not mistaken for the end of the function.
type scanState struct {
	depth  int
	triple string // """ or ''' while inside such a string
}

func (s *scanState) open() bool { return s.depth > 0 || s.triple != "" }

// scan reads one line. Single-line strings and comments are skipped.
func (s *scanState) scan(line string) {
	var q byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case s.triple != "":
			if c == '\\' {
				i++
			} else if strings.HasPrefix(line[i:], s.triple) {
				s.triple = ""
				i += 2
			}
		case q != 0:
			if c == '\\' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			if strings.HasPrefix(line[i:], strings.Repeat(string(c), 3)) {
				s.triple = strings.Repeat(string(c), 3)
				i += 2
			} else {
				q = c
			}
		case c == '#':
			return
		case c == '(' || c == '[' || c == '{':
			s.depth++
		case c == ')' || c == ']' || c == '}':
			s.depth--
		}
	}
}

var anyDefRe = regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

func notFound(lines []string, fn string) error {
	var names []string
	for _, l := range lines {
		if m := anyDefRe.FindStringSubmatch(l); m != nil {
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("no function %s: the file defines no functions", fn)
	}
	sort.Strings(names)
	return fmt.Errorf("no function %s in the file (it defines %s)", fn, strings.Join(names, ", "))
}

var unitRe = regexp.MustCompile(`^(-?[0-9]+(?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?)(ms|us|ns|s)$`)

// ParseArgs turns name=value pairs into the pod's args. A value is JSON when it parses (numbers,
// true, false, "text", lists); a time with a unit (1ms, 250us, 2s) is seconds; anything else is
// text.
func ParseArgs(pairs []string) (map[string]any, error) {
	out := map[string]any{}
	for _, p := range pairs {
		name, val, ok := strings.Cut(p, "=")
		name = strings.TrimSpace(name)
		if !ok || !identRe.MatchString(name) {
			return nil, fmt.Errorf("--arg %q: want name=value", p)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("--arg %s is given twice", name)
		}
		out[name] = ParseValue(val)
	}
	return out, nil
}

// ParseValue is one --arg value.
func ParseValue(v string) any {
	s := strings.TrimSpace(v)
	var j any
	if err := json.Unmarshal([]byte(s), &j); err == nil && j != nil {
		return j
	}
	if m := unitRe.FindStringSubmatch(s); m != nil {
		f, _ := strconv.ParseFloat(m[1], 64)
		switch m[2] {
		case "ms":
			f /= 1e3
		case "us":
			f /= 1e6
		case "ns":
			f /= 1e9
		}
		return f
	}
	return v
}
