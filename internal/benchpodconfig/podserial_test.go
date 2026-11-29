package benchpodconfig

import (
	"path/filepath"
	"testing"
)

func TestPodSerialCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	if got := PodSerial(path, "30a9f1"); got != "" {
		t.Fatalf("empty cache returned %q", got)
	}
	if changed, err := SetPodSerial(path, "benchpod-ignored", ""); changed || err != nil {
		t.Fatalf("empty serial: changed=%v err=%v", changed, err)
	}
	if changed, err := SetPodSerial(path, "30A9F1", "345f38913233"); !changed || err != nil {
		t.Fatalf("first write: changed=%v err=%v", changed, err)
	}
	if changed, _ := SetPodSerial(path, "30a9f1", "345F38913233"); changed {
		t.Fatal("same value rewrote the file")
	}
	if _, err := SetPodSerial(path, "c2f662", "348638903233"); err != nil {
		t.Fatal(err)
	}
	if got := PodSerial(path, "30a9f1"); got != "345F38913233" {
		t.Fatalf("30a9f1 = %q", got)
	}
	if got := PodSerial(path, "c2f662"); got != "348638903233" {
		t.Fatalf("c2f662 = %q", got)
	}
	// The rest of the config is kept.
	cfg, _ := Load(path)
	cfg.Connection = "usb"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if got := PodSerial(path, "c2f662"); got != "348638903233" {
		t.Fatalf("after another save: %q", got)
	}
}
