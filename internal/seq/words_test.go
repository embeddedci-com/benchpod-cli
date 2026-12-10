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
	if _, err := Translate("def f(bp):\n    with task(name=\"a\", join=True):\n        pass\n"); err == nil || !strings.Contains(err.Error(), "no join=") {
		t.Errorf("join= is refused with a fix, got %v", err)
	}
	if _, err := Translate("def f(bp):\n    assert x, y\n"); err == nil {
		t.Error("a non-string assert message is refused")
	}
}
