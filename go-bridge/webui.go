package main

import (
	_ "embed"
	"net/http"
)

//go:embed webui.html
var webUIHTML []byte

func (b *Bridge) handleWebUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(webUIHTML)
}

func (b *Bridge) handlePWAManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	_, _ = w.Write([]byte(`{"name":"Tiiny Bridge Console","short_name":"TiinyBridge","start_url":"/","display":"standalone","background_color":"#000000","theme_color":"#89cff0"}`))
}

func (b *Bridge) handlePWAServiceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	_, _ = w.Write([]byte("self.addEventListener('install',e=>self.skipWaiting());self.addEventListener('activate',e=>self.clients.claim());\n"))
}
