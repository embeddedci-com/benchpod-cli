package main

import (
	"context"
	"encoding/json"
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
	root := &cobra.Command{Use: "wifi-bridge", Short: "Pair, update and reset an Ethernet to Wi-Fi bridge"}
	for _, op := range []struct {
		use, short string
		timeout    time.Duration
	}{
		{"pair NAME", "Pair this computer using the bridge PAIR button", 70 * time.Second},
		{"status NAME", "Read authenticated firmware and Ethernet status", 15 * time.Second},
		{"unpair NAME", "Revoke and remove this computer's credentials (--local-only: only forget them)", 15 * time.Second},
		{"update NAME [FILE]", "Install the signed release or a local signed image over Wi-Fi", 3 * time.Minute},
	} {
		var asJSON, localOnly bool
		var tag string
		cmd := &cobra.Command{Use: op.use, Short: op.short, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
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
			ip, name, err := resolveBridge(ctx, args[0])
			if err != nil {
				return err
			}
			var s bridge.Status
			if cmd.Name() == "pair" {
				s, err = bridge.Pair(ctx, ip, name, cmd.ErrOrStderr())
			} else {
				c, e := bridge.New(ip, name)
				if e != nil {
					return e
				}
				defer c.Close()
				switch cmd.Name() {
				case "status":
					s, err = c.Status(ctx)
				case "unpair":
					if err = c.Unpair(ctx, name); err != nil {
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
						sig, e := src.read(ctx, "blob-bridge.bin.sig")
						if e != nil {
							return e
						}
						if len(sig) != 128 {
							return fmt.Errorf("invalid bridge signature size")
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
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(s)
			}
			if s.Slot == "" { // an EMC test build: off the network, no slot to report
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  slot=%s  pending=%t  ethernet=%t\nELF SHA256 %s\n", name, s.Version, s.Slot, s.Pending, s.Ethernet, s.Hash)
			return nil
		}}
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
	root.AddCommand(newBridgeResetCmd(g))
	return root
}
