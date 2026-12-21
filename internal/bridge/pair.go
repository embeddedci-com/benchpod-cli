package bridge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"strings"
	"time"
)

// First contact on a trusted LAN learns the device certificate. This connection
// sends neither client credentials nor commands. All subsequent requests use the pin.
func enroll(ctx context.Context, ip, name string) (*Client, error) {
	d := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
	if err != nil {
		return nil, err
	}
	peer := conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
	conn.Close()
	if len(peer.DNSNames) != 1 {
		return nil, errors.New("missing bridge identity")
	}
	dns := peer.DNSNames[0]
	host, ok := strings.CutSuffix(dns, ".local")
	if !ok || !Host.MatchString(host) || (name != ip && name != host) {
		return nil, errors.New("unexpected bridge identity")
	}
	roots := x509.NewCertPool()
	roots.AddCert(peer)
	if _, err = peer.Verify(x509.VerifyOptions{Roots: roots, DNSName: dns}); err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	t := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "BenchPod CLI"}, NotBefore: time.Unix(0, 0), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &t, &t, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	secret, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	encode := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	raw, err := json.Marshal(Profile{Name: dns, Server: encode("CERTIFICATE", peer.Raw), Client: encode("CERTIFICATE", der), Key: encode("EC PRIVATE KEY", secret)})
	if err != nil {
		return nil, err
	}
	return client(ip, raw)
}

func Pair(ctx context.Context, ip, name string, progress io.Writer) (Status, error) {
	c, err := New(ip, name)
	if errors.Is(err, os.ErrNotExist) {
		c, err = enroll(ctx, ip, name)
	}
	if err != nil {
		return Status{}, err
	}
	defer c.Close()
	st, err := c.pair(ctx, name, progress)
	if err != nil && isPinMismatch(err) {
		return Status{}, fmt.Errorf("%w\nThe stored credentials for %s no longer match this bridge (factory reset?). "+
			"Run benchpod wifi-bridge unpair --local-only %s, then pair again", err, name, name)
	}
	return st, err
}

// isPinMismatch reports TLS failures that a stale local profile causes: the
// bridge's certificate differs from the pinned one, or it rejects our client
// certificate.
func isPinMismatch(err error) bool {
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var alert tls.AlertError
	return errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &alert) || strings.Contains(err.Error(), "tls:")
}

func (c *Client) pair(ctx context.Context, name string, progress io.Writer) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for first := true; ; first = false {
		b, err := c.request(ctx, "POST", "pair", nil)
		if err != nil {
			return Status{}, err
		}
		switch string(b) {
		case "paired":
			if err = c.save(name); err != nil {
				return Status{}, err
			}
			return c.Status(ctx)
		case "press":
			if first {
				fmt.Fprintln(progress, "Briefly press PAIR on the bridge within 60 seconds.")
			}
		default:
			return Status{}, errors.New("unexpected pairing response")
		}
		select {
		case <-ctx.Done():
			return Status{}, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (c *Client) Unpair(ctx context.Context, name string) error {
	path, err := profilePath(name)
	if err != nil {
		return err
	}
	b, err := c.request(ctx, "POST", "unpair", nil)
	if err != nil {
		return err
	}
	if string(b) != "unpaired" {
		return errors.New("unpair was not confirmed")
	}
	return os.Remove(path)
}

// Forget removes the local profile without contacting the bridge, for a bridge
// that was factory reset or is gone and can no longer confirm an unpair.
func Forget(name string) error {
	path, err := profilePath(name)
	if err != nil {
		return err
	}
	if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no local profile for %s", name)
	}
	return err
}
