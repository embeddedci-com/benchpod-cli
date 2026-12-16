package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/fwsign"
	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
	"github.com/spf13/cobra"
)

// flash-self writes the bench pod's OWN firmware over USB, with no SWD probe, by
// driving the device's ROM USB DFU bootloader through dfu-util. This is the
// STM32 counterpart to the RP2350 drag-and-drop UF2 flow. (The separate `flash`
// command, by contrast, flashes a target/DUT wired to the pod's SWD pins.)
//
// A first-time user runs `benchpod flash-self` with NO arguments: the prebuilt
// firmware is fetched from the public release repo, the pod is detected in DFU
// mode (with on-screen guidance if it isn't yet), and dfu-util writes it — no
// toolchain, no manual download. A path or URL argument overrides the fetch.

// flashSelfTimeout bounds a whole flash session (download + wait + write).
const flashSelfTimeout = 5 * time.Minute

// stmDfuBaseAddr is the STM32 main-flash base address; firmware is written here.
const stmDfuBaseAddr = "0x08000000"

// stmDfuVidPid is how the STM32 ROM bootloader enumerates (ST DFU).
const stmDfuVidPid = "0483:df11"

// defaultFirmwareRepo is the PUBLIC GitHub repo that hosts prebuilt bench pod
// firmware binaries (the firmware source repo is private). defaultFirmwareAsset
// is the STM32 release asset name. Together they form the default fetch URL.
const (
	defaultFirmwareRepo  = "embeddedci-com/benchpod-firmware"
	defaultFirmwareAsset = "bench_pod_stm32.bin"
)

// Test seams over os/exec and net/http.
var (
	flashSelfLookPath       = exec.LookPath
	flashSelfCommandContext = exec.CommandContext
	flashSelfHTTPClient     = http.DefaultClient
)

// flashSelfFlags holds the flash-self-specific (non-global) flags.
type flashSelfFlags struct {
	address     string
	dfuUtil     string
	noLeave     bool
	enterDfu    bool
	wait        time.Duration
	firmwareURL string
	firmwareVer string
	skipBlobs   bool
	blobsDir    string
	network     bool
	dryRun      bool // --dry-run: stage and verify through embeddedci.com, write nothing
	// allowUnsigned flashes a downloaded image whose signature is missing or does not check out.
	allowUnsigned   bool
	signedOnly      bool
	expectedRelease string
	// dfuSerial pins the flash to the DFU device with this MCU serial; anyDfu accepts the one DFU
	// device present without knowing whose it is.
	dfuSerial string
	anyDfu    bool
}

// firmwareReleaseURL returns the GitHub release download URL for the STM32
// firmware: the latest release by default, or a specific tag when pinned.
func firmwareReleaseURL(version string) string {
	v := strings.TrimSpace(version)
	if v == "" || v == "latest" {
		return fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", defaultFirmwareRepo, defaultFirmwareAsset)
	}
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", defaultFirmwareRepo, v, defaultFirmwareAsset)
}

// requireSignature refuses a downloaded image whose signature is missing or wrong, unless
// --allow-unsigned. A local file (your own build) is only reported on.
func (f *flashSelfFlags) requireSignature(location string, r fwsign.Report) error {
	if f.signedOnly || f.expectedRelease != "" {
		if f.allowUnsigned {
			return usageErrorf("--allow-unsigned conflicts with release verification")
		}
		if r.Result != fwsign.ResultOK || r.Manifest == nil || !strings.HasPrefix(r.KeyName, "release-") {
			return fmt.Errorf("refusing DFU: expected a valid release signature, got %s (%s)", r.Result, r.KeyName)
		}
		if f.expectedRelease != "" && r.Manifest.ReleaseString() != strings.TrimPrefix(f.expectedRelease, "v") {
			return fmt.Errorf("signed release %s does not match %s", r.Manifest.ReleaseString(), f.expectedRelease)
		}
		return nil
	}
	if !isHTTPURL(location) || f.allowUnsigned || r.Result == fwsign.ResultOK {
		return nil
	}
	return fmt.Errorf("the downloaded firmware's signature is %s: not flashing it (pass --allow-unsigned to flash it anyway)", r.Result)
}

