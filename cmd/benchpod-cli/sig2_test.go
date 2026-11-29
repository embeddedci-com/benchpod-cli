package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/fwsign"
)

// sig2Vectors are the format 2 test vectors (internal/fwsign/testdata/fwsign2_vectors.json),
// signed with the same Ed25519 key as the format 1 ones: call after sigVectors, which makes that
// key this host's dev key.
func sig2Vectors(t *testing.T) (images map[string][]byte, sigs map[string][]byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "fwsign", "testdata", "fwsign2_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Images map[string]string `json:"images"`
		Cases  []struct{ Name, Sig string }
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	images, sigs = map[string][]byte{}, map[string][]byte{}
	for k, h := range v.Images {
		images[k], _ = hex.DecodeString(h)
	}
	for _, c := range v.Cases {
		sigs[c.Name], _ = hex.DecodeString(c.Sig)
	}
	return images, sigs
}

// sig2Firmware writes the format 2 vector image with its .sig (format 1) and, when with2, its
// .sig2 (format 2) next to it.
func sig2Firmware(t *testing.T, with2 bool) (file string, image, sig1, sig2 []byte) {
	t.Helper()
	sigVectors(t)
	images, sigs := sig2Vectors(t)
	image, sig1, sig2 = images["firmware_enforcing"], sigs["format 1 still accepted"], sigs["format 2 good firmware"]
	if len(sig1) != fwsign.ManifestLen || len(sig2) != fwsign.Manifest2Len {
		t.Fatalf("vectors: .sig %d bytes, .sig2 %d bytes", len(sig1), len(sig2))
	}
	file = filepath.Join(t.TempDir(), "bench_pod_stm32.bin")
	writeFile(t, file, image)
	writeFile(t, file+".sig", sig1)
	if with2 {
		writeFile(t, file+".sig2", sig2)
	}
	return file, image, sig1, sig2
}

func runNetworkFlash(t *testing.T, pod *fwNetPod, file string) (string, error) {
	t.Helper()
	allowAnyPodAPI(t)
	fastNetworkFlash(t)
	addr := pod.start()
	g := &globalFlags{connection: addr, noFirmwareReport: true}
	var err error
	out := captureStderr(t, func() {
		err = runFlashSelfNetwork(g, &flashSelfFlags{network: true}, noFlagChanged, []string{file})
	})
	return out, err
}

// A pod with ota_sig_format2 gets the .sig2: its head in ota_begin, its post-quantum part as data
// right after the image.
func TestFlashSelfNetworkSendsSig2(t *testing.T) {
	file, image, _, sig2 := sig2Firmware(t, true)
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 24}
	out, err := runNetworkFlash(t, pod, file)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if string(pod.written) != string(image) {
		t.Fatal("the pod did not get the image")
	}
	if pod.beginSig != base64.RawURLEncoding.EncodeToString(sig2[:fwsign.ManifestLen]) {
		t.Errorf("ota_begin sig is not the .sig2 head")
	}
	if string(pod.tail) != string(sig2[fwsign.ManifestLen:]) {
		t.Errorf("post-quantum part: got %d bytes after the image, want the %d of the .sig2", len(pod.tail), fwsign.PQTailLen)
	}
	if !strings.Contains(out, ".sig2 signature: ok") {
		t.Errorf("no .sig2 line in:\n%s", out)
	}
}

// A pod without the feature (features rev 23) keeps getting the 128-byte .sig, even with a .sig2
// next to the image: the format field is under the signature, so it would refuse a format 2 head.
func TestFlashSelfNetworkOlderPodGetsSig(t *testing.T) {
	file, _, sig1, _ := sig2Firmware(t, true)
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 23}
	out, err := runNetworkFlash(t, pod, file)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if pod.beginSig != base64.RawURLEncoding.EncodeToString(sig1) || len(pod.tail) != 0 {
		t.Errorf("format 1 pod: sig %q, %d bytes after the image", pod.beginSig, len(pod.tail))
	}
	if strings.Contains(out, ".sig2") {
		t.Errorf("the .sig2 was looked at for a format 1 pod:\n%s", out)
	}
}

// Releases signed with Ed25519 only publish no .sig2: a format 2 pod gets the .sig.
func TestFlashSelfNetworkFallsBackToSig(t *testing.T) {
	file, _, sig1, _ := sig2Firmware(t, false)
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 24}
	out, err := runNetworkFlash(t, pod, file)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if pod.beginSig != base64.RawURLEncoding.EncodeToString(sig1) || len(pod.tail) != 0 {
		t.Errorf("no .sig2: sig %q, %d bytes after the image", pod.beginSig, len(pod.tail))
	}
}

// A .sig2 this host finds wrong (the Ed25519 head) is not sent: the .sig goes instead.
func TestFlashSelfNetworkBadSig2FallsBack(t *testing.T) {
	file, _, sig1, _ := sig2Firmware(t, false)
	_, sigs := sig2Vectors(t)
	writeFile(t, file+".sig2", sigs["format 2 Ed25519 byte flipped"])
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 24}
	out, err := runNetworkFlash(t, pod, file)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if pod.beginSig != base64.RawURLEncoding.EncodeToString(sig1) || len(pod.tail) != 0 {
		t.Errorf("bad .sig2: sig %q, %d bytes after the image", pod.beginSig, len(pod.tail))
	}
	if !strings.Contains(out, "warning: .sig2 signature check failed (signature") {
		t.Errorf("no warning in:\n%s", out)
	}
}

// The pod's verdict on the post-quantum part comes back as the failure, and nothing is written.
func TestFlashSelfNetworkPQFailure(t *testing.T) {
	file, _, _, _ := sig2Firmware(t, true)
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 24,
		pqErr: "signature: signature (the post-quantum part)"}
	out, err := runNetworkFlash(t, pod, file)
	if err == nil || !strings.Contains(err.Error(), "signature (the post-quantum part)") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if pod.written != nil {
		t.Error("the image was committed")
	}
}

