package main

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The router has one 400 MHz core and little page cache, so one WebUI
// refresh must not fire six or seven requests at once, and must not set the
// router clock on every refresh: only when /health says the clock is not
// sane, and at most once per page load.
func TestWebUIRefreshLoadsTheRouterGently(t *testing.T) {
	page := servedWebUI(t)
	run := webuiFunction(t, page, "runRefresh")
	if strings.Contains(run, "/router/time") {
		t.Error("runRefresh posts /router/time itself; it must go through syncRouterClockOnce")
	}
	if !strings.Contains(run, "syncRouterClockOnce(") || !strings.Contains(run, "await refreshHealth()") {
		t.Error("runRefresh must wait for /health and then call syncRouterClockOnce")
	}
	if !strings.Contains(run, "await runInPairs([") {
		t.Error("runRefresh must run the other panel requests two at a time with runInPairs")
	}
	if !strings.Contains(page, "const REFRESH_PARALLEL = 2;") {
		t.Error("the refresh parallelism is not 2")
	}
	pairs := webuiFunction(t, page, "runInPairs")
	if !strings.Contains(pairs, "i += REFRESH_PARALLEL") || !strings.Contains(pairs, "await Promise.allSettled(") {
		t.Error("runInPairs does not wait for each group of REFRESH_PARALLEL requests")
	}
	sync := webuiFunction(t, page, "syncRouterClockOnce")
	for _, want := range []string{"clockSyncSent", "clock_sane !== false", "kioskMode", "clockSyncSent = true;", "api('/router/time'"} {
		if !strings.Contains(sync, want) {
			t.Errorf("syncRouterClockOnce lacks %q", want)
		}
	}
	if strings.Count(page, "api('/router/time'") != 1 {
		t.Error("/router/time is posted from more than one place")
	}
	health := webuiFunction(t, page, "refreshHealth")
	if !strings.Contains(health, "return h;") {
		t.Error("refreshHealth must return the /health reply for the clock check")
	}
}

// No timer may poll the router more often than every 30 s.
func TestWebUITimersPollAtMostEvery30Seconds(t *testing.T) {
	page := servedWebUI(t)
	consts := map[string]int{}
	for _, m := range regexp.MustCompile(`const ([A-Z_]+_MS) = (\d+);`).FindAllStringSubmatch(page, -1) {
		consts[m[1]], _ = strconv.Atoi(m[2])
	}
	calls := regexp.MustCompile(`setInterval\([^,]+,\s*([A-Za-z0-9_]+)\)`).FindAllStringSubmatch(page, -1)
	if len(calls) != strings.Count(page, "setInterval(") {
		t.Fatal("a setInterval call has an interval this test cannot read")
	}
	for _, m := range calls {
		ms, err := strconv.Atoi(m[1])
		if err != nil {
			ms = consts[m[1]]
		}
		if ms < 30000 {
			t.Errorf("setInterval with %s (%d ms) polls more often than every 30 s", m[1], ms)
		}
	}
}
