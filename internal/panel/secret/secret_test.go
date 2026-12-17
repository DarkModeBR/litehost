package secret

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSealOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "secret.key")
	box, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("perm = %v", fi.Mode().Perm())
		}
	}
	sealed := box.Seal([]byte("segredo"))
	got, err := box.Open(sealed)
	if err != nil || string(got) != "segredo" {
		t.Fatalf("got %q err %v", got, err)
	}
	if bytes.Contains(sealed, []byte("segredo")) {
		t.Fatal("plaintext leaked")
	}
	if bytes.Equal(box.Seal([]byte("x")), box.Seal([]byte("x"))) {
		t.Fatal("nonce reused")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := box.Open(sealed); err == nil {
		t.Fatal("tampered must fail")
	}
	if _, err := box.Open([]byte("curto")); err == nil {
		t.Fatal("short must fail")
	}
	// reload gives same key
	box2, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := box2.Open(box.Seal([]byte("a"))); err != nil || string(got) != "a" {
		t.Fatal("reload mismatch")
	}
}

func TestBadKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKey(path); err == nil {
		t.Fatal("expected error for wrong size")
	}
}
