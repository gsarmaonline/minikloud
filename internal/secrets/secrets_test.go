package secrets

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestRoundTripAndKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	a, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := a.Seal([]byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("hunter2")) {
		t.Fatal("plaintext visible in sealed value")
	}

	b, err := LoadOrCreate(path) // same key from disk
	if err != nil {
		t.Fatal(err)
	}
	plain, err := b.Open(sealed)
	if err != nil || string(plain) != "hunter2" {
		t.Fatalf("open: %q %v", plain, err)
	}

	other, _ := LoadOrCreate(filepath.Join(t.TempDir(), "other.key"))
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("opened with the wrong key")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := b.Open(sealed); err == nil {
		t.Fatal("opened tampered data")
	}
}
