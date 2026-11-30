package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/embeddedci-com/benchpod-cli/internal/features"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// ── status ───────────────────────────────────────────────────────────────────

func newStatusCmd(g *globalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the pod's firmware, I/O voltage, target power, network and cloud state",
		Long: "Show a short summary of the pod: firmware and gateware version (and whether a\n" +
			"newer firmware release exists), the board I/O (LA) voltage, target power, the\n" +
			"network address, whether it is registered with embeddedci.com and, when this\n" +
			"machine is signed in, whether it is on your account, and a cloud job's lease.\n\n" +
			"--json prints the pod's raw `status` reply instead (network and embeddedci.com).\n" +
			"Over USB (--connection usb) it asks over the pod's USB network adapter when that is\n" +
			"up, else it prints the console's `status` text. With\n" +
			"--connection embeddedci:<name> it asks the pod through embeddedci.com.",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			spec, err := g.resolveTarget()
			if err != nil {
				return err
			}
			if spec.IsSerial() {
				// The full status over the pod's USB network adapter when it is up; else the console's.
				if _, err := g.networkTarget("status"); err != nil {
					return runStatusSerial(g, spec.Device)
				}
			}

			ctx, cancel, pod, err := g.podClient("status", 30*time.Second)
			if err != nil {
				return err
			}
			defer cancel()

			// "caps":false: firmware after 3.10.10 then sends features_rev and local_lease (the
			// pod's own lease) instead of the frozen caps list; older firmware ignores it.
			data, err := pod.client.Command(ctx, features.StatusRequest())
			if err != nil {
				return fmt.Errorf("status: %w", err)
			}
			if upd := tcpclient.CheckPodAPI(data); upd != nil {
				// Shown, not refused: status is how the user finds out (see allowsAnyPodAPI).
				log.Printf("Warning: %v", upd)
			}
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return fmt.Errorf("status: open output: %w", err)
			}
			defer closeOut()
			if asJSON {
				printJSON(out, data)
				return nil
			}
			var st podStatus
			if err := json.Unmarshal(data, &st); err != nil {
				printJSON(out, data) // not the shape we know: show it as it is
				return nil
			}
			where := pod.where()
			if c, ok := pod.client.(*tcpclient.Client); ok && c.LastDialTLS() {
				where += " over TLS"
			}
			sum := statusSummary{addr: where, st: st, cloudID: pod.deviceID}
			gatherStatusExtras(ctx, pod.client, &sum)
			printStatusSummary(out, sum)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the pod's raw status JSON instead of the summary")
	return cmd
}

// runStatusSerial runs the firmware's `status` command over the USB serial
// console and prints its (plain-text) output.
func runStatusSerial(g *globalFlags, device string) error {
	console, _, ctx, cancel, err := g.openSerialConsole(device, g.effectiveTimeout(15*time.Second))
	if err != nil {
		return err
	}
	defer cancel()
	defer console.Close()

	text, err := console.Status(ctx)
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	out, closeOut, err := resolveOutput(g.outputFilename)
	if err != nil {
		return fmt.Errorf("status: open output: %w", err)
	}
	defer closeOut()
	fmt.Fprintln(out, text)
	return nil
}

