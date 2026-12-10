//go:build !mips && !mipsle

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMaxToken is a placeholder token of the largest allowed size. It mixes
// in the characters that JSON escapes, so the file holds its worst case.
func fakeMaxToken(i int) string {
	return fmt.Sprintf("%02d", i) + strings.Repeat(`<"\&`, (maxExtTokenBytes-2)/4) + strings.Repeat("x", (maxExtTokenBytes-2)%4)
}

// Every server may keep a token of the largest size at the same time.
func TestExtMCPTokenFileFitsEveryServerWithALargestToken(t *testing.T) {
	reg, _ := newTestExtRegistry(t, extMCPLAN, newExtFake())
	for i := 0; i < maxExtServers; i++ {
		token := fakeMaxToken(i)
		if len(token) != maxExtTokenBytes {
			t.Fatalf("fixture token is %d bytes", len(token))
		}
		in := extLANInput(fmt.Sprintf("srv%d", i))
		in.Token = &token
		if _, err := reg.Upsert(context.Background(), in); err != nil {
			t.Fatalf("server %d: %v", i, err)
		}
	}
	loaded := loadExtStore("")
	for i := 0; i < maxExtServers; i++ {
		if loaded.token(fmt.Sprintf("srv%d", i)) != fakeMaxToken(i) {
			t.Fatalf("token of srv%d not restored", i)
		}
	}
}

// A token that cannot be saved leaves no server behind that would then run
// without its token.
func TestExtMCPUpsertSavesNothingWhenTheTokenFails(t *testing.T) {
	t.Run("invalid token", func(t *testing.T) {
		reg, _ := newTestExtRegistry(t, extMCPLAN, newExtFake())
		bad := "fake token with spaces"
		in := extLANInput("srv")
		in.Token = &bad
		if _, err := reg.Upsert(context.Background(), in); !errors.Is(err, errExtMCPInvalid) {
			t.Fatalf("err = %v, want invalid", err)
		}
		if _, ok := reg.store.get("srv"); ok {
			t.Fatal("server saved without its token")
		}
	})
	t.Run("token file not writable", func(t *testing.T) {
		reg, _ := newTestExtRegistry(t, extMCPLAN, newExtFake())
		dir, err := ensurePrivateStateDir()
		if err != nil {
			t.Fatal(err)
		}
		// A directory in the token file's place makes the save fail.
		if err := os.MkdirAll(filepath.Join(dir, extMCPTokensFile, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		token := "fake-runner-token"
		in := extLANInput("srv")
		in.Token = &token
		if _, err := reg.Upsert(context.Background(), in); err == nil {
			t.Fatal("Upsert succeeded although the token was not saved")
		}
		if _, ok := reg.store.get("srv"); ok {
			t.Fatal("server kept in memory without its token")
		}
		if _, ok := loadExtStore("").get("srv"); ok {
			t.Fatal("server saved to flash without its token")
		}
	})
}

// The CLI accepts exactly what the bridge accepts: up to 512 bytes.
func TestCLIExtMCPTokenCapMatchesTheBridge(t *testing.T) {
	previous := cliExtMCPStdin
	t.Cleanup(func() { cliExtMCPStdin = previous })
	for size, ok := range map[int]bool{maxExtTokenBytes: true, maxExtTokenBytes + 1: false} {
		cliExtMCPStdin = strings.NewReader(strings.Repeat("t", size) + "\n")
		token, err := readCLIExtMCPToken(cliExtMCPAddOptions{tokenStdin: true})
		if (err == nil) != ok {
			t.Errorf("token of %d bytes: err = %v, want ok=%v", size, err, ok)
		}
		if ok && (token == nil || len(*token) != size) {
			t.Errorf("token of %d bytes not returned whole", size)
		}
	}
}