// loopbackURL says whether an http URL points at this computer (a local test server).
func loopbackURL(u string) bool {
	rest := strings.TrimPrefix(u, "http://")
	host := rest
	if i := strings.IndexAny(rest, "/:"); i >= 0 {
		host = rest[:i]
	}
	return host == "localhost" || host == "127.0.0.1" || strings.HasPrefix(rest, "[::1]")
}

// isHTTPURL reports whether s is an http(s) URL (vs a local file path).
func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// dfuUtilDownloadArgs builds the dfu-util argument list to write `file` to the
// dfuLeaveBenign reports whether a failing dfu-util run in fact flashed the pod. With `:leave`
// the bootloader starts the new firmware at once, so dfu-util's final status poll finds no
// device ("Error during download get_status") and it exits 74, after "File downloaded
// successfully". That run succeeded; anything else did not.
func dfuLeaveBenign(leave bool, output string) bool {
	return leave && strings.Contains(output, "File downloaded successfully")
}

// STM32 main flash. The trailing `:leave` makes the bootloader start the new
// firmware once the download verifies, instead of staying in DFU.
// With a serial, `-S <serial>` pins dfu-util to that one device.
func dfuUtilDownloadArgs(address string, leave bool, file, serial string) []string {
	addr := address
	if leave {
		addr += ":leave"
	}
	args := []string{}
	if serial != "" {
		args = append(args, "-d", stmDfuVidPid, "-S", serial)
	}
	return append(args, "-a", "0", "--dfuse-address", addr, "-D", file)
}

