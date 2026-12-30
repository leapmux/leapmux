package seal

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// This file holds the rules of the account store that the Hub and the Worker share.
// They stand here, because neither of the two imports the other.

// HistoryHash identifies a history of changes: every change up to one position, with
// its ID and the time of its commit. Two histories of one length differ in it.
type HistoryHash [sha256.Size]byte

// ParseHistoryHash reads a hash of the protocol or of a database.
func ParseHistoryHash(value []byte) (HistoryHash, error) {
	if len(value) != sha256.Size {
		return HistoryHash{}, fmt.Errorf("a history hash has %d bytes, want %d", len(value), sha256.Size)
	}
	return HistoryHash(value), nil
}

// NextHistoryHash is the hash after one more change. The hash of the position 0 has only
// zeros. committedAt counts in whole milliseconds. The Hub and the Worker both call this
// function, so their hashes never differ for one history.
func NextHistoryHash(previous HistoryHash, changeID string, committedAt time.Time) HistoryHash {
	data := make([]byte, 0, len(previous)+2+len(changeID)+8)
	data = append(data, previous[:]...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(changeID)))
	data = append(data, changeID...)
	data = binary.BigEndian.AppendUint64(data, uint64(committedAt.UnixMilli()))
	return sha256.Sum256(data)
}

const (
	// WorkspaceObjectPrefix, MemoryObjectPrefix, and AgentsObjectPrefix start the ID of each object.
	WorkspaceObjectPrefix  = "workspace/"
	MemoryObjectPrefix     = "memory/"
	AgentsObjectPrefix     = "agents/"
	LaunchDefaultsObjectID = AgentsObjectPrefix + "launch-defaults"

	maxAccountIDLength = 64
)

// ValidateChangeID checks the ID of a change or of a copy: 1 to 64 letters, digits, "-",
// and ".".
func ValidateChangeID(id string) error {
	if !validAccountID(id, "-.") {
		return fmt.Errorf(`the ID of a change has 1 to %d letters, digits, "-", and "."`, maxAccountIDLength)
	}
	return nil
}

// ValidateObjectID checks the ID of an object: "workspace/", "memory/", or "agents/",
// and then 1 to 64 letters, digits, and "-".
func ValidateObjectID(id string) error {
	for _, prefix := range []string{WorkspaceObjectPrefix, MemoryObjectPrefix, AgentsObjectPrefix} {
		if rest, ok := strings.CutPrefix(id, prefix); ok && validAccountID(rest, "-") {
			return nil
		}
	}
	return fmt.Errorf(`the ID of an object is %q, %q, or %q and 1 to %d letters, digits, and "-"`, WorkspaceObjectPrefix, MemoryObjectPrefix, AgentsObjectPrefix, maxAccountIDLength)
}

func validAccountID(id, punctuation string) bool {
	if id == "" || len(id) > maxAccountIDLength {
		return false
	}
	for i := range len(id) {
		c := id[i]
		letterOrDigit := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
		if !letterOrDigit && strings.IndexByte(punctuation, c) < 0 {
			return false
		}
	}
	return true
}
