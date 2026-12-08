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

