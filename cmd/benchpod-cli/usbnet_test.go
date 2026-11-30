package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
)

func withUSBNet(t *testing.T, u serialconsole.USBNet, uerr, dialErr error) *[]string {
	t.Helper()
	var dialed []string
	oldNet, oldDial, oldPing, oldNote := usbNetwork, dialUSBPod, pingLANPod, usbNote
	usbNetwork = func(*globalFlags, string) (serialconsole.USBNet, error) { return u, uerr }
	dialUSBPod = func(addr string) error { dialed = append(dialed, addr); return dialErr }
	pingLANPod = func(addr string) error { dialed = append(dialed, addr); return dialErr }
	usbNote = io.Discard
	t.Cleanup(func() { usbNetwork, dialUSBPod, pingLANPod, usbNote = oldNet, oldDial, oldPing, oldNote })
	return &dialed
}

// Firmware 3.9.0 with Wi-Fi configured: no USB network, so the pod's network address.
func TestNetworkTargetFallsBackToThePodsNetworkAddress(t *testing.T) {
	var note bytes.Buffer
	withUSBNet(t, serialconsole.USBNet{PodIP: "10.237.8.85", HostIP: "10.237.8.86", LANIP: "192.168.1.221"}, nil, nil)
	usbNote = &note
	spec, err := (&globalFlags{connection: "usb"}).networkTarget("la voltage")
	if err != nil || spec.Addr != "192.168.1.221:8080" {
		t.Fatalf("spec %+v err %v", spec, err)
	}
	if !strings.Contains(note.String(), "192.168.1.221:8080") || !strings.Contains(note.String(), "Wi-Fi is configured") {
		t.Fatalf("note %q", note.String())
	}
	// The network address does not answer either (no route, or the external LAN policy is off).
	withUSBNet(t, serialconsole.USBNet{PodIP: "10.237.8.85", LANIP: "192.168.1.221"}, nil, errors.New("refused"))
	_, err = (&globalFlags{connection: "usb"}).networkTarget("la voltage")
	if err == nil || !strings.Contains(err.Error(), "192.168.1.221:8080") || !strings.Contains(err.Error(), "clear-wifi") ||
		!strings.Contains(err.Error(), "policy") {
		t.Fatalf("err = %v", err)
	}
}

func TestNetworkTargetUsesTheUSBNetworkAdapter(t *testing.T) {
	dialed := withUSBNet(t, serialconsole.USBNet{On: true, Link: true, PodIP: "10.237.8.85", HostIP: "10.237.8.86"}, nil, nil)
	for _, conn := range []string{"usb", "/dev/cu.usbmodem1"} {
		g := &globalFlags{connection: conn}
		spec, err := g.networkTarget("capture")
		if err != nil {
			t.Fatalf("%s: %v", conn, err)
		}
		if !spec.IsNetwork() || spec.Addr != "10.237.8.85:8080" {
			t.Fatalf("%s: spec = %+v, want the network transport on 10.237.8.85:8080", conn, spec)
		}
	}
	if len(*dialed) != 2 {
		t.Fatalf("dialed %v, want the pod checked once per resolve", *dialed)
	}
}

func TestNetworkTargetLeavesOtherConnectionsAlone(t *testing.T) {
	withUSBNet(t, serialconsole.USBNet{}, errors.New("must not be asked"), nil)
	for conn, network := range map[string]bool{"192.168.1.5": true, "embeddedci:bench-1": false} {
		g := &globalFlags{connection: conn}
		spec, err := g.networkTarget("capture")
		if err != nil || spec.IsNetwork() != network {
			t.Fatalf("%s: spec %+v err %v", conn, spec, err)
		}
	}
}

