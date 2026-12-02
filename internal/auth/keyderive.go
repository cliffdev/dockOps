package auth

import (
	"crypto/sha256"
	"errors"
	"io"

	"golang.org/x/crypto/hkdf"
)

// ErrKeyDerivationCollision is returned when the JWT and cipher keys derived
// from the same master key are identical — a catastrophic HKDF failure that
// must refuse startup rather than weaken the key separation guarantee.
var ErrKeyDerivationCollision = errors.New("derived JWT and cipher keys collide; refuse to start")

// DeriveJWTKey derives a 32-byte HMAC-SHA256 signing key from the master key
// using HKDF-SHA256 with the info string "dockops/jwt-hs256".
func DeriveJWTKey(masterKey []byte) []byte {
	return hkdfDerive(masterKey, []byte("dockops/jwt-hs256"))
}

// DeriveCipherKey derives a 32-byte AES-256-GCM key from the master key using
// HKDF-SHA256 with the info string "dockops/aes-256-gcm".
func DeriveCipherKey(masterKey []byte) []byte {
	return hkdfDerive(masterKey, []byte("dockops/aes-256-gcm"))
}

// DeriveKeyPair returns the (jwtKey, cipherKey) pair and refuses to start when
// the two derivations collide (T1.4 / R-AUTH-04).
func DeriveKeyPair(masterKey []byte) (jwtKey, cipherKey []byte, err error) {
	jwtKey = DeriveJWTKey(masterKey)
	cipherKey = DeriveCipherKey(masterKey)
	if bytesEqual(jwtKey, cipherKey) {
		return nil, nil, ErrKeyDerivationCollision
	}
	return jwtKey, cipherKey, nil
}

func hkdfDerive(masterKey, info []byte) []byte {
	r := hkdf.New(sha256.New, masterKey, nil, info)
	key := make([]byte, 32)
	_, _ = io.ReadFull(r, key)
	return key
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
