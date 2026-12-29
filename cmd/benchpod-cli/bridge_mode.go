package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/bridge"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
	"github.com/spf13/cobra"
)

// wifi-bridge mode shows or changes what a bridge is for (bridge firmware 0.1.10): one pod, or everything
// on its Ethernet port. Through the pod it goes both ways. A standalone bridge can only be asked to look for
// a pod: it leaves the network then, and comes back when no pod shows up.

const (
	bridgeForPod  = "pod"
	bridgeGeneric = "generic"

	codeBridgeNoMode = "BP0125" // the bridge's firmware is too old; not in the catalog of older CLIs
)

const bridgeModeTimeout = 30 * time.Second

func bridgeModeText(mode string) string {
	switch mode {
	case bridgeForPod:
		return "BenchPod, carries only its pod's traffic"
	case bridgeGeneric:
		return "Generic, serves every device on its Ethernet port"
	}
	return "not reported (bridge firmware 0.1.10 and pod firmware 4.2.9 or later do)"
}

// parseBridgeMode reads a mode as the user types it.
func parseBridgeMode(s string) (string, bool) {
	switch s {
	case bridgeForPod, "benchpod":
		return bridgeForPod, true
	case bridgeGeneric:
		return bridgeGeneric, true
	}
	return "", false
}

func newBridgeModeCmd(g *globalFlags) *cobra.Command {
	var yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "mode [NAME] [pod|generic]",
		Short: "Show or change what a bridge is for: one pod, or every device on its Ethernet port",
		Long: "Show the mode of a Wi-Fi bridge, or change it (bridge firmware 0.1.10 or later).\n\n" +
			"  pod      BenchPod: it carries only the traffic of the pod it is paired with\n" +
			"  generic  Generic: it serves every device on its Ethernet port, also behind a switch\n\n" +
			"The bridge keeps its Wi-Fi network and its pairing, and restarts. In pod mode the other\n" +
			"devices on the same switch lose their network, so the command asks first.\n\n" +
			"Without NAME: the bridge on the Ethernet port of the pod, through the pod on USB or the one\n" +
			"that --connection names.\n" +
			"With NAME: a generic (standalone) bridge that this computer is paired with. In pod mode it\n" +
			"leaves the network, and this computer cannot reach it anymore. When no pod answers on its\n" +
			"Ethernet port within a minute, it comes back as it was.",
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name, mode string
			if n := len(args); n > 0 {
				if m, ok := parseBridgeMode(args[n-1]); ok {
					mode, args = m, args[:n-1]
				} else if n == 2 {
					return usageErrorf("wifi-bridge mode: the mode is pod or generic, not %q", args[1])
				}
			}
			if len(args) == 2 {
				return usageErrorf("wifi-bridge mode: use [NAME] [pod|generic]")
			}
			if len(args) == 1 {
				name = args[0]
			}
			ask := func(what string) error {
				if yes {
					return nil
				}
				if !stdinIsTerminal() {
					return errors.New("confirmation needed; run it in a terminal or pass --yes")
				}
				return confirmBridge(what, "Change the mode?", cmd.InOrStdin(), cmd.ErrOrStderr())
			}
			var err error
			if name != "" {
				err = standaloneBridgeMode(cmd.Context(), g, name, mode, asJSON, ask, cmd.OutOrStdout())
			} else {
				err = podBridgeMode(cmd.Context(), g, mode, asJSON, ask, cmd.OutOrStdout())
			}
			if err != nil {
				return fmt.Errorf("wifi-bridge mode: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Skip the confirmation prompt")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	return cmd
}

// bridgeModeResult is the --json of a change. Confirmed is false when the answer got lost with the link
// that the bridge carries.
type bridgeModeResult struct {
	BridgeMode string `json:"bridge_mode"`
	Changed    bool   `json:"changed"`
	Confirmed  bool   `json:"confirmed"`
}

func printBridgeMode(out io.Writer, asJSON bool, mode string) error {
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]string{"bridge_mode": mode})
	}
	fmt.Fprintf(out, "Mode: %s\n", bridgeModeText(mode))
	return nil
}

