package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/benchpodconfig"
	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
)

// Which DFU device is the pod we were told to flash?
//
// The STM32 ROM bootloader reports the MCU's unique ID as its USB serial string, and the pod's USB
// console carries the same 12 hex digits. flash-self learns that serial before the pod enters DFU
// (or from the cache of earlier contact), picks only the DFU device that has it, and pins dfu-util
// to it with -S. Every dfu-util listing and flash in this CLI goes through the functions here.

// dfuDevice is one STM32 ROM DFU device from `dfu-util -l`.
type dfuDevice struct {
	Serial string // MCU serial as dfu-util prints it; "" or "UNKNOWN" when unreadable
	Path   string // USB port path, e.g. "1-1"
}

// Readable reports whether the device has a serial that dfu-util can be pinned to.
func (d dfuDevice) Readable() bool {
	return d.Serial != "" && !strings.EqualFold(d.Serial, "UNKNOWN")
}

var dfuLineRe = regexp.MustCompile(`Found DFU: \[([0-9a-fA-F]{4}:[0-9a-fA-F]{4})\].*?path="([^"]*)".*?serial="([^"]*)"`)

// parseDfuDevices lists the STM32 ROM DFU devices in a `dfu-util -l` listing. A device shows up
// once per alt setting (flash, option bytes, ...); it is listed once here.
func parseDfuDevices(listing string) []dfuDevice {
	var devs []dfuDevice
	seen := map[dfuDevice]bool{}
	for _, line := range strings.Split(listing, "\n") {
		m := dfuLineRe.FindStringSubmatch(line)
		if m == nil || !strings.EqualFold(m[1], stmDfuVidPid) {
			continue
		}
		d := dfuDevice{Serial: strings.TrimSpace(m[3]), Path: m[2]}
		if !seen[d] {
			seen[d] = true
			devs = append(devs, d)
		}
	}
	return devs
}

// dfuListing runs `dfu-util -l` once.
func dfuListing(ctx context.Context, dfuPath string) string {
	lc, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _ := flashSelfCommandContext(lc, dfuPath, "-l").CombinedOutput()
	return string(out)
}

// listDfuDevices is the STM32 ROM DFU devices present now.
func listDfuDevices(ctx context.Context, dfuPath string) []dfuDevice {
	return parseDfuDevices(dfuListing(ctx, dfuPath))
}

