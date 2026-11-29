package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// loader-update: the pod's {"cmd":"loader_update"} (feature loader_update). It writes the boot
// loader of the running release over the running loader. A power cut during the write (about
// 0.1 s) leaves no working loader, so the write needs a confirm word, like sig-lock.

const confirmLoaderUpdate = "update-loader"

type loaderUpdateOpts struct {
	check bool
	yes   bool
}

type loaderUpdateReply struct {
	Result               string `json:"result"`
	Reason               string `json:"reason"`
	LoaderVersion        *int   `json:"loader_version"`
	ReleaseLoaderVersion *int   `json:"release_loader_version"`
	Sectors              int    `json:"sectors"`
	Us                   int    `json:"us"`
}

func newLoaderUpdateCmd(g *globalFlags) *cobra.Command {
	o := &loaderUpdateOpts{}
	cmd := &cobra.Command{
		Use:   "loader-update",
		Short: "Replace the pod's boot loader with the one in the running firmware's release",
		Long: "Write the boot loader of the running firmware's release over the pod's boot loader.\n" +
			"An update over the air installs only the firmware; this brings a new loader (new\n" +
			"signing keys, fixes) onto the pod without USB DFU.\n\n" +
			"  benchpod loader-update --check    only check: would it update, and if not, why\n" +
			"  benchpod loader-update            check, then write after you type update-loader\n\n" +
			"The write takes about 0.1 s. A power cut during it leaves the pod without a working\n" +
			"loader; it then needs BOOT0 and USB DFU (`benchpod flash-self`). Keep the pod powered.\n" +
			"The new loader runs from the next reset. --yes skips the question for scripts; without a\n" +
			"terminal and without --yes the command refuses.\n" +
			"Needs a firmware with the loader_update feature. Works over USB, a paired LAN computer\n" +
			"and embeddedci.com (an organization owner or admin).",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return fmt.Errorf("loader-update: open output: %w", err)
			}
			defer closeOut()
			return runLoaderUpdate(g, *o, os.Stdin, out, os.Stderr)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.check, "check", false, "only check, do not write")
	f.BoolVar(&o.yes, "yes", false, "do not ask for the confirm word")
	return cmd
}

func versionText(v *int) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%d", *v)
}

func runLoaderUpdate(g *globalFlags, o loaderUpdateOpts, in io.Reader, out, warn io.Writer) error {
	if o.check && o.yes {
		return usageErrorf("loader-update: --yes goes with a write, not with --check")
	}
	if !o.check && !o.yes && !stdinIsTerminal() {
		return usageErrorf("loader-update: there is no terminal to ask on, so pass --yes (or --check to only check)")
	}
	ctx, cancel, t, err := g.podClient("loader-update", 30*time.Second)
	if err != nil {
		return err
	}
	defer cancel()
	chk, err := loaderUpdateCommand(ctx, t.client, map[string]any{"cmd": "loader_update"})
	if err != nil {
		return fmt.Errorf("loader-update: %w", err)
	}
	fmt.Fprintf(out, "Boot loader of the pod at %s: version %s, this firmware's release has %s.\n",
		t.where(), versionText(chk.LoaderVersion), versionText(chk.ReleaseLoaderVersion))
	switch chk.Result {
	case "would-update":
		fmt.Fprintln(out, "Result: would-update (the loader can be replaced).")
	case "same":
		fmt.Fprintln(out, "Result: same. The pod already has the loader of this release; nothing to do.")
		if chk.Reason != "" {
			fmt.Fprintf(out, "%s\n", chk.Reason)
		}
		return nil
	default:
		fmt.Fprintf(out, "Result: %s\n", valueOr(chk.Result, "unknown"))
		if chk.Reason != "" {
			fmt.Fprintf(out, "Reason: %s\n", chk.Reason)
		}
		if o.check {
			return nil
		}
		return fmt.Errorf("loader-update: not updating (%s)", valueOr(chk.Result, "unknown"))
	}
	if o.check {
		return nil
	}
	if !o.yes {
		fmt.Fprintf(warn, "The loader is written in about 0.1 s with interrupts off. A power cut during it leaves the pod\n"+
			"without a working loader; it then needs BOOT0 and USB DFU. Keep the pod powered.\n"+
			"Type %s to continue: ", confirmLoaderUpdate)
		line, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(line) != confirmLoaderUpdate {
			return errors.New("loader-update: aborted, nothing was changed")
		}
	}
	rep, err := loaderUpdateCommand(ctx, t.client, map[string]any{"cmd": "loader_update", "confirm": confirmLoaderUpdate})
	if err != nil {
		return fmt.Errorf("loader-update: %w", err)
	}
	if rep.Result != "done" {
		return fmt.Errorf("loader-update: the pod answered %q%s", rep.Result, reasonSuffix(rep.Reason))
	}
	fmt.Fprintf(out, "Boot loader replaced (version %s, %d sectors, %d us with interrupts off). It runs from the next reset.\n",
		versionText(rep.LoaderVersion), rep.Sectors, rep.Us)
	return nil
}

func reasonSuffix(r string) string {
	if r == "" {
		return ""
	}
	return ": " + r
}

// loaderUpdateCommand sends one loader_update request and parses the reply.
func loaderUpdateCommand(ctx context.Context, c podCommander, req map[string]any) (loaderUpdateReply, error) {
	var rep loaderUpdateReply
	data, err := c.Command(ctx, req)
	if err != nil {
		if isUnknownCommand(err) {
			return rep, errors.New("this pod's firmware has no loader_update command; update it (`benchpod flash-self`)")
		}
		return rep, err
	}
	if err := json.Unmarshal(data, &rep); err != nil {
		return rep, fmt.Errorf("unexpected reply %s", strings.TrimSpace(string(data)))
	}
	return rep, nil
}
