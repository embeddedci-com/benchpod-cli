package seq

import (
	"strings"
	"testing"
)

func TestTranslateWords(t *testing.T) {
	src := "def f(bp):\n    with prepare():\n        bp.power_on('3v3')\n    with task(name=\"hb\"):\n        sleep(1 * ms)\n" +
		"    with task(name=\"x\", cancel_at_end=True):\n        sleep(1 * ms)\n    assert bp.adc_read('ext') > 1.2\n    assert x == 1, \"x is one\"\n"
	got, err := Translate(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"with setup():", `with task(name="hb", join=True):`, `with task(name="x", join=False):`,
		`check( bp.adc_read('ext') > 1.2, "bp.adc_read('ext') > 1.2")`, `check( x == 1, "x is one")`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Error("a line moved")
	}
	// join= is the pod compiler's keyword: it goes through as written (the Python SDK does the same)
	if got, err := Translate("def f(bp):\n    with task(name=\"a\", join=False):\n        pass\n"); err != nil || !strings.Contains(got, `task(name="a", join=False)`) {
		t.Errorf("join= is passed on, got %v\n%s", err, got)
	}
	if _, err := Translate("def f(bp):\n    with task(name=\"a\", join=x):\n        pass\n"); err == nil || !strings.Contains(err.Error(), "join= must be") {
		t.Errorf("a join= that is not True or False is refused, got %v", err)
	}
	if _, err := Translate("def f(bp):\n    assert x, y\n"); err == nil {
		t.Error("a non-string assert message is refused")
	}
}

// M9: an assert with a trailing comment, a # or doubled spaces in its message, or over several lines.
func TestTranslateAssertCommentsStringsAndContinuations(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"def f(bp):\n    assert v > 1 # must be high\n", `check( v > 1, "v > 1")`},
		{"def f(bp):\n    assert v > 1  # must be high\n", `check( v > 1, "v > 1")`},
		{"def f(bp):\n    assert v > 1, \"issue  #12\"\n", `check( v > 1, "issue  #12")`},
		{"def f(bp):\n    assert v > 1, \"a # b\"  # why\n", `check( v > 1, "a # b")`},
		{"def f(bp):\n    assert v == '#', 'hash'\n", `check( v == '#', 'hash')`},
	} {
		got, err := Translate(c.src)
		if err != nil || !strings.Contains(got, c.want) || strings.Contains(got, "# must") || strings.Contains(got, "# why") {
			t.Errorf("%q: got %q, %v; want %q", c.src, got, err, c.want)
		}
		if strings.Count(got, "\n") != strings.Count(c.src, "\n") {
			t.Errorf("%q: a line moved", c.src)
		}
	}
	src := "def f(bp):\n    assert (a and\n            b), \"both\"  # note\n    x = 1\n"
	got, err := Translate(src)
	if err != nil || !strings.Contains(got, "check( (a and\n            b), \"both\")") || strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Errorf("a multi-line assert: %q, %v", got, err)
	}
	// backslash continuation, a docstring that mentions assert, and an assert-like name
	src = "def f(bp):\n    \"\"\"\n    assert nothing\n    \"\"\"\n    assert a and \\\n        b\n    assert_ok(x)\n"
	got, err = Translate(src)
	if err != nil || !strings.Contains(got, "    assert nothing") || !strings.Contains(got, "check( a and \\\n        b, ") || !strings.Contains(got, "assert_ok(x)") {
		t.Errorf("docstring and continuation: %q, %v", got, err)
	}
	if strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Error("a line moved")
	}
}

func TestTranslateTaskKeywordsInsideStrings(t *testing.T) {
	src := "def f(bp):\n    with task(name=\"join=x\"):\n        sleep(1 * ms)\n    with task(name=\"cancel_at_end\"):\n        sleep(1 * ms)\n"
	got, err := Translate(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`with task(name="join=x", join=True):`, `with task(name="cancel_at_end", join=True):`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestArgHintSuggestsTheClosestArgument(t *testing.T) {
	msg := "bp.gpio.pulse has no argument `widht_us`"
	if got := ArgHint(msg, "its arguments: pin, width, count"); got != "did you mean `width`? its arguments: pin, width, count" {
		t.Errorf("got %q", got)
	}
	// nothing close: the list alone
	if got := ArgHint("bp.gpio.pulse has no argument `w`", "its arguments: pin, width, count"); got != "its arguments: pin, width, count" {
		t.Errorf("got %q", got)
	}
	// the pod already suggested one
	if got := ArgHint("bp.gpio.pulse has no argument `wdth`", "did you mean `width`?"); got != "did you mean `width`?" {
		t.Errorf("got %q", got)
	}
	// difflib.SequenceMatcher(None, "widht_us", "width").ratio() == 0.6153...
	if r := similarity("widht_us", "width"); r < 0.615 || r > 0.616 {
		t.Errorf("similarity %v", r)
	}
}
