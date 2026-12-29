// Package serverapi is a thin HTTP client for embeddedci-server's auth and device endpoints.
//
// The CLI logs a real user in with the RFC-8628 device-authorization flow:
// BeginDeviceLogin starts it (the user approves a code in the browser) and
// PollDeviceLogin waits for the tokens. RefreshTokens rotates the access token
// when it has expired but the refresh token is still valid. RegisterDevice
// records an attached bench pod against the logged-in user. All token-returning
// helpers yield a normalised TokenResponse the caller can save with
// authstore.Tokens directly.
package serverapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// TokenResponse is the parsed body returned by the token-issuing endpoints
// (POST /api/auth/device/token and /api/auth/guest/refresh).
type TokenResponse struct {
	AccessToken      string `json:"access_token"`
	AccessExpiresIn  int    `json:"access_expires_in"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int    `json:"refresh_expires_in"`
	SessionID        string `json:"session_id"`
	UserID           string `json:"user_id"`
	// Email is the signed-in account's address. Servers before it was added omit it.
	Email string `json:"email,omitempty"`
}

// DeviceResponse is the parsed body returned by POST /api/benchpod/devices (and by the
// deregister endpoint, which returns the device it just disabled).
type DeviceResponse struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Address        string            `json:"address,omitempty"`
	OwnerUserID    string            `json:"owner_user_id"`
	OrganizationID string            `json:"organization_id,omitempty"`
	PublicKey      string            `json:"public_key,omitempty"`
	Parameters     map[string]string `json:"parameters"`
	// DisabledAt is set on a deregistered device. Deregistered devices are excluded from
	// ListDevices, so it is only ever populated on a DeregisterDevice response.
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
}

// DeviceCodeResponse is the parsed body returned by POST /api/auth/device/code.
// The CLI uses VerificationURIComplete to print the approval URL and DeviceCode
// to poll /api/auth/device/token for tokens.
type DeviceCodeResponse struct {
	UserCode                string `json:"user_code"`
	DeviceCode              string `json:"device_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// PollOutcome classifies the result of one /api/auth/device/token poll.
type PollOutcome int

const (
	// PollSuccess means tokens were returned (TokenResponse populated).
	PollSuccess PollOutcome = iota
	// PollPending means the user has not yet approved the code (server returned authorization_pending).
	PollPending
	// PollExpired means the code expired or was already consumed.
	PollExpired
)

// Client wraps an HTTP client and the server base URL (e.g. "https://www.embeddedci.com").
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// Org picks the organization authenticated requests act in: an organization id, or the slug
	// or name of one of the user's organizations (looked up once). It goes as X-Organization-Id.
	// Empty means the account's active organization, the server's default.
	Org string
	// LeaseID, when set, goes as X-Benchpod-Lease on every request: the device lease this client
	// holds (benchpod ci), so the server lets its commands through while the lease is held.
	LeaseID string

	orgMu       sync.Mutex
	orgFor      string // the Org value orgResolved was looked up for
	orgResolved string
}

