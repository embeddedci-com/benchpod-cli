package cloudpod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/embeddedci-com/benchpod-cli/internal/serverapi"
	"github.com/embeddedci-com/benchpod-cli/internal/tcpclient"
)

// fakeServer answers the device list and the command route like embeddedci-server.
type fakeServer struct {
	auth    string
	command map[string]any
	timeout float64
	reply   func(w http.ResponseWriter)
}

func (f *fakeServer) start(t *testing.T) *serverapi.Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.auth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/benchpod/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []map[string]any{
				{"id": "id-a", "name": "bench-a"}, {"id": "id-b", "name": "bench-b"}}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/benchpod/devices/id-b/command":
			var body struct {
				Command   map[string]any `json:"command"`
				TimeoutMs float64        `json:"timeout_ms"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.command, f.timeout = body.Command, body.TimeoutMs
			f.reply(w)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return serverapi.New(ts.URL)
}

func jsonError(w http.ResponseWriter, status int, msg, code string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code})
}

func TestResolveAndCommand(t *testing.T) {
	f := &fakeServer{reply: func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"request_id":"r","device_id":"id-b","status":"ok","data":{"version":"4.0.0","api":2}}`))
	}}
	api := f.start(t)
	c, err := Resolve(context.Background(), api, "ApiKey eci_test", "bench-b")
	if err != nil {
		t.Fatal(err)
	}
	if c.DeviceID != "id-b" || c.Label() != "bench-b on embeddedci.com" {
		t.Fatalf("resolved %+v", c)
	}
	if f.auth != "ApiKey eci_test" {
		t.Errorf("auth = %q, want the API key scheme", f.auth)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	data, err := c.Command(ctx, map[string]any{"cmd": "status"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"version":"4.0.0","api":2}` || f.command["cmd"] != "status" {
		t.Errorf("data %s, sent %v", data, f.command)
	}
	if f.timeout < 15000 || f.timeout > 20000 {
		t.Errorf("timeout_ms = %v, want just under the context's 20 s", f.timeout)
	}

	// A bearer token (the `benchpod login` session) goes as Bearer.
	c.Credential = "jwt-1"
	if _, err := c.Command(ctx, map[string]any{"cmd": "ping"}); err != nil {
		t.Fatal(err)
	}
	if f.auth != "Bearer jwt-1" {
		t.Errorf("auth = %q", f.auth)
	}
}

func TestResolveUnknownName(t *testing.T) {
	api := (&fakeServer{}).start(t)
	_, err := Resolve(context.Background(), api, "tok", "nope")
	if err == nil || !strings.Contains(err.Error(), `no pod named "nope"`) || !strings.Contains(err.Error(), "bench-a, bench-b") {
		t.Fatalf("err = %v", err)
	}
	// The id works too.
	if c, err := Resolve(context.Background(), api, "tok", "id-a"); err != nil || c.Name != "bench-a" {
		t.Fatalf("by id: %+v %v", c, err)
	}
}

func TestPodRefusalIsAPodError(t *testing.T) {
	f := &fakeServer{reply: func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"status":"error","error":"la voltage not set; set it first"}`))
	}}
	c := &Client{API: f.start(t), Credential: "tok", DeviceID: "id-b", Name: "bench-b"}
	_, err := c.Command(context.Background(), map[string]any{"cmd": "la"})
	pe, ok := tcpclient.AsPodError(err)
	if !ok || pe.Reason != "la voltage not set; set it first" || pe.Cmd != "" {
		t.Fatalf("err = %#v", err)
	}
}