// podStatus is the part of the firmware's `status` reply the summary shows.
type podStatus struct {
	Version          string  `json:"version"`
	Board            string  `json:"board"`
	BoardRev         string  `json:"board_rev"`
	Net              string  `json:"net"`
	IP               string  `json:"ip"`
	RSSI             *int    `json:"rssi_dbm"`
	Wifi             string  `json:"wifi"`
	Cloud            string  `json:"cloud"`
	LAVccioMV        int     `json:"la_vccio_mv"`
	Gateware         int     `json:"gateware"`
	GatewareEmbedded int     `json:"gateware_embedded"`
	SafeMode         bool    `json:"safe_mode"`
	SafeReason       string  `json:"safe_reason"`
	USB              *podUSB `json:"usb"` // firmware 3.9.0+
	// Module is the analog module of a two-board pod (left out on other boards). DacPinoutOK is
	// false when the digital board and the module use different flat-cable pinouts: the pod
	// keeps the DAC off (BP0080).
	Module *struct {
		Present     bool  `json:"present"`
		DacPinoutOK *bool `json:"dac_pinout_ok"`
		// Ana5V5 is the module's +5.5 V analog rail from its power-good (firmware after 4.0.9):
		// "good", "low", "off" or "unknown" (modules before rev 4.0 have no power-good).
		Ana5V5 string `json:"ana_5v5"`
	} `json:"module"`
	// The MACs (firmware after 3.10.7, full form only). WiFiMAC is absent on a pod without Wi-Fi
	// and null until the pod knows it (a Wi-Fi scan or a join tells it).
	EthMAC  string          `json:"eth_mac"`
	WiFiMAC json.RawMessage `json:"wifi_mac"`
	Lease   *struct {
		Held   bool   `json:"held"`
		Holder string `json:"holder"`
		LeftS  int    `json:"left_s"`
	} `json:"lease"`
}

// podUSB is status.usb: the USB network adapter and what the USB-C source advertises.
type podUSB struct {
	Net       flexBool `json:"net"`
	OffReason string   `json:"off_reason"` // "setting" or "wifi" when Net is off
	Link      bool     `json:"link"`
	IP        string   `json:"ip"`
	HostIP    string   `json:"host_ip"`
	Source    string   `json:"source"`    // "none", "default", "1.5A", "3.0A"; "" on v2
	SourceMA  *int     `json:"source_ma"` // nil on v2
}

// describeUSB is the status row for the USB side, with a warning when the port powering the pod
// offers only default USB power.
func describeUSB(u podUSB) string {
	var parts []string
	switch {
	case !bool(u.Net) && u.OffReason == "setting":
		parts = append(parts, "network off (turned off on the pod: `benchpod usb-network on --connection usb`)")
	case !bool(u.Net):
		parts = append(parts, "network off (Wi-Fi is configured)")
	case u.Link:
		parts = append(parts, "network "+u.IP+" (this computer "+u.HostIP+")")
	default:
		parts = append(parts, "network "+u.IP+", not connected")
	}
	switch u.Source {
	case "default":
		parts = append(parts, "power: this USB port offers only default USB power (500 mA), which may not "+
			"carry the pod plus a DUT on the internal 5 V rail; use a USB-C port or charger with 1.5 A or more, "+
			"or power the DUT externally")
	case "1.5A", "3.0A":
		parts = append(parts, "power "+u.Source)
	}
	return strings.Join(parts, "; ")
}

// powerDraw is the firmware's `power_status` reply: the supplies' monitors and, on boards with the
// pod's own current monitor (0x41), the pod's draw and the total from its 5 V input.
type powerDraw struct {
	// Supplies is keyed by supply ("5v", "external"); Internal and External are the older keys.
	Supplies map[string]powerRail `json:"supplies"`
	Internal powerRail            `json:"internal"`
	External powerRail            `json:"external"`
	Pod      *podPower            `json:"pod"`
}

// podPower is power_status pod: the pod's own draw, the total from its USB-C input and, on a
// digital v4 (firmware after 4.0.9), the input undervoltage alert.
type podPower struct {
	powerRail
	TotalUA    *int        `json:"total_ua"`
	InputAlert *inputAlert `json:"input_alert"`
}

// inputAlert is power_status pod.input_alert: dips of the pod's USB-C input below LimitMV.
type inputAlert struct {
	LimitMV    int  `json:"limit_mv"`
	Active     bool `json:"active"`
	Events     int  `json:"events"`
	BeforeBoot bool `json:"before_boot"`
	MinMV      *int `json:"min_mv"`
	LastSAgo   *int `json:"last_s_ago"`
}

