package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// logPod answers each log request with the next page.
type logPod struct {
	pages []string
	sent  []map[string]any
}

func (p *logPod) Command(_ context.Context, req map[string]any) (json.RawMessage, error) {
	p.sent = append(p.sent, req)
	return json.RawMessage(p.pages[min(len(p.sent), len(p.pages))-1]), nil
}

func logPage(from int, text string, end int) string {
	t, _ := json.Marshal(text)
	return fmt.Sprintf(`{"from":%d,"next":%d,"end":%d,"uptime_s":9,"prev":false,"text":%s}`, from, from+len(text), end, t)
}

func TestPodLogJoinsPages(t *testing.T) {
	p := &logPod{pages: []string{logPage(0, "0.1 a\n0.2 ", 12), logPage(10, "b\n", 12)}}
	text, crashed, err := podLog(context.Background(), p, false)
	if err != nil || crashed || text != "0.1 a\n0.2 b\n" {
		t.Fatalf("%q %v", text, err)
	}
	if len(p.sent) != 2 || p.sent[1]["from"] != uint32(10) || p.sent[0]["boot"] != nil {
		t.Fatalf("sent %v", p.sent)
	}
	// Lines pushed out between two pages do not join two halves into one line.
	p = &logPod{pages: []string{logPage(100, "1.0 cut he", 200), logPage(150, "9.0 later\n", 160)}}
	if text, _, _ = podLog(context.Background(), p, true); text != "1.0 cut he\n9.0 later\n" || p.sent[0]["boot"] != "prev" {
		t.Fatalf("%q %v", text, p.sent)
	}
	// A pod that logs faster than we read ends.
	p = &logPod{pages: []string{logPage(0, "x\n", 99)}}
	if _, _, err = podLog(context.Background(), p, false); err != nil || len(p.sent) != podLogMaxPages {
		t.Fatalf("%d pages, %v", len(p.sent), err)
	}
	p = &logPod{pages: []string{`{}`}}
	if _, _, err = podLog(context.Background(), p, false); err == nil || !strings.Contains(err.Error(), "unexpected reply") {
		t.Fatalf("got %v", err)
	}
}

func TestPodLogCommand(t *testing.T) {
	addr, got := fakeLANPod(t, `{"status":"ok","data":`+logPage(0, "0.1 up\n", 7)+`}`)
	var out, errOut bytes.Buffer
	if err := runPodLog(&globalFlags{connection: addr}, false, false, &out, &errOut); err != nil || out.String() != "0.1 up\n" {
		t.Fatalf("%v %q", err, out.String())
	}
	if req := <-got; !strings.Contains(req, `"cmd":"log"`) {
		t.Fatalf("request %s", req)
	}
	addr, _ = fakeLANPod(t, `{"status":"ok","data":`+logPage(0, "", 0)+`}`)
	out.Reset()
	if err := runPodLog(&globalFlags{connection: addr}, true, false, &out, &errOut); err != nil || out.Len() != 0 ||
		!strings.Contains(errOut.String(), "no log of a boot that crashed") {
		t.Fatalf("%v %q %q", err, out.String(), errOut.String())
	}
	for _, reply := range unknownCmdReplies {
		addr, _ := fakeLANPod(t, reply)
		if err := runPodLog(&globalFlags{connection: addr}, false, false, &out, &errOut); err == nil || !strings.Contains(err.Error(), "update the pod's firmware") {
			t.Fatalf("got %v", err)
		}
	}
}

func TestPodLogJSONHasBothBoots(t *testing.T) {
	page := strings.Replace(logPage(0, "x\n", 2), `"prev":false`, `"prev":true`, 1)
	addr, _ := fakeLANPod(t, `{"status":"ok","data":`+page+`}`)
	var out bytes.Buffer
	if err := runPodLog(&globalFlags{connection: addr}, false, true, &out, &out); err != nil || out.String() != `{"log":"x\n","previous":"x\n"}`+"\n" {
		t.Fatalf("%v %q", err, out.String())
	}
	addr, _ = fakeLANPod(t, `{"status":"ok","data":`+logPage(0, "x\n", 2)+`}`)
	out.Reset()
	if err := runPodLog(&globalFlags{connection: addr}, false, true, &out, &out); err != nil || out.String() != `{"log":"x\n","previous":""}`+"\n" {
		t.Fatalf("%v %q", err, out.String())
	}
}
