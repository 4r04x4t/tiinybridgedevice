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
	mu      sync.Mutex
	routes  map[string]ClientRoute
	now     func() time.Time
	aliases map[string]map[string]string
}

func newClientRouteStore() *ClientRouteStore {
	return &ClientRouteStore{
		routes:  make(map[string]ClientRoute),
		now:     time.Now,
		aliases: make(map[string]map[string]string),
	}
}

func (s *ClientRouteStore) SetAliases(client string, aliases map[string]string) error {
	client, err := normalizeRouteClient(client)
	if err != nil {
		return err
	}
	if len(aliases) > 256 {
		return fmt.Errorf("too many aliases")
	}
	normalized := make(map[string]string, len(aliases))
	for alias, model := range aliases {
		alias = strings.TrimSpace(alias)
		model = strings.TrimSpace(model)
		if alias == "" || model == "" {
			return fmt.Errorf("alias and model are required")
		}
		normalized[alias] = model
	}
	s.mu.Lock()
	s.aliases[client] = normalized
	s.mu.Unlock()
	return nil
}

func (s *ClientRouteStore) DeleteAlias(client, alias string) {
	client = strings.ToLower(strings.TrimSpace(client))
	alias = strings.TrimSpace(alias)
	s.mu.Lock()
	if entries := s.aliases[client]; entries != nil {
		delete(entries, alias)
	}
	s.mu.Unlock()
}

func (s *ClientRouteStore) Aliases(client string) map[string]string {
	client = strings.ToLower(strings.TrimSpace(client))
	s.mu.Lock()
	defer s.mu.Unlock()
	copy := make(map[string]string)
	for _, scope := range []string{"*", client} {
		for alias, model := range s.aliases[scope] {
			copy[alias] = model
		}
	}
	return copy
}

func (s *ClientRouteStore) ResolveAlias(client, model string) (string, bool) {
	aliases := s.Aliases(client)
	aliasList := make([]string, 0, len(aliases))
	for alias := range aliases {
		aliasList = append(aliasList, alias)
	}
	sort.SliceStable(aliasList, func(i, j int) bool { return len(aliasList[i]) > len(aliasList[j]) })
	for _, alias := range aliasList {
		if alias == model {
			return aliases[alias], true
		}
		if strings.HasSuffix(alias, "*") && strings.HasPrefix(model, strings.TrimSuffix(alias, "*")) {
			return aliases[alias], true
		}
	}
	return model, false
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

func (b *Bridge) handleRouterRouteAliases(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		client, err := normalizeRouteClient(r.URL.Query().Get("client"))
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_route_alias", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"client": client, "aliases": b.routes.Aliases(client)})
	case http.MethodPost:
		var body struct {
			Client  string            `json:"client"`
			Aliases map[string]string `json:"aliases"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, 32*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid route aliases JSON")
			return
		}
		if err := b.routes.SetAliases(body.Client, body.Aliases); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_route_alias", err.Error())
			return
		}
		client, _ := normalizeRouteClient(body.Client)
		recordAudit(r, "route_alias_set", "ok", client)
		writeJSON(w, http.StatusOK, map[string]any{"client": client, "aliases": b.routes.Aliases(client)})
	case http.MethodDelete:
		client, err := normalizeRouteClient(r.URL.Query().Get("client"))
		alias := strings.TrimSpace(r.URL.Query().Get("alias"))
		if err != nil || alias == "" {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_route_alias", "client and alias are required")
			return
		}
		b.routes.DeleteAlias(client, alias)
		recordAudit(r, "route_alias_delete", "ok", client+":"+alias)
		writeJSON(w, http.StatusOK, map[string]any{"client": client, "deleted": alias})
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
	}
}

func (b *Bridge) enforceLocalEgress(r *http.Request) {
	if b.routes.Get(b.clientTokenName(r)).Mode == routeModeLocal {
		r.Header.Set("X-EGRESS", "local")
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
