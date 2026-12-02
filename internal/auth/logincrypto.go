package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

// LoginCrypto holds the RSA keypair used to decrypt login passwords
// transport-encrypted by the browser (RSA-OAEP, SHA-256). Generated once at
// startup; the public half is served at GET /auth/pubkey.
type LoginCrypto struct {
	priv *rsa.PrivateKey
}

// NewLoginCrypto generates a fresh RSA-2048 keypair for login password
// transport. Keys are process-local: browser clients fetch the public key
// after each page load, so a restart simply rotates the key.
func NewLoginCrypto() (*LoginCrypto, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate rsa login key: %w", err)
	}
	return &LoginCrypto{priv: key}, nil
}

// PublicKeyPEM returns the PEM-encoded public key (SPKI/DER — the format
// WebCrypto importKey('spki') expects) for the browser to encrypt
// passwords with (RSA-OAEP / SubtleCrypto).
func (lc *LoginCrypto) PublicKeyPEM() string {
	der, err := x509.MarshalPKIXPublicKey(&lc.priv.PublicKey)
	if err != nil {
		// unreachable for a valid RSA key; fail loudly rather than serve a
		// malformed key that silently breaks every login
		panic(fmt.Sprintf("marshal login public key: %v", err))
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// DecryptPassword decodes a base64 RSA-OAEP-SHA256 ciphertext produced by
// the browser (crypto.subtle.encrypt with the public key) and returns the
// plaintext password. Max input is 256 bytes (OAEP overhead included).
func (lc *LoginCrypto) DecryptPassword(encrypted string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil {
		return "", fmt.Errorf("password ciphertext is not valid base64")
	}
	if len(raw) > lc.priv.Size()+32+2 {
		return "", errors.New("password ciphertext too large")
	}
	plain, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, lc.priv, raw, nil)
	if err != nil {
		return "", fmt.Errorf("password decryption failed: %w", err)
	}
	return string(plain), nil
}

// EncryptWithPublicPEM mirrors the browser: parse a PEM public key and
// RSA-OAEP(SHA-256) encrypt the plaintext. Exported so API clients and
// tests can produce exactly what the login endpoint expects.
func EncryptWithPublicPEM(pemStr, plaintext string) (string, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return "", errors.New("public key is not valid PEM")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("parse public key: %w", err)
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return "", errors.New("public key is not RSA")
	}
	ct, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, rsaPub, []byte(plaintext), nil)
	if err != nil {
		return "", fmt.Errorf("encrypt: %w", err)
	}
	return base64.StdEncoding.EncodeToString(ct), nil
}

// IsEncrypted reports whether the login payload carries an RSA-encrypted
// password instead of the legacy plaintext field.
func (lc *LoginCrypto) IsEncrypted(password, encrypted string) bool {
	return strings.TrimSpace(encrypted) != ""
}
