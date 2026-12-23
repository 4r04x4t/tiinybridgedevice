package main

import (
	"testing"
	"time"
)

func TestIsModelRunningVariants(t *testing.T) {
	const target = "orcarouter/Qwen4-35B-A3B-Uncensored"
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "exact id with running status",
			raw:  `{"data":[{"id":"orcarouter/Qwen4-35B-A3B-Uncensored","status":"running"}]}`,
			want: true,
		},
		{
			name: "basename only when target has owner prefix",
			raw:  `{"running":[{"name":"Qwen4-35B-A3B-Uncensored","status":"running"}]}`,
			want: true,
		},
		{
			name: "loaded status accepted",
			raw:  `{"data":[{"fullname":"orcarouter/Qwen4-35B-A3B-Uncensored","status":"loaded"}]}`,
			want: true,
		},
		{
			name: "stopped status rejected",
			raw:  `{"data":[{"id":"orcarouter/Qwen4-35B-A3B-Uncensored","status":"stopped"}]}`,
			want: false,
		},
		{
			name: "id only under pending rejected",
			raw:  `{"running":[],"pending":["orcarouter/Qwen4-35B-A3B-Uncensored"]}`,
			want: false,
		},
		{
			name: "different owner with same basename rejected",
			raw:  `{"data":[{"id":"other/Qwen4-35B-A3B-Uncensored","status":"running"}]}`,
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isModelRunning([]byte(tc.raw), target); got != tc.want {
				t.Fatalf("isModelRunning(%s, %q) = %v, want %v", tc.raw, target, got, tc.want)
			}
		})
	}
}

func TestRecordPinResultQuickRecoveryBackoff(t *testing.T) {
	b := newRouteTestBridge(t, Config{})
	target := "orcarouter/Qwen4-35B-A3B-Uncensored"
	runningRaw := []byte(`{"running":["Qwen4-35B-A3B-Uncensored"]}`)
	before := time.Now()

	for i := 0; i < 3; i++ {
		b.recordPinResult(target, before.Format(time.RFC3339), false, 200, []byte(`{"ok":true}`), nil, runningRaw)
	}

	b.state.mu.RLock()
	retry := b.state.pinRetry
	stats := b.state.watchdog
	b.state.mu.RUnlock()

	if retry.quickRecoveries != 3 {
		t.Fatalf("quickRecoveries = %d, want 3", retry.quickRecoveries)
	}
	if retry.nextAttempt.Before(before.Add(9 * time.Minute)) {
		t.Fatalf("nextAttempt = %v, want >= %v", retry.nextAttempt, before.Add(9*time.Minute))
	}
	if stats.LastError == "" {
		t.Fatalf("expected LastError to be set on quick recovery backoff")
	}

	b.markPinnedModelRunning(target, time.Now().Format(time.RFC3339))
	b.state.mu.RLock()
	resetQuick := b.state.pinRetry.quickRecoveries
	b.state.mu.RUnlock()
	if resetQuick != 0 {
		t.Fatalf("expected quickRecoveries to reset to 0, got %d", resetQuick)
	}
}

func TestModelIsPending(t *testing.T) {
	const target = "orcarouter/Qwen4-35B-A3B-Uncensored"
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "real pending payload",
			raw:  `{"running":[],"pending":["orcarouter/Qwen4-35B-A3B-Uncensored"],"instances":{"running":[],"pending":[{"model_id":"orcarouter/Qwen4-35B-A3B-Uncensored","status":"loading"}]}}`,
			want: true,
		},
		{
			name: "instances pending only",
			raw:  `{"running":[],"pending":[],"instances":{"running":[],"pending":[{"fullname":"orcarouter/Qwen4-35B-A3B-Uncensored","status":"loading"}]}}`,
			want: true,
		},
		{
			name: "empty running and pending",
			raw:  `{"object":"list","running":[],"pending":[],"instances":{"running":[],"pending":[]}}`,
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := modelIsPending([]byte(tc.raw), target); got != tc.want {
				t.Fatalf("modelIsPending(%s, %q) = %v, want %v", tc.raw, target, got, tc.want)
			}
		})
	}
}
