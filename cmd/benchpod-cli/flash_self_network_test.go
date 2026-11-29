package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
)

// fwNetPod is a pod's network API as flash-self --network uses it: status, identity, ota_* for
// the firmware (no target), and a restart on commit that brings it back with the new version.
type fwNetPod struct {
	t       *testing.T
	mu      sync.Mutex
	version string
	flashKB int
	refuse  string // error reply to ota_begin
	corrupt bool   // ota_end reports a hash mismatch
	blobErr string // error reply to blob_status (default "unknown cmd": blobs built in)
	staged  []byte
	sha     string
	// Format 2 (features rev 24): the status announces featuresRev, the begin's sig is kept in
	// beginSig, data past the image's size lands in tail, and pqErr fails ota_end.
	featuresRev int
	beginSig    string
	tail        []byte
	pqErr       string
	state       string
	reqs        []string
	written     []byte
}

func (p *fwNetPod) start() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					var req map[string]any
					_ = json.Unmarshal([]byte(line), &req)
					reply, restart := p.handle(req)
					fmt.Fprintln(conn, reply)
					if restart {
						return // the pod resets: the connection drops
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func (p *fwNetPod) handle(req map[string]any) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cmd, _ := req["cmd"].(string)
	p.reqs = append(p.reqs, cmd)
	switch cmd {
	case "status":
		st := map[string]any{"version": p.version, "flash_kb": p.flashKB, "gateware": 48}
		if p.featuresRev > 0 {
			st["features_rev"], st["gateware"] = p.featuresRev, 68
		}
		return okReply(st), false
	case "identity_public":
		return okReply(map[string]any{"public": "pubkey-1"}), false
	case "blob_status":
		if p.blobErr != "" {
			return errReply(p.blobErr), false
		}
		return codeReply("BP0002", map[string]any{"cmd": "blob_status"}), false
	case "ota_begin":
		if p.refuse != "" {
			return errReply(p.refuse), false
		}
		if _, ok := req["target"]; ok {
			return codeReply("BP0060", map[string]any{"target": req["target"]}), false
		}
		p.staged = make([]byte, int(req["size"].(float64)))
		p.sha, p.state = req["sha256"].(string), "receiving"
		p.beginSig, _ = req["sig"].(string)
		p.tail = nil
	case "ota_data":
		raw, _ := base64.RawURLEncoding.DecodeString(req["data"].(string))
		off := int(req["offset"].(float64))
		if off >= len(p.staged) {
			if off-len(p.staged) != len(p.tail) {
				return errReply("offset out of order"), false
			}
			p.tail = append(p.tail, raw...)
			break
		}
		copy(p.staged[off:], raw)
	case "ota_end":
		sum := sha256.Sum256(p.staged)
		p.state = "verified"
		if p.pqErr != "" {
			p.state, p.staged = "error", nil
			return okReply(map[string]any{"state": "error", "error": p.pqErr}), false
		}
		if p.corrupt || hex.EncodeToString(sum[:]) != p.sha {
			p.state, p.staged = "error", nil
			return okReply(map[string]any{"state": "error", "error": "sha256 mismatch"}), false
		}
	case "ota_commit":
		if p.state != "verified" {
			return errReply("no verified image staged"), false
		}
		p.written, p.version = p.staged, "3.9.1"
		return okReply(map[string]any{"committing": true}), true
	case "ota_abort":
		p.state = "idle"
	default:
		return codeReply("BP0002", map[string]any{"cmd": cmd}), false
	}
	return okReply(map[string]any{"state": p.state}), false
}

func (p *fwNetPod) cmds() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.reqs, ",")
}

