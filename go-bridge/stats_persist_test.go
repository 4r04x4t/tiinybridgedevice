package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// useStatsStateDir gives the test its own private state directory and an
// empty quota table, and restores both afterwards.
func useStatsStateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	previousDir := bridgePrivateStateDir
	bridgePrivateStateDir = dir
	quotaMu.Lock()
	previousQuotas := quotaBuckets
	quotaBuckets = map[string]*clientQuotaBucket{}
	quotaMu.Unlock()
	t.Cleanup(func() {
		bridgePrivateStateDir = previousDir
		quotaMu.Lock()
		quotaBuckets = previousQuotas
		quotaMu.Unlock()
	})
	return dir
}

// countStatsWrites counts the writes of the counters file.
func countStatsWrites(t *testing.T) *int {
	t.Helper()
	writes := 0
	previous := writeTokenStatsFile
	writeTokenStatsFile = func(data []byte) error {
		writes++
		return previous(data)
	}
	t.Cleanup(func() { writeTokenStatsFile = previous })
	return &writes
}

// captureStatsLog collects what the bridge logs while the test runs.
func captureStatsLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &buf
}

func statsWithoutDisconnects(s *TokenStats) map[string]any {
	snap := s.SnapshotWithClients()
	delete(snap, "disconnects")
	return snap
}

func TestTokenStatsSaveLoadRoundTrip(t *testing.T) {
	useStatsStateDir(t)
	clock := time.Date(2026, 12, 10, 14, 20, 0, 0, time.UTC)
	stats, _ := fakeStatsClock(clock)
	stats.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	stats.RecordClientUsageFromBytes("claude", []byte(`{"usage":{"prompt_tokens":10,"completion_tokens":20}}`))
	stats.RecordClientCloudUsage("claude", 30, 40)
	stats.RecordTrim()
	stats.RecordSavedTokens(99)
	stats.RecordUpstreamError()
	quotaMu.Lock()
	quotaBuckets["codex"] = &clientQuotaBucket{minuteStart: clock, dayStart: clock.Add(-3 * time.Hour), dayBaseline: 5}
	quotaMu.Unlock()

	stats.SavePersisted("test")
	restored, _ := fakeStatsClock(clock.Add(10 * time.Minute))
	quotaMu.Lock()
	quotaBuckets = map[string]*clientQuotaBucket{}
	quotaMu.Unlock()
	if !restored.LoadPersisted() {
		t.Fatal("the saved counters were not loaded")
	}

	if got, want := statsWithoutDisconnects(restored), statsWithoutDisconnects(stats); !reflect.DeepEqual(got["clients"], want["clients"]) ||
		got["requests_total"] != want["requests_total"] || got["cloud_tokens"] != want["cloud_tokens"] ||
		got["trimmed_requests"] != want["trimmed_requests"] || got["estimated_cloud_tokens_saved"] != want["estimated_cloud_tokens_saved"] {
		t.Fatalf("restored stats = %#v\nwant %#v", got, want)
	}
	for _, rangeName := range []string{usageRangeHours, usageRangeDays} {
		if got, want := restored.UsageHistory(rangeName), stats.UsageHistory(rangeName); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s history differs after a restart:\n got %+v\nwant %+v", rangeName, got[len(got)-1], want[len(want)-1])
		}
	}
	quotaMu.Lock()
	bucket := quotaBuckets["codex"]
	quotaMu.Unlock()
	if bucket == nil || bucket.dayBaseline != 5 || !bucket.dayStart.Equal(clock.Add(-3*time.Hour)) {
		t.Fatalf("quota baseline after a restart = %+v", bucket)
	}
}

func TestTokenStatsLoadIgnoresBadFiles(t *testing.T) {
	valid := func(version int, requests int64) string {
		return fmt.Sprintf(`{"version":%d,"totals":{"requests":%d}}`, version, requests)
	}
	cases := map[string]string{
		"missing":       "",
		"corrupt":       `{"version":1,"totals":`,
		"oversized":     valid(1, 5) + strings.Repeat(" ", tokenStatsMaxFileBytes),
		"old version":   valid(0, 5),
		"newer version": valid(2, 5),
		"negative":      valid(1, -5),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := useStatsStateDir(t)
			if content != "" {
				if err := os.WriteFile(filepath.Join(dir, tokenStatsFileName), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			logged := captureStatsLog(t)
			stats, _ := fakeStatsClock(time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC))
			if stats.LoadPersisted() {
				t.Fatal("a bad counters file was loaded")
			}
			if stats.Snapshot()["requests_total"] != 0 {
				t.Fatalf("counters after a bad file = %v", stats.Snapshot())
			}
			if lines := strings.Count(logged.String(), "\n"); lines != 1 {
				t.Fatalf("logged %d lines, want 1: %q", lines, logged.String())
			}
		})
	}
}

