package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func firmwareUploadRequest(t *testing.T, field string, payload []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile(field, "openwrt-test.bin")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(payload)
	_ = writer.Close()
	req := lanTestRequest(http.MethodPost, "/router/upload-sysupgrade", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestStreamUploadedFileWritesOnlyTheDestination(t *testing.T) {
	spool := t.TempDir()
	t.Setenv("TMPDIR", spool)
	dest := filepath.Join(t.TempDir(), "firmware.bin")
	payload := bytes.Repeat([]byte("firmware-"), 400*1024) // 3.6 MiB, above the old 1 MiB in-memory limit

	name, n, err := streamUploadedFile(firmwareUploadRequest(t, "firmware", payload), dest, 8<<20)

	if err != nil || name != "openwrt-test.bin" || n != int64(len(payload)) {
		t.Fatalf("upload = %q, %d, %v", name, n, err)
	}
	written, _ := os.ReadFile(dest)
	if !bytes.Equal(written, payload) {
		t.Fatalf("destination holds %d bytes, want %d identical bytes", len(written), len(payload))
	}
	if leftovers, _ := os.ReadDir(spool); len(leftovers) != 0 {
		t.Fatalf("upload left %d spool file(s) in the temp dir (first: %s); on the router that directory is RAM", len(leftovers), leftovers[0].Name())
	}
}

func TestStreamUploadedFileRejectsAndCleansUp(t *testing.T) {
	cases := []struct {
		name    string
		field   string
		payload []byte
		max     int64
	}{
		{"too large", "firmware", bytes.Repeat([]byte("x"), 5000), 1024},
		{"empty", "firmware", nil, 1024},
		{"wrong field", "attachment", []byte("data"), 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "firmware.bin")
			if _, _, err := streamUploadedFile(firmwareUploadRequest(t, tc.field, tc.payload), dest, tc.max); err == nil {
				t.Fatalf("invalid upload was accepted")
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("rejected upload left a file behind: %v", err)
			}
		})
	}
}

func TestStreamUploadedFileDoesNotWaitForTheWholeBody(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "firmware.bin")
	bodyReader, bodyWriter := io.Pipe()
	writer := multipart.NewWriter(bodyWriter)
	req := lanTestRequest(http.MethodPost, "/router/upload-sysupgrade", bodyReader)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	done := make(chan error, 1)
	go func() {
		_, _, err := streamUploadedFile(req, dest, 8<<20)
		done <- err
	}()

	part, err := writer.CreateFormFile("firmware", "openwrt-test.bin")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(bytes.Repeat([]byte("a"), 256*1024))
	deadline := time.Now().Add(3 * time.Second)
	streamed := false
	for !streamed && time.Now().Before(deadline) {
		if info, statErr := os.Stat(dest); statErr == nil && info.Size() > 0 {
			streamed = true
		} else {
			time.Sleep(10 * time.Millisecond)
		}
	}
	_ = writer.Close()
	_ = bodyWriter.Close()
	if err := <-done; err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	if !streamed {
		t.Fatalf("nothing reached the destination before the body ended: the upload was buffered first")
	}
}

func TestSysupgradeUploadRefusesASecondFlashInProgress(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nsleep 1\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "sysupgrade"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	useStubPrograms(t, bin)
	previous := sysupgradeUploadPath
	sysupgradeUploadPath = filepath.Join(t.TempDir(), "sysupgrade.bin")
	t.Cleanup(func() { sysupgradeUploadPath = previous })
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})

	post := func() *httptest.ResponseRecorder {
		req := firmwareUploadRequest(t, "firmware", []byte("image-bytes"))
		req.RemoteAddr = "192.168.1.95:40000"
		req.Header.Set("Authorization", "Bearer admin-token")
		req.Header.Set("X-Confirm-Restore", "yes")
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		return rec
	}
	if first := post(); first.Code != http.StatusAccepted {
		t.Fatalf("first upload = %d %s", first.Code, first.Body.String())
	}
	second := post()
	if second.Code != http.StatusConflict || !strings.Contains(second.Body.String(), "flash_in_progress") {
		t.Fatalf("second upload during a flash = %d %s", second.Code, second.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for flashInProgress.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if flashInProgress.Load() {
		t.Fatalf("flash lock was not released after the flash command failed")
	}
	if _, err := os.Stat(sysupgradeUploadPath); !os.IsNotExist(err) {
		t.Fatalf("image was left in the temp directory after a failed flash")
	}
}
