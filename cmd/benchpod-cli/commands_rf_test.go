package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRFOrigin(t *testing.T) {
	if v, e := rfOrigin("test.local"); e != nil || v != "https://test.local:8444/api/v1" {
		t.Fatal(v, e)
	}
	for _, v := range []string{"http://rf.local", "http://192.168.1.209", "https://secret@host", "https://host/redirect"} {
		if _, e := rfOrigin(v); e == nil {
			t.Fatal(v)
		}
	}
}
func TestRFLeaseCleanup(t *testing.T) {
	released := make(chan bool, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("no auth")
		}
		switch r.URL.Path {
		case "/api/v1/lease":
			fmt.Fprint(w, `{"lease_id":"l_test"}`)
		case "/api/v1/radios/wifi1/wifi/scan":
			if r.Header.Get("X-Lease-Id") != "l_test" {
				t.Error("missing lease")
			}
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"code":"radio_unavailable"}}`)
		case "/api/v1/lease/l_test":
			released <- r.Method == "DELETE"
			fmt.Fprint(w, `{"released":true}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	t.Setenv("RF_TOKEN", "test")
	cmd := newRFCmd(&globalFlags{})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"wifi", "scan", s.URL})
	if cmd.Execute() == nil {
		t.Fatal("accepted failed scan")
	}
	select {
	case ok := <-released:
		if !ok {
			t.Fatal("wrong method")
		}
	default:
		t.Fatal("leaked lease")
	}
}

func TestRFFirmware(t *testing.T) {
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var released, verified bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/lease":
			fmt.Fprint(w, `{"lease_id":"l_dfu"}`)
		case "/api/v1/radios/ble1/firmware/update":
			body, _ := io.ReadAll(r.Body)
			verified = r.Method == "POST" && r.Header.Get("X-Lease-Id") == "l_dfu" && string(body) == `{"sha256":"`+digest+`","verify_only":true}`
			fmt.Fprint(w, `{"verified":true,"transferred":false}`)
		case "/api/v1/lease/l_dfu":
			released = r.Method == "DELETE"
			fmt.Fprint(w, `{"released":true}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	t.Setenv("RF_TOKEN", "test")
	cmd := newRFCmd(&globalFlags{})
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"firmware", "update", server.URL, "--sha256", digest, "--verify-only"})
	if err := cmd.Execute(); err != nil || !verified || !released {
		t.Fatal(err, verified, released)
	}
}

func TestRFCloudAttach(t *testing.T) {
	t.Setenv("BENCHPOD_API_KEY", "rf-key")
	t.Setenv("RF_TOKEN", "never-forward")
	var lease string
	var stopped, released bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "ApiKey rf-key" || r.Header.Get("X-Lease-Id") != "" {
			t.Error("credential boundary")
		}
		if lease != "" && r.Header.Get("X-Benchpod-Lease") != lease {
			t.Error("missing cloud lease")
		}
		switch r.URL.Path {
		case "/api/rf/devices":
			fmt.Fprint(w, `{"devices":[{"id":"abc","connection":"embeddedci:lab"}]}`)
		case "/api/rf/devices/abc/lease":
			var body struct {
				ID string `json:"lease_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lease = body.ID
			fmt.Fprintf(w, `{"lease_id":%q}`, lease)
		case "/api/rf/devices/abc/api/v1/radios/sdr1/nbiot/cells":
			fmt.Fprint(w, `{"session":"cell_1"}`)
		case "/api/rf/devices/abc/api/v1/events":
			fmt.Fprint(w, `{"events":[]}`)
		case "/api/rf/devices/abc/api/v1/radios/sdr1/nbiot/cells/cell_1":
			stopped = r.Method == "DELETE"
			fmt.Fprint(w, "{}")
		case "/api/rf/devices/abc/lease/release":
			released = stopped && r.Method == "POST"
			fmt.Fprint(w, "{}")
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cmd := newRFCmd(&globalFlags{})
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"nbiot", "attach", "embeddedci:lab", "--server-url", srv.URL})
	if err := cmd.Execute(); err != nil || !released || lease == "" {
		t.Fatal(err, released)
	}
}

func TestRFCloudLeaseIDKnownBeforeAcquire(t *testing.T) {
	id, err := newRFLeaseID()
	if err != nil || !validRFLeaseID(id) {
		t.Fatal(id, err)
	}
	for _, bad := range []string{"", "x_1", "l_a/b", "l_a?b", "l_a#b"} {
		if validRFLeaseID(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// The agent answers the acquire with a different (malformed) lease id: the
// CLI must still release the id it generated.
func TestRFCloudReleasesGeneratedLeaseOnBadResponse(t *testing.T) {
	t.Setenv("BENCHPOD_API_KEY", "rf-key")
	var lease, releasedID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/rf/devices":
			fmt.Fprint(w, `{"devices":[{"id":"abc","connection":"embeddedci:lab"}]}`)
		case "/api/rf/devices/abc/lease":
			var body struct {
				ID string `json:"lease_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lease = body.ID
			fmt.Fprint(w, `{"lease_id":"../bad"}`)
		case "/api/rf/devices/abc/lease/release":
			var body struct {
				ID string `json:"lease_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			releasedID = body.ID
			fmt.Fprint(w, "{}")
		default:
			fmt.Fprint(w, `{"session":"cell_1","events":[]}`)
		}
	}))
	defer srv.Close()
	cmd := newRFCmd(&globalFlags{})
	cmd.SetOut(io.Discard)
	cmd.SetArgs([]string{"ble", "scan", "embeddedci:lab", "--server-url", srv.URL})
	_ = cmd.Execute()
	if lease == "" || releasedID != lease {
		t.Fatalf("lease %q released %q", lease, releasedID)
	}
}
