package tcpclient

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlanDial(t *testing.T) {
	cases := []struct {
		addr  string
		mode  TLSMode
		want  dialPlan
		label string
	}{
		{"192.168.1.5:8080", TLSAuto, dialPlan{tlsAddr: "192.168.1.5:8443", plainAddr: "192.168.1.5:8080", fallback: true}, "default port: TLS first"},
		{"192.168.1.5:8443", TLSAuto, dialPlan{tlsAddr: "192.168.1.5:8443"}, "8443: TLS only"},
		{"192.168.1.5:9000", TLSAuto, dialPlan{plainAddr: "192.168.1.5:9000"}, "other port: plaintext"},
		{"10.237.8.85:8080", TLSAuto, dialPlan{plainAddr: "10.237.8.85:8080"}, "USB link: plaintext"},
		{"192.168.1.5:8080", TLSOff, dialPlan{plainAddr: "192.168.1.5:8080"}, "off"},
		{"192.168.1.5:8443", TLSOff, dialPlan{plainAddr: "192.168.1.5:8443"}, "off wins over the port"},
		{"192.168.1.5:8080", TLSOn, dialPlan{tlsAddr: "192.168.1.5:8443"}, "on: 8080 means the pod"},
		{"10.237.8.85:8080", TLSOn, dialPlan{tlsAddr: "10.237.8.85:8443"}, "on over USB"},
		{"pod.local:9443", TLSOn, dialPlan{tlsAddr: "pod.local:9443"}, "on, other port as given"},
	}
	for _, c := range cases {
		if got := planDial(c.addr, c.mode); got != c.want {
			t.Errorf("%s: planDial(%q) = %+v, want %+v", c.label, c.addr, got, c.want)
		}
	}
}

// tlsPod is a TLS JSON server that answers every line with {"status":"ok","data":"pong"}.
func tlsPod(t *testing.T) (addr string, cert *x509.Certificate, setCert func()) {
	t.Helper()
	mk := func() tls.Certificate {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "benchpod-test"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"benchpod-test.local"}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	}
	cur := mk()
	// No tickets: a resumed session would carry the old certificate past rotate().
	cfg := &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cur, nil },
		SessionTicketsDisabled: true}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					if _, err := r.ReadString('\n'); err != nil {
						return
					}
					c.Write([]byte(`{"status":"ok","data":"pong"}` + "\n"))
				}
			}(c)
		}
	}()
	leaf, _ := x509.ParseCertificate(cur.Certificate[0])
	return ln.Addr().String(), leaf, func() { cur = mk() }
}

func TestTLSPinOnFirstUseThenMismatch(t *testing.T) {
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = "" }()
	addr, cert, rotate := tlsPod(t)
	ctx := context.Background()
	c := &Client{Addr: addr, TLS: TLSOn, DialTimeout: 2 * time.Second}

	if _, err := c.Command(ctx, map[string]any{"cmd": "ping"}); err != nil {
		t.Fatalf("first TLS command: %v", err)
	}
	if !c.LastDialTLS() {
		t.Fatal("LastDialTLS false after a TLS command")
	}
	p, ok := GetPin(addr)
	if !ok || p.SHA256 != Fingerprint(cert) {
		t.Fatalf("pin after first use = %+v, %v; want %s", p, ok, Fingerprint(cert))
	}
	// Same certificate: fine. The key is the TLS address, so the 8080 form finds it too.
	if _, err := c.Command(ctx, map[string]any{"cmd": "ping"}); err != nil {
		t.Fatalf("second TLS command: %v", err)
	}

	rotate()
	_, err := c.Command(ctx, map[string]any{"cmd": "ping"})
	var pm *PinMismatchError
	if !errors.As(err, &pm) {
		t.Fatalf("new certificate: err = %v, want a PinMismatchError", err)
	}
	if pm.Pinned != Fingerprint(cert) {
		t.Errorf("mismatch names pinned %s, want %s", pm.Pinned, Fingerprint(cert))
	}

	// Trusting the new one (what `benchpod lan-tls trust` does) makes it work again.
	got, err := PeerCertificate(ctx, addr)
	if err != nil || Fingerprint(got) != pm.Got {
		t.Fatalf("PeerCertificate = %v; want the new certificate %s", err, pm.Got)
	}
	if err := SetPin(addr, got); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Command(ctx, map[string]any{"cmd": "ping"}); err != nil {
		t.Fatalf("after trusting the new certificate: %v", err)
	}
	if ok, err := DeletePin(addr); !ok || err != nil {
		t.Fatalf("DeletePin = %v, %v", ok, err)
	}
	if _, ok := GetPin(addr); ok {
		t.Fatal("pin still there after DeletePin")
	}
}

