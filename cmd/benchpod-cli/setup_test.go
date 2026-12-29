package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
)

// fakeSetupEnv records what setup did.
type fakeSetupEnv struct {
	pods      []setupPod
	findErr   error
	leaseAddr string // what waitForAddress returns
	wifiAddr  string // what setWifi returns
	usbDown   bool   // the USB link stops answering (built-in Wi-Fi turned it off)
	has5V     bool   // a digital v4 pod
	laMV      int    // the pod's current LA voltage
	cloud     cloudState
	who       string
	account   map[string]string
	afterReg  cloudState // cloud state after register
	profileMV int        // la_mv in the stored wiring profile, 0 = none
	saveErr   error      // what saveLaMV fails with

	podProfileMV int    // la_mv in the profile on the pod itself
	podSaveErr   error  // what saveLaMVOnPod fails with
	latest       string // latest firmware release, "" = unknown
	regErr       error  // what register returns after registering
	pairMsg      string // what pair prints
	pairErr      error  // what pair fails with

	calls      []string
	wifiSSID   string
	wifiTarget string
	laTarget   string
	wifiPW     string
	setMV      int
	registered string
	saved      string
	profileFor string // device id saveLaMV wrote
}

func (f *fakeSetupEnv) find() ([]setupPod, error) {
	f.calls = append(f.calls, "find")
	return f.pods, f.findErr
}
func (f *fakeSetupEnv) waitForAddress(string, time.Duration) (string, error) {
	f.calls = append(f.calls, "wait")
	if f.leaseAddr == "" {
		return "", errors.New("no lease")
	}
	return f.leaseAddr, nil
}
func (f *fakeSetupEnv) answers(string) bool { return !f.usbDown }
func (f *fakeSetupEnv) setWifi(target, ssid, pw string) (string, error) {
	f.wifiTarget = target
	f.calls = append(f.calls, "wifi")
	f.wifiSSID, f.wifiPW = ssid, pw
	return f.wifiAddr, nil
}
func (f *fakeSetupEnv) readPassword() (string, error) { return "typed-pw", nil }
func (f *fakeSetupEnv) laVoltage(target string, mv int) (int, bool, error) {
	f.laTarget = target
	if mv != 0 {
		f.calls = append(f.calls, "set-la")
		f.setMV, f.laMV = mv, mv
	}
	return f.laMV, f.has5V, nil
}
func (f *fakeSetupEnv) saveLaMVOnPod(target string, mv int) (bool, error) {
	f.calls = append(f.calls, "save-on-pod")
	if f.podSaveErr != nil {
		return false, f.podSaveErr
	}
	changed := f.podProfileMV != mv
	f.podProfileMV = mv
	return changed, nil
}
func (f *fakeSetupEnv) saveLaMV(id string, mv int) (bool, error) {
	f.calls = append(f.calls, "save-profile")
	if f.saveErr != nil {
		return false, f.saveErr
	}
	if f.profileMV == mv {
		return false, nil
	}
	f.profileMV, f.profileFor = mv, id
	return true, nil
}
func (f *fakeSetupEnv) cloudStatus(string) cloudState { return f.cloud }
func (f *fakeSetupEnv) signedIn() string              { return f.who }
func (f *fakeSetupEnv) login() error {
	f.calls = append(f.calls, "login")
	f.who = "you@example.com"
	return nil
}
func (f *fakeSetupEnv) accountDevices() map[string]string { return f.account }
func (f *fakeSetupEnv) register(addr string) error {
	f.calls = append(f.calls, "register")
	f.registered = addr
	f.cloud = f.afterReg
	return f.regErr
}
func (f *fakeSetupEnv) save(target string) error {
	f.calls = append(f.calls, "save")
	f.saved = target
	return nil
}

func (f *fakeSetupEnv) latestFirmware() string { return f.latest }

func (f *fakeSetupEnv) pair(setupPod) (string, error) {
	f.calls = append(f.calls, "pair")
	return f.pairMsg, f.pairErr
}

func (f *fakeSetupEnv) did(call string) bool {
	for _, c := range f.calls {
		if c == call {
			return true
		}
	}
	return false
}

func runSetupWith(t *testing.T, env *fakeSetupEnv, input string, o setupOpts) (string, error) {
	t.Helper()
	var out bytes.Buffer
	ui := &setupUI{in: bufio.NewReader(strings.NewReader(input)), out: &out, yes: o.yes}
	err := runSetup(env, ui, o)
	return out.String(), err
}

var registeredMine = cloudState{known: true, Configured: true, State: "connected", DeviceID: "dev-1"}

