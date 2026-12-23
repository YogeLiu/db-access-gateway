package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// Labels derive a separate key per purpose, distinct from token digests.
// Changing a label or the associated data makes stored ciphertext unreadable.
const (
	resourcePasswordLabel = "dbag/resource-password-encryption/v1"
	tokenLabel            = "dbag/token-encryption/v1"
)

// SealResourcePassword encrypts a target database password. Binding the resource
// ID prevents ciphertext from being accepted after a move to another resource.
func SealResourcePassword(pepper, resourceID, plain string) ([]byte, error) {
	return seal(pepper, resourcePasswordLabel, "resource:"+resourceID, plain)
}

func OpenResourcePassword(pepper, resourceID string, sealed []byte) (string, error) {
	return open(pepper, resourcePasswordLabel, "resource:"+resourceID, sealed)
}

// SealToken binds the ciphertext to both the token and its owner.
func SealToken(pepper, tokenID, principalID, plain string) ([]byte, error) {
	return seal(pepper, tokenLabel, tokenID+":"+principalID, plain)
}

func OpenToken(pepper, tokenID, principalID string, sealed []byte) (string, error) {
	return open(pepper, tokenLabel, tokenID+":"+principalID, sealed)
}

func newAEAD(pepper, label string) (cipher.AEAD, error) {
	key := Digest(pepper, label)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seal returns nonce || ciphertext.
func seal(pepper, label, associated, plain string) ([]byte, error) {
	aead, err := newAEAD(pepper, label)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(plain), []byte(associated)), nil
}

func open(pepper, label, associated string, sealed []byte) (string, error) {
	aead, err := newAEAD(pepper, label)
	if err != nil {
		return "", err
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return "", errors.New("invalid ciphertext")
	}
	nonce, ciphertext := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ciphertext, []byte(associated))
	return string(plain), err
}