func TestAutoFallsBackOnlyWithoutPin(t *testing.T) {
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = "" }()
	// A plaintext pod on 127.0.0.1:<port>; nothing on 8443 there. planDial's fallback only
	// exists for port 8080, so drive the fallback rule directly.
	p := planDial("127.0.0.1:8080", TLSAuto)
	if !p.fallback || p.tlsAddr != "127.0.0.1:8443" {
		t.Fatalf("plan = %+v", p)
	}
	if pinned(p.tlsAddr) {
		t.Fatal("pinned in an empty store")
	}
	if err := SetPinFingerprint("127.0.0.1:8080", "ab", ""); err != nil {
		t.Fatal(err)
	}
	if !pinned(p.tlsAddr) {
		t.Fatal("a pin for the pod is keyed by its TLS address")
	}
}

func TestSecondPinIsPromotedWhenThePodPresentsIt(t *testing.T) {
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = "" }()
	addr, cert, rotate := tlsPod(t)
	ctx := context.Background()
	c := &Client{Addr: addr, TLS: TLSOn, DialTimeout: 2 * time.Second}
	if _, err := c.Command(ctx, map[string]any{"cmd": "ping"}); err != nil {
		t.Fatal(err)
	}
	rotate()
	next, err := PeerCertificate(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetNextPinFingerprint(addr, Fingerprint(next)); err != nil {
		t.Fatal(err)
	}
	if p, _ := GetPin(addr); p.SHA256 != Fingerprint(cert) || p.Next != Fingerprint(next) {
		t.Fatalf("pin = %+v, want the old one kept and the new one as next", p)
	}
	if _, err := c.Command(ctx, map[string]any{"cmd": "ping"}); err != nil {
		t.Fatalf("the pod presents the second pin: %v", err)
	}
	if p, _ := GetPin(addr); p.SHA256 != Fingerprint(next) || p.Next != "" {
		t.Fatalf("pin = %+v, want the second one promoted and sha256_next dropped", p)
	}
}

func TestPinFileKeepsFieldsOfOtherWriters(t *testing.T) {
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = "" }()
	body := `{"version":1,"pods":{"10.0.0.9:8443":{"sha256":"` + strings.Repeat("a", 64) + `","tls":"1.3","sdk_note":{"x":1}}}}`
	if err := os.WriteFile(PinStorePath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetNextPinFingerprint("10.0.0.9:8443", strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	if err := SetPinFingerprint("10.0.0.9:8443", strings.Repeat("c", 64), "s"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(PinStorePath)
	if !strings.Contains(string(data), `"sdk_note"`) || !strings.Contains(string(data), `"tls": "1.3"`) {
		t.Fatalf("fields of another writer were lost:\n%s", data)
	}
}

func TestTLSDowngradeIsRefusedOnceTheVersionWasSeen(t *testing.T) {
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = "" }()
	_, cert, _ := tlsPod(t)
	if err := checkPin("10.0.0.5:8443", cert, tls.VersionTLS12); err != nil {
		t.Fatalf("first use over 1.2: %v", err)
	}
	if p, _ := GetPin("10.0.0.5:8443"); p.TLS != "" {
		t.Fatalf("tls = %q after a 1.2 handshake, want none", p.TLS)
	}
	if err := checkPin("10.0.0.5:8443", cert, tls.VersionTLS13); err != nil {
		t.Fatal(err)
	}
	if p, _ := GetPin("10.0.0.5:8443"); p.TLS != "1.3" {
		t.Fatalf("tls = %q, want 1.3", p.TLS)
	}
	var dg *TLSDowngradeError
	if err := checkPin("10.0.0.5:8443", cert, tls.VersionTLS12); !errors.As(err, &dg) {
		t.Fatalf("1.2 after 1.3: err = %v, want a TLSDowngradeError", err)
	}
}

func TestResetHandshakeIsRetriedThenNamed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepts atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			_ = c.(*net.TCPConn).SetLinger(0) // close sends a reset, like the pod's abort
			c.Close()
		}
	}()
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = "" }()
	c := &Client{Addr: ln.Addr().String(), TLS: TLSOn, DialTimeout: 2 * time.Second}
	start := time.Now()
	_, err = c.Command(context.Background(), map[string]any{"cmd": "ping"})
	var refused *TLSRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a TLSRefusedError", err)
	}
	// One and three retries. A reset that lands before connect() returns is retried by the
	// TCP dialer too, so one attempt may count twice.
	if n := accepts.Load(); n < 4 || n > 5 {
		t.Fatalf("%d connection attempts, want 4 or 5 (one and three retries)", n)
	}
	if el := time.Since(start); el < 1000*time.Millisecond || el > 3*time.Second {
		t.Fatalf("took %v, want about 1.4 s of waits (200+400+800 ms, jittered)", el)
	}
	if !strings.Contains(err.Error(), "3 TLS clients") {
		t.Fatalf("message %q does not name the cause", err)
	}
}
