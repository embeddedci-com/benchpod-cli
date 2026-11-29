package tcpclient

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSavedSessionsFileIsPrivateAndShortLived(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not access rights on Windows")
	}
	prev := PinStorePath
	PinStorePath = filepath.Join(t.TempDir(), "known_pods.json")
	defer func() { PinStorePath = prev }()
	path, err := sessionsPath()
	if err != nil {
		t.Fatal(err)
	}
	c := &fileSessionCache{}
	// A written file is 0600.
	c.save(map[string]savedSession{"a": {Ticket: "x", State: "y", Saved: time.Now().UTC().Format(time.RFC3339)}}, path)
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("saved sessions file: %v, mode %v; want 0600", err, st)
	}
	// An old entry is dropped on the next save.
	old := time.Now().Add(-ticketLifetime - time.Minute).UTC().Format(time.RFC3339)
	m := map[string]savedSession{"old": {Ticket: "x", State: "y", Saved: old}}
	c.save(m, path)
	if _, ok := m["old"]; ok {
		t.Fatal("an entry past the ticket lifetime was kept")
	}
	// A file that others can read is removed unread.
	c.save(map[string]savedSession{"b": {Ticket: "x", State: "y", Saved: time.Now().UTC().Format(time.RFC3339)}}, path)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	got, _ := c.load()
	if len(got) != 0 {
		t.Fatalf("loaded a world-readable sessions file: %v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("world-readable sessions file was not removed: %v", err)
	}
}