func TestSetupOnADonePodOnlySetsTheRequestedVoltage(t *testing.T) {
	env := &fakeSetupEnv{
		pods:    []setupPod{{device: "/dev/cu.usbmodem1", addr: "192.168.1.221:8080", firmware: "v3.8.0", cloud: registeredMine}},
		laMV:    3300,
		cloud:   registeredMine,
		who:     "you@example.com",
		account: map[string]string{"dev-1": "benchpod-baea06"},
	}
	out, err := runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	for _, c := range []string{"wait", "wifi", "login", "register"} {
		if env.did(c) {
			t.Errorf("setup ran %s on a pod that needs nothing\n%s", c, out)
		}
	}
	if env.setMV != 3300 || env.saved != "192.168.1.221:8080" {
		t.Errorf("set %d, saved %q", env.setMV, env.saved)
	}
	for _, want := range []string{"done: the pod is on the network", "registered to your account (you@example.com) as benchpod-baea06",
		"--benchpod-connection=192.168.1.221", "LA11", "benchpod-getting-started"} {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(want)) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestSetupKeepsAVoltageAlreadySet(t *testing.T) {
	env := &fakeSetupEnv{pods: []setupPod{{addr: "10.0.0.5:8080", cloud: registeredMine}}, laMV: 1800, cloud: registeredMine}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if env.did("set-la") || !strings.Contains(out, "already 1.8 V") {
		t.Fatalf("calls %v\n%s", env.calls, out)
	}
	// Registered, not signed in: no login, no register, just the advice.
	if env.did("login") || env.did("register") || !strings.Contains(out, "activation email") {
		t.Fatalf("calls %v\n%s", env.calls, out)
	}
}

func TestSetupAsksForTheVoltageWhenUnset(t *testing.T) {
	env := &fakeSetupEnv{pods: []setupPod{{addr: "10.0.0.5:8080"}}}
	out, err := runSetupWith(t, env, "2\n", setupOpts{noRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	if env.setMV != 1800 {
		t.Fatalf("set %d\n%s", env.setMV, out)
	}
	// Under --yes there is nobody to ask: fail and name the flag.
	env = &fakeSetupEnv{pods: []setupPod{{addr: "10.0.0.5:8080"}}}
	_, err = runSetupWith(t, env, "", setupOpts{yes: true})
	if !errors.Is(err, errNeedsAnswer) || !strings.Contains(err.Error(), "--la-voltage") {
		t.Fatalf("got %v", err)
	}
	if env.did("save") {
		t.Fatal("saved after failing")
	}
}

func TestSetupWaitsForAnEthernetLease(t *testing.T) {
	env := &fakeSetupEnv{pods: []setupPod{{device: "/dev/cu.usbmodem1"}}, leaseAddr: "10.0.0.7:8080", laMV: 3300}
	out, err := runSetupWith(t, env, "1\n", setupOpts{noRegister: true, ethernetWait: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !env.did("wait") || env.did("wifi") || env.saved != "10.0.0.7:8080" {
		t.Fatalf("calls %v saved %q\n%s", env.calls, env.saved, out)
	}
}

func TestSetupJoinsWifi(t *testing.T) {
	// Asked interactively.
	env := &fakeSetupEnv{pods: []setupPod{{device: "/dev/cu.usbmodem1"}}, wifiAddr: "10.0.0.8:8080", laMV: 3300}
	if _, err := runSetupWith(t, env, "2\nlab-net\n", setupOpts{noRegister: true}); err != nil {
		t.Fatal(err)
	}
	if env.wifiSSID != "lab-net" || env.wifiPW != "typed-pw" || env.saved != "10.0.0.8:8080" {
		t.Fatalf("ssid %q pw %q saved %q", env.wifiSSID, env.wifiPW, env.saved)
	}
	// From flags, the password on stdin, and the address only reported afterwards.
	env = &fakeSetupEnv{pods: []setupPod{{device: "/dev/cu.usbmodem1"}}, leaseAddr: "10.0.0.9:8080", laMV: 3300}
	if _, err := runSetupWith(t, env, "s3cret\n", setupOpts{ssid: "lab-net", passwordStdin: true, yes: true, noRegister: true}); err != nil {
		t.Fatal(err)
	}
	if env.wifiPW != "s3cret" || !env.did("wait") || env.saved != "10.0.0.9:8080" {
		t.Fatalf("pw %q calls %v saved %q", env.wifiPW, env.calls, env.saved)
	}
	// --yes with no network and no --ssid cannot pick for the user.
	env = &fakeSetupEnv{pods: []setupPod{{device: "/dev/cu.usbmodem1"}}}
	_, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if !errors.Is(err, errNeedsAnswer) || !strings.Contains(err.Error(), "--ssid") {
		t.Fatalf("got %v", err)
	}
	// --yes with --ssid but no --password-stdin.
	env = &fakeSetupEnv{pods: []setupPod{{device: "/dev/cu.usbmodem1"}}}
	_, err = runSetupWith(t, env, "", setupOpts{yes: true, ssid: "lab-net"})
	if !errors.Is(err, errNeedsAnswer) || !strings.Contains(err.Error(), "--password-stdin") {
		t.Fatalf("got %v", err)
	}
}

func TestSetupRegistersAnUnregisteredPod(t *testing.T) {
	unreg := cloudState{known: true}
	env := &fakeSetupEnv{
		pods: []setupPod{{addr: "10.0.0.5:8080", cloud: unreg}}, cloud: unreg, laMV: 3300,
		afterReg: registeredMine, account: map[string]string{"dev-1": "bench-01"},
	}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !env.did("login") || env.registered != "10.0.0.5:8080" || !strings.Contains(out, "embeddedci:bench-01") {
		t.Fatalf("calls %v\n%s", env.calls, out)
	}
	// Signed in already: no login. Declined: nothing.
	env = &fakeSetupEnv{pods: []setupPod{{addr: "10.0.0.5:8080", cloud: unreg}}, cloud: unreg, laMV: 3300, who: "me@x.com"}
	if _, err := runSetupWith(t, env, "n\n", setupOpts{}); err != nil {
		t.Fatal(err)
	}
	if env.did("login") || env.did("register") || !env.did("save") {
		t.Fatalf("calls %v", env.calls)
	}
	// --no-register.
	env = &fakeSetupEnv{pods: []setupPod{{addr: "10.0.0.5:8080", cloud: unreg}}, cloud: unreg, laMV: 3300}
	if _, err := runSetupWith(t, env, "", setupOpts{yes: true, noRegister: true}); err != nil || env.did("register") {
		t.Fatalf("err %v calls %v", err, env.calls)
	}
}

func TestSetupLeavesAPodOnAnotherAccountAlone(t *testing.T) {
	env := &fakeSetupEnv{
		pods:  []setupPod{{addr: "10.0.0.5:8080", cloud: registeredMine}},
		cloud: registeredMine, laMV: 3300, who: "new@x.com", account: map[string]string{"other": "x"},
	}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if env.did("register") || !strings.Contains(out, "benchpod login --force") || !strings.Contains(out, "different embeddedci.com account") {
		t.Fatalf("calls %v\n%s", env.calls, out)
	}
}

func TestSetupNeedsExactlyOnePod(t *testing.T) {
	env := &fakeSetupEnv{}
	if _, err := runSetupWith(t, env, "", setupOpts{yes: true}); err == nil || !strings.Contains(err.Error(), "no BenchPod found") {
		t.Fatalf("got %v", err)
	}
	env = &fakeSetupEnv{pods: []setupPod{{addr: "a:8080"}, {addr: "b:8080"}}}
	if _, err := runSetupWith(t, env, "", setupOpts{yes: true}); err == nil || !strings.Contains(err.Error(), "--connection") {
		t.Fatalf("got %v", err)
	}
}

func TestMergeSetupPodsMatchesUSBAndNetwork(t *testing.T) {
	serialPods := []serialconsole.SerialPod{
		{Device: "/dev/a", Firmware: "v3.8.0", IP: "10.0.0.5", CloudKnown: true},
		{Device: "/dev/b", IP: "0.0.0.0"},
	}
	netPods := []discoveredPod{
		{addr: "10.0.0.5:8080", reachable: true, sameAs: "/dev/a", cloud: registeredMine},
		{addr: "10.0.0.6:8080", reachable: true},
		{addr: "10.0.0.7:8080"}, // a stale record: not a pod to set up
	}
	pods := mergeSetupPods(serialPods, netPods)
	if len(pods) != 3 {
		t.Fatalf("got %+v", pods)
	}
	if p := pods[0]; p.device != "/dev/a" || p.addr != "10.0.0.5:8080" || !p.cloud.Configured || p.firmware != "v3.8.0" {
		t.Errorf("got %+v", p)
	}
	if p := pods[1]; p.device != "/dev/b" || p.addr != "" {
		t.Errorf("got %+v", p)
	}
	if p := pods[2]; p.addr != "10.0.0.6:8080" || p.device != "" {
		t.Errorf("got %+v", p)
	}
}

func TestSetupSavesTheVoltageToTheProfile(t *testing.T) {
	mine := func() *fakeSetupEnv {
		return &fakeSetupEnv{
			pods: []setupPod{{addr: "10.0.0.5:8080", cloud: registeredMine}}, cloud: registeredMine,
			who: "you@example.com", account: map[string]string{"dev-1": "bench-01"},
		}
	}
	// Set on the pod and saved to the profile.
	env := mine()
	out, err := runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if env.profileMV != 3300 || env.profileFor != "dev-1" ||
		!strings.Contains(out, "Set to 3.3 V on the pod and saved to its wiring profile on embeddedci.com.") {
		t.Fatalf("profile %d for %q\n%s", env.profileMV, env.profileFor, out)
	}
	// The profile already has it: nothing written, and the output says so.
	env = mine()
	env.profileMV = 3300
	out, _ = runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true})
	if env.profileFor != "" || !strings.Contains(out, "already has it") {
		t.Fatalf("wrote %q\n%s", env.profileFor, out)
	}
	// Already set on the pod, the profile has none or another voltage: save it.
	for _, stored := range []int{0, 1800} {
		env = mine()
		env.laMV, env.profileMV = 3300, stored
		out, err = runSetupWith(t, env, "", setupOpts{yes: true})
		if err != nil {
			t.Fatal(err)
		}
		if env.did("set-la") || env.profileMV != 3300 || !strings.Contains(out, "Done: already 3.3 V on the pod. Saved it to its wiring profile") {
			t.Fatalf("stored %d: calls %v profile %d\n%s", stored, env.calls, env.profileMV, out)
		}
	}
	// Already set and the profile agrees: the plain "Done".
	env = mine()
	env.laMV, env.profileMV = 1800, 1800
	out, _ = runSetupWith(t, env, "", setupOpts{yes: true})
	if env.profileFor != "" || !strings.Contains(out, "Done: already 1.8 V.\n") {
		t.Fatalf("wrote %q\n%s", env.profileFor, out)
	}
}

func TestSetupProfileSaveFailureOnlyWarns(t *testing.T) {
	env := &fakeSetupEnv{
		pods: []setupPod{{addr: "10.0.0.5:8080", cloud: registeredMine}}, cloud: registeredMine,
		who: "you@example.com", account: map[string]string{"dev-1": "bench-01"}, saveErr: errors.New("PUT: 400 invalid wiring"),
		podSaveErr: errors.New("BP0016: the bus is busy"),
	}
	out, err := runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true})
	if err != nil {
		t.Fatalf("setup failed on a profile save error: %v", err)
	}
	if env.setMV != 3300 || !env.did("save") || !strings.Contains(out, "Set to 3.3 V on the pod.\n") ||
		!strings.Contains(out, "Warning: could not save it to the pod's wiring profile: BP0016: the bus is busy") {
		t.Fatalf("calls %v\n%s", env.calls, out)
	}
}

// Without access to the pod's profile on embeddedci.com, setup saves the voltage on the pod itself.
func TestSetupSavesTheVoltageOnThePodWhenNotOnTheAccount(t *testing.T) {
	cases := map[string]*fakeSetupEnv{
		"not signed in": {pods: []setupPod{{addr: "a:8080", cloud: registeredMine}}, cloud: registeredMine,
			account: map[string]string{"dev-1": "x"}},
		"another account": {pods: []setupPod{{addr: "a:8080", cloud: registeredMine}}, cloud: registeredMine,
			who: "new@x.com", account: map[string]string{"other": "x"}},
		"unregistered, --no-register": {pods: []setupPod{{addr: "a:8080"}}, cloud: cloudState{known: true}, who: "me@x.com"},
		"old firmware":                {pods: []setupPod{{addr: "a:8080"}}, who: "me@x.com", account: map[string]string{"dev-1": "x"}},
	}
	for name, env := range cases {
		out, err := runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true, noRegister: true})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if env.did("save-profile") || env.podProfileMV != 3300 || !strings.Contains(out, "Set to 3.3 V on the pod and saved to its wiring profile.\n") {
			t.Errorf("%s: calls %v\n%s", name, env.calls, out)
		}
	}
}

