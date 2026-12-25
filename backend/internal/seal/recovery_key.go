package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	recoveryKeyPrefix    = "LMXR1-"
	recoveryKeyCountSize = 2
	recoveryKeyEntrySize = epochSize + contracts.MetadataSealKeySize
	recoveryKeyCheckSize = 4
)

// RecoveryKeyFileName is the name of the file that a download writes.
const RecoveryKeyFileName = "leapmux-recovery-key.txt"

var recoveryKeyEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

var (
	errNotRecoveryKey      = errors.New("this text is not a LeapMux Recovery Key. A Recovery Key starts with " + recoveryKeyPrefix)
	errMistypedRecoveryKey = errors.New("the Recovery Key is not complete, or a character is wrong. Copy the whole line again")
)

// FormatRecoveryKey writes a keyring as one line of text. The text ends with a
// checksum, so that ParseRecoveryKey can tell a mistyped key from a wrong one.
func FormatRecoveryKey(keyring *leapmuxv1.AccountMetadataKeyring) (string, error) {
	keys := keyring.GetKeys()
	if len(keys) == 0 || len(keys) > math.MaxUint16 {
		return "", fmt.Errorf("a Recovery Key holds 1 to %d keys, not %d", math.MaxUint16, len(keys))
	}
	payload := make([]byte, 0, recoveryKeyCountSize+len(keys)*recoveryKeyEntrySize+recoveryKeyCheckSize)
	payload = binary.BigEndian.AppendUint16(payload, uint16(len(keys)))
	for _, key := range keys {
		if err := CheckMetadataKey(key); err != nil {
			return "", err
		}
		payload = binary.BigEndian.AppendUint32(payload, key.GetEpoch())
		payload = append(payload, key.GetKeyMaterial()...)
	}
	return recoveryKeyPrefix + recoveryKeyEncoding.EncodeToString(append(payload, recoveryKeyCheck(payload)...)), nil
}

// ParseRecoveryKey reads the text of FormatRecoveryKey. It ignores white space and
// the case of the letters, because a person can copy the text by hand.
func ParseRecoveryKey(text string) (*leapmuxv1.AccountMetadataKeyring, error) {
	text = strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text))
	encoded, found := strings.CutPrefix(text, recoveryKeyPrefix)
	if !found {
		return nil, errNotRecoveryKey
	}
	payload, err := recoveryKeyEncoding.DecodeString(encoded)
	// The decoder ignores the unused bits of the last character. The second encoding
	// catches a mistake there.
	if err != nil || recoveryKeyEncoding.EncodeToString(payload) != encoded || len(payload) < recoveryKeyCountSize+recoveryKeyCheckSize {
		return nil, errMistypedRecoveryKey
	}
	body, check := payload[:len(payload)-recoveryKeyCheckSize], payload[len(payload)-recoveryKeyCheckSize:]
	if !bytes.Equal(recoveryKeyCheck(body), check) {
		return nil, errMistypedRecoveryKey
	}
	count, entries := int(binary.BigEndian.Uint16(body)), body[recoveryKeyCountSize:]
	if count == 0 || len(entries) != count*recoveryKeyEntrySize {
		return nil, errMistypedRecoveryKey
	}
	keyring := &leapmuxv1.AccountMetadataKeyring{Keys: make([]*leapmuxv1.AccountMetadataKey, 0, count)}
	for ; len(entries) > 0; entries = entries[recoveryKeyEntrySize:] {
		key := &leapmuxv1.AccountMetadataKey{
			Epoch:       binary.BigEndian.Uint32(entries),
			KeyMaterial: bytes.Clone(entries[epochSize:recoveryKeyEntrySize]),
		}
		if err := CheckMetadataKey(key); err != nil {
			return nil, fmt.Errorf("the Recovery Key holds an unusable key: %w", err)
		}
		keyring.Keys = append(keyring.Keys, key)
	}
	return keyring, nil
}

func recoveryKeyCheck(payload []byte) []byte {
	sum := sha256.Sum256(payload)
	return sum[:recoveryKeyCheckSize]
}
