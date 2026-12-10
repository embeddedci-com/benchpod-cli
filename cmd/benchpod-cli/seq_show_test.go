package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateSeqGolden = flag.Bool("update-seq-golden", false, "rewrite the seq show golden files")

// The fixtures are runs saved by the Python SDK (embeddedci-python tests/data/seq/make_fixtures.py).
var seqShowFixtures = []string{"charge-failed", "pulse-passed"}

func seqShowOut(t *testing.T, path string, jsonOut bool) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runSeqShow(path, jsonOut, &buf); err != nil {
		t.Fatalf("seq show %s: %v", path, err)
	}
	return buf.String()
}

func TestSeqShowGolden(t *testing.T) {
	for _, name := range seqShowFixtures {
		t.Run(name, func(t *testing.T) {
			got := seqShowOut(t, filepath.Join("testdata", "seq", name+".seq.json.gz"), false)
			golden := filepath.Join("testdata", "seq", name+".golden")
			if *updateSeqGolden {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("output differs from %s (rerun with -update-seq-golden to accept)\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
			}
		})
	}
}

func TestSeqShowJSONIsTheSavedDocument(t *testing.T) {
	path := filepath.Join("testdata", "seq", "charge-failed.seq.json.gz")
	out := seqShowOut(t, path, true)
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if doc["format"] != "embeddedci-sequence-run" || doc["verdict"] != "failed" {
		t.Errorf("format %v verdict %v", doc["format"], doc["verdict"])
	}
	if steps, _ := doc["steps"].([]any); len(steps) != 7 {
		t.Errorf("steps: %d, want 7", len(steps))
	}
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Errorf("want one line of JSON, got %d newlines", strings.Count(out, "\n"))
	}
}

func TestSeqShowReadsPlainJSON(t *testing.T) {
	gz, err := os.Open(filepath.Join("testdata", "seq", "pulse-passed.seq.json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(gz)
	if err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	if _, err := plain.ReadFrom(zr); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "run.json")
	if err := os.WriteFile(path, plain.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	want := seqShowOut(t, filepath.Join("testdata", "seq", "pulse-passed.seq.json.gz"), false)
	got := seqShowOut(t, path, false)
	if got != want {
		t.Errorf("plain JSON prints differently:\n%s\nvs\n%s", got, want)
	}
}

func TestSeqShowRefusesWhatIsNotARun(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"text.txt":   "hello",
		"other.json": `{"format":"something-else"}`,
		"newer.json": `{"format":"embeddedci-sequence-run","version":99}`,
	}
	for name, body := range cases {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err := runSeqShow(p, false, &buf)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err %v, want one naming the file", name, err)
		}
	}
	if err := runSeqShow(filepath.Join(dir, "missing.seq.json.gz"), false, &bytes.Buffer{}); err == nil {
		t.Error("missing file: want an error")
	}
}
