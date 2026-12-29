package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
)

// profilePod keeps wiring profiles like the firmware: an upload never makes a profile active.
type profilePod struct {
	profiles map[string]string
	active   string
	puts     int
	fail     string // the command to refuse
}

func (p *profilePod) Command(_ context.Context, req map[string]any) (json.RawMessage, error) {
	cmd, _ := req["cmd"].(string)
	if cmd == p.fail {
		return nil, errors.New("refused")
	}
	name, _ := req["name"].(string)
	reply := map[string]any{}
	switch cmd {
	case "wiring_list":
		list := []map[string]any{}
		for n := range p.profiles {
			list = append(list, map[string]any{"name": n, "rev": 4})
		}
		reply["profiles"], reply["default"] = list, nil
		if p.active != "" {
			reply["default"] = p.active
		}
	case "wiring_get":
		reply = map[string]any{"rev": 4, "total": len(p.profiles[name]), "data_b64": base64.RawURLEncoding.EncodeToString([]byte(p.profiles[name]))}
	case "wiring_put":
		want := 0
		if _, ok := p.profiles[name]; ok {
			want = 4
		}
		if req["if_revision"] != want {
			return nil, errors.New("BP0009")
		}
		b, _ := base64.RawURLEncoding.DecodeString(req["data_b64"].(string))
		p.profiles[name], p.puts, reply["rev"] = string(b), p.puts+1, 5
	case "wiring_default":
		p.active, reply["default"] = name, name
	}
	b, _ := json.Marshal(reply)
	return b, nil
}

func TestSaveLaMVOnPod(t *testing.T) {
	ctx := context.Background()
	// A new v4: no profile. Without the activation the voltage would be gone after a restart.
	pod := &profilePod{profiles: map[string]string{}}
	if changed, err := saveLaMVOnPod(ctx, pod, 5000); err != nil || !changed || pod.active != "default" ||
		pod.profiles["default"] != `{"la_mv":5000,"version":2}` {
		t.Fatalf("changed %v err %v pod %+v", changed, err, pod)
	}
	if changed, err := saveLaMVOnPod(ctx, pod, 5000); err != nil || changed || pod.puts != 1 {
		t.Fatalf("again: changed %v err %v puts %d", changed, err, pod.puts)
	}
	// An active profile keeps its other fields.
	pod = &profilePod{profiles: map[string]string{"k66": `{"version":2,"uart_rx":5,"la_mv":1800}`}, active: "k66"}
	if changed, err := saveLaMVOnPod(ctx, pod, 3300); err != nil || !changed || pod.profiles["k66"] != `{"la_mv":3300,"uart_rx":5,"version":2}` {
		t.Fatalf("changed %v err %v pod %+v", changed, err, pod)
	}
	// Profiles, none active: the user picks; nothing is written or activated.
	pod = &profilePod{profiles: map[string]string{"k66": `{"version":2}`}}
	if _, err := saveLaMVOnPod(ctx, pod, 3300); err == nil || !strings.Contains(err.Error(), "none is active") || pod.puts != 0 || pod.active != "" {
		t.Fatalf("err %v pod %+v", err, pod)
	}
	pod = &profilePod{profiles: map[string]string{}, fail: "wiring_default"}
	if changed, err := saveLaMVOnPod(ctx, pod, 3300); err == nil || changed {
		t.Fatal("a profile that was not made active is not saved")
	}
}

func TestSetupSavesTheVoltageOnThePodWhenTheCloudCannot(t *testing.T) {
	for _, c := range []struct {
		device        string
		cloud, onPod  error
		calls, where  string
		wantErr, want bool
	}{
		{device: "", calls: "save-on-pod", want: true},
		{device: "dev-1", calls: "save-profile", where: " on embeddedci.com", want: true},
		{device: "dev-1", cloud: errors.New("409"), calls: "save-profile,save-on-pod", want: true},
		{device: "dev-1", cloud: errors.New("409"), onPod: errors.New("busy"), calls: "save-profile,save-on-pod", wantErr: true},
	} {
		env := &fakeSetupEnv{saveErr: c.cloud, podSaveErr: c.onPod}
		where, changed, err := saveSetupLaMV(env, c.device, "10.0.0.5:8080", 3300)
		if strings.Join(env.calls, ",") != c.calls || where != c.where || changed != c.want || (err != nil) != c.wantErr {
			t.Errorf("%+v: calls %v where %q changed %v err %v", c, env.calls, where, changed, err)
		}
	}
}

func TestUSBConnectionNamesThePodOnlyWhenSeveral(t *testing.T) {
	p := serialconsole.SerialPod{ShortID: "a1b2c3"}
	if usbPodName(p) != "benchpod-a1b2c3" || usbConnectionFor(p, 1) != "usb" || usbConnectionFor(p, 2) != "usb:benchpod-a1b2c3" {
		t.Error(usbPodName(p), usbConnectionFor(p, 1), usbConnectionFor(p, 2))
	}
	if usbPodName(serialconsole.SerialPod{}) != "-" || usbConnectionFor(serialconsole.SerialPod{}, 2) != "usb" {
		t.Error("a pod without an identity")
	}
}
