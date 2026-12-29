package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/embeddedci-com/benchpod-cli/internal/benchpodconfig"
	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// ── setup ────────────────────────────────────────────────────────────────────
//
// setup walks the getting-started steps (https://www.embeddedci.com/docs/benchpod-getting-started)
// in order and skips each one that is already done: find the pod, get it on the network, set the
// board I/O voltage, register it with embeddedci.com, save the connection. Every step reuses the
// command that does it on its own (discover, set-wifi, la voltage, login, register,
// set-connection); setup only decides what is left to do and asks.

const gettingStartedURL = "https://www.embeddedci.com/docs/benchpod-getting-started"

func newSetupCmd(g *globalFlags) *cobra.Command {
	var managed distOptions
	var (
		laVoltage     string
		ssid          string
		passwordStdin bool
		noRegister    bool
		yes           bool
	)
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Guided first-time setup: find the pod, network, I/O voltage, registration, saved connection",
		Long: "Walk through the getting-started steps for a BenchPod, skipping what is already done:\n\n" +
			"  1. Find the pod over USB and on the LAN (like `benchpod discover`).\n" +
			"  2. Network: when the pod has no address, choose Ethernet (setup waits for its\n" +
			"     DHCP lease) or Wi-Fi (SSID and password, like `benchpod set-wifi`). A pod this\n" +
			"     computer reaches only over its USB network link gets the same choice, or stays\n" +
			"     on USB only; --ssid picks Wi-Fi, and --yes without it USB only.\n" +
			"  3. Board I/O voltage: 1.8 V or 3.3 V (5 V too on a digital v4 pod), the DUT's logic level (like\n" +
			"     `benchpod la voltage`). Already set is kept unless --la-voltage is given.\n" +
			"     The pod forgets it on a restart, so when you are signed in and the pod is\n" +
			"     on your account, setup also saves it to the pod's wiring profile on\n" +
			"     embeddedci.com, which the server applies on every connect.\n" +
			"  4. embeddedci.com: an unregistered pod is registered to your account (signing\n" +
			"     in first when needed), and its wiring profile gets the I/O voltage. A pod\n" +
			"     on another account is explained, not touched.\n" +
			"  5. Save the default connection (like `discover --save`): the pod's Ethernet\n" +
			"     or Wi-Fi address when it has one, else `usb` for a pod reached only over\n" +
			"     its USB network link (that 10.237.x.y address only works while the pod is\n" +
			"     plugged into this computer; `usb` finds it again). A --connection given to\n" +
			"     setup is saved as it is.\n\n" +
			"It then prints the next steps: wiring SWD, flashing and running tests.\n\n" +
			"Pass --connection to set up a pod at a known address or USB device instead of\n" +
			"discovering it. With --yes setup never prompts: it fails with a message naming\n" +
			"the flag to pass when it needs an answer. Docs: " + gettingStartedURL,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if managed.ai || managed.developer || managed.all {
				for _, f := range []string{"ssid", "password-stdin", "la-voltage", "no-register", "yes", "connection"} {
					if c.Flags().Changed(f) {
						return usageErrorf("workstation setup cannot take --%s", f)
					}
				}
				return managed.install(c)
			}
			for _, f := range []string{"from", "key", "release", "channel", "python"} {
				if c.Flags().Changed(f) {
					return usageErrorf("--%s needs --developer, --ai or --all", f)
				}
			}
			opts := setupOpts{ssid: strings.TrimSpace(ssid), passwordStdin: passwordStdin,
				noRegister: noRegister, yes: yes, ethernetWait: 2 * time.Minute}
			if laVoltage != "" {
				mv, err := parseLAVoltage(laVoltage)
				if err != nil {
					return &usageError{err: fmt.Errorf("--la-voltage: %w", err)}
				}
				opts.laVoltageMV = mv
			}
			if passwordStdin && opts.ssid == "" {
				return usageErrorf("--password-stdin needs --ssid")
			}
			ui := &setupUI{in: bufio.NewReader(os.Stdin), out: os.Stdout, yes: yes}
			return runSetup(&realSetupEnv{g: g}, ui, opts)
		},
	}
	managed.flags(cmd, true)
	f := cmd.Flags()
	f.StringVar(&laVoltage, "la-voltage", "", "board I/O voltage to set: 1.8V or 3.3V, or 5V on a digital v4 pod (default: keep the current one, or ask)")
	f.StringVar(&ssid, "ssid", "", "join this Wi-Fi network when the pod has no Ethernet or Wi-Fi address")
	f.BoolVar(&passwordStdin, "password-stdin", false, "read the Wi-Fi password from the first line of stdin (with --ssid)")
	f.BoolVar(&noRegister, "no-register", false, "do not register the pod with embeddedci.com")
	f.BoolVar(&yes, "yes", false, "never prompt: register without asking, and fail with a message when an answer is needed")
	return cmd
}

