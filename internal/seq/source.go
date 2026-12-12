// Package seq runs timed sequences on a BenchPod: a small subset of Python, compiled and run by
// the pod on its own clock (the `sequence` command, benchpod-firmware API.md "Timed sequences").
// This file finds a function in a Python file and turns --arg values into JSON.
package seq

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxSourceBytes is the largest source the pod compiles.
const MaxSourceBytes = 16 * 1024

// Source is one sequence ready for the pod's compile: its function, and the functions of the file it calls.
type Source struct {
	Text string // the defs, dedented, helpers first and the sequence last; it ends with a newline
	// LineOffset is the first def's line number in the file minus one: sent as line_offset, so the pod's
	// line numbers are the file's (the functions keep their own file lines; the gaps between them are blank).
	LineOffset int
	// Name is the sequence's function.
	Name string
	// Helpers are the functions the sequence calls (and they call), in file order; none for a lone function.
	Helpers []string
}

// MaxFunctions and MaxCallDepth are what the pod's compiler allows (firmware API.md, "Calling functions").
const (
	MaxFunctions = 8
	MaxCallDepth = 3
)

// SplitTarget splits "file.py::func" at the last "::". Without "::" it is just a file and fn is "": the
// caller picks the file's one @on_pod function (OnPodFunctions).
func SplitTarget(target string) (file, fn string, err error) {
	i := strings.LastIndex(target, "::")
	if i < 0 && target != "" {
		return target, "", nil
	}
	if i <= 0 || i+2 >= len(target) {
		return "", "", fmt.Errorf("%q is not FILE.py or FILE.py::FUNCTION", target)
	}
	fn = target[i+2:]
	if !identRe.MatchString(fn) {
		return "", "", fmt.Errorf("%q is not a function name", fn)
	}
	return target[:i], fn, nil
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var classRe = regexp.MustCompile(`^\s*class\s+[A-Za-z_][A-Za-z0-9_]*\s*[(:]`)

var onPodRe = regexp.MustCompile(`^\s*@(?:[A-Za-z_][A-Za-z0-9_]*\.)*on_pod\b`)

// OnPodFunctions lists the functions of src decorated with @on_pod (or @on_pod(...), @benchpod.on_pod), in file order.
func OnPodFunctions(src string) []string {
	var names []string
	pending := false
	for _, l := range codeLines(strings.ReplaceAll(src, "\r\n", "\n")) { // strings and comments blanked: a docstring's example is not a def
		if onPodRe.MatchString(l) {
			pending = true
			continue
		}
		if classRe.MatchString(l) {
			pending = false // a decorator on a class is not one on the first method inside it
			continue
		}
		if m := anyDefRe.FindStringSubmatch(l); m != nil {
			if pending {
				names = append(names, m[1])
			}
			pending = false
		}
	}
	return names
}

// DefaultFunction is the function `benchpod seq ... FILE.py` runs: the file's one @on_pod function.
func DefaultFunction(src string) (string, error) {
	names := OnPodFunctions(src)
	switch len(names) {
	case 1:
		return names[0], nil
	case 0:
		return "", errors.New("the file has no @on_pod function: name the function as FILE.py::FUNCTION")
	}
	return "", fmt.Errorf("the file has %d @on_pod functions (%s): name one as FILE.py::FUNCTION", len(names), strings.Join(names, ", "))
}

// def is one function in a file: its lines [start, last] and the indentation of its def.
type def struct {
	name        string
	start, last int
	indent      string
	scope       string       // the blocks around it ("" at the top of the file)
	body        map[int]bool // column 0 comment lines inside the body, sent as empty lines
}

// defScopes gives, for each line that opens a def or a class, the names of the blocks around it (an outer class or
// def, by indentation), joined with dots: "" at the top of the file, "Rig" for a method of class Rig, "f()" for a
// def inside the function f.
func defScopes(code []string) map[int]string {
	type open struct {
		indent int
		name   string
	}
	var stack []open
	out := map[int]string{}
	for i, l := range code {
		m := scopeRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		w := len(m[1])
		for len(stack) > 0 && stack[len(stack)-1].indent >= w {
			stack = stack[:len(stack)-1]
		}
		names := make([]string, len(stack))
		for k, o := range stack {
			names[k] = o.name
		}
		out[i] = strings.Join(names, ".")
		name := m[2]
		if !strings.HasPrefix(strings.TrimSpace(l), "class") {
			name += "()" // a def: its names are visible to the defs inside it, a class's are not
		}
		stack = append(stack, open{w, name})
	}
	return out
}

// inClass says the innermost block of scope is a class: a bare name called there does not see the class's defs.
func inClass(scope string) bool {
	return scope != "" && !strings.HasSuffix(scope, "()")
}

// visibleFrom says a bare call in seq (or a helper extracted with it) reaches h, as Python resolves the name: a
// top-level def, or a def in the same function as seq. A method is never reached by a bare name, not even from
// another method of its class (that is self.name(...)).
func visibleFrom(h, seq *def) bool {
	return h.scope == "" || (h.scope == seq.scope && !inClass(h.scope))
}

var scopeRe = regexp.MustCompile(`^(\s*)(?:(?:async\s+)?def|class)\s+([A-Za-z_][A-Za-z0-9_]*)\s*[(:]`)

// findDef finds `def fn(` in lines (not in a string or comment). A def in the scope `prefer` wins (default: the top
// level of the file), so a method of the same name does not hide a function; failing that, a top-level one, then the
// first anywhere. The pod refuses a function defined twice, so does this, for two defs in the same scope.
func findDef(lines []string, fn string, prefer ...string) (*def, error) {
	want := ""
	if len(prefer) > 0 {
		want = prefer[0]
	}
	defRe := regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+` + regexp.QuoteMeta(fn) + `\s*\(`)
	code := codeLines(strings.Join(lines, "\n"))
	scopes := defScopes(code)
	type cand struct {
		line   int
		indent string
		scope  string
	}
	var cands []cand
	for i, l := range code {
		if m := defRe.FindStringSubmatch(l); m != nil {
			cands = append(cands, cand{i, m[1], scopes[i]})
		}
	}
	if len(cands) == 0 {
		return nil, notFound(lines, fn)
	}
	pick := cands[0]
	for _, rank := range []func(cand) bool{
		func(c cand) bool { return c.scope == want && !inClass(want) },
		func(c cand) bool { return c.scope == "" },
	} {
		found := false
		for _, c := range cands {
			if rank(c) {
				pick, found = c, true
				break
			}
		}
		if found {
			break
		}
	}
	start, indent := pick.line, pick.indent
	for _, c := range cands {
		if c.scope == pick.scope && c.indent == indent && c.line != start {
			return nil, fmt.Errorf("line %d: the function `%s` is defined twice (also at line %d): rename one of them",
				max(c.line, start)+1, fn, min(c.line, start)+1)
		}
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
	body := map[int]bool{}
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
	return &def{name: fn, start: start, last: last, indent: indent, scope: pick.scope, body: body}, nil
}

// text is the def's lines, dedented, without trailing blank lines, ending with a newline.
func (d *def) text(lines []string) string {
	var b strings.Builder
	for i := d.start; i <= d.last; i++ {
		if d.body[i] {
			b.WriteByte('\n')
			continue
		}
		b.WriteString(strings.TrimPrefix(lines[i], d.indent))
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), " \t\n") + "\n"
}

// Extract finds `def fn(` in src at any indentation and returns that def and its indented body,
// dedented, with the functions of the file it calls (as `f(bp, ...)`, and the ones they call) above it. A
// decorator line above a def (@on_pod, @on_pod(...)) is left out.
func Extract(src, fn string) (*Source, error) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")
	seqDef, err := findDef(lines, fn)
	if err != nil {
		return nil, err
	}
	helpers, err := collectHelpers(lines, seqDef)
	if err != nil {
		return nil, err
	}
	var text string
	first := seqDef.start
	if len(helpers) == 0 {
		text = seqDef.text(lines)
	} else {
		parts := append(helpers, seqDef) // helpers are in file order, all above the sequence
		first = parts[0].start
		var b strings.Builder
		cur := first
		for _, p := range parts {
			b.WriteString(strings.Repeat("\n", p.start-cur))
			t := p.text(lines)
			b.WriteString(t)
			cur = p.start + strings.Count(t, "\n")
		}
		text = b.String()
	}
	text, err = Translate(text)
	if err != nil {
		if we, ok := err.(*WordError); ok {
			return nil, &SourceWordError{WordError: we, LineOffset: first}
		}
		return nil, err
	}
	if len(text) > MaxSourceBytes {
		return nil, fmt.Errorf("%s is %d bytes: the pod takes at most %d; split it into shorter sequences", fn, len(text), MaxSourceBytes)
	}
	src2 := &Source{Text: text, LineOffset: first, Name: fn}
	for _, h := range helpers {
		src2.Helpers = append(src2.Helpers, h.name)
	}
	return src2, nil
}

var podParamRe = regexp.MustCompile(`^\s*(?:async\s+)?def\s+[A-Za-z_][A-Za-z0-9_]*\s*\(\s*(?:(?:self|cls)\s*,\s*)?([A-Za-z_][A-Za-z0-9_]*)`)

// calledNames are the names called as name(pod, ...) in a def's text, in order, each once. Strings and comments are
// blanked first, and a call or the def's signature may span lines.
func calledNames(text string) []string {
	code := strings.Join(codeLines(text), "\n")
	m := podParamRe.FindStringSubmatch(code)
	if m == nil {
		return nil
	}
	callRe := regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*` + regexp.QuoteMeta(m[1]) + `\s*[,)]`)
	var names []string
	seen := map[string]bool{}
	for _, c := range callRe.FindAllStringSubmatch(code[signatureEnd(code):], -1) {
		if !seen[c[1]] {
			seen[c[1]] = true
			names = append(names, c[1])
		}
	}
	return names
}

// signatureEnd is the index just after the def's signature in code: its parentheses closed (it may span lines), then
// the rest of that line (the return annotation and the colon).
func signatureEnd(code string) int {
	depth, seen := 0, false
	for i := 0; i < len(code); i++ {
		switch code[i] {
		case '(', '[', '{':
			depth++
			seen = true
		case ')', ']', '}':
			depth--
		case '\n':
			if seen && depth <= 0 {
				return i + 1
			}
		}
	}
	return len(code)
}

// Code is a program's text with comments and the inside of strings blanked (offsets kept: the result is as long as the text): what a
// check for a construct, such as a feature gate, should look at, so that a comment or a string that mentions it
// does not count.
func Code(text string) string {
	orig := strings.Split(text, "\n")
	lines := codeLines(text)
	for i, l := range lines {
		if pad := len(orig[i]) - len(l); pad > 0 {
			lines[i] = l + strings.Repeat(" ", pad) // a cut-off comment is blanked, not removed: offsets stay the text's
		}
	}
	return strings.Join(lines, "\n")
}

// codeLines returns the lines of a program's text with comments and the inside of strings blanked, so a call written in
// either (a docstring that mentions print("x") or helper(bp)) is not taken for a call. Triple-quoted strings (both
// ”' and """) run over lines; single-quoted ones end with their line. Line count and columns are kept.
func codeLines(text string) []string {
	lines := strings.Split(text, "\n")
	out := make([]string, len(lines))
	tri := "" // the delimiter of the triple-quoted string we are inside, across lines
	for n, l := range lines {
		b := []byte(l)
		var q byte
		for i := 0; i < len(l); i++ {
			c := l[i]
			switch {
			case tri != "":
				if strings.HasPrefix(l[i:], tri) {
					i += 2
					tri = ""
				} else {
					if c == '\\' && i+1 < len(l) {
						b[i], b[i+1] = ' ', ' '
						i++
					} else {
						b[i] = ' '
					}
				}
			case q != 0:
				if c == '\\' && i+1 < len(l) {
					b[i], b[i+1] = ' ', ' '
					i++
				} else if c == q {
					q = 0
				} else {
					b[i] = ' '
				}
			case strings.HasPrefix(l[i:], `"""`) || strings.HasPrefix(l[i:], "'''"):
				tri = l[i : i+3]
				i += 2
			case c == '"' || c == '\'':
				q = c
			case c == '#':
				b = b[:i]
				i = len(l)
			}
		}
		out[n] = string(b)
	}
	return out
}

// collectHelpers finds the defs the sequence calls, and the ones they call, in file order. It refuses what the pod
// would (recursion, too many functions, calls too deep) and helpers that cannot share one source with the sequence.
func collectHelpers(lines []string, seqDef *def) ([]*def, error) {
	found := map[string]*def{}
	calls := map[string][]string{}
	var visit func(d *def, stack []string) error
	visit = func(d *def, stack []string) error {
		var called []string
		for _, name := range calledNames(d.text(lines)) {
			if name == d.name || contains(stack, name) {
				loop := append(append(sliceFrom(stack, name), d.name), name)
				return fmt.Errorf("%s calls itself (%s): recursion is not supported in sequences; repeat with a for or while loop", name, strings.Join(loop, " -> "))
			}
			h, err := findDef(lines, name, seqDef.scope)
			if err != nil && strings.Contains(err.Error(), "is defined twice") {
				return err
			}
			if err != nil || !visibleFrom(h, seqDef) {
				continue // a word of the language (the pod checks it), a def in another block or a method, or not in this file
			}
			if h.start > seqDef.start {
				return fmt.Errorf("%s is defined below %s: the pod takes the sequence as the last function, so define %s above %s in the file", name, seqDef.name, name, seqDef.name)
			}
			called = append(called, name)
			if found[name] != nil {
				continue
			}
			found[name] = h
			if err := visit(h, append(stack, d.name)); err != nil {
				return err
			}
		}
		calls[d.name] = called
		return nil
	}
	if err := visit(seqDef, nil); err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	if len(found)+1 > MaxFunctions {
		return nil, fmt.Errorf("%s reaches %d other functions: a source holds at most %d functions in all (the pod's limit); merge some of them", seqDef.name, len(found), MaxFunctions)
	}
	if d := callDepth(seqDef.name, calls); d > MaxCallDepth {
		return nil, fmt.Errorf("the calls under %s go %d deep: the pod takes at most %d levels of calls; write one of the functions where it is called", seqDef.name, d, MaxCallDepth)
	}
	out := make([]*def, 0, len(found))
	for _, h := range found {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start < out[j].start })
	for i := 1; i < len(out); i++ {
		if out[i].start <= out[i-1].last {
			return nil, fmt.Errorf("%s overlaps %s in the file", out[i].name, out[i-1].name)
		}
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sliceFrom(list []string, s string) []string {
	for i, x := range list {
		if x == s {
			return append([]string(nil), list[i:]...)
		}
	}
	return nil
}

func callDepth(name string, calls map[string][]string) int {
	deepest := 0
	for _, c := range calls[name] {
		if d := 1 + callDepth(c, calls); d > deepest {
			deepest = d
		}
	}
	return deepest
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
	cont   bool   // the last line ended with a backslash outside any string: the next line continues the statement
}

func (s *scanState) open() bool { return s.depth > 0 || s.triple != "" || s.cont }

// scan reads one line. Single-line strings and comments are skipped.
func (s *scanState) scan(line string) {
	var q byte
	end := len(line)
	defer func() {
		s.cont = q == 0 && s.triple == "" && strings.HasSuffix(strings.TrimRight(line[:end], " \t"), `\`)
	}()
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
			end = i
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
	for _, l := range codeLines(strings.Join(lines, "\n")) {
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

var printRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])(?:print|log)\s*\(`)

// UsesPrint reports a print(...) or log(...) call in a program's text (it needs the pod's sequence_print feature),
// with the line of the first one; 0 when there is none.
func UsesPrint(text string) int {
	for i, l := range codeLines(text) {
		if printRe.MatchString(l) {
			return i + 1
		}
	}
	return 0
}
