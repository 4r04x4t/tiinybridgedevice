package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestTelegramVaultQuestionIsARealQueryString(t *testing.T) {
	const question = "what is a&b = c? #1 100%"
	var path, rawQuery, host string
	bridge := newTelegramMediaBridge(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		path, rawQuery, host = req.URL.Path, req.URL.RawQuery, req.Host
		if req.URL.Path == "/kb/query" {
			return telegramHTTPResponse(req, `{"answer":"forty-two"}`), nil
		}
		return telegramStatusResponse(req, http.StatusNotFound, `{"detail":"Not Found"}`), nil
	})})
	capture := &telegramCapture{}

	sendTelegramText(bridge, capture, 7, 7, "/vault "+question)

	if path != "/kb/query" || host != "kb.tiiny.local" {
		t.Fatalf("the Vault was asked at %q (host %q), want /kb/query with a query string", path, host)
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil || values.Get("question") != question || len(values) != 1 {
		t.Fatalf("query = %q, want only question=%q", rawQuery, question)
	}
	if !strings.Contains(capture.all(), "forty-two") {
		t.Fatalf("the answer did not reach the chat: %s", capture.all())
	}
}

func TestTelegramVaultWithoutAQuestionShowsUsage(t *testing.T) {
	bridge := newTelegramMediaBridge(t, tgMediaDevice(nil))
	if reply := bridge.tgVaultQuery(context.Background(), ""); !strings.Contains(reply, "/vault <question>") {
		t.Fatalf("reply = %q", reply)
	}
}

func TestTelegramLogsFilterIsEscaped(t *testing.T) {
	_, _ = globalLogBuf.Write([]byte("logfilter-probe one: probe&level=debug is plain text here\n"))
	_, _ = globalLogBuf.Write([]byte("logfilter-probe two: rate 100%zz of #7 done\n"))
	_, _ = globalLogBuf.Write([]byte("logfilter-probe three: unrelated line\n"))
	cases := map[string]string{
		"probe&level=debug": "logfilter-probe one",
		"100%zz of #7":      "logfilter-probe two",
	}
	for filter, wantLine := range cases {
		t.Run(filter, func(t *testing.T) {
			bridge, _ := newTelegramLocalBridge(t, Config{})
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 7, 7, "/logs "+filter)

			if !strings.Contains(capture.all(), wantLine) {
				t.Fatalf("/logs %s did not find its line: %s", filter, capture.all())
			}
			if strings.Contains(capture.all(), "logfilter-probe three") {
				t.Fatalf("/logs %s was not filtered by the whole text: %s", filter, capture.all())
			}
		})
	}
}

func TestTelegramUseDeviceAcceptsOnlyLocalIPAddresses(t *testing.T) {
	rejected := []string{
		"evil.example.com", "8.8.8.8", "192.168.1.2:8080", "127.0.0.1", "http://192.168.1.2", "192.168.1.2/admin",
		"192.168.1.2 extra", "100.128.0.1", "100.63.255.255", "::1", "2001:db8::1", "0.0.0.0", "192.168.1",
	}
	for _, host := range rejected {
		t.Run("rejects "+host, func(t *testing.T) {
			bridge, _ := newTelegramLocalBridge(t, Config{DeviceIP: "192.168.50.2"})
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 7, 7, "/use_device "+host)

			if got := bridge.activeDeviceURL().Host; got != "192.168.50.2" || bridge.cfg.DeviceIP != "192.168.50.2" {
				t.Fatalf("the device address became %q (%q)", got, bridge.cfg.DeviceIP)
			}
			if !strings.Contains(capture.all(), "private, link-local or CGNAT") {
				t.Fatalf("no translated refusal: %s", capture.all())
			}
		})
	}
	accepted := map[string]string{
		"192.168.1.20": "192.168.1.20", "10.0.0.5": "10.0.0.5", "172.16.3.4": "172.16.3.4",
		"169.254.10.20": "169.254.10.20", "100.64.1.2": "100.64.1.2", "100.127.255.254": "100.127.255.254",
		"fd00::20": "[fd00::20]", "::ffff:192.168.1.30": "192.168.1.30",
	}
	for host, wantHost := range accepted {
		t.Run("accepts "+host, func(t *testing.T) {
			bridge, _ := newTelegramLocalBridge(t, Config{DeviceIP: "192.168.50.2"})
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 7, 7, "/use_device "+host)

			if got := bridge.activeDeviceURL().Host; got != wantHost {
				t.Fatalf("the device address is %q, want %q: %s", got, wantHost, capture.all())
			}
		})
	}
	if hungarian := tr("hu", "telegram.device_ip_rejected", "ip", "x"); !strings.Contains(hungarian, "CGNAT") || hungarian == tr("en", "telegram.device_ip_rejected", "ip", "x") {
		t.Fatalf("Hungarian refusal = %q", hungarian)
	}
}

