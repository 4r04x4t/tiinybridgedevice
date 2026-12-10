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
// countJSONValues counts them on the bytes: every node, keys excluded.
func treeValueCount(v any) int {
	count := 1
	switch node := v.(type) {
	case map[string]any:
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
		{`{}`, 1},
		{`[]`, 1},
		{`[{},{}]`, 3},
		{`[ 1 , 2 ]`, 3},
		{`{"a":1,"b":[1,2]}`, 5},
		{`{"k,{[":"v\"],[{"}`, 2},
		{`["\\",1]`, 3},
		{`["\\\"",1]`, 3},
		{`["",",1]`, 3},
		{`[[],[[]],{}]`, 5},
		{`{"a":{"b":{}}}`, 3},
		{`{"messages":[{"role":"user","content":"hi, [there]"}]}`, 5},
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
	raw := []byte(`[1,"2",{"three":3}]`) // 5 values
	if jsonValueCountExceeds(raw, 5) {
		t.Error("5 values with a limit of 5 must pass")
	}
	if !jsonValueCountExceeds(raw, 4) {
		t.Error("5 values with a limit of 4 must be refused")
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

// jsonBodyOfValues builds a body of about size bytes with at most limit
// values: limit-2 copies of item in a "messages" array, padded with one
// string to the size.
func jsonBodyOfValues(item string, perItem, limit, size int) []byte {
	n := (limit - 3) / perItem
	body := `{"messages":[` + strings.Repeat(item+",", n-1) + item + `],"pad":"`
	if pad := size - len(body) - 2; pad > 0 {
		body += strings.Repeat("p", pad)
	}
	return []byte(body + `"}`)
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

// A 1 MiB body that is just within the router's derived limit of 65536
// values. The numbers are recorded in docs/tasks/BUDGET.md; the gate runs this
// test on 386 as well, where pointers and ints are 32 bits as on the router.
func TestDecodeAtTheJSONValueLimitStaysBounded(t *testing.T) {
	limit := effectiveMaxJSONValues(Config{MaxBodyBytes: 1 << 20})
	shapes := []struct {
		name    string
		item    string
		perItem int
	}{
		{"empty objects", `{}`, 1},
		{"one-key objects", `{"a":1}`, 2},
		{"two-key messages", `{"role":"user","content":"hello there"}`, 3},
		{"short strings", `"abcdefghijklmn"`, 1},
		{"numbers", `1.25`, 1},
		{"empty arrays", `[]`, 1},
	}
	worst := uint64(0)
	for _, shape := range shapes {
		raw := jsonBodyOfValues(shape.item, shape.perItem, limit, 1<<20)
		if jsonValueCountExceeds(raw, limit) {
			t.Fatalf("%s: the test body is over the limit", shape.name)
		}
		added := heapAfterDecode(t, raw)
		t.Logf("%-17s body %7d bytes, %6d values, decoded heap +%d bytes (%s)",
			shape.name, len(raw), countJSONValues(raw, 1<<30), added, runtime.GOARCH)
		worst = max(worst, added)
	}
	// Measured on 386: 7.3 MiB for one-key objects, the worst shape. Without
	// the limit, 1 MiB of them added 26 MiB and 1 MiB of empty objects 13.5 MiB.
	// Pointers and interfaces are twice as large on 64-bit hosts.
	bound := uint64(9<<20) * uint64(strconv.IntSize/32)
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
