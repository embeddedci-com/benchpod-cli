package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/bridge"
	"github.com/spf13/cobra"
)

// The Wi-Fi bridge that a pod manages: its state comes from the pod's wifi_status, and a restart goes
// through the pod (wifi_bridge). It has no address of its own on the network.

const podBridgeTimeout = 20 * time.Second

// Bridge modes, in --json and in the readable status.
const (
	bridgeModePod        = "pod"
	bridgeModeStandalone = "standalone"
	bridgeModeNone       = "none" // the pod uses no bridge

	bridgeModeStandaloneText = "Generic (standalone), serves every device on its Ethernet port"
)

// standaloneStatus is the --json status of a standalone bridge. "mode" says how it is managed, since CLI
// 0.12.6; "bridge_mode" is the bridge's own mode.
type standaloneStatus struct {
	Mode       string `json:"mode"`
	BridgeMode string `json:"bridge_mode"`
	bridge.Status
}

// podBridgeStatus is the --json status of the bridge that a pod manages.
type podBridgeStatus struct {
	Mode      string `json:"mode"`
	Pod       string `json:"pod"`
	State     string `json:"state"`
	Connected bool   `json:"connected"`
	SSID      string `json:"ssid"`
	RSSI      *int   `json:"rssi_dbm"`
	Channel   *int   `json:"channel"`
	MAC       string `json:"mac"`
	Firmware  string `json:"version"`
	Paired    bool   `json:"paired"`
	Genuine   bool   `json:"genuine"`
	Problem   string `json:"problem,omitempty"`
	Next      string `json:"next,omitempty"`
	// What the bridge is for, "pod" or "generic", and whether its phone setup is open (bridge 0.1.10).
	BridgeMode string `json:"bridge_mode,omitempty"`
	Setup      bool   `json:"setup,omitempty"`
}

// noBridgeStatus is the --json status when the pod uses no bridge: an answer, not a failure.
type noBridgeStatus struct {
	Mode    string `json:"mode"`
	Pod     string `json:"pod"`
	State   string `json:"state"`                    // what the pod says of its own Wi-Fi
	Builtin bool   `json:"builtin,omitempty"`        // the pod has built-in Wi-Fi ("absent": no radio)
	Ignored bool   `json:"bridge_ignored,omitempty"` // a bridge is there, but built-in Wi-Fi is set up
}

func newPodBridgeStatus(where string, st wifiState) podBridgeStatus {
	b := st.Bridge
	s := podBridgeStatus{Mode: bridgeModePod, Pod: where, State: st.State, Connected: st.Connected, SSID: st.SSID,
		RSSI: b.RSSI, Channel: b.Channel, MAC: b.MAC, Firmware: b.Firmware, Paired: b.Paired, Genuine: b.Genuine,
		Problem: st.problem(), BridgeMode: b.Mode, Setup: b.Setup}
	s.Next = s.next()
	return s
}

func (s podBridgeStatus) emcBuild() bool { return strings.HasSuffix(s.Firmware, "-emc") }

// stateText is the state in words.
func (s podBridgeStatus) stateText() string {
	if s.emcBuild() {
		return "EMC test build: transmits all the time and joins no network"
	}
	if s.Setup {
		return "phone setup is open, not on a network now"
	}
	switch s.State {
	case "connected":
		return "connected"
	case "joining":
		return "joining the network"
	case "auth-failed":
		return "wrong password, or the network refused it"
	case "no-ap":
		return "does not see the network"
	case "unconfigured":
		return "no network set"
	case "wait-pod":
		return "waiting for the pod"
	}
	return valueOrDash(s.State)
}