// A pod registered but not yet on the network (no cable) does not stop setup: step 5 still saves
// the connection, or the CLI keeps aiming at the previous default.
func TestSetupCarriesOnWhenTheRegisteredPodIsNotConnectedYet(t *testing.T) {
	unreg := cloudState{known: true}
	env := &fakeSetupEnv{
		pods: []setupPod{{addr: "10.237.94.169:8080", cloud: unreg}}, cloud: unreg, laMV: 3300, who: "me@x.com",
		afterReg: registeredMine, account: map[string]string{"dev-1": "bench-01"},
		regErr: fmt.Errorf("%w within 30s", errRegisteredNotConnected),
	}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	// On USB only nothing else gets it online, so setup has to name the bridge.
	if !env.did("save") || env.saved == "" || !strings.Contains(out, "embeddedci:bench-01") || !strings.Contains(out, "benchpod usb-bridge install") {
		t.Fatalf("calls %v saved %q\n%s", env.calls, env.saved, out)
	}
	// Any other register error still stops it.
	env = &fakeSetupEnv{
		pods: []setupPod{{addr: "10.0.0.5:8080", cloud: unreg}}, cloud: unreg, laMV: 3300, who: "me@x.com",
		regErr: errors.New("register the pod: 401"),
	}
	if _, err := runSetupWith(t, env, "", setupOpts{yes: true}); err == nil || env.did("save") {
		t.Fatalf("err %v calls %v", err, env.calls)
	}
}

