package tcpclient

// The LAN API over TLS (firmware 3.9.3+, docs/design/lan-tls.md in benchpod-firmware).
//
// The pod serves the same API on TCP 8443 with TLS 1.2 and its own certificate (self-signed on
// first boot, or one the user installed). How a Client connects:
//
//   - port 8443: TLS only.
//   - port 8080 (the default): TLS on 8443 first; when 8443 refuses the connection (firmware
//     without LAN TLS) and the client has no pin for that pod, plaintext 8080 as before. With a
//     pin, a pod that stops answering TLS is an error, never a silent downgrade.
//   - any other port, and the pod's USB network adapter (10.237.0.0/16, a physical link): as
//     given, plaintext.
//
// Trust: the SHA-256 of the pod's certificate (DER) is pinned on first use per address in
// known_pods.json next to the CLI's config (shared with the embeddedci SDK). A different
// certificate later is a PinMismatchError. With TLSCAFile set, the certificate is verified against
// those roots and the host name instead, and nothing is pinned.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// TLSMode picks how a Client connects.
type TLSMode int

const (
	TLSDefault TLSMode = iota // DefaultTLSMode
	TLSAuto                   // TLS when the pod has it (see the package comment)
	TLSOn                     // TLS only
	TLSOff                    // plaintext only
)

// ParseTLSMode reads "auto", "on" or "off".
func ParseTLSMode(s string) (TLSMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return TLSAuto, nil
	case "on", "true", "yes":
		return TLSOn, nil
	case "off", "false", "no":
		return TLSOff, nil
	}
	return TLSDefault, fmt.Errorf("tls: %q is not auto, on or off", s)
}

const (
	PlainPort = "8080"
	TLSPort   = "8443"
	// tlsHandshakeTimeout bounds the handshake: the pod does ECDHE + ECDSA in software.
	tlsHandshakeTimeout = 10 * time.Second
)

// Process-wide settings, set once by the CLI from its flags and environment.
var (
	DefaultTLSMode = TLSAuto
	TLSCAFile      string // PEM roots; when set, verify chain and host name instead of pinning
	PinStorePath   string // "" = DefaultPinStorePath()
)

// usbLink: the pod's USB network adapter subnet (firmware usb_dhcpd.c).
var usbLink = &net.IPNet{IP: net.IPv4(10, 237, 0, 0), Mask: net.CIDRMask(16, 32)}

// IsUSBLinkAddr reports whether host is on the pod's USB network adapter.
func IsUSBLinkAddr(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && usbLink.Contains(ip)
}

// TLSAddr is the address a TLS connection to addr's pod goes to: host:8443 for the default
// port (or none), else addr as given. It is also the key of the pod's pin.
func TLSAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return net.JoinHostPort(addr, TLSPort)
	}
	if port == PlainPort {
		return net.JoinHostPort(host, TLSPort)
	}
	return addr
}

// noTLS remembers pods that refused 8443 in this process, so each command does not probe again.
var noTLS sync.Map // addr -> true

// dialPlan is how dial reaches addr.
type dialPlan struct {
	tlsAddr   string // "" = no TLS attempt
	plainAddr string // "" = no plaintext
	fallback  bool   // plaintext only when TLS is refused and nothing is pinned
}

func planDial(addr string, mode TLSMode) dialPlan {
	if mode == TLSDefault {
		mode = DefaultTLSMode
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return dialPlan{plainAddr: addr}
	}
	switch {
	case mode == TLSOff:
		return dialPlan{plainAddr: addr}
	case port == TLSPort:
		return dialPlan{tlsAddr: addr}
	case mode == TLSOn && port == PlainPort:
		return dialPlan{tlsAddr: net.JoinHostPort(host, TLSPort)}
	case mode == TLSOn:
		return dialPlan{tlsAddr: addr}
	case port != PlainPort || IsUSBLinkAddr(host):
		return dialPlan{plainAddr: addr}
	}
	return dialPlan{tlsAddr: net.JoinHostPort(host, TLSPort), plainAddr: addr, fallback: true}
}

