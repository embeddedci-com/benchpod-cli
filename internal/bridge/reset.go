package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ErrResetUnsupported means that the bridge's firmware has no reset over the network.
var ErrResetUnsupported = errors.New("this bridge firmware cannot be reset over the network")

// ErrUnsupported means that the bridge's firmware does not know the request.
var ErrUnsupported = errors.New("this bridge firmware does not know this request")

// SetMode makes it a pod's bridge ("pod", on trial until a pod answers) or keeps it "generic".
func (c *Client) SetMode(ctx context.Context, mode string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := c.request(ctx, http.MethodPost, "mode/"+mode, nil)
	var he *httpError
	switch {
	case errors.As(err, &he) && he.code == http.StatusNotFound:
		return ErrUnsupported
	case errors.As(err, &he):
		return fmt.Errorf("the bridge did not change its mode: %w", err)
	case err != nil:
		return fmt.Errorf("no answer, so the mode may or may not have changed: %w", err)
	}
	return nil
}

// ErrNotPaired means that the bridge does not know this computer's certificate.
var ErrNotPaired = errors.New("the bridge does not know this computer")

// httpError is an answer of the bridge other than 200.
type httpError struct {
	code   int
	status string
	body   []byte
}

func (e *httpError) Is(target error) bool {
	return target == ErrNotPaired && e.code == http.StatusForbidden && bytes.Contains(e.body, []byte("Not paired"))
}

func (e *httpError) Error() string { return fmt.Sprintf("bridge %s: %q", e.status, e.body) }

// Reset makes the bridge erase its Wi-Fi, uplink settings and pairings and restart. The local
// credentials stay until ForgetBridge: without an answer the outcome is unknown.
func (c *Client) Reset(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b, err := c.request(ctx, http.MethodPost, "reset", nil)
	var he *httpError
	switch {
	case errors.As(err, &he) && he.code == http.StatusNotFound:
		return ErrResetUnsupported
	case errors.As(err, &he):
		return fmt.Errorf("the bridge did not reset: %w", err)
	case err != nil:
		return fmt.Errorf("no answer to the reset, so the bridge may or may not have been reset: %w", err)
	case string(b) != "reset":
		return errors.New("reset was not confirmed")
	}
	return nil
}

// ForgetBridge removes every local profile of this client's bridge: it can have been paired by
// name and by address.
func (c *Client) ForgetBridge() error {
	var own Profile
	if err := json.Unmarshal(c.profile, &own); err != nil || own.Name == "" {
		return errors.New("invalid bridge profile")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(home, ".config", "benchpod-cli", "bridges", "*.json"))
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var p Profile
		if json.Unmarshal(raw, &p) == nil && p.Name == own.Name {
			errs = append(errs, os.Remove(f))
		}
	}
	return errors.Join(errs...)
}