// listingForSerial keeps the lines of a dfu-util listing that belong to the device with that
// serial (all of it when serial is empty), so the flash size is read from the right device.
func listingForSerial(listing, serial string) string {
	if serial == "" {
		return listing
	}
	var keep []string
	for _, line := range strings.Split(listing, "\n") {
		if m := dfuLineRe.FindStringSubmatch(line); m != nil && strings.EqualFold(m[3], serial) {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

// normalizeMCUSerial is a USB serial as the DFU bootloader writes it: upper case, 12 hex digits
// (a longer all-hex serial is cut to its first 12, the MCU's unique ID).
func normalizeMCUSerial(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) > 12 && regexp.MustCompile(`^[0-9A-F]+$`).MatchString(s) {
		s = s[:12]
	}
	return s
}

func serialsMatch(a, b string) bool {
	a, b = normalizeMCUSerial(a), normalizeMCUSerial(b)
	return a != "" && a == b
}

// dfuTarget says which DFU device flash-self may use.
type dfuTarget struct {
	serial string // the MCU serial to flash; "" when not known
	pod    string // the pod's short name ("30a9f1"), "" when not named
	source string // where serial came from, for the messages
	any    bool   // --any-dfu-device: no serial needed
	// prior is the DFU devices present before the pod was rebooted into DFU. With no serial known,
	// the one new device is the pod.
	prior []dfuDevice
	fresh bool
}

func podLabel(short string) string {
	if short == "" {
		return ""
	}
	return "benchpod-" + short
}

// describeDfuDevices lists devices, with the pod name each serial maps to when known.
func describeDfuDevices(devs []dfuDevice, names map[string]string) string {
	if len(devs) == 0 {
		return "  (no STM32 DFU devices found)\n"
	}
	var b strings.Builder
	for _, d := range devs {
		serial := d.Serial
		if !d.Readable() {
			serial = "(unreadable)"
		}
		fmt.Fprintf(&b, "  serial %s (USB port %s)", serial, d.Path)
		if n := names[normalizeMCUSerial(d.Serial)]; n != "" {
			fmt.Fprintf(&b, ": %s", podLabel(n))
		}
		b.WriteString("\n")
	}
	return b.String()
}

const dfuHowToProceed = "To go ahead, put only the pod you want to flash in DFU mode and unplug the other, or pass\n" +
	"--dfu-serial <serial> with the serial of the right device (--any-dfu-device skips the check when exactly\n" +
	"one DFU device is present)."

// pickDfuDevice chooses the device to flash from the ones present. ok=false with no error means
// keep waiting; an error is a refusal.
func pickDfuDevice(devs []dfuDevice, t dfuTarget, names map[string]string) (dev dfuDevice, ok bool, err error) {
	if t.serial != "" {
		for _, d := range devs {
			if serialsMatch(d.Serial, t.serial) {
				return d, true, nil
			}
		}
		return dfuDevice{}, false, nil
	}
	cands := devs
	if t.fresh {
		cands = nil
		for _, d := range devs {
			isNew := true
			for _, p := range t.prior {
				if p == d {
					isNew = false
				}
			}
			if isNew {
				cands = append(cands, d)
			}
		}
	}
	switch len(cands) {
	case 0:
		return dfuDevice{}, false, nil
	case 1:
		return cands[0], true, nil
	}
	return dfuDevice{}, false, fmt.Errorf("%d DFU devices are present and I cannot tell which one is the pod to flash:\n%s%s",
		len(cands), describeDfuDevices(cands, names), dfuHowToProceed)
}

// noDfuMatchError is the refusal when the wait ends without the pod's DFU device.
func noDfuMatchError(devs []dfuDevice, t dfuTarget, names map[string]string, wait time.Duration) error {
	if t.serial == "" {
		return fmt.Errorf("timed out after %s waiting for the STM32 DFU device (%s) to enumerate", wait, stmDfuVidPid)
	}
	who := "serial " + normalizeMCUSerial(t.serial)
	if t.pod != "" {
		who = podLabel(t.pod) + " (" + who + ", from " + t.source + ")"
	} else if t.source != "" {
		who += " (from " + t.source + ")"
	}
	if len(devs) == 0 {
		return fmt.Errorf("timed out after %s waiting for the DFU device of %s: no STM32 DFU device is present", wait, who)
	}
	return fmt.Errorf("not flashing: none of the DFU devices present is %s. Found:\n%s%s", who, describeDfuDevices(devs, names), dfuHowToProceed)
}

// knownPodNames is the cached serial -> pod short name map, for the messages.
func (g *globalFlags) knownPodNames() map[string]string {
	names := map[string]string{}
	if cfgPath, err := resolveConfigPath(g.configFile); err == nil {
		if cfg, err := benchpodconfig.Load(cfgPath); err == nil && cfg != nil {
			for pod, sn := range cfg.PodSerials {
				names[normalizeMCUSerial(sn)] = pod
			}
		}
	}
	return names
}

// cachedPodSerial is the MCU serial remembered for a pod short name.
func (g *globalFlags) cachedPodSerial(pod string) string {
	if cfgPath, err := resolveConfigPath(g.configFile); err == nil {
		return normalizeMCUSerial(benchpodconfig.PodSerial(cfgPath, pod))
	}
	return ""
}

// Seams for tests.
var (
	portSerialNumber = serialconsole.PortSerialNumber
	// learnPodSerial opens the named pod's console (which caches its serial) to learn it while the
	// pod is still running.
	learnPodSerial = func(g *globalFlags) {
		console, _, err := g.openBenchpodSerial("", 2*time.Second)
		if err == nil {
			_ = console.Close()
		}
	}
)

// rememberPodSerial caches the MCU serial of the pod behind an open console, once per pod: the
// pod's name comes from the console's identity (only asked when the serial is not cached yet).
func (g *globalFlags) rememberPodSerial(c *serialconsole.Console, path string) {
	sn := normalizeMCUSerial(portSerialNumber(path))
	if sn == "" || c == nil {
		return
	}
	cfgPath, err := resolveConfigPath(g.configFile)
	if err != nil {
		return
	}
	if _, known := g.knownPodNames()[sn]; known {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := c.Identity(ctx)
	if err != nil || !st.Known() {
		return
	}
	if _, err := benchpodconfig.SetPodSerial(cfgPath, st.ShortID, sn); err != nil {
		fmt.Fprintf(os.Stderr, "note: could not remember the serial of %s: %v\n", podLabel(st.ShortID), err)
	}
}

// resolveDfuTarget decides which DFU device flash-self may flash, before anything is rebooted.
func (g *globalFlags) resolveDfuTarget(f *flashSelfFlags) (dfuTarget, error) {
	if strings.TrimSpace(f.dfuSerial) != "" && f.anyDfu {
		return dfuTarget{}, usageErrorf("--dfu-serial and --any-dfu-device exclude each other")
	}
	pod := g.usbPodName()
	if s := normalizeMCUSerial(f.dfuSerial); s != "" {
		return dfuTarget{serial: s, pod: pod, source: "--dfu-serial"}, nil
	}
	t := dfuTarget{pod: pod, any: f.anyDfu}
	if pod != "" {
		if sn := g.cachedPodSerial(pod); sn != "" {
			t.serial, t.source = sn, "the serial cached for it from an earlier contact"
			return t, nil
		}
		if !f.enterDfu {
			learnPodSerial(g) // a running pod tells its serial; one already in DFU cannot
			if sn := g.cachedPodSerial(pod); sn != "" {
				t.serial, t.source = sn, "its USB console"
				return t, nil
			}
		}
		if !f.anyDfu && !f.enterDfu {
			return t, fmt.Errorf("--connection names %s, but its MCU serial is not known yet, so I cannot tell which DFU device is it. "+
				"Pass --dfu-serial <serial> (the serial dfu-util -l shows for that pod), pass --any-dfu-device to flash whatever single "+
				"DFU device is present, or plug the pod in while it runs (the CLI remembers its serial then)", podLabel(pod))
		}
		return t, nil
	}
	if dev := g.serialDevice(); dev != "" {
		if sn := normalizeMCUSerial(portSerialNumber(dev)); sn != "" {
			t.serial, t.source = sn, "the USB serial number of "+dev
		}
	}
	return t, nil
}