// dial connects to c.Addr as the TLS mode says, within budget. The returned connection is a
// *chunkedConn (a *tls.Conn that writes in pieces of at most 4 KB) or a *net.TCPConn; c.lastTLS records which.
func (c *Client) dial(ctx context.Context, budget time.Duration) (net.Conn, error) {
	var err error
	for attempt := 0; ; attempt++ {
		var conn net.Conn
		conn, err = c.dialOnce(ctx, budget)
		var refused *TLSRefusedError
		if err == nil || !errors.As(err, &refused) || attempt >= len(tlsRefusedWaits) {
			return conn, err
		}
		// The pod reset the handshake: it is full or low on memory, and a slot may free up.
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(jitter(tlsRefusedWaits[attempt])):
		}
	}
}

// tlsRefusedWaits are the waits before the retries of a handshake the pod reset (200, 400, 800 ms,
// each spread by +/-25%).
var tlsRefusedWaits = []time.Duration{200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond}

func jitter(d time.Duration) time.Duration {
	return d*3/4 + time.Duration(rand.Int63n(int64(d/2)+1))
}

// TLSRefusedError: the pod reset the TLS handshake. The pod does this when it already serves its
// TLS clients (3) or is low on memory (firmware net_server.c).
type TLSRefusedError struct {
	Addr string
	Err  error
}

func (e *TLSRefusedError) Error() string {
	return fmt.Sprintf("the pod refused the TLS connection: it already has 3 TLS clients, or is low on memory (%s: %v)", e.Addr, e.Err)
}
func (e *TLSRefusedError) Unwrap() error { return e.Err }

func (c *Client) dialOnce(ctx context.Context, budget time.Duration) (net.Conn, error) {
	p := planDial(strings.TrimSpace(c.Addr), c.TLS)
	if p.fallback {
		if _, known := noTLS.Load(p.plainAddr); known && !pinned(p.tlsAddr) {
			p.tlsAddr = ""
		}
	}
	if p.tlsAddr == "" {
		c.lastTLS, c.lastAddr = false, p.plainAddr
		return dialWithRetry(ctx, "tcp", p.plainAddr, budget, dialAttemptTimeout, dialRetryBackoff)
	}
	if p.fallback && !pinned(p.tlsAddr) {
		// One quick probe: a pod without LAN TLS answers 8443 with a reset.
		raw, err := dialWithRetry(ctx, "tcp", p.tlsAddr, dialAttemptTimeout, dialAttemptTimeout, dialRetryBackoff)
		if err != nil {
			if errors.Is(err, syscall.ECONNREFUSED) {
				noTLS.Store(p.plainAddr, true)
			}
			c.lastTLS, c.lastAddr = false, p.plainAddr
			return dialWithRetry(ctx, "tcp", p.plainAddr, budget, dialAttemptTimeout, dialRetryBackoff)
		}
		return c.handshake(ctx, raw, p.tlsAddr)
	}
	raw, err := dialWithRetry(ctx, "tcp", p.tlsAddr, budget, dialAttemptTimeout, dialRetryBackoff)
	if err != nil {
		return nil, err
	}
	return c.handshake(ctx, raw, p.tlsAddr)
}

func (c *Client) handshake(ctx context.Context, raw net.Conn, addr string) (net.Conn, error) {
	if tc, ok := raw.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	cfg, err := tlsConfig(addr, true)
	if err != nil {
		raw.Close()
		return nil, err
	}
	conn := tls.Client(raw, cfg)
	hctx, cancel := context.WithTimeout(ctx, tlsHandshakeTimeout)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		raw.Close()
		var pm *PinMismatchError
		if errors.As(err, &pm) {
			return nil, pm
		}
		var dg *TLSDowngradeError
		if errors.As(err, &dg) {
			return nil, dg
		}
		if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, &TLSRefusedError{Addr: addr, Err: err}
		}
		return nil, &dialError{addr: addr, err: fmt.Errorf("TLS handshake: %w", err)}
	}
	c.lastTLS, c.lastAddr = true, addr
	return newChunkedConn(conn), nil
}