// describeInputAlert is the "Input power" row: empty while the input never dipped, else a warning.
func describeInputAlert(a inputAlert) string {
	limit := formatMV(a.LimitMV)
	var parts []string
	if a.Active {
		parts = append(parts, "below "+limit+" now")
	}
	if a.Events > 0 {
		s := fmt.Sprintf("dipped below %s %d time(s) since boot", limit, a.Events)
		if a.MinMV != nil {
			s += ", lowest " + formatMV(*a.MinMV)
		}
		if a.LastSAgo != nil {
			s += fmt.Sprintf(", last %d s ago", *a.LastSAgo)
		}
		parts = append(parts, s)
	}
	if a.BeforeBoot {
		parts = append(parts, "was below "+limit+" before the last restart (likely a brown-out)")
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + ": use a stronger USB-C supply or a shorter cable, or power the DUT externally"
}

type powerRail struct {
	OK        bool `json:"ok"`
	BusMV     int  `json:"bus_mv"`
	CurrentUA int  `json:"current_ua"`
}

// describePowerDraw: the rails that are on, then the pod's own draw and the total.
func describePowerDraw(d powerDraw, tp *targetPower) string {
	ma := func(ua int) string { return fmt.Sprintf("%d mA", (ua+500)/1000) }
	var parts []string
	on := func(name string) bool {
		if tp == nil {
			return true
		}
		s, _ := tp.supplyState(name)
		return bool(s.Enabled)
	}
	if i := d.supplyPower("5v"); i.OK && on("5v") {
		parts = append(parts, fmt.Sprintf("5 V supply %s at %s", ma(i.CurrentUA), formatMV(i.BusMV)))
	}
	if e := d.supplyPower("external"); e.OK && on("external") {
		parts = append(parts, fmt.Sprintf("external supply %s at %s", ma(e.CurrentUA), formatMV(e.BusMV)))
	}
	if d.Pod != nil && d.Pod.OK {
		parts = append(parts, "pod "+ma(d.Pod.CurrentUA))
		if d.Pod.TotalUA != nil {
			parts = append(parts, "total from USB "+ma(*d.Pod.TotalUA))
		}
	}
	return strings.Join(parts, ", ")
}

// targetPower is the firmware's `target_status` reply. Supplies is keyed by supply ("5v",
// "external", and on a BenchPod v4 "3v3" and "1v8"); Efuse1 (the 5 V supply) and Efuse2 (the
// external one) are the keys of firmware before the supplies map.
type targetPower struct {
	Supplies map[string]supplyState `json:"supplies"`
	Efuse1   struct {
		Enabled flexBool `json:"enabled"`
		Fault   flexBool `json:"fault"`
	} `json:"efuse1"`
	Efuse2 struct {
		Enabled flexBool `json:"enabled"`
		Fault   flexBool `json:"fault"`
	} `json:"efuse2"`
}

// flexBool reads a firmware 4.0 boolean (true/false) and, for status against firmware 3.x (which
// status still shows), the 3.x forms: 1/0 and "on"/"off".
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	switch strings.Trim(strings.TrimSpace(string(data)), `"`) {
	case "true", "1", "on":
		*b = true
	case "false", "0", "off", "null", "":
		*b = false
	default:
		return fmt.Errorf("not a boolean: %s", data)
	}
	return nil
}

// statusSummary is everything the summary prints; the extras are optional (nil/"" = unknown).
type statusSummary struct {
	addr    string // the pod's address, or "<name> on embeddedci.com"
	cloudID string // the pod's id on embeddedci.com when status went through it
	st      podStatus
	cloud   *cloudState
	power   *targetPower
	draw    *powerDraw
	account map[string]string // signed-in account's devices by id, nil = not signed in / unknown
	latest  string            // latest firmware release tag, "" = unknown
}

