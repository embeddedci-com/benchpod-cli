package distribution

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Manager struct {
	Home, Key, Source, Channel, Release, Python string
	Repair                                      bool
}
type entry struct{ Dir, Profile, Hash string }
type state struct {
	Key               ed25519.PublicKey
	Current, Previous entry
	High              map[string]int64
	Releases          map[string]string
	Retired           []string
}
type Installation struct {
	*Bundle
	Dir, Profile string
}

func (m Manager) state() (state, error) {
	var s state
	data, e := os.ReadFile(filepath.Join(m.Home, "state.json"))
	if e == nil {
		if e = json.Unmarshal(data, &s); e != nil {
			return s, e
		}
		if len(s.Key) != 32 || s.Current.Dir == "" || s.High == nil || s.Releases == nil {
			return s, errors.New("invalid distribution state")
		}
	} else if !os.IsNotExist(e) {
		return s, e
	}
	if s.Key == nil {
		s.High = map[string]int64{}
		s.Releases = map[string]string{}
	}
	if m.Key != "" {
		k, err := PublicKey(m.Key)
		if err != nil {
			return s, err
		}
		if s.Key != nil && !bytes.Equal(s.Key, k) {
			return s, errors.New("key differs from the trusted installation key")
		}
		s.Key = k
	}
	return s, nil
}
func (m Manager) refresh(s state) (*Bundle, error) {
	if len(s.Key) == 0 {
		return nil, errors.New("first use requires --key with an independently trusted public key")
	}
	channel := m.Channel
	if channel == "" {
		channel = "stable"
	}
	b, err := Fetch(m.Source, channel, m.Release, s.Key)
	if err != nil {
		return nil, err
	}
	old := s.Releases[b.Channel+"/"+b.Release]
	if old != "" && old != hash(b.raw) {
		return nil, errors.New("a known release ID changed")
	}
	if m.Repair {
		if hash(b.raw) != s.Current.Hash {
			return nil, errors.New("repair requires the exact installed manifest. Supply --release and --channel or use the original offline mirror")
		}
		return b, nil
	}
	if b.Sequence < s.High[channel] || (b.Sequence == s.High[channel] && old == "") {
		return nil, errors.New("stale or conflicting channel sequence; use rollback for a local restore")
	}
	return b, nil
}
func (m Manager) Candidate() (*Bundle, error) {
	s, e := m.state()
	if e != nil {
		return nil, e
	}
	return m.refresh(s)
}
func (m Manager) installed(s state, x entry) (*Installation, error) {
	if x.Dir == "" {
		return nil, errors.New("no installed distribution for this operation")
	}
	if !name.MatchString(x.Dir) {
		return nil, errors.New("invalid installation path")
	}
	dir := filepath.Join(m.Home, x.Dir)
	b, e := load(dir, s.Key)
	if e != nil {
		return nil, e
	}
	if hash(b.raw) != x.Hash {
		return nil, errors.New("installed manifest changed")
	}
	return &Installation{b, dir, x.Profile}, nil
}
func (m Manager) Current() (*Installation, error) {
	s, e := m.state()
	if e != nil {
		return nil, e
	}
	return m.installed(s, s.Current)
}
func (m Manager) change(fn func(*state) error) error {
	lock, e := m.lock()
	if e != nil {
		return e
	}
	defer lock.Close()

	s, e := m.state()
	if e != nil {
		return e
	}
	if e = fn(&s); e == errUnchanged {
		return nil
	} else if e != nil {
		return e
	}
	f, e := os.CreateTemp(m.Home, ".state-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(s)
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), filepath.Join(m.Home, "state.json"))
}
func (m Manager) Rollback() error {
	return m.change(func(s *state) error {
		previous, e := m.installed(*s, s.Previous)
		if e != nil {
			return e
		}
		if e = previous.Check(); e != nil {
			return e
		}
		s.Current, s.Previous = s.Previous, s.Current
		return nil
	})
}
func (m Manager) Install(profile string) error {
	return m.change(func(s *state) error {
		if m.Repair && (s.Current.Dir == "" || profile != "") {
			return errors.New("repair requires an existing installation and keeps its profile")
		}
		if profile == "" {
			profile = s.Current.Profile
		}
		if profile != "all" && profile != "ai" && profile != "developer" {
			return errors.New("choose --developer, --ai or --all for the first setup")
		}
		if m.Channel == "" && s.Current.Dir != "" {
			i, e := m.installed(*s, s.Current)
			if e != nil {
				return e
			}
			m.Channel = i.Channel
		}
		b, e := m.refresh(*s)
		if e != nil {
			return e
		}
		if !m.Repair && s.Current.Hash == hash(b.raw) && profile == s.Current.Profile {
			i, err := m.installed(*s, s.Current)
			if err != nil {
				return err
			}
			return i.Check()
		}
		// Venv launchers embed absolute paths. Build at the final unique location,
		// then atomically switch the state pointer only after every check passes.
		dir, e := os.MkdirTemp(m.Home, "release-"+b.Release+"-")
		if e != nil {
			return e
		}
		done := false
		defer func() {
			if !done {
				os.RemoveAll(dir)
			}
		}()
		if e = b.stage(dir); e != nil {
			return e
		}
		i := Installation{b, dir, profile}
		if e = i.prepare(m.Python); e != nil {
			return e
		}
		retired := s.Previous
		if m.Repair {
			retired = s.Current
		} else {
			s.Previous = s.Current
		}
		if retired.Dir != "" {
			s.Retired = append(s.Retired, retired.Dir)
		}
		s.Current = entry{filepath.Base(dir), profile, hash(b.raw)}
		s.High[b.Channel] = max(s.High[b.Channel], b.Sequence)
		s.Releases[b.Channel+"/"+b.Release] = hash(b.raw)
		done = true
		return nil
	})
}

