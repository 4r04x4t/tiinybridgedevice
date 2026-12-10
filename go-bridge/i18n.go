package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Translations are plain data: one flat JSON object per language in
// locales/<lang>.json, embedded into the binary. See docs/TRANSLATING.md.
//
//go:embed locales/*.json
var embeddedLocales embed.FS

const (
	i18nBaseLang = "en"
	// The router has very little RAM: English stays parsed, every other
	// language is parsed on first use and only a few are kept.
	i18nMaxCachedLocales = 4
	i18nMaxLocaleBytes   = 64 << 10
	// A hostile Accept-Language header must not turn into unbounded work.
	i18nMaxAcceptLangs = 16
	i18nCacheControl   = "public, max-age=300"
)

// i18n is the process-wide catalog. The default language lives here and not on
// the Bridge because package-level helpers (for example webSearchDDG) produce
// user-facing text without a Bridge at hand.
var i18n = newI18nCatalog(embeddedLocales, "locales")

type i18nCatalog struct {
	fsys fs.FS
	dir  string

	mu          sync.Mutex
	base        map[string]string            // English, parsed once and kept
	cache       map[string]map[string]string // parsed non-English locales
	recent      []string                     // cache keys, least recently used first
	languages   []string                     // available tags, English first
	defaultLang string
}

func newI18nCatalog(fsys fs.FS, dir string) *i18nCatalog {
	return &i18nCatalog{
		fsys:        fsys,
		dir:         dir,
		cache:       make(map[string]map[string]string, i18nMaxCachedLocales),
		defaultLang: i18nBaseLang,
	}
}

// normalizeLang reduces a BCP 47 style tag to its primary language subtag:
// "hu-HU", "HU" and "hu_HU" all become "hu". The primary subtag must be two
// or three ASCII letters and any further subtags short alphanumerics;
// everything else is rejected.
func normalizeLang(raw string) (string, bool) {
	tag := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "_", "-")
	subtags := strings.Split(tag, "-")
	if len(subtags) > 4 || len(subtags[0]) < 2 || len(subtags[0]) > 3 {
		return "", false
	}
	for i, subtag := range subtags {
		if subtag == "" || len(subtag) > 8 || !isLangSubtag(subtag, i > 0) {
			return "", false
		}
	}
	return subtags[0], true
}

func isLangSubtag(subtag string, allowDigits bool) bool {
	for i := 0; i < len(subtag); i++ {
		ch := subtag[i]
		isLetter := ch >= 'a' && ch <= 'z'
		if !isLetter && !(allowDigits && ch >= '0' && ch <= '9') {
			return false
		}
	}
	return true
}

// available lists the languages that have a locale file, English first.
func (c *i18nCatalog) available() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.languagesLocked()...)
}

func (c *i18nCatalog) languagesLocked() []string {
	if c.languages != nil {
		return c.languages
	}
	langs := []string{i18nBaseLang}
	entries, _ := fs.ReadDir(c.fsys, c.dir)
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".json")
		if entry.IsDir() || name == entry.Name() || name == i18nBaseLang {
			continue
		}
		if lang, ok := normalizeLang(name); ok && lang == name {
			langs = append(langs, lang)
		}
	}
	sort.Strings(langs[1:])
	c.languages = langs
	return langs
}

func (c *i18nCatalog) hasLocked(lang string) bool {
	for _, known := range c.languagesLocked() {
		if known == lang {
			return true
		}
	}
	return false
}