// LastDialTLS reports whether the Client's most recent connection used TLS.
func (c *Client) LastDialTLS() bool { return c.lastTLS }

// LastDialAddr is where the Client's most recent connection went: host:8443 over TLS, else the
// plaintext host:port; "" before the first connection.
func (c *Client) LastDialAddr() string { return c.lastAddr }

// ShownAddr is how messages name the pod at addr before anything is sent to it: the host alone
// for the default port on the LAN (the client picks TLS on 8443, or plaintext 8080 on a pod
// without TLS), else addr as given.
func ShownAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != PlainPort || IsUSBLinkAddr(host) || DefaultTLSMode == TLSOff {
		return addr
	}
	return host
}

// Shown is how messages name the pod: the address the last connection went to (host:8443 over
// TLS), else ShownAddr of c.Addr.
func (c *Client) Shown() string {
	if c.lastAddr != "" {
		return c.lastAddr
	}
	return ShownAddr(c.Addr)
}

// tlsConfig is the client configuration for addr (host:8443). pin: check (and on first use
// record) the pin; false accepts any certificate (PeerCertificate, for showing and trusting).
func tlsConfig(addr string, pin bool) (*tls.Config, error) {
	host, _, _ := net.SplitHostPort(addr)
	// Resume sessions (the pod issues TLS 1.2 tickets): a full handshake costs the pod ~460 ms of
	// ECDHE + ECDSA, a resumed one ~20 ms, and every command opens a connection. A resumed
	// session proves the same server as the full handshake whose certificate was pinned;
	// VerifyConnection still runs on it with that certificate.
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ClientSessionCache: sessionCache,
		// LAN pairing (clientid.go): firmware 4.0.1+ asks for a client certificate and lets in
		// only paired keys beyond status; older firmware never asks.
		GetClientCertificate: clientCertificate}
	if net.ParseIP(host) == nil {
		cfg.ServerName = host
	}
	if TLSCAFile != "" && pin {
		pemData, err := os.ReadFile(TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("TLS CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("TLS CA file %s: no PEM certificates", TLSCAFile)
		}
		cfg.RootCAs = pool
		cfg.ServerName = host // an IP is checked against the certificate's IP SANs
		return cfg, nil
	}
	cfg.InsecureSkipVerify = true // the pin below is the check
	if pin {
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("the pod sent no certificate")
			}
			return checkPin(addr, cs.PeerCertificates[0], cs.Version)
		}
	}
	return cfg, nil
}

// Fingerprint is the lowercase hex SHA-256 of a certificate's DER, the value the pod reports
// as lan_tls sha256.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// PeerCertificate connects to addr's TLS port and returns the pod's certificate without
// checking or recording a pin.
func PeerCertificate(ctx context.Context, addr string) (*x509.Certificate, error) {
	taddr := TLSAddr(addr)
	raw, err := dialWithRetry(ctx, "tcp", taddr, DefaultDialTimeout, dialAttemptTimeout, dialRetryBackoff)
	if err != nil {
		return nil, err
	}
	defer raw.Close()
	cfg, _ := tlsConfig(taddr, false)
	conn := tls.Client(raw, cfg)
	hctx, cancel := context.WithTimeout(ctx, tlsHandshakeTimeout)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		return nil, &dialError{addr: taddr, err: fmt.Errorf("TLS handshake: %w", err)}
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, errors.New("the pod sent no certificate")
	}
	return certs[0], nil
}

// ── pins ────────────────────────────────────────────────────────────────────

// PinMismatchError: the pod presented a certificate other than the pinned one.
type PinMismatchError struct {
	Addr   string // host:8443
	Pinned string
	Got    string
}

func (e *PinMismatchError) Error() string {
	host, _, _ := net.SplitHostPort(e.Addr)
	return fmt.Sprintf("the pod at %s presented TLS certificate sha256 %s, but %s is pinned for it. "+
		"If its certificate was replaced or regenerated, trust the new one with "+
		"`benchpod lan-tls trust --connection %s`; otherwise something may be intercepting the connection",
		e.Addr, short(e.Got), short(e.Pinned), host)
}

