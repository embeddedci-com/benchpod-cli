// Package bridge manages standalone BenchPod Wi-Fi bridges over mutual TLS.
package bridge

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
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/fwsign"
)

type Profile struct{ Name, Server, Client, Key string }
type Status struct {
	Version  string `json:"version"`
	Hash     string `json:"elf_sha256"`
	Slot     string `json:"slot"`
	Pending  bool   `json:"pending"`
	Ethernet bool   `json:"ethernet"`
	Reset    bool   `json:"reset,omitempty"` // the firmware takes a reset (0.1.9 or later)
	Sig2     bool   `json:"sig2,omitempty"`  // it takes a .sig2, and a release build nothing else (0.1.11 or later)
	// Firmware 0.1.10 or later:
	Mode      string `json:"mode,omitempty"`      // "generic": a pod's bridge has no such API
	Undecided bool   `json:"undecided,omitempty"` // the first cable may still make it a pod's
	Pod       bool   `json:"pod,omitempty"`       // a pod is paired with it too
}
type Client struct {
	profile []byte
	base    string
	http    *http.Client
}

var Host = regexp.MustCompile(`^benchpod-bridge-[a-f0-9]{6}$`)

func profilePath(ip string) (string, error) {
	a, err := netip.ParseAddr(ip)
	if !Host.MatchString(ip) && (err != nil || !a.Is4() || !a.IsPrivate()) {
		return "", fmt.Errorf("expected a bridge name or private IPv4 address, got %q", ip)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "benchpod-cli", "bridges", ip+".json"), nil
}

func New(ip, name string) (*Client, error) {
	path, err := profilePath(name)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read credentials (use wifi-bridge pair first): %w", err)
	}
	return client(ip, raw)
}
func client(ip string, raw []byte) (*Client, error) {
	var p Profile
	if json.Unmarshal(raw, &p) != nil || p.Name == "" {
		return nil, errors.New("invalid bridge profile")
	}
	cert, err := tls.X509KeyPair([]byte(p.Client), []byte(p.Key))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(p.Server)) {
		return nil, errors.New("invalid bridge certificate")
	}
	// Pin the factory certificate and use its stable name even after a DHCP change.
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: p.Name, RootCAs: roots, GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil }},
		TLSHandshakeTimeout: 8 * time.Second, IdleConnTimeout: 3 * time.Second, MaxConnsPerHost: 1}
	return &Client{profile: raw, base: "https://" + ip + "/v1/", http: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Probe reports whether the bridge answers at ip. With a stored profile it
// completes the pinned TLS handshake (so an address that belongs to another
// device fails); without one it only needs the TLS port to accept a handshake.
func Probe(ctx context.Context, ip, name string) error {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
	if c, err := New(ip, name); err == nil {
		defer c.Close()
		cfg = c.http.Transport.(*http.Transport).TLSClientConfig.Clone()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d := tls.Dialer{Config: cfg}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
	if err != nil {
		return err
	}
	return conn.Close()
}

func (c *Client) save(name string) error {
	path, err := profilePath(name)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".pair-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(c.profile)
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), path)
}

func (c *Client) Close() { c.http.CloseIdleConnections() }
func (c *Client) request(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &httpError{resp.StatusCode, resp.Status, b}
	}
	return b, nil
}
func (c *Client) Status(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var s Status
	b, err := c.request(ctx, "GET", "status", nil)
	if err != nil {
		return s, err
	}
	if json.Unmarshal(b, &s) != nil || len(s.Hash) != 64 || s.Version == "" || s.Slot == "" {
		return s, errors.New("invalid bridge status")
	}
	return s, nil
}