func newFlashSelfCmd(g *globalFlags) *cobra.Command {
	f := &flashSelfFlags{}
	cmd := &cobra.Command{
		Use:   "flash-self [firmware.bin | URL]",
		Short: "Flash the pod's own firmware over USB DFU (STM32, no SWD probe)",
		Long: "Flash the pod's OWN firmware over USB using its ROM DFU bootloader\n" +
			"(via dfu-util) — the STM32 counterpart of the RP2350 drag-and-drop UF2 flow.\n" +
			"This is NOT the same as `flash`, which programs a target wired to the pod.\n\n" +
			"With no argument the latest prebuilt firmware is fetched automatically from\n" +
			"the public release repo — no toolchain or manual download needed. Pass a\n" +
			"local .bin path or an http(s) URL to flash that instead.\n\n" +
			"The pod must be in its DFU bootloader; if it isn't, this prints how to get\n" +
			"there and waits (use --enter-dfu to reboot a running pod automatically).\n\n" +
			"The release's signature (bench_pod_stm32.bin.sig, or <file>.sig next to a local\n" +
			"file) is checked before writing. A downloaded image must be signed with a key\n" +
			"this CLI knows (--allow-unsigned flashes it anyway); a local file is only\n" +
			"reported on. Downloads must use https.\n\n" +
			"Only the DFU device of the pod --connection names is flashed (matched by its MCU\n" +
			"serial, which the CLI remembers from earlier USB contact); otherwise it refuses and\n" +
			"lists the DFU devices. --dfu-serial or --any-dfu-device cover a pod whose serial is unknown.\n\n" +
			"Requires dfu-util on PATH (`brew install dfu-util`; the Homebrew cask pulls\n" +
			"it in automatically).\n\n" +
			"--network updates over the pod's network API instead, with no dfu-util and no\n" +
			"bootloader: over its USB network adapter (firmware 3.9.0+) or, with --connection\n" +
			"<address>, over Ethernet or Wi-Fi. The image is staged in the pod's PSRAM and\n" +
			"SHA-256 verified before the pod writes it to flash and restarts. DFU stays the\n" +
			"default because it also recovers a pod whose firmware does not run.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cc *cobra.Command, args []string) error {
			_, cloud := g.explicitCloud()
			strict := f.signedOnly || f.expectedRelease != ""
			if strict && (cloud || f.network || f.allowUnsigned) {
				return usageErrorf("release verification requires USB DFU without --allow-unsigned")
			}
			if name, ok := g.explicitCloud(); ok {
				return runFlashSelfCloud(g, f, func(name string) bool { return cc.Flags().Changed(name) }, args, name)
			}
			if f.dryRun {
				return usageErrorf("--dry-run is for an update through embeddedci.com (--connection embeddedci:<name>)")
			}
			if f.network {
				return runFlashSelfNetwork(g, f, func(name string) bool { return cc.Flags().Changed(name) }, args)
			}
			if _, err := g.usbDevice("flash-self"); err != nil {
				return err
			}
			// Which DFU device is the pod to flash: decided before anything is rebooted.
			target, err := g.resolveDfuTarget(f)
			if err != nil {
				return err
			}
			bin := strings.TrimSpace(f.dfuUtil)
			if bin == "" {
				bin = "dfu-util"
			}
			dfuPath, err := flashSelfLookPath(bin)
			if err != nil {
				return fmt.Errorf("dfu-util not found on PATH — install it with `brew install dfu-util`: %w", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), g.effectiveTimeout(flashSelfTimeout))
			defer cancel()

			// 1. Resolve the firmware image (local file, explicit URL, or the
			//    default latest release), downloading to a temp file if needed.
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			file, location, cleanup, err := f.resolveFirmware(ctx, arg)
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				return err
			}
			// Check the release's signature (<asset>.sig): a download must check out (a local file
			// is only reported on, for your own builds).
			if strict {
				// Verify and flash the same private snapshot even when a nearby
				// build or cache refresh replaces the caller's file.
				data, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				tmp, err := os.CreateTemp("", "benchpod-release-*.bin")
				if err != nil {
					return err
				}
				defer os.Remove(tmp.Name())
				_, writeErr := tmp.Write(data)
				closeErr := tmp.Close()
				if err := errors.Join(writeErr, closeErr); err != nil {
					return err
				}
				file = tmp.Name()
				src, name := sigSourceOf(location)
				sig, _ := readSig(ctx, src, name)
				report := fwsign.Check(sig, data, fwsign.TargetFirmware)
				if err := f.requireSignature(location, report); err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "Verified %s, release %s, SHA-256 %x\n", report.KeyName, report.Manifest.ReleaseString(), sha256.Sum256(data))
			} else if err := f.requireSignature(location, checkFirmwareSignature(ctx, location, file)); err != nil {
				return err
			}

			// The pod as it is now, for the firmware report (nothing when it is already in DFU).
			var before podVersions
			if !g.fwReportOptOut() && len(listDfuDevices(ctx, dfuPath)) == 0 {
				before = g.runningPodVersions()
			}

			// 2. Make sure the pod is in DFU mode (guiding the user if not).
			dev, err := ensureDfuReady(ctx, g, f, dfuPath, target)
			if err != nil {
				return err
			}

			// 3. Refuse an image that does not fit this pod's flash (a 1 MB H563 cannot take
			//    firmware built for the 2 MB part).
			if err := checkImageFitsPod(ctx, dfuPath, file, dev.Serial); err != nil {
				return err
			}

			// 4. Hand off to dfu-util.
			dfuArgs := dfuUtilDownloadArgs(f.address, !f.noLeave, file, pinSerial(dev))
			fmt.Fprintf(os.Stderr, "flash-self: flashing — %s %s\n", dfuPath, strings.Join(dfuArgs, " "))
			c := flashSelfCommandContext(ctx, dfuPath, dfuArgs...)
			var out bytes.Buffer // also kept, to tell a real failure from the :leave one
			c.Stdout = io.MultiWriter(os.Stdout, &out)
			c.Stderr = io.MultiWriter(os.Stderr, &out)
			if err := c.Run(); err != nil && !dfuLeaveBenign(!f.noLeave, out.String()) {
				return fmt.Errorf("dfu-util: %w", err)
			}
			if f.noLeave {
				fmt.Fprintln(os.Stderr, "flash-self: success — firmware written (device left in DFU mode)")
				return nil
			}
			if f.enterDfu {
				fmt.Fprintln(os.Stderr, "flash-self: success, the pod is rebooting into the new firmware.")
			} else {
				// Measured on v3 pods (STM32H563): when DFU was entered with the BOOT button, the ROM
				// bootloader's leave never starts the new firmware (the app's reset handler is not
				// entered) and the pod stays off USB until it is reset. A RESET press is enough. When
				// the firmware itself entered DFU (`--enter-dfu`, `benchpod dfu`), the leave resets the
				// chip and the pod comes back by itself.
				fmt.Fprintln(os.Stderr, "flash-self: success, the firmware is written.")
				fmt.Fprintln(os.Stderr, resetAfterButtonDfuHint)
			}
			if !f.skipBlobs {
				// 5. The gateware and ESP32-C3 images live in the pod's W25Q, not in the
				//    firmware: install the ones that go with it over the same cable.
				src := blobSourceForFirmware(arg, f.firmwareURL, f.firmwareVer)
				if strings.TrimSpace(f.blobsDir) != "" {
					src = blobSource{base: f.blobsDir}
				}
				after, installed, err := installBlobsAfterFlash(g, src)
				g.reportFirmware(firmwareEvent(before, after, f.firmwareVer, installed))
				return err
			}
			g.reportFirmware(firmwareEvent(before, podVersions{}, f.firmwareVer, nil))
			fmt.Fprintln(os.Stderr, "  If `benchpod discover` does not find it within 30 s, tap RESET on the pod (or unplug USB-C and plug it back in, without BOOT).")
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.address, "addr", stmDfuBaseAddr, "flash base address (STM32 main flash)")
	fl.StringVar(&f.dfuUtil, "dfu-util", "", "path to the dfu-util binary; defaults to the one on PATH")
	fl.StringVar(&f.dfuSerial, "dfu-serial", "", "flash only the DFU device with this MCU serial (the serial `dfu-util -l` shows); "+
		"by default it is the named pod's, learned from its USB console")
	fl.BoolVar(&f.anyDfu, "any-dfu-device", false, "flash the one DFU device that is present without checking whose it is (when the pod's serial is unknown)")
	fl.BoolVar(&f.noLeave, "no-leave", false, "stay in DFU after flashing instead of starting the new firmware")
	fl.BoolVar(&f.enterDfu, "enter-dfu", false, "first reboot a running pod into DFU over the USB console, then flash")
	fl.DurationVar(&f.wait, "wait", 60*time.Second, "how long to wait for the pod to enter / re-enumerate in DFU mode")
	fl.StringVar(&f.firmwareURL, "firmware-url", "", "override the firmware download URL (default: the latest public release)")
	fl.StringVar(&f.firmwareVer, "firmware-version", "", "fetch a specific firmware release tag instead of the latest")
	fl.BoolVar(&f.signedOnly, "require-signature", false, "require a release-key signature even on a local DFU file")
	fl.StringVar(&f.expectedRelease, "expected-release", "", "require a signed DFU image for this exact release (e.g. v4.1.3)")
	fl.BoolVar(&f.allowUnsigned, "allow-unsigned", false, "flash a downloaded image whose signature is missing or does not check out (local development files are allowed by default)")
	fl.BoolVar(&f.skipBlobs, "skip-blobs", false, "skip installing gateware and other board-specific images after flashing")
	fl.StringVar(&f.blobsDir, "blobs-dir", "", "take the blobs from this directory instead of next to the firmware")
	fl.BoolVar(&f.network, "network", false, "update over the pod's network API instead of USB DFU: its USB network adapter "+
		"(firmware 3.9.0+, the default USB connection) or the address in --connection; the pod must be running firmware. "+
		"With --connection embeddedci:<name> the update always goes through embeddedci.com")
	fl.BoolVar(&f.dryRun, "dry-run", false, "through embeddedci.com: have the pod stage and verify the image, then drop it; nothing is written")
	return cmd
}

