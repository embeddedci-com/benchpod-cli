package bridge

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/fwsign"
)

func bundle(t *testing.T, version string, target byte) ([]byte, fwsign.Key) {
	return bundleAsset(t, version, target, 0x107)
}

func bundleAsset(t *testing.T, version string, target byte, asset uint32) ([]byte, fwsign.Key) {
	t.Helper()
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	trusted := fwsign.Key{Name: "test", Public: key.Public().(ed25519.PublicKey)}
	b := make([]byte, 128+512)
	img := b[128:]
	img[0] = 0xe9
	copy(img[48:], version)
	copy(img[80:], "benchpod-wifi-bridge")
	copy(img[176:], bytes.Repeat([]byte{0xab}, 32))
	copy(b, "BPSG")
	b[4] = 1
	b[6] = target
	binary.LittleEndian.PutUint32(b[8:], uint32(len(img)))
	hash := sha256.Sum256(img)
	copy(b[12:], hash[:])
	binary.LittleEndian.PutUint32(b[44:], asset)
	id := trusted.ID()
	copy(b[56:], id[:])
	copy(b[64:], ed25519.Sign(key, append([]byte(fwsign.Context), b[:64]...)))
	return b, trusted
}

func TestVerifyBridgeBundle(t *testing.T) {
	b, k := bundle(t, "0.1.7", fwsign.TargetBridge)
	keys := []fwsign.Key{k}
	hash, emc, err := inspect(b, keys)
	if err != nil || emc != "" || hash != hex.EncodeToString(b[128+176:128+208]) {
		t.Fatal(hash, err)
	}
	wrong, _ := bundle(t, "0.1.7", fwsign.TargetESP)
	pod, _ := bundle(t, "0.1.5", fwsign.TargetBridge)
	for _, bad := range [][]byte{nil, b[:128], wrong, pod, append(bytes.Clone(b), 0)} {
		if _, _, err = inspect(bad, keys); err == nil {
			t.Fatal("invalid update accepted")
		}
	}
	if _, _, err = inspect(b, nil); err == nil {
		t.Fatal("untrusted signer accepted")
	}
	b[len(b)-1] ^= 1
	if _, _, err = inspect(b, keys); err == nil {
		t.Fatal("tampering accepted")
	}
}

func TestEMCBuild(t *testing.T) {
	b, k := bundleAsset(t, "0.1.8-emc", fwsign.TargetBridge, 0)
	keys := []fwsign.Key{k}
	if _, emc, err := inspect(b, keys); err != nil || emc != "0.1.8-emc" {
		t.Fatal(emc, err)
	}
	for _, bad := range []struct {
		version string
		asset   uint32
	}{{"0.1.7-emc", 0}, {"0.1.8-emc", 0x108}, {"0.1.8", 0}, {"x-emc", 0}, {"0.1.8-emc-emc", 0}} {
		b, _ := bundleAsset(t, bad.version, fwsign.TargetBridge, bad.asset)
		if _, _, err := inspect(b, keys); err == nil {
			t.Errorf("accepted %s with asset version %#x", bad.version, bad.asset)
		}
	}
	for _, tc := range []struct {
		running string
		uploads int
	}{{"0.1.7", 0}, {"0.1.8", 1}} {
		uploads := 0
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				uploads++
				io.Copy(io.Discard, r.Body)
				return
			}
			io.WriteString(w, `{"version":"`+tc.running+`","slot":"ota_0","elf_sha256":"`+hex.EncodeToString(make([]byte, 32))+`","pending":false}`)
		}))
		c := Client{base: server.URL + "/v1/", http: server.Client()}
		s, err := c.Install(context.Background(), b, keys, io.Discard)
		server.Close()
		if uploads != tc.uploads || (err == nil) != (tc.uploads == 1) || (err == nil && s.Version != "0.1.8-emc") {
			t.Errorf("on %s: %d uploads, %+v, %v", tc.running, uploads, s, err)
		}
	}
}

func TestSkipRunningImage(t *testing.T) {
	dir := t.TempDir()
	b, _ := bundle(t, "0.1.7", fwsign.TargetBridge)
	file := filepath.Join(dir, "update.bpu")
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "signing.key")
	if err := os.WriteFile(key, bytes.Repeat([]byte("0"), 64), 0600); err != nil {
		t.Fatal(err)
	}
	old := fwsign.DevKeyPath
	t.Cleanup(func() { fwsign.DevKeyPath = old })
	fwsign.DevKeyPath = func() string { return key }
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/status" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		io.WriteString(w, `{"version":"0.1.7","slot":"ota_0","elf_sha256":"`+hex.EncodeToString(b[128+176:128+208])+`","pending":false}`)
	}))
	defer server.Close()
	c := Client{base: server.URL + "/v1/", http: server.Client()}
	if _, err := c.Update(context.Background(), file, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestProfilePath(t *testing.T) {
	for _, ip := range []string{"../private", "https://192.168.1.1", "192.168.1.1/path", "8.8.8.8", ""} {
		if _, err := profilePath(ip); err == nil {
			t.Fatalf("accepted %q", ip)
		}
	}
}

func TestPhysicalApprovalAndRevocation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const name = "benchpod-bridge-abcdef"
	path, err := profilePath(name)
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/pair":
			attempts++
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Error("saved before approval")
			}
			if attempts == 1 {
				io.WriteString(w, "press")
				return
			}
			io.WriteString(w, "paired")
		case "GET /v1/status":
			io.WriteString(w, `{"version":"0.1.7","slot":"factory","elf_sha256":"`+hex.EncodeToString(make([]byte, 32))+`"}`)
		case "POST /v1/unpair":
			io.WriteString(w, "unpaired")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	c := Client{profile: []byte("test"), base: server.URL + "/v1/", http: server.Client()}
	var prompt bytes.Buffer
	if _, err := c.pair(t.Context(), name, &prompt); err != nil || prompt.Len() == 0 {
		t.Fatalf("pair: %v, prompt %q", err, prompt.String())
	}
	saved, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(saved, c.profile) {
		t.Fatal("missing credentials", err)
	}
	if err := c.Unpair(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("revoked credentials remain")
	}
}

func TestForgetLocalProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const name = "benchpod-bridge-abcdef"
	if err := Forget(name); err == nil {
		t.Fatal("forgot a missing profile silently")
	}
	path, err := profilePath(name)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = Forget(name); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("profile still there")
	}
	if Forget("../etc/passwd") == nil {
		t.Fatal("accepted a path")
	}
}

func TestPinMismatchHint(t *testing.T) {
	if !isPinMismatch(&tls.CertificateVerificationError{}) || isPinMismatch(io.EOF) {
		t.Fatal("classification")
	}
}

func TestGroupsMergeAddressesOfOneBridge(t *testing.T) {
	g := Groups([]Device{
		{"benchpod-bridge-aaaaaa", "192.168.1.10"},
		{"benchpod-bridge-bbbbbb", "192.168.1.11"},
		{"benchpod-bridge-aaaaaa", "10.0.0.5"},
		{"benchpod-bridge-aaaaaa", "10.0.0.5"},
	})
	if len(g) != 2 || g[0].Name != "benchpod-bridge-aaaaaa" || len(g[0].IPs) != 2 || g[0].IPs[1] != "10.0.0.5" || len(g[1].IPs) != 1 {
		t.Fatalf("%+v", g)
	}
}

func TestProbeSkipsDeadAddress(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Nothing listens on 443 of the loopback test address in the sandbox: Probe must fail, not hang.
	if err := Probe(ctx, "127.0.0.1", "benchpod-bridge-abcdef"); err == nil {
		t.Skip("something listens on 127.0.0.1:443")
	}
}

// asFormat2 is the bundle with a .sig2: the CLI checks the Ed25519 head, the bridge the rest.
func asFormat2(b []byte) []byte {
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	head := bytes.Clone(b[:128])
	head[4] = 2
	copy(head[64:], ed25519.Sign(key, append([]byte(fwsign.Context), head[:64]...)))
	return append(append(head, make([]byte, fwsign.PQTailLen)...), b[128:]...)
}

func TestFormat2Update(t *testing.T) {
	b, k := bundleAsset(t, "0.1.11", fwsign.TargetBridge, 0x10b)
	b2 := asFormat2(b)
	if _, _, err := inspect(b2, []fwsign.Key{k}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspect(append(bytes.Clone(b2[:128]), b[128:]...), []fwsign.Key{k}); err == nil {
		t.Fatal("accepted a .sig2 without its post-quantum part")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "bridge.bin")
	seed := filepath.Join(dir, "signing.key")
	for name, data := range map[string][]byte{file: b[128:], file + ".sig": b[:128],
		file + ".sig2": b2[:fwsign.Manifest2Len], seed: bytes.Repeat([]byte("0"), 64)} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := fwsign.DevKeyPath
	t.Cleanup(func() { fwsign.DevKeyPath = old })
	fwsign.DevKeyPath = func() string { return seed }
	for _, sig2 := range []bool{false, true} {
		var got []byte
		slot, hash := "ota_0", hex.EncodeToString(make([]byte, 32))
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				got, _ = io.ReadAll(r.Body)
				slot, hash = "ota_1", hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32))
				return
			}
			extra := ""
			if sig2 {
				extra = `,"sig2":true`
			}
			io.WriteString(w, `{"version":"0.1.10","slot":"`+slot+`","elf_sha256":"`+hash+`","pending":false`+extra+`}`)
		}))
		c := Client{base: server.URL + "/v1/", http: server.Client()}
		_, err := c.Update(context.Background(), file, io.Discard)
		want := b
		if sig2 {
			want = b2
		}
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("sig2=%t: sent %d bytes, want %d, err %v", sig2, len(got), len(want), err)
		}
		if !sig2 { // an older bridge would read the second half as image
			if _, err := c.Install(context.Background(), b2, []fwsign.Key{k}, io.Discard); err == nil {
				t.Error("sent a .sig2 to a bridge that does not take one")
			}
		}
		server.Close()
	}
}