// A coded refusal keeps its code and args through embeddedci.com, and its kind follows the code.
func TestCodedPodRefusalThroughTheCloud(t *testing.T) {
	f := &fakeServer{reply: func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"status":"error","code":"BP0025","args":{"holder":"a cloud job","purpose":"ci","left_s":7}}`))
	}}
	c := &Client{API: f.start(t), Credential: "tok", DeviceID: "id-b", Name: "bench-b"}
	_, err := c.Command(context.Background(), map[string]any{"cmd": "la"})
	pe, ok := tcpclient.AsPodError(err)
	if !ok || pe.Code != "BP0025" || pe.Args["holder"] != "a cloud job" || pe.Kind() != tcpclient.Busy {
		t.Fatalf("err = %#v", err)
	}
}

func TestTransportFailures(t *testing.T) {
	for _, c := range []struct {
		status      int
		code        string
		want        string
		busy        bool
		unreachable bool
		refused     bool
	}{
		{409, "lease_held", "holds its lease", true, false, false},
		{409, "device_busy", "busy with another operation", true, false, false},
		{503, "device_offline", "is offline", false, true, false},
		{503, "device_reconnecting", "try again in a few seconds", false, true, false},
		{504, "device_timeout", "did not answer", false, false, false},
		{400, "not_capable", "firmware is too old", false, false, false},
		{403, "forbidden_tier", "owner or admin", false, false, true},
		{401, "", "benchpod login", false, false, false},
	} {
		f := &fakeServer{reply: func(w http.ResponseWriter) { jsonError(w, c.status, "server says no", c.code) }}
		cl := &Client{API: f.start(t), Credential: "tok", DeviceID: "id-b", Name: "bench-b"}
		_, err := cl.Command(context.Background(), map[string]any{"cmd": "status"})
		var ce *Error
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d %s: err = %v, want %q", c.status, c.code, err, c.want)
			continue
		}
		pe, isPE := tcpclient.AsPodError(err)
		if got := isPE && pe.Kind() == tcpclient.Busy; got != c.busy {
			t.Errorf("%s: busy = %v", c.code, got)
		}
		if got := isPE && pe.Kind() == tcpclient.Forbidden; got != c.refused {
			t.Errorf("%s: forbidden = %v", c.code, got)
		}
		if got := errors.Is(err, tcpclient.ErrUnreachable); got != c.unreachable {
			t.Errorf("%s: unreachable = %v", c.code, got)
		}
	}
}

// orgsServer has two organizations: acme (active, bench-a) and test-lab (benchpod-7a32b5).
func orgsServer(t *testing.T, labListing int) *serverapi.Client {
	t.Helper()
	const acme, lab = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/organizations":
			_ = json.NewEncoder(w).Encode(map[string]any{"active_organization_id": acme,
				"organizations": []map[string]any{
					{"organization_id": acme, "name": "Acme", "slug": "acme"},
					{"organization_id": lab, "name": "Test Lab", "slug": "test-lab"}}})
		case "/api/benchpod/devices":
			org := r.Header.Get(serverapi.OrgHeader)
			switch {
			case org == "" || org == acme:
				_ = json.NewEncoder(w).Encode(map[string]any{"devices": []map[string]any{{"id": "id-a", "name": "bench-a"}}})
			case labListing != http.StatusOK:
				jsonError(w, labListing, "user is not a member of the requested organization", "")
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"devices": []map[string]any{{"id": "id-7", "name": "benchpod-7a32b5"}}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return serverapi.New(ts.URL)
}

func TestResolveNamesTheOrganization(t *testing.T) {
	ctx := context.Background()
	api := orgsServer(t, http.StatusOK)
	_, err := Resolve(ctx, api, "tok", "benchpod-7a32b5")
	want := `no pod named "benchpod-7a32b5" on embeddedci.com (organization "Acme" (acme) has: bench-a); ` +
		`it is in your organization test-lab: pass --org test-lab (or set BENCHPOD_ORG=test-lab)`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant  %s", err, want)
	}
	// With the hint followed, it resolves.
	c, err := Resolve(ctx, api.WithOrg("test-lab"), "tok", "benchpod-7a32b5")
	if err != nil || c.DeviceID != "id-7" {
		t.Fatalf("--org test-lab: %+v %v", c, err)
	}
	// Searching test-lab for a pod in neither.
	_, err = Resolve(ctx, api.WithOrg("Test Lab"), "tok", "nope")
	if err == nil || !strings.Contains(err.Error(), `organization "Test Lab" (test-lab) has: benchpod-7a32b5`) ||
		!strings.Contains(err.Error(), "your other organizations (acme) do not have it either") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveOrgHintWhenOthersCannotBeListed(t *testing.T) {
	_, err := Resolve(context.Background(), orgsServer(t, http.StatusForbidden), "ApiKey eci_x", "benchpod-7a32b5")
	if err == nil || !strings.Contains(err.Error(), "for a pod in another of your organizations (test-lab) pass --org") {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingScope(t *testing.T) {
	e := &Error{Name: "p", Status: http.StatusForbidden, Message: "API key is missing the required scope: benchpod:control"}
	if !strings.Contains(e.Error(), "the API key cannot do this: API key is missing the required scope: benchpod:control") {
		t.Fatal(e.Error())
	}
}

// A command through embeddedci.com carries client_api and client like a LAN one (the server passes
// it on as it is), and not the LAN lease.
func TestCloudCommandCarriesTheClientFields(t *testing.T) {
	tcpclient.SetLeaseJoin(&tcpclient.LeaseJoin{ID: "L-1"})
	defer tcpclient.SetLeaseJoin(nil)
	f := &fakeServer{reply: func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"status":"ok","data":{}}`)) }}
	c := &Client{API: f.start(t), Credential: "tok", DeviceID: "id-b", Name: "bench-b"}
	req := map[string]any{"cmd": "ping"}
	if _, err := c.Command(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if f.command["client_api"] != float64(tcpclient.ClientAPI) || f.command["client"] != tcpclient.ClientName() ||
		f.command["lease"] != nil || len(req) != 1 {
		t.Fatalf("sent %v", f.command)
	}
}

