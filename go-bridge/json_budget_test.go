package main

import (
	"encoding/json"
	"flag"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// treeValueCount counts the values of a decoded document the way
// countJSONValues counts them on the bytes: every node, keys excluded, and an
// object as jsonObjectWeight.
func treeValueCount(v any) int {
	count := 1
	switch node := v.(type) {
	case map[string]any:
		count = jsonObjectWeight
		for _, child := range node {
			count += treeValueCount(child)
		}
	case []any:
		for _, child := range node {
			count += treeValueCount(child)
		}
	}
	return count
}

func TestCountJSONValues(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{``, 0},
		{" \n\t", 0},
		{`5`, 1},
		{`"a,b{[:"`, 1},
		{`{}`, 4},
		{`[]`, 1},
		{`[{},{}]`, 9},
		{`[ 1 , 2 ]`, 3},
		{`{"a":1,"b":[1,2]}`, 8},
		{`{"k,{[":"v\"],[{"}`, 5},
		{`["\\",1]`, 3},
		{`["\\\"",1]`, 3},
		{`["",",1]`, 3},
		{`[[],[[]],{}]`, 8},
		{`{"a":{"b":{}}}`, 12},
		{`{"messages":[{"role":"user","content":"hi, [there]"}]}`, 11},
		{`["abc`, 2},
		{`["abc\`, 2},
	}
	for _, tc := range cases {
		if got := countJSONValues([]byte(tc.raw), 1<<30); got != tc.want {
			t.Errorf("countJSONValues(%q) = %d, want %d", tc.raw, got, tc.want)
		}
		var decoded any
		if json.Unmarshal([]byte(tc.raw), &decoded) == nil && treeValueCount(decoded) != tc.want {
			t.Errorf("%q: the decoder sees %d values, the table says %d", tc.raw, treeValueCount(decoded), tc.want)
		}
	}
}

func TestJSONValueCountExceedsAtTheLimit(t *testing.T) {
	raw := []byte(`[1,"2",{"three":3}]`) // 8: three values and an object
	if jsonValueCountExceeds(raw, 8) {
		t.Error("8 values with a limit of 8 must pass")
	}
	if !jsonValueCountExceeds(raw, 7) {
		t.Error("8 values with a limit of 7 must be refused")
	}
	if jsonValueCountExceeds(raw, 0) || jsonValueCountExceeds(raw, -1) {
		t.Error("a limit of 0 or less turns the check off")
	}
	if jsonValueCountExceeds(nil, 1) {
		t.Error("an empty body has no values")
	}
	many := []byte("[" + strings.Repeat("1,", 100000) + "1]")
	if got := countJSONValues(many, 10); got != 11 {
		t.Errorf("the count stops just past the limit: got %d, want 11", got)
	}
}

// The counter runs on the bytes already read and allocates nothing, so it
// does not add to the memory it protects.
func TestCountJSONValuesDoesNotAllocate(t *testing.T) {
	raw := []byte(`{"messages":[` + strings.Repeat(`{"role":"user","content":"a \"quoted\" \\ text, [x]"},`, 2000) + `{}]}`)
	allocs := testing.AllocsPerRun(5, func() { countJSONValues(raw, 1<<30) })
	if allocs != 0 {
		t.Fatalf("countJSONValues allocated %.0f times per run, want 0", allocs)
	}
}

func TestEffectiveMaxJSONValues(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want int
	}{
		{"derived from the 4 MiB default cap", Config{}, 262144},
		{"derived from the router's 1 MiB cap", Config{MaxBodyBytes: 1 << 20}, 65536},
		{"explicit value wins", Config{MaxBodyBytes: 1 << 20, MaxJSONValues: 5000}, 5000},
		{"tiny cap keeps a floor", Config{MaxBodyBytes: 1000}, 1024},
		{"huge cap stays in range", Config{MaxBodyBytes: 1 << 40}, 1 << 26},
	}
	for _, tc := range cases {
		if got := effectiveMaxJSONValues(tc.cfg); got != tc.want {
			t.Errorf("%s: effectiveMaxJSONValues = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestMaxJSONValuesFlagAndEnvironment(t *testing.T) {
	cases := []struct {
		name string
		env  string
		args []string
		want int
	}{
		{"default is derived", "", nil, 262144},
		{"environment", "100000", nil, 100000},
		{"flag wins over environment", "100000", []string{"--max-json-values", "2048"}, 2048},
		{"zero means derived", "0", nil, 262144},
		{"negative means derived", "-3", nil, 262144},
		{"invalid means derived", "lots", nil, 262144},
		{"derived follows the body cap flag", "", []string{"--max-body-bytes", "1048576"}, 65536},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TIINY_MAX_JSON_VALUES", tc.env)
			t.Setenv("TIINY_MAX_BODY_BYTES", "")
			var cfg Config
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			registerBodyLimitFlag(fs, &cfg)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if got := (&Bridge{cfg: cfg}).maxJSONValues(); got != tc.want {
				t.Fatalf("maxJSONValues() = %d, want %d", got, tc.want)
			}
		})
	}
}

// jsonBodyOfValues builds a body of about size bytes that counts at most
// limit: as many copies of item as fit in a "messages" array, padded with one
// string to the size.
func jsonBodyOfValues(item string, limit, size int) []byte {
	overhead := countJSONValues([]byte(`{"messages":[],"pad":""}`), 1<<30)
	n := (limit - overhead) / countJSONValues([]byte(item), 1<<30)
	body := `{"messages":[` + strings.Repeat(item+",", n-1) + item + `],"pad":"`
	if pad := size - len(body) - 2; pad > 0 {
		body += strings.Repeat("p", pad)
	}
	return []byte(body + `"}`)
}

// nestedJSON wraps inner in depth one-key objects: {"a":{"a":...inner}}.
func nestedJSON(inner string, depth int) string {
	return strings.Repeat(`{"a":`, depth) + inner + strings.Repeat("}", depth)
}

// heapAfterDecode returns the live heap a decode of raw into map[string]any
// adds, with raw itself kept alive as the handlers keep it.
func heapAfterDecode(t *testing.T, raw []byte) uint64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(decoded)
	runtime.KeepAlive(raw)
	if after.HeapAlloc < before.HeapAlloc {
		return 0
	}
	return after.HeapAlloc - before.HeapAlloc
}

// A body of up to 1 MiB that is just within the router's derived limit of
// 65536, in the shapes that cost the most heap per counted value. The numbers
// are recorded in docs/tasks/BUDGET.md; the gate runs this test on 386 as
// well, where pointers and ints are 32 bits as on the router.
func TestDecodeAtTheJSONValueLimitStaysBounded(t *testing.T) {
	limit := effectiveMaxJSONValues(Config{MaxBodyBytes: 1 << 20})
	shapes := []struct{ name, item string }{
		{"empty objects", `{}`},
		{"one-key objects", `{"a":1}`},
		{"nested one-key", nestedJSON(`1`, 1000)},
		{"nested empty", nestedJSON(`{}`, 1000)},
		{"nine-key objects", `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9}`},
		{"two-key messages", `{"role":"user","content":"hello there"}`},
		{"short strings", `"abcdefghijk"`},
		{"numbers", `1.25`},
		{"empty arrays", `[]`},
		{"nested arrays", strings.Repeat("[", 1000) + strings.Repeat("]", 1000)},
	}
	worst := uint64(0)
	for _, shape := range shapes {
		raw := jsonBodyOfValues(shape.item, limit, 1<<20)
		if jsonValueCountExceeds(raw, limit) {
			t.Fatalf("%s: the test body is over the limit", shape.name)
		}
		added := heapAfterDecode(t, raw)
		t.Logf("%-17s body %7d bytes, %6d counted, decoded heap +%d bytes (%s)",
			shape.name, len(raw), countJSONValues(raw, 1<<30), added, runtime.GOARCH)
		worst = max(worst, added)
	}
	// Pointers and interfaces are twice as large on 64-bit hosts.
	bound := uint64(5<<20) * uint64(strconv.IntSize/32)
	if worst > bound {
		t.Fatalf("decoding a body within the limit added %d bytes, want at most %d", worst, bound)
	}
}

// The router sets the body cap in the init script, so the value limit must be
// settable and forwarded there too; empty keeps the derived default.
func TestShippedInitScriptForwardsMaxJSONValues(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	if !strings.Contains(script, "\nTIINY_MAX_JSON_VALUES=\"\"") {
		t.Error("init script does not define TIINY_MAX_JSON_VALUES=\"\" (derived default)")
	}
	if !strings.Contains(script, `[ -n "$TIINY_MAX_JSON_VALUES" ] && procd_append_param env "TIINY_MAX_JSON_VALUES=$TIINY_MAX_JSON_VALUES"`) {
		t.Error("init script does not forward TIINY_MAX_JSON_VALUES to the service")
	}
}