func TestSetupSavesTheVoltageAfterRegistering(t *testing.T) {
	unreg := cloudState{known: true}
	env := &fakeSetupEnv{
		pods: []setupPod{{addr: "10.0.0.5:8080", cloud: unreg}}, cloud: unreg, laMV: 3300, who: "me@x.com",
		afterReg: registeredMine, account: map[string]string{"dev-1": "bench-01"},
	}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !env.did("register") || env.profileMV != 3300 || env.profileFor != "dev-1" ||
		!strings.Contains(out, "Saved the I/O voltage (3.3 V) to its wiring profile on embeddedci.com.") {
		t.Fatalf("calls %v profile %d\n%s", env.calls, env.profileMV, out)
	}
}

func TestSetupNudgesAnOutdatedFirmware(t *testing.T) {
	newEnv := func(fw, latest string) *fakeSetupEnv {
		return &fakeSetupEnv{
			pods:    []setupPod{{device: "/dev/cu.usbmodem1", addr: "192.168.1.221:8080", firmware: fw, cloud: registeredMine}},
			laMV:    3300,
			cloud:   registeredMine,
			who:     "you@example.com",
			account: map[string]string{"dev-1": "benchpod-baea06"},
			latest:  latest,
		}
	}
	out, err := runSetupWith(t, newEnv("v3.6.0", "v3.8.0"), "", setupOpts{laVoltageMV: 3300, yes: true})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	for _, want := range []string{"Firmware 3.6.0 is out of date: 3.8.0 is the latest", "benchpod flash-self --enter-dfu"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q\n%s", want, out)
		}
	}
	for _, env := range []*fakeSetupEnv{newEnv("v3.8.0", "v3.8.0"), newEnv("v3.6.0", "")} {
		out, err := runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true})
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, out)
		}
		if strings.Contains(out, "out of date") {
			t.Errorf("nudged without cause\n%s", out)
		}
	}
}

