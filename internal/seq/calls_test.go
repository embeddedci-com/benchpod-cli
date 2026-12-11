package seq

import (
	"strings"
	"testing"
)

const callsFile = `from embeddedci import on_pod

def pulse(bp, pin, width=10 * us):
    bp.gpio(pin).high()
    sleep(width)
    bp.gpio(pin).low()

# a comment between the helpers
def settle(bp, src="ext"):
    v = bp.adc_read(src)
    return v * 2

def unused(bp):
    bp.gpio("X").low()

@on_pod
def boot(bp, n=3):
    try:
        for i in range(n):
            pulse(bp, "STROBE", width=(i + 1) * us)  # pulse(bp, "NOT_A_CALL")
        v = settle(bp)
        check(v > settle(bp, "x"), "rail low")
        check(bp.adc_read("ext") > 1, "plain")
        return settle(bp, "cal1")
    finally:
        pulse(bp, "RESET")
`

// every non-blank line of the program is on its own file line (plus the offset)
func assertFileLines(t *testing.T, file string, s *Source) {
	t.Helper()
	fileLines := strings.Split(file, "\n")
	for i, l := range strings.Split(strings.TrimSuffix(s.Text, "\n"), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if got := fileLines[s.LineOffset+i]; got != l {
			t.Errorf("program line %d %q is file line %d %q", i+1, l, s.LineOffset+i+1, got)
		}
	}
}

func TestExtractSendsTheCalledFunctionsBeforeTheSequence(t *testing.T) {
	s, err := Extract(callsFile, "boot")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Helpers, ",") != "pulse,settle" || s.Name != "boot" {
		t.Fatalf("helpers %v name %q", s.Helpers, s.Name)
	}
	if strings.Contains(s.Text, "def unused") || strings.Contains(s.Text, "@on_pod") {
		t.Errorf("the text has what it should not:\n%s", s.Text)
	}
	i1, i2, i3 := strings.Index(s.Text, "def pulse("), strings.Index(s.Text, "def settle("), strings.Index(s.Text, "def boot(")
	if !(0 <= i1 && i1 < i2 && i2 < i3) {
		t.Fatalf("order: %d %d %d", i1, i2, i3)
	}
	// pulse is on file line 3: the pod's line 1 is that line
	if s.LineOffset != 2 {
		t.Fatalf("offset %d", s.LineOffset)
	}
	assertFileLines(t, callsFile, s)
}

func TestExtractWithoutCallsIsUnchanged(t *testing.T) {
	s, err := Extract(callsFile, "unused")
	if err != nil || len(s.Helpers) != 0 || s.Text != "def unused(bp):\n    bp.gpio(\"X\").low()\n" || s.LineOffset != 12 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestExtractFollowsCallsOfCalls(t *testing.T) {
	file := "def a(bp):\n    bp.gpio(1).high()\n\ndef b(bp):\n    a(bp)\n\ndef c(bp):\n    v = b(bp)\n\ndef top(bp):\n    return c(bp)\n"
	s, err := Extract(file, "top")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Helpers, ",") != "a,b,c" || s.LineOffset != 0 {
		t.Fatalf("%v %d", s.Helpers, s.LineOffset)
	}
	assertFileLines(t, file, s)
}

