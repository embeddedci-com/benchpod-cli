package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// A slot can hold the release's bytes (same SHA-256 and size as the manifest) and still be one
// the pod's firmware will not run: the firmware may report it as outdated against the image it
// was built with, or refuse it when it opens the slot to run code from it. blobsToInstall then
// installs it again, since a fresh install is what puts the slot back in a state the firmware
// accepts.

// The firmware's refusals that mean "this slot's code will not run here".
const (
	codeXIPUnavailable = "BP0083" // xip_unavailable: the xip or xip_prog slot
	codeSeqBlobMissing = "BP0108" // seq_blob_missing: the xip_seq slot (the sequence compiler)
)

// slotProbe asks the pod to run code from one slot. refused is true only when the firmware says
// the slot cannot run; anything else (an older firmware without the command, a busy bus, a
// board that cannot run code from the W25Q at all) is not a reason to install again.
type slotProbe func(ctx context.Context, c podCommander) (refused bool, why string)

// slotProbes are the slots the CLI can check this way.
var slotProbes = map[string]slotProbe{
	"xip":      xipSelftestProbe("usb"),
	"xip_prog": xipSelftestProbe("prog"),
	"xip_seq":  seqCompilerProbe,
}

// probeSource is the smallest sequence: compiled as a dry run, so the pod keeps nothing.
const probeSource = "def blob_probe(bp):\n    pass\n"

// seqCompilerProbe compiles probeSource on the pod (a dry run). The compiler runs from the
// xip_seq slot, so BP0108 means the firmware will not run that slot.
func seqCompilerProbe(ctx context.Context, c podCommander) (bool, string) {
	_, err := seq.Compile(ctx, c, &seq.Source{Text: probeSource}, true)
	return refusedWith(err, codeSeqBlobMissing)
}

// xipSelftestProbe runs the xip command's self-test of one image ("usb": slot xip, "prog": slot
// xip_prog), on boards where the firmware says it can run code from the W25Q.
func xipSelftestProbe(image string) slotProbe {
	return func(ctx context.Context, c podCommander) (bool, string) {
		raw, err := c.Command(ctx, map[string]any{"cmd": "xip"})
		if err != nil {
			return false, ""
		}
		var info struct {
			Supported bool `json:"supported"`
		}
		if json.Unmarshal(raw, &info) != nil || !info.Supported {
			return false, "" // the board cannot run code from the W25Q: no slot fixes that
		}
		raw, err = c.Command(ctx, map[string]any{"cmd": "xip", "selftest": true, "image": image})
		if err != nil {
			return refusedWith(err, codeXIPUnavailable)
		}
		var st struct {
			Selftest *struct {
				OK bool `json:"ok"`
			} `json:"selftest"`
		}
		if json.Unmarshal(raw, &st) == nil && st.Selftest != nil && !st.Selftest.OK {
			return true, "its self-test returned the wrong result"
		}
		return false, ""
	}
}

// refusedWith says whether err is the pod's refusal with code, and its reason.
func refusedWith(err error, code string) (bool, string) {
	var pe *tcpclient.PodError
	if errors.As(err, &pe) && pe.Code == code {
		why := strings.TrimSpace(pe.Reason)
		if why == "" {
			why = "refused"
		}
		return true, code + ": " + why
	}
	return false, ""
}

// refusedSlots runs the probe of every slot in names that the pod lists and that has one, and
// returns the slots the firmware refused to run, with the reason. A target that cannot send
// commands is not probed.
func refusedSlots(ctx context.Context, t blobTarget, slots []serialconsole.BlobSlot, names []string) map[string]string {
	c, ok := t.(podCommander)
	if !ok {
		return nil
	}
	listed := map[string]serialconsole.BlobSlot{}
	for _, s := range slots {
		listed[s.Name] = s
	}
	out := map[string]string{}
	for _, n := range names {
		probe, ok := slotProbes[n]
		s, listedHere := listed[n]
		if !ok || !listedHere || s.SHA256 == "" {
			continue // nothing to probe, or an empty slot (installed anyway)
		}
		if refused, why := probe(ctx, c); refused {
			out[n] = why
		}
	}
	return out
}

// reinstallReasons are the manifest entries blobsToInstall picks although the pod holds the
// same bytes, with why: the firmware reports the slot as outdated or missing, or refused to
// run it (refused, from refusedSlots).
func reinstallReasons(m blobsManifest, slots []serialconsole.BlobSlot, refused map[string]string) map[string]string {
	have := map[string]serialconsole.BlobSlot{}
	for _, s := range slots {
		have[s.Name] = s
	}
	out := map[string]string{}
	for _, e := range m.Blobs {
		s, ok := have[e.Name]
		if !ok || e.Size == 0 || e.File == "" || !sameBlob(s, e) {
			continue
		}
		switch {
		case refused[e.Name] != "":
			out[e.Name] = "the firmware will not run it (" + refused[e.Name] + ")"
		case s.NeedsInstall():
			out[e.Name] = "the firmware reports it as " + s.State
		}
	}
	return out
}

