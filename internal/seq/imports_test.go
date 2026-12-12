package seq

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const rigFile = `from embeddedci import us

def pulse(bp, pin, width=10 * us):
    bp.gpio(pin).high()
    sleep(width)
    bp.gpio(pin).low()

def hold(bp):
    pulse(bp, "B")
`

const importingFile = `from embeddedci import on_pod
from rigs import pulse, hold

def local(bp):
    bp.gpio("L").high()

@on_pod
def boot(bp):
    local(bp)
    pulse(bp, "A")
    hold(bp)
`

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestHelpersImportedFromAnotherFileGoFirstWithALineMap(t *testing.T) {
	dir := writeFiles(t, map[string]string{"rigs.py": rigFile, "seq.py": importingFile})
	main := filepath.Join(dir, "seq.py")
	s, err := ExtractFile(main, importingFile, "boot")
	if err != nil {
		t.Fatal(err)
	}
	if s.LineOffset != 0 || s.Map == nil {
		t.Fatalf("offset %d map %v", s.LineOffset, s.Map)
	}
	if got := strings.Join(s.Helpers, ","); got != "pulse,hold,local" {
		t.Fatalf("helpers %q", got)
	}
	lines := strings.Split(s.Text, "\n")
	rigs := filepath.Join(dir, "rigs.py")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		f, n, ok := s.Where(i + 1)
		if !ok {
			t.Fatalf("line %d is not mapped", i+1)
		}
		src := strings.Split(rigFile, "\n")
		if f != rigs {
			src = strings.Split(importingFile, "\n")
		}
		if got := src[n-1]; got != l {
			t.Errorf("text line %d %q maps to %s:%d %q", i+1, l, f, n, got)
		}
	}
	// pulse is rigs.py line 3
	idx := indexOfLine(lines, "def pulse(bp, pin, width=10 * us):")
	if f, n, _ := s.Where(idx + 1); f != rigs || n != 3 {
		t.Errorf("pulse maps to %s:%d", f, n)
	}
	idx = indexOfLine(lines, "def boot(bp):")
	if f, n, _ := s.Where(idx + 1); f != main || n != 8 {
		t.Errorf("boot maps to %s:%d", f, n)
	}
}

func indexOfLine(lines []string, want string) int {
	for i, l := range lines {
		if l == want {
			return i
		}
	}
	return -1
}

func TestRelabelNamesTheFileOfALineInAPodMessage(t *testing.T) {
	dir := writeFiles(t, map[string]string{"rigs.py": rigFile, "seq.py": importingFile})
	main := filepath.Join(dir, "seq.py")
	s, err := ExtractFile(main, importingFile, "boot")
	if err != nil {
		t.Fatal(err)
	}
	idx := indexOfLine(strings.Split(s.Text, "\n"), "def pulse(bp, pin, width=10 * us):")
	msg := s.Relabel("Step 0 (line " + strconv.Itoa(idx+2) + ") is too close")
	if !strings.Contains(msg, "rigs.py:4") || strings.Contains(msg, "(line") {
		t.Errorf("relabel: %q", msg)
	}
	var one *Source
	if got := one.Relabel("Step 0 (line 3)"); got != "Step 0 (line 3)" {
		t.Errorf("a nil source changed the text: %q", got)
	}
}

func itoa(n int) string {
	return strings.TrimSpace(strings.Repeat(" ", 0) + string(rune('0'+n/10)) + string(rune('0'+n%10)))
}

func TestASourceOfOneFileHasNoMapAndKeepsItsLines(t *testing.T) {
	dir := writeFiles(t, map[string]string{"seq.py": callsFile})
	s, err := ExtractFile(filepath.Join(dir, "seq.py"), callsFile, "boot")
	if err != nil {
		t.Fatal(err)
	}
	if s.Map != nil {
		t.Fatal("a one-file program has a map")
	}
	assertFileLines(t, callsFile, s)
}

func TestImportsAreNotFollowedWithoutAFile(t *testing.T) {
	s, err := Extract(importingFile, "boot")
	if err != nil {
		t.Fatal(err)
	}
	if s.Map != nil || strings.Contains(s.Text, "def pulse") {
		t.Errorf("an import was followed without a file:\n%s", s.Text)
	}
}

func TestALibraryImportIsNotAHelper(t *testing.T) {
	src := "from embeddedci import on_pod\nfrom math import floor\n\n@on_pod\ndef s(bp):\n    floor(bp)\n"
	dir := writeFiles(t, map[string]string{"s.py": src})
	got, err := ExtractFile(filepath.Join(dir, "s.py"), src, "s")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Helpers) != 0 || got.Map != nil {
		t.Errorf("helpers %v", got.Helpers)
	}
}

