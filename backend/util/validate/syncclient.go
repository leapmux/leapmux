package validate

import (
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

// MaxSyncClientIDBytes caps the byte length of lane-scoped client_id values
// carried on direct-push Hub and Worker state-sync mutation RPCs.
const MaxSyncClientIDBytes = 255

// SyncClientID validates an optional lane-scoped client_id carried on
// state-sync mutation RPCs.
func SyncClientID(clientID string) error {
	if len(clientID) > MaxSyncClientIDBytes {
		return errors.New("client_id must be at most 255 bytes")
	}
	if strings.ContainsRune(clientID, '\x00') {
		return errors.New("client_id must not contain NUL bytes")
	}
	if !utf8.ValidString(clientID) {
		return errors.New("client_id must be valid UTF-8")
	}
	return nil
}

// SyncClientMeta validates optional lane-scoped client_id and client_seq
// fields carried on direct-push mutation RPCs.
func SyncClientMeta(clientID string, clientSeq uint64) error {
	if err := SyncClientID(clientID); err != nil {
		return err
	}
	if clientSeq > math.MaxInt64 {
		return errors.New("client_seq exceeds maximum supported value")
	}
	return nil
}
