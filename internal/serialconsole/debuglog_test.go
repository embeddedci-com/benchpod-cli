package serialconsole

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// The per-command console traffic only shows with BENCHPOD_DEBUG; problems always do.
func TestSerialDiagnosticsNeedBenchpodDebug(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)

	t.Setenv("BENCHPOD_DEBUG", "")
	serialLogf("probing %s", "/dev/x")
	serialWarnf("  %s: open failed", "/dev/y")
	if out := buf.String(); strings.Contains(out, "probing") || !strings.Contains(out, "open failed") {
		t.Fatalf("without BENCHPOD_DEBUG: %q", out)
	}
	buf.Reset()
	t.Setenv("BENCHPOD_DEBUG", "1")
	serialLogf("probing %s", "/dev/x")
	if !strings.Contains(buf.String(), "probing /dev/x") {
		t.Fatalf("with BENCHPOD_DEBUG: %q", buf.String())
	}
}
