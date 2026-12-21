package distribution

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func fixture(t *testing.T) (Manager, Manifest, ed25519.PrivateKey) {
	t.Helper()
	root := t.TempDir()
	m := Manager{Home: filepath.Join(root, "home"), Key: filepath.Join(root, "key"), Source: filepath.Join(root, "feed")}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	must(t, err)
	must(t, os.WriteFile(m.Key, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0600))
	d := filepath.Join(m.Source, "stable", Platform(), "files")
	must(t, os.MkdirAll(d, 0700))
	b := Manifest{Schema: 1, Channel: "stable", Release: "1.0.0", Platform: Platform(), Sequence: 1, Python: "3.11", Loader: 2, Gateware: 72, ClientAPI: 2, Qualified: true, Evidence: hash([]byte("evidence")), Expires: time.Now().Add(time.Hour).Format(time.RFC3339), Versions: map[string]string{}, Commits: map[string]string{}}
	for k, n := range map[string]string{"cli": Exe("benchpod"), "sdk": "embeddedci-1.0.0-x.whl", "openhtf": "embeddedci_openhtf-1.0.0-x.whl", "mcp": "embeddedci_mcp-1.0.0-x.whl", "plugin": "benchpod.mcpb", "firmware": "fw.bin", "desktop": "desktop.zip", "hosted": "lock.txt"} {
		payload := []byte(k)
		must(t, os.WriteFile(filepath.Join(d, n), payload, 0600))
		b.Files = append(b.Files, File{Name: n, Kind: k, Size: int64(len(payload)), SHA256: hash(payload)})
		if k == "firmware" {
			k = "fw"
		}
		b.Versions[k] = "1.0.0"
		b.Commits[k] = strings.Repeat("a", 40)
	}
	sign(t, m, b, priv)
	return m, b, priv
}
func sign(t *testing.T, m Manager, b Manifest, key ed25519.PrivateKey) {
	d := filepath.Join(m.Source, "stable", Platform())
	raw, err := json.Marshal(b)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(d, "manifest.json"), raw, 0600))
	must(t, os.WriteFile(filepath.Join(d, "manifest.sig"), ed25519.Sign(key, raw), 0600))
}
func TestMirrorAndTamper(t *testing.T) {
	m, _, _ := fixture(t)
	b, e := m.Candidate()
	must(t, e)
	mirror := filepath.Join(t.TempDir(), "offline")
	must(t, b.Mirror(mirror))
	if b.Mirror(mirror) == nil {
		t.Fatal("overwrote mirror")
	}
	m.Source = mirror
	b, e = m.Candidate()
	must(t, e)
	must(t, b.Verify())
	must(t, os.WriteFile(filepath.Join(b.source, "files", "benchpod.mcpb"), []byte("tamper"), 0600))
	if b.Verify() == nil || m.Install("ai") == nil {
		t.Fatal("tamper accepted")
	}
	if _, err := m.Current(); err == nil {
		t.Fatal("partial activation")
	}
}
func TestMirrorKeepsRelease(t *testing.T) {
	m, _, _ := fixture(t)
	b, e := m.Candidate()
	must(t, e)
	mirror := filepath.Join(t.TempDir(), "offline")
	must(t, b.Mirror(mirror))
	pub, e := PublicKey(m.Key)
	must(t, e)
	pinned, e := Fetch(mirror, "stable", "1.0.0", pub)
	must(t, e)
	if pinned.Release != "1.0.0" {
		t.Fatal("wrong release")
	}
	// Mirroring a pinned bundle must not create a "latest" entry.
	second := filepath.Join(t.TempDir(), "offline2")
	must(t, pinned.Mirror(second))
	if _, e := Fetch(second, "stable", "1.0.0", pub); e != nil {
		t.Fatal(e)
	}
	if _, e := Fetch(second, "stable", "", pub); e == nil {
		t.Fatal("pinned mirror served as latest")
	}
}
func TestInvalidFeed(t *testing.T) {
	m, b, k := fixture(t)
	if e := m.Rollback(); e == nil {
		t.Fatal("rollback without a release")
	}
	for _, edit := range []func(*Manifest){
		func(x *Manifest) { x.Sequence = 0 }, func(x *Manifest) { x.Channel = "preview" },
		func(x *Manifest) { x.Expires = "2001-01-01T00:00:00Z" }, func(x *Manifest) { x.Evidence = "" },
		func(x *Manifest) { x.Platform = "other" }, func(x *Manifest) { x.Qualified = false },
		func(x *Manifest) { x.Files = x.Files[1:] }, func(x *Manifest) { x.Files[0].Name = "../bad" },
		func(x *Manifest) { x.Files[0].Size = -1 }, func(x *Manifest) { x.Files[0].SHA256 = "bad" },
		func(x *Manifest) { x.Files = append(x.Files, x.Files[0]) },
	} {
		x := b
		x.Files = append([]File{}, b.Files...)
		edit(&x)
		sign(t, m, x, k)
		if _, e := m.Candidate(); e == nil {
			t.Fatal("accepted invalid feed")
		}
	}
	sign(t, m, b, k)
	other, _, _ := fixture(t)
	m.Key = other.Key
	if _, e := m.Candidate(); e == nil {
		t.Fatal("wrong signer accepted")
	}
	m.Key = ""
	if _, e := m.Candidate(); e == nil {
		t.Fatal("missing signer accepted")
	}
}
func TestRollbackProtection(t *testing.T) {
	m, b, k := fixture(t)
	verified, e := m.Candidate()
	must(t, e)
	must(t, m.change(func(s *state) error {
		s.High["stable"] = 2
		s.Current = entry{"release-1", "ai", hash(verified.raw)}
		s.Releases["stable/1.0.0"] = s.Current.Hash
		return nil
	}))
	if _, e = m.Candidate(); e == nil {
		t.Fatal("stale sequence")
	}
	b.Sequence = 3
	sign(t, m, b, k)
	if _, e = m.Candidate(); e == nil {
		t.Fatal("changed immutable version")
	}
	b.Release = "1.0.1"
	sign(t, m, b, k)
	_, e = m.Candidate()
	must(t, e)
	m.Python = filepath.Join(t.TempDir(), "absent")
	if m.Install("ai") == nil {
		t.Fatal("failed install activated")
	}
	s, e := m.state()
	must(t, e)
	if s.High["stable"] != 2 || s.Current.Dir != "release-1" {
		t.Fatal("failure changed active state")
	}
}
