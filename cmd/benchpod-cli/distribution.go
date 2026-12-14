package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	dist "github.com/embeddedci-com/benchpod-cli/internal/distribution"
	"github.com/spf13/cobra"
)

type distOptions struct {
	dist.Manager
	developer, ai, all bool
}

func distManager() dist.Manager {
	home := os.Getenv("BENCHPOD_DIST_HOME")
	if home == "" {
		if root, e := os.UserHomeDir(); e == nil {
			home = filepath.Join(root, ".embeddedci", "distributions")
		}
	}
	return dist.Manager{Home: home, Source: os.Getenv("BENCHPOD_DIST_SOURCE"), Key: os.Getenv("BENCHPOD_DIST_KEY")}
}
func (o *distOptions) flags(c *cobra.Command, profiles bool) {
	o.Manager = distManager()
	f := c.Flags()
	// Never reflect local paths/passwords in generated usage.
	f.String("from", "", "Signed feed directory or HTTPS URL")
	f.String("key", "", "Trusted Ed25519 public key (PEM)")
	f.StringVar(&o.Channel, "channel", "", "stable, preview or dev")
	f.StringVar(&o.Release, "release", "", "Exact distribution version")
	if profiles {
		f.StringVar(&o.Python, "python", "", "Python executable for the isolated environment")
		f.BoolVar(&o.developer, "developer", false, "Install managed SDK and OpenHTF")
		f.BoolVar(&o.ai, "ai", false, "Install managed SDK and MCP")
		f.BoolVar(&o.all, "all", false, "Install managed SDK, MCP and OpenHTF")
		c.MarkFlagsMutuallyExclusive("developer", "ai", "all")
	}
}
func (o *distOptions) resolve(c *cobra.Command) {
	if c.Flags().Changed("from") {
		o.Source, _ = c.Flags().GetString("from")
	}
	if c.Flags().Changed("key") {
		o.Key, _ = c.Flags().GetString("key")
	}
}
func (o *distOptions) install(c *cobra.Command) error {
	o.resolve(c)
	profile := ""
	switch {
	case o.ai:
		profile = "ai"
	case o.developer:
		profile = "developer"
	case o.all:
		profile = "all"
	}
	if err := o.Install(profile); err != nil {
		return err
	}
	return versions(c, o.Manager, false)
}
func versions(c *cobra.Command, m dist.Manager, asJSON bool) error {
	i, e := m.Current()
	if e != nil {
		return e
	}
	if asJSON {
		return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"manager": version, "profile": i.Profile, "directory": i.Dir, "manifest": i.Manifest})
	}
	c.Printf("Distribution %s (%s, %s) · %s\nManager %s · managed CLI %s\nSDK %s", i.Release, i.Channel, i.Platform, i.Profile, version, i.Versions["cli"], i.Versions["sdk"])
	if i.Profile != "developer" {
		c.Printf(" · MCP %s", i.Versions["mcp"])
	}
	if i.Profile != "ai" {
		c.Printf(" · OpenHTF %s", i.Versions["openhtf"])
	}
	c.Printf("\nBundle targets: plugin %s · desktop %s · firmware %s · gateware %d · loader %d · API %d\nDirectory: %s\n", i.Versions["plugin"], i.Versions["desktop"], i.Versions["fw"], i.Gateware, i.Loader, i.ClientAPI, i.Dir)
	return nil
}

