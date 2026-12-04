package developertools

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"

	"github.com/leapmux/leapmux/internal/setupfs"
)

type backupMetadata struct {
	Mode          uint32            `json:"mode"`
	UID           int               `json:"uid"`
	GID           int               `json:"gid"`
	ModifiedNanos int64             `json:"modified_nanos"`
	Attributes    map[string][]byte `json:"attributes,omitempty"`
	Security      []byte            `json:"security,omitempty"`
}

func privateBackupMetadata(dir *os.File, leaf string, metadata backupMetadata) error {
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	file, err := createRegularEntry(dir, leaf, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	again, err := setupfs.OpenEntry(dir, leaf, false)
	if err != nil {
		return err
	}
	defer func() { _ = again.Close() }()
	got, err := io.ReadAll(io.LimitReader(again, int64(len(data)+1)))
	if err != nil {
		return err
	}
	if !bytes.Equal(data, got) {
		return errors.New("the backup metadata differs after publication")
	}
	return nil
}

func sameAccessMetadata(a, b backupMetadata) bool {
	return a.Mode == b.Mode && a.UID == b.UID && a.GID == b.GID && bytes.Equal(a.Security, b.Security) && maps.EqualFunc(a.Attributes, b.Attributes, bytes.Equal)
}

func metadataFingerprint(m backupMetadata) (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return digestParts("file-metadata-v1", string(raw)), nil
}

func fileAccessFingerprint(m backupMetadata) (string, error) {
	m.ModifiedNanos = 0
	return metadataFingerprint(m)
}
