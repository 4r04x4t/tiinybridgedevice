package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// Decoding JSON into map[string]any costs far more memory than the body: on
// 32-bit, a 1 MiB body of small objects grows to more than 26 MiB of live
// heap, while the router has about 8 MB free. The body cap counts bytes only,
// so a request body is also refused when it holds more JSON values than the
// limit, counted on the bytes already read and before anything is decoded.

// jsonObjectWeight is what one object counts toward the limit. A decoded
// object with members costs about 190 bytes of heap on 32-bit (map header and
// one bucket), a string, number or array 25 to 40, so an object counts as 4
// values and the limit bounds the heap whatever the shape of the body.
const jsonObjectWeight = 4

// jsonBytesPerValue derives the default value limit from the body cap: one
// value per 16 bytes, 65536 at the router's 1 MiB and 262144 at 4 MiB.
const jsonBytesPerValue = 16

// Bounds of the derived limit: a tiny body cap still allows a small chat, and
// a huge one stays far below the 32-bit int range.
const (
	minDerivedJSONValues = 1024
	maxDerivedJSONValues = 1 << 26
)

var errTooManyJSONValues = errors.New("request has too many JSON values")

// registerJSONValuesFlag adds --max-json-values, whose default comes from
// TIINY_MAX_JSON_VALUES.
func registerJSONValuesFlag(fs *flag.FlagSet, cfg *Config) {
	fs.IntVar(&cfg.MaxJSONValues, "max-json-values", maxJSONValuesFromEnv(),
		"Most JSON values a request body may hold before it is decoded (0 = body cap / 16)")
}

// maxJSONValuesFromEnv reads TIINY_MAX_JSON_VALUES; a missing, invalid or
// non-positive value means the limit derived from the body cap.
func maxJSONValuesFromEnv() int {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("TIINY_MAX_JSON_VALUES")), 10, 32)
	if err != nil || value <= 0 {
		return 0
	}
	return int(value)
}

func (b *Bridge) maxJSONValues() int {
	return effectiveMaxJSONValues(b.cfg)
}

// effectiveMaxJSONValues is the configured limit, or body cap / 16 when none
// is set.
func effectiveMaxJSONValues(cfg Config) int {
	if cfg.MaxJSONValues > 0 {
		return cfg.MaxJSONValues
	}
	derived := effectiveMaxBodyBytes(cfg) / jsonBytesPerValue
	if derived < minDerivedJSONValues {
		return minDerivedJSONValues
	}
	if derived > maxDerivedJSONValues {
		return maxDerivedJSONValues
	}
	return int(derived)
}

// countJSONValues counts the values in raw in one pass without allocating,
// and stops once the count is past limit. Object keys are not values. Every
// value is either the top-level one, the first one in a non-empty object or
// array, or follows a comma, so those are what is counted; an object adds
// jsonObjectWeight in all. Malformed input is only counted; the decoder that
// runs afterwards rejects it.
func countJSONValues(raw []byte, limit int) int {
	count := 0
	slotOpen := true // the top-level value, or the first one after '{' or '['
	for i := 0; i < len(raw) && count <= limit; i++ {
		c := raw[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		if slotOpen && c != '}' && c != ']' {
			count++
		}
		slotOpen = false
		switch c {
		case '"':
			i = jsonStringEnd(raw, i+1)
		case '{':
			count += jsonObjectWeight - 1
			slotOpen = true
		case '[':
			slotOpen = true
		case ',':
			count++
		}
	}
	return count
}

// jsonStringEnd returns the index of the quote that closes the string whose
// contents start at i, or len(raw) when the string is not closed.
func jsonStringEnd(raw []byte, i int) int {
	for i < len(raw) {
		next := bytes.IndexAny(raw[i:], `"\`)
		if next < 0 {
			return len(raw)
		}
		i += next
		if raw[i] == '"' {
			return i
		}
		i += 2 // a backslash and the byte it escapes
	}
	return len(raw)
}

// jsonValueCountExceeds reports whether raw holds more than limit values. A
// limit of 0 or less turns the check off.
func jsonValueCountExceeds(raw []byte, limit int) bool {
	return limit > 0 && countJSONValues(raw, limit) > limit
}

// decodeJSONWithin decodes raw into v unless it holds more than limit values.
func decodeJSONWithin(raw []byte, v any, limit int) error {
	if jsonValueCountExceeds(raw, limit) {
		return errTooManyJSONValues
	}
	return json.Unmarshal(raw, v)
}

func tooManyJSONValuesMessage(limit int) string {
	return fmt.Sprintf("request has more than %d JSON values, more than the bridge decodes; shorten the conversation history", limit)
}

// writeTooManyJSONValues answers 413 request_too_large in the error shape of
// the route (Anthropic or OpenAI).
func writeTooManyJSONValues(w http.ResponseWriter, r *http.Request, limit int) {
	writeRequestTooLarge(w, r, tooManyJSONValuesMessage(limit))
}

// refuseTooManyJSONValues answers 413 and returns true when raw holds more
// JSON values than the limit, so the caller does not decode it.
func (b *Bridge) refuseTooManyJSONValues(w http.ResponseWriter, r *http.Request, raw []byte) bool {
	limit := b.maxJSONValues()
	if !jsonValueCountExceeds(raw, limit) {
		return false
	}
	writeTooManyJSONValues(w, r, limit)
	return true
}