func short(fp string) string {
	if len(fp) > 16 {
		return fp[:16] + "..."
	}
	return fp
}

// Pin is one known pod.
//
// Next is a second certificate the pod may present (sha256_next): a rotation in advance. When the
// pod presents it, it becomes SHA256. TLS is the highest TLS version seen from the pod ("1.3"):
// once set, a handshake with a lower version fails (TLSDowngradeError). The SDK writes the same
// fields in the same file, so fields this CLI does not know are kept as they are.
type Pin struct {
	SHA256  string `json:"sha256"`
	Next    string `json:"sha256_next,omitempty"`
	TLS     string `json:"tls,omitempty"`
	Subject string `json:"subject,omitempty"`
	Added   string `json:"added,omitempty"`

	extra map[string]json.RawMessage
}

type pinFields Pin // without the methods below

var pinKnown = []string{"sha256", "sha256_next", "tls", "subject", "added"}

func (p *Pin) UnmarshalJSON(b []byte) error {
	var f pinFields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for _, k := range pinKnown {
		delete(raw, k)
	}
	*p = Pin(f)
	if len(raw) > 0 {
		p.extra = raw
	}
	return nil
}

func (p Pin) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(pinFields(p))
	if err != nil || len(p.extra) == 0 {
		return b, err
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for k, v := range p.extra {
		if _, known := m[k]; !known {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// TLSDowngradeError: the pod once negotiated TLS 1.3 and now answers with an older version.
type TLSDowngradeError struct {
	Addr    string
	Version string
}

func (e *TLSDowngradeError) Error() string {
	host, _, _ := net.SplitHostPort(e.Addr)
	return fmt.Sprintf("the pod at %s negotiated TLS %s, but it has used TLS 1.3 before: refusing the downgrade. "+
		"If the pod was set back to older firmware on purpose, forget its pin with `benchpod lan-tls forget --connection %s`; "+
		"otherwise something may be intercepting the connection", e.Addr, e.Version, host)
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "1.3"
	case tls.VersionTLS12:
		return "1.2"
	case tls.VersionTLS11:
		return "1.1"
	}
	return fmt.Sprintf("0x%04x", v)
}

type pinFile struct {
	Version int            `json:"version"`
	Pods    map[string]Pin `json:"pods"`
}

var pinMu sync.Mutex

// DefaultPinStorePath: known_pods.json in the CLI's config directory ($XDG_CONFIG_HOME or
// ~/.config, then benchpod-cli/).
func DefaultPinStorePath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "benchpod-cli", "known_pods.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("could not resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "benchpod-cli", "known_pods.json"), nil
}

func pinPath() (string, error) {
	if PinStorePath != "" {
		return PinStorePath, nil
	}
	return DefaultPinStorePath()
}

