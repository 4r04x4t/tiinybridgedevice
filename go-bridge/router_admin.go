package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

const maxTPLinkFirmwareBytes = 8126464 // 0x7C0000
const tpLinkBootloaderBytes = 131584   // 0x20200

func runCmdTrimmed(name string, args ...string) string {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (b *Bridge) handleRouterInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	releaseBytes, _ := os.ReadFile("/etc/openwrt_release")
	_, hasFirstboot := exec.LookPath("firstboot")
	_, hasSysupgrade := exec.LookPath("sysupgrade")
	_, hasMTD := exec.LookPath("mtd")

	writeJSON(w, http.StatusOK, map[string]any{
		"uname":          runCmdTrimmed("uname", "-a"),
		"uptime":         runCmdTrimmed("uptime"),
		"memory":         runCmdTrimmed("free", "-m"),
		"storage":        runCmdTrimmed("df", "-h", "/overlay", "/tmp"),
		"usb0":           runCmdTrimmed("ip", "addr", "show", "usb0"),
		"openwrt":        strings.TrimSpace(string(releaseBytes)),
		"has_firstboot":  hasFirstboot == nil,
		"has_sysupgrade": hasSysupgrade == nil,
		"has_mtd":        hasMTD == nil,
	})
}

func isValidModelID(s string) bool {
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '/' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func persistPinnedModelInit(model string) (bool, error) {
	const initPath = "/etc/init.d/tiiny-bridge"
	raw, err := os.ReadFile(initPath)
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(raw), "\n")
	updated := false
	for i, line := range lines {
		if strings.HasPrefix(line, "TIINY_PINNED_MODEL=") {
			lines[i] = fmt.Sprintf(`TIINY_PINNED_MODEL="%s"`, model)
			updated = true
			break
		}
	}
	if !updated {
		return false, fmt.Errorf("TIINY_PINNED_MODEL not found in %s", initPath)
	}
	return true, os.WriteFile(initPath, []byte(strings.Join(lines, "\n")), 0755)
}

func (b *Bridge) handleRouterAutoStart(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		b.state.mu.RLock()
		wd := b.state.watchdog
		pinned := b.cfg.PinnedModel
		b.state.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{"pinned_model": pinned, "watchdog": wd})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		PinnedModel string `json:"pinned_model"`
		Persist     bool   `json:"persist"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	model := strings.TrimSpace(req.PinnedModel)
	if !isValidModelID(model) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid model ID characters"}`)))
		return
	}
	b.SetPinnedModel(model)
	persisted := false
	persistNote := ""
	if req.Persist {
		ok, err := persistPinnedModelInit(model)
		persisted = ok
		if err != nil {
			persistNote = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pinned_model": model,
		"persisted":    persisted,
		"persist_note": persistNote,
	})
}

func (b *Bridge) handleRouterDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	devs := b.discoverTiinyDevices(r.Context())
	b.state.mu.RLock()
	activeTr := b.state.activeTransport
	usbIP, wifiIP := b.cfg.DeviceIP, b.cfg.WifiIP
	b.state.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"active_transport": activeTr,
		"usb_ip":           usbIP,
		"wifi_ip":          wifiIP,
		"devices":          devs,
	})
}

func (b *Bridge) handleRouterDeviceSelect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IP        string `json:"ip"`
		Transport string `json:"transport"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.IP) == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Missing ip"}`)))
		return
	}
	tr := strings.TrimSpace(req.Transport)
	if tr == "" {
		tr = "usb"
	}
	if err := b.applyDiscoveredDevice(strings.TrimSpace(req.IP), tr); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"selected_ip": strings.TrimSpace(req.IP), "transport": tr})
}

func (b *Bridge) handleRouterFactoryReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Confirm != "RESET" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"confirmation_required","message":"Send {\"confirm\":\"RESET\"} to perform factory reset"}`)))
		return
	}
	if _, err := exec.LookPath("firstboot"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write(normalizeErrorBytes(http.StatusNotImplemented, []byte(`{"error":"unsupported","message":"firstboot binary not found (not running on OpenWrt)"}`)))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":  "accepted",
		"message": "Factory reset initiated (firstboot -y && reboot). Router will reboot shortly.",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("sh", "-c", "firstboot -y && reboot").Run()
	}()
}

func streamUploadedFile(r *http.Request, destPath string, maxBytes int64) (string, int64, error) {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return "", 0, fmt.Errorf("invalid multipart upload: %w", err)
	}
	file, header, err := r.FormFile("firmware")
	if err != nil {
		return "", 0, fmt.Errorf("missing 'firmware' form field: %w", err)
	}
	defer file.Close()

	out, err := os.Create(destPath)
	if err != nil {
		return "", 0, err
	}
	defer out.Close()

	n, err := io.Copy(out, io.LimitReader(file, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n == 0 || n > maxBytes {
		_ = os.Remove(destPath)
		return "", 0, fmt.Errorf("firmware size %d bytes is out of valid range (1..%d)", n, maxBytes)
	}
	return header.Filename, n, nil
}

func (b *Bridge) handleRouterUploadSysupgrade(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Confirm-Restore") != "yes" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"confirmation_required","message":"Set X-Confirm-Restore: yes header"}`)))
		return
	}
	if _, err := exec.LookPath("sysupgrade"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write(normalizeErrorBytes(http.StatusNotImplemented, []byte(`{"error":"unsupported","message":"sysupgrade binary not found (not running on OpenWrt)"}`)))
		return
	}

	const tmpPath = "/tmp/sysupgrade.bin"
	name, n, err := streamUploadedFile(r, tmpPath, 16<<20)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "accepted",
		"filename": name,
		"bytes":    n,
		"message":  "Running sysupgrade -n /tmp/sysupgrade.bin. Do not power off the router!",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("sysupgrade", "-n", tmpPath).Run()
	}()
}

func (b *Bridge) handleRouterUploadTPLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Confirm-Restore") != "yes" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"confirmation_required","message":"Set X-Confirm-Restore: yes header"}`)))
		return
	}
	if _, err := exec.LookPath("mtd"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write(normalizeErrorBytes(http.StatusNotImplemented, []byte(`{"error":"unsupported","message":"mtd binary not found (not running on OpenWrt)"}`)))
		return
	}

	const rawPath = "/tmp/tplink-upload.bin"
	const flashPath = "/tmp/tplink-stripped.bin"
	name, n, err := streamUploadedFile(r, rawPath, 16<<20)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}

	needStrip := strings.Contains(strings.ToLower(name), "boot") || n > maxTPLinkFirmwareBytes
	targetPath := rawPath
	finalSize := n
	if needStrip {
		if err := stripBootloaderHeader(rawPath, flashPath, tpLinkBootloaderBytes); err != nil {
			_ = os.Remove(rawPath)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
			return
		}
		_ = os.Remove(rawPath)
		targetPath = flashPath
		finalSize = n - tpLinkBootloaderBytes
	}

	if finalSize <= 0 || finalSize > maxTPLinkFirmwareBytes {
		_ = os.Remove(targetPath)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(fmt.Sprintf("final firmware size %d exceeds 0x7C0000 (%d bytes)", finalSize, maxTPLinkFirmwareBytes))))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "accepted",
		"filename": name,
		"stripped": needStrip,
		"bytes":    finalSize,
		"message":  "Running mtd -r write firmware. Do not power off the router!",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("mtd", "-r", "write", targetPath, "firmware").Run()
	}()
}

func stripBootloaderHeader(srcPath, dstPath string, skipBytes int64) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	if _, err := in.Seek(skipBytes, io.SeekStart); err != nil {
		return err
	}
	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

