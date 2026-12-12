package seq

import (
	"strings"
	"testing"
)

const sample = `import time

@on_pod
def first(bp):
    bp.power_on("3v3")

class Rig:
    @on_pod(pod="x")
    def pulse(self, bp, width=1 * ms):
        with setup():
            bp.power_on("3v3")

        try:
            bp.gpio("BOOT0").high()
            sleep(width)
        finally:
            bp.power_off("3v3")

    def other(self):
        pass

def long_sig(
    bp,
    n=3,
):
    sleep(n * ms)
`

func TestExtractNestedWithDecorator(t *testing.T) {
	s, err := Extract(sample, "pulse")
	if err != nil {
		t.Fatal(err)
	}
	want := "def pulse(self, bp, width=1 * ms):\n    with setup():\n        bp.power_on(\"3v3\")\n\n    try:\n        bp.gpio(\"BOOT0\").high()\n        sleep(width)\n    finally:\n        bp.power_off(\"3v3\")\n"
	if s.Text != want {
		t.Fatalf("text:\n%q\nwant\n%q", s.Text, want)
	}
	// the def is on line 9 of the file, so the pod's line 1 is file line 9
	if s.LineOffset != 8 {
		t.Fatalf("offset %d", s.LineOffset)
	}
	if got := strings.Split(sample, "\n")[s.LineOffset]; !strings.Contains(got, "def pulse") {
		t.Fatalf("line at offset: %q", got)
	}
}

