package main

import (
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
)

// podWifi is a wifi_status reply through a healthy bridge; change overrides the bridge's fields.
func podWifi(state string, change map[string]any) map[string]any {
	b := map[string]any{"mac": "24:0a:c4:00:00:03", "fw": "0.1.9", "hw": "", "paired": true, "genuine": true,
		"problem": nil, "rssi_dbm": nil, "channel": nil}
	for k, v := range change {
		b[k] = v
	}
	return map[string]any{"state": state, "configured": state != "unconfigured", "connected": state == "connected",
		"ssid": "lab", "via": "wifi-bridge", "bridge": b}
}

// runBridge runs `wifi-bridge args` against a pod with this wifi_status; reboot answers the restart.
func runBridge(t *testing.T, wifi map[string]any, reboot func() string, args ...string) (*jsonPod, string, error) {
	t.Helper()
	pod, addr := startJSONPod(t, func(req map[string]any) string {
		switch req["cmd"] {
		case "wifi_status":
			return okReply(wifi)
		case "wifi_bridge":
			return reboot()
		case "status":
			return okReply(map[string]any{"api": 2, "min_client_api": 2})
		}
		return codeReply("BP0002", map[string]any{"cmd": req["cmd"]})
	})
	out, err := bridgeCmd(t, &globalFlags{connection: addr}, args...)
	return pod, out, err
}

func bridgeCmd(t *testing.T, g *globalFlags, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := newBridgeCmd(g)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func wantAll(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q:\n%s", w, got)
		}
	}
}

func TestPodBridgeStatus(t *testing.T) {
	const paired2 = "the bridge is paired with another pod: press PAIR on the bridge"
	noCert := "the Wi-Fi bridge has no identity certificate: it is not a genuine BenchPod bridge, or it needs provisioning"
	for _, tc := range []struct {
		name string
		wifi map[string]any
		want []string
	}{
		{"connected", podWifi("connected", map[string]any{"rssi_dbm": -52, "channel": 6}),
			[]string{"BenchPod, carries only", "State:    connected", "lab", "-52 dBm, channel 6", "24:0a:c4:00:00:03", "firmware 0.1.9, genuine", "set-wifi"}},
		{"no network", podWifi("unconfigured", nil), []string{"no network set", "Signal:   -", "Next:     benchpod set-wifi"}},
		{"wrong password", podWifi("auth-failed", nil), []string{"wrong password", "Next:     benchpod set-wifi"}},
		{"out of reach", podWifi("no-ap", nil), []string{"does not see", "scan-wifi"}},
		{"joining", podWifi("joining", nil), []string{"joining the network", "status again"}},
		{"new state", podWifi("dozing", nil), []string{"State:    dozing"}},
		{"another pod's", podWifi("connected", map[string]any{"paired": false, "genuine": false, "problem": paired2}),
			[]string{"not confirmed as genuine", "Problem:  " + paired2, "Next:     press PAIR"}},
		{"another pod's, 0.1.10", podWifi("connected", map[string]any{"paired": false, "genuine": false,
			"problem": "the bridge is paired with another pod: hold PAIR there for 10 s"}),
			[]string{"Next:     hold PAIR on the bridge for 10 seconds"}},
		{"no certificate", podWifi("unconfigured", map[string]any{"genuine": false, "problem": noCert}), []string{noCert, "contact EmbeddedCI"}},
		{"forged", podWifi("unconfigured", map[string]any{"genuine": false, "problem": "the Wi-Fi bridge's identity check failed: not a genuine BenchPod bridge"}),
			[]string{"do not use this bridge"}},
		{"checking", podWifi("connected", map[string]any{"genuine": false, "problem": "checking the Wi-Fi bridge's identity"}), []string{"wait a few seconds"}},
		{"other problem", podWifi("connected", map[string]any{"problem": "the bridge sent a bad public key"}), []string{"wifi-bridge restart"}},
		{"not paired yet", podWifi("unconfigured", map[string]any{"paired": false}), []string{"pairs with it by itself"}},
		{"generic", podWifi("connected", map[string]any{"mode": "generic"}), []string{"Generic, serves every device", "wifi-bridge mode"}},
		{"phone setup", podWifi("unconfigured", map[string]any{"mode": "pod", "setup": true}), []string{"BenchPod, carries", "phone setup is open", "QR code"}},
		{"EMC build", podWifi("unconfigured", map[string]any{"fw": "0.1.9-emc"}), []string{"EMC test build", "hold PAIR"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, out, err := runBridge(t, tc.wifi, nil, "status")
			if err != nil {
				t.Fatal(err)
			}
			wantAll(t, out, tc.want...)
		})
	}

	_, out, err := runBridge(t, podWifi("no-ap", nil), nil, "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, `"mode":"pod"`, `"state":"no-ap"`, `"connected":false`, `"ssid":"lab"`, `"rssi_dbm":null`,
		`"version":"0.1.9"`, `"genuine":true`, `"next":"benchpod scan-wifi`)
	if strings.Contains(out, "problem") {
		t.Errorf("problem without one: %s", out)
	}
}

func TestPodWithoutBridge(t *testing.T) {
	for _, sub := range []string{"status", "restart"} {
		pod, out, err := runBridge(t, map[string]any{"state": "absent"}, nil, sub)
		if err == nil || out != "" {
			t.Fatalf("%s: out %q, err %v", sub, out, err)
		}
		wantAll(t, err.Error(), "not connected, or has no power", "standalone", "benchpod discover", "wifi-bridge status NAME")
		if pod.last("wifi_bridge") != nil {
			t.Errorf("%s: sent a command to no bridge", sub)
		}
	}
	_, _, err := runBridge(t, map[string]any{"state": "connected", "bridge_ignored": true}, nil, "status")
	if err == nil || !strings.Contains(err.Error(), "built-in Wi-Fi") || !strings.Contains(err.Error(), "clear-wifi") {
		t.Errorf("ignored bridge: %v", err)
	}
}

