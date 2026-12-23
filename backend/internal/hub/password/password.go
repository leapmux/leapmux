package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP recommended).
const (
	argon2Memory      = 19456 // 19 MiB
	argon2Iterations  = 2
	argon2Parallelism = 1
	argon2KeyLen      = 32
	argon2SaltLen     = 16
)

// PlaceholderHash is a sentinel value for users that have no password (e.g.,
// OAuth-only accounts). It satisfies the NOT NULL constraint on password_hash
// and is never accepted by Verify because its prefix doesn't match "$argon2id$".
const PlaceholderHash = "$not-set$"

// IsUsable reports whether a stored hash could ever verify a password.
//
// It answers what users.password_set cannot. That column is a CLAIM the
// creating flow makes, and two flows set it true with no hash behind it: the
// solo bootstrap stores an empty string, and an account may hold
// PlaceholderHash. Login already works around this -- it verifies and treats a
// parse failure as a wrong password -- so the column alone means "somebody
// intended a password here", not "a password works".
//
// A caller that must know whether the account can SIGN IN asks this. It is the
// cheap half of Verify: the format test, without the Argon2 work, which is
// what makes it usable on a path that has no password to check.
func IsUsable(storedHash string) bool {
	parts := strings.Split(storedHash, "$")
	return len(parts) == 6 && parts[1] == "argon2id"
}

// Hash hashes a password using Argon2id with OWASP-recommended parameters.
// Returns a PHC-formatted string.
func Hash(password string) (string, error) {
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}

	hash := deriveKey(password, salt, argon2Iterations, argon2Memory, argon2Parallelism, argon2KeyLen)

	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argon2Memory,
		argon2Iterations,
		argon2Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// Verify checks a password against a stored Argon2id hash.
//
// It does the work of one hash for every stored value, also for one that it cannot
// read, such as PlaceholderHash. Without that work, the hub answers a sign-in to an
// account that has no password tens of milliseconds sooner than any other one, and
// the time tells a stranger which accounts exist.
func Verify(storedHash, password string) (bool, error) {
	stored, err := parseHash(storedHash)
	if err != nil {
		deriveKey(password, make([]byte, argon2SaltLen), argon2Iterations, argon2Memory, argon2Parallelism, argon2KeyLen)
		return false, err
	}
	computed := deriveKey(password, stored.salt, stored.iterations, stored.memory, stored.parallelism, uint32(len(stored.key)))
	return subtle.ConstantTimeCompare(computed, stored.key) == 1, nil
}

// hashSlots limits how many Argon2 computations run at once in this process: one for
// each CPU.
//
// Each computation holds 19 MiB, and a sign-in needs no account to start one, so
// callers from many addresses could otherwise make the hub allocate gigabytes. The
// limit costs no throughput, because a computation is CPU work alone.
var hashSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

// deriveKey runs Argon2id. It is the only place that does, so no caller can go past
// hashSlots. It waits while every slot is taken.
//
//   - Every caller waits in the same queue, so the wait tells nothing about the
//     username of a sign-in.
//   - auth.Login can wait here inside its transaction, when the stored hash changed
//     since it verified the password. That cannot deadlock, because the holder of a
//     slot waits for nothing.
func deriveKey(password string, salt []byte, iterations, memory uint32, parallelism uint8, keyLen uint32) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, keyLen)
}

// parsedHash is a stored hash that deriveKey can compute again.
type parsedHash struct {
	iterations  uint32
	memory      uint32
	parallelism uint8
	salt        []byte
	key         []byte
}

// parseHash reads the PHC format: $argon2id$v=V$m=M,t=T,p=P$salt$hash
//
// The shape test is IsUsable, so "a hash Verify can read" has one definition. A
// caller that only needs to know whether the account can sign in asks that instead,
// and pays no Argon2 work for the answer.
func parseHash(storedHash string) (parsedHash, error) {
	if !IsUsable(storedHash) {
		return parsedHash{}, fmt.Errorf("invalid argon2id hash format")
	}
	parts := strings.Split(storedHash, "$")

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return parsedHash{}, fmt.Errorf("parse argon2id version: %w", err)
	}

	var parsed parsedHash
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &parsed.memory, &parsed.iterations, &parsed.parallelism); err != nil {
		return parsedHash{}, fmt.Errorf("parse argon2id params: %w", err)
	}

	var err error
	if parsed.salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		return parsedHash{}, fmt.Errorf("decode argon2id salt: %w", err)
	}
	if parsed.key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil {
		return parsedHash{}, fmt.Errorf("decode argon2id hash: %w", err)
	}
	// argon2.IDKey panics on each of these.
	if parsed.iterations == 0 || parsed.parallelism == 0 || len(parsed.key) == 0 {
		return parsedHash{}, fmt.Errorf("argon2id hash has a zero parameter or an empty key")
	}
	return parsed, nil
}