// resolveFirmware turns the optional argument into a local file path to flash.
// Precedence: explicit local file or URL argument > --firmware-url > the default
// release URL (latest, or --firmware-version). Anything fetched lands in a temp
// file; the returned cleanup (may be nil) removes it. location is where the image came from
// (the path or the URL), for finding its .sig.
func (f *flashSelfFlags) resolveFirmware(ctx context.Context, arg string) (file, location string, cleanup func(), err error) {
	arg = strings.TrimSpace(arg)

	// An explicit local file path wins outright.
	if arg != "" && !isHTTPURL(arg) {
		if _, err := os.Stat(arg); err != nil {
			return "", "", nil, fmt.Errorf("firmware file: %w", err)
		}
		fmt.Fprintf(os.Stderr, "flash-self: using firmware %s\n", arg)
		return arg, arg, nil, nil
	}

	// Otherwise pick a URL to download from.
	url := arg
	switch {
	case url != "": // explicit URL argument
	case strings.TrimSpace(f.firmwareURL) != "":
		url = strings.TrimSpace(f.firmwareURL)
	default:
		url = firmwareReleaseURL(f.firmwareVer)
	}

	which := "latest release"
	if v := strings.TrimSpace(f.firmwareVer); v != "" && v != "latest" {
		which = "release " + v
	}
	if arg != "" || strings.TrimSpace(f.firmwareURL) != "" {
		which = "" // a custom URL — don't claim it's "the latest release"
	}
	if which != "" {
		fmt.Fprintf(os.Stderr, "flash-self: fetching the %s firmware (%s)\n", which, defaultFirmwareRepo)
	}

	if strings.HasPrefix(url, "http://") && !loopbackURL(url) {
		return "", "", nil, fmt.Errorf("refusing to download firmware over plain http (%s): use an https URL or a local file", url)
	}
	path, err := downloadFirmware(ctx, url)
	if err != nil {
		return "", "", nil, err
	}
	return path, url, func() { _ = os.Remove(path) }, nil
}

