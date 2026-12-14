package distribution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintenance(t *testing.T) {
	m, b, k := fixture(t)
	lock, e := m.lock()
	must(t, e)
	if f, e := m.lock(); e == nil {
		f.Close()
		t.Fatal("concurrent manager admitted")
	}
	must(t, lock.Close())
	// Legacy lock directories can remain after an interrupted pre-release manager.
	must(t, os.Mkdir(filepath.Join(m.Home, "busy"), 0700))
	bundle, e := m.Candidate()
	must(t, e)
	for _, dir := range []string{"release-current", "release-previous", "release-retired", "release-unmanaged"} {
		must(t, os.Mkdir(filepath.Join(m.Home, dir), 0700))
	}
	must(t, m.change(func(s *state) error {
		s.Current = entry{"release-current", "ai", hash(bundle.raw)}
		s.Previous = entry{"release-previous", "ai", "previous"}
		s.Retired = []string{"release-retired"}
		s.High["stable"] = 5
		return nil
	}))
	dirs, e := m.Cleanup(false)
	must(t, e)
	if len(dirs) != 1 || dirs[0] != "release-retired" {
		t.Fatal(dirs)
	}
	_, e = os.Stat(filepath.Join(m.Home, dirs[0]))
	must(t, e)
	_, e = m.Cleanup(true)
	must(t, e)
	if _, e = os.Stat(filepath.Join(m.Home, dirs[0])); !os.IsNotExist(e) {
		t.Fatal("retired directory remains")
	}
	for _, dir := range []string{"release-current", "release-previous", "release-unmanaged"} {
		_, e = os.Stat(filepath.Join(m.Home, dir))
		must(t, e)
	}
	for _, bad := range []string{"release-current", "release-previous", "release-../x", "../escape", "busy"} {
		must(t, m.change(func(s *state) error { s.Retired = []string{bad}; return nil }))
		if _, e = m.Cleanup(true); e == nil {
			t.Fatal(bad)
		}
	}
	m.Repair = true
	_, e = m.Candidate()
	must(t, e)
	b.Sequence++
	sign(t, m, b, k)
	if _, e = m.Candidate(); e == nil || !strings.Contains(e.Error(), "exact installed") {
		t.Fatal("changed repair accepted", e)
	}
}
