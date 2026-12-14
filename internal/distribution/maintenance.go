package distribution

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The OS releases this lock on exit, including abrupt termination. Never unlink it:
// a second process may already have opened the same inode.
func (m Manager) lock() (*os.File, error) {
	if !filepath.IsAbs(m.Home) {
		return nil, errors.New("distribution home must be absolute")
	}
	if err := os.MkdirAll(m.Home, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(m.Home, "manager.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock distribution home (another update may be running): %w", err)
	}
	return f, nil
}

// Cleanup considers only directories explicitly retired by this manager. Never
// infer ownership from the release- prefix or delete an active rollback target.
func (m Manager) Cleanup(apply bool) ([]string, error) {
	var result []string
	err := m.change(func(s *state) error {
		if s.Current.Dir == "" {
			return errors.New("no installed distribution")
		}
		for _, dir := range s.Retired {
			if dir == s.Current.Dir || dir == s.Previous.Dir || !name.MatchString(dir) || !strings.HasPrefix(dir, "release-") {
				return errors.New("invalid retired installation")
			}
			path := filepath.Join(m.Home, dir)
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return errors.New("unexpected retired installation type")
			}
			result = append(result, dir)
		}
		if !apply {
			return errUnchanged
		}
		for _, dir := range result {
			if err := os.RemoveAll(filepath.Join(m.Home, dir)); err != nil {
				return err
			}
		}
		s.Retired = nil
		return nil
	})
	return result, err
}

var errUnchanged = errors.New("no state change")