// downloadFirmware fetches url into a temp file and best-effort verifies a
// companion `<url>.sha256` if the release publishes one.
func downloadFirmware(ctx context.Context, url string) (string, error) {
	fmt.Fprintf(os.Stderr, "flash-self: downloading %s\n", url)
	body, err := httpGet(ctx, url)
	if err != nil {
		return "", err
	}
	defer body.Close()

	tmp, err := os.CreateTemp("", "bench_pod_stm32-*.bin")
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}
	hasher := sha256.New()
	n, err := io.Copy(tmp, io.TeeReader(body, hasher))
	closeErr := tmp.Close()
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	if closeErr != nil {
		_ = os.Remove(tmp.Name())
		return "", closeErr
	}
	if n == 0 {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("download %s: empty file", url)
	}
	fmt.Fprintf(os.Stderr, "flash-self: downloaded %s (%d KB)\n", defaultFirmwareAsset, (n+1023)/1024)

	if err := verifyChecksum(ctx, url, hex.EncodeToString(hasher.Sum(nil))); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// verifyChecksum fetches `<url>.sha256` and compares it to got. A 404 (no
// checksum published) is not an error; a mismatch is.
func verifyChecksum(ctx context.Context, url, got string) error {
	body, err := httpGet(ctx, url+".sha256")
	if err != nil {
		// No checksum asset (or it's unreachable) — skip rather than fail.
		return nil
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, 256))
	if err != nil {
		return nil
	}
	// Files are typically "<hex>  <name>"; take the first field.
	want := strings.ToLower(strings.TrimSpace(string(raw)))
	if i := strings.IndexAny(want, " \t"); i > 0 {
		want = want[:i]
	}
	if want == "" {
		return nil
	}
	if want != strings.ToLower(got) {
		return fmt.Errorf("firmware checksum mismatch: got %s, expected %s", got, want)
	}
	fmt.Fprintln(os.Stderr, "flash-self: verified SHA-256 checksum")
	return nil
}

// httpGet issues a GET and returns the response body on HTTP 200, following
// redirects (GitHub's releases/latest/download is a redirect to the asset).
func httpGet(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := flashSelfHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %s", url, resp.Status)
	}
	return resp.Body, nil
}

// pinSerial is the serial dfu-util is pinned to ("" when the device has no readable one).
func pinSerial(d dfuDevice) string {
	if d.Readable() {
		return d.Serial
	}
	return ""
}

