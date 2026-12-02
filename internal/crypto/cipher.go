package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// Cipher provides AES-256-GCM encryption/decryption for secrets at rest.
// The master key is 32 bytes; the nonce is prepended to the ciphertext.
type Cipher struct {
	gcm cipher.AEAD
}

// New creates a Cipher from a 32-byte master key.
func New(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("master key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{gcm: gcm}, nil
}

// Seal encrypts plaintext and returns nonce||ciphertext.
func (c *Cipher) Seal(plain []byte) ([]byte, error) {
	nonce := make([]byte, c.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := c.gcm.Seal(nonce, nonce, plain, nil)
	return out, nil
}

// Open decrypts nonce||ciphertext and returns plaintext.
func (c *Cipher) Open(sealed []byte) ([]byte, error) {
	ns := c.gcm.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ct := sealed[:ns], sealed[ns:]
	return c.gcm.Open(nil, nonce, ct, nil)
}
