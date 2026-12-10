package main

import (
	"math"
	"testing"
)

// The auto-compact default is 68% of the context window. On the 32-bit router
// int is 32 bits, so the product must not overflow for a large window.
func TestDefaultAutoCompactLimitDoesNotOverflow(t *testing.T) {
	cases := []struct{ window, want int }{
		{0, 0},
		{32768, 22282},
		{262144, 178257},
		{math.MaxInt32, 1460288879},
	}
	for _, c := range cases {
		if got := defaultAutoCompactLimit(c.window); got != c.want {
			t.Fatalf("defaultAutoCompactLimit(%d) = %d, want %d", c.window, got, c.want)
		}
	}
}
