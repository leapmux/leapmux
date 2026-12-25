package seal

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"

	"golang.org/x/crypto/chacha20poly1305"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
)

// workspaceMetaPurpose separates the AEAD key and the associated data of workspace metadata
// from any other metadata that this format can seal later.
const workspaceMetaPurpose = "workspace-meta"

const (
	epochSize         = 4
	metadataHeaderEnd = versionEnd + epochSize
	metadataNonceEnd  = metadataHeaderEnd + contracts.MetadataSealNonceSize
	lengthSize        = 4
	metadataOverhead  = metadataNonceEnd + lengthSize + chacha20poly1305.Overhead
)

// NewMetadataKey creates a random account metadata key for epoch.
func NewMetadataKey(epoch uint32) (*leapmuxv1.AccountMetadataKey, error) {
	key := &leapmuxv1.AccountMetadataKey{Epoch: epoch, KeyMaterial: make([]byte, contracts.MetadataSealKeySize)}
	if _, err := rand.Read(key.GetKeyMaterial()); err != nil {
		return nil, fmt.Errorf("generate the account metadata key: %w", err)
	}
	return key, CheckMetadataKey(key)
}

// CheckMetadataKey refuses a key without an epoch or with material of another size.
func CheckMetadataKey(key *leapmuxv1.AccountMetadataKey) error {
	if key.GetEpoch() == 0 {
		return errors.New("the account metadata key has no epoch")
	}
	if len(key.GetKeyMaterial()) != contracts.MetadataSealKeySize {
		return fmt.Errorf("the account metadata key is %d bytes, want %d", len(key.GetKeyMaterial()), contracts.MetadataSealKeySize)
	}
	return nil
}

// KeyFingerprint identifies a key without disclosing it. The Hub compares only
// fingerprints. The epoch is part of it, so one key never stands for two epochs.
func KeyFingerprint(key *leapmuxv1.AccountMetadataKey) string {
	h := sha256.New()
	h.Write([]byte(contracts.MetadataSealFingerprintLabel))
	h.Write([]byte{0})
	h.Write(binary.BigEndian.AppendUint32(nil, key.GetEpoch()))
	h.Write(key.GetKeyMaterial())
	return hex.EncodeToString(h.Sum(nil))
}

// MergeKeys returns the union of two keyrings, in the order of the epochs, and reports
// whether added brought a new key. The epoch and the fingerprint together identify a key,
// so two keys of one epoch both stay. It keeps stored itself unchanged.
func MergeKeys(stored, added []*leapmuxv1.AccountMetadataKey) (merged []*leapmuxv1.AccountMetadataKey, changed bool) {
	known := make(map[string]bool, len(stored)+len(added))
	merged = slices.Clone(stored)
	for _, key := range stored {
		known[KeyFingerprint(key)] = true
	}
	for _, key := range added {
		fingerprint := KeyFingerprint(key)
		if known[fingerprint] {
			continue
		}
		known[fingerprint] = true
		merged = append(merged, key)
		changed = true
	}
	slices.SortStableFunc(merged, func(a, b *leapmuxv1.AccountMetadataKey) int {
		return cmp.Compare(a.GetEpoch(), b.GetEpoch())
	})
	return merged, changed
}

// SealWorkspaceMeta seals the metadata of the workspace workspaceID that ownerUserID
// owns. The size of the envelope is one of contracts.WorkspaceMetaEnvelopeSizes, so the
// Hub sees only a size class of the title.
func SealWorkspaceMeta(key *leapmuxv1.AccountMetadataKey, ownerUserID, workspaceID string, meta *leapmuxv1.WorkspacePrivateMeta) ([]byte, error) {
	return sealWorkspaceMeta(rand.Reader, key, ownerUserID, workspaceID, meta)
}

func sealWorkspaceMeta(rnd io.Reader, key *leapmuxv1.AccountMetadataKey, ownerUserID, workspaceID string, meta *leapmuxv1.WorkspacePrivateMeta) ([]byte, error) {
	if err := CheckMetadataKey(key); err != nil {
		return nil, err
	}
	plaintext, err := proto.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("encode the workspace metadata: %w", err)
	}
	size, err := workspaceMetaEnvelopeSize(len(plaintext))
	if err != nil {
		return nil, err
	}

	envelope := make([]byte, 0, size)
	envelope = append(envelope, contracts.MetadataSealMagic...)
	envelope = append(envelope, contracts.MetadataSealVersion)
	envelope = binary.BigEndian.AppendUint32(envelope, key.GetEpoch())
	aad, err := workspaceMetaAAD(envelope, ownerUserID, workspaceID)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, contracts.MetadataSealNonceSize)
	if _, err := io.ReadFull(rnd, nonce); err != nil {
		return nil, fmt.Errorf("generate the nonce: %w", err)
	}
	envelope = append(envelope, nonce...)

	padded := make([]byte, size-metadataNonceEnd-chacha20poly1305.Overhead)
	binary.BigEndian.PutUint32(padded, uint32(len(plaintext)))
	copy(padded[lengthSize:], plaintext)

	aead, err := workspaceMetaAEAD(key)
	if err != nil {
		return nil, err
	}
	return aead.Seal(envelope, nonce, padded, aad), nil
}