// next is what the user can do now, "" when nothing is wrong. The pod's problem text is matched by its
// stable part (wifi_bridge.c in the pod's firmware).
func (s podBridgeStatus) next() string {
	const status = "benchpod wifi-bridge status"
	has := func(part string) bool { return strings.Contains(s.Problem, part) }
	switch {
	case s.emcBuild():
		return "hold PAIR on the bridge for 3 seconds to go back to its normal firmware"
	case has("paired with another pod"):
		// The problem says what to do with the PAIR button. From bridge 0.1.10 that is a hold, before it a press.
		if has("press PAIR") {
			return "press PAIR on the bridge once; it forgets its network, and this pod then pairs with it"
		}
		return "hold PAIR on the bridge for 10 seconds; that erases its settings, and this pod then pairs with it"
	case has("no identity certificate"):
		return "contact EmbeddedCI for a new certificate; until then the pod gives this bridge no Wi-Fi password"
	case has("identity check failed"):
		return "do not use this bridge: the pod gives it no Wi-Fi password"
	case has("checking"):
		return "wait a few seconds, then run " + status + " again"
	case s.Problem != "":
		return "benchpod wifi-bridge restart, then " + status + " again"
	case !s.Paired:
		return "the pod pairs with it by itself; wait a few seconds, then run " + status + " again"
	}
	if s.Setup {
		return "scan the QR code on the bridge's label, or run benchpod set-wifi --ssid <network>"
	}
	switch s.State {
	case "unconfigured":
		return "benchpod set-wifi --ssid <network>"
	case "auth-failed":
		return "benchpod set-wifi --ssid <network>, with the right password"
	case "no-ap":
		return "benchpod scan-wifi lists the 2.4 GHz networks it sees, then benchpod set-wifi --ssid <network>"
	case "joining", "wait-pod":
		return "wait a few seconds, then run " + status + " again"
	}
	return ""
}

func (s podBridgeStatus) print(out io.Writer) {
	mode := s.BridgeMode
	if mode == "" { // older firmware: a bridge that a pod sees is that pod's
		mode = bridgeForPod
	}
	fmt.Fprintf(out, "Mode:     %s\n", bridgeModeText(mode))
	fmt.Fprintf(out, "Pod:      %s\n", s.Pod)
	fmt.Fprintf(out, "State:    %s\n", s.stateText())
	fmt.Fprintf(out, "Network:  %s\n", valueOrDash(s.SSID))
	signal := "-"
	if s.RSSI != nil {
		signal = fmt.Sprintf("%d dBm", *s.RSSI)
		if s.Channel != nil {
			signal += fmt.Sprintf(", channel %d", *s.Channel)
		}
	}
	fmt.Fprintf(out, "Signal:   %s\n", signal)
	genuine := "genuine"
	if !s.Genuine {
		genuine = "not confirmed as genuine"
	}
	fmt.Fprintf(out, "Bridge:   %s, firmware %s, %s\n", valueOrDash(s.MAC), valueOrDash(s.Firmware), genuine)
	if s.Problem != "" {
		fmt.Fprintf(out, "Problem:  %s\n", s.Problem)
	}
	if s.Next != "" {
		fmt.Fprintf(out, "Next:     %s\n", s.Next)
	} else {
		fmt.Fprintln(out, "\nAnother network: benchpod set-wifi --ssid <network>")
		if s.BridgeMode != "" {
			fmt.Fprintln(out, "Another mode:    benchpod wifi-bridge mode pod|generic")
		}
	}
}

// noPodBridge says why the pod reports no bridge. sub is the subcommand to use for a standalone one.
func noPodBridge(where string, st wifiState, sub string) error {
	if st.BridgeIgnored {
		return fmt.Errorf("the pod at %s has a Wi-Fi bridge on its Ethernet port, but uses its built-in Wi-Fi. "+
			"To use the bridge: benchpod clear-wifi, then benchpod set-wifi --ssid <network>", where)
	}
	return fmt.Errorf("no Wi-Fi bridge managed by the pod at %s answers. Either:\n"+
		"  - it is not connected, or has no power: check its cable to the pod's Ethernet port and its power,\n"+
		"    wait 20 seconds, then run benchpod wifi-bridge status again\n"+
		"  - it is a generic (standalone) bridge that this pod is not paired with, so the pod cannot see it: benchpod discover lists it,\n"+
		"    then run benchpod wifi-bridge %s NAME", where, sub)
}