func TestExtractFirstAndMultilineSignature(t *testing.T) {
	s, err := Extract(sample, "first")
	if err != nil || s.Text != "def first(bp):\n    bp.power_on(\"3v3\")\n" || s.LineOffset != 3 {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = Extract(sample, "long_sig")
	if err != nil {
		t.Fatal(err)
	}
	if s.Text != "def long_sig(\n    bp,\n    n=3,\n):\n    sleep(n * ms)\n" || s.LineOffset != 21 {
		t.Fatalf("%+v", s)
	}
}

func TestExtractErrors(t *testing.T) {
	_, err := Extract(sample, "missing")
	if err == nil || !strings.Contains(err.Error(), "first, long_sig, other, pulse") {
		t.Fatalf("%v", err)
	}
	if _, err := Extract("x = 1\n", "f"); err == nil {
		t.Fatal("no defs")
	}
	big := "def f(bp):\n    x = \"" + strings.Repeat("a", MaxSourceBytes) + "\"\n"
	if _, err := Extract(big, "f"); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("%v", err)
	}
	// CRLF files
	s, err := Extract("def f(bp):\r\n    pass\r\n", "f")
	if err != nil || s.Text != "def f(bp):\n    pass\n" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestSplitTarget(t *testing.T) {
	f, fn, err := SplitTarget("dir/a.py::boot")
	if err != nil || f != "dir/a.py" || fn != "boot" {
		t.Fatal(f, fn, err)
	}
	for _, bad := range []string{"", "a.py::", "::f", "a.py::f g"} {
		if _, _, err := SplitTarget(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseArgs(t *testing.T) {
	got, err := ParseArgs([]string{"n=3", "on=true", "name=\"x y\"", "plain=hello", "w=1ms", "d=250us", "t=2s", "f=1.5", "l=[1,2]"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"n": 3.0, "on": true, "name": "x y", "plain": "hello", "w": 0.001, "d": 0.00025, "t": 2.0, "f": 1.5}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	if l, ok := got["l"].([]any); !ok || len(l) != 2 {
		t.Errorf("l = %#v", got["l"])
	}
	for _, bad := range []string{"novalue", "1x=2", "a=1", "=3"} {
		_, err := ParseArgs([]string{bad, "a=2"})
		if bad == "a=1" {
			if err == nil {
				t.Errorf("duplicate accepted")
			}
			continue
		}
		if err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

const columnZero = `@on_pod
def blink(bp, n=2):
    bp.gpio("LED").high()
# TODO: tune this delay
    sleep(1 * ms)
    x = (1 +
2)
    bp.note("""first
second at column 0
""")
    bp.gpio("LED").low()
# trailing comment before the next def

def after(bp):
    pass
`

// A comment, a continuation line or a docstring line in column 0 must not end the function: the steps
// below it would be dropped and the run would still pass.
func TestExtractKeepsLinesBelowColumnZeroText(t *testing.T) {
	s, err := Extract(columnZero, "blink")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`bp.gpio("LED").low()`, "sleep(1 * ms)", "second at column 0", "2)"} {
		if !strings.Contains(s.Text, want) {
			t.Fatalf("%q is missing from:\n%s", want, s.Text)
		}
	}
	if strings.Contains(s.Text, "trailing comment") || strings.Contains(s.Text, "def after") {
		t.Fatalf("took too much:\n%s", s.Text)
	}
	// a column 0 comment becomes an empty line, so the pod's line numbers stay the file's
	got := strings.Split(s.Text, "\n")
	if got[2] != "" || !strings.HasPrefix(got[3], "    sleep") {
		t.Fatalf("lines: %q", got)
	}
}

// L23: a statement continued with a backslash whose next line starts in column 0 does not end the function.
func TestExtractKeepsABackslashContinuationAtColumnZero(t *testing.T) {
	src := "def f(bp):\n    x = 1 + \\\n2\n    bp.gpio(1).high()\n"
	s, err := Extract(src, "f")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.Text, "\n2\n") || !strings.Contains(s.Text, "bp.gpio(1).high()") {
		t.Fatalf("the function was cut at the continuation:\n%s", s.Text)
	}
	if strings.Contains(strings.ReplaceAll("    x = 1 \\\n", "\\", ""), "zzz") {
		t.Fatal("unreachable")
	}
}

// L23: the same method name in two classes is not a function defined twice.
func TestSameNameInTwoClassesIsNotDefinedTwice(t *testing.T) {
	src := `class A:
    @on_pod
    def go(self, bp):
        bp.gpio(1).high()

class B:
    def go(self, bp):
        bp.gpio(2).high()
`
	s, err := Extract(src, "go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.Text, "gpio(1)") {
		t.Errorf("the first def is the one named: %s", s.Text)
	}
}

func TestTheSameNameTwiceInOneClassIsStillRefused(t *testing.T) {
	src := "class A:\n    def go(self, bp):\n        pass\n\n    def go(self, bp):\n        pass\n"
	if _, err := Extract(src, "go"); err == nil || !strings.Contains(err.Error(), "defined twice") {
		t.Fatalf("err %v", err)
	}
}

func TestATopLevelHelperIsNotHiddenByAMethodOfTheSameName(t *testing.T) {
	lines := strings.Split(`def settle(bp):
    bp.gpio(1).high()

class Rig:
    def settle(self, bp):
        bp.gpio(9).high()

    def run(self, bp):
        settle(bp)
`, "\n")
	d, err := findDef(lines, "settle", "Rig")
	if err != nil || d.indent != "" {
		t.Fatalf("a bare call inside a method is the top-level function: %+v %v", d, err)
	}
	// a def inside a function sees its sibling, not the global of the same name
	nested := strings.Split("def helper(bp):\n    pass\n\ndef outer(bp):\n    def helper(bp):\n        pass\n    def inner(bp):\n        helper(bp)\n", "\n")
	d, err = findDef(nested, "helper", "outer()")
	if err != nil || d.indent != "    " {
		t.Fatalf("the sibling wins inside a function: %+v %v", d, err)
	}
}

func TestOnPodAboveAClassDoesNotMarkItsFirstMethod(t *testing.T) {
	src := "@on_pod\nclass Rig:\n    def first(self, bp):\n        pass\n\n@on_pod\ndef real(bp):\n    pass\n"
	got := OnPodFunctions(src)
	if len(got) != 1 || got[0] != "real" {
		t.Fatalf("%v", got)
	}
}

func TestAMethodsTopLevelHelperIsExtractedWithIt(t *testing.T) {
	src := `def settle(bp):
    bp.gpio(1).high()

class Rig:
    def settle(self, bp):
        bp.gpio(9).high()

    @on_pod
    def run(self, bp):
        settle(bp)
`
	s, err := Extract(src, "run")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.Text, "def settle(bp)") || !strings.Contains(s.Text, "gpio(1)") || strings.Contains(s.Text, "gpio(9)") {
		t.Fatalf("the top-level helper goes with the method:\n%s", s.Text)
	}
}

// L23: a bare call from a method does not reach a method of the same class (Python needs self.name there), so the
// method is not sent along as a helper when no top-level def has the name.
func TestASameClassMethodIsNotTakenAsAHelper(t *testing.T) {
	src := `class Rig:
    def settle(self, bp):
        bp.gpio(9).high()

    @on_pod
    def run(self, bp):
        settle(bp)
`
	s, err := Extract(src, "run")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s.Text, "def settle") || strings.Contains(s.Text, "gpio(9)") || len(s.Helpers) != 0 {
		t.Fatalf("the method went along as a helper (%v):\n%s", s.Helpers, s.Text)
	}
	// a def nested in the same function is still found
	nested := "def outer(bp):\n    def helper(bp):\n        bp.gpio(1).high()\n    def inner(bp):\n        helper(bp)\n"
	s, err = Extract(nested, "inner")
	if err != nil || len(s.Helpers) != 1 || s.Helpers[0] != "helper" {
		t.Fatalf("the sibling def is a helper: %+v %v", s, err)
	}
}

// A method of the sequence's class that shares a helper's name and comes first in the file does not hide the
// top-level helper: findDef never prefers a class scope (a bare name does not reach it), so the top-level def is found.
func TestATopLevelHelperBelowASameNamedMethodIsStillExtracted(t *testing.T) {
	src := `class Rig:
    def settle(self, bp):
        bp.gpio(9).high()

def settle(bp):
    bp.gpio(1).high()

class Bench:
    @on_pod
    def run(self, bp):
        settle(bp)
`
	s, err := Extract(src, "run")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Helpers) != 1 || !strings.Contains(s.Text, "gpio(1)") || strings.Contains(s.Text, "gpio(9)") {
		t.Fatalf("the top-level helper was dropped (%v):\n%s", s.Helpers, s.Text)
	}
	// the same with the method in the sequence's own class, before the top-level def
	src3 := "class Rig:\n    def settle(self, bp):\n        bp.gpio(9).high()\n\n    @on_pod\n    def run(self, bp):\n        settle(bp)\n\ndef settle(bp):\n    bp.gpio(1).high()\n"
	if _, err := Extract(src3, "run"); err == nil || !strings.Contains(err.Error(), "defined below") {
		t.Fatalf("a top-level helper below the sequence is refused as before: %v", err)
	}
}
