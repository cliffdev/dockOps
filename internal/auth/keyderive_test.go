package auth

import (
	"bytes"
	"testing"
)

// T1.4: JWT and cipher keys derived from the same master key must differ.
func TestJWTKeyDiffersFromCipherKey(t *testing.T) {
	master := bytes.Repeat([]byte{0xAB}, 32)
	jwtKey := DeriveJWTKey(master)
	cipherKey := DeriveCipherKey(master)
	if bytes.Equal(jwtKey, cipherKey) {
		t.Fatal("derived JWT key equals cipher key — key separation broken (T1.4)")
	}
	if len(jwtKey) != 32 || len(cipherKey) != 32 {
		t.Fatalf("key lengths = %d/%d, want 32/32", len(jwtKey), len(cipherKey))
	}
}

// T1.4: derivation is deterministic — the same master key yields the same keys.
func TestJWTSigningIsDeterministicForSameKey(t *testing.T) {
	master := bytes.Repeat([]byte{0x01}, 32)
	a := DeriveJWTKey(master)
	b := DeriveJWTKey(master)
	if !bytes.Equal(a, b) {
		t.Fatal("DeriveJWTKey is non-deterministic for the same master key")
	}
}

// T1.4: DeriveKeyPair refuses to return a colliding pair.
func TestDeriveKeyPairRefusesCollision(t *testing.T) {
	master := bytes.Repeat([]byte{0x07}, 32)
	jwtKey, cipherKey, err := DeriveKeyPair(master)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bytes.Equal(jwtKey, cipherKey) {
		t.Fatal("DeriveKeyPair returned colliding keys")
	}
}

// T1.4: different master keys yield different derived keys.
func TestDeriveJWTKeyDiffersAcrossMasterKeys(t *testing.T) {
	a := DeriveJWTKey(bytes.Repeat([]byte{0x01}, 32))
	b := DeriveJWTKey(bytes.Repeat([]byte{0x02}, 32))
	if bytes.Equal(a, b) {
		t.Fatal("different master keys yielded the same JWT key")
	}
}
