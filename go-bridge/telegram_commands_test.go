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
