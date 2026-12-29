package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/bridge"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
	"github.com/spf13/cobra"
)

const bridgeResetTimeout = 30 * time.Second

// bridgeAddr is resolveBridge; a variable for the tests.
var bridgeAddr = resolveBridge

func newBridgeResetCmd(g *globalFlags) *cobra.Command {
	var yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "reset [NAME]",
		Short: "Erase a bridge's Wi-Fi, settings and pairings, for another pod or network",
		Long: "Erase a Wi-Fi bridge's settings, so that it can be used with another pod or on another\n" +
			"network. Nobody has to hold its FACTORY button. The bridge keeps its firmware, its label\n" +
			"and its identity certificate.\n\n" +
			"With NAME: a standalone bridge that this computer is paired with (bridge firmware 0.1.9\n" +
			"or later). This also removes this computer's stored credentials for it.\n" +
			"Without NAME: the bridge on the Ethernet port of the pod, sent through the pod. The pod\n" +
			"on USB is used, or the one that --connection names.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes && !stdinIsTerminal() {
				return errors.New("wifi-bridge reset: confirmation needed; run it in a terminal or pass --yes")
			}
			ask := func(what string) error {
				if yes {
					return nil
				}
				return confirmBridgeReset(what, cmd.InOrStdin(), cmd.ErrOrStderr())
			}
			var next string
			var err error
			if len(args) == 1 {
				next, err = resetStandaloneBridge(cmd.Context(), g, args[0], ask)
			} else {
				next, err = resetPodBridge(cmd.Context(), g, ask)
			}
			if err != nil {
				return fmt.Errorf("wifi-bridge reset: %w", err)
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]bool{"reset": true})
			}
			fmt.Fprintln(cmd.OutOrStdout(), next)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Skip the confirmation prompt")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	return cmd
}

func confirmBridgeReset(what string, in io.Reader, out io.Writer) error {
	fmt.Fprintln(out, what)
	fmt.Fprint(out, "Reset the bridge? [y/N] ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return errors.New("cancelled, nothing changed")
	}
	return nil
}

// resetStandaloneBridge resets the bridge over its own HTTPS API and returns the next step.
func resetStandaloneBridge(parent context.Context, g *globalFlags, target string, ask func(string) error) (string, error) {
	ctx, cancel := context.WithTimeout(parent, g.effectiveTimeout(bridgeResetTimeout))
	defer cancel()
	ip, name, err := bridgeAddr(ctx, target)
	if err != nil {
		return "", err
	}
	c, err := bridge.New(ip, name)
	if err != nil {
		return "", err
	}
	defer c.Close()
	st, err := c.Status(ctx)
	if err != nil {
		return "", err
	}
	tooOld := fmt.Errorf("%s runs bridge firmware %s, which cannot be reset this way (0.1.9 or later can). "+
		"Update it first: benchpod wifi-bridge update %s", name, st.Version, name)
	if !st.Reset {
		return "", tooOld
	}
	if st.Pending {
		return "", fmt.Errorf("%s is still checking a firmware update; try again in two minutes", name)
	}
	c.Close() // the bridge serves one connection: do not hold it during the question
	if err := ask(fmt.Sprintf("This erases on %s:\n"+
		"  - its Wi-Fi network and password (devices behind it lose their connection)\n"+
		"  - its standalone setup\n"+
		"  - its pairing with every computer, this one included\n"+
		"It keeps firmware %s, its label and its identity certificate.", name, st.Version)); err != nil {
		return "", err
	}
	// A new deadline: the question can have taken any time.
	ctx, cancel = context.WithTimeout(parent, g.effectiveTimeout(bridgeResetTimeout))
	defer cancel()
	if err := c.Reset(ctx); errors.Is(err, bridge.ErrResetUnsupported) {
		return "", tooOld
	} else if err != nil {
		return "", err
	}
	if err := c.ForgetBridge(); err != nil {
		return "", fmt.Errorf("the bridge was reset, but this computer's credentials for it are still here: %w", err)
	}
	return fmt.Sprintf("Reset %s. It restarts now, and this computer's credentials for it are removed.\n\n"+
		"Next, to use it with a pod:\n"+
		"  1. Connect it to the pod's Ethernet port and unplug and replug its power. The pod pairs with it by itself.\n"+
		"  2. benchpod set-wifi --ssid <network> --connection usb\n"+
		"Next, to use it standalone: after 12 seconds without a pod it opens its setup network. Scan the QR code on its label.",
		name), nil
}

// resetPodBridge resets the bridge that a pod manages, through that pod, and returns the next step.
func resetPodBridge(parent context.Context, g *globalFlags, ask func(string) error) (string, error) {
	ctx, cancel, t, err := g.usbNetworkClient("wifi-bridge reset", bridgeResetTimeout)
	if err != nil {
		return "", err
	}
	defer cancel()
	st, err := readWifi(ctx, t.client)
	if err != nil {
		return "", podBridgeError(err)
	}
	if st.Bridge == nil {
		return "", fmt.Errorf("the pod at %s sees no Wi-Fi bridge on its Ethernet port. "+
			"For a standalone bridge, give its name: benchpod wifi-bridge reset NAME (benchpod discover lists it)", t.where())
	}
	if err := ask(fmt.Sprintf("This erases on the Wi-Fi bridge of the pod at %s:\n"+
		"  - its Wi-Fi network and password (a pod that is reached through the bridge goes offline)\n"+
		"  - its pairing with the pod\n"+
		"It keeps its firmware, its label and its identity certificate.", t.where())); err != nil {
		return "", err
	}
	ctx, stop := context.WithTimeout(parent, g.effectiveTimeout(bridgeResetTimeout))
	defer stop()
	if _, err := t.client.Command(ctx, map[string]any{"cmd": "wifi_bridge", "action": "factory_reset"}); err != nil {
		if _, refused := tcpclient.AsPodError(err); refused {
			return "", podBridgeError(err)
		}
		return "", fmt.Errorf("no answer from the pod, so the bridge may or may not have been reset "+
			"(check with benchpod show-network --connection usb): %w", err)
	}
	return "Reset the pod's Wi-Fi bridge. It restarts now, and the pod pairs with it again by itself.\n\n" +
		"Next: benchpod set-wifi --ssid <network> --connection usb\n" +
		"To use the bridge with another pod or standalone, unplug it from this pod first, then power it up there.", nil
}

func podBridgeError(err error) error {
	if pe, ok := tcpclient.AsPodError(err); ok {
		return refusedError("pod", pe)
	}
	return err
}