func TestSetupSavesTheLANAddressOfAPodAlsoOnUSB(t *testing.T) {
	// The 2026-10-15 onboarding run: firmware 3.9.0 on USB and Ethernet. Setup drove the pod over
	// its USB network link and saved that address, which breaks once the pod moves to a lab.
	env := &fakeSetupEnv{
		pods:  []setupPod{{addr: "10.237.8.85:8080", lanAddr: "192.168.1.220:8080", firmware: "v3.9.0", cloud: registeredMine}},
		laMV:  3300,
		cloud: registeredMine, who: "you@example.com", account: map[string]string{"dev-1": "benchpod-baea06"},
	}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if env.saved != "192.168.1.220:8080" {
		t.Errorf("saved %q, want the LAN address", env.saved)
	}
	// The LAN address without the plaintext port: on firmware 4.0 the LAN API is TLS on 8443.
	for _, want := range []string{"USB network 10.237.8.85:8080, network 192.168.1.220,",
		"on the network at 192.168.1.220.", "--benchpod-connection=192.168.1.220`"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "--benchpod-connection=10.237") {
		t.Errorf("next steps name the USB link address:\n%s", out)
	}
}

func TestSetupSavesUSBForAPodOnlyOnItsUSBLink(t *testing.T) {
	env := &fakeSetupEnv{pods: []setupPod{{addr: "10.237.8.85:8080", firmware: "v3.9.0"}}, laMV: 3300}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true, noRegister: true})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if env.saved != "usb" {
		t.Errorf("saved %q, want usb", env.saved)
	}
	if env.did("wait") || env.did("wifi") {
		t.Errorf("setup forced a network on a pod that works over USB\n%s", out)
	}
	for _, want := range []string{"over its USB network link (10.237.8.85:8080)", "benchpod set-wifi",
		"Saving `usb` rather than 10.237.8.85:8080", "--benchpod-connection=usb`"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// --ssid used to be ignored on a pod reachable at its USB network address: setup said "Done" and
// never touched Wi-Fi.
func TestSetupHonorsSSIDOnAPodOnItsUSBLink(t *testing.T) {
	const usbAddr, wifiAddr = "10.237.8.85:8080", "192.168.1.60:8080"
	cases := []struct {
		name               string
		pod                setupPod
		usbDown            bool // built-in Wi-Fi turns the link off, a Wi-Fi bridge does not
		lease              bool // the address comes only after the join
		wantTarget, driven string
	}{
		{"built-in Wi-Fi", setupPod{device: "/dev/a", addr: usbAddr}, true, false, "/dev/a", wifiAddr},
		{"Wi-Fi bridge on v4", setupPod{device: "/dev/a", addr: usbAddr}, false, false, "/dev/a", usbAddr},
		{"bridge, address later", setupPod{device: "/dev/a", addr: usbAddr}, false, true, "/dev/a", usbAddr},
		{"no console", setupPod{addr: usbAddr}, false, false, usbAddr, usbAddr},
		{"--connection usb:<name>", setupPod{device: "/dev/a", addr: usbAddr, usbConn: "usb:benchpod-baea06"}, false, false, "/dev/a", usbAddr},
		{"--connection 10.237.x.y", setupPod{addr: usbAddr, saveAs: usbAddr}, true, false, usbAddr, wifiAddr},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := &fakeSetupEnv{pods: []setupPod{c.pod}, laMV: 3300, usbDown: c.usbDown, wifiAddr: wifiAddr}
			if c.lease {
				env.wifiAddr, env.leaseAddr = "", wifiAddr
			}
			out, err := runSetupWith(t, env, "s3cret\n", setupOpts{ssid: "lab-net", passwordStdin: true, yes: true, noRegister: true})
			if err != nil {
				t.Fatalf("setup: %v\n%s", err, out)
			}
			if env.wifiSSID != "lab-net" || env.wifiPW != "s3cret" || env.wifiTarget != c.wantTarget {
				t.Errorf("ssid %q pw %q target %q\n%s", env.wifiSSID, env.wifiPW, env.wifiTarget, out)
			}
			if env.did("wait") != c.lease {
				t.Errorf("calls %v", env.calls)
			}
			if env.laTarget != c.driven {
				t.Errorf("went on at %q, want %q", env.laTarget, c.driven)
			}
			if env.saved != wifiAddr || !strings.Contains(out, "The pod is on the network at 192.168.1.60.") {
				t.Errorf("saved %q\n%s", env.saved, out)
			}
		})
	}
	// No password to use under --yes: say so, before anything is saved.
	env := &fakeSetupEnv{pods: []setupPod{{device: "/dev/a", addr: usbAddr}}, laMV: 3300}
	_, err := runSetupWith(t, env, "", setupOpts{ssid: "lab-net", yes: true})
	if !errors.Is(err, errNeedsAnswer) || !strings.Contains(err.Error(), "--password-stdin") || env.did("save") {
		t.Fatalf("err %v calls %v", err, env.calls)
	}
}

