package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// io.ReadAll grows its buffer step by step and allocates almost five times the
// body, which a coding agent sends with every turn.
func TestDeclaredBodyIsReadIntoOneBuffer(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 800<<10)
	result := testing.Benchmark(func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			got, err := readRequestBody(bytes.NewReader(body), int64(len(body)))
			if err != nil || len(got) != len(body) {
				b.Fatalf("read %d bytes, err %v", len(got), err)
			}
		}
	})
	if perRead := result.AllocedBytesPerOp(); perRead > int64(len(body))*5/4 {
		t.Fatalf("reading a %d byte body allocates %d bytes", len(body), perRead)
	}
}

func TestReadRequestBodyKeepsTheReadAllContract(t *testing.T) {
	broken := errors.New("client went away")
	cases := []struct {
		name     string
		body     io.Reader
		declared int64
		want     string
		err      error
	}{
		{"chunked, no declared size", strings.NewReader("hello"), -1, "hello", nil},
		{"declared size", strings.NewReader("hello"), 5, "hello", nil},
		{"one byte at a time", iotest.OneByteReader(strings.NewReader("hello")), 5, "hello", nil},
		{"longer than declared", strings.NewReader(strings.Repeat("a", 2000)), 5, strings.Repeat("a", 2000), nil},
		{"declared beyond any cap", strings.NewReader("hello"), 1 << 40, "hello", nil},
		{"read error keeps what was read", io.MultiReader(strings.NewReader("he"), iotest.ErrReader(broken)), 5, "he", broken},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readRequestBody(tc.body, tc.declared)
			if string(got) != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("got %d bytes, err %v; want %d bytes, err %v", len(got), err, len(tc.want), tc.err)
			}
		})
	}
}
