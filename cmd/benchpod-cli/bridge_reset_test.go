package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/bridge"
)

const testBridge = "benchpod-bridge-abcdef"

// fakeBridgeAPI is a standalone bridge's HTTPS API, paired with this computer under its name and its
// address. reset answers POST /v1/reset; nil is firmware without it.
type fakeBridgeAPI struct {
	mu       sync.Mutex
	resets   int
	profiles []string    // this bridge's
	other    string      // another bridge's
	modes    chan string // what POST /v1/mode/ got; nil: firmware without it
	forbid   atomic.Bool // the bridge does not know this computer
}

func startBridgeAPI(t *testing.T, status string, reset http.HandlerFunc) *fakeBridgeAPI {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	f := &fakeBridgeAPI{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) != 1 {
			t.Error("no client certificate")
		}
		io.WriteString(w, status)
	})
	if reset != nil {
		mux.HandleFunc("POST /v1/reset", func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.resets++
			f.mu.Unlock()
			reset(w, r)
		})
	}
	mux.HandleFunc("POST /v1/mode/{mode}", func(w http.ResponseWriter, r *http.Request) {
		if f.modes == nil {
			http.NotFound(w, r)
			return
		}
		f.modes <- r.PathValue("mode")
		io.WriteString(w, "switching")
	})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.forbid.Load() {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "Not paired")
			return
		}
		mux.ServeHTTP(w, r)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	enc := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	dir := filepath.Join(home, ".config", "benchpod-cli", "bridges")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(file, dns string) string {
		raw, _ := json.Marshal(bridge.Profile{Name: dns, Server: enc("CERTIFICATE", srv.Certificate().Raw),
			Client: enc("CERTIFICATE", der), Key: enc("EC PRIVATE KEY", secret)})
		path := filepath.Join(dir, file+".json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// httptest's certificate is for example.com.
	f.profiles = []string{write(testBridge, "example.com"), write("192.168.1.9", "example.com")}
	f.other = write("benchpod-bridge-111111", "benchpod-bridge-111111.local")

	saved := bridgeAddr
	bridgeAddr = func(context.Context, string) (string, string, error) {
		return srv.Listener.Addr().String(), testBridge, nil
	}
	t.Cleanup(func() { bridgeAddr = saved })
	return f
}

func (f *fakeBridgeAPI) check(t *testing.T, resets int, paired bool) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.resets != resets {
		t.Errorf("%d resets, want %d", f.resets, resets)
	}
	for _, p := range f.profiles {
		if _, err := os.Stat(p); (err == nil) != paired {
			t.Errorf("%s: %v, want it kept: %t", filepath.Base(p), err, paired)
		}
	}
	if _, err := os.Stat(f.other); err != nil {
		t.Error("another bridge's credentials are gone")
	}
}

// bridgeReset runs the command with `answer` typed at its question.
func bridgeReset(t *testing.T, g *globalFlags, answer string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	saved := stdinIsTerminal
	stdinIsTerminal = func() bool { return answer != "" }
	defer func() { stdinIsTerminal = saved }()
	var out, errOut strings.Builder
	cmd := newBridgeResetCmd(g)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true // as the root command does
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(answer))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err = cmd.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

func bridgeStatus(extra string) string {
	return `{"version":"0.1.9","slot":"ota_0","elf_sha256":"` + strings.Repeat("0", 64) + `"` + extra + `}`
}

func resetOK(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "reset") }

func TestBridgeResetStandalone(t *testing.T) {
	f := startBridgeAPI(t, bridgeStatus(`,"reset":true`), resetOK)
	out, asked, err := bridgeReset(t, &globalFlags{}, "n\n", testBridge)
	if err == nil || !strings.Contains(err.Error(), "cancelled") || out != "" {
		t.Fatalf("out %q, err %v", out, err)
	}
	for _, want := range []string{testBridge, "Wi-Fi network and password", "standalone setup", "pairing", "keeps firmware 0.1.9"} {
		if !strings.Contains(asked, want) {
			t.Errorf("question lacks %q:\n%s", want, asked)
		}
	}
	f.check(t, 0, true)

	if _, _, err = bridgeReset(t, &globalFlags{}, "", testBridge); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("without a terminal: %v", err)
	}
	f.check(t, 0, true)

	out, _, err = bridgeReset(t, &globalFlags{}, "y\n", testBridge)
	if err != nil || !strings.Contains(out, "set-wifi") || !strings.Contains(out, "setup network") {
		t.Fatalf("out %q, err %v", out, err)
	}
	f.check(t, 1, false)
}

func TestBridgeResetYesJSON(t *testing.T) {
	f := startBridgeAPI(t, bridgeStatus(`,"reset":true`), resetOK)
	out, asked, err := bridgeReset(t, &globalFlags{}, "", testBridge, "--yes", "--json")
	if err != nil || out != "{\"reset\":true}\n" || asked != "" {
		t.Fatalf("out %q, asked %q, err %v", out, asked, err)
	}
	f.check(t, 1, false)
}

// Whatever stops a reset, the credentials stay, and the user reads why.
func TestBridgeResetFailures(t *testing.T) {
	ready := bridgeStatus(`,"reset":true`)
	for _, tc := range []struct {
		name, status string
		reset        http.HandlerFunc
		resets       int
		want         string
	}{
		{"old firmware", bridgeStatus(""), nil, 0, "wifi-bridge update " + testBridge},
		{"no such endpoint", ready, nil, 0, "wifi-bridge update " + testBridge},
		{"on trial", bridgeStatus(`,"reset":true,"pending":true`), resetOK, 0, "two minutes"},
		{"refused", ready, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "Storage error", 500) }, 1, "did not reset"},
		{"no answer", ready, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, 1, "may or may not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startBridgeAPI(t, tc.status, tc.reset)
			_, _, err := bridgeReset(t, &globalFlags{}, "", testBridge, "--yes")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			f.check(t, tc.resets, true)
		})
	}
}

func TestBridgeResetThroughPod(t *testing.T) {
	bridgeInfo := map[string]any{"state": "connected", "via": "wifi-bridge", "bridge": map[string]any{"paired": true}}
	for _, tc := range []struct {
		name, answer string
		wifi         map[string]any
		reply        string
		sent         bool
		want         string // in the error; "" for success
	}{
		{"yes", "yes\n", bridgeInfo, okReply(map[string]any{"factory_reset": true}), true, ""},
		{"no", "\n", bridgeInfo, "", false, "cancelled"},
		{"no bridge", "y\n", map[string]any{"state": "disabled"}, "", false, "wifi-bridge reset NAME"},
		{"refused", "y\n", bridgeInfo, errReply("Wi-Fi bridge: no reply"), true, "Wi-Fi bridge: no reply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod, addr := startJSONPod(t, func(req map[string]any) string {
				switch req["cmd"] {
				case "wifi_status":
					return okReply(tc.wifi)
				case "wifi_bridge":
					return tc.reply
				case "status":
					return okReply(map[string]any{"api": 2, "min_client_api": 2})
				}
				return codeReply("BP0002", map[string]any{"cmd": req["cmd"]})
			})
			out, _, err := bridgeReset(t, &globalFlags{connection: addr}, tc.answer)
			if tc.want == "" && (err != nil || !strings.Contains(out, "set-wifi")) {
				t.Fatalf("out %q, err %v", out, err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			sent := pod.last("wifi_bridge")
			if (sent != nil) != tc.sent || (tc.sent && sent["action"] != "factory_reset") {
				t.Fatalf("sent %v", sent)
			}
		})
	}
}
