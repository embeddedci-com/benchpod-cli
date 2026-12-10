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
	assertRe  = regexp.MustCompile(`^(\s*)assert\s+(.+?)\s*$`)
)

// Translate gives the text the pod's compiler reads for src.
func Translate(src string) (string, error) {
	src = prepareRe.ReplaceAllString(src, "${1}setup${2}")
	var err error
	src, err = translateTasks(src)
	if err != nil {
		return src, err
	}
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		if m := assertRe.FindStringSubmatch(l); m != nil {
			t, err := translateAssert(m[1], m[2], i+1)
			if err != nil {
				return src, err
			}
			lines[i] = t
		}
	}
	return strings.Join(lines, "\n"), nil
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
	joinKwRe   = regexp.MustCompile(`\bjoin\s*=`)
	cancelKwRe = regexp.MustCompile(`\bcancel_at_end\s*=\s*(True|False)`)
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
		if m := joinKwRe.FindStringIndex(args); m != nil {
			l, c := lineOf(src, open+1+m[0])
			return src, &WordError{Line: l, Col: c, Message: "task() has no join= keyword: a task waits for the body's end by default",
				Fix: "write cancel_at_end=True to stop the task when the body ends"}
		}
		var repl string
		if m := cancelKwRe.FindStringSubmatchIndex(args); m != nil {
			val := "True"
			if args[m[2]:m[3]] == "True" {
				val = "False"
			}
			repl = args[:m[0]] + "join=" + val + args[m[1]:]
		} else if strings.Contains(args, "cancel_at_end") {
			l, c := lineOf(src, open+1+strings.Index(args, "cancel_at_end"))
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
	// a trailing comment is not part of the statement
	if i := strings.Index(rest, "  #"); i >= 0 {
		rest = strings.TrimSpace(rest[:i])
	}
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
