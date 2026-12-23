package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// tiinyAuthHost names the device's sign-in service. It runs even while the
// encrypted data disk is closed, when every other service answers 502.
const tiinyAuthHost = "auth.api.tiiny.local"

// The states of the device's data disk. It is closed after every power loss,
// and models, web apps and files need it. An older firmware reports no state.
const (
	dataLocked    = "locked"
	dataUnlocking = "unlocking"
	dataUnlocked  = "unlocked"
)

const (
	dataLockedDetail    = "the Tiiny's encrypted data disk is locked, so models cannot start; sign in with the device password to unlock it"
	dataUnlockingDetail = "the Tiiny is unlocking its data disk; try again in a moment"
	// dataUnlockingMax is how long a disk may be unlocking before that counts as
	// a fault.
	dataUnlockingMax = 5 * time.Minute
	// dataLockedPolls is how often the device must say locked after it accepted
	// an unlock request: its first answers may still be from before.
	dataLockedPolls = 5
	// dataProbeReserve is the time a repair leaves for the check after it.
	dataProbeReserve = 3 * time.Second
)

var (
	errDataStaysLocked = errors.New("the Tiiny accepted the sign-in, but its data disk stays locked")
	errUnlockRefused   = errors.New("the Tiiny refused the unlock request")
	errPasswordRefused = errors.New("the Tiiny refused the saved password; sign in again with the right one")
	// errLoginRefused marks a sign-in refused inside a reply with HTTP 200.
	errLoginRefused = errors.New("the Tiiny refused the sign-in; it may not be activated yet")

	// Variables so tests can shorten them.
	dataUnlockWait = 30 * time.Second // what the TiinyOS app waits for
	dataUnlockPoll = time.Second
)

// deviceAuthReply holds the fields shared by the sign-in service's replies. A
// refusal can come with HTTP 200, so the status field decides.
type deviceAuthReply struct {
	Status    string `json:"status"`
	ErrorCode int64  `json:"error_code"`
	DeviceID  string `json:"device_id"`
	DataState string `json:"data_state"`
}

func parseDeviceAuthReply(raw []byte) deviceAuthReply {
	var reply deviceAuthReply
	_ = json.Unmarshal(raw, &reply)
	return reply
}

// refused reports a reply that says no. Older firmware sends no status.
func (r deviceAuthReply) refused() bool {
	return (r.Status != "" && r.Status != "ok") || r.ErrorCode != 0
}