func TestTokenStatsLoadAcceptsTheCurrentVersion(t *testing.T) {
	dir := useStatsStateDir(t)
	raw := `{"version":1,"totals":{"requests":5,"total_tokens":50}}`
	if err := os.WriteFile(filepath.Join(dir, tokenStatsFileName), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	stats, _ := fakeStatsClock(time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC))
	if !stats.LoadPersisted() || stats.Snapshot()["requests_total"] != 5 || stats.Snapshot()["total_tokens"] != 50 {
		t.Fatalf("counters = %v", stats.Snapshot())
	}
}

func TestCloudBudgetAlertIsNotSentAgainAfterARestart(t *testing.T) {
	useStatsStateDir(t)
	t.Setenv("TIINY_CLOUD_DAILY_TOKEN_BUDGET", "100")
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	request.Header.Set("Authorization", "Bearer client-token")
	newBudgetBridge := func() (*Bridge, *[]string) {
		bridge := newRouteTestBridge(t, Config{ClientTokens: "codex=client-token:cloud=true"})
		bridge.tokens.now = func() time.Time { return clock }
		var alerts []string
		bridge.bridgeAlertSink = func(name, message string) { alerts = append(alerts, name) }
		return bridge, &alerts
	}

	first, alerts := newBudgetBridge()
	first.recordCloudUsage(request, 85, 0)
	if len(*alerts) != 1 {
		t.Fatalf("alerts before the restart = %v", *alerts)
	}
	first.tokens.SavePersisted("shutdown")

	clock = clock.Add(2 * time.Hour)
	second, alerts := newBudgetBridge()
	if !second.tokens.LoadPersisted() {
		t.Fatal("the counters were not loaded")
	}
	second.recordCloudUsage(request, 1, 0)
	if len(*alerts) != 0 {
		t.Fatalf("the 80%% alert was sent again after a restart: %v", *alerts)
	}
	second.recordCloudUsage(request, 20, 0)
	if len(*alerts) != 1 || (*alerts)[0] != "cloud-budget-100" {
		t.Fatalf("alerts after crossing 100%% = %v", *alerts)
	}
}

func TestTokenStatsDayChangeWhileDownResetsTheDayCounters(t *testing.T) {
	useStatsStateDir(t)
	stats, _ := fakeStatsClock(time.Date(2026, 12, 10, 23, 30, 0, 0, time.UTC))
	stats.RecordClientUsageFromBytes("claude", []byte(oneRequestUsage))
	stats.RecordClientCloudUsage("claude", 90, 0)
	if got := stats.cloudBudgetThresholds(100); !reflect.DeepEqual(got, []int{80}) {
		t.Fatalf("thresholds before the restart = %v", got)
	}
	stats.SavePersisted("shutdown")

	restored, _ := fakeStatsClock(time.Date(2026, 12, 11, 7, 0, 0, 0, time.UTC))
	if !restored.LoadPersisted() {
		t.Fatal("the counters were not loaded")
	}
	snap := restored.SnapshotWithClients()
	cloud := snap["cloud"].(map[string]any)
	client := snap["clients"].(map[string]ClientUsage)["claude"]
	if cloud["input_tokens"] != int64(0) || client.CloudTotalTokens != 0 || client.TotalTokens != 7 || snap["requests_total"] != int64(1) {
		t.Fatalf("after a day change while down: cloud = %v, client = %+v, requests = %v", cloud, client, snap["requests_total"])
	}
	restored.RecordClientCloudUsage("claude", 85, 0)
	if got := restored.cloudBudgetThresholds(100); !reflect.DeepEqual(got, []int{80}) {
		t.Fatalf("thresholds on the new day = %v, want [80]", got)
	}
}

func TestTokenStatsHourRolloverWritesOnce(t *testing.T) {
	useStatsStateDir(t)
	writes := countStatsWrites(t)
	start := time.Date(2026, 12, 10, 10, 5, 0, 0, time.UTC)
	stats, now := fakeStatsClock(start)
	stats.LoadPersisted()

	stats.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	for _, at := range []string{"10:30", "11:01", "11:30", "11:59"} {
		*now = mustClock(t, at)
		stats.persistOnHourRollover(*now)
	}
	if *writes != 1 {
		t.Fatalf("writes after one hour rollover = %d, want 1", *writes)
	}
	// A quiet hour changes nothing, so the flash is not written.
	*now = mustClock(t, "12:00")
	stats.persistOnHourRollover(*now)
	if *writes != 1 {
		t.Fatalf("writes after a quiet hour = %d, want 1", *writes)
	}
}

func TestTokenStatsWritesAtMost24TimesADay(t *testing.T) {
	useStatsStateDir(t)
	writes := countStatsWrites(t)
	stats, now := fakeStatsClock(time.Date(2026, 12, 10, 0, 0, 30, 0, time.UTC))
	stats.LoadPersisted()
	for minute := 0; minute < 24*60; minute++ {
		*now = time.Date(2026, 12, 10, 0, minute, 30, 0, time.UTC)
		stats.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
		stats.persistOnHourRollover(*now)
	}
	if *writes > 24 || *writes < 23 {
		t.Fatalf("writes in a busy day = %d, want 23 or 24", *writes)
	}
}

