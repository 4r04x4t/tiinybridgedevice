package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type WatchdogStats struct {
	PinnedModel  string `json:"pinned_model,omitempty"`
	IsLoaded     bool   `json:"is_loaded"`
	LastCheck    string `json:"last_check,omitempty"`
	Recoveries   int64  `json:"recoveries"`
	LastRecovery string `json:"last_recovery,omitempty"`
	LastError    string `json:"last_error,omitempty"`
}

type TransportState struct {
	mu               sync.RWMutex
	activeTransport  string // "usb" | "wifi" | "default"
	pinnedTransport  string // "auto" | "usb" | "wifi"
	usbReachable     bool
	wifiReachable    bool
	usbFailStreak    int
	usbSuccessStreak int
	lastSwitchAt     time.Time
	switchCount      int64
	npuBusy          bool
	lastInferenceAt  time.Time
	devices          []DiscoveredDevice
	dataState        string    // last state of the data disk the device reported
	dataStateStale   bool      // the device has not answered since
	dataUnlockingAt  time.Time // when the disk was first seen unlocking
	// Device events for the agent event triggers (deviceEventLocked).
	deviceSeen      bool
	deviceDown      bool
	downProbes      int
	deviceIncidents int64
	watchdog        WatchdogStats
	modelMu         sync.Mutex
	pinRetry        pinRetryState
	modelAlias      modelAliasCache // guarded by modelMu
}

// acquireInferenceSlot serializes NPU inference requests so concurrent clients never collide on Tiiny.
func (b *Bridge) acquireInferenceSlot(ctx context.Context) (func(), bool) {
	if b.npuSem == nil {
		return func() {}, true
	}
	if ctx.Err() != nil {
		return func() {}, false // a caller that already gave up must not take the slot
	}
	select {
	case b.npuSem <- struct{}{}:
	default:
		log.Printf("[queue] NPU busy; waiting for active request to finish...")
		select {
		case b.npuSem <- struct{}{}:
		case <-ctx.Done():
			return func() {}, false
		}
	}
	b.state.mu.Lock()
	b.state.npuBusy = true
	b.state.lastInferenceAt = time.Now()
	b.state.mu.Unlock()
	return func() {
		b.state.mu.Lock()
		b.state.npuBusy = false
		b.state.lastInferenceAt = time.Now()
		b.state.mu.Unlock()
		b.heap.afterRequest() // before the next request adds to it
		<-b.npuSem
	}, true
}

func (b *Bridge) probeDeviceURL(ctx context.Context, u *url.URL) bool {
	if u == nil {
		return false
	}
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, joinUpstreamURL(u, "/v1/models", ""), nil)
	if err != nil {
		return false
	}
	req.Host = b.openaiURL.Host
	if tok := b.auth.Get(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return false
	}
	drainAndClose(resp.Body)
	return resp.StatusCode < 500
}

// autoSelectUSBDevice adopts a trusted USB Tiiny found by discovery and reports
// whether one was found. Finding the device already in use again (its /v1/models
// probe failed, its metadata answered) is not logged: on a busy router that
// happened on every monitor tick.
func (b *Bridge) autoSelectUSBDevice(ctx context.Context, current *url.URL) bool {
	dev, ok := pickAutoSelectableDevice(b.discoverTiinyDevices(ctx))
	if !ok || b.applyDiscoveredDevice(dev.IP, dev.Transport) != nil {
		return false
	}
	if current == nil || current.Host != dev.IP {
		log.Printf("[discover] auto-selected Tiiny %s (%s) at %s", dev.DeviceName, dev.DeviceID, dev.IP)
	}
	return true
}

