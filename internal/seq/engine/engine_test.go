package engine

import (
	"context"
	"testing"
)

func TestCompileOnTheEmbeddedEngine(t *testing.T) {
	ctx := context.Background()
	e, err := New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close(ctx)
	doc, err := e.Compile(ctx, "def f(bp, width=1 * ms):\n    bp.gpio(3).high()\n    sleep(width)\n    bp.gpio(3).low()\n", 4)
	if err != nil {
		t.Fatal(err)
	}
	if doc["ok"] != true || doc["steps"].(float64) < 2 {
		t.Fatalf("a good program compiles: %v", doc)
	}
	bad, err := e.Compile(ctx, "def f(bp):\n    time.sleep(1)\n", 10)
	if err != nil {
		t.Fatal(err)
	}
	if bad["ok"] != false || int(bad["line"].(float64)) != 12 {
		t.Fatalf("an error points at the file's line (offset 10 + 2): %v", bad)
	}
}
