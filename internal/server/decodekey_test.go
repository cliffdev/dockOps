package server

import (
	"strings"
	"testing"
)

func TestDecodeHexKeyValid(t *testing.T) {
	key, err := decodeHexKey("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("decodeHexKey() error: %v", err)
	}
	if len(key) != 32 {
		t.Errorf("decoded key length = %d, want 32", len(key))
	}
}

func TestDecodeHexKeyInvalidHex(t *testing.T) {
	// 64 chars long but contains non-hex characters
	_, err := decodeHexKey("gggggggggggggggggggggggggggggggggggggggggggggggggggggggggggg")
	if err == nil {
		t.Fatal("decodeHexKey() should error on non-hex characters")
	}
	if !strings.Contains(err.Error(), "hexadecimal") {
		t.Errorf("error should mention invalid hex, got: %v", err)
	}
}

func TestDecodeHexKeyWrongLength(t *testing.T) {
	_, err := decodeHexKey("abcd")
	if err == nil {
		t.Fatal("decodeHexKey() should error on wrong key length")
	}
	if !strings.Contains(err.Error(), "32 bytes") {
		t.Errorf("error should mention 32 bytes requirement, got: %v", err)
	}
}