func (c *i18nCatalog) readLocale(lang string) (map[string]string, error) {
	file, err := c.fsys.Open(path.Join(c.dir, lang+".json"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, i18nMaxLocaleBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > i18nMaxLocaleBytes {
		return nil, fmt.Errorf("locale file exceeds %d bytes", i18nMaxLocaleBytes)
	}
	var texts map[string]string
	if err := json.Unmarshal(raw, &texts); err != nil {
		return nil, err
	}
	return texts, nil
}

func (c *i18nCatalog) baseLocked() map[string]string {
	if c.base != nil {
		return c.base
	}
	texts, err := c.readLocale(i18nBaseLang)
	if err != nil {
		log.Printf("[i18n] base locale %q is unusable: %v", i18nBaseLang, err)
		texts = map[string]string{}
	}
	c.base = texts
	return c.base
}

// localeLocked returns the parsed translation for a non-English language, or
// nil when there is none. An unreadable file is cached as empty so that a
// broken translation costs one parse and one log line, not one per lookup.
func (c *i18nCatalog) localeLocked(lang string) map[string]string {
	if lang == i18nBaseLang || !c.hasLocked(lang) {
		return nil
	}
	if texts, ok := c.cache[lang]; ok {
		c.touchLocked(lang)
		return texts
	}
	texts, err := c.readLocale(lang)
	if err != nil {
		log.Printf("[i18n] locale %q is unusable, using English: %v", lang, err)
		texts = map[string]string{}
	}
	base := c.baseLocked()
	for key := range texts {
		if _, known := base[key]; !known {
			delete(texts, key)
		}
	}
	if len(c.recent) >= i18nMaxCachedLocales {
		delete(c.cache, c.recent[0])
		c.recent = c.recent[:copy(c.recent, c.recent[1:])]
	}
	c.cache[lang] = texts
	c.recent = append(c.recent, lang)
	return texts
}

func (c *i18nCatalog) touchLocked(lang string) {
	for i, cached := range c.recent {
		if cached == lang {
			copy(c.recent[i:], c.recent[i+1:])
			c.recent[len(c.recent)-1] = lang
			return
		}
	}
}

func (c *i18nCatalog) lookup(lang, key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if text, ok := c.localeLocked(lang)[key]; ok {
		return text
	}
	if text, ok := c.baseLocked()[key]; ok {
		return text
	}
	return key
}

// tr returns the text for key in lang, falling back to English and then to
// the key itself. args are placeholder name/value pairs: tr("hu", "k",
// "model", id) replaces "{model}". Substitution is a single pass, so a value
// that happens to contain "{...}" is never expanded again.
func (c *i18nCatalog) tr(lang, key string, args ...string) string {
	text := c.lookup(lang, key)
	if len(args) < 2 || !strings.Contains(text, "{") {
		return text
	}
	pairs := make([]string, 0, len(args))
	for i := 0; i+1 < len(args); i += 2 {
		pairs = append(pairs, "{"+args[i]+"}", args[i+1])
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// merged returns the English catalog overlaid with the translation for lang.
func (c *i18nCatalog) merged(lang string) (map[string]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasLocked(lang) {
		return nil, false
	}
	base := c.baseLocked()
	out := make(map[string]string, len(base))
	for key, text := range base {
		out[key] = text
	}
	for key, text := range c.localeLocked(lang) {
		out[key] = text
	}
	return out, true
}

func (c *i18nCatalog) defaultLanguage() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.defaultLang
}

// setDefault selects the bridge default language. An empty value means
// English; ok is false when raw names a language without a locale file, in
// which case English is used.
func (c *i18nCatalog) setDefault(raw string) (lang string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.defaultLang = i18nBaseLang
	if strings.TrimSpace(raw) == "" {
		return c.defaultLang, true
	}
	lang, valid := normalizeLang(raw)
	if !valid || !c.hasLocked(lang) {
		return c.defaultLang, false
	}
	c.defaultLang = lang
	return lang, true
}

// pick returns the first candidate that names an available language, or the
// bridge default.
func (c *i18nCatalog) pick(candidates ...string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, candidate := range candidates {
		if lang, ok := normalizeLang(candidate); ok && c.hasLocked(lang) {
			return lang
		}
	}
	return c.defaultLang
}

// langForRequest chooses the language for an HTTP client from Accept-Language.
func (c *i18nCatalog) langForRequest(r *http.Request) string {
	return c.pick(parseAcceptLanguage(r.Header.Get("Accept-Language"))...)
}

// langForTelegram chooses the reply language from a Telegram user's
// language_code.
func (c *i18nCatalog) langForTelegram(languageCode string) string {
	return c.pick(languageCode)
}

// parseAcceptLanguage returns the header's language ranges, most preferred
// first. Ranges with q=0 or an unreadable q are dropped.
func parseAcceptLanguage(header string) []string {
	type weighted struct {
		tag string
		q   float64
	}
	parts := strings.SplitN(header, ",", i18nMaxAcceptLangs+1)
	if len(parts) > i18nMaxAcceptLangs {
		parts = parts[:i18nMaxAcceptLangs]
	}
	ranges := make([]weighted, 0, len(parts))
	for _, part := range parts {
		tag, params, _ := strings.Cut(part, ";")
		q := 1.0
		if value, found := strings.CutPrefix(strings.TrimSpace(params), "q="); found {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				continue
			}
			q = parsed
		}
		if tag = strings.TrimSpace(tag); tag != "" && q > 0 {
			ranges = append(ranges, weighted{tag, q})
		}
	}
	sort.SliceStable(ranges, func(i, j int) bool { return ranges[i].q > ranges[j].q })
	tags := make([]string, len(ranges))
	for i, item := range ranges {
		tags[i] = item.tag
	}
	return tags
}

// applyDefaultLanguage sets the bridge default language from --lang.
func applyDefaultLanguage(raw string) {
	if lang, ok := i18n.setDefault(raw); !ok {
		log.Printf("[i18n] unknown language %q; using %q", raw, lang)
	}
}

func tr(lang, key string, args ...string) string {
	return i18n.tr(lang, key, args...)
}

type i18nLangKey struct{}

// withLang records the language of the person a reply is meant for, so that
// helpers deep in a call chain can answer in it without extra parameters.
func withLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, i18nLangKey{}, lang)
}

// langFromContext returns the language set by withLang, or the bridge default.
func langFromContext(ctx context.Context) string {
	if lang, ok := ctx.Value(i18nLangKey{}).(string); ok && lang != "" {
		return lang
	}
	return i18n.defaultLanguage()
}

func trCtx(ctx context.Context, key string, args ...string) string {
	return i18n.tr(langFromContext(ctx), key, args...)
}

func (b *Bridge) handleI18n(w http.ResponseWriter, r *http.Request) {
	i18n.serveHTTP(w, r)
}

// serveHTTP answers GET /i18n (index) and GET /i18n/<lang>.json (merged
// catalog). Both are public: the catalog holds UI texts only.
func (c *i18nCatalog) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	if r.URL.Path == "/i18n" {
		w.Header().Set("Cache-Control", "no-cache")
		writeJSON(w, http.StatusOK, map[string]any{"default": c.defaultLanguage(), "languages": c.available()})
		return
	}
	name, isJSON := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/i18n/"), ".json")
	lang, valid := normalizeLang(name)
	texts, found := map[string]string(nil), false
	if isJSON && valid {
		texts, found = c.merged(lang)
	}
	if !found {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "language_not_found", "no such language")
		return
	}
	w.Header().Set("Cache-Control", i18nCacheControl)
	w.Header().Set("Content-Language", lang)
	writeJSON(w, http.StatusOK, texts)
}