// New returns a Client targeting baseURL with a 30 s default HTTP timeout.
// baseURL may end with or without a trailing slash; trailing slashes are stripped.
func New(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

// RefreshTokens calls POST /api/auth/guest/refresh to rotate the session's tokens. The server
// rejects access tokens here (it requires TokenType=benchpod_refresh); see authstore for the
// expiry check that should fence off calls with a stale refresh token before they hit the wire.
func (c *Client) RefreshTokens(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	rt := strings.TrimSpace(refreshToken)
	if rt == "" {
		return nil, errors.New("refresh token is empty")
	}
	body := struct {
		RefreshToken string `json:"refresh_token"`
	}{RefreshToken: rt}
	return c.postTokens(ctx, "/api/auth/guest/refresh", body)
}

// postTokens is the shared POST + JSON + error-shaping helper for the token endpoints.
func (c *Client) postTokens(ctx context.Context, path string, body any) (*TokenResponse, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, errors.New("serverapi: BaseURL is empty")
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	url := c.BaseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// Try to surface the server's `error` field when present (writeJSONError shape).
		var errBody struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(data, &errBody)
		msg := strings.TrimSpace(errBody.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return nil, fmt.Errorf("%s %s: %d %s", req.Method, path, resp.StatusCode, msg)
	}
	var out TokenResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	if strings.TrimSpace(out.AccessToken) == "" || strings.TrimSpace(out.RefreshToken) == "" {
		return nil, errors.New("server response missing access_token or refresh_token")
	}
	return &out, nil
}

// RegisterDevice calls POST /api/benchpod/devices with the logged-in user's benchpod JWT.
// The device is scoped to the user's default organization. When publicKey is non-empty it is the
// device's Ed25519 public key (base64url, 43 chars) and becomes the device's stable
// identity (the server dedups on it); pass "" for the keyless registration flow.
// Returns the upserted device record.
func (c *Client) RegisterDevice(ctx context.Context, accessToken, name, publicKey string, parameters map[string]string) (*DeviceResponse, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, errors.New("serverapi: BaseURL is empty")
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, errors.New("serverapi: access token is empty")
	}
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("serverapi: device name is empty")
	}
	body := struct {
		Name       string            `json:"name"`
		PublicKey  string            `json:"public_key,omitempty"`
		Parameters map[string]string `json:"parameters,omitempty"`
	}{Name: strings.TrimSpace(name), PublicKey: strings.TrimSpace(publicKey), Parameters: parameters}
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/benchpod/devices", bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", Authorization(accessToken))
	if err := c.setOrgHeader(ctx, req, accessToken); err != nil {
		return nil, err
	}

	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(data, &errBody)
		msg := strings.TrimSpace(errBody.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return nil, fmt.Errorf("POST /api/benchpod/devices: %d %s", resp.StatusCode, msg)
	}
	var out DeviceResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	if strings.TrimSpace(out.ID) == "" {
		return nil, errors.New("server response missing device id")
	}
	return &out, nil
}

// BeginDeviceLogin calls POST /api/auth/device/code to start the CLI login flow.
// The returned UserCode is what the user types/sees in the browser; DeviceCode is the
// opaque secret the CLI uses when polling for tokens.
func (c *Client) BeginDeviceLogin(ctx context.Context) (*DeviceCodeResponse, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, errors.New("serverapi: BaseURL is empty")
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/auth/device/code", bytes.NewReader([]byte("{}")))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("POST /api/auth/device/code: %d %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out DeviceCodeResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	if strings.TrimSpace(out.UserCode) == "" || strings.TrimSpace(out.DeviceCode) == "" {
		return nil, errors.New("server response missing user_code or device_code")
	}
	return &out, nil
}

