package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	routeModeLocal     = "local"
	routeModeCloud     = "cloud"
	routeModeAuto      = "auto"
	maxRouteClients    = 256
	maxRouteAliases    = 256
	maxRouteStateBytes = 4 * 1024 * 1024
)

type ClientRoute struct {
	Client    string    `json:"client"`
	Mode      string    `json:"mode"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

type ClientRouteStore struct {
	mu          sync.Mutex
	routes      map[string]ClientRoute
	now         func() time.Time
	aliases     map[string]map[string]string
	persistPath string
	warned      bool
}

type clientRouteState struct {
	Routes  []ClientRoute                `json:"routes,omitempty"`
	Aliases map[string]map[string]string `json:"aliases,omitempty"`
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
	normalized, err := normalizeRouteAliases(aliases)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if !s.canAddClientLocked(client) {
		s.mu.Unlock()
		return fmt.Errorf("too many route clients")
	}
	s.aliases[client] = normalized
	s.mu.Unlock()
	s.persist()
	return nil
}

func (s *ClientRouteStore) DeleteAlias(client, alias string) {
	client = strings.ToLower(strings.TrimSpace(client))
	alias = strings.TrimSpace(alias)
	s.mu.Lock()
	if entries := s.aliases[client]; entries != nil {
		delete(entries, alias)
		if len(entries) == 0 {
			delete(s.aliases, client)
		}
	}
	s.mu.Unlock()
	s.persist()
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
	// An exact alias always wins over a wildcard, whatever their lengths.
	if target, ok := aliases[model]; ok {
		return target, true
	}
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
	if !s.canAddClientLocked(client) {
		s.mu.Unlock()
		return ClientRoute{}, fmt.Errorf("too many route clients")
	}
	s.routes[client] = route
	s.mu.Unlock()
	s.persist()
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

func (s *ClientRouteStore) load(path string) error {
	s.mu.Lock()
	s.persistPath = strings.TrimSpace(path)
	s.mu.Unlock()
	file, err := os.Open(s.persistPath)
	if errorsIsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxRouteStateBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxRouteStateBytes {
		return fmt.Errorf("route state file exceeds %d bytes", maxRouteStateBytes)
	}
	var state clientRouteState
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
	}
	routes, aliases := s.normalizeLoadedState(state)
	s.mu.Lock()
	s.routes = routes
	s.aliases = aliases
	s.mu.Unlock()
	return nil
}

func (s *ClientRouteStore) save(path string) error {
	s.mu.Lock()
	now := s.now()
	routes := make([]ClientRoute, 0, len(s.routes))
	clients := make(map[string]struct{}, maxRouteClients)
	for client, route := range s.routes {
		if !route.ExpiresAt.IsZero() && !now.Before(route.ExpiresAt) {
			continue
		}
		if len(clients) >= maxRouteClients {
			break
		}
		clients[client] = struct{}{}
		routes = append(routes, route)
	}
	aliases := make(map[string]map[string]string)
	for client, entries := range s.aliases {
		if _, ok := clients[client]; !ok {
			if len(clients) >= maxRouteClients {
				continue
			}
			clients[client] = struct{}{}
		}
		copyEntries := make(map[string]string, len(entries))
		for alias, model := range entries {
			if len(copyEntries) >= maxRouteAliases {
				break
			}
			copyEntries[alias] = model
		}
		aliases[client] = copyEntries
	}
	s.mu.Unlock()
	sort.Slice(routes, func(i, j int) bool { return routes[i].Client < routes[j].Client })
	raw, err := json.MarshalIndent(clientRouteState{Routes: routes, Aliases: aliases}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, raw, 0600)
}

func (s *ClientRouteStore) persist() {
	s.mu.Lock()
	path := s.persistPath
	s.mu.Unlock()
	if path == "" {
		return
	}
	err := s.save(path)
	if err == nil {
		return
	}
	s.mu.Lock()
	shouldWarn := !s.warned
	s.warned = true
	s.mu.Unlock()
	if shouldWarn {
		log.Printf("[route-state] write failed; keeping route state in memory: %v", err)
	}
}

func (s *ClientRouteStore) normalizeLoadedState(state clientRouteState) (map[string]ClientRoute, map[string]map[string]string) {
	routes := make(map[string]ClientRoute)
	aliases := make(map[string]map[string]string)
	clients := make(map[string]struct{})
	now := s.now()
	for _, route := range state.Routes {
		client, clientErr := normalizeRouteClient(route.Client)
		mode, modeErr := normalizeRouteMode(route.Mode)
		if clientErr != nil || modeErr != nil ||
			(!route.ExpiresAt.IsZero() && !now.Before(route.ExpiresAt)) {
			continue
		}
		if _, ok := clients[client]; !ok {
			if len(clients) >= maxRouteClients {
				continue
			}
			clients[client] = struct{}{}
		}
		route.Client, route.Mode = client, mode
		routes[client] = route
	}
	for client, entries := range state.Aliases {
		normalizedClient, err := normalizeRouteClient(client)
		if err != nil {
			continue
		}
		if _, ok := clients[normalizedClient]; !ok {
			if len(clients) >= maxRouteClients {
				continue
			}
			clients[normalizedClient] = struct{}{}
		}
		normalized := make(map[string]string)
		for alias, model := range entries {
			alias, model = strings.TrimSpace(alias), strings.TrimSpace(model)
			if alias != "" && model != "" && len(normalized) < maxRouteAliases {
				normalized[alias] = model
			}
		}
		aliases[normalizedClient] = normalized
	}
	return routes, aliases
}

func normalizeRouteAliases(aliases map[string]string) (map[string]string, error) {
	if len(aliases) > maxRouteAliases {
		return nil, fmt.Errorf("too many aliases")
	}
	normalized := make(map[string]string, len(aliases))
	for alias, model := range aliases {
		alias = strings.TrimSpace(alias)
		model = strings.TrimSpace(model)
		if alias == "" || model == "" {
			return nil, fmt.Errorf("alias and model are required")
		}
		normalized[alias] = model
	}
	return normalized, nil
}

func (s *ClientRouteStore) canAddClientLocked(client string) bool {
	if _, ok := s.routes[client]; ok {
		return true
	}
	if _, ok := s.aliases[client]; ok {
		return true
	}
	clients := make(map[string]struct{}, len(s.routes)+len(s.aliases))
	for existing := range s.routes {
		clients[existing] = struct{}{}
	}
	for existing := range s.aliases {
		clients[existing] = struct{}{}
	}
	return len(clients) < maxRouteClients
}

func errorsIsNotExist(err error) bool {
	return err != nil && os.IsNotExist(err)
}

func writeOpenAIError(w http.ResponseWriter, status int, errorType, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"message": message,
		"type":    errorType,
		"code":    code,
	}})
}

// wellKnownRouteClients are the names of the bridge's own front ends: what
// clientTokenName gives the admin token, and what the CLI, the WebUI and the
// Telegram bot send in X-Tiiny-Client.
var wellKnownRouteClients = []string{clientNameAdmin, "cli", "webui", "telegram"}

// clientTokenNames returns the client names configured in --client-tokens
// ("name=token[:option...]", comma separated), lower-cased the way a request
// with that token is named. Token values never leave this function.
func clientTokenNames(spec string) []string {
	names := []string{}
	for _, entry := range strings.Split(spec, ",") {
		pair, _, _ := strings.Cut(strings.TrimSpace(entry), ":")
		name, secret, ok := strings.Cut(pair, "=")
		name, secret = strings.TrimSpace(name), strings.TrimSpace(secret)
		if ok && name != "" && secret != "" {
			names = append(names, strings.ToLower(name))
		}
	}
	return names
}

// listedRoutes returns the stored routes plus the well-known clients and the
// configured client-token names in their effective mode. Without them a
// client that never had a route stored could not be found, and so not be
// moved out of local mode, in the WebUI.
func (b *Bridge) listedRoutes() []ClientRoute {
	routes := b.routes.List()
	listed := make(map[string]bool, len(routes))
	for _, route := range routes {
		listed[route.Client] = true
	}
	names := append(append([]string{}, wellKnownRouteClients...), clientTokenNames(b.cfg.ClientTokens)...)
	if !b.bridgeAuthConfigured() {
		names = append(names, clientNameLocal)
	}
	for _, name := range names {
		if !listed[name] {
			listed[name] = true
			routes = append(routes, b.routes.Get(name))
		}
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Client < routes[j].Client })
	return routes
}

func (b *Bridge) handleRouterRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		client := strings.TrimSpace(r.URL.Query().Get("client"))
		if client != "" {
			writeJSON(w, http.StatusOK, b.routes.Get(client))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"routes": b.listedRoutes()})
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
