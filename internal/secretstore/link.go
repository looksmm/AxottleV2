package secretstore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// Scope links to a dedicated subkey, independent of encrypted database rows.
// Rotating the installation master intentionally invalidates outstanding links.
func (s *Service) paymentAEAD() (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, s.key, nil, "axottle/franchise/checkout/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *Service) SealPaymentID(domain, id string) (string, error) {
	a, err := s.paymentAEAD()
	if err != nil {
		return "", err
	}
	data := a.Seal(nil, nil, []byte(id), []byte(domain))
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func (s *Service) OpenPaymentID(domain, value string) (string, error) {
	a, err := s.paymentAEAD()
	if err != nil {
		return "", err
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(data) < a.Overhead() || base64.RawURLEncoding.EncodeToString(data) != value {
		return "", errors.New("invalid payment link")
	}
	plain, err := a.Open(nil, nil, data, []byte(domain))
	return string(plain), err
}