// fwImage writes a firmware image with a fw_info block asking for needKB of flash.
func fwImage(t *testing.T, size, needKB int) (string, []byte) {
	img := make([]byte, size)
	for i := range img {
		img[i] = byte(i * 7)
	}
	copy(img[fwInfoOffset:], "BPFW")
	img[fwInfoOffset+6], img[fwInfoOffset+7] = byte(needKB), byte(needKB>>8)
	path := filepath.Join(t.TempDir(), "bench_pod_stm32.bin")
	if err := os.WriteFile(path, img, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, img
}

func fastNetworkFlash(t *testing.T) {
	w, r, s := networkFlashReturnWait, networkFlashReturnRetry, networkFlashSettle
	networkFlashReturnWait, networkFlashReturnRetry, networkFlashSettle = 3*time.Second, 50*time.Millisecond, 0
	t.Cleanup(func() { networkFlashReturnWait, networkFlashReturnRetry, networkFlashSettle = w, r, s })
}

func noFlagChanged(string) bool { return false }

func TestFlashSelfNetworkUpdates(t *testing.T) {
	allowAnyPodAPI(t)
	fastNetworkFlash(t)
	pod := &fwNetPod{t: t, version: "3.9.0", flashKB: 2048}
	addr := pod.start()
	file, img := fwImage(t, 3*lanBlobChunk+100, 1024)
	g := &globalFlags{connection: addr, noFirmwareReport: true}
	if err := runFlashSelfNetwork(g, &flashSelfFlags{network: true}, noFlagChanged, []string{file}); err != nil {
		t.Fatalf("flash-self --network: %v", err)
	}
	if string(pod.written) != string(img) {
		t.Fatalf("the pod did not get the image")
	}
	want := "ota_begin,ota_data,ota_data,ota_data,ota_data,ota_end,ota_commit"
	if got := pod.cmds(); !strings.Contains(got, want) {
		t.Fatalf("requests = %s, want them to contain %s", got, want)
	}
	if !strings.HasSuffix(pod.cmds(), "blob_status") {
		t.Fatalf("after the restart it should read the blob slots, got %s", pod.cmds())
	}
}

func TestFlashSelfNetworkVerifyFailureWritesNothing(t *testing.T) {
	allowAnyPodAPI(t)
	fastNetworkFlash(t)
	pod := &fwNetPod{t: t, version: "3.9.0", flashKB: 2048, corrupt: true}
	addr := pod.start()
	file, _ := fwImage(t, 2000, 1024)
	err := runFlashSelfNetwork(&globalFlags{connection: addr, noFirmwareReport: true}, &flashSelfFlags{network: true}, noFlagChanged, []string{file})
	if err == nil || !strings.Contains(err.Error(), "nothing was written") || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("err = %v", err)
	}
	if pod.written != nil || strings.Contains(pod.cmds(), "ota_commit") {
		t.Fatalf("committed after a failed verify: %s", pod.cmds())
	}
	if !strings.HasSuffix(pod.cmds(), "ota_abort") {
		t.Fatalf("a failed verify should abort the session, got %s", pod.cmds())
	}
}

func TestFlashSelfNetworkPodRefusal(t *testing.T) {
	allowAnyPodAPI(t)
	fastNetworkFlash(t)
	pod := &fwNetPod{t: t, version: "3.9.0", flashKB: 2048, refuse: "locked: ota_begin needs the cloud or USB"}
	addr := pod.start()
	file, _ := fwImage(t, 2000, 1024)
	err := runFlashSelfNetwork(&globalFlags{connection: addr, noFirmwareReport: true}, &flashSelfFlags{network: true}, noFlagChanged, []string{file})
	if err == nil || !strings.Contains(err.Error(), "locked: ota_begin needs the cloud or USB") {
		t.Fatalf("err = %v", err)
	}
}

func TestFlashSelfNetworkImageTooBig(t *testing.T) {
	allowAnyPodAPI(t)
	pod := &fwNetPod{t: t, version: "3.9.0", flashKB: 1024}
	addr := pod.start()
	file, _ := fwImage(t, 2000, 2048)
	err := runFlashSelfNetwork(&globalFlags{connection: addr, noFirmwareReport: true}, &flashSelfFlags{network: true}, noFlagChanged, []string{file})
	if err == nil || !strings.Contains(err.Error(), "needs 2048 KB of flash and the pod has 1024 KB") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(pod.cmds(), "ota_begin") {
		t.Fatalf("sent an image that does not fit: %s", pod.cmds())
	}
}