// sameBlob says whether the slot holds the manifest entry's bytes.
func sameBlob(s serialconsole.BlobSlot, e blobEntry) bool {
	return strings.EqualFold(s.SHA256, e.SHA256) && s.Size == e.Size
}

// checkReinstalled checks, after an install, the slots that were installed again although they
// already held the same bytes (reasons). A slot the firmware still reports as outdated or
// missing, or still refuses to run, gets a warning: installing it again will not help, the
// blobs most likely belong to another firmware build than the one the pod runs.
func checkReinstalled(ctx context.Context, t blobTarget, src blobSource, done []blobEntry, reasons map[string]string, w io.Writer) {
	var names []string
	for _, e := range done {
		if reasons[e.Name] != "" && e.Name != "esp" { // esp: the C3 may still be restarting
			names = append(names, e.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	slots, err := t.Blobs(ctx)
	if err != nil {
		return
	}
	state := map[string]serialconsole.BlobSlot{}
	for _, s := range slots {
		state[s.Name] = s
	}
	refused := refusedSlots(ctx, t, slots, names)
	for _, n := range names {
		why := refused[n]
		if s, ok := state[n]; ok && s.NeedsInstall() {
			why = "the firmware reports it as " + s.State
		}
		if why == "" {
			fmt.Fprintf(w, "blobs: %s: no explicit refusal on recheck\n", n)
			continue
		}
		fmt.Fprintf(w, "blobs: WARNING: %s is installed, but %s.\n"+
			"  The blobs from %s may not belong to the firmware the pod runs: install the ones that do\n"+
			"  (`benchpod install-blobs --force --release <its tag>`, or `--dir <build>/blobs` for a local build).\n",
			n, why, src)
	}
}

// Factory acceptance needs positive evidence. The normal repair path also
// works on older boards, where a missing probe alone cannot justify a write.
func verifyFactorySlots(ctx context.Context, t blobTarget, src blobSource) error {
	release := strings.TrimPrefix(t.Release(ctx), "v")
	if release == "" {
		return errors.New("cannot verify blobs without the running release")
	}
	format2 := takesSigFormat2(ctx, t)
	return checkFactoryReadback(ctx, t, src, func(e blobEntry) error {
		data, err := fetchBlob(ctx, src, e)
		if err != nil {
			return err
		}
		sig := checkBlobSignature(ctx, src, e, data, format2)
		return requireBlobRelease(e, sig, data, release)
	})
}

func checkFactoryReadback(ctx context.Context, t blobTarget, src blobSource, authenticate func(blobEntry) error) error {
	c, ok := t.(podCommander)
	if !ok {
		return errors.New("cannot verify executable slots on this transport")
	}
	slots, err := t.Blobs(ctx)
	if err != nil {
		return fmt.Errorf("read back blob slots: %w", err)
	}
	m, err := loadBlobsManifest(ctx, src)
	if err != nil {
		return err
	}
	entries := map[string]blobEntry{}
	for _, e := range m.Blobs {
		if _, dup := entries[e.Name]; dup {
			return fmt.Errorf("duplicate manifest slot %s", e.Name)
		}
		entries[e.Name] = e
	}
	seen := map[string]bool{}
	for _, s := range slots {
		if seen[s.Name] {
			return fmt.Errorf("duplicate pod slot %s", s.Name)
		}
		seen[s.Name] = true
		// Firmware may have no built-in bridge expectation. The release
		// manifest still has to establish the exact contents of this slot.
		bridgeUnknown := s.Name == "bridge" && s.State == "unknown"
		e, found := entries[s.Name]
		if !found || e.Size <= 0 || e.File != "blob-"+s.Name+".bin" || e.Version != s.Version || e.SHA256 == "" || !sameBlob(s, e) || (s.State != "ok" && !bridgeUnknown) {
			return fmt.Errorf("slot %s failed release readback (%s)", s.Name, s.State)
		}
		if err := authenticate(e); err != nil {
			return err
		}
	}
	for _, n := range []string{"gw0", "gw1", "gw2", "xip", "xip_prog", "xip_seq"} {
		if !seen[n] {
			return fmt.Errorf("required slot %s missing", n)
		}
	}
	for _, image := range []string{"usb", "prog"} {
		raw, err := c.Command(ctx, map[string]any{"cmd": "xip", "selftest": true, "image": image})
		if err != nil {
			return fmt.Errorf("XIP %s self-test: %w", image, err)
		}
		var result struct{ Selftest struct{ OK bool } }
		if json.Unmarshal(raw, &result) != nil || !result.Selftest.OK {
			return fmt.Errorf("XIP %s self-test not confirmed", image)
		}
	}
	_, err = seq.Compile(ctx, c, &seq.Source{Text: probeSource}, true)
	if err != nil {
		return fmt.Errorf("sequence compiler probe: %w", err)
	}
	return nil
}
