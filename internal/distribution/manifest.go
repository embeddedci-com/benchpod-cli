// Package distribution installs signed, platform-specific tool sets without touching a pod.
package distribution

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

type File struct {
	Name, Kind, SHA256 string
	Size               int64
}
type Manifest struct {
	Schema                                      int
	Release, Channel, Platform, Python, Expires string
	Sequence                                    int64
	Versions, Commits                           map[string]string
	ClientAPI, Loader, Gateware                 int
	Qualified                                   bool
	Evidence                                    string
	Files                                       []File
}
type Bundle struct {
	Manifest
	raw, sig []byte
	source   string
	pinned   bool // fetched with an explicit release
}

var (
	id     = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$")
	name   = regexp.MustCompile("^[A-Za-z0-9][a-zA-Z0-9._+-]{0,199}$")
	digest = regexp.MustCompile("^[0-9a-f]{64}$")
	commit = regexp.MustCompile("^[0-9a-f]{40}$")
)

func Platform() string     { return runtime.GOOS + "-" + runtime.GOARCH }
func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func PublicKey(path string) (ed25519.PublicKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("expected a trusted Ed25519 public key in PEM format")
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("expected Ed25519 key")
	}
	return pub, nil
}

func openFile(root, file string) (io.ReadCloser, error) {
	if strings.Contains(root, "://") {
		u, err := url.Parse(root)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("use a local directory or an HTTPS feed without credentials, query or fragment")
		}
		c := http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("unsafe feed redirect")
			}
			return nil
		}}
		resp, err := c.Get(u.JoinPath(file).String())
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("fetch %s: %s", file, resp.Status)
		}
		return resp.Body, nil
	}
	return os.Open(filepath.Join(root, file))
}
func read(root, file string, max int64) ([]byte, error) {
	r, e := openFile(root, file)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	b, e := io.ReadAll(io.LimitReader(r, max+1))
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s too large", file)
	}
	return b, e
}
func Fetch(root, channel, release string, key ed25519.PublicKey) (*Bundle, error) {
	if root == "" {
		return nil, errors.New("supply --from or BENCHPOD_DIST_SOURCE (directory or HTTPS feed)")
	}
	if channel != "stable" && channel != "preview" && channel != "dev" {
		return nil, errors.New("unknown channel")
	}
	if release != "" && !id.MatchString(release) {
		return nil, errors.New("use a numeric X.Y.Z release")
	}
	folder := channel
	if release != "" {
		folder += "/" + release
	}
	folder += "/" + Platform()
	if strings.Contains(root, "://") {
		root = strings.TrimRight(root, "/") + "/" + folder
	} else {
		root = filepath.Join(root, folder)
	}
	b, err := load(root, key)
	if err != nil {
		return nil, err
	}
	if b.Channel != channel || (release != "" && b.Release != release) {
		return nil, errors.New("signed feed does not match request")
	}
	b.pinned = release != ""
	expiry, _ := time.Parse(time.RFC3339, b.Expires)
	if !expiry.After(time.Now()) {
		return nil, errors.New("distribution metadata expired")
	}
	return b, nil
}

