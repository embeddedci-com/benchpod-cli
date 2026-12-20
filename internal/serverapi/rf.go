package serverapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RFDevice is a BenchPod RF agent as embeddedci.com lists it.
type RFDevice struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	PublicKey   string     `json:"public_key"`
	Online      bool       `json:"online"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	// Connection is what the SDK and MCP take: "embeddedci:<name>".
	Connection string `json:"connection"`
}

// RegisterRFDevice calls POST /api/rf/devices: registers the board's key in the
// caller's active organization. Registering the same key again returns the same device.
func (c *Client) RegisterRFDevice(ctx context.Context, credential, name, publicKey string) (*RFDevice, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(publicKey) == "" {
		return nil, errors.New("serverapi: board name and public key are required")
	}
	var out RFDevice
	body := map[string]string{"name": strings.TrimSpace(name), "public_key": strings.TrimSpace(publicKey)}
	if err := c.doAuthedJSON(ctx, http.MethodPost, "/api/rf/devices", credential, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListRFDevices calls GET /api/rf/devices: the organization's boards.
func (c *Client) ListRFDevices(ctx context.Context, credential string) ([]RFDevice, error) {
	var out struct {
		Devices []RFDevice `json:"devices"`
	}
	if err := c.doAuthedJSON(ctx, http.MethodGet, "/api/rf/devices", credential, nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

// DeregisterRFDevice calls POST /api/rf/devices/{id}/deregister: the board is
// disconnected and its logins are refused until it is registered again.
func (c *Client) DeregisterRFDevice(ctx context.Context, credential, deviceID string) (*RFDevice, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return nil, errors.New("serverapi: board id is empty")
	}
	var out RFDevice
	if err := c.doAuthedJSON(ctx, http.MethodPost, "/api/rf/devices/"+url.PathEscape(id)+"/deregister",
		credential, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RFRequest drives a registered agent through the organization-scoped proxy.
func (c *Client) RFRequest(ctx context.Context, cred, id, method, path string, body map[string]any) (map[string]any, error) {
	if id == "" || strings.ContainsAny(id, "./?#") || !strings.HasPrefix(path, "/") || strings.Contains(path, "..") {
		return nil, errors.New("invalid RF request")
	}
	var out map[string]any
	var payload any
	if body != nil {
		payload = body
	}
	err := c.doAuthedJSON(ctx, method, "/api/rf/devices/"+url.PathEscape(id)+path, cred, payload, &out)
	return out, err
}