func TestNetworkTargetSaysWhyUSBNetworkIsUnavailable(t *testing.T) {
	cases := []struct {
		name    string
		u       serialconsole.USBNet
		uerr    error
		dialErr error
		want    string
	}{
		{"old firmware", serialconsole.USBNet{}, serialconsole.ErrNoUSBNet, nil, "3.9.0"},
		{"wifi configured", serialconsole.USBNet{PodIP: "10.237.8.85", HostIP: "10.237.8.86"}, nil, nil, "clear-wifi"},
		{"link down", serialconsole.USBNet{On: true, PodIP: "10.237.8.85", HostIP: "10.237.8.86"}, nil, nil, "usb-reattach"},
		{"no answer", serialconsole.USBNet{On: true, Link: true, PodIP: "10.237.8.85", HostIP: "10.237.8.86"}, nil, errors.New("timeout"), "10.237.8.86"},
		{"no console", serialconsole.USBNet{}, errors.New("no pod found"), nil, "no pod found"},
	}
	for _, c := range cases {
		withUSBNet(t, c.u, c.uerr, c.dialErr)
		g := &globalFlags{connection: "usb"}
		_, err := g.networkTarget("capture")
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "benchpod discover") {
			t.Errorf("%s: err = %v, want it to mention %q and the discover way out", c.name, err, c.want)
		}
	}
}

func TestPreferredPodIPPicksTheUSBLink(t *testing.T) {
	lan, usb := net.ParseIP("192.168.1.221"), net.ParseIP("10.237.8.85")
	if got := preferredPodIP([]net.IP{lan, usb}); !got.Equal(usb) {
		t.Fatalf("got %v, want the USB link address", got)
	}
	if got := preferredPodIP([]net.IP{lan}); !got.Equal(lan) {
		t.Fatalf("got %v, want the LAN address when there is no USB link", got)
	}
	if preferredPodIP(nil) != nil {
		t.Fatal("no addresses: want nil")
	}
}

func TestDescribeUSBWarnsAboutDefaultPower(t *testing.T) {
	ma := 500
	got := describeUSB(podUSB{Net: true, Link: true, IP: "10.237.8.85", HostIP: "10.237.8.86", Source: "default", SourceMA: &ma})
	if !strings.Contains(got, "10.237.8.85") || !strings.Contains(got, "500 mA") || !strings.Contains(got, "1.5 A") {
		t.Fatalf("got %q", got)
	}
	if got := describeUSB(podUSB{Net: true, Source: "3.0A"}); strings.Contains(got, "500 mA") || !strings.Contains(got, "power 3.0A") {
		t.Fatalf("3.0A: %q", got)
	}
	if got := describeUSB(podUSB{Net: false}); !strings.Contains(got, "Wi-Fi") {
		t.Fatalf("off: %q", got)
	}
}

func TestDescribePowerDraw(t *testing.T) {
	total := 373300
	d := powerDraw{Internal: powerRail{OK: true, BusMV: 5008, CurrentUA: 142300}, External: powerRail{OK: true}}
	d.Pod = &podPower{powerRail: powerRail{OK: true, BusMV: 5012, CurrentUA: 231000}, TotalUA: &total}
	tp := &targetPower{}
	tp.Efuse1.Enabled = true
	got := describePowerDraw(d, tp)
	for _, want := range []string{"5 V supply 142 mA", "pod 231 mA", "total from USB 373 mA"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "external") {
		t.Errorf("an off supply is listed: %q", got)
	}
	// The supplies map wins over the legacy keys.
	d2 := powerDraw{Supplies: map[string]powerRail{"external": {OK: true, BusMV: 12000, CurrentUA: 50000}}}
	tp2 := &targetPower{Supplies: map[string]supplyState{"external": {Enabled: true}}}
	if got := describePowerDraw(d2, tp2); got != "external supply 50 mA at 12 V" {
		t.Errorf("supplies map: %q", got)
	}
	if got := describePowerDraw(powerDraw{}, nil); got != "" {
		t.Errorf("nothing readable: %q", got)
	}
}

