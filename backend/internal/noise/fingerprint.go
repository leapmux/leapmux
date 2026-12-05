package noise

import (
	"crypto/sha256"
	"encoding/hex"
)

// CompositeKeyFingerprint hashes the canonical P-521, ML-KEM and SLH-DSA bundle.
func CompositeKeyFingerprint(p521Pub, mlkemPub, slhdsaPub []byte) string {
	composite := make([]byte, 0, len(p521Pub)+len(mlkemPub)+len(slhdsaPub))
	composite = append(composite, p521Pub...)
	composite = append(composite, mlkemPub...)
	composite = append(composite, slhdsaPub...)
	return KeyFingerprint(composite)
}

// KeyFingerprint returns the lowercase hexadecimal SHA-256 digest.
func KeyFingerprint(publicKey []byte) string {
	digest := sha256.Sum256(publicKey)
	return hex.EncodeToString(digest[:])
}
