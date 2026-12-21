package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/serverapi"
	"github.com/libp2p/zeroconf/v2"
	"github.com/spf13/cobra"
)

type rfClient struct {
	api                  *serverapi.Client
	device               string
	client               *http.Client
	origin, token, lease string
}

func rfOrigin(board string) (string, error) {
	if !strings.Contains(board, "://") {
		board = "https://" + board
	}
	u, e := url.Parse(board)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || !(u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return "", errors.New("expected HTTPS RF host or numeric HTTP loopback")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "8444")
	}
	return u.Scheme + "://" + u.Host + "/api/v1", nil
}

// newRFLeaseID makes the lease id the cloud path sends; the CLI knows it
// before acquiring, so it can always release it.
func newRFLeaseID() (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	return "l_" + hex.EncodeToString(id), nil
}

func validRFLeaseID(id string) bool {
	return strings.HasPrefix(id, "l_") && !strings.ContainsAny(id, "/?#")
}

func (c *rfClient) call(ctx context.Context, method, path string, body map[string]any) (map[string]any, error) {
	if c.api != nil {
		target := "/api/v1" + path
		switch {
		case path == "/lease":
			if c.lease == "" {
				id, err := newRFLeaseID()
				if err != nil {
					return nil, err
				}
				c.lease = id
			}
			target = "/lease"
			body = map[string]any{"lease_id": c.lease, "ttl_seconds": body["ttl_s"]}
		case strings.HasPrefix(path, "/lease/"):
			target = "/lease/release"
			method = "POST"
			body = map[string]any{"lease_id": c.lease}
		}
		c.api.LeaseID = c.lease
		return c.api.RFRequest(ctx, c.token, c.device, method, target, body)
	}
	var data []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		data = b
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if c.lease != "" {
		req.Header.Set("X-Lease-Id", c.lease)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("RF %s request failed", method)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("RF HTTP %d: %v", resp.StatusCode, out["error"])
	}
	return out, nil
}

func newRFCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "rf", Short: "Connect to BenchPod RF and run radio tests"}
	var token, ca string
	var compact bool
	cmd.PersistentFlags().StringVar(&token, "board-token", "", "agent token (prefer RF_TOKEN)")
	cmd.PersistentFlags().StringVar(&ca, "ca-file", "", "agent CA bundle (RF_CA_FILE)")
	cmd.PersistentFlags().BoolVar(&compact, "json", false, "compact JSON output")
	emit := func(c *cobra.Command, v any) error {
		enc := json.NewEncoder(c.OutOrStdout())
		if !compact {
			enc.SetIndent("", "  ")
		}
		return enc.Encode(v)
	}
	var flags visionServerFlags
	cmd.PersistentFlags().StringVar(&flags.serverURL, "server-url", defaultServerURL, "EmbeddedCI server URL")
	cmd.PersistentFlags().StringVar(&flags.tokenFile, "token-file", "", "CLI login token cache")
	for _, spec := range []struct {
		use, desc string
		argc      int
	}{
		{"list", "List RF agents in the active organization", 0},
		{"register <name> <public-key>", "Register the public key printed by benchpod-rf-agent -cloud-init", 2},
		{"deregister <name or id>", "Disconnect and deregister an RF agent", 1},
	} {
		cmd.AddCommand(&cobra.Command{Use: spec.use, Short: spec.desc, Args: cobra.ExactArgs(spec.argc), RunE: func(c *cobra.Command, args []string) error {
			api, cred, err := flags.credential(c.Context())
			if err != nil {
				return err
			}
			var result any
			switch c.Name() {
			case "list":
				agents, err := api.ListRFDevices(c.Context(), cred)
				if err != nil {
					return err
				}
				if compact {
					return emit(c, agents)
				}
				if len(agents) == 0 {
					fmt.Fprintln(c.OutOrStdout(), "No RF agents. Use benchpod rf register <name> <public-key> to add one.")
					return nil
				}
				table := tabwriter.NewWriter(c.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(table, "NAME\tSTATUS\tCONNECTION\tDEVICE ID")
				for _, a := range agents {
					status := "offline"
					if a.Online {
						status = "online"
					}
					fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", a.Name, status, a.Connection, a.ID)
				}
				return table.Flush()
			case "register":
				agent, err := api.RegisterRFDevice(c.Context(), cred, args[0], args[1])
				if err != nil {
					return err
				}
				if compact {
					return emit(c, agent)
				}
				fmt.Fprintf(c.OutOrStdout(), "Registered %s. Start the agent with -cloud-key PATH -cloud-device %s\nCheck the connection with benchpod rf status %s\n", agent.Name, agent.ID, agent.Connection)
				return nil
			case "deregister":
				agents, listErr := api.ListRFDevices(c.Context(), cred)
				if listErr != nil {
					return listErr
				}
				var id string
				for _, a := range agents {
					if a.ID == args[0] || a.Name == args[0] {
						if id != "" {
							return errors.New("ambiguous device reference")
						}
						id = a.ID
					}
				}
				if id == "" {
					return errors.New("RF agent not found in this organization")
				}
				result, err = api.DeregisterRFDevice(c.Context(), cred, id)
			}
			if err != nil {
				return err
			}
			return emit(c, result)
		}})
	}
	cmd.AddCommand(&cobra.Command{Use: "discover", Short: "List RF agent HTTPS origins over mDNS", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(c.Context(), g.effectiveTimeout(3*time.Second))
		defer cancel()
		ch := make(chan *zeroconf.ServiceEntry, 16)
		opts := []zeroconf.ClientOption{zeroconf.SelectIPTraffic(zeroconf.IPv4)}
		if ifaces := multicastIfaces(); len(ifaces) > 0 {
			opts = append(opts, zeroconf.SelectIfaces(ifaces))
		}
		done := make(chan struct{})
		seen := map[string]bool{}
		origins := []string{}
		go func() {
			defer close(done)
			for e := range ch {
				host := strings.TrimSuffix(e.HostName, ".")
				if host == "" || e.Port <= 0 {
					continue
				}
				v := "https://" + net.JoinHostPort(host, strconv.Itoa(e.Port))
				if !seen[v] {
					origins = append(origins, v)
					seen[v] = true
				}
			}
		}()
		if err := zeroconf.Browse(ctx, "_benchpod-rf._tcp", "local.", ch, opts...); err != nil {
			return err
		}
		<-done
		sort.Strings(origins)
		return emit(c, origins)
	}})
	add := func(parent *cobra.Command, name, desc, path string, scan bool) {
		sub := &cobra.Command{Use: name + " [board]", Short: desc, Args: cobra.MaximumNArgs(1)}
		var filter, digest, wifiID, profile string
		iq := strings.HasSuffix(path, "/nbiot/cells")
		if iq {
			sub.Flags().StringVar(&profile, "profile", "lab-echo", "lab-echo (valid SIM), lab-reject (unknown subscriber) or lab-bad-sim (authentication failure)")
		}
		var verifyOnly bool
		update := path == "/radios/ble1/firmware/update"
		if update {
			sub.Flags().StringVar(&digest, "sha256", "", "trusted SHA-256 of the operator-staged Nordic image")
			sub.Flags().BoolVar(&verifyOnly, "verify-only", false, "validate the staged image without transferring it")
		}
		if scan && strings.Contains(path, "/wifi/") {
			sub.Flags().StringVar(&wifiID, "radio", "wifi1", "Wi-Fi radio (wifi1 or wifi2)")
		}
		if scan && !iq {
			sub.Flags().StringVar(&filter, "name", "", "exact BLE name or Wi-Fi SSID")
		}
		sub.RunE = func(c *cobra.Command, args []string) (err error) {
			endpoint := path
			if update {
				decoded, e := hex.DecodeString(digest)
				if e != nil || len(decoded) != 32 {
					return errors.New("provide the expected image digest with --sha256")
				}
			}
			if wifiID != "" {
				if wifiID != "wifi1" && wifiID != "wifi2" {
					return errors.New("expected wifi1 or wifi2")
				}
				endpoint = strings.Replace(path, "/wifi1/", "/"+wifiID+"/", 1)
			}
			board := os.Getenv("RF_CONNECTION")
			if len(args) == 1 {
				board = args[0]
			}
			var client rfClient
			if strings.HasPrefix(board, "embeddedci:") {
				if strings.Contains(path, "/firmware") {
					return errors.New("firmware requires LAN access")
				}
				api, cred, err := flags.credential(c.Context())
				if err != nil {
					return err
				}
				agents, err := api.ListRFDevices(c.Context(), cred)
				if err != nil {
					return err
				}
				for _, agent := range agents {
					if agent.Connection == board {
						client.device = agent.ID
						break
					}
				}
				if client.device == "" {
					return errors.New("RF agent not found in this organization")
				}
				api.HTTP.Timeout = g.effectiveTimeout(95 * time.Second)
				client.api, client.token = api, cred
			} else {
				origin, err := rfOrigin(board)
				if err != nil {
					return err
				}
				t := token
				if t == "" {
					t = os.Getenv("RF_TOKEN")
				}
				if t == "" {
					return errors.New("set RF_TOKEN or --board-token")
				}
				roots := ca
				if roots == "" {
					roots = os.Getenv("RF_CA_FILE")
				}
				transport := &http.Transport{}
				if roots != "" {
					b, err := os.ReadFile(roots)
					if err != nil {
						return err
					}
					pool := x509.NewCertPool()
					if !pool.AppendCertsFromPEM(b) {
						return errors.New("invalid RF CA bundle")
					}
					transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
				}
				defer transport.CloseIdleConnections()
				client = rfClient{origin: origin, token: t, client: &http.Client{Transport: transport, Timeout: g.effectiveTimeout(20 * time.Second), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			}
			method := "GET"
			var payload map[string]any
			if scan || update {
				ttl := 45
				if iq {
					if profile != "lab-echo" && profile != "lab-reject" && profile != "lab-bad-sim" {
						return errors.New("invalid lab profile")
					}
					ttl = 180
					if client.client != nil {
						client.client.Timeout = g.effectiveTimeout(95 * time.Second)
					}
				}
				if update {
					ttl = 120
					client.client.Timeout = g.effectiveTimeout(95 * time.Second)
				}
				cloud := client.api != nil
				if cloud {
					// The CLI picks the id on the cloud path: it is known (and valid)
					// before the acquire, so the release below always matches it.
					id, idErr := newRFLeaseID()
					if idErr != nil {
						return idErr
					}
					client.lease = id
				}
				lease, acquireErr := client.call(c.Context(), "POST", "/lease", map[string]any{"who": "benchpod-cli", "ttl_s": ttl})
				if acquireErr != nil {
					return acquireErr
				}
				if !cloud {
					client.lease, _ = lease["lease_id"].(string)
				}
				if !validRFLeaseID(client.lease) {
					// An unsafe id cannot go into a release URL; the agent's TTL ends the lease.
					return errors.New("invalid RF lease response")
				}
				defer func() {
					_, cleanup := client.call(context.Background(), "DELETE", "/lease/"+client.lease, nil)
					if cleanup != nil && err == nil {
						err = cleanup
					}
				}()
				method = "POST"
				if update {
					payload = map[string]any{"sha256": strings.ToLower(digest), "verify_only": verifyOnly}
				} else if iq {
					payload = map[string]any{"profile": profile, "backend": "iq"}
				} else if wifiID != "" {
					payload = map[string]any{"ssid": filter}
				} else {
					payload = map[string]any{"name": filter}
				}
			}
			out, err := client.call(c.Context(), method, endpoint, payload)
			if err != nil {
				return err
			}
			if iq {
				session, _ := out["session"].(string)
				if session == "" || strings.ContainsAny(session, "./?#") {
					return errors.New("invalid cell session")
				}
				events, readErr := client.call(c.Context(), "GET", "/events", nil)
				_, stopErr := client.call(context.Background(), "DELETE", endpoint+"/"+session, nil)
				if readErr != nil {
					return readErr
				}
				if stopErr != nil {
					return stopErr
				}
				out["events"] = events["events"]
			}
			return emit(c, out)
		}
		parent.AddCommand(sub)
	}
	add(cmd, "status", "Show agent status and radio inventory", "/status", false)
	add(cmd, "capabilities", "Show callable RF operations", "/capabilities", false)
	nb := &cobra.Command{Use: "nbiot", Short: "Run simulated NB-IoT tests"}
	add(nb, "attach", "Simulate an NB-IoT attach with IQ samples and show the event timeline", "/radios/sdr1/nbiot/cells", true)
	cmd.AddCommand(nb)
	firmware := &cobra.Command{Use: "firmware", Short: "Inspect or update the dedicated Nordic RF peer"}
	add(firmware, "status", "Show the running firmware and the operator-staged image", "/radios/ble1/firmware", false)
	add(firmware, "update", "Install the staged image after physical RESET, or verify it offline", "/radios/ble1/firmware/update", false)
	cmd.AddCommand(firmware)
	for _, kind := range []string{"ble", "wifi"} {
		radio := &cobra.Command{Use: kind, Short: "Use the dedicated " + kind + " fixture"}
		add(radio, "scan", "Scan under a temporary lease", "/radios/"+kind+"1/"+kind+"/scan", true)
		cmd.AddCommand(radio)
	}
	return cmd
}
