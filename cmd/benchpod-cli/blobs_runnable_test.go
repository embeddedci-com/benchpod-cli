package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// runPod is a blobTarget that also takes commands: its slots, what it says when asked to run
// code from them, and what an install changes.
type runPod struct {
	slots      []serialconsole.BlobSlot
	seqRefused bool   // the sequence compiler answers BP0108
	xipRefused bool   // the xip self-test answers BP0083
	xipNone    bool   // the board cannot run code from the W25Q
	afterState string // the state a slot reports after an install ("" = "ok")
	fixOnWrite bool   // an install makes the firmware run the slot
	uploaded   []string
	cmds       []string
}

func (p *runPod) Blobs(context.Context) ([]serialconsole.BlobSlot, error) {
	return append([]serialconsole.BlobSlot(nil), p.slots...), nil
}

func (p *runPod) UploadSigned(_ context.Context, target string, data []byte, version int, _ []byte,
	progress func(done, total int)) (serialconsole.SigReport, error) {
	p.uploaded = append(p.uploaded, target)
	sum := sha256.Sum256(data)
	for i := range p.slots {
		if p.slots[i].Name == target {
			st := p.afterState
			if st == "" {
				st = "ok"
			}
			p.slots[i] = serialconsole.BlobSlot{Name: target, State: st, Size: len(data), Version: version, SHA256: hex.EncodeToString(sum[:])}
		}
	}
	if p.fixOnWrite {
		switch target {
		case "xip_seq":
			p.seqRefused = false
		case "xip", "xip_prog":
			p.xipRefused = false
		}
	}
	progress(len(data), len(data))
	return serialconsole.SigReport{}, nil
}

func (p *runPod) Release(context.Context) string            { return "v4.1.3" }
func (p *runPod) Via() string                               { return "test" }
func (p *runPod) Identity(context.Context) (string, string) { return "", "" }
func (p *runPod) Method() string                            { return "lan" }

func (p *runPod) Command(_ context.Context, req map[string]any) (json.RawMessage, error) {
	cmd, _ := req["cmd"].(string)
	p.cmds = append(p.cmds, cmd)
	switch cmd {
	case "sequence":
		if p.seqRefused {
			return nil, &tcpclient.PodError{Cmd: cmd, Code: "BP0108", Reason: "The sequence compiler is not installed on the pod"}
		}
		return json.RawMessage(`{"compiled":true,"prog_bytes":4,"steps":0}`), nil
	case "xip":
		if req["selftest"] == nil {
			return json.RawMessage(fmt.Sprintf(`{"supported":%v,"mode":"ram"}`, !p.xipNone)), nil
		}
		if p.xipRefused {
			return nil, &tcpclient.PodError{Cmd: cmd, Code: "BP0083", Reason: "The pod cannot run code from its W25Q: slot xip holds another build"}
		}
		return json.RawMessage(`{"selftest":{"ok":true}}`), nil
	}
	return nil, &tcpclient.PodError{Cmd: cmd, Reason: "unknown cmd"}
}

