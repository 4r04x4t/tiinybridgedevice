package main

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// referenceContextTrim is the original quadratic trim, kept here only to pin
// which messages the linear version keeps.
func referenceContextTrim(msgs []any, maxContextChars int) ([]any, bool) {
	if len(msgs) <= 2 || estimateMessagesChars(msgs) <= maxContextChars {
		return msgs, false
	}
	var head, tail []any
	for _, m := range msgs {
		mm, isMap := m.(map[string]any)
		role, _ := mm["role"].(string)
		if isMap && (role == "system" || role == "developer") && len(tail) == 0 {
			head = append(head, m)
		} else {
			tail = append(tail, m)
		}
	}
	trimmed := false
	for len(tail) > 1 && estimateMessagesChars(append(append([]any{}, head...), tail...)) > maxContextChars {
		tail = tail[1:]
		trimmed = true
	}
	if !trimmed {
		return msgs, false
	}
	return append(head, tail...), true
}

func trimTestMessage(role, content string) map[string]any {
	return map[string]any{"role": role, "content": content}
}

func randomTrimMessages(rng *rand.Rand) []any {
	roles := []string{"system", "developer", "user", "assistant", "tool"}
	n := rng.Intn(14)
	msgs := make([]any, 0, n)
	for i := 0; i < n; i++ {
		switch rng.Intn(12) {
		case 0:
			msgs = append(msgs, fmt.Sprintf("raw-%d", i)) // not a map: always in the tail
		case 1:
			msgs = append(msgs, map[string]any{"role": "user", "content": math.Inf(1)}) // does not marshal: counts 0
		default:
			msgs = append(msgs, trimTestMessage(roles[rng.Intn(len(roles))], strings.Repeat("x", rng.Intn(120))))
		}
	}
	return msgs
}

func TestContextTrimKeepsTheSameMessages(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 2000; i++ {
		msgs := randomTrimMessages(rng)
		limit := 1 + rng.Intn(estimateMessagesChars(msgs)+50) // 0 turns the trim off
		want, wantTrimmed := referenceContextTrim(msgs, limit)
		req := map[string]any{"messages": msgs}
		gotTrimmed := applyTokenGuardrails(req, 0, limit)
		if gotTrimmed != wantTrimmed || !reflect.DeepEqual(req["messages"], want) {
			t.Fatalf("case %d (limit %d): trimmed=%v messages=%v, want trimmed=%v messages=%v",
				i, limit, gotTrimmed, req["messages"], wantTrimmed, want)
		}
	}
}

func TestContextTrimKeepsLeadingSystemAndNewestTurns(t *testing.T) {
	sys := trimTestMessage("system", "rules")
	dev := trimTestMessage("developer", "style")
	midSys := trimTestMessage("system", "late system note")
	latest := trimTestMessage("user", "latest question")
	msgs := []any{sys, dev,
		trimTestMessage("user", strings.Repeat("a", 200)),
		midSys,
		trimTestMessage("assistant", strings.Repeat("b", 200)),
		latest,
	}
	req := map[string]any{"messages": msgs}
	limit := estimateMessagesChars([]any{sys, dev, latest})
	if !applyTokenGuardrails(req, 0, limit) {
		t.Fatal("expected trimming")
	}
	if got := req["messages"].([]any); !reflect.DeepEqual(got, []any{sys, dev, latest}) {
		t.Fatalf("kept %v, want the leading system/developer messages and the newest turn", got)
	}
	// Over budget even with one turn left: the newest turn always stays.
	req = map[string]any{"messages": msgs}
	if !applyTokenGuardrails(req, 0, 1) || !reflect.DeepEqual(req["messages"], []any{sys, dev, latest}) {
		t.Fatalf("kept %v, want the newest turn to stay", req["messages"])
	}
}

// The trim must cost one marshal per message, not one per message per
// dropped message: a long history of short turns used to cost O(n^2)
// marshals and hundreds of MB of garbage on the router.
func TestContextTrimWorkIsLinear(t *testing.T) {
	const n = 400
	msgs := []any{trimTestMessage("system", "rules")}
	for i := 0; i < n; i++ {
		msgs = append(msgs, trimTestMessage("user", fmt.Sprintf("turn %03d %s", i, strings.Repeat("z", 80))))
	}
	allocs := testing.AllocsPerRun(3, func() {
		req := map[string]any{"messages": msgs}
		if !applyTokenGuardrails(req, 0, 2000) {
			t.Fatal("expected trimming")
		}
	})
	if limit := float64(40 * n); allocs > limit {
		t.Fatalf("trim of %d messages made %.0f allocations, want at most %.0f (linear in the message count)", n, allocs, limit)
	}
}