// The CA and proxy may change only over the USB link itself, never over the LAN fallback.
func TestUSBLinkAddrNeverFallsBackToTheLAN(t *testing.T) {
	withUSBNet(t, serialconsole.USBNet{On: true, Link: true, PodIP: "10.237.8.85", HostIP: "10.237.8.86", LANIP: "192.168.1.221"}, nil, nil)
	if got := (&globalFlags{connection: "usb"}).usbLinkAddr("", ""); got != "10.237.8.85:8080" {
		t.Fatalf("up: %q", got)
	}
	withUSBNet(t, serialconsole.USBNet{PodIP: "10.237.8.85", LANIP: "192.168.1.221"}, nil, nil) // Wi-Fi set
	if got := (&globalFlags{connection: "usb"}).usbLinkAddr("", ""); got != "" {
		t.Fatalf("USB networking off: %q, want none (the console instead)", got)
	}
	g := &globalFlags{connection: "usb", usbAddr: "192.168.1.221:8080"} // networkTarget took the LAN
	if got := g.usbLinkAddr("", ""); got != "" {
		t.Fatalf("LAN fallback used for the CA/proxy: %q", got)
	}
}

// A network command over `usb` takes the pod's USB link from this computer's own interface, with
// no console: Linux users outside the dialout group cannot open the console device.
func TestNetworkTargetUsesTheLocalUSBLinkWithoutTheConsole(t *testing.T) {
	old := localUSBPod
	t.Cleanup(func() { localUSBPod = old })
	var asked string
	localUSBPod = func(pod string) string { asked = pod; return "10.237.8.85:8080" }
	consoleUsed := false
	oldNet := usbNetwork
	t.Cleanup(func() { usbNetwork = oldNet })
	usbNetwork = func(*globalFlags, string) (serialconsole.USBNet, error) {
		consoleUsed = true
		return serialconsole.USBNet{}, errors.New("permission denied")
	}
	got, err := (&globalFlags{connection: "usb:benchpod-baea06"}).networkTarget("capture")
	if err != nil || !got.IsNetwork() || got.Addr != "10.237.8.85:8080" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if consoleUsed || asked != "baea06" && asked != "benchpod-baea06" {
		t.Fatalf("console used %v, pod asked %q", consoleUsed, asked)
	}
	if got := (&globalFlags{connection: "usb"}).usbLinkAddr("", ""); got != "10.237.8.85:8080" {
		t.Fatalf("CA/proxy link: %q", got)
	}
	// An explicit console device names that pod: no guessing from the interfaces.
	localUSBPod = func(string) string { t.Fatal("local link used for an explicit device"); return "" }
	if _, err := (&globalFlags{connection: "/dev/ttyACM0"}).networkTarget("capture"); err == nil {
		t.Fatal("want the console's error")
	}
}

func TestDescribeInputAlert(t *testing.T) {
	if got := describeInputAlert(inputAlert{LimitMV: 4500}); got != "" {
		t.Errorf("no dips: %q", got)
	}
	minMV, ago := 4310, 42
	got := describeInputAlert(inputAlert{LimitMV: 4500, Events: 2, MinMV: &minMV, LastSAgo: &ago})
	for _, want := range []string{"dipped below 4.5 V 2 time(s)", "lowest 4.31 V", "last 42 s ago", "stronger USB-C supply"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	got = describeInputAlert(inputAlert{LimitMV: 4500, Active: true, Events: 1, BeforeBoot: true})
	for _, want := range []string{"below 4.5 V now", "before the last restart"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	var d powerDraw
	if err := json.Unmarshal([]byte(`{"pod":{"ok":true,"bus_mv":5000,"current_ua":1,"input_alert":`+
		`{"limit_mv":4500,"active":false,"events":0,"before_boot":true,"min_mv":null,"last_s_ago":null}}}`), &d); err != nil {
		t.Fatal(err)
	}
	if d.Pod == nil || d.Pod.InputAlert == nil || !d.Pod.InputAlert.BeforeBoot || d.Pod.InputAlert.MinMV != nil {
		t.Errorf("parse: %+v", d.Pod)
	}
}