// ensureDfuReady makes sure the DFU device of the pod to flash is present, guiding the user (and
// waiting) when it isn't, and returns it. Only a device that matches the target is accepted.
func ensureDfuReady(ctx context.Context, g *globalFlags, f *flashSelfFlags, dfuPath string, t dfuTarget) (dfuDevice, error) {
	names := g.knownPodNames()
	if f.enterDfu {
		t.prior = listDfuDevices(ctx, dfuPath)
		flashedPodSerial = ""
		if err := enterDfuFn(g); err != nil {
			return dfuDevice{}, err
		}
		// The console's own serial is the pod that was just rebooted: it beats a cached one, but not --dfu-serial.
		if sn := normalizeMCUSerial(flashedPodSerial); sn != "" && t.source != "--dfu-serial" {
			t.serial, t.source = sn, "its USB console"
		}
		if t.serial == "" {
			t.fresh = true // no serial known: the DFU device that appears now is the pod
		}
		fmt.Fprintf(os.Stderr, "flash-self: waiting up to %s for the DFU device (%s) to re-enumerate...\n", f.wait, stmDfuVidPid)
		return waitForDfuDevice(ctx, dfuPath, f.wait, t, names)
	}
	if dev, ok, err := pickDfuDevice(listDfuDevices(ctx, dfuPath), t, names); err != nil {
		return dfuDevice{}, err
	} else if ok {
		announceDfuDevice(dev, t)
		return dev, nil
	}
	printDfuInstructions()
	fmt.Fprintf(os.Stderr, "flash-self: waiting up to %s for the pod to enter DFU mode (Ctrl-C to abort)...\n", f.wait)
	return waitForDfuDevice(ctx, dfuPath, f.wait, t, names)
}

// announceDfuDevice says which DFU device is about to be flashed.
func announceDfuDevice(d dfuDevice, t dfuTarget) {
	serial := d.Serial
	if !d.Readable() {
		serial = "(unreadable)"
	}
	switch {
	case t.serial != "" && t.pod != "":
		fmt.Fprintf(os.Stderr, "flash-self: found the DFU device of %s (serial %s, from %s)\n", podLabel(t.pod), serial, t.source)
	case t.serial != "":
		fmt.Fprintf(os.Stderr, "flash-self: found the pod in DFU mode (serial %s, from %s)\n", serial, t.source)
	default:
		fmt.Fprintf(os.Stderr, "flash-self: found the pod in DFU mode (serial %s; no pod serial was known to check it against)\n", serial)
	}
}

// printDfuInstructions tells a first-time user how to get the pod into DFU mode.
func printDfuInstructions() {
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "The pod isn't in DFU mode yet. To enter it:")
	fmt.Fprintln(os.Stderr, "  • blank board / first flash: hold the BOOT0 button while you press RESET")
	fmt.Fprintln(os.Stderr, "    (or power-cycle the board), then release BOOT0.")
	fmt.Fprintln(os.Stderr, "  • a pod already running firmware: run `benchpod dfu` in another terminal,")
	fmt.Fprintln(os.Stderr, "    or re-run this command with --enter-dfu to do it for you.")
	fmt.Fprintln(os.Stderr, "")
}

// enterDfuFn is a seam for tests.
var enterDfuFn = enterDfuViaConsole

// enterDfuViaConsole opens the serial console and sends the `dfu` command to
// reboot a running pod into its ROM USB DFU bootloader.
func enterDfuViaConsole(g *globalFlags) error {
	console, path, ctx, cancel, err := g.openSerialConsole(g.serialDevice(), g.effectiveTimeout(10*time.Second))
	if err != nil {
		return fmt.Errorf("enter-dfu: open USB console: %w", err)
	}
	// The USB serial number finds this pod again after the update, whatever its port is called then.
	flashedPodSerial = portSerialNumber(path)
	defer cancel()
	defer console.Close()
	if err := console.Dfu(ctx); err != nil {
		return fmt.Errorf("enter-dfu: %w", err)
	}
	fmt.Fprintln(os.Stderr, "flash-self: device entering DFU; USB console disconnected (expected)")
	return nil
}