func (b *Bridge) refreshTransport(ctx context.Context) {
	b.state.mu.RLock()
	devURL, wifiURL := b.deviceURL, b.wifiURL
	b.state.mu.RUnlock()

	usbOK := b.probeDeviceURL(ctx, devURL)
	wifiOK := b.probeDeviceURL(ctx, wifiURL)

	// If the primary USB link is unreachable, look for the Tiiny again. Only a
	// trusted address (the configured one or a directly connected USB /30 peer)
	// is adopted automatically: every later request carries the device token,
	// so a host that merely answered the LAN broadcast must never be chosen
	// without the admin selecting it.
	if !usbOK {
		usbOK = b.autoSelectUSBDevice(ctx, devURL)
	}

	event, detail, incident := b.applyTransportProbe(usbOK, wifiOK)
	if event != "" {
		b.emitBridgeEvent(event, detail, incident) // after the unlock: it reads the state too
	}
}

// applyTransportProbe records one probe result, picks the active transport
// and returns the device event the result causes, if any.
func (b *Bridge) applyTransportProbe(usbOK, wifiOK bool) (event, detail, incident string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.state.usbReachable = usbOK
	b.state.wifiReachable = wifiOK
	if usbOK {
		b.state.usbFailStreak = 0
		b.state.usbSuccessStreak++
	} else {
		b.state.usbSuccessStreak = 0
		b.state.usbFailStreak++
	}

	prev := b.state.activeTransport
	next := b.nextTransportLocked(usbOK, wifiOK, prev)
	if next != prev && prev != "" && prev != "default" {
		b.state.lastSwitchAt = time.Now()
		b.state.switchCount++
		logEvent("warn", "transport", "failover switch", map[string]any{"from": prev, "to": next})
	}
	b.state.activeTransport = next
	return b.state.deviceEventLocked(usbOK || wifiOK, prev, next)
}

func (b *Bridge) nextTransportLocked(usbOK, wifiOK bool, prev string) string {
	switch b.state.pinnedTransport {
	case "usb":
		if b.deviceURL != nil {
			return "usb"
		}
		return prev
	case "wifi":
		if b.wifiURL != nil {
			return "wifi"
		}
		return prev
	}
	switch {
	case prev == "" || prev == "default":
		return firstTransport(usbOK, wifiOK, b.deviceURL != nil, b.wifiURL != nil)
	case prev == "usb":
		// Hysteresis: switch to Wi-Fi only after 3 consecutive USB failures.
		if !usbOK && wifiOK && b.state.usbFailStreak >= 3 {
			return "wifi"
		}
	case prev == "wifi":
		// Failback to USB only after 5 consecutive USB successes and 60s dwell.
		if usbOK && b.state.usbSuccessStreak >= 5 && (b.state.lastSwitchAt.IsZero() || time.Since(b.state.lastSwitchAt) >= 60*time.Second) {
			return "usb"
		}
	}
	return prev
}

func firstTransport(usbOK, wifiOK, hasUSB, hasWifi bool) string {
	switch {
	case usbOK:
		return "usb"
	case wifiOK:
		return "wifi"
	case hasUSB:
		return "usb"
	case hasWifi:
		return "wifi"
	}
	return "default"
}

// deviceDownProbes is how many probes in a row must fail on every link before
// the device counts as down, so one lost probe does not start an agent run.
const deviceDownProbes = 3

// deviceEventLocked turns a probe result into a device event for the agent
// event triggers: device_down when the device stops answering on every link
// or the bridge fails over from USB to Wi-Fi, device_up when it answers again
// or fails back to USB. Nothing is reported before the device was seen once,
// so a slow boot is not an incident. incident names the occurrence.
func (s *TransportState) deviceEventLocked(reachable bool, prev, next string) (event, detail, incident string) {
	if reachable {
		s.downProbes = 0
	} else {
		s.downProbes++
	}
	switch {
	case reachable && !s.deviceSeen:
		s.deviceSeen = true
	case !reachable && s.deviceSeen && !s.deviceDown && s.downProbes >= deviceDownProbes:
		s.deviceDown = true
		s.deviceIncidents++
		return "device_down", fmt.Sprintf("the device did not answer on any link %d times in a row", s.downProbes), fmt.Sprintf("device-%d-down", s.deviceIncidents)
	case reachable && s.deviceDown:
		s.deviceDown = false
		return "device_up", "the device answers again on " + next, fmt.Sprintf("device-%d-up", s.deviceIncidents)
	case prev == "usb" && next == "wifi":
		s.deviceIncidents++
		return "device_down", "the USB link failed; switched to Wi-Fi", fmt.Sprintf("device-%d-down", s.deviceIncidents)
	case prev == "wifi" && next == "usb":
		return "device_up", "the USB link works again; switched back from Wi-Fi", fmt.Sprintf("device-%d-up", s.deviceIncidents)
	}
	return "", "", ""
}