func TestFlashSelfNetworkRefusesDFUFlags(t *testing.T) {
	allowAnyPodAPI(t)
	err := runFlashSelfNetwork(&globalFlags{connection: "127.0.0.1:1"}, &flashSelfFlags{network: true},
		func(name string) bool { return name == "enter-dfu" }, nil)
	if err == nil || !strings.Contains(err.Error(), "--enter-dfu is for USB DFU") {
		t.Fatalf("enter-dfu err = %v", err)
	}
}

// blobsDirWith writes a blobs manifest listing names (files need not exist: nothing is fetched
// when the slots cannot be read).
func blobsDirWith(t *testing.T, names ...string) string {
	dir := t.TempDir()
	var entries []string
	for _, n := range names {
		entries = append(entries, fmt.Sprintf(`{"name":%q,"file":"blob-%s.bin","size":10,"sha256":"00"}`, n, n))
	}
	m := `{"format":1,"blobs":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(filepath.Join(dir, blobsManifestName), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A pod that answers blob_status with an error (a dev build said "reply too large") must not
// look like one with nothing to install: flash-self warns, naming the skipped blobs and the
// retry, and keeps its exit status (the firmware itself is in).
func TestFlashSelfNetworkWarnsWhenBlobStatusFails(t *testing.T) {
	allowAnyPodAPI(t)
	fastNetworkFlash(t)
	pod := &fwNetPod{t: t, version: "3.9.0", flashKB: 2048, blobErr: "reply too large"}
	addr := pod.start()
	file, _ := fwImage(t, 2000, 1024)
	dir := blobsDirWith(t, "gw0", "gw1", "gw2", "esp")
	var err error
	out := captureStderr(t, func() {
		err = runFlashSelfNetwork(&globalFlags{connection: addr, noFirmwareReport: true},
			&flashSelfFlags{network: true, blobsDir: dir}, noFlagChanged, []string{file})
	})
	if err != nil {
		t.Fatalf("the firmware was flashed; want a warning, got err = %v", err)
	}
	for _, want := range []string{"WARNING", "reply too large", "NOT installed: gw0, gw1, gw2, esp", "benchpod install-blobs"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "already holds every blob") || strings.Contains(out, "built in") {
		t.Fatalf("a failed blob_status read as nothing to install:\n%s", out)
	}
	if n := strings.Count(pod.cmds(), "ota_begin"); n != 1 {
		t.Fatalf("installed blobs without a slot listing: %s", pod.cmds())
	}
}

// install-blobs (installBlobsList) fails when the pod does not list its slots.
func TestInstallBlobsFailsWhenBlobStatusFails(t *testing.T) {
	allowAnyPodAPI(t)
	pod := &fwNetPod{t: t, version: "3.10.3", flashKB: 2048, blobErr: "reply too large"}
	addr := pod.start()
	ctx := context.Background()
	lan, err := openLAN(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer lan.s.Close()
	target := lanBlobs{lan: lan, addr: addr}
	installed, err := installBlobsList(ctx, target, blobSource{base: blobsDirWith(t, "gw0", "gw2")}, false, nil)
	if err == nil || !strings.Contains(err.Error(), "reply too large") || !strings.Contains(err.Error(), "no blobs were installed") {
		t.Fatalf("err = %v, want the blob_status failure", err)
	}
	var bs *blobStatusError
	if !errors.As(err, &bs) || len(installed) != 0 {
		t.Fatalf("err = %T %v, installed = %v", err, err, installed)
	}
	if strings.Contains(pod.cmds(), "ota_begin") {
		t.Fatalf("sent a blob without a slot listing: %s", pod.cmds())
	}
}

// "unknown cmd" still means firmware with its blobs built in, not a failure.
func TestInstallBlobsBuiltInIsNotABlobStatusFailure(t *testing.T) {
	allowAnyPodAPI(t)
	pod := &fwNetPod{t: t, version: "3.4.0", flashKB: 2048}
	addr := pod.start()
	ctx := context.Background()
	lan, err := openLAN(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer lan.s.Close()
	_, err = installBlobsList(ctx, lanBlobs{lan: lan, addr: addr}, blobSource{base: blobsDirWith(t, "gw0")}, false, nil)
	var bs *blobStatusError
	if !errors.Is(err, serialconsole.ErrNoBlobSlots) || errors.As(err, &bs) {
		t.Fatalf("err = %v, want ErrNoBlobSlots", err)
	}
}
