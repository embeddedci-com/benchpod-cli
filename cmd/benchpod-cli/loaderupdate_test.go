package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
)

// fakeSeqPod answers each request line, on any connection, with the next reply and records it.
func fakeSeqPod(t *testing.T, replies ...string) (addr string, reqs func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var got []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				rd := bufio.NewReader(conn)
				for {
					line, err := rd.ReadString('\n')
					if err != nil {
						return
					}
					mu.Lock()
					n := len(got)
					got = append(got, strings.TrimSpace(line))
					mu.Unlock()
					r := replies[len(replies)-1]
					if n < len(replies) {
						r = replies[n]
					}
					_, _ = io.WriteString(conn, r+"\n")
				}
			}()
		}
	}()
	return ln.Addr().String(), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

const (
	luWould = `{"status":"ok","data":{"result":"would-update","loader_version":1,"release_loader_version":2}}`
	luSame  = `{"status":"ok","data":{"result":"same","loader_version":2,"release_loader_version":2,"reason":"the running loader is the one in this firmware's release file already"}}`
	luDone  = `{"status":"ok","data":{"result":"done","loader_version":2,"release_loader_version":2,"sectors":3,"us":91000}}`
	luBusy  = `{"status":"ok","data":{"result":"busy","loader_version":1,"release_loader_version":2,"reason":"a capture is running"}}`
)

func TestLoaderUpdateCheck(t *testing.T) {
	addr, reqs := fakeSeqPod(t, luWould)
	var out bytes.Buffer
	if err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{check: true}, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if r := reqs(); len(r) != 1 || r[0] != `{"cmd":"loader_update"}` {
		t.Fatalf("requests %v", r)
	}
	if !strings.Contains(out.String(), "would-update") {
		t.Errorf("output %q", out.String())
	}
}

func TestLoaderUpdateCheckRefusal(t *testing.T) {
	addr, _ := fakeSeqPod(t, luBusy)
	var out bytes.Buffer
	if err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{check: true}, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"busy", "a capture is running"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q: %s", want, out.String())
		}
	}
}

func TestLoaderUpdateWriteWithYes(t *testing.T) {
	withTTY(t, false)
	addr, reqs := fakeSeqPod(t, luWould, luDone)
	var out bytes.Buffer
	if err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{yes: true}, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	r := reqs()
	if len(r) != 2 || r[0] != `{"cmd":"loader_update"}` || !strings.Contains(r[1], `"confirm":"update-loader"`) {
		t.Fatalf("requests %v", r)
	}
	for _, want := range []string{"91000 us", "3 sectors", "next reset"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q: %s", want, out.String())
		}
	}
}

func TestLoaderUpdateSameWritesNothing(t *testing.T) {
	addr, reqs := fakeSeqPod(t, luSame, luDone)
	var out bytes.Buffer
	if err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{yes: true}, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if r := reqs(); len(r) != 1 {
		t.Fatalf("requests %v", r)
	}
	if !strings.Contains(out.String(), "nothing to do") {
		t.Errorf("output %q", out.String())
	}
}

func TestLoaderUpdateRefusalWritesNothing(t *testing.T) {
	addr, reqs := fakeSeqPod(t, luBusy, luDone)
	err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{yes: true}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("got %v", err)
	}
	if r := reqs(); len(r) != 1 {
		t.Fatalf("requests %v", r)
	}
}

func TestLoaderUpdateNoTerminalNoYes(t *testing.T) {
	withTTY(t, false)
	err := runLoaderUpdate(&globalFlags{connection: "127.0.0.1:1"}, loaderUpdateOpts{}, strings.NewReader("update-loader\n"), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("got %v", err)
	}
}

func TestLoaderUpdateCheckWithYesRefused(t *testing.T) {
	err := runLoaderUpdate(&globalFlags{connection: "127.0.0.1:1"}, loaderUpdateOpts{check: true, yes: true}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "loader-update:") {
		t.Fatalf("got %v", err)
	}
}

func TestLoaderUpdatePrompt(t *testing.T) {
	withTTY(t, true)
	// A wrong word writes nothing.
	addr, reqs := fakeSeqPod(t, luWould, luDone)
	err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{}, strings.NewReader("yes\n"), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("wrong word: %v", err)
	}
	if r := reqs(); len(r) != 1 {
		t.Fatalf("requests after abort %v", r)
	}
	// The right word writes, after the warning.
	addr, reqs = fakeSeqPod(t, luWould, luDone)
	var warn bytes.Buffer
	if err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{}, strings.NewReader("update-loader\n"), &bytes.Buffer{}, &warn); err != nil {
		t.Fatal(err)
	}
	if r := reqs(); len(r) != 2 {
		t.Fatalf("requests %v", r)
	}
	for _, want := range []string{"BOOT0", "Keep the pod powered", "Type update-loader"} {
		if !strings.Contains(warn.String(), want) {
			t.Errorf("prompt lacks %q: %s", want, warn.String())
		}
	}
}

func TestLoaderUpdateWriteRefused(t *testing.T) {
	addr, _ := fakeSeqPod(t, luWould, `{"status":"error","message":"loader_update: the loader write failed"}`)
	err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{yes: true}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "the loader write failed") {
		t.Fatalf("got %v", err)
	}
}

func TestLoaderUpdateOnOlderFirmware(t *testing.T) {
	for _, reply := range unknownCmdReplies {
		addr, _ := fakeSeqPod(t, reply)
		err := runLoaderUpdate(&globalFlags{connection: addr}, loaderUpdateOpts{check: true}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "no loader_update command") {
			t.Fatalf("got %v", err)
		}
	}
}

func TestSigLockShowsLoader(t *testing.T) {
	addr, _ := fakeLANPod(t, `{"status":"ok","data":{"sig_policy":"format1-allowed","keys":[`+
		`{"kind":"ed25519","key_id":"ed4242ead4ac6948","revoked":false,"in_loader":true},`+
		`{"kind":"lms","key_id":"b8941b336ef346a2","revoked":false,"in_loader":false}],"revoked_release_keys":[],"loader_version":1}}`)
	var out bytes.Buffer
	if err := runSigLock(&globalFlags{connection: addr}, sigLockOpts{}, strings.NewReader(""), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"IN LOADER", "yes", "no", "Boot loader version: 1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