// PollDeviceLogin calls POST /api/auth/device/token with the given device code. The
// returned outcome is one of PollSuccess (with non-nil TokenResponse), PollPending
// (still waiting on the user to approve), or PollExpired (deadline reached / already
// consumed). Network and parsing errors are returned as err.
func (c *Client) PollDeviceLogin(ctx context.Context, deviceCode string) (*TokenResponse, PollOutcome, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, PollExpired, errors.New("serverapi: BaseURL is empty")
	}
	if strings.TrimSpace(deviceCode) == "" {
		return nil, PollExpired, errors.New("serverapi: device_code is empty")
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	body := struct {
		DeviceCode string `json:"device_code"`
	}{DeviceCode: deviceCode}
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, PollExpired, fmt.Errorf("marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/auth/device/token", bytes.NewReader(buf))
	if err != nil {
		return nil, PollExpired, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, PollExpired, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, PollExpired, fmt.Errorf("read response: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		var out TokenResponse
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, PollExpired, fmt.Errorf("parse response: %w", err)
		}
		if strings.TrimSpace(out.AccessToken) == "" || strings.TrimSpace(out.RefreshToken) == "" {
			return nil, PollExpired, errors.New("server response missing access_token or refresh_token")
		}
		return &out, PollSuccess, nil
	case http.StatusBadRequest:
		// authorization_pending is the only documented 400 body.
		return nil, PollPending, nil
	case http.StatusGone:
		// expired_token (timed out or already consumed).
		return nil, PollExpired, nil
	default:
		return nil, PollExpired, fmt.Errorf("POST /api/auth/device/token: %d %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
}

// ListDevices calls GET /api/benchpod/devices and returns the devices visible to the logged-in
// user (their organization's, or their own for guests). Deregistered devices are not included.
func (c *Client) ListDevices(ctx context.Context, accessToken string) ([]DeviceResponse, error) {
	var out struct {
		Devices []DeviceResponse `json:"devices"`
	}
	if err := c.doAuthedJSON(ctx, http.MethodGet, "/api/benchpod/devices", accessToken, nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

// DeregisterDevice calls POST /api/benchpod/devices/{id}/deregister, which detaches the device
// from the account without deleting it: the server keeps the row (and everything hanging off it)
// but flags it disabled, so the device disappears from the UI and its public key is free for
// another account. Registering the same pod again for the same organization revives the row with
// its data. The call is idempotent.
func (c *Client) DeregisterDevice(ctx context.Context, accessToken, deviceID string) (*DeviceResponse, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return nil, errors.New("serverapi: device id is empty")
	}
	var out DeviceResponse
	if err := c.doAuthedJSON(ctx, http.MethodPost, "/api/benchpod/devices/"+url.PathEscape(id)+"/deregister",
		accessToken, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// APIError is a non-2xx answer from an authenticated endpoint. Message is the server's `error`
// field (the writeJSONError shape), empty when the body carried none; Body is the raw body.
type APIError struct {
	Method  string
	Path    string
	Status  int
	Message string
	Code    string // the server's machine-readable `code` (lease_held, device_offline, ...), when sent
	Body    string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Body
	}
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, msg)
}

// PodPolicy is the answer of the pod policy endpoints (lan-policy, sig-policy). Supported is
// false when the pod's firmware has no such policy (it does not advertise the command).
type PodPolicy struct {
	Policy    string `json:"policy"`
	Supported bool   `json:"supported"`
}

// GetPodPolicy calls GET /api/benchpod/devices/{id}/{kind}, where kind is "lan-policy" or
// "sig-policy".
func (c *Client) GetPodPolicy(ctx context.Context, accessToken, deviceID, kind string) (*PodPolicy, error) {
	path, err := podPolicyPath(deviceID, kind)
	if err != nil {
		return nil, err
	}
	var out PodPolicy
	if err := c.doAuthedJSON(ctx, http.MethodGet, path, accessToken, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetPodPolicy calls PUT /api/benchpod/devices/{id}/{kind} with {"policy":policy}. The server
// forwards it to the pod; a refusal by the pod (the sig-policy ratchet, say) comes back as an
// *APIError carrying the pod's message. A 403 means the caller is not an organization owner or
// admin, or the API key lacks the benchpod:admin scope.
func (c *Client) SetPodPolicy(ctx context.Context, accessToken, deviceID, kind, policy string) (*PodPolicy, error) {
	path, err := podPolicyPath(deviceID, kind)
	if err != nil {
		return nil, err
	}
	var out PodPolicy
	body := struct {
		Policy string `json:"policy"`
	}{Policy: policy}
	if err := c.doAuthedJSON(ctx, http.MethodPut, path, accessToken, body, &out); err != nil {
		return nil, err
	}
	if out.Policy == "" {
		out.Policy = policy
	}
	return &out, nil
}

func podPolicyPath(deviceID, kind string) (string, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return "", errors.New("serverapi: device id is empty")
	}
	if kind != "lan-policy" && kind != "sig-policy" {
		return "", fmt.Errorf("serverapi: unknown policy %q", kind)
	}
	return "/api/benchpod/devices/" + url.PathEscape(id) + "/" + kind, nil
}

// doAuthedJSON performs a bearer-authenticated JSON request and decodes a 2xx body into out
// (skipped when out is nil). Non-2xx responses are shaped into an error carrying the server's
// `error` field when it sends one (the writeJSONError shape). It acts in c.Org.
func (c *Client) doAuthedJSON(ctx context.Context, method, path, accessToken string, body, out any) error {
	return c.doJSON(ctx, method, path, accessToken, body, out, true)
}

// doJSON is doAuthedJSON; withOrg false leaves out the organization selector.
func (c *Client) doJSON(ctx context.Context, method, path, accessToken string, body, out any, withOrg bool) error {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return errors.New("serverapi: BaseURL is empty")
	}
	if strings.TrimSpace(accessToken) == "" {
		return errors.New("serverapi: access token is empty")
	}
	var reader io.Reader
	contentType := "application/json"
	var extra map[string]string
	if raw, ok := body.(rawBody); ok {
		reader, contentType, extra = bytes.NewReader(raw.data), raw.contentType, raw.headers
	} else if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", Authorization(accessToken))
	if c.LeaseID != "" {
		req.Header.Set("X-Benchpod-Lease", c.LeaseID)
	}
	if withOrg {
		if err := c.setOrgHeader(ctx, req, accessToken); err != nil {
			return err
		}
	}

	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var errBody struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
			Code   string `json:"code"`
		}
		_ = json.Unmarshal(data, &errBody)
		return &APIError{Method: method, Path: path, Status: resp.StatusCode,
			Message: strings.TrimSpace(errBody.Error), Code: strings.TrimSpace(errBody.Code),
			Body: strings.TrimSpace(string(data))}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	return nil
}

// GetDeviceWiring calls GET /api/benchpod/devices/{id}/wiring and returns the pod's stored wiring
// profile (an empty map when none is stored). Values stay raw JSON so a read-modify-write puts
// every field back exactly as it was.
func (c *Client) GetDeviceWiring(ctx context.Context, accessToken, deviceID string) (map[string]json.RawMessage, error) {
	path, err := wiringPath(deviceID)
	if err != nil {
		return nil, err
	}
	var out map[string]json.RawMessage
	if err := c.doAuthedJSON(ctx, http.MethodGet, path, accessToken, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]json.RawMessage{}
	}
	return out, nil
}

// PutDeviceWiring calls PUT /api/benchpod/devices/{id}/wiring. The server REPLACES the stored map
// with this one (it does not merge), so change one field with a read-modify-write
// (SetDeviceWiringLaMV). A map the server rejects comes back as an *APIError and leaves the stored
// one untouched.
func (c *Client) PutDeviceWiring(ctx context.Context, accessToken, deviceID string, wiring map[string]json.RawMessage) error {
	path, err := wiringPath(deviceID)
	if err != nil {
		return err
	}
	if wiring == nil {
		wiring = map[string]json.RawMessage{}
	}
	return c.doAuthedJSON(ctx, http.MethodPut, path, accessToken, wiring, nil)
}

// SetDeviceWiringLaMV stores the LA I/O voltage (la_mv: 1800, 3300, or 5000 on a digital v4) in the pod's wiring profile,
// keeping every other field: it reads the stored map, changes la_mv and writes the map back. The
// server then applies it on every connect. changed is false (and nothing is written) when the
// profile already has that voltage.
func (c *Client) SetDeviceWiringLaMV(ctx context.Context, accessToken, deviceID string, mv int) (changed bool, err error) {
	if mv != 1800 && mv != 3300 && mv != 5000 {
		return false, fmt.Errorf("serverapi: la_mv must be 1800, 3300 or 5000, got %d", mv)
	}
	wiring, err := c.GetDeviceWiring(ctx, accessToken, deviceID)
	if err != nil {
		return false, err
	}
	if raw, ok := wiring["la_mv"]; ok {
		var cur float64
		if json.Unmarshal(raw, &cur) == nil && cur == float64(mv) {
			return false, nil
		}
	}
	wiring["la_mv"] = json.RawMessage(fmt.Sprint(mv))
	if err := c.PutDeviceWiring(ctx, accessToken, deviceID, wiring); err != nil {
		return false, err
	}
	return true, nil
}

// GetDeviceWiringProfile calls GET /api/benchpod/devices/{id}/wiring/profile and returns the
// pod's effective wiring profile: the server's defaults overlaid with the stored map, so every
// field is present (a pin that is not wired is null). A server without the profile route
// answers 404 (*APIError); the caller can fall back to GetDeviceWiring.
func (c *Client) GetDeviceWiringProfile(ctx context.Context, accessToken, deviceID string) (map[string]json.RawMessage, error) {
	path, err := wiringPath(deviceID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Profile map[string]json.RawMessage `json:"profile"`
	}
	if err := c.doAuthedJSON(ctx, http.MethodGet, path+"/profile", accessToken, nil, &out); err != nil {
		return nil, err
	}
	if out.Profile == nil {
		out.Profile = map[string]json.RawMessage{}
	}
	return out.Profile, nil
}

func wiringPath(deviceID string) (string, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return "", errors.New("serverapi: device id is empty")
	}
	return "/api/benchpod/devices/" + url.PathEscape(id) + "/wiring", nil
}

