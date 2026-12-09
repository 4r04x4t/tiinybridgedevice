package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	routeModeLocal = "local"
	routeModeCloud = "cloud"
	routeModeAuto  = "auto"
)

type ClientRoute struct {
	Client    string    `json:"client"`
	Mode      string    `json:"mode"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

type ClientRouteStore struct {
	mu     sync.Mutex
	routes map[string]ClientRoute
	now    func() time.Time
}

func newClientRouteStore() *ClientRouteStore {
	return &ClientRouteStore{
		routes: make(map[string]ClientRoute),
		now:    time.Now,
	}
}

func normalizeRouteClient(client string) (string, error) {
	client = strings.ToLower(strings.TrimSpace(client))
	if client == "" {
		return "", fmt.Errorf("client is required")
	}
	return client, nil
}

func normalizeRouteMode(mode string) (string, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case routeModeLocal, routeModeCloud, routeModeAuto:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid route mode %q; expected local, cloud, or auto", mode)
	}
}

func parseRouteExpiry(value string) (time.Time, error) {
	return parseRouteExpiryAt(value, time.Now())
}

func parseRouteExpiryAt(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return time.Time{}, fmt.Errorf("invalid for duration %q", value)
	}
	return now.Add(duration).UTC(), nil
}

func (s *ClientRouteStore) Set(client, mode, duration string) (ClientRoute, error) {
	client, err := normalizeRouteClient(client)
	if err != nil {
		return ClientRoute{}, err
	}
	mode, err = normalizeRouteMode(mode)
	if err != nil {
		return ClientRoute{}, err
	}
	expiresAt, err := parseRouteExpiryAt(duration, s.now())
	if err != nil {
		return ClientRoute{}, err
	}
	route := ClientRoute{Client: client, Mode: mode, ExpiresAt: expiresAt}
	s.mu.Lock()
	s.routes[client] = route
	s.mu.Unlock()
	return route, nil
}

func (s *ClientRouteStore) Get(client string) ClientRoute {
	client = strings.ToLower(strings.TrimSpace(client))
	s.mu.Lock()
	defer s.mu.Unlock()
	route, ok := s.routes[client]
	if !ok {
		return ClientRoute{Client: client, Mode: routeModeLocal}
	}
	if !route.ExpiresAt.IsZero() && !s.now().Before(route.ExpiresAt) {
		delete(s.routes, client)
		return ClientRoute{Client: client, Mode: routeModeLocal}
	}
	return route
}

func (s *ClientRouteStore) List() []ClientRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	routes := make([]ClientRoute, 0, len(s.routes))
	for client, route := range s.routes {
		if !route.ExpiresAt.IsZero() && !now.Before(route.ExpiresAt) {
			delete(s.routes, client)
			continue
		}
		routes = append(routes, route)
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Client < routes[j].Client })
	return routes
}

func writeOpenAIError(w http.ResponseWriter, status int, errorType, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"message": message,
		"type":    errorType,
		"code":    code,
	}})
}

func (b *Bridge) handleRouterRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		client := strings.TrimSpace(r.URL.Query().Get("client"))
		if client != "" {
			writeJSON(w, http.StatusOK, b.routes.Get(client))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"routes": b.routes.List()})
	case http.MethodPost:
		var req struct {
			Client string `json:"client"`
			Mode   string `json:"mode"`
			For    string `json:"for"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, 8*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid route JSON")
			return
		}
		route, err := b.routes.Set(req.Client, req.Mode, req.For)
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_route", err.Error())
			return
		}
		recordAudit(r, "route_set", "ok", route.Client+":"+route.Mode)
		writeJSON(w, http.StatusOK, route)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
	}
}

func (b *Bridge) resolveConfiguredAutoModel(requested string) string {
	if !strings.EqualFold(strings.TrimSpace(requested), "tiiny-auto") {
		return requested
	}
	for _, candidate := range []string{b.cfg.DefaultModel, b.cfg.PinnedModel, b.cfg.HelperModel} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return requested
}