// gatherStatusExtras asks the pod for its registration and target power, and (cheaply, never
// failing the command) whether it is on the signed-in account and the latest firmware release.
func gatherStatusExtras(ctx context.Context, client podCommander, sum *statusSummary) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if raw, err := client.Command(cctx, map[string]any{"cmd": "cloud_status"}); err == nil {
		var c cloudState
		if json.Unmarshal(raw, &c) == nil {
			c.known = true
			sum.cloud = &c
		}
	}
	cancel()
	cctx, cancel = context.WithTimeout(ctx, 5*time.Second)
	if raw, err := client.Command(cctx, map[string]any{"cmd": "power_status"}); err == nil {
		var d powerDraw
		if json.Unmarshal(raw, &d) == nil {
			sum.draw = &d
		}
	}
	cancel()
	cctx, cancel = context.WithTimeout(ctx, 5*time.Second)
	if raw, err := client.Command(cctx, map[string]any{"cmd": "target_status"}); err == nil {
		var p targetPower
		if json.Unmarshal(raw, &p) == nil {
			sum.power = &p
		}
	}
	cancel()
	switch {
	case sum.cloudID != "" && sum.cloud != nil:
		// Reached through embeddedci.com by name: the pod is on the account that asked.
		name := strings.TrimSuffix(sum.addr, " on embeddedci.com")
		sum.account = map[string]string{sum.cloudID: name, strings.TrimSpace(sum.cloud.DeviceID): name}
	case sum.cloud != nil && sum.cloud.Configured && strings.TrimSpace(sum.cloud.DeviceID) != "":
		sum.account = accountDevices()
	}
	sum.latest = latestFirmwareRelease()
}

// printStatusSummary writes the readable status.
func printStatusSummary(out io.Writer, s statusSummary) {
	st := s.st
	row := func(k, v string) { fmt.Fprintf(out, "  %-13s %s\n", k, v) }

	if s.cloudID != "" {
		fmt.Fprintf(out, "BenchPod %s\n", s.addr)
	} else {
		fmt.Fprintf(out, "BenchPod at %s\n", s.addr)
	}
	fw := valueOrDash(st.Version)
	if s.latest != "" && st.Version != "" {
		if versionLess(st.Version, s.latest) {
			fw += fmt.Sprintf(" (%s is available: install it from the web app or with `benchpod flash-self`)", s.latest)
		} else {
			fw += " (latest)"
		}
	}
	row("Firmware", fw)
	if st.Gateware != 0 {
		gw := strconv.Itoa(st.Gateware)
		if st.GatewareEmbedded != 0 && st.GatewareEmbedded != st.Gateware {
			gw += fmt.Sprintf(" (the firmware carries %d; it is installed on the next boot)", st.GatewareEmbedded)
		}
		row("Gateware", gw)
	}
	if board := strings.TrimSpace(st.Board + " " + st.BoardRev); board != "" {
		row("Board", board)
	}
	if st.LAVccioMV != 0 {
		row("I/O voltage", formatMV(st.LAVccioMV))
	} else {
		row("I/O voltage", "not set (run `benchpod la voltage 3.3V` or 1.8V; LA, UART and flash need it)")
	}
	if s.power != nil {
		row("Supplies", describeTargetPower(*s.power))
	}
	if s.draw != nil {
		if d := describePowerDraw(*s.draw, s.power); d != "" {
			row("Power draw", d)
		}
		if p := s.draw.Pod; p != nil && p.InputAlert != nil {
			if d := describeInputAlert(*p.InputAlert); d != "" {
				row("Input power", d)
			}
		}
	}
	row("Network", describeNetwork(st))
	if m := describeMACs(st); m != "" {
		row("MAC", m)
	}
	if st.USB != nil {
		row("USB", describeUSB(*st.USB))
	}
	row("Cloud", describeStatusCloud(st, s.cloud, s.account))
	if st.Lease != nil && st.Lease.Held {
		row("Lease", fmt.Sprintf("held by cloud job %s (%d s left); the LAN is read-only until it ends",
			valueOrDash(st.Lease.Holder), st.Lease.LeftS))
	}
	if st.Module != nil && st.Module.DacPinoutOK != nil && !*st.Module.DacPinoutOK {
		row("DAC", "off: board/module pinout mismatch (the digital board and the analog module use different "+
			"flat-cable pinouts; `benchpod explain BP0080`)")
	}
	if st.Module != nil && st.Module.Ana5V5 == "low" {
		row("Analog rail", "+5.5 V analog supply is low (its regulator reports power not good): analog "+
			"readings and outputs are not trustworthy")
	}
	if st.SafeMode {
		row("Safe mode", valueOrDash(st.SafeReason))
	}
}