type setupOpts struct {
	laVoltageMV   int
	ssid          string
	passwordStdin bool
	noRegister    bool
	yes           bool
	ethernetWait  time.Duration
}

// setupPod is one physical pod as setup sees it.
type setupPod struct {
	device   string // USB console device, "" when not seen over USB
	addr     string // network host:port setup drives it at, "" when it has no address
	lanAddr  string // its Ethernet or Wi-Fi host:port, "" when it only has its USB network link
	saveAs   string // the connection step 5 saves when --connection named it; "" = savedConnection
	usbConn  string // what step 5 saves instead of `usb`: "usb:<name>" when --connection named the pod
	firmware string
	cloud    cloudState // known=false when the pod could not say
}

// setupEnv is everything setup does to the pod, the account and the config; tests fake it.
type setupEnv interface {
	find() ([]setupPod, error)
	// waitForAddress waits for the pod's Ethernet or Wi-Fi address; setWifi joins a network and
	// returns that address, "" when it has none yet. target is the pod's USB console device or
	// its address on its USB network link.
	waitForAddress(target string, wait time.Duration) (string, error)
	setWifi(target, ssid, password string) (string, error)
	// answers says whether the pod's API answers at addr.
	answers(addr string) bool
	readPassword() (string, error)
	// laVoltage reads (mv 0) or sets the I/O voltage; has5V says the pod can do 5 V I/O (digital v4).
	laVoltage(target string, mv int) (got int, has5V bool, err error)
	// saveLaMV stores the I/O voltage in the pod's active wiring profile through embeddedci.com;
	// saveLaMVOnPod does it on the pod itself at target, and starts a profile when it has none.
	saveLaMV(deviceID string, mv int) (changed bool, err error)
	saveLaMVOnPod(target string, mv int) (changed bool, err error)
	cloudStatus(addr string) cloudState
	signedIn() string
	login() error
	accountDevices() map[string]string
	register(addr string) error
	save(target string) error
	// latestFirmware is the latest firmware release tag, "" when it could not be read.
	latestFirmware() string
	// pair makes sure this computer may drive the pod over the network (LAN pairing, firmware
	// 4.0.1+): over the USB console when the pod is on USB, else through embeddedci.com. It returns
	// a line to print ("" for nothing), or errNotPaired when it cannot pair.
	pair(p setupPod) (string, error)
}

// errNeedsAnswer is returned under --yes when a step needs an answer that no flag gave.
var errNeedsAnswer = errors.New("setup needs an answer")

// setupUI asks the questions. Under --yes it never reads: it fails with the flag to pass.
type setupUI struct {
	in  *bufio.Reader
	out io.Writer
	yes bool
}