func TestExtractRefusals(t *testing.T) {
	h := "def h(bp):\n    bp.gpio(1).high()\n\n"
	deep := "def a(bp):\n    bp.gpio(1).high()\ndef b(bp):\n    a(bp)\ndef c(bp):\n    b(bp)\ndef d(bp):\n    c(bp)\n"
	var many strings.Builder
	var calls strings.Builder
	for i := 0; i < 8; i++ {
		many.WriteString("def h" + string(rune('a'+i)) + "(bp):\n    bp.gpio(1).high()\n")
		calls.WriteString("    h" + string(rune('a'+i)) + "(bp)\n")
	}
	for _, tc := range []struct{ name, file, fn, want string }{
		{"recursion", "def a(bp):\n    b(bp)\ndef b(bp):\n    a(bp)\ndef top(bp):\n    a(bp)\n", "top", "calls itself (a -> b -> a)"},
		{"self", "def top(bp):\n    top(bp)\n", "top", "top calls itself"},
		{"below", "def top(bp):\n    h(bp)\n\n" + h, "top", "h is defined below top"},
		{"deep", deep + "def top(bp):\n    d(bp)\n", "top", "go 4 deep"},
		{"many", many.String() + "def top(bp):\n" + calls.String(), "top", "at most 8 functions"},
	} {
		_, err := Extract(tc.file, tc.fn)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestExtractIgnoresWhatIsNotACall(t *testing.T) {
	// check(bp.x ...) is not a call with the pod first; self.pulse(bp) is a method; a name that is no def is the pod's
	file := "def pulse(bp):\n    bp.gpio(1).high()\n\nclass R:\n    def pulse(self, bp):\n        pass\n\n" +
		"def top(bp):\n    check(bp.adc_read('ext') > 1, 'x')\n    other(bp, 1)\n    # pulse(bp)\n    s = \"pulse(bp)\"\n"
	s, err := Extract(file, "top")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Helpers) != 0 {
		t.Errorf("a comment, a string, a method and check(bp.x) are not calls: %v", s.Helpers)
	}
}

func TestSplitTargetFileAloneAndDefaultFunction(t *testing.T) {
	file, fn, err := SplitTarget("rig.py")
	if err != nil || file != "rig.py" || fn != "" {
		t.Fatalf("%q %q %v", file, fn, err)
	}
	if file, fn, err = SplitTarget("rig.py::pulse"); err != nil || file != "rig.py" || fn != "pulse" {
		t.Fatalf("%q %q %v", file, fn, err)
	}
	for _, bad := range []string{"", "rig.py::", "::f", "rig.py::1x"} {
		if _, _, err := SplitTarget(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	got, err := DefaultFunction(callsFile)
	if err != nil || got != "boot" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := DefaultFunction("def a(bp):\n    pass\n"); err == nil || !strings.Contains(err.Error(), "no @on_pod function") {
		t.Errorf("none: %v", err)
	}
	two := "@on_pod\ndef a(bp):\n    pass\n\n@benchpod.on_pod(timeout=3)\ndef b(bp):\n    pass\n"
	if _, err := DefaultFunction(two); err == nil || !strings.Contains(err.Error(), "2 @on_pod functions (a, b)") {
		t.Errorf("two: %v", err)
	}
	// a decorator with arguments over several lines
	multi := "@on_pod(\n    faults={'a': 1},\n)\ndef only(bp):\n    pass\n"
	if got, err := DefaultFunction(multi); err != nil || got != "only" {
		t.Errorf("multi-line decorator: %q %v", got, err)
	}
}

func TestCompileRequestsCarryTheHelpersAndTheFirstLine(t *testing.T) {
	s, err := Extract(callsFile, "boot")
	if err != nil {
		t.Fatal(err)
	}
	reqs, err := CompileRequests(s, false)
	if err != nil || len(reqs) == 0 {
		t.Fatal(err)
	}
	for _, r := range reqs {
		if r["line_offset"] != 2 {
			t.Fatalf("line_offset %v", r["line_offset"])
		}
	}
}

func TestUsesPrint(t *testing.T) {
	for text, want := range map[string]int{
		"def s(bp):\n    pass\n":                                      0,
		"def s(bp):\n    print(\"x\", 1)\n":                           2,
		"def s(bp):\n    bp.gpio(1).high()\n    log('a')\n":           3,
		"def s(bp):\n    # print(1)\n    s = \"print(1)\"\n":          0,
		"def s(bp):\n    blog(1)\n    self.print(1)\n    pprint(1)\n": 0,
	} {
		if got := UsesPrint(text); got != want {
			t.Errorf("%q: %d want %d", text, got, want)
		}
	}
}

func TestDocstringsAreNotCode(t *testing.T) {
	docs := []string{
		"def helper(bp):\n    bp.gpio(1).low()\n\ndef top(bp):\n    \"\"\"Calls helper(bp) and print(\"x\")\n    on two lines: helper(bp)\n    \"\"\"\n    bp.gpio(2).high()\n",
		"def top(bp):\n    '''print(\"x\")\n    log(bp)\n    '''\n    bp.gpio(2).high()\n",
	}
	for _, text := range docs {
		if n := UsesPrint(text); n != 0 {
			t.Errorf("print in a docstring counted as a print at line %d:\n%s", n, text)
		}
	}
	if got := calledNames(docs[0][strings.Index(docs[0], "def top"):]); len(got) != 0 {
		t.Errorf("a call in a docstring counted as a call: %v", got)
	}
	// code after the docstring still counts
	code := "def top(bp):\n    \"\"\"doc\"\"\"\n    print(\"x\")\n    helper(bp)\n"
	if UsesPrint(code) != 3 {
		t.Errorf("a print after a one-line docstring is missed")
	}
	if got := calledNames(code); len(got) != 1 || got[0] != "helper" {
		t.Errorf("calledNames after a docstring: %v", got)
	}
}

func TestMultilineSignaturesAndCalls(t *testing.T) {
	src := "def pulse(bp):\n    bp.gpio(1).high()\n\ndef top(\n    bp,\n    n=3,\n):\n    pulse(\n        bp,\n    )\n"
	got, err := Extract(src, "top")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Helpers) != 1 || got.Helpers[0] != "pulse" {
		t.Errorf("helpers %v, want [pulse]", got.Helpers)
	}
}

func TestATopLevelDefIsPreferredOverAMethod(t *testing.T) {
	src := "class A:\n    def pulse(self, bp):\n        bp.gpio(2).high()\n\ndef pulse(bp):\n    bp.gpio(1).high()\n\ndef top(bp):\n    pulse(bp)\n"
	got, err := Extract(src, "top")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "bp.gpio(1).high()") || strings.Contains(got.Text, "self") {
		t.Errorf("the method hid the top-level def:\n%s", got.Text)
	}
	if got.LineOffset != 4 {
		t.Errorf("line offset %d, want 4 (the top-level pulse)", got.LineOffset)
	}
}

func TestOnPodExamplesInDocstringsAreNotFunctions(t *testing.T) {
	src := "\"\"\"Example:\n\n    @on_pod\n    def demo(bp):\n        pass\n\"\"\"\nfrom x import on_pod\n\n@on_pod\ndef real(bp):\n    pass\n"
	names := OnPodFunctions(src)
	if len(names) != 1 || names[0] != "real" {
		t.Errorf("OnPodFunctions = %v, want [real]", names)
	}
	if _, err := Extract(src, "demo"); err == nil {
		t.Errorf("a def inside a docstring was found")
	}
}

func TestAHelperDefinedTwiceIsRefused(t *testing.T) {
	src := "def pulse(bp):\n    bp.gpio(1).high()\n\ndef pulse(bp):\n    bp.gpio(2).high()\n\ndef top(bp):\n    pulse(bp)\n"
	_, err := Extract(src, "top")
	if err == nil || !strings.Contains(err.Error(), "the function `pulse` is defined twice") || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("want the pod's refusal naming line 4, got %v", err)
	}
	// a method of the same name at another indentation is not a duplicate
	if _, err := Extract("class A:\n    def pulse(self, bp):\n        pass\n\ndef pulse(bp):\n    bp.gpio(1).high()\n\ndef top(bp):\n    pulse(bp)\n", "top"); err != nil {
		t.Fatal(err)
	}
}