func podBridgeMode(parent context.Context, g *globalFlags, mode string, asJSON bool, ask func(string) error, out io.Writer) error {
	ctx, cancel, t, err := g.usbNetworkClient("wifi-bridge mode", bridgeModeTimeout)
	if err != nil {
		return err
	}
	defer cancel()
	st, err := readWifi(ctx, t.client)
	if err != nil {
		return podBridgeError(err)
	}
	if st.Bridge == nil {
		return noPodBridge(t.where(), st, "mode")
	}
	if mode == "" {
		return printBridgeMode(out, asJSON, st.Bridge.Mode)
	}
	if st.Bridge.Mode == mode {
		if asJSON {
			return json.NewEncoder(out).Encode(bridgeModeResult{mode, false, true})
		}
		fmt.Fprintf(out, "Nothing to change. Mode: %s\n", bridgeModeText(mode))
		return nil
	}
	if mode == bridgeForPod {
		if err := ask(fmt.Sprintf("The Wi-Fi bridge of the pod at %s will carry only this pod's traffic.\n"+
			"Every other device on the same switch loses its network.", t.where())); err != nil {
			return err
		}
	}
	ctx, stop := context.WithTimeout(parent, g.effectiveTimeout(bridgeModeTimeout))
	defer stop()
	_, err = t.client.Command(ctx, map[string]any{"cmd": "wifi_bridge", "action": "mode", "mode": mode})
	lost := err != nil && !targetIsUSBLink(t) && restartSent(err)
	switch {
	case err == nil || lost:
	case tcpclient.HasCode(err, codeBridgeNoMode):
		return fmt.Errorf("this bridge runs firmware %s, which has no modes (0.1.10 or later has). "+
			"Update the bridge first", valueOrDash(st.Bridge.Firmware))
	default:
		if pe, ok := tcpclient.AsPodError(err); ok && pe.Code == "" && st.Bridge.Mode == "" {
			return fmt.Errorf("the pod refused: %s (this needs pod firmware 4.2.9 or later)", pe.Reason)
		}
		return podBridgeError(err)
	}
	if asJSON {
		return json.NewEncoder(out).Encode(bridgeModeResult{mode, true, !lost})
	}
	if lost {
		fmt.Fprintln(out, "Sent. The connection dropped before the answer, which is normal when it goes through that bridge.")
	}
	fmt.Fprintf(out, "New mode: %s\n"+
		"The bridge restarts now and keeps its network and its pairing. A pod that uses it is offline for some seconds.\n"+
		"Check: benchpod wifi-bridge status\n", bridgeModeText(mode))
	return nil
}

func standaloneBridgeMode(parent context.Context, g *globalFlags, target, mode string, asJSON bool, ask func(string) error, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, g.effectiveTimeout(bridgeModeTimeout))
	defer cancel()
	ip, name, err := bridgeAddr(ctx, target)
	if err != nil {
		return err
	}
	c, err := openBridge(ip, name)
	if err != nil {
		return err
	}
	defer c.Close()
	st, err := c.Status(ctx)
	if err != nil {
		return withPairHint(name, err)
	}
	if mode == "" {
		// It answers on the network, so it serves every device: older firmware just does not say so.
		return printBridgeMode(out, asJSON, bridgeGeneric)
	}
	tooOld := fmt.Errorf("%s runs bridge firmware %s, which has no modes (0.1.10 or later has). "+
		"Update it first: benchpod wifi-bridge update %s", name, st.Version, name)
	if st.Mode == "" {
		return tooOld
	}
	if mode == bridgeGeneric && !st.Undecided {
		if asJSON {
			return json.NewEncoder(out).Encode(bridgeModeResult{mode, false, true})
		}
		fmt.Fprintf(out, "Nothing to change. Mode: %s\n", bridgeModeText(mode))
		return nil
	}
	if mode == bridgeForPod {
		if st.Pending {
			return fmt.Errorf("%s is still checking a firmware update; try again in two minutes", name)
		}
		c.Close() // the bridge serves one connection: do not hold it during the question
		if err := ask(fmt.Sprintf("%s will carry only the traffic of the pod on its Ethernet port.\n"+
			"Every other device there loses its network, and this computer cannot reach the bridge anymore.", name)); err != nil {
			return err
		}
	}
	ctx, stop := context.WithTimeout(parent, g.effectiveTimeout(bridgeModeTimeout))
	defer stop()
	if err := c.SetMode(ctx, mode); errors.Is(err, bridge.ErrUnsupported) {
		return tooOld
	} else if err != nil {
		return withPairHint(name, err)
	}
	if asJSON {
		return json.NewEncoder(out).Encode(bridgeModeResult{mode, true, true})
	}
	fmt.Fprintf(out, "New mode: %s\n", bridgeModeText(mode))
	if mode == bridgeForPod {
		fmt.Fprintf(out, "%s restarts now and looks for a pod on its Ethernet port. It keeps its network.\n"+
			"When no pod answers within a minute, it comes back as a generic bridge. If the pod is another one than\n"+
			"the bridge was paired with before, press PAIR on the bridge in that minute.\n"+
			"Check on the pod: benchpod wifi-bridge status --connection usb\n", name)
	}
	return nil
}
