package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/benchpodconfig"
)

const (
	snPod30a9f1 = "345F38913233"
	snPodC2f662 = "348638903233"
)

func dfuLines(serial, path string) string {
	var b strings.Builder
	for i, alt := range []string{"@Internal Flash   /0x08000000/256*08Kg", "@Option Bytes   /0x40022000/01*040 e"} {
		b.WriteString(`Found DFU: [0483:df11] ver=0200, devnum=9, cfg=1, intf=0, path="` + path + `", alt=` + string(rune('0'+i)) +
			`, name="` + alt + `", serial="` + serial + `"` + "\n")
	}
	return b.String()
}

const dfuHeader = "dfu-util 0.11\n\n"

// fakeDfuUtil makes every dfu-util call print the listing (the flash is not run in these tests).
func fakeDfuUtil(t *testing.T, listing *string) {
	t.Helper()
	old := flashSelfCommandContext
	flashSelfCommandContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "printf", "%s", *listing)
	}
	t.Cleanup(func() { flashSelfCommandContext = old })
}

func testGlobals(t *testing.T, connection string, cache map[string]string) *globalFlags {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config.json")
	for pod, sn := range cache {
		if _, err := benchpodconfig.SetPodSerial(cfg, pod, sn); err != nil {
			t.Fatal(err)
		}
	}
	old := learnPodSerial
	learnPodSerial = func(*globalFlags) {}
	t.Cleanup(func() { learnPodSerial = old })
	return &globalFlags{connection: connection, configFile: cfg}
}

func TestParseDfuDevices(t *testing.T) {
	listing := dfuHeader + dfuLines(snPod30a9f1, "1-1") + dfuLines(snPodC2f662, "1-2") +
		`Found DFU: [2e8a:0003] ver=0100, devnum=4, cfg=1, intf=0, path="1-3", alt=0, name="RP2 Boot", serial="E0C9125B0D9B"` + "\n"
	got := parseDfuDevices(listing)
	if len(got) != 2 || got[0].Serial != snPod30a9f1 || got[1].Serial != snPodC2f662 || got[1].Path != "1-2" {
		t.Fatalf("devices = %+v", got)
	}
	if parseDfuDevices("No DFU capable USB device available\n") != nil {
		t.Fatal("no devices expected")
	}
}

func TestDfuUtilDownloadArgsPinsTheSerial(t *testing.T) {
	got := strings.Join(dfuUtilDownloadArgs("0x08000000", true, "fw.bin", snPod30a9f1), " ")
	want := "-d 0483:df11 -S " + snPod30a9f1 + " -a 0 --dfuse-address 0x08000000:leave -D fw.bin"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestListingForSerialKeepsOneDevice(t *testing.T) {
	two := dfuLines(snPod30a9f1, "1-1") + strings.ReplaceAll(dfuLines(snPodC2f662, "1-2"), "256*08Kg", "128*08Kg")
	if got := dfuFlashKB(listingForSerial(two, snPodC2f662)); got != 1024 {
		t.Fatalf("flash of c2f662 = %d KB", got)
	}
	if got := dfuFlashKB(listingForSerial(two, snPod30a9f1)); got != 2048 {
		t.Fatalf("flash of 30a9f1 = %d KB", got)
	}
}

func TestSerialsMatch(t *testing.T) {
	if !serialsMatch("345f38913233", snPod30a9f1) || serialsMatch(snPodC2f662, snPod30a9f1) || serialsMatch("", "") {
		t.Fatal("exact compare, case-insensitive, empty never matches")
	}
	if !serialsMatch(snPod30a9f1, snPod30a9f1+"1") {
		t.Fatal("a console serial with a trailing digit is the same MCU")
	}
}

func TestResolveDfuTarget(t *testing.T) {
	cache := map[string]string{"30a9f1": snPod30a9f1}
	t.Run("named pod, cache hit", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-30a9f1", cache)
		tg, err := g.resolveDfuTarget(&flashSelfFlags{})
		if err != nil || tg.serial != snPod30a9f1 || tg.pod != "30a9f1" {
			t.Fatalf("%+v %v", tg, err)
		}
	})
	t.Run("named pod, cache miss is refused", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-c2f662", cache)
		_, err := g.resolveDfuTarget(&flashSelfFlags{})
		if err == nil || !strings.Contains(err.Error(), "--dfu-serial") || !strings.Contains(err.Error(), "--any-dfu-device") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("named pod, learned from a running pod", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-c2f662", cache)
		learnPodSerial = func(g *globalFlags) {
			p, _ := resolveConfigPath(g.configFile)
			_, _ = benchpodconfig.SetPodSerial(p, "c2f662", snPodC2f662)
		}
		tg, err := g.resolveDfuTarget(&flashSelfFlags{})
		if err != nil || tg.serial != snPodC2f662 {
			t.Fatalf("%+v %v", tg, err)
		}
	})
	t.Run("--dfu-serial beats the cache", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-30a9f1", cache)
		tg, err := g.resolveDfuTarget(&flashSelfFlags{dfuSerial: "348638903233"})
		if err != nil || tg.serial != snPodC2f662 {
			t.Fatalf("%+v %v", tg, err)
		}
	})
	t.Run("--any-dfu-device lets an unknown pod through", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-c2f662", cache)
		tg, err := g.resolveDfuTarget(&flashSelfFlags{anyDfu: true})
		if err != nil || tg.serial != "" || !tg.any {
			t.Fatalf("%+v %v", tg, err)
		}
	})
	t.Run("both flags", func(t *testing.T) {
		g := testGlobals(t, "usb", cache)
		if _, err := g.resolveDfuTarget(&flashSelfFlags{dfuSerial: snPod30a9f1, anyDfu: true}); err == nil {
			t.Fatal("expected a usage error")
		}
	})
	t.Run("no pod named", func(t *testing.T) {
		g := testGlobals(t, "usb", cache)
		tg, err := g.resolveDfuTarget(&flashSelfFlags{})
		if err != nil || tg.serial != "" || tg.pod != "" {
			t.Fatalf("%+v %v", tg, err)
		}
	})
}

