package crypto

import (
	"bytes"
	"testing"
)

func mustKey() []byte {
	return []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef,
		0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
}

func newCipher(t *testing.T, key []byte) *Cipher {
	t.Helper()
	c, err := New(key)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	return c
}

func TestSealOpenRoundTrip(t *testing.T) {
	c := newCipher(t, mustKey())
	plain := []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI...secret-key-data")
	sealed, err := c.Seal(plain)
	if err != nil {
		t.Fatalf("Seal() error: %v", err)
	}
	opened, err := c.Open(sealed)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	if !bytes.Equal(plain, opened) {
		t.Errorf("round trip: got %q, want %q", opened, plain)
	}
}

func TestSealEmptyInput(t *testing.T) {
	c := newCipher(t, mustKey())
	sealed, err := c.Seal(nil)
	if err != nil {
		t.Fatalf("Seal(nil) error: %v", err)
	}
	opened, err := c.Open(sealed)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	if len(opened) != 0 {
		t.Errorf("Seal(nil) should round-trip to empty, got %d bytes", len(opened))
	}
}

func TestSealDifferentNonceEachTime(t *testing.T) {
	c := newCipher(t, mustKey())
	plain := []byte("same plaintext")
	s1, _ := c.Seal(plain)
	s2, _ := c.Seal(plain)
	if bytes.Equal(s1, s2) {
		t.Error("two Seal() calls on same plaintext should produce different ciphertexts (random nonce)")
	}
}

func TestOpenWithWrongKey(t *testing.T) {
	c1 := newCipher(t, mustKey())
	wrongKey := []byte{0xff, 0xee, 0xdd, 0xcc, 0xbb, 0xaa, 0x99, 0x88, 0x77, 0x66, 0x55, 0x44, 0x33, 0x22, 0x11, 0x00,
		0xff, 0xee, 0xdd, 0xcc, 0xbb, 0xaa, 0x99, 0x88, 0x77, 0x66, 0x55, 0x44, 0x33, 0x22, 0x11, 0x00}
	c2 := newCipher(t, wrongKey)
	sealed, _ := c1.Seal([]byte("secret"))
	if _, err := c2.Open(sealed); err == nil {
		t.Error("Open() with wrong key should fail")
	}
}

func TestOpenCorruptedCiphertext(t *testing.T) {
	c := newCipher(t, mustKey())
	sealed, _ := c.Seal([]byte("data"))
	sealed[len(sealed)-1] ^= 0xff // corrupt last byte
	if _, err := c.Open(sealed); err == nil {
		t.Error("Open() with corrupted ciphertext should fail")
	}
}

func TestOpenTruncatedCiphertext(t *testing.T) {
	c := newCipher(t, mustKey())
	sealed, _ := c.Seal([]byte("data"))
	if _, err := c.Open(sealed[:10]); err == nil {
		t.Error("Open() with truncated ciphertext should fail")
	}
}

func TestSealOpenLargeData(t *testing.T) {
	c := newCipher(t, mustKey())
	plain := bytes.Repeat([]byte("x"), 64*1024)
	sealed, err := c.Seal(plain)
	if err != nil {
		t.Fatalf("Seal() error: %v", err)
	}
	opened, err := c.Open(sealed)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	if !bytes.Equal(plain, opened) {
		t.Error("large data round trip mismatch")
	}
}

func TestSealPreservesBinaryData(t *testing.T) {
	c := newCipher(t, mustKey())
	plain := []byte{0x00, 0xff, 0x80, 0x01, 0xfe, 0x7f}
	sealed, _ := c.Seal(plain)
	opened, _ := c.Open(sealed)
	if !bytes.Equal(plain, opened) {
		t.Errorf("binary data mismatch: got %v, want %v", opened, plain)
	}
}

func TestNewWrongKeyLength(t *testing.T) {
	if _, err := New([]byte("too short")); err == nil {
		t.Error("New() with non-32-byte key should fail")
	}
}