// Blobs: a format 2 pod gets a good .sig2 (bridge images stay format 1), any other the .sig.
func TestBlobSignatureFormat2(t *testing.T) {
	sigVectors(t)
	images, sigs := sig2Vectors(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "blob-gw1.bin"), images["blob"])
	writeFile(t, filepath.Join(dir, "blob-gw1.bin.sig2"), sigs["format 2 good gateware blob"])
	src := blobSource{base: dir}
	e := blobEntry{Name: "gw1", File: "blob-gw1.bin", Size: len(images["blob"])}
	ctx := context.Background()

	var m []byte
	captureStderr(t, func() { m = checkBlobSignature(ctx, src, e, images["blob"], true) })
	if string(m) != string(sigs["format 2 good gateware blob"]) {
		t.Errorf("format 2 pod: got %d bytes, want the .sig2", len(m))
	}
	captureStderr(t, func() { m = checkBlobSignature(ctx, src, e, images["blob"], false) })
	if m != nil {
		t.Errorf("format 1 pod without a .sig: got %d bytes", len(m))
	}
	// A .sig2 file under the .sig name is not handed to a format 1 pod.
	writeFile(t, filepath.Join(dir, "blob-gw1.bin.sig"), sigs["format 2 good gateware blob"])
	captureStderr(t, func() { m = checkBlobSignature(ctx, src, e, images["blob"], false) })
	if m != nil {
		t.Errorf("format 1 pod got a format 2 manifest")
	}
}

func TestSplitManifest(t *testing.T) {
	sig2 := make([]byte, fwsign.Manifest2Len)
	for i := range sig2 {
		sig2[i] = byte(i)
	}
	head, tail := splitManifest(sig2)
	if len(head) != fwsign.ManifestLen || len(tail) != fwsign.PQTailLen || tail[0] != byte(fwsign.ManifestLen) {
		t.Errorf(".sig2: head %d, tail %d", len(head), len(tail))
	}
	head, tail = splitManifest(sig2[:fwsign.ManifestLen])
	if len(head) != fwsign.ManifestLen || tail != nil {
		t.Errorf(".sig: head %d, tail %d", len(head), len(tail))
	}
	if head, tail = splitManifest(sig2[:5]); head != nil || tail != nil {
		t.Error("a short manifest was split")
	}
}

// Through embeddedci.com the CLI does not see the pod's features: it sends the .sig and the .sig2,
// and the server picks the one the pod takes.
func TestFlashSelfCloudSendsBothSignatures(t *testing.T) {
	allowAnyPodAPI(t)
	file, image, sig1, sig2 := sig2Firmware(t, true)
	o := &otaServer{t: t, phases: []map[string]any{{"phase": "done", "version_after": "4.0.9"}}}
	o.start()
	var err error
	out := captureStderr(t, func() {
		err = runFlashSelfCloud(cloudFlashGlobals, &flashSelfFlags{network: true}, noFlagChanged, []string{file}, "benchpod-7a32b5")
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if string(o.body) != string(image) {
		t.Errorf("uploaded %d bytes", len(o.body))
	}
	if o.sig != base64.RawURLEncoding.EncodeToString(sig1) || o.sig2 != base64.RawURLEncoding.EncodeToString(sig2) {
		t.Errorf("headers: sig %d chars, sig2 %d chars", len(o.sig), len(o.sig2))
	}
}

// An image with only a .sig2, going to a pod that takes only format 1, is refused: nothing is sent.
func TestFlashSelfNetworkSig2OnlyToOldPodRefused(t *testing.T) {
	file, _, _, _ := sig2Firmware(t, true)
	if err := os.Remove(file + ".sig"); err != nil {
		t.Fatal(err)
	}
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 23}
	out, err := runNetworkFlash(t, pod, file)
	if err == nil || !strings.Contains(err.Error(), "has a .sig2 but no .sig") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(pod.cmds(), "ota_begin") {
		t.Errorf("an upload started: %s", pod.cmds())
	}
}

// The same pod with only a .sig2 gets it when it takes format 2.
func TestFlashSelfNetworkSig2OnlyToNewPod(t *testing.T) {
	file, _, _, sig2 := sig2Firmware(t, true)
	if err := os.Remove(file + ".sig"); err != nil {
		t.Fatal(err)
	}
	pod := &fwNetPod{t: t, version: "4.0.8", flashKB: 2048, featuresRev: 24}
	out, err := runNetworkFlash(t, pod, file)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if pod.beginSig != base64.RawURLEncoding.EncodeToString(sig2[:fwsign.ManifestLen]) || len(pod.tail) != fwsign.PQTailLen {
		t.Errorf("format 2 pod with only a .sig2: sig %q, tail %d", pod.beginSig, len(pod.tail))
	}
}

func TestHasOnlySig2(t *testing.T) {
	dir := t.TempDir()
	src := blobSource{base: dir}
	ctx := context.Background()
	if hasOnlySig2(ctx, src, "blob-gw1.bin") {
		t.Error("no signatures at all is not .sig2-only")
	}
	writeFile(t, filepath.Join(dir, "blob-gw1.bin.sig2"), []byte("x"))
	if !hasOnlySig2(ctx, src, "blob-gw1.bin") {
		t.Error(".sig2 alone")
	}
	writeFile(t, filepath.Join(dir, "blob-gw1.bin.sig"), []byte("x"))
	if hasOnlySig2(ctx, src, "blob-gw1.bin") {
		t.Error("with a .sig too")
	}
}