func distributionCommands() []*cobra.Command {
	var u, copyOpts, verifyOpts distOptions
	var jsonOutput bool
	var dest, pod string
	update := &cobra.Command{Use: "update", Short: "Install a verified workstation distribution without touching hardware", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error { return u.install(c) }}
	u.flags(update, true)
	rollback := &cobra.Command{Use: "rollback", Short: "Restore the previous managed workstation environment", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		m := distManager()
		if e := m.Rollback(); e != nil {
			return e
		}
		return versions(c, m, false)
	}}
	show := &cobra.Command{Use: "versions", Short: "Show managed versions and signed compatibility targets", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error { return versions(c, distManager(), jsonOutput) }}
	show.Flags().BoolVar(&jsonOutput, "json", false, "Print the installed manifest and directory")
	doctor := &cobra.Command{Use: "doctor", Short: "Verify the managed installation and optionally compare a pod", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		m := distManager()
		i, e := m.Current()
		if e != nil {
			return e
		}
		if e = i.Check(); e != nil {
			return e
		}
		if e = versions(c, m, false); e != nil {
			return e
		}
		c.Println("Artifact signatures, hashes and Python dependencies verified.")
		if pod != "" {
			cli, _ := i.Path("cli")
			cmd := exec.Command(cli, "status", "--json", "--connection", pod)
			cmd.Env = append(os.Environ(), "BENCHPOD_NO_FIRMWARE_REPORT=1")
			raw, err := cmd.Output()
			if err != nil {
				return fmt.Errorf("pod status: %w", err)
			}
			var st struct {
				Version       string
				Gateware, API int
			}
			if json.Unmarshal(raw, &st) != nil || st.Version == "" {
				return errors.New("need JSON status over USB network, LAN or cloud")
			}
			c.Printf("Pod reports firmware %s, gateware %d, API %d\n", st.Version, st.Gateware, st.API)
			if st.Version != i.Versions["fw"] || st.Gateware != i.Gateware || st.API != i.ClientAPI {
				return errors.New("pod differs from distribution targets; review compatibility before updating")
			}
		}
		return nil
	}}
	doctor.Flags().StringVar(&pod, "pod", "", "Read-only comparison using the specified connection")
	group := &cobra.Command{Use: "dist", Short: "Verify or copy a signed platform bundle"}
	verify := &cobra.Command{Use: "verify", Short: "Verify metadata and every artifact without installing", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		verifyOpts.resolve(c)
		b, e := verifyOpts.Candidate()
		if e != nil {
			return e
		}
		if e = b.Verify(); e != nil {
			return e
		}
		c.Printf("Verified %s (%s, %s)\n", b.Release, b.Channel, b.Platform)
		return nil
	}}
	verifyOpts.flags(verify, false)
	mirror := &cobra.Command{Use: "mirror", Short: "Create a verified offline feed for this platform", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		copyOpts.resolve(c)
		b, e := copyOpts.Candidate()
		if e != nil {
			return e
		}
		return b.Mirror(dest)
	}}
	copyOpts.flags(mirror, false)
	mirror.Flags().StringVar(&dest, "dest", "", "New offline feed directory")
	group.AddCommand(verify, mirror)
	managed := &cobra.Command{Use: "managed TOOL [ARGS...]", Short: "Run managed cli, python, mcp or an installed desktop executable", DisableFlagParsing: true, Args: cobra.MinimumNArgs(1), RunE: func(c *cobra.Command, a []string) error {
		i, e := distManager().Current()
		if e != nil {
			return e
		}
		var cmd *exec.Cmd
		if a[0] == "desktop" {
			if len(a) < 2 || !filepath.IsAbs(a[1]) {
				return errors.New("provide the absolute desktop executable path")
			}
			cli, _ := i.Path("cli")
			mcp, err := i.Path("mcp")
			if err != nil {
				return err
			}
			if len(strings.Fields(mcp)) != 1 {
				return errors.New("desktop requires BENCHPOD_DIST_HOME without whitespace")
			}
			cmd = exec.Command(a[1], a[2:]...)
			cmd.Env = append(os.Environ(), "BENCHPOD_CLI_COMMAND="+cli, "BENCHPOD_MCP_COMMAND="+mcp)
		} else {
			if a[0] == "plugin" {
				return errors.New("use plugin install instead")
			}
			tool, err := i.Path(a[0])
			if err != nil {
				return err
			}
			cmd = exec.Command(tool, a[1:]...)
		}
		return attached(cmd)
	}}
	plugins := &cobra.Command{Use: "plugin", Short: "Configure local AI clients"}
	var dry, native bool
	add := &cobra.Command{Use: "install CLIENT", Short: "Register the managed MCP server in claude, codex or cursor, or locate the desktop extension", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, a []string) error {
		m := distManager()
		i, e := m.Current()
		if e != nil {
			return e
		}
		if e = i.Check(); e != nil {
			return e
		}
		if native {
			return installNative(c, a[0], m.Home, i.Commits["plugin"], dry)
		}
		if a[0] == "desktop" {
			path, _ := i.Path("plugin")
			c.Println("Open this verified extension in Claude Desktop and approve it:", path)
			return nil
		}
		if _, e = i.Path("mcp"); e != nil {
			return e
		}
		self, e := os.Executable()
		if e != nil {
			return e
		}
		return registerClient(c, a[0], self, m.Home, dry)
	}}
	add.Flags().BoolVar(&dry, "dry-run", false, "Preview client configuration without writing it")
	add.Flags().BoolVar(&native, "native", false, "Install the pinned native marketplace plugin (requires Git and network)")
	plugins.AddCommand(add)
	return []*cobra.Command{update, rollback, show, doctor, group, managed, plugins}
}
func attached(cmd *exec.Cmd) error {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
func registerClient(c *cobra.Command, client, self, home string, dry bool) error {
	const alias = "benchpod-managed"
	switch client {
	case "claude", "codex":
		args := []string{"mcp", "add", alias, "--env", "BENCHPOD_DIST_HOME=" + home, "--", self, "managed", "mcp"}
		if client == "claude" {
			args = []string{"mcp", "add", "--scope", "user", alias, "-e", "BENCHPOD_DIST_HOME=" + home, "--", self, "managed", "mcp"}
		}
		if dry {
			return json.NewEncoder(c.OutOrStdout()).Encode(append([]string{client}, args...))
		}
		return attached(exec.Command(client, args...))
	case "cursor":
		dir, e := os.UserHomeDir()
		if e != nil {
			return e
		}
		path := filepath.Join(dir, ".cursor", "mcp.json")
		config := map[string]any{"command": self, "args": []string{"managed", "mcp"}, "env": map[string]string{"BENCHPOD_DIST_HOME": home}}
		if dry {
			return json.NewEncoder(c.OutOrStdout()).Encode(config)
		}
		return addCursor(path, alias, config)
	default:
		return errors.New("choose claude, codex, cursor or desktop")
	}
}
func addCursor(path, alias string, config map[string]any) error {
	doc := map[string]json.RawMessage{}
	servers := map[string]json.RawMessage{}
	old, err := os.ReadFile(path)
	if err == nil {
		if info, e := os.Lstat(path); e != nil || !info.Mode().IsRegular() {
			return errors.New("expected regular Cursor config")
		}
		if json.Unmarshal(old, &doc) != nil || doc == nil {
			return errors.New("invalid Cursor configuration")
		}
		if v, ok := doc["mcpServers"]; ok {
			if json.Unmarshal(v, &servers) != nil || servers == nil {
				return errors.New("invalid mcpServers")
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, ok := servers[alias]; ok {
		return errors.New("benchpod-managed already exists in Cursor, refusing to replace it")
	}
	value, e := json.Marshal(config)
	if e != nil {
		return e
	}
	servers[alias] = value
	doc["mcpServers"], e = json.Marshal(servers)
	if e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".mcp-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(doc)
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	now, e := os.ReadFile(path)
	if !bytes.Equal(old, now) || (e != nil && !os.IsNotExist(e)) {
		return errors.New("Cursor configuration changed during setup")
	}
	return os.Rename(f.Name(), path)
}

func installNative(c *cobra.Command, client, home, sha string, dry bool) error {
	verb := "install"
	switch client {
	case "codex":
		verb = "add"
	case "claude":
	default:
		return errors.New("--native requires codex or claude")
	}
	dir := filepath.Join(home, "marketplace-"+sha)
	commands := [][]string{
		{"git", "clone", "--no-checkout", "https://github.com/embeddedci-com/benchpod-mcp.git", dir},
		{"git", "-C", dir, "checkout", "--detach", sha},
		{client, "plugin", "marketplace", "add", dir},
		{client, "plugin", verb, "benchpod@benchpod-mcp"},
	}
	if dry {
		for _, args := range commands {
			c.Printf("%q\\n", args)
		}
		return nil
	}
	if _, err := os.Lstat(dir); err == nil {
		// A client can fail after checkout. Only retry from a clean, pinned tree.
		head, e := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
		status, se := exec.Command("git", "-C", dir, "status", "--porcelain", "--ignored").Output()
		if e != nil || se != nil || strings.TrimSpace(string(head)) != sha || len(status) != 0 {
			return fmt.Errorf("unexpected checkout at %s", dir)
		}
		commands = commands[2:]
	}
	for _, args := range commands {
		if err := attached(exec.Command(args[0], args[1:]...)); err != nil {
			return err
		}
	}
	return nil
}