func (u *setupUI) readLine() (string, error) {
	line, err := u.in.ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("read answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}

// choose asks for one of options (1-based) and returns its index; flagHint names the flag that
// answers it under --yes.
func (u *setupUI) choose(question, flagHint string, options []string) (int, error) {
	if u.yes {
		return 0, fmt.Errorf("%w: %s", errNeedsAnswer, flagHint)
	}
	fmt.Fprintln(u.out, question)
	for i, o := range options {
		fmt.Fprintf(u.out, "  %d) %s\n", i+1, o)
	}
	for tries := 0; tries < 3; tries++ {
		fmt.Fprintf(u.out, "Choose 1-%d: ", len(options))
		ans, err := u.readLine()
		if err != nil {
			return 0, err
		}
		for i := range options {
			if ans == fmt.Sprint(i+1) {
				return i, nil
			}
		}
	}
	return 0, errors.New("no valid answer")
}

// confirm asks a yes/no question; Enter takes def. Under --yes the answer is yes.
func (u *setupUI) confirm(question string, def bool) (bool, error) {
	if u.yes {
		return true, nil
	}
	hint := "[Y/n]"
	if !def {
		hint = "[y/N]"
	}
	fmt.Fprintf(u.out, "%s %s ", question, hint)
	ans, err := u.readLine()
	if err != nil {
		return false, err
	}
	switch strings.ToLower(ans) {
	case "":
		return def, nil
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// ask reads a free-text answer.
func (u *setupUI) ask(prompt, flagHint string) (string, error) {
	if u.yes {
		return "", fmt.Errorf("%w: %s", errNeedsAnswer, flagHint)
	}
	fmt.Fprint(u.out, prompt)
	return u.readLine()
}

// runSetup is the step logic.
func runSetup(env setupEnv, ui *setupUI, o setupOpts) error {
	out := ui.out
	step := func(n int, title string) { fmt.Fprintf(out, "\n%d/5  %s\n", n, title) }

	// 1. Find the pod.
	step(1, "Find the pod")
	pods, err := env.find()
	if err != nil {
		return err
	}
	switch {
	case len(pods) == 0:
		return errors.New("no BenchPod found over USB or on this LAN. Check the pod is powered and the USB " +
			"cable carries data (many are charge-only), then run setup again; `benchpod discover` " +
			"explains what it sees. A pod you know the address of: `benchpod setup --connection <address>`")
	case len(pods) > 1:
		return fmt.Errorf("found %d BenchPods; set up one at a time with `benchpod setup --connection <address|device>` "+
			"(`benchpod discover` lists them)", len(pods))
	}
	p := pods[0]
	fmt.Fprintf(out, "     Found %s.\n", describeSetupPod(p))
	// Pair first: on firmware 4.0.1+ the steps below talk to the pod over the network, which an
	// unpaired computer may only ask for status.
	if msg, err := env.pair(p); err != nil {
		return err
	} else if msg != "" {
		fmt.Fprintf(out, "     %s\n", msg)
	}
	if latest := env.latestFirmware(); latest != "" && p.firmware != "" && versionLess(p.firmware, latest) {
		// A nudge, not a step: the update reboots the pod, so the user runs it when it suits them.
		fmt.Fprintf(out, "     Firmware %s is out of date: %s is the latest. Update it with the pod on USB:\n"+
			"       benchpod flash-self --enter-dfu\n"+
			"     or later from the web app's BenchPod page.\n",
			strings.TrimPrefix(p.firmware, "v"), strings.TrimPrefix(latest, "v"))
	}

	// 2. Network.
	step(2, "Network")
	onUSBLink := isUSBLinkAddr(p.addr)
	if lan := p.lanAddr; lan != "" || (p.addr != "" && !onUSBLink) {
		if lan == "" {
			lan = p.addr
		}
		fmt.Fprintf(out, "     Done: the pod is on the network at %s.\n", tcpclient.ShownAddr(lan))
		if o.ssid != "" {
			fmt.Fprintf(out, "     --ssid %s was not used: the pod has an address already. To change its Wi-Fi: `benchpod set-wifi`.\n", o.ssid)
		}
	} else {
		if p.device == "" && !onUSBLink {
			return errors.New("the pod has no network address and is not on USB; connect it over USB and run setup again")
		}
		lan, err := setupNetwork(env, ui, o, p)
		if err != nil {
			return err
		}
		if lan == "" { // USB only
			fmt.Fprintf(out, "     Done: this computer reaches the pod over its USB network link (%s).\n", p.addr)
			fmt.Fprintln(out, "     To use it from other machines or CI later, plug in Ethernet (it takes a DHCP lease on")
			fmt.Fprintln(out, "     its own) or join Wi-Fi with `benchpod set-wifi`.")
		} else {
			fmt.Fprintf(out, "     The pod is on the network at %s.\n", tcpclient.ShownAddr(lan))
			p.lanAddr = lan
			// The USB link stays up with Ethernet and with a Wi-Fi bridge, and works also when this
			// computer is on another network than the pod. Built-in Wi-Fi turns it off.
			if !onUSBLink || !env.answers(p.addr) {
				p.addr = lan
			}
			if isUSBLinkAddr(p.saveAs) {
				p.saveAs = "" // step 5 saves the address the user just asked for
			}
		}
	}

	// 3. Board I/O voltage.
	step(3, "Board I/O voltage")
	if c := env.cloudStatus(p.addr); c.known {
		p.cloud = c
	}
	mv, err := setupLAVoltage(env, ui, o, p.addr, setupProfileDevice(env, p.cloud))
	if err != nil {
		return err
	}

	// 4. embeddedci.com.
	step(4, "embeddedci.com")
	name, err := setupCloud(env, ui, o, p, mv)
	if err != nil {
		return err
	}

	// 5. Save the connection.
	step(5, "Save the connection")
	target := p.saveAs
	if target == "" {
		target = savedConnection(p.addr, p.lanAddr)
	}
	if target == "usb" && p.usbConn != "" {
		target = p.usbConn
	}
	if strings.HasPrefix(target, "usb") {
		fmt.Fprintf(out, "     Saving `%s` rather than %s: that address only works while the pod is plugged into\n", target, p.addr)
		fmt.Fprintln(out, "     this computer, and `usb` finds the pod again on any USB port.")
	}
	if err := env.save(target); err != nil {
		return err
	}

	printSetupNextSteps(out, target, name)
	return nil
}

func describeSetupPod(p setupPod) string {
	var parts []string
	if p.device != "" {
		parts = append(parts, "USB "+p.device)
	}
	switch {
	case p.addr != "" && isUSBLinkAddr(p.addr):
		parts = append(parts, "USB network "+p.addr)
		if p.lanAddr != "" {
			parts = append(parts, "network "+tcpclient.ShownAddr(p.lanAddr))
		}
	case p.addr != "":
		parts = append(parts, "network "+tcpclient.ShownAddr(p.addr))
	default:
		parts = append(parts, "no network address yet")
	}
	if p.firmware != "" {
		parts = append(parts, "firmware "+p.firmware)
	}
	return "a BenchPod: " + strings.Join(parts, ", ")
}

// setupNetwork gets a pod that is only on USB onto the network and returns its Ethernet or Wi-Fi
// host:port. It returns "" when the pod stays on USB only, which it can when this computer
// reaches its USB network link (p.addr).
func setupNetwork(env setupEnv, ui *setupUI, o setupOpts, p setupPod) (string, error) {
	out := ui.out
	target := p.device
	if target == "" {
		target = p.addr
	}
	useWifi := o.ssid != ""
	switch {
	case useWifi:
	case p.addr != "": // the USB network link works: the whole API runs over the cable
		if ui.yes {
			return "", nil
		}
		i, err := ui.choose("     This computer reaches the pod over USB. Other machines and CI need it on the network. How should it connect?",
			"pass --ssid <ssid> for Wi-Fi",
			[]string{"Ethernet (plug in a cable; the pod takes a DHCP lease on its own)",
				"Wi-Fi (built-in Wi-Fi turns the pod's USB networking off; a Wi-Fi bridge leaves it on)",
				"USB only (this computer)"})
		if err != nil {
			return "", err
		}
		if i == 2 {
			return "", nil
		}
		useWifi = i == 1
	default:
		i, err := ui.choose("     The pod has no network address yet. How should it connect?",
			"the pod has no network address: plug in Ethernet and run setup again, or pass --ssid <ssid> (and --password-stdin) for Wi-Fi",
			[]string{"Ethernet (plug in a cable; the pod takes a DHCP lease on its own)", "Wi-Fi"})
		if err != nil {
			return "", err
		}
		useWifi = i == 1
	}
	if !useWifi {
		fmt.Fprintf(out, "     Plug the pod's Ethernet port into your network. Waiting up to %s for a DHCP lease...\n", o.ethernetWait)
		addr, err := env.waitForAddress(target, o.ethernetWait)
		if err != nil {
			return "", fmt.Errorf("no DHCP lease within %s: check the cable and that the network hands out addresses, "+
				"then run setup again (or use Wi-Fi: `benchpod setup --ssid <ssid>`): %w", o.ethernetWait, err)
		}
		return addr, nil
	}

	ssid := o.ssid
	if ssid == "" {
		var err error
		if ssid, err = ui.ask("     Wi-Fi network name (SSID): ", "pass --ssid"); err != nil {
			return "", err
		}
		if ssid == "" {
			return "", errors.New("no SSID given")
		}
	}
	var pw string
	var err error
	if o.passwordStdin {
		pw, err = ui.readLine()
		if err == nil && pw == "" {
			err = errors.New("empty password on stdin")
		}
	} else {
		if ui.yes {
			return "", fmt.Errorf("%w: pass the Wi-Fi password with --password-stdin", errNeedsAnswer)
		}
		pw, err = env.readPassword()
	}
	if err != nil {
		return "", err
	}
	addr, err := env.setWifi(target, ssid, pw)
	if err != nil {
		return "", err
	}
	if addr == "" {
		fmt.Fprintln(out, "     Waiting for the pod to report its Wi-Fi address...")
		if addr, err = env.waitForAddress(target, 30*time.Second); err != nil {
			return "", fmt.Errorf("the pod did not get an address on %q: check the password and that the network is 2.4 GHz, "+
				"then run setup again (`benchpod show-network` shows what it sees): %w", ssid, err)
		}
	}
	return addr, nil
}

// setupProfileDevice returns the pod's cloud device id when this machine is signed in and the pod
// is registered to that account, so its wiring profile on embeddedci.com can be written; "" otherwise.
func setupProfileDevice(env setupEnv, c cloudState) string {
	id := strings.TrimSpace(c.DeviceID)
	if !c.known || !c.Configured || id == "" || env.signedIn() == "" {
		return ""
	}
	if _, ok := env.accountDevices()[id]; !ok {
		return ""
	}
	return id
}

// setupLAVoltage keeps a voltage that is already set unless --la-voltage asks for one, and returns
// the pod's voltage. The pod forgets it on a restart, so when profileDevice is set (signed in, pod on
// the account) it is also saved to the pod's wiring profile on embeddedci.com: the server applies it
// on every connect, and the web app's setup checklist ticks. A failed save only warns.
func setupLAVoltage(env setupEnv, ui *setupUI, o setupOpts, target, profileDevice string) (int, error) {
	out := ui.out
	mv := o.laVoltageMV
	if mv == 0 {
		cur, has5V, err := env.laVoltage(target, 0)
		if err != nil {
			return 0, err
		}
		if cur != 0 {
			done := fmt.Sprintf("     Done: already %s.", formatMV(cur))
			where, changed, saveErr := saveSetupLaMV(env, profileDevice, target, cur)
			if saveErr == nil && changed {
				done = fmt.Sprintf("     Done: already %s on the pod. Saved it to its wiring profile%s.", formatMV(cur), where)
			}
			fmt.Fprintln(out, done)
			if saveErr != nil {
				warnProfileSave(out, cur, saveErr)
			}
			values := "1.8V|3.3V"
			if has5V {
				values += "|5V"
			}
			fmt.Fprintf(out, "     Change it with `benchpod la voltage %s` if your DUT differs.\n", values)
			return cur, nil
		}
		options, mvs := []string{"3.3 V (most boards, including the NUCLEO examples)", "1.8 V"}, []int{3300, 1800}
		hint := "--la-voltage 3.3V or --la-voltage 1.8V"
		if has5V {
			options, mvs = append(options, "5 V (such as a 5 V Arduino)"), append(mvs, 5000)
			hint = "--la-voltage 3.3V, --la-voltage 1.8V or --la-voltage 5V"
		}
		i, err := ui.choose("     Which I/O voltage does your target board (DUT) use? The pod's LA pins, UART and SWD use it.",
			"the board I/O voltage is not set: pass "+hint+" (the DUT's logic level)", options)
		if err != nil {
			return 0, err
		}
		mv = mvs[i]
	}
	got, _, err := env.laVoltage(target, mv)
	if err != nil {
		return 0, err
	}
	where, changed, err := saveSetupLaMV(env, profileDevice, target, got)
	switch {
	case err != nil:
		fmt.Fprintf(out, "     Set to %s on the pod.\n", formatMV(got))
		warnProfileSave(out, got, err)
	case changed:
		fmt.Fprintf(out, "     Set to %s on the pod and saved to its wiring profile%s.\n", formatMV(got), where)
	default:
		fmt.Fprintf(out, "     Set to %s on the pod; its wiring profile%s already has it.\n", formatMV(got), where)
	}
	return got, nil
}

// saveSetupLaMV keeps the I/O voltage in the pod's wiring profile, so it survives a restart: through
// embeddedci.com when the pod is on the signed-in account, else (no account, the pod offline there,
// or no active profile yet, as on a new v4) on the pod itself. where completes "its wiring profile".
func saveSetupLaMV(env setupEnv, profileDevice, target string, mv int) (where string, changed bool, err error) {
	if profileDevice != "" {
		if changed, err = env.saveLaMV(profileDevice, mv); err == nil {
			return " on embeddedci.com", changed, nil
		}
	}
	changed, err = env.saveLaMVOnPod(target, mv)
	return "", changed, err
}

// warnProfileSave says the voltage is on the pod but not in its stored profile.
func warnProfileSave(out io.Writer, mv int, err error) {
	fmt.Fprintf(out, "     Warning: could not save it to the pod's wiring profile: %v\n", err)
	fmt.Fprintf(out, "     The pod keeps %s until it restarts; set it in the web app's Pins pane, or with `benchpod wiring`, to keep it.\n", formatMV(mv))
}

// setupCloud registers an unregistered pod (unless --no-register) and says whose account a
// registered one is on. It returns the pod's device name on the signed-in account, "" if unknown.
//
// mv is the pod's I/O voltage from step 3: a pod registered here gets it saved to its new wiring
// profile on embeddedci.com.
func setupCloud(env setupEnv, ui *setupUI, o setupOpts, p setupPod, mv int) (string, error) {
	out := ui.out
	c := p.cloud
	if !c.known {
		fmt.Fprintln(out, "     Skipped: this firmware does not report its registration. Update it (`benchpod flash-self`) and run setup again.")
		return "", nil
	}
	if c.Configured {
		who := env.signedIn()
		if who == "" {
			fmt.Fprintln(out, "     Done: the pod is registered to an embeddedci.com account. If it was set up for you, sign in")
			fmt.Fprintln(out, "     at https://www.embeddedci.com (or `benchpod login`) with the address your activation email")
			fmt.Fprintln(out, "     was sent to, and it is on your BenchPod page.")
			return "", nil
		}
		if name, ok := env.accountDevices()[strings.TrimSpace(c.DeviceID)]; ok {
			fmt.Fprintf(out, "     Done: registered to your account (%s) as %s.\n", who, name)
			return name, nil
		}
		fmt.Fprintf(out, "     The pod is registered to a different embeddedci.com account than %s, so setup leaves it alone.\n", who)
		fmt.Fprintln(out, "     If it was set up for you, sign in with the address your activation email was sent to:")
		fmt.Fprintln(out, "       benchpod login --force")
		fmt.Fprintln(out, "     A new account does not get the pod: it stays on the account it is registered to.")
		return "", nil
	}

	if o.noRegister {
		fmt.Fprintln(out, "     Skipped (--no-register): the pod works over the LAN without an account.")
		fmt.Fprintln(out, "     Register it later with `benchpod login` and `benchpod register`.")
		return "", nil
	}
	ok, err := ui.confirm("     The pod is not registered. Register it to your embeddedci.com account (web app, CI, remote use)?", true)
	if err != nil {
		return "", err
	}
	if !ok {
		fmt.Fprintln(out, "     Skipped. Register it later with `benchpod register`.")
		return "", nil
	}
	if env.signedIn() == "" {
		fmt.Fprintln(out, "     Signing in to embeddedci.com first.")
		if err := env.login(); err != nil {
			return "", err
		}
	}
	if err := env.register(p.addr); err != nil {
		if !errors.Is(err, errRegisteredNotConnected) {
			return "", err
		}
		// Registered; the pod connects once it has a network. Saving the connection (step 5)
		// still matters, or the CLI keeps the previous default.
		fmt.Fprintln(out, "     Registered. It connects to embeddedci.com once it has a network; setup carries on.")
		if p.lanAddr == "" && isUSBLinkAddr(p.addr) {
			fmt.Fprintln(out, "     On USB-C only, this computer carries its connection. Run this once:")
			fmt.Fprintln(out, "       benchpod usb-bridge install")
		}
	}
	if c := env.cloudStatus(p.addr); c.known && c.DeviceID != "" {
		id := strings.TrimSpace(c.DeviceID)
		if name, ok := env.accountDevices()[id]; ok {
			if mv != 0 {
				if where, _, err := saveSetupLaMV(env, id, p.addr, mv); err != nil {
					warnProfileSave(out, mv, err)
				} else {
					fmt.Fprintf(out, "     Saved the I/O voltage (%s) to its wiring profile%s.\n", formatMV(mv), where)
				}
			}
			return name, nil
		}
	}
	return "", nil
}

// printSetupNextSteps ends setup; conn is the saved connection (an address or `usb`).
func printSetupNextSteps(out io.Writer, conn, name string) {
	addr := strings.TrimSuffix(conn, ":8080") // the SDK's default port
	fmt.Fprintln(out, "\nThe pod is set up. Next steps:")
	fmt.Fprintln(out, "  • Wire SWD to your target: SWCLK on LA11, SWDIO on LA12, and GND. The DUT's reset")
	fmt.Fprintln(out, "    line goes to the pod's reset pin.")
	fmt.Fprintln(out, "  • Flash it with OpenOCD (the pod is the CMSIS-DAP probe), e.g. for a NUCLEO-F446RE:")
	fmt.Fprintln(out, "      benchpod flash --swclk 11 --swdio 12 --nreset --target target/stm32f4x.cfg --file firmware.elf")
	if name != "" {
		fmt.Fprintf(out, "  • Run tests: `pytest --benchpod-connection=%s` (or embeddedci:%s through embeddedci.com).\n", addr, name)
	} else {
		fmt.Fprintf(out, "  • Run tests: `pytest --benchpod-connection=%s`.\n", addr)
	}
	fmt.Fprintf(out, "  • Guide: %s\n", gettingStartedURL)
}

// ── the real environment ─────────────────────────────────────────────────────

type realSetupEnv struct {
	g *globalFlags
	// account caches accountDevices for one run (login and register clear it).
	account    map[string]string
	accountSet bool
}

// with returns a copy of the global flags aimed at target.
func (e *realSetupEnv) with(target string) *globalFlags {
	g := *e.g
	g.connection = target
	return &g
}

func (e *realSetupEnv) find() ([]setupPod, error) {
	if raw := strings.TrimSpace(e.g.connection); raw != "" {
		spec, err := classifyConnection(raw)
		if err != nil {
			return nil, err
		}
		if spec.IsNetwork() {
			dp := discoveredPod{addr: spec.Addr}
			checkPod(&dp)
			if !dp.reachable {
				return nil, fmt.Errorf("no BenchPod answers at %s: %s", spec.Addr, firstLine(dp.healthErr))
			}
			p := setupPod{addr: spec.Addr, cloud: dp.cloud, saveAs: spec.Addr}
			if !isUSBLinkAddr(spec.Addr) {
				p.lanAddr = spec.Addr
			}
			return []setupPod{p}, nil
		}
		serialPods, _, err := serialconsole.ProbeSerial(spec.Device, 2*time.Second)
		if err != nil {
			return nil, err
		}
		var pods []setupPod
		for _, sp := range usbPodsFor(serialPods, spec) {
			p := setupPodFromSerial(sp)
			if spec.Pod != "" {
				p.usbConn = raw
			}
			pods = append(pods, p)
		}
		pods = withUSBLinks(pods, spec.Device == "" && len(serialPods) == 0, e.usbLink(spec.Pod))
		if len(pods) == 1 && spec.Pod != "" {
			pods[0].usbConn = raw
		}
		if len(pods) == 0 && spec.Pod != "" && len(serialPods) > 0 {
			var ids []string
			for _, sp := range serialPods {
				ids = append(ids, "usb:benchpod-"+sp.ShortID)
			}
			return nil, fmt.Errorf("no pod %s on USB; found %s", raw, strings.Join(ids, ", "))
		}
		return pods, nil
	}

	fmt.Println("     Looking over USB and on the LAN (mDNS)...")
	serialPods, _, serialErr := serialconsole.ProbeSerial("", 2*time.Second)
	netPods, netErr := discoverPods(3 * time.Second)
	if serialErr != nil && netErr != nil {
		return nil, fmt.Errorf("could not look for a pod: USB: %v; LAN: %v", serialErr, netErr)
	}
	for i := range netPods {
		checkPod(&netPods[i])
	}
	correlate(netPods, serialPods)
	pods := mergeSetupPods(serialPods, netPods)
	return withUSBLinks(pods, len(pods) == 0, e.usbLink("")), nil
}

// usbLink looks up a pod's API address on its USB network link: by its console device, or with ""
// from this computer's end of the link.
func (e *realSetupEnv) usbLink(pod string) func(device string) string {
	return func(device string) string {
		if device == "" {
			return localUSBPod(pod)
		}
		return (&globalFlags{}).usbLinkAddr(device, "")
	}
}

// withUSBLinks gives a pod found on its console, but with no address, the one on its USB network
// link when that answers: mDNS does not always hear a pod there, and `--connection usb` does not
// browse. Without it setup asked for Ethernet or Wi-Fi on a pod that works over the cable. When
// lookLocal (no pod found: no access to the console, say) the link alone finds the pod.
func withUSBLinks(pods []setupPod, lookLocal bool, link func(device string) string) []setupPod {
	for i := range pods {
		if pods[i].addr == "" && pods[i].device != "" {
			pods[i].addr = link(pods[i].device)
		}
	}
	if len(pods) == 0 && lookLocal {
		if addr := link(""); addr != "" {
			pods = append(pods, setupPod{addr: addr})
		}
	}
	return pods
}

// usbPodsFor keeps the USB pods a connection names: a device path picks that port, usb:<name>
// the pod with that identity short id (also as benchpod-<id>), plain usb all of them.
func usbPodsFor(pods []serialconsole.SerialPod, spec ConnSpec) []serialconsole.SerialPod {
	want := serialconsole.NormalizePodName(spec.Pod)
	var out []serialconsole.SerialPod
	for _, sp := range pods {
		if spec.Device != "" && sp.Device != spec.Device {
			continue
		}
		if want != "" && serialconsole.NormalizePodName(sp.ShortID) != want {
			continue
		}
		out = append(out, sp)
	}
	return out
}

// mergeSetupPods turns discover's two lists into one entry per physical pod. A network pod that
// does not answer its API is left out (a stale mDNS record is not a pod to set up).
func mergeSetupPods(serialPods []serialconsole.SerialPod, netPods []discoveredPod) []setupPod {
	var pods []setupPod
	for _, sp := range serialPods {
		p := setupPodFromSerial(sp)
		for _, np := range netPods {
			if np.sameAs == sp.Device && np.reachable {
				p.addr = np.addr
				if np.lanAddr != "" {
					p.lanAddr = np.lanAddr
				}
				if np.cloud.known {
					p.cloud = np.cloud
				}
			}
		}
		pods = append(pods, p)
	}
	for _, np := range netPods {
		if np.sameAs == "" && np.reachable {
			pods = append(pods, setupPod{addr: np.addr, lanAddr: np.lanAddr, cloud: np.cloud})
		}
	}
	return pods
}

func setupPodFromSerial(sp serialconsole.SerialPod) setupPod {
	p := setupPod{device: sp.Device, firmware: sp.Firmware}
	if sp.Addressed() {
		p.addr = benchpodconfig.EnsurePort(strings.TrimSpace(sp.IP))
		if !isUSBLinkAddr(p.addr) {
			p.lanAddr = p.addr
		}
	}
	if sp.CloudKnown {
		p.cloud = cloudState{known: true, Configured: sp.Registered, State: sp.CloudState, DeviceID: sp.DeviceID}
	}
	return p
}

func (e *realSetupEnv) waitForAddress(target string, wait time.Duration) (string, error) {
	deadline := time.Now().Add(wait)
	for {
		var err error
		if isUSBLinkAddr(target) {
			// No console here (no access to it, or --connection 10.237.x.y): ask over the USB link.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			ip := podIP(ctx, &tcpclient.Client{Addr: target})
			cancel()
			if ip != "" {
				return benchpodconfig.EnsurePort(ip), nil
			}
		} else {
			var pods []serialconsole.SerialPod
			pods, _, err = serialconsole.ProbeSerial(target, 2*time.Second)
			for _, sp := range pods {
				if err == nil && sp.Device == target && sp.Addressed() {
					return benchpodconfig.EnsurePort(strings.TrimSpace(sp.IP)), nil
				}
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return "", err
			}
			return "", errors.New("the pod still reports no address")
		}
		time.Sleep(3 * time.Second)
	}
}

func (e *realSetupEnv) setWifi(target, ssid, password string) (string, error) {
	ip, err := runSetWifi(e.with(target), ssid, password, false)
	if err != nil || ip == "" {
		return "", err
	}
	return benchpodconfig.EnsurePort(ip), nil
}

func (e *realSetupEnv) readPassword() (string, error) { return resolveWifiPassword("", false) }

func (e *realSetupEnv) answers(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := (&tcpclient.Client{Addr: addr, DialTimeout: 2 * time.Second}).Command(ctx, map[string]any{"cmd": "ping"})
	return err == nil
}

func (e *realSetupEnv) laVoltage(target string, mv int) (int, bool, error) {
	_, rep, err := laVoltageDo(e.with(target), mv, "")
	return rep.MV, rep.VrefOut != nil, err // only a digital v4 reports VREF OUT, which 5 V I/O needs
}

func (e *realSetupEnv) cloudStatus(addr string) cloudState {
	dp := discoveredPod{addr: addr}
	checkPod(&dp)
	return dp.cloud
}

func (e *realSetupEnv) signedIn() string {
	who, _ := currentSession("", "")
	return who
}

func (e *realSetupEnv) login() error {
	e.account, e.accountSet = nil, false
	return runLogin(defaultServerURL, "", false)
}

func (e *realSetupEnv) accountDevices() map[string]string {
	if !e.accountSet {
		e.account, e.accountSet = accountDevices(), true
	}
	return e.account
}

func (e *realSetupEnv) register(addr string) error {
	e.account, e.accountSet = nil, false
	return runRegister(e.with(addr), registerOptions{serverURL: defaultServerURL, wait: 30 * time.Second})
}

func (e *realSetupEnv) saveLaMV(deviceID string, mv int) (bool, error) {
	return saveLaMVToProfile(deviceID, mv)
}

func (e *realSetupEnv) saveLaMVOnPod(target string, mv int) (bool, error) {
	ctx, cancel, t, err := e.with(target).podClient("setup", wiringTimeout)
	if err != nil {
		return false, err
	}
	defer cancel()
	return saveLaMVOnPod(ctx, t.client, mv)
}

func (e *realSetupEnv) save(target string) error { return runSetConnection(e.g, target) }

func (e *realSetupEnv) latestFirmware() string { return latestFirmwareRelease() }

func (e *realSetupEnv) pair(p setupPod) (string, error) {
	if p.device != "" {
		return pairOverConsole(e.g, p.device, p.lanAddr)
	}
	if p.addr == "" {
		return "", nil
	}
	if isUSBLinkAddr(p.addr) {
		// Found over its USB network link, its console not seen. The link needs no pairing, but the
		// Ethernet or Wi-Fi address that setup finds or sets up, and saves, does.
		return pairAtUSBLink(p.addr, p.lanAddr)
	}
	known, required, paired := lanPairing(p.addr)
	if !known || !required || paired {
		return "", nil
	}
	if msg, ok, err := pairOverUSBLink(p.addr); ok {
		return msg, err
	}
	if p.cloud.Configured && e.signedIn() != "" {
		if name, ok := e.accountDevices()[strings.TrimSpace(p.cloud.DeviceID)]; ok {
			msg, err := pairOverCloud(e.g, name)
			if err != nil {
				return "", fmt.Errorf("pair this computer through embeddedci.com: %w. %v", err, errNotPaired)
			}
			return msg, nil
		}
	}
	return "", errNotPaired
}