// callAuthService asks the sign-in service. A nil body sends a GET.
func (b *Bridge) callAuthService(ctx context.Context, path string, body map[string]string) (int, []byte, error) {
	base := b.activeDeviceURL()
	if base == nil {
		return 0, nil, errors.New("no device address is configured")
	}
	if body == nil {
		return b.callDevice(ctx, base, http.MethodGet, path, tiinyAuthHost, nil)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return b.callDevice(ctx, base, http.MethodPost, path, tiinyAuthHost, payload)
}

// readDataState asks for the state of the data disk and remembers it. It
// returns "" when the device has no such state (an older firmware).
func (b *Bridge) readDataState(ctx context.Context) (string, error) {
	status, raw, err := b.callAuthService(ctx, "/v1/data/state", nil)
	if err == nil && status >= http.StatusBadRequest && status != http.StatusNotFound {
		err = fmt.Errorf("data state: HTTP %d", status)
	}
	if err != nil {
		b.state.mu.Lock()
		b.state.dataStateStale = true
		b.state.mu.Unlock()
		return "", err
	}
	state := ""
	if status < http.StatusBadRequest {
		state = parseDeviceAuthReply(raw).DataState
	}
	b.setDataState(state)
	return state, nil
}

func (b *Bridge) setDataState(state string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	if state == dataUnlocking && b.state.dataState != dataUnlocking {
		b.state.dataUnlockingAt = healthClock()
	}
	b.state.dataState, b.state.dataStateStale = state, false
}

// lastDataState returns the last state the device reported and whether the
// device has stopped answering since.
func (b *Bridge) lastDataState() (state string, stale bool) {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return b.state.dataState, b.state.dataStateStale
}

func (b *Bridge) dataUnlockingFor() time.Duration {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return healthClock().Sub(b.state.dataUnlockingAt)
}

// closedDiskDetail explains a device reply of 502 when the closed data disk is
// the cause, else it returns "". It does not ask the device.
func (b *Bridge) closedDiskDetail(status int) string {
	state, stale := b.lastDataState()
	switch {
	case status != http.StatusBadGateway || stale:
		return ""
	case state == dataLocked:
		return dataLockedDetail
	case state == dataUnlocking:
		return dataUnlockingDetail
	}
	return ""
}

// unlockDeviceData opens the data disk with a sign-in key, as the TiinyOS app
// does after the password. It returns the state the disk ends up in.
func (b *Bridge) unlockDeviceData(ctx context.Context, authKey string) (string, error) {
	status, raw, err := b.callAuthService(ctx, "/api/v1/account/unlock_with_auth_key", map[string]string{"auth_key": authKey})
	if err != nil {
		return "", err
	}
	reply := parseDeviceAuthReply(raw)
	if status >= http.StatusBadRequest || reply.refused() {
		return "", errUnlockRefused
	}
	if reply.DataState == dataUnlocked {
		b.setDataState(dataUnlocked)
		return dataUnlocked, nil
	}
	return b.waitForDataUnlock(ctx), nil
}

// waitForDataUnlock follows the disk until it is open, stays locked or the time
// is up, and returns the last state seen. An answer that cannot be read is
// asked for again.
func (b *Bridge) waitForDataUnlock(ctx context.Context) string {
	wait := dataUnlockWait
	if deadline, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(deadline)-dataProbeReserve)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	last, locked := dataUnlocking, 0
	for {
		state, err := b.readDataState(ctx)
		switch {
		case err == nil && (state == dataUnlocked || state == ""):
			return state
		case err == nil && state == dataLocked:
			if locked++; locked >= dataLockedPolls {
				return dataLocked
			}
			last = dataLocked
		case err == nil:
			last, locked = state, 0
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(dataUnlockPoll):
		}
	}
}

// reopenDataDisk is the repair after a power loss: it uses the key the bridge
// kept, and signs in again with the saved password when that is refused.
func (b *Bridge) reopenDataDisk(ctx context.Context) error {
	key := b.auth.Get()
	state, err := b.unlockDeviceData(ctx, key)
	if errors.Is(err, errUnlockRefused) {
		refreshed, refreshErr := b.refreshTiinyAuth(ctx, key)
		if refreshErr != nil {
			return refreshErr
		}
		if !refreshed {
			if b.savedPasswordWasRefused() {
				return errPasswordRefused
			}
			return err
		}
		state, err = b.unlockDeviceData(ctx, b.auth.Get())
	}
	if err != nil {
		return err
	}
	if state == dataLocked {
		return errDataStaysLocked
	}
	return nil
}

// probeDataDisk is the health check of the data disk. While the state cannot be
// told, an open incident stays open and no repair is spent.
func (b *Bridge) probeDataDisk(ctx context.Context) (bool, string, error) {
	before, _ := b.lastDataState()
	state, err := b.readDataState(ctx)
	switch {
	case err != nil && (before == dataLocked || before == dataUnlocking):
		return false, "the device does not answer; its data disk was last seen " + before, errHealthUnknown
	case err != nil:
		return true, "unknown, the device does not answer", nil
	case state == dataUnlocking && b.dataUnlockingFor() < dataUnlockingMax:
		return false, dataUnlockingDetail, errHealthUnknown
	case state == dataUnlocking:
		return false, "the Tiiny has been unlocking its data disk for too long", nil
	case state == dataLocked:
		return false, dataLockedDetail, nil
	case state == "":
		return true, "not reported by this device", nil
	}
	return true, state, nil
}

// writeLockedDiskError explains a failed model request when the closed data
// disk is the cause. It reports whether it answered.
func (b *Bridge) writeLockedDiskError(w http.ResponseWriter) bool {
	detail := b.closedDiskDetail(http.StatusBadGateway)
	if detail == "" {
		return false
	}
	writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "tiiny_data_locked", detail)
	return true
}

