package auth

import (
	"strings"
	"testing"
)

func TestLoginCryptoRoundTrip(t *testing.T) {
	lc, err := NewLoginCrypto()
	if err != nil {
		t.Fatalf("NewLoginCrypto: %v", err)
	}
	pem := lc.PublicKeyPEM()
	if !strings.Contains(pem, "-----BEGIN PUBLIC KEY-----") {
		t.Error("PublicKeyPEM must be a PEM block")
	}

	const secret = "S3cret-Passw0rd!测试"
	enc, err := EncryptWithPublicPEM(pem, secret)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	got, err := lc.DecryptPassword(enc)
	if err != nil {
		t.Fatalf("DecryptPassword: %v", err)
	}
	if got != secret {
		t.Errorf("decrypted %q, want %q", got, secret)
	}
}

func TestLoginCryptoRejectsGarbage(t *testing.T) {
	lc, err := NewLoginCrypto()
	if err != nil {
		t.Fatalf("NewLoginCrypto: %v", err)
	}
	if _, err := lc.DecryptPassword("!!!not-base64!!!"); err == nil {
		t.Error("base64 garbage must be rejected")
	}
	if _, err := lc.DecryptPassword("AAAA"); err == nil {
		t.Error("too-short ciphertext must be rejected")
	}
	if _, err := EncryptWithPublicPEM("not-a-pem", "x"); err == nil {
		t.Error("invalid PEM must be rejected")
	}
}