func load(root string, key ed25519.PublicKey) (*Bundle, error) {
	raw, err := read(root, "manifest.json", 2<<20)
	if err != nil {
		return nil, err
	}
	sig, err := read(root, "manifest.sig", 64)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, raw, sig) {
		return nil, errors.New("invalid distribution signature")
	}
	b := &Bundle{raw: raw, sig: sig, source: root}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(&b.Manifest); err != nil {
		return nil, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("trailing manifest data")
	}
	if err = b.validate(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Bundle) validate() error {
	_, err := time.Parse(time.RFC3339, b.Expires)
	if err != nil || b.Schema != 1 || b.Platform != Platform() || !id.MatchString(b.Release) || b.Sequence < 1 || !regexp.MustCompile("^3[.][0-9]+$").MatchString(b.Python) || b.ClientAPI < 1 || b.Loader < 1 || b.Gateware < 1 {
		return errors.New("unsupported platform or malformed distribution")
	}
	if b.Channel != "stable" && b.Channel != "preview" && b.Channel != "dev" {
		return errors.New("invalid channel")
	}
	if b.Channel == "stable" && (!b.Qualified || !digest.MatchString(b.Evidence)) {
		return errors.New("stable requires qualification evidence")
	}
	for _, k := range []string{"cli", "sdk", "mcp", "openhtf", "plugin", "desktop", "fw"} {
		if !id.MatchString(b.Versions[k]) || !commit.MatchString(b.Commits[k]) {
			return fmt.Errorf("missing version or commit for %s", k)
		}
	}
	seen := map[string]bool{}
	kinds := map[string]int{}
	var total int64
	for _, f := range b.Files {
		n := strings.ToLower(f.Name)
		if !name.MatchString(f.Name) || seen[n] || !digest.MatchString(f.SHA256) || f.Size < 1 || f.Size > 2<<30 {
			return fmt.Errorf("invalid artifact %q", f.Name)
		}
		seen[n] = true
		total += f.Size
		switch f.Kind {
		case "cli":
			if f.Name != Exe("benchpod") {
				return errors.New("wrong CLI filename")
			}
		case "plugin":
			if f.Name != "benchpod.mcpb" {
				return errors.New("wrong plugin filename")
			}
		case "sdk", "mcp", "openhtf", "dependency":
			if !strings.HasSuffix(n, ".whl") {
				return errors.New("wheel expected")
			}
			if f.Kind != "dependency" {
				pkg := map[string]string{"sdk": "embeddedci", "mcp": "embeddedci_mcp", "openhtf": "embeddedci_openhtf"}[f.Kind]
				if !strings.HasPrefix(n, pkg+"-"+b.Versions[f.Kind]+"-") {
					return fmt.Errorf("unexpected %s version", f.Name)
				}
			}
		case "desktop", "firmware", "hosted":
		default:
			return fmt.Errorf("unexpected artifact kind %q", f.Kind)
		}
		kinds[f.Kind]++
	}
	for _, k := range []string{"cli", "sdk", "mcp", "plugin", "openhtf", "desktop", "hosted"} {
		if kinds[k] != 1 {
			return fmt.Errorf("need exactly one %s artifact", k)
		}
	}
	if kinds["firmware"] == 0 || total > 8<<30 {
		return errors.New("missing firmware or oversized bundle")
	}
	return nil
}

func Exe(s string) string {
	if runtime.GOOS == "windows" {
		return s + ".exe"
	}
	return s
}
func (b *Bundle) copyFile(f File, dst string) error {
	r, err := openFile(b.source, "files/"+f.Name)
	if err != nil {
		return err
	}
	defer r.Close()
	var out io.Writer = io.Discard
	var file *os.File
	if dst != "" {
		mode := os.FileMode(0600)
		if f.Kind == "cli" {
			mode = 0700
		}
		file, err = os.OpenFile(filepath.Join(dst, f.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		out = file
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(r, f.Size+1))
	if file != nil {
		if e := file.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		return err
	}
	if n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("size or SHA-256 mismatch for %s", f.Name)
	}
	return nil
}
func (b *Bundle) stage(dst string) error {
	files := ""
	if dst != "" {
		files = filepath.Join(dst, "files")
		if err := os.Mkdir(files, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, "manifest.json"), b.raw, 0600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, "manifest.sig"), b.sig, 0600); err != nil {
			return err
		}
	}
	for _, f := range b.Files {
		if err := b.copyFile(f, files); err != nil {
			return err
		}
	}
	return nil
}
func (b *Bundle) Verify() error { return b.stage("") }
func (b *Bundle) Mirror(dest string) error {
	if dest == "" {
		return errors.New("supply --dest for the new offline feed")
	}
	if _, e := os.Lstat(dest); !os.IsNotExist(e) {
		return errors.New("destination must not exist")
	}
	dir, e := os.MkdirTemp(filepath.Dir(dest), ".bundle-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	// Always keep the release layout (<channel>/<release>/<platform>) so
	// --release X works against the mirror. The "latest" layout is only
	// written when the bundle was fetched as the channel head; a pinned older
	// release must not become the mirror's latest.
	targets := []string{filepath.Join(dir, b.Channel, b.Release, Platform())}
	if !b.pinned {
		targets = append(targets, filepath.Join(dir, b.Channel, Platform()))
	}
	for _, target := range targets {
		if e = os.MkdirAll(target, 0700); e != nil {
			return e
		}
		if e = b.stage(target); e != nil {
			return e
		}
	}
	return os.Rename(dir, dest)
}
