package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

var ErrKeyRequired = errors.New("secrets: a 32-byte master key is required")

type Box struct {
	aead cipher.AEAD
}

func New(masterKey []byte) (*Box, error) {
	if len(masterKey) != 32 {
		return nil, ErrKeyRequired
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func FromPassphrase(passphrase string) (*Box, error) {
	if passphrase == "" {
		return nil, ErrKeyRequired
	}
	sum := sha256.Sum256([]byte(passphrase))
	return New(sum[:])
}

func FromBase64(encoded string) (*Box, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode master key: %w", err)
	}
	return New(key)
}

func GenerateKey() string {
	key := make([]byte, 32)
	rand.Read(key)
	return base64.StdEncoding.EncodeToString(key)
}

func (b *Box) Seal(plaintext string) (nonce, ciphertext []byte, err error) {
	nonce = make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return nonce, b.aead.Seal(nil, nonce, []byte(plaintext), nil), nil
}

func (b *Box) Open(nonce, ciphertext []byte) (string, error) {
	plain, err := b.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(plain), nil
}
