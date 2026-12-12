package seq

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The pod's compiler reads `with setup():`, `task(join=)` and `check()`. The SDK's words are plainer:
// `with prepare():`, tasks that wait for the body's end by default (`cancel_at_end=True` stops one there) and
// `assert`. Translate rewrites the text before it is sent, without moving a line, so the pod's line numbers
// stay the file's. The Python SDK does the same (embeddedci.benchpod.sequences.names); this is the
// text-level version for the CLI, which reads statements that start on their own line.

// WordError is a sequence word used the wrong way: Line is 1-based within the text, Col too.
type WordError struct {
	Line, Col int
	Message   string
	Fix       string
}

func (e *WordError) Error() string { return e.Message }

var (
	prepareRe = regexp.MustCompile(`(?m)^(\s*with\s+)prepare(\s*\()`)
	taskRe    = regexp.MustCompile(`(?m)^(\s*with\s+task\s*)\(`)
)

// Translate gives the text the pod's compiler reads for src.
func Translate(src string) (string, error) {
	src = prepareRe.ReplaceAllString(src, "${1}setup${2}")
	var err error
	src, err = translateTasks(src)
	if err != nil {
		return src, err
	}
	return translateAsserts(src)
}

// assertStartRe finds an assert statement at the start of a line of code (comments and strings blanked).
var assertStartRe = regexp.MustCompile(`^(\s*)assert(\s*)`)

// bracketDelta is how much a line of code (strings and comments blanked) opens more brackets than it closes.
func bracketDelta(code string) int {
	d := 0
	for i := 0; i < len(code); i++ {
		switch code[i] {
		case '(', '[', '{':
			d++
		case ')', ']', '}':
			d--
		}
	}
	return d
}

