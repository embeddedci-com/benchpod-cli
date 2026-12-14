package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// sig-lock: the pod's {"cmd":"sig_lock"} (feature sig_lock). Two locks that no network command
// undoes (only the pod's USB serial console clears them): only format 2 manifests (.sig2), and revoking a signing key. Both need a
// confirm word, which the CLI asks for (or --yes for scripts).

const (
	confirmRequirePQ = "require-pq"
	confirmRevoke    = "revoke-key"
)

var (
	sigLockKinds = []string{"ed25519", "lms", "lms-release"}
	keyIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{16}$`)
)

type sigLockOpts struct {
	requirePQ bool
	force     bool
	revoke    string
	kind      string
	yes       bool
}

type sigLockKey struct {
	Kind    string `json:"kind"`
	KeyID   string `json:"key_id"`
	Revoked bool   `json:"revoked"`
	// InLoader: the boot loader trusts the key too (nil: no loader below the firmware, or an older firmware).
	InLoader *bool `json:"in_loader"`
}

type sigLockReply struct {
	SigPolicy         string       `json:"sig_policy"`
	Keys              []sigLockKey `json:"keys"`
	RevokedReleaseKey []string     `json:"revoked_release_keys"`
	Warning           string       `json:"warning"`
	LoaderVersion     *int         `json:"loader_version"`
}

func newSigLockCmd(g *globalFlags) *cobra.Command {
	o := &sigLockOpts{}
	cmd := &cobra.Command{
		Use:   "sig-lock",
		Short: "Show or tighten the pod's signature lock (format 2 only, key revocation)",
		Long: "Show the pod's signature lock, or set one of its two locks. No command over the network\n" +
			"undoes them: only `sig-lock clear confirm` on the pod's USB serial console clears them.\n" +
			"After interrupted maintenance, verify the locks again. A full locked log may need USB service.\n\n" +
			"  benchpod sig-lock                                    show the policy and the keys\n" +
			"  benchpod sig-lock --require-pq [--force]             accept only format 2 manifests (.sig2)\n" +
			"  benchpod sig-lock --revoke <id> --kind <kind>        refuse a signing key for good\n\n" +
			"--require-pq is refused unless the running firmware was installed from a format 2\n" +
			"manifest; --force sets it anyway. --kind is ed25519, lms or lms-release; <id> is the\n" +
			"16 hex digit key id (`benchpod sig-lock` lists the built-in keys).\n\n" +
			"A change asks you to type its confirm word (require-pq or revoke-key); --yes skips the\n" +
			"question for scripts. Without a terminal and without --yes the command refuses.\n" +
			"Needs a firmware with the sig_lock feature. Works over USB, a paired LAN computer and\n" +
			"embeddedci.com (an organization owner or admin).",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return fmt.Errorf("sig-lock: open output: %w", err)
			}
			defer closeOut()
			return runSigLock(g, *o, os.Stdin, out, os.Stderr)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.requirePQ, "require-pq", false, "from now on accept only format 2 manifests (.sig2)")
	f.BoolVar(&o.force, "force", false, "with --require-pq: set it even if the running firmware was not installed from a format 2 manifest")
	f.StringVar(&o.revoke, "revoke", "", "revoke the signing key with this id (16 hex digits)")
	f.StringVar(&o.kind, "kind", "", "kind of the key to revoke: ed25519, lms or lms-release")
	f.BoolVar(&o.yes, "yes", false, "do not ask for the confirm word")
	return cmd
}

// sigLockRequest checks the options and builds the pod's request and the confirm word ("" for a
// plain status read).
func sigLockRequest(o sigLockOpts) (map[string]any, string, error) {
	if o.requirePQ && o.revoke != "" {
		return nil, "", usageErrorf("sig-lock: use --require-pq or --revoke, not both")
	}
	if o.force && !o.requirePQ {
		return nil, "", usageErrorf("sig-lock: --force goes with --require-pq")
	}
	if o.kind != "" && o.revoke == "" {
		return nil, "", usageErrorf("sig-lock: --kind goes with --revoke")
	}
	switch {
	case o.requirePQ:
		req := map[string]any{"cmd": "sig_lock", "require_pq": true, "confirm": confirmRequirePQ}
		if o.force {
			req["force"] = true
		}
		return req, confirmRequirePQ, nil
	case o.revoke != "":
		id := strings.TrimSpace(o.revoke)
		if !keyIDPattern.MatchString(id) {
			return nil, "", usageErrorf("sig-lock: --revoke wants a key id of 16 hex digits, got %q", o.revoke)
		}
		kind := strings.ToLower(strings.TrimSpace(o.kind))
		valid := false
		for _, k := range sigLockKinds {
			valid = valid || k == kind
		}
		if !valid {
			return nil, "", usageErrorf("sig-lock: --kind must be ed25519, lms or lms-release (got %q)", o.kind)
		}
		return map[string]any{"cmd": "sig_lock", "revoke": strings.ToLower(id), "kind": kind, "confirm": confirmRevoke}, confirmRevoke, nil
	}
	return map[string]any{"cmd": "sig_lock"}, "", nil
}

func runSigLock(g *globalFlags, o sigLockOpts, in io.Reader, out, warn io.Writer) error {
	req, word, err := sigLockRequest(o)
	if err != nil {
		return err
	}
	if word != "" && !o.yes {
		if !stdinIsTerminal() {
			return usageErrorf("sig-lock: this cannot be undone in software; there is no terminal to ask on, so pass --yes")
		}
		what := "Only format 2 manifests (.sig2) will be accepted from now on."
		if word == confirmRevoke {
			what = fmt.Sprintf("Signing key %s (%s) will be refused from now on.", req["revoke"], req["kind"])
		}
		fmt.Fprintf(warn, "%s\nOnly `sig-lock clear confirm` on the pod's USB serial console undoes this (a DFU install does not).\nType %s to continue: ", what, word)
		line, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(line) != word {
			return errors.New("sig-lock: aborted, nothing was changed")
		}
	}
	ctx, cancel, t, err := g.podClient("sig-lock", 20*time.Second)
	if err != nil {
		return err
	}
	defer cancel()
	rep, err := sigLockCommand(ctx, t.client, req)
	if err != nil {
		return fmt.Errorf("sig-lock: %w", err)
	}
	if rep.Warning != "" {
		fmt.Fprintf(warn, "warning: %s\n", rep.Warning)
	}
	switch {
	case o.requirePQ:
		fmt.Fprintf(out, "Pod at %s now accepts format 2 manifests only (policy %s).\n", t.where(), rep.SigPolicy)
	case o.revoke != "":
		fmt.Fprintf(out, "Pod at %s now refuses the %s key %s.\n", t.where(), req["kind"], req["revoke"])
	default:
		fmt.Fprintf(out, "Signature lock of the pod at %s: %s\n", t.where(), sigPolicyText(rep.SigPolicy))
	}
	printSigLockKeys(out, rep)
	return nil
}

func sigPolicyText(p string) string {
	switch p {
	case "pq-required":
		return p + " (only format 2 manifests are accepted)"
	case "format1-allowed":
		return p + " (format 1 and format 2 manifests are accepted)"
	}
	return valueOr(p, "unknown")
}

func printSigLockKeys(out io.Writer, rep sigLockReply) {
	if len(rep.Keys) > 0 {
		withLoader := false
		for _, k := range rep.Keys {
			withLoader = withLoader || k.InLoader != nil
		}
		if withLoader {
			fmt.Fprintf(out, "%-12s %-18s %-9s %s\n", "KIND", "KEY ID", "STATE", "IN LOADER")
		} else {
			fmt.Fprintf(out, "%-12s %-18s %s\n", "KIND", "KEY ID", "STATE")
		}
		for _, k := range rep.Keys {
			state := "trusted"
			if k.Revoked {
				state = "revoked"
			}
			if !withLoader {
				fmt.Fprintf(out, "%-12s %-18s %s\n", k.Kind, k.KeyID, state)
				continue
			}
			in := "n/a"
			if k.InLoader != nil {
				in = "no"
				if *k.InLoader {
					in = "yes"
				}
			}
			fmt.Fprintf(out, "%-12s %-18s %-9s %s\n", k.Kind, k.KeyID, state, in)
		}
	}
	if rep.LoaderVersion != nil {
		fmt.Fprintf(out, "Boot loader version: %d (a key not in the loader needs `benchpod loader-update`)\n", *rep.LoaderVersion)
	}
	if len(rep.RevokedReleaseKey) > 0 {
		fmt.Fprintf(out, "Revoked lms-release keys: %s\n", strings.Join(rep.RevokedReleaseKey, ", "))
	}
}

// sigLockCommand sends one sig_lock request and parses the reply.
func sigLockCommand(ctx context.Context, c podCommander, req map[string]any) (sigLockReply, error) {
	var rep sigLockReply
	data, err := c.Command(ctx, req)
	if err != nil {
		if isUnknownCommand(err) {
			return rep, errors.New("this pod's firmware has no sig_lock command; update it (`benchpod flash-self`)")
		}
		return rep, err
	}
	if err := json.Unmarshal(data, &rep); err != nil {
		return rep, fmt.Errorf("unexpected reply %s", strings.TrimSpace(string(data)))
	}
	return rep, nil
}