// Authorization is the Authorization header value for a credential: an API key passed as
// "ApiKey eci_..." is sent as it is, anything else is a bearer token (a `benchpod login` access
// token). Every authenticated call goes through it, so the endpoints take either.
func Authorization(credential string) string {
	credential = strings.TrimSpace(credential)
	if strings.HasPrefix(credential, "ApiKey ") {
		return credential
	}
	return "Bearer " + credential
}

// CommandResponse is the answer of POST /api/benchpod/devices/{id}/command. Status is "ok" (Data
// holds the pod's reply data) or "error" (Error holds the pod's message): a refusal by the pod is
// a valid answer (HTTP 200), unlike a transport failure, which comes back as an *APIError.
type CommandResponse struct {
	RequestID string          `json:"request_id"`
	DeviceID  string          `json:"device_id"`
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data,omitempty"`
	Error     string          `json:"error,omitempty"`
	Code      string          `json:"code,omitempty"` // the pod's stable error code (newer firmware)
	Args      map[string]any  `json:"args,omitempty"`
}

// DeviceCommand calls POST /api/benchpod/devices/{id}/command, which sends one single-reply JSON
// command ({"cmd":"status", ...}, exactly what the pod takes on its LAN port) to the pod over its
// cloud link and returns the pod's reply. timeout is how long the server waits for the pod (0 =
// the server's default, 30 s; the server caps it at 120 s). Failures before the pod answered come
// back as *APIError with the server's code in Code: lease_held, device_offline, device_timeout,
// not_capable, forbidden_tier, ...
func (c *Client) DeviceCommand(ctx context.Context, accessToken, deviceID string, command map[string]any, timeout time.Duration) (*CommandResponse, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return nil, errors.New("serverapi: device id is empty")
	}
	body := struct {
		Command   map[string]any `json:"command"`
		TimeoutMs int            `json:"timeout_ms,omitempty"`
	}{Command: command, TimeoutMs: int(timeout / time.Millisecond)}
	var out CommandResponse
	if err := c.doAuthedJSON(ctx, http.MethodPost, "/api/benchpod/devices/"+url.PathEscape(id)+"/command",
		accessToken, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── uploaded builds (benchpod flash --build) ────────────────────────────────

// BuildSelector names an uploaded build to flash: Build is the build id the upload printed
// ("" or "latest": the newest build that matches the rest), Repo "owner/name" or "name", Ref a
// branch or tag, Artifact a file name in the build (default: its .elf, then .hex, then .bin).
type BuildSelector struct {
	Build    string `json:"build,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Artifact string `json:"artifact,omitempty"`
}

// BuildArtifact is one flashable file of an uploaded build.
type BuildArtifact struct {
	JobID          string          `json:"job_id"`
	PackID         string          `json:"pack_id"`
	Name           string          `json:"name"`
	Repo           string          `json:"repo,omitempty"`
	Ref            string          `json:"ref,omitempty"`
	Sha            string          `json:"sha,omitempty"`
	SizeBytes      int64           `json:"size_bytes,omitempty"`
	WiringDefaults json.RawMessage `json:"wiring_defaults,omitempty"`
}

// Target is the OpenOCD target config the build recorded, or "".
func (a *BuildArtifact) Target() string {
	var w struct {
		Target string `json:"target"`
	}
	_ = json.Unmarshal(a.WiringDefaults, &w)
	return strings.TrimSpace(w.Target)
}

// Describe is "name (build id, repo ref sha)" for log lines.
func (a *BuildArtifact) Describe() string {
	var parts []string
	for _, p := range []string{a.Repo, a.Ref, a.Sha} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	s := a.Name + " from build " + a.JobID
	if len(parts) > 0 {
		s += " (" + strings.Join(parts, " ") + ")"
	}
	return s
}

// ResolveBuildArtifact calls GET /api/benchpod/builds/artifact: the one file a flash of sel uses.
func (c *Client) ResolveBuildArtifact(ctx context.Context, accessToken string, sel BuildSelector) (*BuildArtifact, error) {
	q := url.Values{}
	for k, v := range map[string]string{"build": sel.Build, "repo": sel.Repo, "ref": sel.Ref, "artifact": sel.Artifact} {
		if strings.TrimSpace(v) != "" {
			q.Set(k, strings.TrimSpace(v))
		}
	}
	path := "/api/benchpod/builds/artifact"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out struct {
		Artifact *BuildArtifact `json:"artifact"`
	}
	if err := c.doAuthedJSON(ctx, http.MethodGet, path, accessToken, nil, &out); err != nil {
		return nil, err
	}
	if out.Artifact == nil {
		return nil, errors.New("the server returned no artifact for this build")
	}
	return out.Artifact, nil
}

// DownloadBuildArtifact streams a file ResolveBuildArtifact returned into w.
func (c *Client) DownloadBuildArtifact(ctx context.Context, accessToken string, a *BuildArtifact, w io.Writer) error {
	segs := strings.Split(a.Name, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	path := "/api/benchpod/builds/" + url.PathEscape(a.JobID) + "/packs/" + url.PathEscape(a.PackID) +
		"/artifacts/" + strings.Join(segs, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", Authorization(accessToken))
	if err := c.setOrgHeader(ctx, req, accessToken); err != nil {
		return err
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &errBody)
		return &APIError{Method: http.MethodGet, Path: path, Status: resp.StatusCode,
			Message: strings.TrimSpace(errBody.Error), Body: strings.TrimSpace(string(data))}
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// JTAGPins are the LA channels (1-14) of a JTAG flash request; TRST 0 is not wired.
type JTAGPins struct {
	TCK  int `json:"tck"`
	TMS  int `json:"tms"`
	TDI  int `json:"tdi"`
	TDO  int `json:"tdo"`
	TRST int `json:"trst,omitempty"`
}

// FlashRequest is the body of POST /api/benchpod/devices/{id}/flash: the artifact (JobID, PackID,
// ArtifactName) and the SWD settings. Efuse 0 leaves target power alone.
type FlashRequest struct {
	JobID             string `json:"job_id"`
	PackID            string `json:"pack_id"`
	ArtifactName      string `json:"artifact_name"`
	Target            string `json:"target"`
	LoadAddr          string `json:"load_addr,omitempty"`
	SWCLK             int    `json:"swclk,omitempty"`
	SWDIO             int    `json:"swdio,omitempty"`
	*JTAGPins                // set when flash chose JTAG: tck, tms, tdi, tdo (and trst) instead of swclk/swdio
	NReset            bool   `json:"nreset"`
	Efuse             int    `json:"efuse"`
	ConnectUnderReset *bool  `json:"connect_under_reset,omitempty"`
}

// CloudFlashRequest is the body of POST /api/cloud/devices/flash: the build by its selector (Build,
// Repo, Ref, Artifact) or by its artifact (JobID, PackID, ArtifactName), and the SWD settings.
type CloudFlashRequest struct {
	Build             string `json:"build,omitempty"`
	Repo              string `json:"repo,omitempty"`
	Ref               string `json:"ref,omitempty"`
	Artifact          string `json:"artifact,omitempty"`
	JobID             string `json:"job_id,omitempty"`
	PackID            string `json:"pack_id,omitempty"`
	ArtifactName      string `json:"artifact_name,omitempty"`
	Target            string `json:"target"`
	SWCLK             int    `json:"swclk,omitempty"`
	SWDIO             int    `json:"swdio,omitempty"`
	*JTAGPins                // set when flash chose JTAG: tck, tms, tdi, tdo (and trst) instead of swclk/swdio
	NReset            bool   `json:"nreset"`
	Efuse             int    `json:"efuse"`
	LoadAddr          string `json:"load_addr,omitempty"`
	ConnectUnderReset *bool  `json:"connect_under_reset,omitempty"`
	PowerCycle        *bool  `json:"power_cycle,omitempty"`
}

// CloudFlashDevice calls POST /api/cloud/devices/flash?device=<name> with a cloud token (GitHub
// Actions): embeddedci.com flashes an uploaded build through the pod with its own OpenOCD. The
// client's LeaseID goes as X-Benchpod-Lease.
func (c *Client) CloudFlashDevice(ctx context.Context, token, name string, body CloudFlashRequest) (*FlashResponse, error) {
	var out FlashResponse
	if err := c.doJSON(ctx, http.MethodPost, "/api/cloud/devices/flash?device="+url.QueryEscape(strings.TrimSpace(name)), token, body, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}

// FlashResponse is the server's verdict: OpenOCD's output and, on failure, the error.
type FlashResponse struct {
	OK                bool   `json:"ok"`
	Output            string `json:"output"`
	Error             string `json:"error"`
	TargetUnreachable bool   `json:"target_unreachable"`
}

// FlashDevice calls POST /api/benchpod/devices/{id}/flash: embeddedci.com flashes an uploaded build
// with its own OpenOCD through the pod. A flash that ran and failed is a response with OK false.
func (c *Client) FlashDevice(ctx context.Context, accessToken, deviceID string, body FlashRequest) (*FlashResponse, error) {
	if strings.TrimSpace(deviceID) == "" || strings.Contains(deviceID, "/") {
		return nil, fmt.Errorf("invalid device id %q", deviceID)
	}
	var out FlashResponse
	if err := c.doAuthedJSON(ctx, http.MethodPost, "/api/benchpod/devices/"+url.PathEscape(deviceID)+"/flash", accessToken, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