func loadPins() (*pinFile, string, error) {
	path, err := pinPath()
	if err != nil {
		return nil, "", err
	}
	f := &pinFile{Version: 1, Pods: map[string]Pin{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	if err := json.Unmarshal(data, f); err != nil {
		return nil, path, fmt.Errorf("%s: %w", path, err)
	}
	if f.Pods == nil {
		f.Pods = map[string]Pin{}
	}
	return f, path, nil
}

func savePins(f *pinFile, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".known_pods-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// GetPin returns the pin for addr (any port; the TLS address is the key), if there is one.
func GetPin(addr string) (Pin, bool) {
	pinMu.Lock()
	defer pinMu.Unlock()
	f, _, err := loadPins()
	if err != nil {
		return Pin{}, false
	}
	p, ok := f.Pods[TLSAddr(addr)]
	return p, ok
}

func pinned(tlsAddr string) bool {
	_, ok := GetPin(tlsAddr)
	return ok
}

// SetPin records cert as the trusted certificate for addr's pod.
func SetPin(addr string, cert *x509.Certificate) error {
	return SetPinFingerprint(addr, Fingerprint(cert), cert.Subject.String())
}

// SetPinFingerprint records a fingerprint (lowercase hex) for addr's pod.
func SetPinFingerprint(addr, sha, subject string) error {
	pinMu.Lock()
	defer pinMu.Unlock()
	f, path, err := loadPins()
	if err != nil {
		return err
	}
	old := f.Pods[TLSAddr(addr)]
	// The pod is the same: its highest TLS version and the fields of other writers stay.
	f.Pods[TLSAddr(addr)] = Pin{SHA256: strings.ToLower(sha), Subject: subject, Added: time.Now().UTC().Format(time.RFC3339),
		TLS: old.TLS, extra: old.extra}
	forgetSessions()
	return savePins(f, path)
}

// SetNextPinFingerprint records sha as the second certificate the pod may present (sha256_next),
// keeping the current pin. It is for a rotation in advance: once the pod presents it, it becomes
// the pin. With no pin yet it is an error (use SetPinFingerprint).
func SetNextPinFingerprint(addr, sha string) error {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if len(sha) != 64 {
		return fmt.Errorf("%q is not a SHA-256 (64 hex digits)", sha)
	}
	pinMu.Lock()
	defer pinMu.Unlock()
	f, path, err := loadPins()
	if err != nil {
		return err
	}
	key := TLSAddr(addr)
	p, ok := f.Pods[key]
	if !ok {
		return fmt.Errorf("no pin for %s yet: trust the pod's current certificate first", key)
	}
	if strings.EqualFold(p.SHA256, sha) {
		return nil
	}
	p.Next = sha
	f.Pods[key] = p
	return savePins(f, path)
}

// DeletePin forgets addr's pod. false when there was no pin.
func DeletePin(addr string) (bool, error) {
	pinMu.Lock()
	defer pinMu.Unlock()
	f, path, err := loadPins()
	if err != nil {
		return false, err
	}
	key := TLSAddr(addr)
	if _, ok := f.Pods[key]; !ok {
		return false, nil
	}
	delete(f.Pods, key)
	forgetSessions()
	return true, savePins(f, path)
}

// checkPin: no pin yet records this certificate (trust on first use); a pin must match, or the
// second pin (sha256_next), which then replaces it. A pod that has used TLS 1.3 must not answer
// with an older version.
func checkPin(addr string, cert *x509.Certificate, version uint16) error {
	got := Fingerprint(cert)
	pinMu.Lock()
	defer pinMu.Unlock()
	f, path, err := loadPins()
	if err != nil {
		return fmt.Errorf("read the TLS pins: %w", err)
	}
	key := TLSAddr(addr)
	p, ok := f.Pods[key]
	if !ok {
		p = Pin{SHA256: got, Subject: cert.Subject.String(), Added: time.Now().UTC().Format(time.RFC3339)}
	} else {
		changed := false
		switch {
		case strings.EqualFold(p.SHA256, got):
		case p.Next != "" && strings.EqualFold(p.Next, got):
			p.SHA256, p.Next, p.Subject, changed = got, "", cert.Subject.String(), true
		default:
			return &PinMismatchError{Addr: key, Pinned: p.SHA256, Got: got}
		}
		if version < tls.VersionTLS13 && p.TLS == "1.3" {
			return &TLSDowngradeError{Addr: key, Version: tlsVersionName(version)}
		}
		if version >= tls.VersionTLS13 && p.TLS != "1.3" {
			p.TLS, changed = "1.3", true
		}
		if !changed {
			return nil
		}
		f.Pods[key] = p
		if err := savePins(f, path); err != nil {
			return fmt.Errorf("save the TLS pin: %w", err)
		}
		return nil
	}
	if version >= tls.VersionTLS13 {
		p.TLS = "1.3"
	}
	f.Pods[key] = p
	if err := savePins(f, path); err != nil {
		return fmt.Errorf("save the TLS pin: %w", err)
	}
	return nil
}