func TestTokenStatsAreNotSavedWithAClockBefore2025(t *testing.T) {
	useStatsStateDir(t)
	writes := countStatsWrites(t)
	stats, _ := fakeStatsClock(time.Date(1970, 1, 1, 0, 5, 0, 0, time.UTC))
	stats.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	stats.SavePersisted("shutdown")
	if *writes != 0 {
		t.Fatalf("counters were saved with a clock in 1970 (%d writes)", *writes)
	}
}

func TestTokenStatsPersistLoopSavesAndStopsWithItsContext(t *testing.T) {
	dir := useStatsStateDir(t)
	stats, _ := fakeStatsClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	stats.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		stats.runPersistLoop(ctx, 5*time.Millisecond)
		close(done)
	}()
	waitFor(t, "the counters file", func() bool {
		_, err := os.Stat(filepath.Join(dir, tokenStatsFileName))
		return err == nil
	})
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the persist loop did not stop with its context")
	}
}

func mustClock(t *testing.T, hhmm string) time.Time {
	t.Helper()
	parsed, err := time.Parse("2006-01-02 15:04", "2026-12-10 "+hhmm)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.UTC()
}

func TestTokenStatsFileStaysUnder16KBAndKeepsTheLargestClients(t *testing.T) {
	dir := useStatsStateDir(t)
	stats, now := fakeStatsClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	// Large values make long numbers; sums still fit in an int64.
	huge := int64(1) << 50
	for i := 0; i < maxClientUsageEntries+10; i++ {
		name := fmt.Sprintf("client-%03d-%s", i, strings.Repeat("x", 100))
		usage := fmt.Sprintf(`{"usage":{"prompt_tokens":%d,"completion_tokens":0,"total_tokens":%d}}`, huge+int64(i), huge+int64(i))
		stats.RecordClientUsageFromBytes(name, []byte(usage))
	}
	quotaMu.Lock()
	for i := 0; i < 64; i++ {
		quotaBuckets[fmt.Sprintf("quota-%02d-%s", i, strings.Repeat("q", 60))] = &clientQuotaBucket{dayStart: *now, dayBaseline: huge}
	}
	quotaMu.Unlock()
	for i := 0; i < 24*40; i++ {
		*now = now.Add(time.Hour)
		stats.RecordClientCloudUsage("", huge, huge)
		stats.RecordUpstreamError()
	}

	stats.SavePersisted("test")
	raw, err := os.ReadFile(filepath.Join(dir, tokenStatsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > tokenStatsMaxFileBytes {
		t.Fatalf("counters file is %d bytes, limit %d", len(raw), tokenStatsMaxFileBytes)
	}
	var saved struct {
		Clients []struct {
			Name string `json:"n"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved.Clients) == 0 {
		t.Fatalf("saved clients = %d, err %v", len(saved.Clients), err)
	}
	// Clients 0..255 were recorded (the table holds 256); the largest is 255.
	if !strings.HasPrefix(saved.Clients[0].Name, "client-255-") {
		t.Fatalf("first saved client = %s, want the largest (client-255)", saved.Clients[0].Name[:12])
	}
	restored, _ := fakeStatsClock(*now)
	if !restored.LoadPersisted() {
		t.Fatal("a full counters file was not loaded")
	}
}

func TestTokenStatsLoadKeepsAtMost256Clients(t *testing.T) {
	dir := useStatsStateDir(t)
	var clients []string
	for i := 0; i < maxClientUsageEntries+40; i++ {
		clients = append(clients, fmt.Sprintf(`{"n":"c%d","u":[1,0,0,%d,0,0,0]}`, i, i))
	}
	raw := `{"version":1,"totals":{},"clients":[` + strings.Join(clients, ",") + `]}`
	if len(raw) > tokenStatsMaxFileBytes {
		t.Fatalf("test file too large: %d", len(raw))
	}
	if err := os.WriteFile(filepath.Join(dir, tokenStatsFileName), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	stats, _ := fakeStatsClock(time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC))
	if !stats.LoadPersisted() {
		t.Fatal("not loaded")
	}
	loaded := stats.SnapshotWithClients()["clients"].(map[string]ClientUsage)
	if len(loaded) != maxClientUsageEntries {
		t.Fatalf("clients loaded = %d, want %d", len(loaded), maxClientUsageEntries)
	}
	if _, ok := loaded[fmt.Sprintf("c%d", maxClientUsageEntries+39)]; !ok {
		t.Fatal("the largest client was dropped")
	}
	if _, ok := loaded["c0"]; ok {
		t.Fatal("the smallest client was kept over a larger one")
	}
}
