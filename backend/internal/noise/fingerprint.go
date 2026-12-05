package noise

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// EncodeCompositePublicKey serializes the three Worker public keys in bundle order.
func EncodeCompositePublicKey(p521Public, mlkemPublic, slhdsaPublic []byte) []byte {
	return slices.Concat(p521Public, mlkemPublic, slhdsaPublic)
}

// CompositeKeyFingerprint hashes the canonical P-521, ML-KEM and SLH-DSA bundle.
func CompositeKeyFingerprint(p521Pub, mlkemPub, slhdsaPub []byte) string {
	return KeyFingerprint(EncodeCompositePublicKey(p521Pub, mlkemPub, slhdsaPub))
}

// KeyFingerprint returns the lowercase hexadecimal SHA-256 digest.
func KeyFingerprint(publicKey []byte) string {
	digest := sha256.Sum256(publicKey)
	return hex.EncodeToString(digest[:])
}
