package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
)

// The external MCP registry lives in the private state directory. Server
// entries and their tokens are kept in two files, so the registry file never
// holds a credential.
const (
	extMCPStateFile  = "external_mcp.json"
	extMCPTokensFile = "external_mcp_tokens.json"
	maxExtServers    = 8
	maxExtPins       = 16
	maxExtEntryBytes = 4 * 1024
	maxExtFileBytes  = 16 * 1024
	maxExtTokenBytes = 512
	// maxExtTokensBytes fits a token of the largest size for every server in
	// its worst JSON form (each byte escaped to two, the name and the
	// punctuation): 8 x (2 x 512 + 12 + 6) + 2 = 8338 bytes.
	maxExtTokensBytes  = maxExtServers*(2*maxExtTokenBytes+extTokenEntryExtra) + 2
	extTokenEntryExtra = 12 + 6
	extTimeoutDefault  = 30
	extTimeoutMin      = 5
	// extTimeoutMax fits the PC runner: its longest command (600 s) plus the
	// 60 s it waits for an approval on its terminal.
	extTimeoutMax = 660
)

var extMCPFile = automationFile{name: extMCPStateFile, entryCap: maxExtEntryBytes, fileCap: maxExtFileBytes}

var (
	extServerNameRE = regexp.MustCompile(`^[a-z][a-z0-9]{0,11}$`)
	extToolNameRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	extSHA256RE     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// extServerEntry is one saved server. target is set by validateExtServer.
type extServerEntry struct {
	Name       string        `json:"name"`
	URL        string        `json:"url"`
	Network    string        `json:"network"`
	Enabled    bool          `json:"enabled"`
	TimeoutSec int           `json:"timeout_sec"`
	Pins       []extPinInput `json:"pins,omitempty"`
	Created    string        `json:"created,omitempty"`
	Updated    string        `json:"updated,omitempty"`
	target     extTarget
}

// clone copies the pin slice, so a change to a copy never reaches the
// current store through shared memory.
func (e extServerEntry) clone() extServerEntry {
	e.Pins = append([]extPinInput(nil), e.Pins...)
	return e
}

func (e extServerEntry) pin(tool string) (extPinInput, bool) {
	for _, pin := range e.Pins {
		if pin.Name == tool {
			return pin, true
		}
	}
	return extPinInput{}, false
}

// validateExtServer checks a server entry against the names, caps and the
// target policy of mode, and records the parsed target in e.
func validateExtServer(e *extServerEntry, mode extMCPMode, tiinyHost string) error {
	if !extServerNameRE.MatchString(e.Name) {
		return extInvalid("name must match ^[a-z][a-z0-9]{0,11}$")
	}
	if e.TimeoutSec < extTimeoutMin || e.TimeoutSec > extTimeoutMax {
		return extInvalid("timeout_sec must be %d-%d", extTimeoutMin, extTimeoutMax)
	}
	if err := validateExtPins(e.Pins); err != nil {
		return err
	}
	target, err := validateExtURL(e.Network, e.URL, mode, tiinyHost)
	if err != nil {
		return err
	}
	e.target = target
	return nil
}

func validateExtPins(pins []extPinInput) error {
	if len(pins) > maxExtPins {
		return extInvalid("at most %d pinned tools per server", maxExtPins)
	}
	seen := make(map[string]bool, len(pins))
	for _, pin := range pins {
		if !extToolNameRE.MatchString(pin.Name) {
			return extInvalid("tool name must match ^[A-Za-z0-9_-]{1,40}$")
		}
		if !extSHA256RE.MatchString(pin.SHA256) {
			return extInvalid("sha256 must be 64 lowercase hex digits")
		}
		if seen[pin.Name] {
			return extInvalid("tool %s is pinned twice", pin.Name)
		}
		seen[pin.Name] = true
	}
	return nil
}

// validExtToken accepts visible ASCII only, so a token can never split or
// add a request header.
func validExtToken(token string) bool {
	if len(token) > maxExtTokenBytes {
		return false
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= ' ' || token[i] > '~' {
			return false
		}
	}
	return true
}

// extStore holds the saved servers and tokens. Changes are copy-on-write
// and written to flash only by admin actions.
type extStore struct {
	mu      sync.Mutex
	servers map[string]extServerEntry
	tokenMu sync.Mutex
	tokens  map[string]string
}

func newExtStore() *extStore {
	return &extStore{servers: map[string]extServerEntry{}, tokens: map[string]string{}}
}

func (s *extStore) get(name string) (extServerEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.servers[name]
	return entry.clone(), ok
}

// entries returns copies of the saved servers sorted by name.
func (s *extStore) entries() []extServerEntry {
	s.mu.Lock()
	out := make([]extServerEntry, 0, len(s.servers))
	for _, entry := range s.servers {
		out = append(out, entry.clone())
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// put adds or replaces a validated entry and saves the registry.
func (s *extStore) put(e extServerEntry) error {
	e = e.clone()
	return commitAutomationChange(&s.mu, &s.servers, extMCPFile, func(next map[string]extServerEntry) error {
		if _, exists := next[e.Name]; !exists && len(next) >= maxExtServers {
			return extInvalid("at most %d servers", maxExtServers)
		}
		next[e.Name] = e
		return nil
	})
}

// restore puts back the entry saved before a failed change, or removes the
// new one. It is best effort: the change already failed.
func (s *extStore) restore(name string, previous extServerEntry, existed bool) {
	if existed {
		_ = s.put(previous)
		return
	}
	_ = commitAutomationChange(&s.mu, &s.servers, extMCPFile, func(next map[string]extServerEntry) error {
		delete(next, name)
		return nil
	})
}

// remove deletes a server and its token.
func (s *extStore) remove(name string) error {
	err := commitAutomationChange(&s.mu, &s.servers, extMCPFile, func(next map[string]extServerEntry) error {
		if _, ok := next[name]; !ok {
			return errExtMCPNotFound
		}
		delete(next, name)
		return nil
	})
	if err != nil {
		return err
	}
	_, err = s.setToken(name, new(string))
	return err
}

func (s *extStore) token(name string) string {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	return s.tokens[name]
}

// setToken applies the write-only token API: nil keeps the token, "" clears
// it. The token file is written only when the value changes. Errors never
// contain the token.
func (s *extStore) setToken(name string, token *string) (bool, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	next, raw, changed, err := s.nextTokens(name, token)
	if err != nil || !changed {
		return false, err
	}
	if err := writePrivateStateAtomic(extMCPTokensFile, raw); err != nil {
		return false, errors.New("the token file could not be saved")
	}
	s.tokens = next
	return true, nil
}

// checkToken reports whether setToken would accept token, without saving,
// so a server is never saved when its token cannot be.
func (s *extStore) checkToken(name string, token *string) error {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	_, _, _, err := s.nextTokens(name, token)
	return err
}

// nextTokens builds the token map with name's new token and its file form.
// The caller holds tokenMu.
func (s *extStore) nextTokens(name string, token *string) (map[string]string, []byte, bool, error) {
	if token == nil {
		return nil, nil, false, nil
	}
	if !validExtToken(*token) {
		return nil, nil, false, extInvalid("token must be at most %d bytes of visible ASCII", maxExtTokenBytes)
	}
	if s.tokens[name] == *token {
		return nil, nil, false, nil
	}
	next := make(map[string]string, len(s.tokens)+1)
	for key, value := range s.tokens {
		next[key] = value
	}
	if *token == "" {
		delete(next, name)
	} else {
		next[name] = *token
	}
	raw, err := encodeExtTokens(next)
	if err != nil {
		return nil, nil, false, err
	}
	if len(raw) > maxExtTokensBytes {
		return nil, nil, false, errAutomationStateTooLarge
	}
	return next, raw, true, nil
}

// encodeExtTokens writes the token map without HTML escaping, so a token
// byte takes at most two bytes in the file.
func encodeExtTokens(tokens map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(tokens); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// loadExtStore restores the registry and the tokens. Every entry is checked
// again; a bad one is dropped and logged by index only. Mode is checked when
// a server is used, not here, so switching TIINY_EXT_MCP never deletes a
// saved server at its next save.
func loadExtStore(tiinyHost string) *extStore {
	store := newExtStore()
	raws, ok := readAutomationState("ext-mcp", extMCPFile)
	if ok {
		drops := loadDrops{area: "ext-mcp"}
		for index, raw := range raws {
			entry, reason := validSavedExtServer(raw, store.servers, tiinyHost)
			if reason != "" {
				drops.drop(index, reason)
				continue
			}
			store.servers[entry.Name] = entry
		}
		drops.finish(len(store.servers))
	}
	store.tokens = readExtTokens(store.servers)
	return store
}

func validSavedExtServer(raw json.RawMessage, loaded map[string]extServerEntry, tiinyHost string) (extServerEntry, string) {
	if len(raw) > maxExtEntryBytes {
		return extServerEntry{}, "too large"
	}
	var entry extServerEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return extServerEntry{}, "not a server object"
	}
	if err := validateExtServer(&entry, extMCPAll, tiinyHost); err != nil {
		return extServerEntry{}, "failed validation"
	}
	if _, dup := loaded[entry.Name]; dup {
		return extServerEntry{}, "duplicate name"
	}
	if len(loaded) >= maxExtServers {
		return extServerEntry{}, "over the server limit"
	}
	return entry, ""
}

// readExtTokens reads the token file and keeps only tokens of known servers.
func readExtTokens(servers map[string]extServerEntry) map[string]string {
	tokens := map[string]string{}
	dir, err := ensurePrivateStateDir()
	if err != nil {
		return tokens
	}
	file, err := os.Open(filepath.Join(dir, extMCPTokensFile))
	if errors.Is(err, fs.ErrNotExist) {
		return tokens
	}
	if err != nil {
		log.Printf("[ext-mcp] ignoring %s: unreadable", extMCPTokensFile)
		return tokens
	}
	defer file.Close()
	var saved map[string]string
	raw, err := io.ReadAll(io.LimitReader(file, maxExtTokensBytes+1))
	if err != nil || len(raw) > maxExtTokensBytes || json.Unmarshal(raw, &saved) != nil {
		log.Printf("[ext-mcp] ignoring %s: unreadable or too large", extMCPTokensFile)
		return tokens
	}
	for name, token := range saved {
		if _, ok := servers[name]; ok && token != "" && validExtToken(token) {
			tokens[name] = token
		}
	}
	return tokens
}
