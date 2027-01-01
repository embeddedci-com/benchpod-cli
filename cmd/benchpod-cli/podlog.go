package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// The pod's recent log (firmware after 4.2.9, feature pod_log): about 3 KB in the pod's RAM, read a page
// at a time. T0; an unpaired LAN computer is refused.

const podLogMissing = "this firmware cannot return its log; update the pod's firmware (newer than 4.2.9)"

// podLogMaxPages ends the read on a pod that logs faster than it is read: several times the whole log.
const podLogMaxPages = 32

func newPodLogCmd(g *globalFlags) *cobra.Command {
	var previous, asJSON bool
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Print the pod's recent log",
		Long: "Print the pod's recent log (firmware newer than 4.2.9): the last 3 KB or so since it started,\n" +
			"each line with the pod's uptime in seconds in front. For a support question without a serial\n" +
			"console. It has IP addresses and the device ID, but never Wi-Fi names, passwords, tokens or keys.\n" +
			"Works over Ethernet, Wi-Fi, --connection usb and embeddedci.com.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return err
			}
			defer closeOut()
			return runPodLog(g, previous, asJSON, out, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().BoolVar(&previous, "previous", false, "Print the log of the boot before the pod crashed instead")
	cmd.Flags().BoolVar(&asJSON, "json", false, `Print {"log", "previous"}: this boot's log and the one before a crash ("" without)`)
	cmd.MarkFlagsMutuallyExclusive("previous", "json")
	return cmd
}

func runPodLog(g *globalFlags, previous, asJSON bool, out, errOut io.Writer) error {
	ctx, cancel, t, err := g.podClient("log", 30*time.Second)
	if err != nil {
		return err
	}
	defer cancel()
	text, crashed, err := podLog(ctx, t.client, previous)
	if err != nil {
		return fmt.Errorf("log: %w", err)
	}
	if asJSON {
		both := struct {
			Log      string `json:"log"`
			Previous string `json:"previous"`
		}{Log: text}
		if crashed {
			if both.Previous, _, err = podLog(ctx, t.client, true); err != nil {
				return fmt.Errorf("log: %w", err)
			}
		}
		return json.NewEncoder(out).Encode(both)
	}
	if text == "" && previous {
		fmt.Fprintf(errOut, "The pod at %s has no log of a boot that crashed.\n", t.where())
		return nil
	}
	_, err = io.WriteString(out, text)
	return err
}

// podLog joins the pages of the log. crashed: the pod also has the log of a boot that crashed.
func podLog(ctx context.Context, c podCommander, previous bool) (text string, crashed bool, err error) {
	var b strings.Builder
	at := uint32(0)
	for range podLogMaxPages {
		req := map[string]any{"cmd": "log", "from": at}
		if previous {
			req["boot"] = "prev"
		}
		data, err := c.Command(ctx, req)
		if err != nil {
			if isUnknownCommand(err) {
				return "", false, errors.New(podLogMissing)
			}
			return "", false, err
		}
		var page struct {
			From *uint32 `json:"from"`
			Next uint32  `json:"next"`
			End  uint32  `json:"end"`
			Prev bool    `json:"prev"`
			Text string  `json:"text"`
		}
		if err := json.Unmarshal(data, &page); err != nil || page.From == nil {
			return "", false, fmt.Errorf("unexpected reply %s", strings.TrimSpace(string(data)))
		}
		// The lines between were pushed out while we read: do not join two halves.
		if *page.From != at && b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		b.WriteString(page.Text)
		crashed = page.Prev
		if page.Next == page.End || page.Next == *page.From {
			break
		}
		at = page.Next
	}
	return b.String(), crashed, nil
}