// describeTargetPower is the Supplies row: every supply the pod reports with its state ("5 V on,
// external off, 3.3 V on, 1.8 V on"); the 3.3 V and 1.8 V supplies only on a BenchPod v4.
func describeTargetPower(p targetPower) string {
	var parts []string
	for _, name := range []string{"5v", "external", "3v3", "1v8"} {
		st, ok := p.supplyState(name)
		if !ok {
			continue
		}
		state := "off"
		switch {
		case bool(st.Fault):
			state = "FAULT"
		case bool(st.Enabled):
			state = "on"
		}
		parts = append(parts, supplyLabel(name)+" "+state)
	}
	return strings.Join(parts, ", ")
}

// describeMACs is the MAC row, for a network that hands out addresses only to registered
// devices; "" with firmware that does not report them.
func describeMACs(st podStatus) string {
	var parts []string
	if eth := strings.TrimSpace(st.EthMAC); eth != "" {
		parts = append(parts, "Ethernet "+eth)
	}
	if raw := strings.TrimSpace(string(st.WiFiMAC)); raw != "" {
		var wifi *string
		if json.Unmarshal(st.WiFiMAC, &wifi) == nil {
			if wifi != nil && *wifi != "" {
				parts = append(parts, "Wi-Fi "+*wifi)
			} else {
				parts = append(parts, "Wi-Fi not known yet (`benchpod scan-wifi` tells it)")
			}
		}
	}
	return strings.Join(parts, ", ")
}

func describeNetwork(st podStatus) string {
	out := strings.TrimSpace(st.IP)
	if out == "" || out == "0.0.0.0" {
		out = "no address"
	}
	if n := strings.TrimSpace(st.Net); n != "" {
		out += " (" + n + ")"
	}
	if w := strings.TrimSpace(st.Wifi); w != "" {
		out += ", Wi-Fi " + w
		if st.RSSI != nil {
			out += fmt.Sprintf(" %d dBm", *st.RSSI)
		}
	}
	return out
}

// describeStatusCloud says whether the pod is registered and connected, and whose account it is
// on when that is known.
func describeStatusCloud(st podStatus, c *cloudState, account map[string]string) string {
	if c == nil {
		if st.Cloud != "" {
			return st.Cloud
		}
		return "unknown"
	}
	if !c.Configured {
		return "not registered (`benchpod setup`, or `benchpod login` then `benchpod register`)"
	}
	out := "registered"
	if state := strings.ToLower(strings.TrimSpace(c.State)); state != "" {
		out += ", " + state
	}
	if account != nil {
		if name, ok := account[strings.TrimSpace(c.DeviceID)]; ok {
			out += ", on your account as " + name
		} else {
			out += ", on a different account than the one this machine is signed in to"
		}
	}
	return out
}

// latestFirmwareRelease returns the tag of the latest public firmware release, or "" when it is
// not known within a short deadline. It reads the redirect of GitHub's releases/latest page
// rather than downloading anything. A variable so tests never touch the network.
var latestFirmwareRelease = func() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead,
		"https://github.com/"+defaultFirmwareRepo+"/releases/latest", nil)
	if err != nil {
		return ""
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	_ = resp.Body.Close()
	loc := resp.Header.Get("Location")
	i := strings.LastIndex(loc, "/tag/")
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(loc[i+len("/tag/"):])
}

// versionLess compares dotted versions ("3.8.0", "v3.9.1", "3.8.0-rc1" counts as 3.8.0).
// Anything unparsable compares as not less, so the summary never claims an update it is unsure of.
func versionLess(a, b string) bool {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