// OpenWorkspaceMeta opens an envelope of the workspace workspaceID that ownerUserID
// owns. The caller chooses the key by WorkspaceMetaEpoch, and it tries each key of that
// epoch.
func OpenWorkspaceMeta(key *leapmuxv1.AccountMetadataKey, ownerUserID, workspaceID string, envelope []byte) (*leapmuxv1.WorkspacePrivateMeta, error) {
	if err := CheckMetadataKey(key); err != nil {
		return nil, err
	}
	if err := ValidateWorkspaceMetaHeader(envelope); err != nil {
		return nil, err
	}
	aad, err := workspaceMetaAAD(envelope[:metadataHeaderEnd], ownerUserID, workspaceID)
	if err != nil {
		return nil, err
	}
	aead, err := workspaceMetaAEAD(key)
	if err != nil {
		return nil, err
	}
	padded, err := aead.Open(nil, envelope[metadataHeaderEnd:metadataNonceEnd], envelope[metadataNonceEnd:], aad)
	if err != nil {
		return nil, ErrOpen
	}
	length := binary.BigEndian.Uint32(padded)
	if uint64(length) > uint64(len(padded)-lengthSize) {
		return nil, errors.New("the workspace metadata states a length beyond its envelope")
	}
	meta := &leapmuxv1.WorkspacePrivateMeta{}
	if err := proto.Unmarshal(padded[lengthSize:lengthSize+int(length)], meta); err != nil {
		return nil, fmt.Errorf("decode the workspace metadata: %w", err)
	}
	return meta, nil
}

// OpenWorkspaceMetaWithAny opens an envelope with whichever of keys sealed it, and
// returns nil when none did. After a restore of the Hub, two keys can have one epoch, so
// it tries every key of the epoch.
func OpenWorkspaceMetaWithAny(keys []*leapmuxv1.AccountMetadataKey, ownerUserID, workspaceID string, envelope []byte) *leapmuxv1.WorkspacePrivateMeta {
	epoch, err := WorkspaceMetaEpoch(envelope)
	if err != nil {
		return nil
	}
	for _, key := range keys {
		if key.GetEpoch() != epoch {
			continue
		}
		if meta, err := OpenWorkspaceMeta(key, ownerUserID, workspaceID, envelope); err == nil {
			return meta
		}
	}
	return nil
}

// ValidateWorkspaceMetaHeader checks what a reader without the key can check: the
// magic, the version, the size, and that the envelope states an epoch. The Hub
// stores no envelope that fails it, so it never stores a plain title.
func ValidateWorkspaceMetaHeader(envelope []byte) error {
	if !slices.Contains(contracts.WorkspaceMetaEnvelopeSizes[:], len(envelope)) {
		return fmt.Errorf("the sealed workspace metadata is %d bytes, want one of %v", len(envelope), contracts.WorkspaceMetaEnvelopeSizes)
	}
	if err := checkMagic(envelope, contracts.MetadataSealMagic, contracts.MetadataSealVersion); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(envelope[versionEnd:]) == 0 {
		return errors.New("the sealed workspace metadata states no key epoch")
	}
	return nil
}

// WorkspaceMetaEpoch returns the epoch of the key that sealed the envelope.
func WorkspaceMetaEpoch(envelope []byte) (uint32, error) {
	if err := ValidateWorkspaceMetaHeader(envelope); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(envelope[versionEnd:]), nil
}

func workspaceMetaEnvelopeSize(plaintext int) (int, error) {
	for _, size := range contracts.WorkspaceMetaEnvelopeSizes {
		if metadataOverhead+plaintext <= size {
			return size, nil
		}
	}
	largest := contracts.WorkspaceMetaEnvelopeSizes[len(contracts.WorkspaceMetaEnvelopeSizes)-1]
	return 0, fmt.Errorf("the workspace metadata is %d bytes, and an envelope holds at most %d", plaintext, largest-metadataOverhead)
}

func workspaceMetaAAD(header []byte, ownerUserID, workspaceID string) ([]byte, error) {
	return appendStrings(slices.Clone(header), ownerUserID, workspaceMetaPurpose, workspaceID)
}

func workspaceMetaAEAD(key *leapmuxv1.AccountMetadataKey) (aeadCipher, error) {
	subkey := hmacBlake2b(key.GetKeyMaterial(), []byte(contracts.MetadataSealSubkeyLabel), []byte{0}, []byte(workspaceMetaPurpose))
	defer noise.Zero(subkey)
	return chacha20poly1305.NewX(subkey[:chacha20poly1305.KeySize])
}