// The status check and BP0030 work through embeddedci.com too: a newer pod needs a newer CLI, a
// pod older than firmware 4.0 (api 1, or none) needs a firmware update.
func TestCloudPodAPILevels(t *testing.T) {
	for _, c := range []struct {
		cmd, reply string
		newer, old bool
	}{
		{"status", `{"status":"ok","data":{"version":"5.0.0","api":3}}`, true, false},
		{"status", `{"status":"ok","data":{"version":"4.0.0","api":2,"min_client_api":2}}`, false, false},
		{"status", `{"status":"ok","data":{"version":"3.10.13"}}`, false, true},
		{"status", `{"status":"ok","data":{"api":1}}`, false, true},
		{"ping", `{"status":"ok","data":{"api":1}}`, false, false}, // no probe: tcpclient.SetAPIProbe is off
		{"la", `{"status":"error","code":"BP0030","args":{"client_api":1,"min_client_api":3,"api":3}}`, true, false},
	} {
		f := &fakeServer{reply: func(w http.ResponseWriter) { _, _ = w.Write([]byte(c.reply)) }}
		cl := &Client{API: f.start(t), Credential: "tok", DeviceID: "id-b", Name: "bench-b"}
		_, err := cl.Command(context.Background(), map[string]any{"cmd": c.cmd})
		var upd *tcpclient.UpdateRequiredError
		var old *tcpclient.FirmwareTooOldError
		if errors.As(err, &upd) != c.newer || errors.As(err, &old) != c.old || (!c.newer && !c.old && err != nil) {
			t.Errorf("%s %s: err = %v", c.cmd, c.reply, err)
		}
	}
	// With the probe on, the first other command reads status first.
	tcpclient.SetAPIProbe(true)
	defer tcpclient.SetAPIProbe(false)
	f := &fakeServer{reply: func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"status":"ok","data":{"version":"3.10.13"}}`)) }}
	cl := &Client{API: f.start(t), Credential: "tok", DeviceID: "id-b", Name: "bench-b"}
	var old *tcpclient.FirmwareTooOldError
	if _, err := cl.Command(context.Background(), map[string]any{"cmd": "la_pins"}); !errors.As(err, &old) || f.command["cmd"] != "status" {
		t.Fatalf("probe: err = %v, sent %v", err, f.command)
	}
}

// A pod with request ids: a command lost on the way (a gateway error) is sent again with the same id, and the
// pod's repeat reply becomes the normal result.
func TestACommandLostOnTheWayIsSentAgainWithTheSameID(t *testing.T) {
	var ids []string
	n := 0
	f := &fakeServer{}
	f.reply = func(w http.ResponseWriter) {
		id, _ := f.command["req_id"].(string)
		ids = append(ids, id)
		n++
		if n == 1 {
			jsonError(w, http.StatusBadGateway, "bad gateway", "")
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","data":{"repeat":true,"state":"done","ok":true,"run_id":0}}`))
	}
	api := f.start(t)
	c, err := Resolve(context.Background(), api, "ApiKey eci_test", "bench-b")
	if err != nil {
		t.Fatal(err)
	}
	c.hasIDs = true
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	data, err := c.Command(ctx, map[string]any{"cmd": "gpio", "pin": 1})
	if err != nil || string(data) != "null" {
		t.Fatalf("%s %v", data, err)
	}
	if len(ids) != 2 || ids[0] == "" || ids[0] != ids[1] {
		t.Errorf("ids %v", ids)
	}
}

func TestACloudPodWithoutRequestIDsSendsNoIDAndNoResend(t *testing.T) {
	f := &fakeServer{}
	calls := 0
	f.reply = func(w http.ResponseWriter) {
		calls++
		if _, has := f.command["req_id"]; has {
			t.Error("req_id sent to a pod without the feature")
		}
		jsonError(w, http.StatusBadGateway, "bad gateway", "")
	}
	api := f.start(t)
	c, _ := Resolve(context.Background(), api, "ApiKey eci_test", "bench-b")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.Command(ctx, map[string]any{"cmd": "gpio", "pin": 1}); err == nil {
		t.Fatal("want an error")
	}
	if calls != 1 {
		t.Errorf("sent %d times", calls)
	}
}
