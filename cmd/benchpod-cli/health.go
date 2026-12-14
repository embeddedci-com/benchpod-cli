package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	dist "github.com/embeddedci-com/benchpod-cli/internal/distribution"
	"github.com/spf13/cobra"
)

// This report is also the support bundle. It never serializes state, paths,
// client configuration, environment values, raw errors or raw pod responses.
type healthReport struct {
	Schema                            int
	OK                                bool
	Platform, Manager, Stage          string
	Release, Profile, Channel, Python string
	Versions                          map[string]string
	Artifacts                         int
	Bytes                             int64
	Gateware, Loader, API             int
	Pod                               *healthPodVersions
}
type healthPodVersions struct {
	Version       string
	Gateware, API int
}

func inspectInstallation(c *cobra.Command, pod string) (healthReport, error) {
	r := healthReport{Schema: 1, Platform: dist.Platform(), Stage: "metadata"}
	if regexp.MustCompile("^v?[0-9]+[.][0-9]+[.][0-9]+$").MatchString(version) {
		r.Manager = version
	} else {
		r.Manager = "development"
	}
	m := distManager()
	i, err := m.Current()
	if err != nil {
		return r, err
	}
	if i.Profile != "all" && i.Profile != "developer" && i.Profile != "ai" {
		return r, errors.New("unexpected profile")
	}
	r.Release, r.Profile, r.Channel, r.Python = i.Release, i.Profile, i.Channel, i.Python
	r.Gateware, r.Loader, r.API = i.Gateware, i.Loader, i.ClientAPI
	r.Versions = map[string]string{}
	for _, k := range []string{"cli", "sdk", "mcp", "openhtf", "plugin", "desktop", "fw"} {
		r.Versions[k] = i.Versions[k]
	}
	for _, f := range i.Files {
		r.Artifacts++
		r.Bytes += f.Size
	}
	r.Stage = "installation"
	if err = i.Check(); err != nil {
		return r, fmt.Errorf("%w (restore with benchpod update --repair --from FEED)", err)
	}
	if pod != "" {
		r.Stage = "pod"
		cli, _ := i.Path("cli")
		timeout, _ := c.Flags().GetDuration("timeout")
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		ctx, cancel := context.WithTimeout(c.Context(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, cli, "status", "--json", "--connection", pod)
		cmd.Env = append(os.Environ(), "BENCHPOD_NO_FIRMWARE_REPORT=1")
		raw, err := cmd.Output()
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if err != nil {
			return r, fmt.Errorf("pod status: %w", err)
		}
		var st healthPodVersions
		if json.Unmarshal(raw, &st) != nil || !regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$").MatchString(st.Version) {
			return r, errors.New("need JSON status with firmware version over USB network, LAN or cloud")
		}
		r.Pod = &st
		if st.Version != i.Versions["fw"] || st.Gateware != i.Gateware || st.API != i.ClientAPI {
			return r, errors.New("pod differs from distribution targets; review compatibility before updating")
		}
	}
	r.Stage = "complete"
	r.OK = true
	return r, nil
}
func healthCommands() (*cobra.Command, *cobra.Command) {
	var pod string
	var machine, verbose bool
	check := &cobra.Command{Use: "check", Short: "Verify the managed installation and optionally compare a pod", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		if c.Flags().Changed("pod") && strings.TrimSpace(pod) == "" {
			return errors.New("--pod requires a connection")
		}
		r, err := inspectInstallation(c, pod)
		if machine {
			if e := json.NewEncoder(c.OutOrStdout()).Encode(r); e != nil {
				return e
			}
			if err != nil {
				return fmt.Errorf("%s check failed; retry without --json for details", r.Stage)
			}
			return nil
		}
		if r.Pod != nil {
			c.Printf("Pod reports firmware %s, gateware %d, API %d\n", r.Pod.Version, r.Pod.Gateware, r.Pod.API)
		}
		if err != nil {
			return err
		}
		if err = versions(c, distManager(), false); err != nil {
			return err
		}
		if verbose {
			c.Printf("Platform %s, Python %s, %d artifacts, %d bytes verified\n", r.Platform, r.Python, r.Artifacts, r.Bytes)
		}
		c.Println("Artifact signatures, hashes and Python dependencies verified.")
		return nil
	}}
	check.Flags().StringVar(&pod, "pod", "", "Read-only comparison using the specified connection")
	check.Flags().BoolVar(&machine, "json", false, "Print a structured health report")
	check.Flags().BoolVar(&verbose, "verbose", false, "Show platform, Python and verified sizes")
	check.MarkFlagsMutuallyExclusive("json", "verbose")
	support := &cobra.Command{Use: "support-bundle", Short: "Print a shareable local JSON report with no raw logs or credentials", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		r, _ := inspectInstallation(c, "")
		return json.NewEncoder(c.OutOrStdout()).Encode(r)
	}}
	return check, support
}
func cleanupCommand(m dist.Manager) *cobra.Command {
	var dry, apply bool
	cmd := &cobra.Command{Use: "cleanup", Short: "Preview or remove retired managed toolsets", Args: cobra.NoArgs, RunE: func(c *cobra.Command, a []string) error {
		dirs, err := m.Cleanup(apply && !dry)
		if err != nil {
			return err
		}
		for _, d := range dirs {
			c.Println(d)
		}
		if !apply {
			c.Printf("Preview: %d retired directories. Stop old processes before --apply.\n", len(dirs))
		} else {
			c.Printf("Removed %d retired directories.\n", len(dirs))
		}
		return nil
	}}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "List eligible directories (default)")
	cmd.Flags().BoolVar(&apply, "apply", false, "Remove retired installations")
	cmd.MarkFlagsMutuallyExclusive("dry-run", "apply")
	return cmd
}