func ensure(t *testing.T, g *globalFlags, f *flashSelfFlags, listing *string) (dfuDevice, error) {
	t.Helper()
	fakeDfuUtil(t, listing)
	f.wait = 50 * time.Millisecond
	tg, err := g.resolveDfuTarget(f)
	if err != nil {
		return dfuDevice{}, err
	}
	return ensureDfuReady(context.Background(), g, f, "dfu-util", tg)
}

func TestEnsureDfuReady(t *testing.T) {
	cache := map[string]string{"30a9f1": snPod30a9f1, "c2f662": snPodC2f662}
	both := dfuHeader + dfuLines(snPod30a9f1, "1-1") + dfuLines(snPodC2f662, "1-2")
	onlyC2 := dfuHeader + dfuLines(snPodC2f662, "1-2")
	only30 := dfuHeader + dfuLines(snPod30a9f1, "1-1")

	t.Run("match among several", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-c2f662", cache)
		l := both
		dev, err := ensure(t, g, &flashSelfFlags{}, &l)
		if err != nil || dev.Serial != snPodC2f662 {
			t.Fatalf("%+v %v", dev, err)
		}
	})
	t.Run("the bug: named pod absent, the other pod is in DFU", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-30a9f1", cache)
		l := onlyC2
		_, err := ensure(t, g, &flashSelfFlags{}, &l)
		if err == nil {
			t.Fatal("flashed the other pod's DFU device")
		}
		for _, want := range []string{snPodC2f662, "benchpod-c2f662", "benchpod-30a9f1", snPod30a9f1} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error lacks %q: %v", want, err)
			}
		}
	})
	t.Run("--enter-dfu: the console's serial pins the device", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-30a9f1", nil) // nothing cached
		old, oldSN := enterDfuFn, flashedPodSerial
		t.Cleanup(func() { enterDfuFn, flashedPodSerial = old, oldSN })
		enterDfuFn = func(*globalFlags) error { flashedPodSerial = snPod30a9f1 + "1"; return nil }
		l := onlyC2
		if _, err := ensure(t, g, &flashSelfFlags{enterDfu: true}, &l); err == nil {
			t.Fatal("took the other pod's DFU device")
		}
		l = both
		dev, err := ensure(t, g, &flashSelfFlags{enterDfu: true}, &l)
		if err != nil || dev.Serial != snPod30a9f1 {
			t.Fatalf("%+v %v", dev, err)
		}
	})
	t.Run("--enter-dfu without any serial: the new device", func(t *testing.T) {
		g := testGlobals(t, "usb", nil)
		old, oldSN := enterDfuFn, flashedPodSerial
		t.Cleanup(func() { enterDfuFn, flashedPodSerial = old, oldSN })
		enterDfuFn = func(*globalFlags) error { return nil }
		l := onlyC2 // present before, nothing new
		if _, err := ensure(t, g, &flashSelfFlags{enterDfu: true}, &l); err == nil {
			t.Fatal("a device that was there before is not the pod")
		}
	})
	t.Run("--dfu-serial", func(t *testing.T) {
		g := testGlobals(t, "usb", cache)
		l := both
		dev, err := ensure(t, g, &flashSelfFlags{dfuSerial: snPod30a9f1}, &l)
		if err != nil || dev.Serial != snPod30a9f1 {
			t.Fatalf("%+v %v", dev, err)
		}
	})
	t.Run("--any-dfu-device, one device", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-c2f662", nil)
		l := only30
		dev, err := ensure(t, g, &flashSelfFlags{anyDfu: true}, &l)
		if err != nil || dev.Serial != snPod30a9f1 {
			t.Fatalf("%+v %v", dev, err)
		}
	})
	t.Run("--any-dfu-device, several devices", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-c2f662", nil)
		l := both
		if _, err := ensure(t, g, &flashSelfFlags{anyDfu: true}, &l); err == nil || !strings.Contains(err.Error(), snPodC2f662) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unknown pod, cache miss: refused before dfu-util runs", func(t *testing.T) {
		g := testGlobals(t, "usb:benchpod-aaaaaa", cache)
		l := only30
		if _, err := ensure(t, g, &flashSelfFlags{}, &l); err == nil {
			t.Fatal("flashed a device of unknown owner")
		}
	})
	t.Run("no pod named, one device: as before", func(t *testing.T) {
		g := testGlobals(t, "usb", cache)
		l := only30
		dev, err := ensure(t, g, &flashSelfFlags{}, &l)
		if err != nil || dev.Serial != snPod30a9f1 {
			t.Fatalf("%+v %v", dev, err)
		}
	})
	t.Run("no pod named, several devices", func(t *testing.T) {
		g := testGlobals(t, "usb", cache)
		l := both
		_, err := ensure(t, g, &flashSelfFlags{}, &l)
		if err == nil || !strings.Contains(err.Error(), snPod30a9f1) || !strings.Contains(err.Error(), "benchpod-c2f662") {
			t.Fatalf("err = %v", err)
		}
	})
}