// waitForDfuDevice polls `dfu-util -l` until the target's STM32 ROM bootloader enumerates (or the
// deadline / context expires), so we don't race dfu-util against a USB port that is still
// re-enumerating. A DFU device that is not the target is never taken: the wait ends with a
// refusal that lists what was found.
func waitForDfuDevice(ctx context.Context, dfuPath string, wait time.Duration, t dfuTarget, names map[string]string) (dfuDevice, error) {
	deadline := time.Now().Add(wait)
	warned := false
	for {
		devs := listDfuDevices(ctx, dfuPath)
		dev, ok, err := pickDfuDevice(devs, t, names)
		if err != nil {
			return dfuDevice{}, err
		}
		if ok {
			announceDfuDevice(dev, t)
			return dev, nil
		}
		if len(devs) > 0 && t.serial != "" && !warned {
			warned = true
			fmt.Fprintf(os.Stderr, "flash-self: a DFU device is present but it is not the pod (serial %s); not touching it, still waiting\n%s", t.serial, describeDfuDevices(devs, names))
		}
		if time.Now().After(deadline) {
			return dfuDevice{}, noDfuMatchError(devs, t, names, wait)
		}
		select {
		case <-ctx.Done():
			return dfuDevice{}, errors.New("cancelled waiting for the DFU device")
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// fwInfoOffset is where every firmware image carries its fw_info block (stm32h563/src/fw_info.h):
// magic "BPFW", layout, min_flash_kb.
const fwInfoOffset = 0x400

// imageNeedsKB reads the internal flash an image needs. Images from before the block existed
// were all built for the 2 MB part.
func imageNeedsKB(image []byte) int {
	if len(image) < fwInfoOffset+16 || string(image[fwInfoOffset:fwInfoOffset+4]) != "BPFW" {
		return 2048
	}
	kb := int(image[fwInfoOffset+6]) | int(image[fwInfoOffset+7])<<8
	if kb == 0 {
		return 2048
	}
	return kb
}

// dfuFlashKB reads the internal flash size from `dfu-util -l`: the ST bootloader names its
// flash alt setting like "@Internal Flash   /0x08000000/256*08Kg" (sector count * size). 0 when
// there is no such line.
func dfuFlashKB(listing string) int {
	i := strings.Index(listing, "/0x08000000/")
	if i < 0 {
		return 0
	}
	spec := listing[i+len("/0x08000000/"):]
	if j := strings.IndexAny(spec, "\"' \n"); j >= 0 {
		spec = spec[:j]
	}
	total := 0
	for _, part := range strings.Split(spec, ",") {
		var n, size int
		var unit byte
		if _, err := fmt.Sscanf(part, "%d*%d%c", &n, &size, &unit); err != nil {
			return 0
		}
		switch unit {
		case 'K':
			total += n * size
		case 'M':
			total += n * size * 1024
		case 'B', ' ':
			total += n * size / 1024
		default:
			return 0
		}
	}
	return total
}

// checkImageFitsPod refuses to DFU an image the pod in DFU mode cannot hold.
func checkImageFitsPod(ctx context.Context, dfuPath, file, serial string) error {
	image, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("firmware file: %w", err)
	}
	need := imageNeedsKB(image)
	have := dfuFlashKB(listingForSerial(dfuListing(ctx, dfuPath), serial))
	if have == 0 {
		fmt.Fprintln(os.Stderr, "flash-self: could not read the pod's flash size from dfu-util; not checking the image fits")
		return nil
	}
	if need > have {
		return fmt.Errorf("this firmware needs %d KB of flash and the pod has %d KB: it was built for the 2 MB H563; use a newer release", need, have)
	}
	return nil
}

// flashedPodSerial is the USB serial number of the pod flash-self rebooted into DFU over its
// console ("" when it was put in DFU by hand): it finds the pod again after the update.
var flashedPodSerial string

// Seams for tests: how long installBlobsAfterFlash waits for the flashed pod's USB console,
// how often it tries, and how it opens it.
var (
	// Generous: from 3.8.x to 3.9.0 the pod comes back as a composite device (console + network
	// adapter), and Windows installs drivers and may assign a new COM port before the console appears.
	flashedConsoleWait  = 150 * time.Second
	flashedConsoleRetry = time.Second
	flashedNetTries     = 20 // seconds the computer may need to bring the USB network adapter up
	openFlashedConsole  = func(g *globalFlags) (*serialconsole.Console, error) {
		device := g.serialDevice()
		if flashedPodSerial != "" {
			// The same pod, whatever its port is called now (a new COM port on Windows, for one).
			device = serialconsole.FindPodPortBySerial(flashedPodSerial)
			if device == "" {
				return nil, fmt.Errorf("the pod (USB serial number %s) is not back on USB yet", flashedPodSerial)
			}
		}
		c, _, err := g.openBenchpodSerial(device, 2*time.Second)
		return c, err
	}
)

// resetAfterButtonDfuHint is shown after a flash through a DFU mode the user entered with the
// pod's buttons: the ST ROM bootloader does not start the new firmware by itself then.
const resetAfterButtonDfuHint = "  If you put the pod in DFU with its BOOT button, tap RESET on the pod now (no need to unplug it):\n" +
	"  the ST bootloader does not start the new firmware by itself in that case."

// installBlobsAfterFlash waits for the freshly flashed pod's USB console, then installs the
// blobs that go with its firmware. A pod whose firmware still embeds its blobs (older releases)
// has no slots to fill and is left alone. Anything else that keeps the blobs from being
// installed is an error, so flash-self does not report success for a pod that is missing them.
// installBlobsAfterFlash waits for the flashed pod, installs its blobs, and returns the pod's
// versions as it came back and the blobs it installed (for the firmware report).
func installBlobsAfterFlash(g *globalFlags, src blobSource) (after podVersions, installed []blobEntry, err error) {
	fmt.Fprintln(os.Stderr, "flash-self: waiting for the pod's USB console to install its blobs (after an update to 3.9.0 "+
		"Windows may install drivers for its new network adapter and give it a new COM port first)...")
	var console *serialconsole.Console
	deadline := time.Now().Add(flashedConsoleWait)
	for {
		c, err := openFlashedConsole(g)
		if err == nil {
			console = c
			break
		}
		if time.Now().After(deadline) {
			return after, installed, fmt.Errorf("flash-self: the firmware is flashed, but the pod's USB console did not come back, so its blobs are not installed: tap RESET on the pod (or unplug USB-C and plug it back in, without BOOT), then run `benchpod install-blobs` (%w)", err)
		}
		time.Sleep(flashedConsoleRetry)
	}
	defer console.Close()
	ctx, cancel := context.WithTimeout(context.Background(), blobsInstallTimeout)
	defer cancel()
	after = consoleVersions(ctx, console)
	// The USB network (or the pod's network address), which may need some seconds on the
	// computer's side after the reboot.
	var target blobTarget
	var lastErr error
	for i := 0; i < flashedNetTries; i++ {
		t, closeT, err := blobTargetFor(ctx, console, "the USB console")
		if err == nil {
			target, lastErr = t, nil
			defer closeT()
			break
		}
		lastErr = err
		if u, uerr := console.USBNetwork(ctx); uerr != nil || !u.On {
			break // firmware before 3.9.0, or USB networking off: no point waiting for it
		}
		time.Sleep(time.Second)
	}
	if lastErr != nil {
		return after, installed, fmt.Errorf("flash-self: the firmware is flashed, but its blobs are not installed: %w "+
			"(retry with `benchpod install-blobs`)", lastErr)
	}
	if _, err := target.Blobs(ctx); err != nil {
		if errors.Is(err, serialconsole.ErrNoBlobSlots) {
			fmt.Fprintln(os.Stderr, "flash-self: this firmware keeps its blobs built in; nothing to install")
			return after, installed, nil
		}
		// The firmware is in: warn, naming what was skipped, rather than fail the flash.
		fmt.Fprintln(os.Stderr, blobStatusWarning(ctx, src, &blobStatusError{err: err}))
		return after, installed, nil
	}
	if installed, err = installBlobsList(ctx, target, src, false, nil); err != nil {
		var bs *blobStatusError
		if errors.As(err, &bs) {
			fmt.Fprintln(os.Stderr, blobStatusWarning(ctx, src, bs))
			return after, installed, nil
		}
		return after, installed, fmt.Errorf("flash-self: the firmware is flashed, but installing its blobs failed (retry with `benchpod install-blobs`): %w", err)
	}
	return after, installed, nil
}