func TestImportedHelperRefusals(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		fn    string
		want  string
	}{
		{"alias", map[string]string{"rigs.py": rigFile,
			"s.py": "from rigs import pulse as p\n\ndef s(bp):\n    p(bp, 1)\n"}, "s", "import a helper under its own name"},
		{"recursion across files", map[string]string{"a.py": "from b import g\n\ndef f(bp):\n    g(bp)\n",
			"b.py": "from a import f\n\ndef g(bp):\n    f(bp)\n",
			"s.py": "from a import f\n\ndef s(bp):\n    f(bp)\n"}, "s", "calls itself"},
		{"two functions of one name", map[string]string{"a.py": "def f(bp):\n    bp.gpio(1).high()\n",
			"b.py": "def f(bp):\n    bp.gpio(2).high()\n\ndef g(bp):\n    f(bp)\n",
			"s.py": "from a import f\nfrom b import g\n\ndef s(bp):\n    f(bp)\n    g(bp)\n"}, "s", "two functions named f"},
		{"defined twice in the module", map[string]string{"a.py": "def f(bp):\n    bp.gpio(1).high()\n\ndef f(bp):\n    bp.gpio(1).low()\n",
			"s.py": "from a import f\n\ndef s(bp):\n    f(bp)\n"}, "s", "defined twice"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := writeFiles(t, c.files)
			main := filepath.Join(dir, "s.py")
			_, err := ExtractFile(main, c.files["s.py"], c.fn)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

func TestAWordErrorInAnImportedHelperNamesThatFile(t *testing.T) {
	rig := "def bad(bp):\n    x = 1\n    assert x, f'no {x}'\n"
	src := "from rigs import bad\n\ndef s(bp):\n    bad(bp)\n"
	dir := writeFiles(t, map[string]string{"rigs.py": rig, "s.py": src})
	_, err := ExtractFile(filepath.Join(dir, "s.py"), src, "s")
	we, ok := err.(*SourceWordError)
	if !ok {
		t.Fatalf("got %T %v", err, err)
	}
	if we.File != filepath.Join(dir, "rigs.py") || we.FileLine() != 3 {
		t.Errorf("file %s line %d", we.File, we.FileLine())
	}
}

func TestRelativeAndPackageImports(t *testing.T) {
	src := "from .helpers import f\nfrom pkg.more import g\n\ndef s(bp):\n    f(bp)\n    g(bp)\n"
	dir := writeFiles(t, map[string]string{
		"helpers.py":      "def f(bp):\n    bp.gpio(1).high()\n",
		"pkg/more.py":     "def g(bp):\n    bp.gpio(2).high()\n",
		"pkg/__init__.py": "",
		"s.py":            src})
	s, err := ExtractFile(filepath.Join(dir, "s.py"), src, "s")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Helpers, ",") != "f,g" && strings.Join(s.Helpers, ",") != "g,f" {
		t.Errorf("helpers %v", s.Helpers)
	}
}

func TestParenthesizedImportLists(t *testing.T) {
	got := parseImports(codeLines("from rigs import (\n    pulse,\n    hold as hold,\n)\nfrom x import *\n"))
	if got["pulse"].module != "rigs" || got["hold"].orig != "hold" || got["hold"].alias {
		t.Errorf("%v", got)
	}
}

func TestRenderNamesTheFileOfAMappedLine(t *testing.T) {
	r := &Result{Status: "failed", Steps: []Step{{Line: 2, Cmd: "gpio.high", Sec: "body"}, {Line: 9, Cmd: "gpio.low", Sec: "body"}},
		Faults: []Fault{{Cat: "step_error", Line: 2, Message: "it failed", Step: 0}},
		Checks: []Check{{Line: 9, Message: "m"}}}
	r.SetLineMap(func(line int) (string, int, bool) {
		if line == 2 {
			return "/nowhere/rigs.py", 5, true
		}
		return "", line, false
	})
	var b strings.Builder
	r.Render(&b, "rig.py", "pod", false)
	out := b.String()
	if !strings.Contains(out, "/nowhere/rigs.py:5: it failed") {
		t.Errorf("the fault line:\n%s", out)
	}
	if !strings.Contains(out, "check rig.py:9:") {
		t.Errorf("an unmapped line keeps the file:\n%s", out)
	}
	if !strings.Contains(out, "/nowhere/rigs.py:5") || !strings.Contains(out, "  9") {
		t.Errorf("the steps table:\n%s", out)
	}
}
