package main

import (
	"runtime"
	"strings"
	"testing"
)

func withTerminal(t *testing.T) {
	saved := stdinIsTerminal
	stdinIsTerminal = func() bool { return true }
	t.Cleanup(func() { stdinIsTerminal = saved })
}

func TestPodBridgeMode(t *testing.T) {
	in := func(mode string) map[string]any { return podWifi("connected", map[string]any{"mode": mode}) }
	old := podWifi("connected", nil)
	ok := func() string { return okReply(map[string]any{"mode": "x", "restarting": true}) }
	drop := func() string { runtime.Goexit(); return "" }
	for _, tc := range []struct {
		name  string
		wifi  map[string]any
		reply func() string
		args  []string
		sent  string // the mode sent, "" for none
		want  string // in the output, or in the error when it starts with !
	}{
		{"show pod", in("pod"), nil, nil, "", "BenchPod, carries only"},
		{"show generic", in("generic"), nil, []string{"--json"}, "", `{"bridge_mode":"generic"}`},
		{"show, old firmware", old, nil, nil, "", "not reported"},
		{"to generic", in("pod"), ok, []string{"generic"}, "generic", "New mode: Generic"},
		{"to generic, JSON", in("pod"), ok, []string{"generic", "--json"}, "generic", `{"bridge_mode":"generic","changed":true,"confirmed":true}`},
		{"to pod asks", in("generic"), ok, []string{"pod"}, "", "!--yes"},
		{"to pod", in("generic"), ok, []string{"benchpod", "--yes"}, "pod", "New mode: BenchPod"},
		{"already", in("pod"), ok, []string{"pod"}, "", "Nothing to change"},
		{"already, JSON", in("pod"), ok, []string{"pod", "--json"}, "", `"changed":false`},
		{"answer lost", in("pod"), drop, []string{"generic", "--json"}, "generic", `"confirmed":false`},
		{"old bridge", old, func() string { return codeReply("BP0125", map[string]any{"fw": "0.1.9"}) }, []string{"generic"}, "generic", "!runs firmware 0.1.9"},
		{"old pod", old, func() string { return errReply("wifi_bridge: action must be update") }, []string{"generic"}, "generic", "!pod firmware 4.2.9"},
		{"busy", in("pod"), func() string { return errReply("Wi-Fi bridge: busy: an update") }, []string{"generic"}, "generic", "!busy"},
		{"no bridge", map[string]any{"state": "absent"}, nil, []string{"generic"}, "", "!wifi-bridge mode NAME"},
		{"wrong mode", in("pod"), nil, []string{testBridge, "router"}, "", "!pod or generic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod, out, err := runBridge(t, tc.wifi, tc.reply, append([]string{"mode"}, tc.args...)...)
			if want, bad := strings.CutPrefix(tc.want, "!"); bad {
				if err == nil || !strings.Contains(err.Error(), want) || out != "" {
					t.Fatalf("out %q, err %v, want %q", out, err, want)
				}
			} else if err != nil || !strings.Contains(out, want) {
				t.Fatalf("out %q, err %v, want %q", out, err, want)
			}
			sent := pod.last("wifi_bridge")
			if (sent != nil) != (tc.sent != "") || sent != nil && (sent["action"] != "mode" || sent["mode"] != tc.sent) {
				t.Fatalf("sent %v", sent)
			}
		})
	}
}

func TestStandaloneBridgeMode(t *testing.T) {
	const modes = `,"mode":"generic","undecided":false,"pod":false`
	run := func(status string, known bool, args ...string) (string, string, error) {
		t.Helper()
		f := startBridgeAPI(t, bridgeStatus(status), nil)
		if known {
			f.modes = make(chan string, 1)
		}
		out, err := bridgeCmd(t, &globalFlags{}, append([]string{"mode", testBridge}, args...)...)
		asked := ""
		if len(f.modes) > 0 {
			asked = <-f.modes
		}
		return asked, out, err
	}
	for _, st := range []string{modes, ""} { // older firmware answers too: it is generic
		if asked, out, err := run(st, true); err != nil || asked != "" || !strings.Contains(out, "Generic") {
			t.Fatalf("show: %q %q %v", asked, out, err)
		}
	}
	if asked, _, err := run(modes, true, "pod"); err == nil || asked != "" || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("no question: %q %v", asked, err)
	}
	asked, out, err := run(modes, true, "pod", "--yes")
	if err != nil || asked != "pod" {
		t.Fatalf("%q %v", asked, err)
	}
	wantAll(t, out, "New mode: BenchPod", "within a minute", "press PAIR")
	if asked, out, err = run(modes, true, "generic"); err != nil || asked != "" || !strings.Contains(out, "Nothing to change") {
		t.Fatalf("%q %q %v", asked, out, err)
	}
	if asked, _, err = run(strings.Replace(modes, "false", "true", 1), true, "generic"); err != nil || asked != "generic" {
		t.Fatalf("undecided: %q %v", asked, err)
	}
	if _, _, err = run("", false, "pod", "--yes"); err == nil || !strings.Contains(err.Error(), "wifi-bridge update "+testBridge) {
		t.Fatalf("old firmware: %v", err)
	}
	if _, _, err = run(modes, false, "pod", "--yes"); err == nil || !strings.Contains(err.Error(), "wifi-bridge update "+testBridge) {
		t.Fatalf("404: %v", err)
	}
}

func TestBridgeModeQuestion(t *testing.T) {
	withTerminal(t)
	f := startBridgeAPI(t, bridgeStatus(`,"mode":"generic"`), nil)
	f.modes = make(chan string, 1)
	for answer, want := range map[string]int{"n\n": 0, "y\n": 1} {
		var out, asked strings.Builder
		cmd := newBridgeModeCmd(&globalFlags{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{testBridge, "pod"})
		cmd.SetIn(strings.NewReader(answer))
		cmd.SetOut(&out)
		cmd.SetErr(&asked)
		err := cmd.ExecuteContext(t.Context())
		if len(f.modes) != want || (err == nil) != (want == 1) {
			t.Errorf("%q: sent %d, err %v", answer, len(f.modes), err)
		}
		wantAll(t, asked.String(), "loses its network", "Change the mode? [y/N]")
		for len(f.modes) > 0 {
			<-f.modes
		}
	}
}
