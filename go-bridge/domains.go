package main

import (
	"net"
	"net/http"
	"strings"
	"time"
)

var hostLabelProtocols = map[string]string{
	"openai":    "openai",
	"anthropic": "anthropic",
	"ollama":    "ollama",
	"auth":      "auth",
	"wifi":      "wifi",
	"kb":        "vault",
	"vault":     "vault",
	"connector": "connector",
	"agents":    "agents",
	"p8800":     "p8800",
}

func extractHostname(hostPort string) string {
	s := strings.TrimSpace(hostPort)
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	s = strings.TrimSuffix(s, ".")
	return strings.ToLower(s)
}

func classifyHostProtocol(hostPort string) string {
	h := extractHostname(hostPort)
	if h == "" || net.ParseIP(h) != nil {
		return ""
	}
	label, _, _ := strings.Cut(h, ".")
	return hostLabelProtocols[label]
}

func trimOptionalPrefix(path, prefix string) string {
	if strings.HasPrefix(path, prefix+"/") {
		return strings.TrimPrefix(path, prefix)
	}
	return path
}

func (b *Bridge) tryDispatchByHost(w http.ResponseWriter, r *http.Request, start time.Time) bool {
	switch classifyHostProtocol(r.Host) {
	case "anthropic":
		b.handleAnthropicRoute(w, r, trimOptionalPrefix(r.URL.Path, "/anthropic"), start)
		return true
	case "ollama":
		b.proxyWithHost(w, r, b.ollamaURL, b.ollamaURL.Host, trimOptionalPrefix(r.URL.Path, "/ollama"), start)
		return true
	case "auth":
		b.proxyDevice(w, r, "auth.api.tiiny.local", r.URL.Path, start)
		return true
	case "wifi":
		b.proxyDevice(w, r, "wifi.api.tiiny", r.URL.Path, start)
		return true
	case "vault":
		// Vault uploads stream like /manage/vault/*: past the body cap and
		// never read into memory.
		b.proxyDevice(w, uncapStreamedUpload(r), "kb.tiiny.local", r.URL.Path, start)
		return true
	case "connector":
		b.proxyDevice(w, r, "connector.api.tiiny", r.URL.Path, start)
		return true
	case "agents":
		b.proxyDevice(w, r, "agents.api.tiiny", r.URL.Path, start)
		return true
	case "p8800":
		b.proxyDevice(w, r, "p8800.api.tiiny", r.URL.Path, start)
		return true
	default:
		return false
	}
}
