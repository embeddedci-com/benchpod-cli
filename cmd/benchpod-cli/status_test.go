package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/serverapi"
)

func TestStatusSummaryIsReadable(t *testing.T) {
	var st podStatus
	raw := `{"device":"benchpod","version":"3.8.0","board":"stm32h563","board_rev":"v3","net":"ready",
		"ip":"192.168.1.221","rssi_dbm":null,"wifi":"off","cloud":"connected","la_vccio_mv":0,
		"gateware":48,"gateware_embedded":48,"lease":{"held":true,"holder":"ci-run-42","left_s":37}}`
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	p := targetPower{}
	p.Efuse1.Enabled = true
	var out bytes.Buffer
	printStatusSummary(&out, statusSummary{
		addr: "192.168.1.221:8080", st: st, power: &p, latest: "v3.9.0",
		cloud:   &cloudState{known: true, Configured: true, State: "connected", DeviceID: "dev-1"},
		account: map[string]string{"dev-1": "bench-01"},
	})
	got := out.String()
	for _, want := range []string{
		"3.8.0 (v3.9.0 is available", "Gateware      48", "I/O voltage   not set (run `benchpod la voltage 3.3V`",
		"Supplies      5 V on, external off", "192.168.1.221 (ready), Wi-Fi off",
		"registered, connected, on your account as bench-01", "held by cloud job ci-run-42 (37 s left)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "—") {
		t.Errorf("em-dash in output:\n%s", got)
	}
}

func TestStatusCloudLine(t *testing.T) {
	st := podStatus{Cloud: "disabled"}
	if got := describeStatusCloud(st, &cloudState{known: true}, nil); !strings.Contains(got, "not registered") {
		t.Errorf("got %q", got)
	}
	c := &cloudState{known: true, Configured: true, State: "Connected", DeviceID: "x"}
	if got := describeStatusCloud(st, c, nil); got != "registered, connected" {
		t.Errorf("got %q", got)
	}
	if got := describeStatusCloud(st, c, map[string]string{}); !strings.Contains(got, "different account") {
		t.Errorf("got %q", got)
	}
	if got := describeStatusCloud(st, nil, nil); got != "disabled" {
		t.Errorf("got %q", got)
	}
}

func TestVersionLess(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"3.8.0", "v3.9.0", true}, {"v3.8.0", "3.8.0", false}, {"3.10.0", "3.9.9", false},
		{"3.8.0-rc1", "3.8.1", true}, {"dev", "3.8.0", false}, {"3.8", "3.8.1", true},
	} {
		if got := versionLess(tc.a, tc.b); got != tc.want {
			t.Errorf("versionLess(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestLoginKeepsTheEmail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	tok, err := saveTokensFromResponse(path, &serverapi.TokenResponse{AccessToken: "a", RefreshToken: "r",
		AccessExpiresIn: 60, RefreshExpiresIn: 600, UserID: "u-1", Email: "you@example.com"}, nil)
	if err != nil || tok.Who() != "you@example.com" {
		t.Fatalf("got %v %+v", err, tok)
	}
	// A refresh from an older server sends no email: keep the one we had.
	tok, err = saveTokensFromResponse(path, &serverapi.TokenResponse{AccessToken: "b", RefreshToken: "r2",
		AccessExpiresIn: 60, RefreshExpiresIn: 600}, tok)
	if err != nil || tok.Email != "you@example.com" || tok.UserID != "u-1" {
		t.Fatalf("got %v %+v", err, tok)
	}
	who, _ := currentSession("", path)
	if who != "you@example.com" {
		t.Fatalf("currentSession = %q", who)
	}
	// No email at all (old token file): the user id.
	tok, _ = saveTokensFromResponse(path, &serverapi.TokenResponse{AccessToken: "c", RefreshToken: "r3",
		AccessExpiresIn: 60, RefreshExpiresIn: 600, UserID: "u-2"}, nil)
	if tok.Who() != "u-2" {
		t.Fatalf("got %q", tok.Who())
	}
}

