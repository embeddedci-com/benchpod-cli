package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/bridge"
	"github.com/embeddedci-com/benchpod-cli/internal/fwsign"
	"github.com/spf13/cobra"
)

func resolveBridge(ctx context.Context, target string) (string, string, error) {
	name := strings.TrimSuffix(target, ".local")
	if ip, err := netip.ParseAddr(target); err == nil && ip.Is4() && ip.IsPrivate() {
		return target, target, nil
	}
	if !bridge.Host.MatchString(name) {
		return "", "", usageErrorf("use the bridge name from benchpod discover or a private IPv4 address")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	devices, err := bridge.Discover(ctx, multicastIfaces())
	if err != nil {
		return "", "", err
	}
	// One bridge can advertise several addresses: treat them as one device and
	// use the first that answers (with the pinned certificate when paired).
	var ips []string
	for _, g := range bridge.Groups(devices) {
		if g.Name == name {
			ips = g.IPs
		}
	}
	if len(ips) == 0 {
		return "", "", fmt.Errorf("bridge %s not found on this LAN", name)
	}
	var last error
	for _, ip := range ips {
		if last = bridge.Probe(ctx, ip, name); last == nil {
			return ip, name, nil
		}
	}
	if len(ips) == 1 {
		return ips[0], name, nil // let the real request report the error
	}
	return "", "", fmt.Errorf("bridge %s did not answer on %s: %w", name, strings.Join(ips, ", "), last)
}

func newBridgeCmd(g *globalFlags) *cobra.Command {
	root := &cobra.Command{Use: "wifi-bridge", Short: "Show, switch, restart, reset, pair and update an Ethernet to Wi-Fi bridge",
		Long: "A Wi-Fi bridge works in one of two modes.\n\n" +
			"BenchPod: it sits on the pod's Ethernet port and carries only that pod's traffic.\n" +
			"status, mode, restart and reset without NAME work on it, through the pod on USB or the one\n" +
			"that --connection names. To change its network, use `benchpod set-wifi`.\n\n" +
			"Generic (standalone): it serves every device on its Ethernet port. Give its NAME from\n" +
			"`benchpod discover`, and pair this computer with it first. A pod that is paired with it can\n" +
			"still manage it, as above.\n\n" +
			"`benchpod wifi-bridge mode` changes the mode."}
	for _, op := range []struct {
		use, short string
		timeout    time.Duration
	}{
		{"pair NAME", "Pair this computer using the bridge PAIR button", 70 * time.Second},
		{"status [NAME]", "Show the bridge that a pod manages, or with NAME a standalone one", 15 * time.Second},
		{"unpair NAME", "Revoke and remove this computer's credentials (--local-only: only forget them)", 15 * time.Second},
		{"update NAME [FILE]", "Install the signed release or a local signed image over Wi-Fi", 3 * time.Minute},
	} {
		var asJSON, localOnly bool
		var tag string
		cmd := &cobra.Command{Use: op.use, Short: op.short, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Name() == "status" && len(args) == 0 {
				return showPodBridge(g, asJSON, cmd.OutOrStdout())
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), g.effectiveTimeout(op.timeout))
			defer cancel()
			if cmd.Name() == "unpair" && localOnly {
				name := strings.TrimSuffix(args[0], ".local")
				if err := bridge.Forget(name); err != nil {
					return err
				}
				if asJSON {
					return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]bool{"unpaired": false, "forgotten": true})
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Forgot the local credentials for", name, "(the bridge was not contacted)")
				return nil
			}
			ip, name, err := bridgeAddr(ctx, args[0])
			if err != nil {
				return err
			}
			var s bridge.Status
			if cmd.Name() == "pair" {
				s, err = bridge.Pair(ctx, ip, name, cmd.ErrOrStderr())
			} else {
				c, e := openBridge(ip, name)
				if e != nil {
					return e
				}
				defer c.Close()
				switch cmd.Name() {
				case "status":
					s, err = c.Status(ctx)
				case "unpair":
					if err = c.Unpair(ctx, name); errors.Is(err, bridge.ErrNotPaired) {
						return fmt.Errorf("%s does not know this computer anymore. "+
							"Next: benchpod wifi-bridge unpair --local-only %s", name, name)
					} else if err != nil {
						return err
					}
					if asJSON {
						return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]bool{"unpaired": true})
					}
					fmt.Fprintln(cmd.OutOrStdout(), "Unpaired", name)
					return nil
				case "update":
					if len(args) == 2 {
						if tag != "" {
							return usageErrorf("choose either a local image or --firmware-version")
						}
						s, err = c.Update(ctx, args[1], cmd.ErrOrStderr())
					} else {
						src := releaseBlobSource(tag)
						now, e := c.Status(ctx)
						if e != nil {
							return withPairHint(name, e)
						}
						sig, e := src.read(ctx, "blob-bridge.bin"+now.SigExt())
						if e != nil && now.Sig2 {
							return fmt.Errorf("this bridge needs the release's post-quantum signature (blob-bridge.bin.sig2): %w", e)
						}
						if e != nil {
							return e
						}
						if _, e = fwsign.Parse(sig); e != nil {
							return fmt.Errorf("invalid bridge signature: %w", e)
						}
						img, e := src.read(ctx, "blob-bridge.bin")
						if e != nil {
							return e
						}
						s, err = c.Install(ctx, append(sig, img...), fwsign.ReleaseKeys(), cmd.ErrOrStderr())
					}
				}
			}
			if err != nil {
				return withPairHint(name, err)
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(standaloneStatus{bridgeModeStandalone, bridgeGeneric, s})
			}
			if s.Slot == "" { // an EMC test build: off the network, no slot to report
				return nil
			}
			if cmd.Name() == "status" {
				fmt.Fprintf(cmd.OutOrStdout(), "Mode: %s\n", bridgeModeStandaloneText)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  slot=%s  pending=%t  ethernet=%t\nELF SHA256 %s\n", name, s.Version, s.Slot, s.Pending, s.Ethernet, s.Hash)
			return nil
		}}
		if cmd.Name() == "status" {
			cmd.Args = cobra.MaximumNArgs(1)
			cmd.Long = "Show a Wi-Fi bridge and its mode.\n\n" +
				"Without NAME: the bridge on the Ethernet port of the pod, as the pod sees it: its state,\n" +
				"network, signal and firmware, and what to do when something is wrong. The pod on USB is\n" +
				"used, or the one that --connection names. To change the network, use `benchpod set-wifi`.\n" +
				"With NAME: a standalone bridge that this computer is paired with."
		}
		if cmd.Name() == "update" {
			cmd.Args = cobra.RangeArgs(1, 2)
			cmd.Long = "Install the signed release, or a local signed image, over Wi-Fi.\n\n" +
				"FILE can also be a signed EMC test build (0.1.8-emc or later, on a bridge that runs 0.1.8 or later).\n" +
				"The bridge then leaves the Wi-Fi and transmits without a break. Hold its PAIR button for\n" +
				"3 seconds to go back to the normal firmware; its settings are kept."
			cmd.Flags().StringVar(&tag, "firmware-version", "", "Firmware release tag (default latest)")
		}
		if cmd.Name() == "unpair" {
			cmd.Flags().BoolVar(&localOnly, "local-only", false, "Forget the local credentials without contacting the bridge (after a factory reset)")
		}
		cmd.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
		root.AddCommand(cmd)
	}
	root.AddCommand(newBridgeModeCmd(g), newBridgeRestartCmd(g), newBridgeResetCmd(g))
	return root
}
