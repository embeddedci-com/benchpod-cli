package main

import (
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/ci"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// globalFlags holds the persistent (global) flags shared by every subcommand.
// They are bound through Viper so BENCHPOD_* environment variables also work
// (e.g. BENCHPOD_CONNECTION=usb), with precedence flag > env > default.
type globalFlags struct {
	connection     string
	configFile     string
	outputFilename string
	timeout        time.Duration
	tls            string // --tls: auto | on | off (tcpclient.DefaultTLSMode)
	tlsCA          string // --tls-ca: verify the pod's certificate against these roots

	org string // --org: the embeddedci.com organization cloud calls act in (cloudOrg)

	noFirmwareReport bool // --no-firmware-report: do not tell embeddedci.com about firmware updates (fwreport.go)

	wiringProfile string // --wiring-profile: the pod wiring profile to use (wiring.go); "" = the pod's default

	usbAddr string // the pod's USB network address, once networkTarget found it (one probe per run)
	usbErr  error  // why it found none (also one probe per run: the console may be open later)
}

// effectiveTimeout returns the explicit --timeout when set (> 0), else the
// command's own default. Each command knows a sensible default deadline; the
// global flag is an override.
func (g *globalFlags) effectiveTimeout(def time.Duration) time.Duration {
	if g.timeout > 0 {
		return g.timeout
	}
	return def
}

// version is the CLI version. It defaults to "dev" for local builds and is
// overridden at release time via -ldflags "-X main.version=<tag>" (see the
// GoReleaser config and the release workflow).
var version = "dev"

// newRootCmd builds the benchpod root command, wires the persistent flags
// through Viper, and registers all subcommands.
func newRootCmd() *cobra.Command {
	// Every JSON command names this CLI to the pod ("client"), next to its client_api.
	tcpclient.SetClientName("cli " + strings.TrimPrefix(version, "v"))
	g := &globalFlags{}
	root := &cobra.Command{
		Use:     "benchpod",
		Version: version,
		Short:   "EmbeddedCI BenchPod CLI",
		Long: "EmbeddedCI BenchPod CLI.\n\n" +
			"New pod? Run `benchpod setup`: it finds the pod, gets it on the network, sets\n" +
			"the board I/O voltage, registers it with embeddedci.com and saves the connection.\n\n" +
			"--connection says where and how to reach the pod; the transport follows from\n" +
			"its value. An address (192.168.1.5) uses the pod's network API (TLS on 8443,\n" +
			"pinned on first use); a device path (/dev/tty..., COM3) or `usb` uses the pod's\n" +
			"USB network adapter; embeddedci:<name> goes through embeddedci.com to the pod\n" +
			"with that name on your account (signed in with `benchpod login`, or\n" +
			"BENCHPOD_API_KEY). Omit --connection to use the default saved by\n" +
			"`benchpod discover --save` or `benchpod set-connection`.\n" +
			"--org (or BENCHPOD_ORG) picks which of your embeddedci.com organizations cloud\n" +
			"calls act in, by id, slug or name; the default is the one active in the web app.\n\n" +
			"This CLI drives firmware 4.0. Against firmware 3.x only status, flash-self,\n" +
			"install-blobs, dfu, bootsel, discover and identity run (exit code 7 otherwise:\n" +
			"update the pod with `benchpod flash-self`).\n\n" +
			"Over USB every pod command sends JSON over the pod's USB network adapter; the\n" +
			"USB console is only for status, dfu, bootsel, identity, lan-policy, usb-network\n" +
			"and net-reset. USB networking off: `benchpod usb-network on --connection usb`.\n" +
			"Through embeddedci.com: status, ping, la voltage, la pull, la status, la step,\n" +
			"la pins, la dir, i2c, generate, sensor, lan-policy, sig-policy, cloud ca\n" +
			"show/clear, cloud proxy, the Wi-Fi commands, deregister and flash-self\n" +
			"(embeddedci.com runs the update). flash-self reflashes the pod over USB DFU\n" +
			"unless --network or an embeddedci: connection. A command that cannot use the\n" +
			"connection says so and names what to use instead.\n\n" +
			"Commands that take pins default the ones you leave out from the pod's wiring\n" +
			"profile (--wiring-profile, else the pod's default).\n\n" +
			exitCodesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		// Apply Viper precedence (flag > env > default) into g before any RunE.
		PersistentPreRunE: func(c *cobra.Command, _ []string) error {
			tcpclient.SetAllowAnyPodAPI(allowsAnyPodAPI(c))
			tcpclient.SetAPIProbe(apiProbe)
			g.connection = viper.GetString("connection")
			g.configFile = viper.GetString("config-file")
			g.outputFilename = viper.GetString("out")
			g.timeout = viper.GetDuration("timeout")
			g.tls = viper.GetString("tls")
			g.tlsCA = viper.GetString("tls-ca")
			g.org = strings.TrimSpace(viper.GetString("org"))
			g.wiringProfile = strings.TrimSpace(viper.GetString("wiring-profile"))
			cloudOrg = g.org
			mode, err := tcpclient.ParseTLSMode(g.tls)
			if err != nil {
				return usageErrorf("%v", err)
			}
			tcpclient.DefaultTLSMode = mode
			tcpclient.TLSCAFile = g.tlsCA
			return nil
		},
	}

	pf := root.PersistentFlags()
	pf.StringVar(&g.connection, "connection", "",
		`how to reach the pod: its network address (192.168.1.5[:8080]), its name (benchpod-a1b2c3 or a1b2c3, found on the LAN over mDNS, else on USB), a device path (/dev/tty..., COM3), "usb" to auto-detect the pod over USB (its console, and its USB network adapter for the network commands), usb:<name> for one of several pods on USB, or embeddedci:<name> to go through embeddedci.com (default: the saved set-connection target)`)
	pf.StringVar(&g.configFile, "config-file", "", "path to config file")
	pf.StringVar(&g.outputFilename, "out", "", "write command output to this file instead of stdout (benchpod ci: the run folder)")
	pf.DurationVar(&g.timeout, "timeout", 0, "overall command deadline (0 = per-command default)")
	pf.StringVar(&g.tls, "tls", "auto",
		"TLS to the pod's LAN API: auto (TLS on 8443 when the pod has it, pinned on first use), on (TLS only) or off (plaintext 8080: firmware 4.0 answers it on the LAN only after 'benchpod lan-tls https-only off')")
	pf.StringVar(&g.tlsCA, "tls-ca", "", "PEM file of CA certificates: verify the pod's TLS certificate and name against them instead of pinning")
	pf.StringVar(&g.org, "org", "",
		"embeddedci.com organization for cloud calls (embeddedci:<name>, login-backed commands): its id, slug or name (default: the active organization in the web app; also BENCHPOD_ORG)")
	pf.StringVar(&g.wiringProfile, "wiring-profile", "",
		"the wiring profile stored on the pod that fills in pins a command leaves out (default: the pod's default profile; also BENCHPOD_WIRING_PROFILE)")
	pf.BoolVar(&g.noFirmwareReport, "no-firmware-report", false,
		"do not report firmware and blob updates to embeddedci.com (also BENCHPOD_NO_FIRMWARE_REPORT=1)")

	viper.SetEnvPrefix("BENCHPOD")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()
	for _, name := range []string{"connection", "config-file", "out", "timeout", "tls", "tls-ca", "org", "wiring-profile"} {
		_ = viper.BindPFlag(name, pf.Lookup(name))
	}

	// Commands are grouped in the help by what they act on.
	groups := []struct {
		id, title string
		cmds      []*cobra.Command
	}{
		{"setup", "Setup:", []*cobra.Command{
			newSetupCmd(g), newDiscoverCmd(g), newSetConnectionCmd(g),
			newSetWifiCmd(g), newShowNetworkCmd(g), newScanWifiCmd(g), newClearWifiCmd(g), newNetResetCmd(g),
			newUSBBridgeCmd(g), newUSBReattachCmd(g), newBridgeCmd(g),
		}},
		{"pod", "The pod:", []*cobra.Command{
			newStatusCmd(g), newPingCmd(g), newLACmd(g), newIdentityCmd(g),
			newFlashSelfCmd(g), newInstallBlobsCmd(g), newBootselCmd(g), newDfuCmd(g),
			newLanPolicyCmd(g), newSigPolicyCmd(g), newUSBNetworkCmd(g), newLogLevelCmd(g), newPodLogCmd(g), newRebootCmd(g), newSigLockCmd(g), newLoaderUpdateCmd(g), newLanTLSCmd(g), newLanClientsCmd(g), newLanPairingCmd(g),
			newWiringCmd(g), newExplainCmd(),
		}},
		{"target", "The target (DUT) and analog I/O:", []*cobra.Command{
			newFlashCmd(g), newSPIFlashCmd(g), newGenerateCmd(g), newCaptureCmd(g),
			newMeasureCmd(g), newTestCmd(g), newADCRangeCmd(g), newSensorCmd(g), newSeqCmd(g), newI2CCmd(g), newExpansionCmd(g),
			newDetectCmd(g), newUSBHostCmd(g), newUSBFlashCmd(g), newUSBCheckCmd(g), newUSBHIDCmd(g),
		}},
		{"ci", "Continuous integration:", []*cobra.Command{newCICmd(g)}},
		{"cloud", "embeddedci.com:", []*cobra.Command{
			newLoginCmd(g), newLogoutCmd(g), newRegisterCmd(g), newDeregisterCmd(g), newCloudCmd(g), newVisionCmd(g), newRFCmd(g),
		}},
	}
	for _, grp := range groups {
		root.AddGroup(&cobra.Group{ID: grp.id, Title: grp.title})
		for _, c := range grp.cmds {
			c.GroupID = grp.id
			root.AddCommand(c)
		}
	}
	for _, d := range distributionCommands() {
		d.GroupID = "setup"
		root.AddCommand(d)
	}
	// pflag writes a bool flag as --json[=true|false]; the plain form says the same in fewer characters.
	cobra.AddTemplateFunc("flagUsages", func(fs *pflag.FlagSet) string {
		return strings.ReplaceAll(fs.FlagUsages(), "[=true|false]", "")
	})
	tmpl := root.UsageTemplate()
	tmpl = strings.ReplaceAll(tmpl, ".LocalFlags.FlagUsages", "flagUsages .LocalFlags")
	tmpl = strings.ReplaceAll(tmpl, ".InheritedFlags.FlagUsages", "flagUsages .InheritedFlags")
	root.SetUsageTemplate(tmpl)
	return root
}

// Execute builds and runs the root command, translating any error into a
// process exit code (exitCode). Commands log their own diagnostics (and Cobra's
// output is silenced), so a non-nil error here just needs a final line.
func Execute() int {
	log.SetFlags(0)
	log.SetPrefix("[benchpod] ")
	return run(os.Args[1:])
}

// run runs the CLI with args and returns its exit code.
func run(args []string) int {
	savedConnectionUsed = ""
	root := newRootCmd()
	markUsageErrors(root)
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err == nil {
		return exitOK
	}
	if code, ok := ciCommandExit(err); ok {
		// benchpod ci printed its own summary; a message is only there for an early stop.
		if msg := err.Error(); !strings.HasPrefix(msg, "benchpod ci: exit ") {
			log.Printf("%s", msg)
		}
		return code
	}
	var quiet *silentExit
	if errors.As(err, &quiet) {
		return quiet.code
	}
	log.Printf("%v", withSavedConnectionHint(withRefusalHint(err), savedConnectionUsed))
	if cmd != nil && isCICommand(cmd) {
		// benchpod ci: the CLI's codes 2 (usage), 5, 6 and 7 mean the same there; anything else
		// before the run is a setup error.
		switch c := exitCode(err); c {
		case exitUsage, exitUnreachable, exitUpdateCLI, exitUpdatePod:
			return c
		}
		return ci.ExitSetup
	}
	return exitCode(err)
}

// apiProbe: before a pod's first command, read its status once and stop on an API level this CLI
// does not drive (tcpclient.SetAPIProbe). Tests whose fake pods answer status without an api
// turn it off.
var apiProbe = true

// anyPodAPICommands still run against a pod whose firmware this CLI does not drive: one that needs
// a newer CLI (exit code 6 otherwise) or one older than firmware 4.0 (exit code 7 otherwise). They
// show the pod's state or change its firmware, which is how such a pod is upgraded, rolled back
// or looked at; over firmware 3.x they keep the requests 3.x takes. `status` prints a warning.
var anyPodAPICommands = map[string]bool{
	"status": true, "flash-self": true, "install-blobs": true, "dfu": true, "bootsel": true,
	"discover": true, "identity": true,
}

func allowsAnyPodAPI(c *cobra.Command) bool {
	return c.Parent() != nil && !c.Parent().HasParent() && anyPodAPICommands[c.Name()]
}
