package main

import (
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
