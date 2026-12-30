package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

const (
	maxRecordSize     = 4096
	saltSize          = 16
	publicKeySize     = 65
	authSize          = 16
	headerSize        = saltSize + 4 + 1 + publicKeySize
	MaxPlaintextBytes = maxRecordSize - headerSize - 1 - 16
)

var ErrPayloadTooLarge = errors.New("the Web Push payload exceeds 3993 bytes")

func ValidateSubscriptionKeys(public, auth []byte) error {
	_, err := parseSubscriptionKey(public, auth)
	return err
}

func parseSubscriptionKey(public, auth []byte) (*ecdh.PublicKey, error) {
	if len(public) != publicKeySize || len(auth) != authSize {
		return nil, errors.New("invalid Web Push subscription key length")
	}
	key, err := ecdh.P256().NewPublicKey(public)
	if err != nil {
		return nil, errors.New("invalid Web Push subscription public key")
	}
	return key, nil
}

// Encrypt encodes a single RFC 8291 aes128gcm record with fresh sender entropy.
func Encrypt(public, auth, plaintext []byte) ([]byte, error) {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var salt [saltSize]byte
	if _, err = rand.Read(salt[:]); err != nil {
		return nil, err
	}
	return encryptRecord(sender, public, auth, salt, plaintext)
}

func encryptRecord(sender *ecdh.PrivateKey, recipient, auth []byte, salt [saltSize]byte, plaintext []byte) ([]byte, error) {
	if len(plaintext) > MaxPlaintextBytes {
		return nil, ErrPayloadTooLarge
	}
	public, err := parseSubscriptionKey(recipient, auth)
	if err != nil {
		return nil, err
	}
	secret, err := sender.ECDH(public)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	senderPublic := sender.PublicKey().Bytes()
	info := append([]byte("WebPush: info\x00"), recipient...)
	info = append(info, senderPublic...)
	ikm, err := hkdf.Key(sha256.New, secret, auth, string(info), 32)
	if err != nil {
		return nil, err
	}
	defer clear(ikm)
	key, err := hkdf.Key(sha256.New, ikm, salt[:], "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	nonce, err := hkdf.Key(sha256.New, ikm, salt[:], "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	body := make([]byte, 0, headerSize+len(plaintext)+1+gcm.Overhead())
	body = append(body, salt[:]...)
	body = binary.BigEndian.AppendUint32(body, maxRecordSize)
	body = append(body, publicKeySize)
	body = append(body, senderPublic...)
	record := make([]byte, len(plaintext)+1)
	copy(record, plaintext)
	record[len(plaintext)] = 2
	return gcm.Seal(body, nonce, record, nil), nil
}
