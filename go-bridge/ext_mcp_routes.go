package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Admin routes of the external MCP registry (LAN-only like every /router/
// route; audited through auditedChangePrefixes):
//
//	GET    /router/ext-mcp                  list servers (tokens only as token_set)
//	POST   /router/ext-mcp                  add or update a server, optionally pin tools
//	DELETE /router/ext-mcp/<name>           remove a server and its token
//	POST   /router/ext-mcp/<name>/refresh   fetch the offered tools again, pin nothing
//	POST   /router/ext-mcp/<name>/pin       {pins:[{name, sha256, no_approval}]}
const extMCPRoutePath = "/router/ext-mcp"

// maxExtMCPRouteBody caps one registry request; an entry is at most 4 KiB.
const maxExtMCPRouteBody = 16 << 10

func isExtMCPRoute(path string) bool {
	return path == extMCPRoutePath || strings.HasPrefix(path, extMCPRoutePath+"/")
}

func (b *Bridge) handleRouterExtMCP(w http.ResponseWriter, r *http.Request) {
	if extMCP.Mode() == extMCPOff {
		writeExtMCPError(w, errExtMCPOff) // an off feature looks absent
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, extMCPRoutePath), "/")
	if rest == "" {
		b.handleExtMCPCollection(w, r)
		return
	}
	name, action, _ := strings.Cut(rest, "/")
	if !extAuditServerRE.MatchString(name) {
		writeExtMCPError(w, errExtMCPNotFound)
		return
	}
	auditRequestReason(r, name)
	handleExtMCPServer(w, r, name, action)
}

func (b *Bridge) handleExtMCPCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		servers := extMCP.List()
		if servers == nil {
			servers = []extServerView{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
	case http.MethodPost:
		var in extServerInput
		if !decodeExtMCPBody(w, r, &in) {
			return
		}
		if name := strings.TrimSpace(in.Name); extAuditServerRE.MatchString(name) {
			auditRequestReason(r, name)
		}
		view, err := extMCP.Upsert(r.Context(), in)
		writeExtMCPView(w, view, err)
	default:
		writeMethodNotAllowed(w, "GET, POST")
	}
}

// extMCPServerActions maps the sub-route of one server to the method it takes.
var extMCPServerActions = map[string]string{"": http.MethodDelete, "refresh": http.MethodPost, "pin": http.MethodPost}

func handleExtMCPServer(w http.ResponseWriter, r *http.Request, name, action string) {
	method, ok := extMCPServerActions[action]
	if !ok {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "unknown external MCP route")
		return
	}
	if r.Method != method {
		writeMethodNotAllowed(w, method)
		return
	}
	switch action {
	case "":
		if err := extMCP.Remove(r.Context(), name); err != nil {
			writeExtMCPError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": name})
	case "refresh":
		view, err := extMCP.Refresh(r.Context(), name)
		writeExtMCPView(w, view, err)
	case "pin":
		var req struct {
			Pins []extPinInput `json:"pins"`
		}
		if !decodeExtMCPBody(w, r, &req) {
			return
		}
		view, err := extMCP.Pin(r.Context(), name, req.Pins)
		writeExtMCPView(w, view, err)
	}
}

// decodeExtMCPBody reads one JSON object of at most maxExtMCPRouteBody with
// no unknown fields and nothing after it.
func decodeExtMCPBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxExtMCPRouteBody+1))
	if err != nil || len(raw) > maxExtMCPRouteBody {
		writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "external MCP request is larger than 16 KiB")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || decoder.More() {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid external MCP JSON")
		return false
	}
	return true
}

func writeExtMCPView(w http.ResponseWriter, view extServerView, err error) {
	if err != nil {
		writeExtMCPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": view})
}

// extMCPErrorStatus maps provider errors to replies, first match wins. The
// provider keeps its messages short and never puts a token in them.
var extMCPErrorStatus = []struct {
	err    error
	status int
	code   string
}{
	{errExtMCPOff, http.StatusNotFound, "ext_mcp_off"},
	{errExtMCPNotFound, http.StatusNotFound, "ext_mcp_not_found"},
	{errExtMCPInvalid, http.StatusBadRequest, "ext_mcp_invalid"},
	{errAutomationStateTooLarge, http.StatusInsufficientStorage, "ext_mcp_state_too_large"},
	{context.DeadlineExceeded, http.StatusGatewayTimeout, "ext_mcp_timeout"},
	{errExtCallTimeout, http.StatusGatewayTimeout, "ext_mcp_timeout"},
	{errExtMCPUpstream, http.StatusBadGateway, "ext_mcp_upstream"},
}

func writeExtMCPError(w http.ResponseWriter, err error) {
	for _, entry := range extMCPErrorStatus {
		if errors.Is(err, entry.err) {
			writeOpenAIError(w, entry.status, extMCPErrorType(entry.status), entry.code, err.Error())
			return
		}
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		writeOpenAIError(w, http.StatusGatewayTimeout, "server_error", "ext_mcp_timeout", err.Error())
		return
	}
	writeOpenAIError(w, http.StatusInternalServerError, "server_error", "ext_mcp_error", err.Error())
}

func extMCPErrorType(status int) string {
	if status < http.StatusInternalServerError {
		return "invalid_request_error"
	}
	return "server_error"
}