// releaseBlobs writes a manifest and blob files for names and returns the directory and the
// slots of a pod that holds exactly those bytes, all reported "ok".
func releaseBlobs(t *testing.T, names ...string) (string, []serialconsole.BlobSlot) {
	dir := t.TempDir()
	var entries []string
	var slots []serialconsole.BlobSlot
	for _, n := range names {
		data := []byte("release image " + n)
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		file := "blob-" + n + ".bin"
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, fmt.Sprintf(`{"name":%q,"file":%q,"size":%d,"sha256":%q,"version":1}`, n, file, len(data), sha))
		slots = append(slots, serialconsole.BlobSlot{Name: n, State: "ok", Size: len(data), Version: 1, SHA256: sha})
	}
	m := `{"format":1,"blobs":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(filepath.Join(dir, blobsManifestName), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, slots
}

func installOn(t *testing.T, pod *runPod, dir string, force bool, only []string) ([]blobEntry, string) {
	t.Helper()
	var done []blobEntry
	var err error
	out := captureStderr(t, func() {
		done, err = installBlobsList(context.Background(), pod, blobSource{base: dir}, force, only)
	})
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	return done, out
}

// The issue's case: xip_seq holds the release's bytes, yet the firmware refuses to run the
// sequence compiler (BP0108). The installer sends it again, and checks that it runs now.
func TestInstallBlobsReinstallsASlotTheFirmwareRefuses(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0", "xip", "xip_prog", "xip_seq")
	pod := &runPod{slots: slots, seqRefused: true, fixOnWrite: true}
	done, out := installOn(t, pod, dir, false, nil)
	if len(done) != 1 || done[0].Name != "xip_seq" || strings.Join(pod.uploaded, ",") != "xip_seq" {
		t.Fatalf("installed %v (uploaded %v), want only xip_seq\n%s", done, pod.uploaded, out)
	}
	for _, want := range []string{"xip_seq holds the same bytes", "BP0108", "installing it again", "xip_seq: no explicit refusal on recheck"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "already holds every blob") || strings.Contains(out, "WARNING") {
		t.Fatalf("stderr:\n%s", out)
	}
}

// Slots the firmware runs and that hold the release's bytes stay as they are.
func TestInstallBlobsKeepsSlotsTheFirmwareRuns(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0", "xip", "xip_prog", "xip_seq")
	pod := &runPod{slots: slots}
	done, out := installOn(t, pod, dir, false, nil)
	if len(done) != 0 || len(pod.uploaded) != 0 || !strings.Contains(out, "already holds every blob") {
		t.Fatalf("installed %v:\n%s", pod.uploaded, out)
	}
	if got := strings.Join(pod.cmds, ","); got != "xip,xip,xip,xip,sequence" {
		t.Fatalf("probes sent: %s", got)
	}
}

// The firmware's own state counts too: "outdated" with the release's bytes is installed again,
// and a slot that is still outdated afterwards gets a warning (the blobs belong to another build).
func TestInstallBlobsReinstallsAnOutdatedSlotAndWarnsWhenItStaysSo(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0", "gw1")
	slots[1].State = "outdated"
	pod := &runPod{slots: slots, afterState: "outdated"}
	done, out := installOn(t, pod, dir, false, nil)
	if len(done) != 1 || done[0].Name != "gw1" {
		t.Fatalf("installed %v:\n%s", done, out)
	}
	for _, want := range []string{"reports it as outdated: installing it again", "WARNING: gw1 is installed, but the firmware reports it as outdated", "--release"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, out)
		}
	}
}

func TestInstallBlobsXIPProbe(t *testing.T) {
	dir, slots := releaseBlobs(t, "xip", "xip_prog")
	// BP0083 from the self-test: both images are refused, both go again.
	pod := &runPod{slots: slots, xipRefused: true, fixOnWrite: true}
	if done, out := installOn(t, pod, dir, false, nil); len(done) != 2 || !strings.Contains(out, "BP0083") {
		t.Fatalf("installed %v:\n%s", done, out)
	}
	// A board that cannot run code from the W25Q: no slot fixes that, nothing is installed.
	_, slots = releaseBlobs(t, "xip", "xip_prog")
	pod = &runPod{slots: slots, xipRefused: true, xipNone: true}
	if done, out := installOn(t, pod, dir, false, nil); len(done) != 0 {
		t.Fatalf("installed %v on a board without XIP:\n%s", done, out)
	}
}

// --only probes only the selected slots; --force probes nothing (it installs everything).
func TestInstallBlobsProbesOnlyWhatItMayInstall(t *testing.T) {
	dir, slots := releaseBlobs(t, "xip", "xip_seq")
	pod := &runPod{slots: slots, seqRefused: true, xipRefused: true}
	done, out := installOn(t, pod, dir, false, []string{"xip_seq"})
	if len(done) != 1 || done[0].Name != "xip_seq" || strings.Contains(strings.Join(pod.cmds, ","), "xip") {
		t.Fatalf("installed %v, cmds %v:\n%s", done, pod.cmds, out)
	}
	_, slots = releaseBlobs(t, "xip", "xip_seq")
	pod = &runPod{slots: slots}
	if done, _ := installOn(t, pod, dir, true, nil); len(done) != 2 || len(pod.cmds) != 0 {
		t.Fatalf("force: installed %v, cmds %v", done, pod.cmds)
	}
}

// Other answers to the probe (an older firmware, a busy bus) never trigger an install.
func TestRefusedWithOnlyTheExactCode(t *testing.T) {
	if r, _ := refusedWith(&tcpclient.PodError{Code: "BP0048", Reason: "bus busy"}, codeSeqBlobMissing); r {
		t.Fatal("BP0048 read as a refused slot")
	}
	if r, _ := refusedWith(fmt.Errorf("unknown cmd"), codeSeqBlobMissing); r {
		t.Fatal("a plain error read as a refused slot")
	}
	if r, why := refusedWith(&tcpclient.PodError{Code: "BP0108", Reason: "not installed"}, codeSeqBlobMissing); !r || why != "BP0108: not installed" {
		t.Fatalf("BP0108: %v %q", r, why)
	}
}

func TestFactorySlots(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0", "gw1", "gw2", "xip", "xip_prog", "xip_seq")
	check := func(p *runPod) error {
		return checkFactoryReadback(context.Background(), p, blobSource{base: dir}, func(blobEntry) error { return nil })
	}
	if err := check(&runPod{slots: slots}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*runPod{{slots: slots[1:]}, {slots: slots, seqRefused: true}, {slots: slots, xipRefused: true}} {
		if check(p) == nil {
			t.Fatal("unverified slot passed")
		}
	}
}

func TestFactoryRejectsUnsignedUpload(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0")
	_, err := installBlobsChecked(context.Background(), &runPod{slots: slots}, blobSource{base: dir}, true, nil, true)
	if err == nil || !strings.Contains(err.Error(), "expected release-signed blob") {
		t.Fatalf("expected unsigned refusal, got %v", err)
	}
}

func TestFactoryBridgeWithoutEmbeddedExpectation(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0", "gw1", "gw2", "xip", "xip_prog", "xip_seq", "bridge")
	bridge := &slots[len(slots)-1]
	bridge.State = "unknown"
	check := func() error {
		return checkFactoryReadback(context.Background(), &runPod{slots: slots}, blobSource{base: dir}, func(blobEntry) error { return nil })
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	bridge.SHA256 = ""
	if check() == nil {
		t.Fatal("unverified bridge passed")
	}
}

func TestFactoryRejectsUnsignedMatchingSlots(t *testing.T) {
	dir, slots := releaseBlobs(t, "gw0", "gw1", "gw2", "xip", "xip_prog", "xip_seq")
	err := verifyFactorySlots(context.Background(), &runPod{slots: slots}, blobSource{base: dir})
	if err == nil || !strings.Contains(err.Error(), "expected release-signed blob") {
		t.Fatalf("expected unsigned refusal, got %v", err)
	}
}