// translateAsserts rewrites each assert statement as check(...), without moving a line. The statement is found
// on the code with strings and comments blanked (codeLines), so a comment after it, a # or a doubled space inside
// its message and an assert inside a docstring are all read right; a statement that spans lines (an open bracket, or
// a backslash at the end of a line) is one statement.
func translateAsserts(src string) (string, error) {
	lines := strings.Split(src, "\n")
	code := codeLines(src)
	var out []string
	for i := 0; i < len(lines); i++ {
		m := assertStartRe.FindStringSubmatchIndex(code[i])
		if m == nil || (m[5] == m[4] && !strings.HasPrefix(code[i][m[1]:], "(")) {
			out = append(out, lines[i])
			continue
		}
		last, depth := i, 0
		for {
			depth += bracketDelta(code[last])
			cont := strings.HasSuffix(strings.TrimRight(code[last], " \t"), `\`)
			if (depth > 0 || cont) && last+1 < len(lines) {
				last++
				continue
			}
			break
		}
		// the statement's text without its comments: each line cut where the blanked code ends
		cut := make([]string, 0, last-i+1)
		for k := i; k <= last; k++ {
			cut = append(cut, strings.TrimRight(lines[k][:len(code[k])], " \t"))
		}
		text := strings.Join(cut, "\n")
		t, err := translateAssert(code[i][m[2]:m[3]], text[m[1]:], i+1)
		if err != nil {
			return src, err
		}
		if extra := (last - i) - strings.Count(t, "\n"); extra > 0 {
			t += strings.Repeat("\n", extra) // the line count stays the file's
		}
		out = append(out, t)
		i = last
	}
	return strings.Join(out, "\n"), nil
}

// closing finds the parenthesis that closes the one opened at src[open] (strings skipped); -1 if none.
func closing(src string, open int) int {
	depth := 0
	var q byte
	for i := open; i < len(src); i++ {
		c := src[i]
		switch {
		case q != 0:
			if c == '\\' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

var (
	joinKwRe    = regexp.MustCompile(`\bjoin\s*=`)
	joinValueRe = regexp.MustCompile(`^\bjoin\s*=\s*(True|False)\b`)
	cancelKwRe  = regexp.MustCompile(`\bcancel_at_end\s*=\s*(True|False)`)
)

func lineOf(src string, off int) (line, col int) {
	line = 1 + strings.Count(src[:off], "\n")
	col = off - (strings.LastIndex(src[:off], "\n") + 1) + 1
	return
}

func translateTasks(src string) (string, error) {
	var out strings.Builder
	pos := 0
	for _, loc := range taskRe.FindAllStringSubmatchIndex(src, -1) {
		open := loc[1] - 1
		end := closing(src, open)
		if end < 0 {
			continue
		}
		args := src[open+1 : end]
		code := Code(args) // strings and comments blanked, same offsets: keywords are matched here, not in a string
		var repl string
		if m := joinKwRe.FindStringIndex(code); m != nil {
			// join= is the pod compiler's own keyword: pass it on as written
			if !joinValueRe.MatchString(args[m[0]:]) {
				l, c := lineOf(src, open+1+m[0])
				return src, &WordError{Line: l, Col: c, Message: "join= must be True or False"}
			}
			repl = args
		} else if m := cancelKwRe.FindStringSubmatchIndex(code); m != nil {
			val := "True"
			if args[m[2]:m[3]] == "True" {
				val = "False"
			}
			repl = args[:m[0]] + "join=" + val + args[m[1]:]
		} else if strings.Contains(code, "cancel_at_end") {
			l, c := lineOf(src, open+1+strings.Index(code, "cancel_at_end"))
			return src, &WordError{Line: l, Col: c, Message: "cancel_at_end= must be True or False"}
		} else if strings.TrimSpace(args) == "" {
			repl = args + "join=True"
		} else {
			repl = args + ", join=True"
		}
		out.WriteString(src[pos : open+1])
		out.WriteString(repl)
		pos = end
	}
	out.WriteString(src[pos:])
	return out.String(), nil
}

// topComma is the index of the first comma outside brackets and strings, or -1.
func topComma(s string) int {
	depth := 0
	var q byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			if c == '\\' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == ',' && depth == 0:
			return i
		}
	}
	return -1
}

func translateAssert(indent, rest string, line int) (string, error) {
	if i := topComma(rest); i >= 0 {
		msg := strings.TrimSpace(rest[i+1:])
		if len(msg) < 2 || (msg[0] != '"' && msg[0] != '\'') {
			return "", &WordError{Line: line, Col: len(indent) + 1,
				Message: "the message of an assert in a sequence must be a plain string",
				Fix:     `write assert cond, "what went wrong"`}
		}
		return fmt.Sprintf("%scheck( %s, %s)", indent, strings.TrimSpace(rest[:i]), msg), nil
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(strings.Join(strings.Fields(rest), " "))
	return fmt.Sprintf("%scheck( %s, %s)", indent, rest, strings.TrimSpace(buf.String())), nil
}

// PodWords words a message of the pod in the SDK's terms: `with setup()` is `with prepare()`.
func PodWords(text string) string {
	r := strings.NewReplacer("`with setup():`", "`with prepare():`", "with setup()", "with prepare()", "setup()", "prepare()")
	return r.Replace(text)
}

var (
	badArgRe  = regexp.MustCompile("has no argument `(\\w+)`")
	argListRe = regexp.MustCompile(`^its arguments: ([\w, ]+)$`)
)

// ArgHint adds "did you mean `width`?" to the fix of a misspelled argument when the pod's compiler only
// listed the command's arguments: it suggests a name only within a few edits, where the SDK takes the
// closest name by difflib's ratio (0.6 or more). The same rule here, so both say the same.
func ArgHint(message, fix string) string {
	m := badArgRe.FindStringSubmatch(message)
	l := argListRe.FindStringSubmatch(strings.TrimSpace(fix))
	if m == nil || l == nil {
		return fix
	}
	best, score := "", 0.6
	for _, a := range strings.Split(l[1], ",") {
		a = strings.TrimSpace(a)
		if r := similarity(m[1], a); a != "" && a != m[1] && r >= score {
			best, score = a, r
		}
	}
	if best == "" {
		return fix
	}
	return "did you mean `" + best + "`? " + fix
}

// similarity is difflib.SequenceMatcher(None, a, b).ratio(): 2 * matches / (len(a) + len(b)), the matches
// found as the longest common block, then the same on each side of it.
func similarity(a, b string) float64 {
	if len(a)+len(b) == 0 {
		return 1
	}
	return 2 * float64(matching(a, b)) / float64(len(a)+len(b))
}

func matching(a, b string) int {
	ai, bj, k := 0, 0, 0
	for i := range a {
		for j := range b {
			n := 0
			for i+n < len(a) && j+n < len(b) && a[i+n] == b[j+n] {
				n++
			}
			if n > k {
				ai, bj, k = i, j, n
			}
		}
	}
	if k == 0 {
		return 0
	}
	return k + matching(a[:ai], b[:bj]) + matching(a[ai+k:], b[bj+k:])
}