func (i *Installation) Path(tool string) (string, error) {
	bin := "bin"
	if runtime.GOOS == "windows" {
		bin = "Scripts"
	}
	switch tool {
	case "cli":
		return filepath.Join(i.Dir, "files", Exe("benchpod")), nil
	case "plugin":
		return filepath.Join(i.Dir, "files", "benchpod.mcpb"), nil
	case "mcp":
		if i.Profile == "developer" {
			return "", errors.New("MCP needs the ai or all profile")
		}
		tool = "embeddedci-mcp"
	case "python":
	default:
		return "", errors.New("choose cli, python, mcp or plugin")
	}
	return filepath.Join(i.Dir, "env", bin, Exe(tool)), nil
}

func run(tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, tool, args...)
	c.Env = append(os.Environ(), "PIP_CONFIG_FILE="+os.DevNull, "PYTHONNOUSERSITE=1")
	if out, e := c.CombinedOutput(); e != nil {
		return fmt.Errorf("%s: %w: %s", filepath.Base(tool), e, out)
	}
	return nil
}
func (i *Installation) prepare(python string) error {
	if python == "" {
		python = "python3"
		if runtime.GOOS == "windows" {
			python = "python"
		}
	}
	if err := run(python, "-I", "-c", "import sys;sys.exit('%d.%d'%sys.version_info[:2]!=sys.argv[1])", i.Python); err != nil {
		return fmt.Errorf("need Python %s: %w", i.Python, err)
	}
	if err := run(python, "-I", "-m", "venv", filepath.Join(i.Dir, "env")); err != nil {
		return err
	}
	py, _ := i.Path("python")
	args := []string{"-I", "-m", "pip", "--isolated", "--disable-pip-version-check", "install", "--no-index", "--no-deps", "--no-cache-dir", "--only-binary=:all:"}
	for _, f := range i.Files {
		if f.Kind == "dependency" || f.Kind == "sdk" || f.Kind == "mcp" && i.Profile != "developer" || f.Kind == "openhtf" && i.Profile != "ai" {
			args = append(args, filepath.Join(i.Dir, "files", f.Name))
		}
	}
	if err := run(py, args...); err != nil {
		return err
	}
	return i.environment()
}
func (i *Installation) environment() error {
	py, _ := i.Path("python")
	if err := run(py, "-I", "-m", "pip", "--isolated", "--disable-pip-version-check", "check"); err != nil {
		return err
	}
	want := []string{"embeddedci=" + i.Versions["sdk"]}
	if i.Profile != "developer" {
		mcp, _ := i.Path("mcp")
		if _, e := os.Stat(mcp); e != nil {
			return e
		}
		want = append(want, "embeddedci-mcp="+i.Versions["mcp"])
	}
	if i.Profile != "ai" {
		want = append(want, "embeddedci-openhtf="+i.Versions["openhtf"])
	}
	args := []string{"-I", "-c", "import sys, importlib.metadata as m;sys.exit(any(m.version(n)!=v for n,v in (x.split('=') for x in sys.argv[1:])))"}
	if err := run(py, append(args, want...)...); err != nil {
		return fmt.Errorf("installed versions disagree with manifest: %w", err)
	}
	cli, _ := i.Path("cli")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, e := exec.CommandContext(ctx, cli, "--version").Output()
	words := strings.Fields(string(out))
	if e != nil || len(words) == 0 || strings.TrimPrefix(words[len(words)-1], "v") != i.Versions["cli"] {
		return errors.New("managed CLI version does not match manifest")
	}
	return nil
}
func (i *Installation) Check() error {
	if err := i.Verify(); err != nil {
		return err
	}
	return i.environment()
}
