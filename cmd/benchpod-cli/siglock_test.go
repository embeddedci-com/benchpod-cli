package main

import (
	"bytes"
	"strings"
	"testing"
)

const sigLockStatusReply = `{"status":"ok","data":{"sig_policy":"pq-required","keys":[` +
	`{"kind":"ed25519","key_id":"ed4242ead4ac6948","revoked":false},` +
	`{"kind":"lms","key_id":"21c9791a92a93dd1","revoked":true}],"revoked_release_keys":["4e4ad40eff61681a"]}}`

func withTTY(t *testing.T, tty bool) {
	t.Helper()
	saved := stdinIsTerminal
	stdinIsTerminal = func() bool { return tty }
	t.Cleanup(func() { stdinIsTerminal = saved })
}

func TestSigLockStatus(t *testing.T) {
	addr, got := fakeLANPod(t, sigLockStatusReply)
	var out, warn bytes.Buffer
	if err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{}, strings.NewReader(""), &out, &warn); err != nil {
		t.Fatal(err)
	}
	if req := <-got; req != `{"cmd":"sig_lock"}` {
		t.Fatalf("request %s", req)
	}
	for _, want := range []string{"pq-required", "ed4242ead4ac6948", "trusted", "21c9791a92a93dd1", "revoked", "4e4ad40eff61681a"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestSigLockRequirePQWithYes(t *testing.T) {
	withTTY(t, false)
	addr, got := fakeLANPod(t, `{"status":"ok","data":{"sig_policy":"pq-required","keys":[],"revoked_release_keys":[]}}`)
	var out bytes.Buffer
	if err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{requirePQ: true, yes: true}, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	req := <-got
	for _, want := range []string{`"cmd":"sig_lock"`, `"require_pq":true`, `"confirm":"require-pq"`} {
		if !strings.Contains(req, want) {
			t.Errorf("request lacks %s: %s", want, req)
		}
	}
	if strings.Contains(req, "force") {
		t.Errorf("force sent without --force: %s", req)
	}
	if !strings.Contains(out.String(), "format 2 manifests only") {
		t.Errorf("output %q", out.String())
	}
}

func TestSigLockForceShowsWarning(t *testing.T) {
	addr, got := fakeLANPod(t, `{"status":"ok","data":{"sig_policy":"pq-required","warning":"running firmware has no format 2 manifest","keys":[]}}`)
	var warn bytes.Buffer
	err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{requirePQ: true, force: true, yes: true}, strings.NewReader(""), &bytes.Buffer{}, &warn)
	if err != nil {
		t.Fatal(err)
	}
	if req := <-got; !strings.Contains(req, `"force":true`) {
		t.Errorf("request %s", req)
	}
	if !strings.Contains(warn.String(), "no format 2 manifest") {
		t.Errorf("warning not shown: %q", warn.String())
	}
}

func TestSigLockRevoke(t *testing.T) {
	addr, got := fakeLANPod(t, sigLockStatusReply)
	o := sigLockOpts{revoke: "21C9791A92A93DD1", kind: "LMS", yes: true}
	var out bytes.Buffer
	if err := runSigLock(&globalFlags{connection: addr}, o, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	req := <-got
	for _, want := range []string{`"revoke":"21c9791a92a93dd1"`, `"kind":"lms"`, `"confirm":"revoke-key"`} {
		if !strings.Contains(req, want) {
			t.Errorf("request lacks %s: %s", want, req)
		}
	}
}

func TestSigLockLocalRefusals(t *testing.T) {
	cases := map[string]sigLockOpts{
		"bad id":      {revoke: "xyz", kind: "lms", yes: true},
		"short id":    {revoke: "21c9791a92a93d", kind: "lms", yes: true},
		"bad kind":    {revoke: "21c9791a92a93dd1", kind: "rsa", yes: true},
		"no kind":     {revoke: "21c9791a92a93dd1", yes: true},
		"both":        {requirePQ: true, revoke: "21c9791a92a93dd1", kind: "lms", yes: true},
		"force alone": {force: true},
		"kind alone":  {kind: "lms"},
	}
	for name, o := range cases {
		// An unreachable address: a local refusal must come before any connection.
		err := runSigLock(&globalFlags{connection: "127.0.0.1:1"}, o, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "sig-lock:") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestSigLockNoTerminalNoYes(t *testing.T) {
	withTTY(t, false)
	err := runSigLock(&globalFlags{connection: "127.0.0.1:1"}, sigLockOpts{requirePQ: true}, strings.NewReader("require-pq\n"), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("got %v", err)
	}
}

func TestSigLockPrompt(t *testing.T) {
	withTTY(t, true)
	// A wrong word changes nothing (the unreachable address proves no request is made).
	err := runSigLock(&globalFlags{connection: "127.0.0.1:1"}, sigLockOpts{requirePQ: true}, strings.NewReader("yes\n"), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("wrong word: %v", err)
	}
	// The right word goes ahead.
	addr, got := fakeLANPod(t, `{"status":"ok","data":{"sig_policy":"pq-required","keys":[]}}`)
	var warn bytes.Buffer
	if err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{revoke: "21c9791a92a93dd1", kind: "lms-release"}, strings.NewReader("revoke-key\n"), &bytes.Buffer{}, &warn); err != nil {
		t.Fatal(err)
	}
	if req := <-got; !strings.Contains(req, `"kind":"lms-release"`) {
		t.Errorf("request %s", req)
	}
	if !strings.Contains(warn.String(), "Type revoke-key") {
		t.Errorf("prompt %q", warn.String())
	}
}

func TestSigLockPodRefusal(t *testing.T) {
	addr, _ := fakeLANPod(t, `{"status":"error","message":"sig_lock: the running firmware was not installed from a format 2 manifest (use force)"}`)
	err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{requirePQ: true, yes: true}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not installed from a format 2 manifest") {
		t.Fatalf("got %v", err)
	}
}

func TestSigLockOnOlderFirmware(t *testing.T) {
	for _, reply := range unknownCmdReplies {
		addr, _ := fakeLANPod(t, reply)
		err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "no sig_lock command") {
			t.Fatalf("got %v", err)
		}
	}
}