func TestSetupOffersTheNetworkOnAPodOnItsUSBLink(t *testing.T) {
	newEnv := func() *fakeSetupEnv {
		return &fakeSetupEnv{pods: []setupPod{{device: "/dev/a", addr: "10.237.8.85:8080"}}, laMV: 3300,
			leaseAddr: "10.0.0.7:8080", wifiAddr: "10.0.0.8:8080"}
	}
	for _, c := range []struct{ input, call, saved string }{
		{"1\n", "wait", "10.0.0.7:8080"},
		{"2\nlab-net\n", "wifi", "10.0.0.8:8080"},
		{"3\n", "", "usb"},
	} {
		env := newEnv()
		out, err := runSetupWith(t, env, c.input, setupOpts{noRegister: true, ethernetWait: time.Second})
		if err != nil {
			t.Fatalf("%q: %v\n%s", c.input, err, out)
		}
		for _, want := range []string{"1) Ethernet", "2) Wi-Fi", "3) USB only"} {
			if !strings.Contains(out, want) {
				t.Errorf("no %q:\n%s", want, out)
			}
		}
		for _, call := range []string{"wait", "wifi"} {
			if env.did(call) != (call == c.call) {
				t.Errorf("%q: calls %v", c.input, env.calls)
			}
		}
		if env.saved != c.saved {
			t.Errorf("%q: saved %q, want %q", c.input, env.saved, c.saved)
		}
	}
}