func TestStatusMACs(t *testing.T) {
	cases := []struct{ raw, want string }{
		{`{"version":"3.10.7"}`, ""},
		{`{"eth_mac":"02:35:c7:76:b7:9b"}`, "Ethernet 02:35:c7:76:b7:9b"},
		{`{"eth_mac":"02:35:c7:76:b7:9b","wifi_mac":null}`, "Ethernet 02:35:c7:76:b7:9b, Wi-Fi not known yet (`benchpod scan-wifi` tells it)"},
		{`{"eth_mac":"02:35:c7:76:b7:9b","wifi_mac":"7c:e8:b1:c5:ca:6c"}`, "Ethernet 02:35:c7:76:b7:9b, Wi-Fi 7c:e8:b1:c5:ca:6c"},
	}
	for _, c := range cases {
		var st podStatus
		if err := json.Unmarshal([]byte(c.raw), &st); err != nil {
			t.Fatal(err)
		}
		if got := describeMACs(st); got != c.want {
			t.Errorf("%s: got %q, want %q", c.raw, got, c.want)
		}
	}
	var st podStatus
	_ = json.Unmarshal([]byte(`{"version":"3.10.8","eth_mac":"02:35:c7:76:b7:9b","wifi_mac":"7c:e8:b1:c5:ca:6c"}`), &st)
	var b bytes.Buffer
	printStatusSummary(&b, statusSummary{addr: "192.168.1.150:8080", st: st})
	if !strings.Contains(b.String(), "  MAC           Ethernet 02:35:c7:76:b7:9b, Wi-Fi 7c:e8:b1:c5:ca:6c\n") {
		t.Fatalf("summary:\n%s", b.String())
	}
}

// A two-board pod whose board and module use different flat-cable pinouts keeps its DAC off:
// status says so (status.module.dac_pinout_ok false).
func TestStatusShowsADACPinoutMismatch(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"version":"4.0.0","module":{"present":true,"dac_pinout_ok":false}}`: true,
		`{"version":"4.0.0","module":{"present":true,"dac_pinout_ok":true}}`:  false,
		`{"version":"4.0.0"}`: false,
	} {
		var st podStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		printStatusSummary(&out, statusSummary{addr: "pod", st: st})
		if got := strings.Contains(out.String(), "DAC           off: board/module pinout mismatch"); got != want {
			t.Errorf("%s:\n%s", raw, out.String())
		}
	}
}

func TestDescribeSupplies(t *testing.T) {
	var old targetPower
	if err := json.Unmarshal([]byte(`{"efuse1":{"enabled":true},"efuse2":{"enabled":false,"fault":true}}`), &old); err != nil {
		t.Fatal(err)
	}
	if got, want := describeTargetPower(old), "5 V on, external FAULT"; got != want {
		t.Errorf("efuse keys: %q, want %q", got, want)
	}
	// Both on is what a pod reports when its active wiring profile enables both.
	for on1v8, want := range map[string]string{
		"false": "5 V off, external off, 3.3 V on, 1.8 V off",
		"true":  "5 V off, external off, 3.3 V on, 1.8 V on",
	} {
		var p targetPower
		if err := json.Unmarshal([]byte(`{"efuse1":{"enabled":false},"efuse2":{"enabled":false},"supplies":{"5v":{"enabled":false},"external":{"enabled":false},"3v3":{"enabled":true},"1v8":{"enabled":`+on1v8+`}}}`), &p); err != nil {
			t.Fatal(err)
		}
		if got := describeTargetPower(p); got != want {
			t.Errorf("supplies = %q, want %q", got, want)
		}
	}
}

func TestCIWiringSupply(t *testing.T) {
	for _, tc := range []struct {
		raw    map[string]any
		supply string
		rail   int
	}{
		{map[string]any{"supply": "3v3"}, "3v3", 1},
		{map[string]any{"supply": "1v8"}, "1v8", 1},
		{map[string]any{"supply": "external", "efuse": float64(2)}, "external", 2},
		{map[string]any{"efuse": float64(2)}, "external", 2},
		{map[string]any{"efuse": float64(1)}, "5v", 1},
		{map[string]any{"supply": "j1_3v3"}, "5v", 1},
		{nil, "5v", 1},
	} {
		w := &ciWiring{Raw: tc.raw}
		if got := w.supply(); got != tc.supply {
			t.Errorf("%v: supply = %q, want %q", tc.raw, got, tc.supply)
		}
		if got := w.rail(); got != tc.rail {
			t.Errorf("%v: rail = %d, want %d", tc.raw, got, tc.rail)
		}
	}
}
