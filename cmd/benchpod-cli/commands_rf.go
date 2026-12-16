package main

import (
	"bytes"
	"context"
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
	"time"

	"github.com/libp2p/zeroconf/v2"
	"github.com/spf13/cobra"
)

type rfClient struct {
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

func (c *rfClient) call(ctx context.Context, method, path string, body map[string]any) (map[string]any, error) {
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
	cmd := &cobra.Command{Use: "rf", Short: "Inspect and exercise a dedicated EmbeddedCI RF agent"}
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
		var filter, digest, wifiID string
		var verifyOnly bool
		update := path == "/radios/ble1/firmware/update"
		if update {
			sub.Flags().StringVar(&digest, "sha256", "", "trusted SHA-256 of the operator-staged Nordic image")
			sub.Flags().BoolVar(&verifyOnly, "verify-only", false, "validate the staged image without transferring it")
		}
		if scan && strings.Contains(path, "/wifi/") {
			sub.Flags().StringVar(&wifiID, "radio", "wifi1", "Wi-Fi radio (wifi1 or wifi2)")
		}
		if scan {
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
			client := rfClient{origin: origin, token: t, client: &http.Client{Transport: transport, Timeout: g.effectiveTimeout(20 * time.Second), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			method := "GET"
			var payload map[string]any
			if scan || update {
				ttl := 45
				if update {
					ttl = 120
					client.client.Timeout = g.effectiveTimeout(95 * time.Second)
				}
				lease, acquireErr := client.call(c.Context(), "POST", "/lease", map[string]any{"who": "benchpod-cli", "ttl_s": ttl})
				if acquireErr != nil {
					return acquireErr
				}
				client.lease, _ = lease["lease_id"].(string)
				if !strings.HasPrefix(client.lease, "l_") || strings.ContainsAny(client.lease, "/?#") {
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
			return emit(c, out)
		}
		parent.AddCommand(sub)
	}
	add(cmd, "status", "Show agent status and radio inventory", "/status", false)
	add(cmd, "capabilities", "Show callable RF operations", "/capabilities", false)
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