func TestSetupSaysWhenItDoesNotUseSSID(t *testing.T) {
	env := &fakeSetupEnv{pods: []setupPod{{addr: "10.237.8.85:8080", lanAddr: "192.168.1.220:8080"}}, laMV: 3300}
	out, err := runSetupWith(t, env, "", setupOpts{ssid: "lab-net", yes: true, noRegister: true})
	if err != nil {
		t.Fatal(err)
	}
	if env.did("wifi") || !strings.Contains(out, "--ssid lab-net was not used") {
		t.Fatalf("calls %v\n%s", env.calls, out)
	}
}

func TestSetupOffers5VOnlyOnDigitalV4(t *testing.T) {
	pod := []setupPod{{addr: "10.0.0.5:8080"}}
	env := &fakeSetupEnv{pods: pod, has5V: true}
	out, err := runSetupWith(t, env, "3\n", setupOpts{noRegister: true})
	if err != nil || env.setMV != 5000 || !strings.Contains(out, "3) 5 V") || !strings.Contains(out, "Set to 5 V on the pod and saved to its wiring profile.") {
		t.Fatalf("err %v set %d\n%s", err, env.setMV, out)
	}
	env = &fakeSetupEnv{pods: pod, has5V: true}
	if _, err = runSetupWith(t, env, "", setupOpts{yes: true}); err == nil || !strings.Contains(err.Error(), "--la-voltage 5V") {
		t.Fatalf("got %v", err)
	}
	env = &fakeSetupEnv{pods: pod, has5V: true, laMV: 3300}
	if out, _ = runSetupWith(t, env, "", setupOpts{yes: true, noRegister: true}); !strings.Contains(out, "la voltage 1.8V|3.3V|5V") {
		t.Fatalf("%s", out)
	}
	// Any other pod refuses 5 V: it is not offered, and 3 is no answer.
	env = &fakeSetupEnv{pods: pod}
	out, err = runSetupWith(t, env, "3\n1\n", setupOpts{noRegister: true})
	if err != nil || env.setMV != 3300 || strings.Contains(out, "5 V (") {
		t.Fatalf("err %v set %d\n%s", err, env.setMV, out)
	}
}

func TestSetupSavesAnExplicitConnectionAsGiven(t *testing.T) {
	env := &fakeSetupEnv{pods: []setupPod{{addr: "10.237.8.85:8080", saveAs: "10.237.8.85:8080"}}, laMV: 3300}
	if out, err := runSetupWith(t, env, "", setupOpts{yes: true, noRegister: true}); err != nil || env.saved != "10.237.8.85:8080" {
		t.Fatalf("saved %q, err %v\n%s", env.saved, err, out)
	}
	env = &fakeSetupEnv{pods: []setupPod{{device: "/dev/a", addr: "10.237.8.85:8080", usbConn: "usb:benchpod-baea06"}}, laMV: 3300}
	if out, err := runSetupWith(t, env, "", setupOpts{yes: true, noRegister: true}); err != nil || env.saved != "usb:benchpod-baea06" {
		t.Fatalf("saved %q, err %v\n%s", env.saved, err, out)
	}
}

func TestMergeSetupPodsKeepsTheLANAddress(t *testing.T) {
	// USB console reports the Ethernet address; mDNS heard the pod on both its link and the LAN.
	serialPods := []serialconsole.SerialPod{{Device: "/dev/a", IP: "192.168.1.220"}}
	netPods := []discoveredPod{{addr: "10.237.8.85:8080", lanAddr: "192.168.1.220:8080", reachable: true, sameAs: "/dev/a"}}
	pods := mergeSetupPods(serialPods, netPods)
	if len(pods) != 1 || pods[0].addr != "10.237.8.85:8080" || pods[0].lanAddr != "192.168.1.220:8080" {
		t.Fatalf("got %+v", pods)
	}
	// Only the link heard over mDNS: the console's Ethernet address is still the LAN address.
	netPods[0].lanAddr = ""
	pods = mergeSetupPods(serialPods, netPods)
	if pods[0].lanAddr != "192.168.1.220:8080" {
		t.Fatalf("got %+v", pods)
	}
	// A pod only on mDNS keeps both.
	pods = mergeSetupPods(nil, []discoveredPod{{addr: "10.237.8.85:8080", lanAddr: "192.168.1.220:8080", reachable: true}})
	if pods[0].lanAddr != "192.168.1.220:8080" {
		t.Fatalf("got %+v", pods)
	}
}