func showPodBridge(g *globalFlags, asJSON bool, out io.Writer) error {
	ctx, cancel, t, err := g.usbNetworkClient("wifi-bridge status", podBridgeTimeout)
	if err != nil {
		return err
	}
	defer cancel()
	st, err := readWifi(ctx, t.client)
	if err != nil {
		return wifiError("wifi-bridge status", err)
	}
	if st.Bridge == nil && asJSON {
		return json.NewEncoder(out).Encode(noBridgeStatus{bridgeModeNone, t.where(), st.State,
			st.State != "" && st.State != "absent", st.BridgeIgnored})
	}
	if st.Bridge == nil {
		return fmt.Errorf("wifi-bridge status: %w", noPodBridge(t.where(), st, "status"))
	}
	s := newPodBridgeStatus(t.where(), st)
	if asJSON {
		return json.NewEncoder(out).Encode(s)
	}
	s.print(out)
	return nil
}

func newBridgeRestartCmd(g *globalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the bridge that a pod manages, through the pod",
		Long: "Restart the Wi-Fi bridge on the pod's Ethernet port. It keeps its settings. The pod on USB is\n" +
			"used, or the one that --connection names. A pod that uses the bridge for its network is\n" +
			"offline for some seconds.\n\n" +
			"A standalone bridge has no such command: unplug its power and plug it back in.",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErrorf("wifi-bridge restart takes no name: it restarts the bridge that a pod manages. " +
					"For a standalone bridge, unplug its power and plug it back in")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return restartPodBridge(g, asJSON, cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	return cmd
}

func restartPodBridge(g *globalFlags, asJSON bool, out io.Writer) error {
	const what = "wifi-bridge restart"
	ctx, cancel, t, err := g.usbNetworkClient(what, podBridgeTimeout)
	if err != nil {
		return err
	}
	defer cancel()
	st, err := readWifi(ctx, t.client)
	if err != nil {
		return wifiError(what, err)
	}
	if st.Bridge == nil && !st.BridgeIgnored {
		return fmt.Errorf("%s: %w", what, noPodBridge(t.where(), st, "status"))
	}
	_, err = t.client.Command(ctx, map[string]any{"cmd": "wifi_bridge", "action": "reboot"})
	// The answer can get lost with the link that the bridge carries. Over USB it cannot.
	lost := err != nil && !targetIsUSBLink(t) && restartSent(err)
	if err != nil && !lost {
		return wifiError(what, err)
	}
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]bool{"sent": true, "confirmed": !lost})
	}
	if lost {
		fmt.Fprintf(out, "Restart sent to the Wi-Fi bridge of the pod at %s. The connection dropped before the answer, "+
			"which is normal when it goes through that bridge.\n", t.where())
	} else {
		fmt.Fprintf(out, "The Wi-Fi bridge of the pod at %s restarts now.\n", t.where())
	}
	fmt.Fprintln(out, "It keeps its settings. If the pod uses it for its network, the pod is offline for some seconds.\n"+
		"Check: benchpod wifi-bridge status")
	return nil
}

// restartSent is rebootSent for a command whose own deadline may have passed while it waited for the
// answer. Ctrl-C is not "sent".
func restartSent(err error) bool { return rebootSent(err, context.Background()) }

// targetIsUSBLink says the pod is reached over its USB network adapter.
func targetIsUSBLink(t *podTarget) bool {
	host, _, err := net.SplitHostPort(t.spec.Addr)
	if err != nil {
		host = t.spec.Addr
	}
	ip := net.ParseIP(host)
	return !t.spec.IsCloud() && ip != nil && usbLinkNet.Contains(ip)
}

// openBridge is bridge.New with the next step when this computer has no credentials for the bridge.
func openBridge(ip, name string) (*bridge.Client, error) {
	c, err := bridge.New(ip, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("this computer is not paired with %s. Next: benchpod wifi-bridge pair %s", name, name)
	}
	return c, err
}

// withPairHint adds the next step when a standalone bridge does not know this computer.
func withPairHint(name string, err error) error {
	if errors.Is(err, bridge.ErrNotPaired) {
		return fmt.Errorf("%s does not know this computer (it was reset or this computer was unpaired). "+
			"Next: benchpod wifi-bridge pair %s", name, name)
	}
	return err
}
