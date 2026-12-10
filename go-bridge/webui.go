package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
)

//go:embed webui.html
var webUIHTML []byte

// webUIContentSecurityPolicy is sent with the WebUI page. The page is embedded,
// so its inline <script> blocks are fixed and are allowed by their SHA-256
// hashes. script-src carries no 'unsafe-inline': an injected inline script or
// event-handler attribute does not run. Inline styles are still allowed.
var webUIContentSecurityPolicy = buildWebUIPolicy(webUIHTML)

func buildWebUIPolicy(page []byte) string {
	scriptSources := append([]string{"'self'"}, inlineScriptHashes(page)...)
	return "default-src 'self'; script-src " + strings.Join(scriptSources, " ") +
		"; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'" +
		"; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"
}

// inlineScriptHashes returns one CSP source ('sha256-...') for every inline
// <script> block of page, in document order. Scripts loaded with src= are
// covered by 'self' and are skipped.
func inlineScriptHashes(page []byte) []string {
	var sources []string
	for {
		open := bytes.Index(page, []byte("<script"))
		if open < 0 {
			return sources
		}
		tagEnd := bytes.IndexByte(page[open:], '>')
		if tagEnd < 0 {
			return sources
		}
		tag, body := page[open:open+tagEnd], page[open+tagEnd+1:]
		end := bytes.Index(body, []byte("</script>"))
		if end < 0 {
			return sources
		}
		if !bytes.Contains(tag, []byte(" src=")) {
			sources = append(sources, scriptHashSource(body[:end]))
		}
		page = body[end:]
	}
}

// scriptHashSource hashes the script text the way a browser sees it: the HTML
// parser turns CR LF and a lone CR into LF before the script is hashed.
func scriptHashSource(text []byte) string {
	if bytes.IndexByte(text, '\r') >= 0 {
		text = bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
		text = bytes.ReplaceAll(text, []byte("\r"), []byte("\n"))
	}
	sum := sha256.Sum256(text)
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

var (
	pwaManifestBody      = []byte(`{"name":"Tiiny Bridge Console","short_name":"TiinyBridge","start_url":"/","display":"standalone","background_color":"#000000","theme_color":"#89cff0"}`)
	pwaServiceWorkerBody = []byte("self.addEventListener('install',e=>self.skipWaiting());self.addEventListener('activate',e=>self.clients.claim());\n")
)

func (b *Bridge) handleWebUI(w http.ResponseWriter, r *http.Request) {
	serveStaticPage(w, r, "text/html; charset=utf-8", webUIHTML)
}

func (b *Bridge) handlePWAManifest(w http.ResponseWriter, r *http.Request) {
	serveStaticPage(w, r, "application/manifest+json", pwaManifestBody)
}

func (b *Bridge) handlePWAServiceWorker(w http.ResponseWriter, r *http.Request) {
	serveStaticPage(w, r, "application/javascript; charset=utf-8", pwaServiceWorkerBody)
}

// serveStaticPage answers GET with body and HEAD with the same headers and no
// body (the kiosk view and uptime checks send HEAD). Any other method gets
// 405 in the OpenAI error shape with an Allow header.
func serveStaticPage(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeMethodNotAllowed(w, "GET, HEAD")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}