func TestSetupPairsBeforeTheNetworkSteps(t *testing.T) {
	env := &fakeSetupEnv{
		pods:    []setupPod{{device: "/dev/cu.usbmodem1", addr: "192.168.1.221:8080", firmware: "v4.0.1", cloud: registeredMine}},
		laMV:    3300,
		cloud:   registeredMine,
		who:     "you@example.com",
		account: map[string]string{"dev-1": "benchpod-baea06"},
		pairMsg: "Paired this computer (laptop) with it over USB, so it can drive the pod over the network too.",
	}
	out, err := runSetupWith(t, env, "", setupOpts{laVoltageMV: 3300, yes: true})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Paired this computer (laptop)") || !strings.Contains(out, "1/5  Find the pod") {
		t.Fatalf("no pairing line in step 1:\n%s", out)
	}
	if env.calls[0] != "find" || env.calls[1] != "pair" {
		t.Fatalf("pair did not come right after find: %v", env.calls)
	}
}

func TestSetupStopsWhenItCannotPair(t *testing.T) {
	env := &fakeSetupEnv{
		pods:    []setupPod{{addr: "192.168.1.221:8443", lanAddr: "192.168.1.221:8443", firmware: "v4.0.1"}},
		pairErr: errNotPaired,
	}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true})
	if !errors.Is(err, errNotPaired) || !strings.Contains(err.Error(), "USB-C") {
		t.Fatalf("err %v\n%s", err, out)
	}
	if env.did("save") || env.did("register") {
		t.Fatalf("setup went on unpaired: %v", env.calls)
	}
}

func TestUSBPodsForPicksThePodByName(t *testing.T) {
	pods := []serialconsole.SerialPod{
		{Device: "/dev/cu.usbmodem1", ShortID: "c2f662"},
		{Device: "/dev/cu.usbmodem2", ShortID: "30a9f1"},
	}
	for _, name := range []string{"30a9f1", "benchpod-30a9f1", "BenchPod-30A9F1"} {
		got := usbPodsFor(pods, ConnSpec{Kind: connSerial, Pod: name})
		if len(got) != 1 || got[0].Device != "/dev/cu.usbmodem2" {
			t.Errorf("usb:%s picked %v", name, got)
		}
	}
	if got := usbPodsFor(pods, ConnSpec{Kind: connSerial}); len(got) != 2 {
		t.Errorf("plain usb kept %d pods", len(got))
	}
	if got := usbPodsFor(pods, ConnSpec{Kind: connSerial, Device: "/dev/cu.usbmodem1"}); len(got) != 1 || got[0].ShortID != "c2f662" {
		t.Errorf("device path picked %v", got)
	}
	if got := usbPodsFor(pods, ConnSpec{Kind: connSerial, Pod: "ffffff"}); len(got) != 0 {
		t.Errorf("an unknown name picked %v", got)
	}
}

// A pod on USB only that mDNS does not hear, or that --connection usb:<name> names: setup used to say
// it had no network and ask for Ethernet or Wi-Fi, and failed with --yes.
func TestSetupUsesTheUSBLinkOfAPodFoundOnItsConsole(t *testing.T) {
	const addr = "10.237.8.85:8080"
	link := func(device string) string {
		return map[string]string{"/dev/a": addr, "": addr}[device]
	}
	pods := withUSBLinks([]setupPod{{device: "/dev/a"}, {device: "/dev/old"}, {device: "/dev/a", addr: "10.0.0.5:8080"}}, false, link)
	if pods[0].addr != addr || pods[0].lanAddr != "" || pods[1].addr != "" || pods[2].addr != "10.0.0.5:8080" {
		t.Fatalf("got %+v", pods)
	}
	env := &fakeSetupEnv{pods: pods[:1], laMV: 3300}
	out, err := runSetupWith(t, env, "", setupOpts{yes: true, noRegister: true})
	if err != nil || env.saved != "usb" {
		t.Fatalf("err %v saved %q\n%s", err, env.saved, out)
	}
	// The console could not be opened: the link alone finds the pod, only when told to look.
	if got := withUSBLinks(nil, true, link); len(got) != 1 || got[0].addr != addr {
		t.Fatalf("got %+v", got)
	}
	if got := withUSBLinks(nil, false, link); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}