// A .bpu is the detached signed manifest (.sig, or .sig2 for a bridge with Status.Sig2) followed by the exact ESP-IDF binary.
// Only the Ed25519 signature is checked here: the bridge checks the post-quantum one of a .sig2.
// The app descriptor starts at offset 32, with the ELF digest at offset 176.
// emc names an EMC test build's version ("0.1.8-emc"), "" for normal firmware.
func inspect(b []byte, keys []fwsign.Key) (hash, emc string, err error) {
	n := fwsign.ManifestLen
	if isFormat2(b) {
		n = fwsign.Manifest2Len
	}
	if len(b) < n+208 || len(b) > n+0x2e0000 {
		return "", "", errors.New("invalid bridge bundle size")
	}
	img := b[n:]
	result, _, m := fwsign.Verify(b[:n], img, fwsign.TargetBridge, keys)
	if result != fwsign.ResultOK {
		return "", "", fmt.Errorf("bridge signature check: %s", result)
	}
	field := func(off int) string { return strings.TrimRight(string(img[off:off+32]), "\x00") }
	if img[0] != 0xe9 || field(80) != "benchpod-wifi-bridge" {
		return "", "", errors.New("not a Wi-Fi bridge image")
	}
	hash = hex.EncodeToString(img[176:208])
	version := field(48)
	// An EMC test build carries asset version 0. Older ones have no way back without the pads.
	if base, ok := strings.CutSuffix(version, "-emc"); ok {
		if m.Version != 0 || !emcCapable(base) {
			return "", "", fmt.Errorf("EMC test build %s cannot be installed over Wi-Fi: it needs to be 0.1.8-emc or later", version)
		}
		return hash, version, nil
	}
	if m.Version < 0x107 || version != fwsign.UnpackVersion(m.Version) {
		return "", "", errors.New("expected shared bridge firmware 0.1.7 or later")
	}
	return hash, "", nil
}

// emcCapable reports whether bridge firmware "X.Y.Z" is 0.1.8 or later: the first that takes an EMC
// test build over Wi-Fi, and whose EMC build goes back to the normal firmware with the PAIR button.
func emcCapable(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return false
	}
	var v uint64
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || (i > 0 && n > 0xFF) {
			return false
		}
		v = v<<8 | n
	}
	return v >= 0x108
}

func isFormat2(b []byte) bool { return len(b) > 5 && b[4] == 2 && b[5] == 0 }

// SigExt is the manifest this bridge installs: ".sig2" from 0.1.11, ".sig" before that.
func (s Status) SigExt() string {
	if s.Sig2 {
		return ".sig2"
	}
	return ".sig"
}

func (c *Client) Update(ctx context.Context, file string, progress io.Writer) (Status, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return Status{}, err
	}
	if strings.HasSuffix(file, ".bin") {
		s, err := c.Status(ctx)
		if err != nil {
			return s, err
		}
		sig, err := os.ReadFile(file + s.SigExt())
		if s.Sig2 && errors.Is(err, os.ErrNotExist) {
			sig, err = os.ReadFile(file + ".sig") // a development build of the bridge takes it
		}
		if err != nil {
			return Status{}, err
		}
		b = append(sig, b...)
	}
	return c.Install(ctx, b, fwsign.TrustedKeys(), progress)
}
func (c *Client) Install(ctx context.Context, b []byte, keys []fwsign.Key, progress io.Writer) (Status, error) {
	hash, emc, err := inspect(b, keys)
	if err != nil {
		return Status{}, err
	}
	old, err := c.Status(ctx)
	if err != nil {
		return old, err
	}
	if isFormat2(b) && !old.Sig2 {
		return old, fmt.Errorf("bridge firmware %s does not take a .sig2: use the image's .sig", old.Version)
	}
	if old.Pending {
		return old, errors.New("previous image is still on trial")
	}
	if old.Hash == hash {
		fmt.Fprintln(progress, "Already running this image")
		return old, nil
	}
	if emc != "" && !emcCapable(old.Version) {
		return old, fmt.Errorf("bridge firmware %s does not take an EMC test build over Wi-Fi: update it to 0.1.8 or later first", old.Version)
	}
	fmt.Fprintf(progress, "Verified signature. Uploading %d bytes to %s (%s)\n", len(b), old.Version, old.Slot)
	if _, err = c.request(ctx, "POST", "update", bytes.NewReader(b)); err != nil {
		return old, fmt.Errorf("upload failed; check bridge status before retrying: %w", err)
	}
	c.Close()
	if emc != "" {
		// It joins no network, so nothing can confirm it from here.
		fmt.Fprintf(progress, "Installed EMC test build %s. The bridge leaves the Wi-Fi and transmits until you hold PAIR for 3 seconds: that brings back %s with its settings.\n", emc, old.Version)
		return Status{Version: emc, Hash: hash, Pending: true}, nil
	}
	fmt.Fprintln(progress, "Waiting for reboot and image confirmation")
	var last error
	for {
		select {
		case <-ctx.Done():
			return old, fmt.Errorf("image confirmation incomplete (%v): %w", last, ctx.Err())
		case <-time.After(3 * time.Second):
		}
		s, err := c.Status(ctx)
		if err != nil {
			last = err
			continue
		}
		if s.Hash == hash && !s.Pending && s.Slot != old.Slot {
			return s, nil
		}
		last = fmt.Errorf("running %s (%s), pending=%t", s.Version, s.Slot, s.Pending)
	}
}