// nameClosedDiskInTool replaces the result of an MCP tool that failed on the
// closed data disk: a web server's 502 page tells an agent nothing.
func (b *Bridge) nameClosedDiskInTool(result map[string]any) map[string]any {
	detail := b.closedDiskDetail(http.StatusBadGateway)
	if detail == "" {
		return result
	}
	content, _ := result["content"].([]map[string]any)
	if len(content) == 0 {
		return result
	}
	text, _ := content[0]["text"].(string)
	failed, _ := result["isError"].(bool)
	if strings.Contains(text, "<title>502 Bad Gateway") ||
		failed && (strings.Contains(text, "HTTP 502") || strings.Contains(text, "http=502") || strings.Contains(text, "no active model detected")) {
		return mcpTextResult(detail, true)
	}
	return result
}

// handleAuthConnect asks the device for the account and connection state. The
// device knows the caller only by the key in the body, so a request without one
// gets the bridge's own; it used to be told not_auth while signed in.
func (b *Bridge) handleAuthConnect(w http.ResponseWriter, r *http.Request, start time.Time) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	var body struct {
		AuthKey string `json:"auth_key"`
	}
	_ = json.Unmarshal(raw, &body)
	if r.Method == http.MethodPost && body.AuthKey == "" && b.auth.Get() != "" {
		if info := b.deviceConnectInfo(r.Context(), ""); info != nil {
			writeJSON(w, http.StatusOK, info)
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	b.proxyDevice(w, r, tiinyAuthHost, "/api/v1/connect", start)
}

// deviceAccountInfo holds what the bridge shows of a sign-in reply. The device
// keys in such a reply must not end up on a page or in a chat, so the known
// harmless fields are named here instead of the secret ones.
type deviceAccountInfo struct {
	Status    string `json:"status,omitempty"`
	ErrorCode int64  `json:"error_code,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	DataState string `json:"data_state,omitempty"`
	UserInfo  *struct {
		UserName   string `json:"user_name"`
		DeviceName string `json:"device_name"`
		AvatarID   int64  `json:"avatar_id"`
	} `json:"user_info,omitempty"`
}

func parseDeviceAccountInfo(raw []byte) *deviceAccountInfo {
	info := &deviceAccountInfo{}
	if json.Unmarshal(raw, info) != nil {
		return nil
	}
	return info
}

// devicePasswords is the password for automatic sign-ins. A password that the
// device refused is not sent again by itself: nobody watches those attempts,
// and too many wrong ones could lock the owner out of the encrypted disk.
type devicePasswords struct {
	mu      sync.Mutex
	saved   string // set by a remembered login; replaces the start-up value
	refused string
}

func (b *Bridge) savedDevicePassword() string {
	b.passwords.mu.Lock()
	defer b.passwords.mu.Unlock()
	return b.savedDevicePasswordLocked()
}

func (b *Bridge) savedDevicePasswordLocked() string {
	if b.passwords.saved != "" {
		return b.passwords.saved
	}
	return strings.TrimSpace(b.cfg.TiinyPassword)
}

func (b *Bridge) rememberDevicePassword(password string) {
	b.passwords.mu.Lock()
	b.passwords.saved = password
	b.passwords.mu.Unlock()
}

// noteDevicePassword records what the device said to a password. Only the saved
// one matters: a typing mistake of the owner must not make the bridge forget
// that the saved password was refused.
func (b *Bridge) noteDevicePassword(password string, accepted bool) {
	b.passwords.mu.Lock()
	defer b.passwords.mu.Unlock()
	if accepted && b.passwords.refused == password {
		b.passwords.refused = ""
	}
	if !accepted && password == b.savedDevicePasswordLocked() {
		b.passwords.refused = password
	}
}

func (b *Bridge) savedPasswordWasRefused() bool {
	b.passwords.mu.Lock()
	defer b.passwords.mu.Unlock()
	password := b.savedDevicePasswordLocked()
	return password != "" && b.passwords.refused == password
}