// tgLoadDevice is a device double for /load: it knows which models are
// installed and running, and starts an installed model when asked.
type tgLoadDevice struct {
	installed []string
	running   []string
	starts    []string
}

func (d *tgLoadDevice) client() *http.Client {
	list := func(names []string) string {
		quoted := make([]string, len(names))
		for i, name := range names {
			quoted[i] = `{"fullname":"` + name + `"}`
		}
		return `{"data":[` + strings.Join(quoted, ",") + `]}`
	}
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		model, isStart := strings.CutSuffix(strings.TrimPrefix(req.URL.Path, "/api/v1/models/"), "/start")
		switch {
		case req.URL.Path == "/api/v1/models/running":
			return telegramHTTPResponse(req, list(d.running)), nil
		case req.URL.Path == "/api/v1/models":
			return telegramHTTPResponse(req, list(d.installed)), nil
		case isStart && strings.Contains(strings.Join(d.installed, "\n"), model):
			d.starts = append(d.starts, model)
			d.running = append(d.running, model)
			return telegramHTTPResponse(req, `{"ok":true}`), nil
		case isStart:
			d.starts = append(d.starts, model)
			return telegramStatusResponse(req, http.StatusNotFound, `{"detail":"model not found"}`), nil
		}
		return telegramHTTPResponse(req, `{"ok":true}`), nil
	})}
}

func TestTelegramLoadReportsTheRealOutcome(t *testing.T) {
	previousPoll := modelPollInterval
	modelPollInterval = 0
	t.Cleanup(func() { modelPollInterval = previousPoll })
	cases := []struct {
		name, command, want, unwanted string
		device                        *tgLoadDevice
		starts                        int
	}{
		{"unknown model", "/load ghost-model", "Could not start model ghost-model", "Model ready",
			&tgLoadDevice{installed: []string{"chat-model"}, running: []string{"chat-model"}}, 1},
		{"unsafe model name", "/load ../sys/reboot", "Could not start model ../sys/reboot", "Model ready",
			&tgLoadDevice{installed: []string{"chat-model"}}, 0},
		{"already running", "/load chat-model", "Model ready: chat-model", "Could not",
			&tgLoadDevice{installed: []string{"chat-model"}, running: []string{"chat-model"}}, 0},
		{"installed and started", "/load second-model", "Model ready: second-model", "Could not",
			&tgLoadDevice{installed: []string{"chat-model", "second-model"}, running: []string{"chat-model"}}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newTelegramMediaBridge(t, tc.device.client())
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 7, 7, tc.command)

			if !strings.Contains(capture.all(), tc.want) || strings.Contains(capture.all(), tc.unwanted) {
				t.Fatalf("%s answered %s, want %q", tc.command, capture.all(), tc.want)
			}
			if len(tc.device.starts) != tc.starts {
				t.Fatalf("start requests = %v, want %d", tc.device.starts, tc.starts)
			}
		})
	}
}

func TestTelegramLoadNeedsADevice(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "7"})
	capture := &telegramCapture{}

	sendTelegramText(bridge, capture, 7, 7, "/load chat-model")

	if strings.Contains(capture.all(), "Model ready") || !strings.Contains(capture.all(), "--device-ip") {
		t.Fatalf("/load without a device answered %s", capture.all())
	}
}