// For a program, no bridge is an answer, not a failure.
func TestPodWithoutBridgeJSON(t *testing.T) {
	for _, tc := range []struct {
		wifi map[string]any
		want string
	}{
		{map[string]any{"state": "absent"}, `"state":"absent"}`},
		{map[string]any{"state": "disabled"}, `"state":"disabled","builtin":true}`},
		{map[string]any{"state": "connected", "bridge_ignored": true}, `"state":"connected","builtin":true,"bridge_ignored":true}`},
	} {
		_, out, err := runBridge(t, tc.wifi, nil, "status", "--json")
		if err != nil || !strings.HasPrefix(out, `{"mode":"none","pod":"127.0.0.1`) || !strings.HasSuffix(out, tc.want+"\n") {
			t.Errorf("out %q, err %v, want %s", out, err, tc.want)
		}
	}
	if _, err := bridgeCmd(t, &globalFlags{connection: "127.0.0.1:1"}, "status", "--json"); err == nil {
		t.Error("an unreachable pod is not \"no bridge\"")
	}
}

func TestBridgeRestart(t *testing.T) {
	ok := func() string { return okReply(map[string]any{"rebooting": true}) }
	drop := func() string { runtime.Goexit(); return "" } // closes the connection without an answer
	up := podWifi("connected", nil)

	pod, out, err := runBridge(t, up, ok, "restart")
	if err != nil || pod.last("wifi_bridge")["action"] != "reboot" {
		t.Fatalf("sent %v, err %v", pod.last("wifi_bridge"), err)
	}
	wantAll(t, out, "restarts now", "offline for some seconds", "wifi-bridge status")
	if _, out, err = runBridge(t, up, ok, "restart", "--json"); err != nil || out != "{\"confirmed\":true,\"sent\":true}\n" {
		t.Fatalf("out %q, err %v", out, err)
	}

	// The answer got lost with the link that the bridge carries: sent, and said so.
	if _, out, err = runBridge(t, up, drop, "restart"); err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "Restart sent", "before the answer")
	if _, out, err = runBridge(t, up, drop, "restart", "--json"); err != nil || out != "{\"confirmed\":false,\"sent\":true}\n" {
		t.Fatalf("out %q, err %v", out, err)
	}

	// Over USB the bridge does not carry the link, so a lost answer is a failure.
	saved := usbLinkNet
	usbLinkNet = &net.IPNet{IP: net.IPv4(127, 0, 0, 0), Mask: net.CIDRMask(8, 32)}
	_, out, err = runBridge(t, up, drop, "restart")
	usbLinkNet = saved
	if err == nil || out != "" {
		t.Fatalf("over USB: out %q, err %v", out, err)
	}

	_, _, err = runBridge(t, up, func() string { return errReply("Wi-Fi bridge: no answer from the Wi-Fi bridge") }, "restart")
	if err == nil || !strings.Contains(err.Error(), "no answer from the Wi-Fi bridge") {
		t.Fatalf("refused: %v", err)
	}
	if pod, _, err = runBridge(t, up, ok, "restart", testBridge); err == nil || !strings.Contains(err.Error(), "plug it back in") || len(pod.cmds()) != 0 {
		t.Fatalf("with a name: %v", err)
	}
}

func TestStandaloneBridgeStatus(t *testing.T) {
	startBridgeAPI(t, bridgeStatus(`,"ethernet":true`), nil)
	out, err := bridgeCmd(t, &globalFlags{}, "status", testBridge)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "Mode: Generic (standalone)", testBridge+"  0.1.9", "slot=ota_0", "ethernet=true")
	out, err = bridgeCmd(t, &globalFlags{}, "status", testBridge, "--json")
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, `"mode":"standalone"`, `"bridge_mode":"generic"`, `"version":"0.1.9"`, `"ethernet":true`)
}

func TestBridgeUpdateMissingFile(t *testing.T) {
	startBridgeAPI(t, bridgeStatus(""), nil)
	_, err := bridgeCmd(t, &globalFlags{}, "update", testBridge, "no-such-image.bpu")
	if err == nil || !strings.Contains(err.Error(), "no-such-image.bpu") || strings.Contains(err.Error(), "pair") {
		t.Errorf("err %v", err)
	}
}

// A computer that the bridge does not know, or that has no credentials, reads which command helps.
func TestStandaloneBridgeNotPaired(t *testing.T) {
	f := startBridgeAPI(t, "", nil)
	pairCmd := "benchpod wifi-bridge pair " + testBridge
	f.forbid.Store(true)
	for _, args := range [][]string{{"status", testBridge}, {"reset", testBridge, "--yes"}} {
		if _, err := bridgeCmd(t, &globalFlags{}, args...); err == nil || !strings.Contains(err.Error(), pairCmd) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if _, err := bridgeCmd(t, &globalFlags{}, "unpair", testBridge); err == nil || !strings.Contains(err.Error(), "unpair --local-only "+testBridge) {
		t.Errorf("unpair: %v", err)
	}
	for _, p := range f.profiles {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"status", testBridge}, {"reset", testBridge, "--yes"}} {
		if _, err := bridgeCmd(t, &globalFlags{}, args...); err == nil || !strings.Contains(err.Error(), pairCmd) {
			t.Errorf("no credentials, %v: %v", args, err)
		}
	}
}