func (b *Bridge) handleRouterTransport(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		b.state.mu.RLock()
		defer b.state.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"active_transport": b.state.activeTransport,
			"pinned_transport": b.state.pinnedTransport,
			"usb_reachable":    b.state.usbReachable,
			"wifi_reachable":   b.state.wifiReachable,
			"switch_count":     b.state.switchCount,
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Transport string `json:"transport"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	t := strings.ToLower(strings.TrimSpace(body.Transport))
	if t != "auto" && t != "usb" && t != "wifi" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "transport must be auto|usb|wifi"})
		return
	}
	b.state.mu.Lock()
	if t == "auto" {
		b.state.pinnedTransport = ""
	} else {
		b.state.pinnedTransport = t
		b.state.activeTransport = t
	}
	b.state.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"pinned_transport": t})
}

func (b *Bridge) activeDeviceURL() *url.URL {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	active := b.state.activeTransport

	if active == "wifi" && b.wifiURL != nil {
		return b.wifiURL
	}
	if b.deviceURL != nil {
		return b.deviceURL
	}
	if b.wifiURL != nil {
		return b.wifiURL
	}
	return nil
}

func (b *Bridge) startMonitorLoop(ctx context.Context) {
	interval := b.cfg.PinInterval
	if interval <= 0 {
		interval = 20 * time.Second
	}

	b.refreshTransport(ctx)
	if b.getPinnedModel() != "" {
		b.checkAndPinModel(ctx)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.agentSchedulerTick(time.Now()) // never waits; a minute is checked once
			b.refreshTransport(ctx)
			renewAutoTLSIfDue(time.Now())
			if b.getPinnedModel() != "" {
				b.checkAndPinModel(ctx)
			} else {
				b.checkIdleUnload(ctx)
			}
		}
	}
}

func (b *Bridge) checkIdleUnload(ctx context.Context) {
	if b.cfg.IdleUnloadMinutes <= 0 {
		return
	}
	b.state.mu.RLock()
	busy := b.state.npuBusy
	last := b.state.lastInferenceAt
	b.state.mu.RUnlock()
	if busy || last.IsZero() || time.Since(last) < time.Duration(b.cfg.IdleUnloadMinutes)*time.Minute {
		return
	}
	base := b.activeDeviceURL()
	if base == nil {
		return
	}
	c, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/models/running", base.Host, nil)
	if err != nil || c >= 400 || !strings.Contains(string(raw), `"id"`) {
		return
	}
	log.Printf("[idle] no inference for %dm; unloading NPU models to cool Tiiny & quiet fan...", b.cfg.IdleUnloadMinutes)
	_, _, _ = b.callDevice(ctx, base, http.MethodPost, "/api/v1/models/unload_all", base.Host, []byte("{}"))
	b.state.mu.Lock()
	b.state.lastInferenceAt = time.Time{}
	b.state.mu.Unlock()
}

func (b *Bridge) getPinnedModel() string {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return b.cfg.PinnedModel
}

// SetPinnedModel updates the runtime pinned model and triggers an immediate check if non-empty.
func (b *Bridge) SetPinnedModel(model string) {
	b.state.mu.Lock()
	b.cfg.PinnedModel = strings.TrimSpace(model)
	b.state.pinRetry.startID = "" // an unconfirmed start belongs to the old pin
	b.state.watchdog.PinnedModel = b.cfg.PinnedModel
	if b.cfg.PinnedModel == "" {
		b.state.watchdog.IsLoaded = false
		b.state.watchdog.LastError = ""
	}
	b.state.mu.Unlock()
	if strings.TrimSpace(model) != "" {
		b.goSafe("pinned-model-check", func() {
			b.checkAndPinModel(context.Background())
		})
	}
}

// Pauses used while swapping models; variables so tests can shorten them.
var (
	modelSwapPause    = 2 * time.Second
	modelPollInterval = 1500 * time.Millisecond
)

// pinRetryState paces the pinned-model watchdog. A model that cannot start
// (not installed, device out of memory, device rebooting) used to be started
// again on every tick forever, with an unload_all each time.
type pinRetryState struct {
	target          string // model the counters belong to
	failures        int    // consecutive failed recoveries
	forcedReloads   int    // consecutive unload_all attempts without a recovery
	nextAttempt     time.Time
	quickRecoveries int       // consecutive fast recoveries (< pinQuickWindow)
	lastSuccess     time.Time // timestamp of the last recovery success
	lastDiagLog     time.Time // rate-limit diagnostic log of /running payload

	// An accepted start is confirmed by the next regular checks, never by
	// waiting for it: the check holds modelMu, which every request needs.
	startID     string    // model id of an accepted start not confirmed yet
	startForced bool      // unload_all was sent for that start
	sawPending  bool      // the device listed the model as loading
	verifyUntil time.Time // the start counts as failed after this
}

// Variables so tests can shorten them.
var (
	pinRetryBase          = 20 * time.Second
	pinRetryMax           = 10 * time.Minute
	pinForceAfterFailures = 3 // plain starts that must fail in a row before unload_all is tried
	pinMaxForcedReloads   = 3 // unload_all attempts in a row before the watchdog stops forcing
	// pinSwapMinTime is the time a swap (unload_all, pause, start) needs. A
	// caller with less time left (a health repair) never starts one: its
	// deadline could fall between the unload and the start.
	pinSwapMinTime        = 30 * time.Second
	pinQuickWindow        = 2 * time.Minute
	pinMaxQuickRecoveries = 3
	pinQuickBackoff       = 10 * time.Minute
	pinDiagLogInterval    = time.Hour
	pinStartVerifyMax     = 90 * time.Second // time an accepted start has to get the model running
)

// pinRetryDelay is the wait after the given number of consecutive failures:
// it doubles each time and stops growing at pinRetryMax.
func pinRetryDelay(failures int) time.Duration {
	delay := pinRetryBase
	for i := 1; i < failures && delay < pinRetryMax; i++ {
		delay *= 2
	}
	if delay > pinRetryMax {
		return pinRetryMax
	}
	return delay
}

// pinStartPlan reports whether a start may be attempted now and whether a
// failed start may be followed by unload_all. Counters of another model are
// dropped first.
func (b *Bridge) pinStartPlan(target string, now time.Time) (attempt, force bool) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	retry := &b.state.pinRetry
	if retry.target != target {
		*retry = pinRetryState{target: target}
	}
	attempt = !now.Before(retry.nextAttempt)
	force = b.cfg.PinForceReload && retry.failures+1 >= pinForceAfterFailures && retry.forcedReloads < pinMaxForcedReloads
	return attempt, force
}

func (b *Bridge) pinWatchdogMustWait() bool {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return b.state.npuBusy
}

func (b *Bridge) checkAndPinModel(ctx context.Context) {
	pinned := b.getPinnedModel()
	if pinned == "" {
		return
	}
	base := b.activeDeviceURL()
	if base == nil {
		b.setWatchdogError("no device IP configured (--device-ip or --wifi-ip)")
		return
	}
	// Starting or unloading models under a request that is being served, or
	// in the middle of a model swap, would break that request.
	if b.pinWatchdogMustWait() || !b.state.modelMu.TryLock() {
		return
	}
	defer b.state.modelMu.Unlock()

	nowStr := time.Now().Format(time.RFC3339)
	running := pinned
	if target, ok := b.cachedModelAlias(pinned); ok {
		running = target
	}
	code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/models/running", base.Host, nil)
	if err != nil || code >= 400 {
		problem := fmt.Sprintf("running check failed: http=%d err=%v", code, err)
		if detail := b.closedDiskDetail(code); err == nil && detail != "" {
			problem = detail
		}
		b.setWatchdogStatus(false, nowStr, problem)
		return
	}
	if isModelRunning(raw, running) || b.unconfirmedStartRuns(pinned, raw) {
		b.notePinnedModelUp(pinned, nowStr, raw)
		return
	}
	if b.pinStartStillLoading(pinned, nowStr, raw, time.Now()) {
		return
	}
	attempt, force := b.pinStartPlan(pinned, time.Now())
	if attempt {
		b.recoverPinnedModel(ctx, base, pinned, nowStr, force)
	}
}

// recoverPinnedModel starts the pinned model by the id the device lists for
// it (an alias such as "default" is started by the model it stands for). A
// name the device's lists were read without finding is never started and
// never leads to unload_all. When a list cannot be read the start is still
// tried, as before.
func (b *Bridge) recoverPinnedModel(ctx context.Context, base *url.URL, pinned, nowStr string, force bool) {
	lookup := b.lookupDeviceModel(ctx, base, pinned)
	if lookup.target == "" && lookup.readable {
		b.recordPinNotInstalled(pinned, nowStr)
		return
	}
	startID := pinned
	if lookup.target != "" && lookup.target != pinned && isSafeDeviceModelName(lookup.target) {
		b.rememberModelAlias(pinned, lookup.target)
		startID = lookup.target
		if b.deviceModelIsRunning(ctx, base, startID) {
			b.markPinnedModelRunning(pinned, nowStr)
			return
		}
	}
	sCode, sRaw, forced, sErr := b.startPinnedModel(ctx, base, startID, force)
	if sErr != nil || sCode >= http.StatusBadRequest {
		b.recordPinResult(pinned, nowStr, forced, sCode, sRaw, sErr, nil)
		return
	}
	b.recordPinStartAccepted(pinned, startID, nowStr, forced)
	// A small model may be up already; a big one is confirmed by later checks.
	if code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/models/running", base.Host, nil); err == nil && code < http.StatusBadRequest && isModelRunning(raw, startID) {
		b.notePinnedModelUp(pinned, nowStr, raw)
	}
}

// recordPinStartAccepted remembers a start the device accepted. Loading a big
// model takes minutes, and waiting for it here would hold modelMu, so every
// request that needs a model would wait too, and so would the failover probe
// that runs in the same loop. The next checks confirm the start instead.
func (b *Bridge) recordPinStartAccepted(pinned, startID, nowStr string, forced bool) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	stats, retry := &b.state.watchdog, &b.state.pinRetry
	retry.startID, retry.startForced, retry.sawPending = startID, forced, false
	retry.verifyUntil = time.Now().Add(pinStartVerifyMax)
	stats.PinnedModel = pinned
	stats.LastCheck = nowStr
	stats.IsLoaded = false
	stats.LastError = pinLoadingStatus
}

// pinLoadingStatus is the watchdog status between an accepted start and the
// check that finds the model running.
const pinLoadingStatus = "start accepted; the model is still loading"

// unconfirmedStartRuns reports whether raw lists the model of an accepted
// start that is not confirmed yet.
func (b *Bridge) unconfirmedStartRuns(pinned string, raw []byte) bool {
	b.state.mu.RLock()
	retry := b.state.pinRetry
	b.state.mu.RUnlock()
	return retry.target == pinned && retry.startID != "" && isModelRunning(raw, retry.startID)
}

// notePinnedModelUp records that the pinned model runs: as a recovery when it
// confirms a start of the watchdog, else as the normal state.
func (b *Bridge) notePinnedModelUp(pinned, nowStr string, raw []byte) {
	b.state.mu.RLock()
	retry := b.state.pinRetry
	b.state.mu.RUnlock()
	if retry.target != pinned || retry.startID == "" {
		b.markPinnedModelRunning(pinned, nowStr)
		return
	}
	b.recordPinResult(pinned, nowStr, retry.startForced, http.StatusOK, nil, nil, raw)
}

// pinStartStillLoading handles a check that does not find the model of an
// accepted start running. It returns true while the model may still come up.
// A model that was loading and is gone, or is not up in time, is recorded as
// a failed start.
func (b *Bridge) pinStartStillLoading(pinned, nowStr string, raw []byte, now time.Time) bool {
	b.state.mu.Lock()
	retry := &b.state.pinRetry
	if retry.target != pinned || retry.startID == "" {
		b.state.mu.Unlock()
		return false
	}
	pending := modelIsPending(raw, retry.startID)
	dropped := retry.sawPending && !pending
	retry.sawPending = retry.sawPending || pending
	forced := retry.startForced
	if !dropped && now.Before(retry.verifyUntil) {
		b.state.watchdog.LastCheck = nowStr
		b.state.mu.Unlock()
		return true
	}
	retry.startID = ""
	b.state.mu.Unlock()
	snippet := strings.TrimSpace(string(raw))
	if len(snippet) > 200 {
		snippet = snippet[:200]
	}
	err := fmt.Errorf("device accepted start but model did not stay loaded (likely insufficient Tiiny RAM); last /running=%s", snippet)
	b.recordPinResult(pinned, nowStr, forced, http.StatusOK, nil, err, raw)
	return false
}

func (b *Bridge) markPinnedModelRunning(pinned, nowStr string) {
	b.state.mu.Lock()
	b.state.pinRetry = pinRetryState{target: pinned}
	b.state.mu.Unlock()
	b.setWatchdogStatus(true, nowStr, "")
}

// recordPinNotInstalled backs off like a failed start, without counting a
// forced reload, and says why in the watchdog status.
func (b *Bridge) recordPinNotInstalled(pinned, nowStr string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	stats, retry := &b.state.watchdog, &b.state.pinRetry
	retry.failures++
	wait := pinRetryDelay(retry.failures)
	retry.nextAttempt = time.Now().Add(wait)
	stats.PinnedModel = pinned
	stats.LastCheck = nowStr
	stats.IsLoaded = false
	stats.LastError = fmt.Sprintf("pinned model %q is not installed on the device", pinned)
	log.Printf("[watchdog] %s; not unloading other models (next check in %s)", stats.LastError, wait)
}

// startPinnedModel starts the model and, when allowed and when a swap could
// help and ctx leaves time for the swap, retries once after unload_all.
// forced reports whether unload_all was sent.
func (b *Bridge) startPinnedModel(ctx context.Context, base *url.URL, target string, force bool) (code int, raw []byte, forced bool, err error) {
	log.Printf("[watchdog] pinned model %q is NOT running; starting it...", target)
	startPath := fmt.Sprintf("/api/v1/models/%s/start", target)
	code, raw, err = b.callDevice(ctx, base, http.MethodPost, startPath, base.Host, []byte("{}"))
	if (err == nil && code < 400) || !force || !swapCanFixModelStart(code, err) || !hasTimeForSwap(ctx) {
		return code, raw, false, err
	}
	log.Printf("[watchdog] start failed (http=%d err=%v); forcing unload_all -> start...", code, err)
	_, _, _ = b.callDevice(ctx, base, http.MethodPost, "/api/v1/models/unload_all", base.Host, []byte("{}"))
	select {
	case <-ctx.Done():
		return code, raw, true, ctx.Err()
	case <-time.After(modelSwapPause):
	}
	code, raw, err = b.callDevice(ctx, base, http.MethodPost, startPath, base.Host, []byte("{}"))
	return code, raw, true, err
}

func (b *Bridge) recordPinResult(target, nowStr string, forced bool, sCode int, sRaw []byte, sErr error, runningRaw []byte) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	stats, retry := &b.state.watchdog, &b.state.pinRetry
	stats.PinnedModel = target
	stats.LastCheck = nowStr
	if sErr == nil && sCode < 400 {
		now := time.Now()
		quick := 1
		if !retry.lastSuccess.IsZero() && now.Sub(retry.lastSuccess) <= pinQuickWindow {
			quick = retry.quickRecoveries + 1
		}
		*retry = pinRetryState{
			target:          target,
			quickRecoveries: quick,
			lastSuccess:     now,
			lastDiagLog:     retry.lastDiagLog,
		}
		stats.IsLoaded = true
		stats.Recoveries++
		stats.LastRecovery = nowStr
		stats.LastError = ""
		log.Printf("[watchdog] recovered pinned model %q (total recoveries=%d)", target, stats.Recoveries)
		applyQuickRecoveryBackoff(retry, stats, target, now, runningRaw)
		return
	}
	retry.failures++
	if forced {
		retry.forcedReloads++
	}
	wait := pinRetryDelay(retry.failures)
	retry.nextAttempt = time.Now().Add(wait)
	stats.IsLoaded = false
	stats.LastError = fmt.Sprintf("start failed: http=%d err=%v body=%s", sCode, sErr, strings.TrimSpace(string(sRaw)))
	log.Printf("[watchdog] recovery FAILED for %q (%d in a row, next try in %s): %s", target, retry.failures, wait, stats.LastError)
	if forced && retry.forcedReloads == pinMaxForcedReloads {
		log.Printf("[watchdog] %d forced reloads did not help; no more unload_all until %q starts again", pinMaxForcedReloads, target)
	}
}

func applyQuickRecoveryBackoff(retry *pinRetryState, stats *WatchdogStats, target string, now time.Time, runningRaw []byte) {
	if retry.quickRecoveries < pinMaxQuickRecoveries {
		return
	}
	retry.nextAttempt = now.Add(pinQuickBackoff)
	stats.LastError = "running check disagrees with device start result; backing off"
	if retry.lastDiagLog.IsZero() || now.Sub(retry.lastDiagLog) >= pinDiagLogInterval {
		retry.lastDiagLog = now
		snippet := strings.TrimSpace(string(runningRaw))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		log.Printf("[watchdog] %s for %q (%d quick recoveries; next try in %s); last /running=%s",
			stats.LastError, target, retry.quickRecoveries, pinQuickBackoff, snippet)
	}
}

func (b *Bridge) setWatchdogError(msg string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.state.watchdog.PinnedModel = b.cfg.PinnedModel
	b.state.watchdog.LastCheck = time.Now().Format(time.RFC3339)
	b.state.watchdog.IsLoaded = false
	b.state.watchdog.LastError = msg
}

func (b *Bridge) setWatchdogStatus(loaded bool, checkTime, errMsg string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.state.watchdog.PinnedModel = b.cfg.PinnedModel
	b.state.watchdog.LastCheck = checkTime
	b.state.watchdog.IsLoaded = loaded
	b.state.watchdog.LastError = errMsg
}

var runningStatuses = map[string]bool{
	"running": true,
	"loaded":  true,
	"ready":   true,
	"active":  true,
	"started": true,
	"serving": true,
}

func modelBaseName(id string) string {
	if idx := strings.LastIndex(id, "/"); idx >= 0 {
		return id[idx+1:]
	}
	return id
}

func modelIDMatches(candidate, target string) bool {
	if candidate == "" || target == "" {
		return false
	}
	if strings.EqualFold(candidate, target) {
		return true
	}
	if strings.Contains(candidate, "/") == strings.Contains(target, "/") {
		return false
	}
	return strings.EqualFold(modelBaseName(candidate), modelBaseName(target))
}

func isModelRunning(raw []byte, target string) bool {
	base := strings.ToLower(modelBaseName(target))
	if base == "" {
		return false
	}
	if !strings.Contains(strings.ToLower(string(raw)), base) {
		return false
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return true
	}
	return containsModelID(parsed, target)
}

func containsModelID(v any, target string) bool {
	switch x := v.(type) {
	case string:
		return modelIDMatches(x, target)
	case []any:
		for _, item := range x {
			if containsModelID(item, target) {
				return true
			}
		}
	case map[string]any:
		if st, ok := x["status"].(string); ok && st != "" && !runningStatuses[strings.ToLower(st)] {
			return false
		}
		// Never treat "pending" arrays/objects as already running.
		if runVal, hasRun := x["running"]; hasRun {
			if containsModelID(runVal, target) {
				return true
			}
			if inst, ok := x["instances"].(map[string]any); ok {
				if instRun, ok := inst["running"]; ok && containsModelID(instRun, target) {
					return true
				}
			}
			return false
		}
		for _, key := range []string{"id", "model", "model_id", "fullname", "name"} {
			if val, ok := x[key].(string); ok && modelIDMatches(val, target) {
				return true
			}
		}
		for k, val := range x {
			if k == "pending" {
				continue
			}
			if containsModelID(val, target) {
				return true
			}
		}
	}
	return false
}

// pickInstalledModelByType queries /api/v1/models and returns the first running (or downloaded)
// model matching any of the given type substrings (case-insensitive).
func (b *Bridge) pickInstalledModelByType(ctx context.Context, typeKeywords ...string) string {
	base := b.activeDeviceURL()
	if base == nil {
		return ""
	}
	code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/models", base.Host, nil)
	if err != nil || code >= 400 {
		return ""
	}
	var parsed struct {
		Data []map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	fallback := ""
	for _, item := range parsed.Data {
		tp, _ := item["type"].(string)
		tpLower := strings.ToLower(tp)
		matched := len(typeKeywords) == 0
		for _, kw := range typeKeywords {
			if strings.Contains(tpLower, strings.ToLower(kw)) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		id, _ := item["fullname"].(string)
		if id == "" {
			id, _ = item["name"].(string)
		}
		if id == "" {
			continue
		}
		if st, _ := item["status"].(string); runningStatuses[strings.ToLower(st)] {
			return id
		}
		if fallback == "" {
			fallback = id
		}
	}
	return fallback
}

// isSafeDeviceModelName rejects names that would change the device URL they
// are placed in ("/api/v1/models/<name>/start").
func isSafeDeviceModelName(model string) bool {
	if strings.ContainsAny(model, "?#%\\ \t\r\n") {
		return false
	}
	for _, segment := range strings.Split(model, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func modelIsPending(raw []byte, model string) bool {
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil {
		return false
	}
	if top, ok := parsed["pending"].([]any); ok && pendingArrayHasModel(top, model) {
		return true
	}
	if inst, ok := parsed["instances"].(map[string]any); ok {
		if pend, ok := inst["pending"].([]any); ok && pendingArrayHasModel(pend, model) {
			return true
		}
	}
	return false
}

func pendingArrayHasModel(items []any, target string) bool {
	for _, item := range items {
		switch x := item.(type) {
		case string:
			if modelIDMatches(x, target) {
				return true
			}
		case map[string]any:
			for _, key := range []string{"model_id", "fullname", "id", "name"} {
				if val, ok := x[key].(string); ok && modelIDMatches(val, target) {
					return true
				}
			}
		}
	}
	return false
}

// hasTimeForSwap reports whether ctx leaves at least pinSwapMinTime.
func hasTimeForSwap(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) >= pinSwapMinTime
}

// drainAndClose reads the rest of a small reply before closing it, so that the
// connection can be used again. The size and the request's own deadline bound
// the read.
func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
	_ = body.Close()
}
