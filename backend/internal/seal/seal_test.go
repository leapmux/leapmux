package seal

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cloudflare/circl/sign/slhdsa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

var updateVectors = flag.Bool("update-vectors", false, "write the conformance vectors of the sealed formats")

type hybridPrivateVector struct {
	P521Hex      string `json:"p521_scalar_hex"`
	MlkemSeedHex string `json:"mlkemSeedHex"`
	SlhdsaHex    string `json:"slhdsaHex"`
}

type hybridPublicVector struct {
	P521Hex   string `json:"p521_hex"`
	MlkemHex  string `json:"mlkemHex"`
	SlhdsaHex string `json:"slhdsaHex"`
}

type hybridVector struct {
	Name                 string              `json:"name"`
	WorkerPrivate        hybridPrivateVector `json:"workerPrivate"`
	WorkerPublic         hybridPublicVector  `json:"workerPublic"`
	WorkerID             string              `json:"workerId"`
	Purpose              string              `json:"purpose"`
	EphemeralScalarHex   string              `json:"ephemeralScalarHex"`
	EncapsulationSeedHex string              `json:"encapsulationSeedHex"`
	PlaintextHex         string              `json:"plaintextHex"`
	EnvelopeHex          string              `json:"envelopeHex"`
}

type hybridFixture struct {
	Readme  string         `json:"_readme"`
	Vectors []hybridVector `json:"vectors"`
}

type metadataVector struct {
	Name           string `json:"name"`
	Epoch          uint32 `json:"epoch"`
	KeyHex         string `json:"keyHex"`
	KeyFingerprint string `json:"keyFingerprint"`
	OwnerUserID    string `json:"ownerUserId"`
	WorkspaceID    string `json:"workspaceId"`
	NonceHex       string `json:"nonceHex"`
	Title          string `json:"title"`
	EnvelopeHex    string `json:"envelopeHex"`
}

type recoveryKeyVector struct {
	Name string              `json:"name"`
	Keys []recoveryKeyMember `json:"keys"`
	Text string              `json:"text"`
}

type recoveryKeyMember struct {
	Epoch  uint32 `json:"epoch"`
	KeyHex string `json:"keyHex"`
}

type metadataFixture struct {
	Readme       string              `json:"_readme"`
	Vectors      []metadataVector    `json:"vectors"`
	RecoveryKeys []recoveryKeyVector `json:"recoveryKeys"`
}

func patterned(size int, seed byte) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = seed + byte(i*7)
	}
	return out
}

// patternedScalar is a P-521 scalar below the group order.
func patternedScalar(seed byte) []byte {
	scalar := patterned(contracts.P521PrivateKeySize, seed)
	scalar[0] = 0
	return scalar
}

func fromHex(t *testing.T, value string) []byte {
	t.Helper()
	out, err := hex.DecodeString(value)
	require.NoError(t, err)
	return out
}

func patternedWorker(t *testing.T, seed byte) hybridPrivateVector {
	t.Helper()
	_, private, err := slhdsa.GenerateKey(bytes.NewReader(patterned(96, seed)), slhdsa.SHAKE_256f)
	require.NoError(t, err)
	encoded, err := private.MarshalBinary()
	require.NoError(t, err)
	return hybridPrivateVector{
		P521Hex:      hex.EncodeToString(patternedScalar(seed + 1)),
		MlkemSeedHex: hex.EncodeToString(patterned(64, seed+2)),
		SlhdsaHex:    hex.EncodeToString(encoded),
	}
}

func restoreWorker(t *testing.T, v hybridPrivateVector) *noise.CompositeKeypair {
	t.Helper()
	worker, err := noise.RestoreCompositeKeypair(fromHex(t, v.P521Hex), fromHex(t, v.MlkemSeedHex), fromHex(t, v.SlhdsaHex))
	require.NoError(t, err)
	return worker
}

func (v hybridVector) entropy(t *testing.T) hybridEntropy {
	t.Helper()
	return hybridEntropy{
		p521Key: func() (*ecdh.PrivateKey, error) {
			return noise.ParseP521PrivateKey(fromHex(t, v.EphemeralScalarHex))
		},
		encapsulate: func(ek *mlkem.EncapsulationKey1024) ([]byte, []byte) {
			secret, ciphertext, err := mlkemtest.Encapsulate1024(ek, fromHex(t, v.EncapsulationSeedHex))
			require.NoError(t, err)
			return secret, ciphertext
		},
	}
}

func (v metadataVector) key(t *testing.T) *leapmuxv1.AccountMetadataKey {
	t.Helper()
	return &leapmuxv1.AccountMetadataKey{Epoch: v.Epoch, KeyMaterial: fromHex(t, v.KeyHex)}
}

func (v recoveryKeyVector) keyring(t *testing.T) *leapmuxv1.AccountMetadataKeyring {
	t.Helper()
	keyring := &leapmuxv1.AccountMetadataKeyring{}
	for _, key := range v.Keys {
		keyring.Keys = append(keyring.Keys, &leapmuxv1.AccountMetadataKey{Epoch: key.Epoch, KeyMaterial: fromHex(t, key.KeyHex)})
	}
	return keyring
}

func writeFixture(t *testing.T, path string, fixture any) {
	t.Helper()
	data, err := json.MarshalIndent(fixture, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o644))
}

func readFixture(t *testing.T, path string, fixture any) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, fixture))
}

func sourceHybridVectors(t *testing.T) hybridFixture {
	t.Helper()
	keyring, err := proto.MarshalOptions{Deterministic: true}.Marshal(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{
		{Epoch: 1, KeyMaterial: patterned(32, 5)},
		{Epoch: 2, KeyMaterial: patterned(32, 6)},
		{Epoch: 2, KeyMaterial: patterned(32, 7)},
	}})
	require.NoError(t, err)
	return hybridFixture{
		Readme: "Cross-language vectors of the LMXS format, which seals a payload to one Worker. Go owns this file (go test ./internal/seal -update-vectors), and frontend/src/lib/metadataCrypto.test.ts replays the same keys and entropy.",
		Vectors: []hybridVector{
			{
				Name: "a keyring with two keys of one epoch", WorkerPrivate: patternedWorker(t, 11), WorkerID: "worker-é", Purpose: PurposeAccountKeyring,
				EphemeralScalarHex: hex.EncodeToString(patternedScalar(21)), EncapsulationSeedHex: hex.EncodeToString(patterned(32, 22)),
				PlaintextHex: hex.EncodeToString(keyring),
			},
			{
				Name: "an empty payload", WorkerPrivate: patternedWorker(t, 31), WorkerID: "w", Purpose: "p",
				EphemeralScalarHex: hex.EncodeToString(patternedScalar(41)), EncapsulationSeedHex: hex.EncodeToString(patterned(32, 42)),
			},
		},
	}
}

func sourceMetadataVectors() metadataFixture {
	key := func(seed byte) string { return hex.EncodeToString(patterned(32, seed)) }
	return metadataFixture{
		Readme: "Cross-language vectors of the LMXM format, which seals the metadata of a workspace, and of the Recovery Key. Go owns this file (go test ./internal/seal -update-vectors), and frontend/src/lib/metadataCrypto.test.ts replays the same keys and nonces.",
		Vectors: []metadataVector{
			{Name: "a short title", Epoch: 1, KeyHex: key(1), OwnerUserID: "user-1", WorkspaceID: "workspace-1", NonceHex: hex.EncodeToString(patterned(24, 2)), Title: "Auth PKCE"},
			{Name: "an empty title", Epoch: 4294967295, KeyHex: key(3), OwnerUserID: "user-1", WorkspaceID: "workspace-2", NonceHex: hex.EncodeToString(patterned(24, 4))},
			{Name: "a title of the second size", Epoch: 7, KeyHex: key(5), OwnerUserID: "user-é", WorkspaceID: "workspace-3", NonceHex: hex.EncodeToString(patterned(24, 6)), Title: strings.Repeat("토큰 ", 60)},
			{Name: "a title of the third size", Epoch: 7, KeyHex: key(5), OwnerUserID: "user-1", WorkspaceID: "workspace-4", NonceHex: hex.EncodeToString(patterned(24, 8)), Title: strings.Repeat("x", 900)},
		},
		RecoveryKeys: []recoveryKeyVector{
			{Name: "one key", Keys: []recoveryKeyMember{{Epoch: 1, KeyHex: key(1)}}},
			{Name: "three epochs", Keys: []recoveryKeyMember{{Epoch: 1, KeyHex: key(1)}, {Epoch: 2, KeyHex: key(2)}, {Epoch: 3, KeyHex: key(3)}}},
			{Name: "two keys of one epoch", Keys: []recoveryKeyMember{{Epoch: 1, KeyHex: key(1)}, {Epoch: 2, KeyHex: key(2)}, {Epoch: 2, KeyHex: key(9)}}},
		},
	}
}

func hybridFixturePath(t *testing.T) string {
	t.Helper()
	return testutil.RepoPath(t, "testdata", "hybrid_seal_vectors.json")
}

func metadataFixturePath(t *testing.T) string {
	t.Helper()
	return testutil.RepoPath(t, "testdata", "metadata_seal_vectors.json")
}

func replayHybrid(t *testing.T, v hybridVector) hybridVector {
	t.Helper()
	keys, err := workerkeys.Of(restoreWorker(t, v.WorkerPrivate))
	require.NoError(t, err)
	v.WorkerPublic = hybridPublicVector{
		P521Hex: hex.EncodeToString(keys.GetP521()), MlkemHex: hex.EncodeToString(keys.GetMlkem()), SlhdsaHex: hex.EncodeToString(keys.GetSlhdsa()),
	}
	envelope, err := sealHybrid(v.entropy(t), keys, v.WorkerID, v.Purpose, fromHex(t, v.PlaintextHex))
	require.NoError(t, err)
	v.EnvelopeHex = hex.EncodeToString(envelope)
	return v
}

func replayMetadata(t *testing.T, v metadataVector) metadataVector {
	t.Helper()
	envelope, err := sealWorkspaceMeta(bytes.NewReader(fromHex(t, v.NonceHex)), v.key(t), v.OwnerUserID, v.WorkspaceID, &leapmuxv1.WorkspacePrivateMeta{Title: v.Title})
	require.NoError(t, err)
	v.EnvelopeHex = hex.EncodeToString(envelope)
	v.KeyFingerprint = KeyFingerprint(v.key(t))
	return v
}

// TestVectors is serial, because -update-vectors writes the files that the other
// tests read.
func TestVectors(t *testing.T) {
	if *updateVectors {
		hybrid := sourceHybridVectors(t)
		for i, v := range hybrid.Vectors {
			hybrid.Vectors[i] = replayHybrid(t, v)
		}
		writeFixture(t, hybridFixturePath(t), hybrid)
		metadata := sourceMetadataVectors()
		for i, v := range metadata.Vectors {
			metadata.Vectors[i] = replayMetadata(t, v)
		}
		for i, v := range metadata.RecoveryKeys {
			text, err := FormatRecoveryKey(v.keyring(t))
			require.NoError(t, err)
			metadata.RecoveryKeys[i].Text = text
		}
		writeFixture(t, metadataFixturePath(t), metadata)
	}

	var hybrid hybridFixture
	readFixture(t, hybridFixturePath(t), &hybrid)
	require.Len(t, hybrid.Vectors, 2)
	for _, v := range hybrid.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			assert.Equal(t, replayHybrid(t, v), v)
			plaintext, err := OpenHybrid(restoreWorker(t, v.WorkerPrivate), v.WorkerID, v.Purpose, fromHex(t, v.EnvelopeHex))
			require.NoError(t, err)
			assert.Equal(t, v.PlaintextHex, hex.EncodeToString(plaintext))
		})
	}

	var metadata metadataFixture
	readFixture(t, metadataFixturePath(t), &metadata)
	require.Len(t, metadata.Vectors, 4)
	sizes := map[int]bool{}
	for _, v := range metadata.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			assert.Equal(t, replayMetadata(t, v), v)
			envelope := fromHex(t, v.EnvelopeHex)
			sizes[len(envelope)] = true
			meta, err := OpenWorkspaceMeta(v.key(t), v.OwnerUserID, v.WorkspaceID, envelope)
			require.NoError(t, err)
			assert.Equal(t, v.Title, meta.GetTitle())
			epoch, err := WorkspaceMetaEpoch(envelope)
			require.NoError(t, err)
			assert.Equal(t, v.Epoch, epoch)
		})
	}
	assert.Equal(t, map[int]bool{256: true, 512: true, 1024: true}, sizes, "the vectors cover each size class")
	for _, v := range metadata.RecoveryKeys {
		t.Run("Recovery Key with "+v.Name, func(t *testing.T) {
			text, err := FormatRecoveryKey(v.keyring(t))
			require.NoError(t, err)
			assert.Equal(t, v.Text, text)
			keyring, err := ParseRecoveryKey(v.Text)
			require.NoError(t, err)
			assert.True(t, proto.Equal(v.keyring(t), keyring))
		})
	}
}

func TestSealHybridRoundTrip(t *testing.T) {
	t.Parallel()
	worker, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(worker)
	require.NoError(t, err)

	largest := bytes.Repeat([]byte{7}, hybridMaxPlaintext)
	first, err := SealHybrid(keys, "worker-1", PurposeAccountKeyring, largest)
	require.NoError(t, err)
	assert.Len(t, first, contracts.HybridSealMaxEnvelopeBytes)
	require.NoError(t, ValidateHybridHeader(first))
	opened, err := OpenHybrid(worker, "worker-1", PurposeAccountKeyring, first)
	require.NoError(t, err)
	assert.Equal(t, largest, opened)

	second, err := SealHybrid(keys, "worker-1", PurposeAccountKeyring, largest)
	require.NoError(t, err)
	assert.NotEqual(t, first, second, "each envelope has its own ephemeral keys")

	_, err = SealHybrid(keys, "worker-1", PurposeAccountKeyring, append(largest, 7))
	require.ErrorContains(t, err, "an envelope holds at most")
	_, err = SealHybrid(keys, "", PurposeAccountKeyring, nil)
	require.Error(t, err, "an envelope without a Worker ID has no recipient")
	_, err = SealHybrid(&leapmuxv1.WorkerPublicKeys{P521: keys.GetP521()}, "worker-1", PurposeAccountKeyring, nil)
	require.Error(t, err, "an incomplete key set is refused")
}

func TestOpenHybridRefusesEachChange(t *testing.T) {
	t.Parallel()
	var fixture hybridFixture
	readFixture(t, hybridFixturePath(t), &fixture)
	v := fixture.Vectors[0]
	worker := restoreWorker(t, v.WorkerPrivate)
	envelope := fromHex(t, v.EnvelopeHex)

	for name, offset := range map[string]int{
		"the ephemeral key":     versionEnd + 40,
		"the ML-KEM ciphertext": hybridPointEnd + 700,
		"the ciphertext":        hybridHeaderSize,
		"the tag":               len(envelope) - 1,
	} {
		changed := slices.Clone(envelope)
		changed[offset] ^= 1
		_, err := OpenHybrid(worker, v.WorkerID, v.Purpose, changed)
		require.Error(t, err, name)
	}
	_, err := OpenHybrid(worker, "worker-2", v.Purpose, envelope)
	require.ErrorIs(t, err, ErrOpen, "another Worker ID")
	_, err = OpenHybrid(worker, v.WorkerID, "another-purpose", envelope)
	require.ErrorIs(t, err, ErrOpen, "another purpose")
	other, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	_, err = OpenHybrid(other, v.WorkerID, v.Purpose, envelope)
	require.ErrorIs(t, err, ErrOpen, "another Worker")
}

func TestValidateHybridHeader(t *testing.T) {
	t.Parallel()
	var fixture hybridFixture
	readFixture(t, hybridFixturePath(t), &fixture)
	envelope := fromHex(t, fixture.Vectors[0].EnvelopeHex)
	change := func(mutate func([]byte)) []byte {
		out := slices.Clone(envelope)
		mutate(out)
		return out
	}
	for name, tc := range map[string]struct {
		envelope []byte
		want     string
	}{
		"nothing":                            {nil, "0 bytes"},
		"one byte below the smallest":        {envelope[:hybridMinEnvelope-1], "1721 bytes"},
		"one byte above the largest":         {append(slices.Clone(envelope), make([]byte, contracts.HybridSealMaxEnvelopeBytes+1-len(envelope))...), "65537 bytes"},
		"another magic":                      {change(func(b []byte) { b[3] = 'M' }), "does not start with LMXS"},
		"version 2":                          {change(func(b []byte) { b[4] = 2 }), "version 2"},
		"a point that is not on P-521":       {change(func(b []byte) { b[versionEnd+40] ^= 1 }), "P-521"},
		"a point in compressed form":         {change(func(b []byte) { b[versionEnd] = 2 }), "uncompressed"},
		"a protobuf keyring in plain":        {append([]byte("{}"), make([]byte, hybridMinEnvelope)...), "does not start with LMXS"},
		"an envelope of the workspace title": {append([]byte("LMXM\x01"), make([]byte, hybridMinEnvelope)...), "does not start with LMXS"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, ValidateHybridHeader(tc.envelope), tc.want)
		})
	}
}

func TestOpenWorkspaceMetaRefusesEachChange(t *testing.T) {
	t.Parallel()
	key, err := NewMetadataKey(3)
	require.NoError(t, err)
	envelope, err := SealWorkspaceMeta(key, "user-1", "workspace-1", &leapmuxv1.WorkspacePrivateMeta{Title: "Auth PKCE"})
	require.NoError(t, err)
	for name, offset := range map[string]int{
		"the epoch":      metadataHeaderEnd - 1,
		"the nonce":      metadataHeaderEnd,
		"the ciphertext": metadataNonceEnd,
		"the tag":        len(envelope) - 1,
	} {
		changed := slices.Clone(envelope)
		changed[offset] ^= 1
		_, err := OpenWorkspaceMeta(key, "user-1", "workspace-1", changed)
		require.ErrorIs(t, err, ErrOpen, name)
	}
	_, err = OpenWorkspaceMeta(key, "user-1", "workspace-2", envelope)
	require.ErrorIs(t, err, ErrOpen, "another workspace")
	_, err = OpenWorkspaceMeta(key, "user-2", "workspace-1", envelope)
	require.ErrorIs(t, err, ErrOpen, "another owner")
	other, err := NewMetadataKey(3)
	require.NoError(t, err)
	_, err = OpenWorkspaceMeta(other, "user-1", "workspace-1", envelope)
	require.ErrorIs(t, err, ErrOpen, "another key of the same epoch")
	// The epoch and the workspace ID are neighbors in the associated data. The length
	// before each value keeps a shifted border from giving the same bytes.
	_, err = OpenWorkspaceMeta(key, "user-1d", "esk-1", envelope)
	require.ErrorIs(t, err, ErrOpen)
}

func TestSealWorkspaceMetaSizes(t *testing.T) {
	t.Parallel()
	key, err := NewMetadataKey(1)
	require.NoError(t, err)
	// A title of n bytes from 128 on takes n+3 bytes in protobuf.
	for title, want := range map[int]int{0: 256, 1: 256, 256 - metadataOverhead - 3: 256, 256 - metadataOverhead - 2: 512, 512 - metadataOverhead - 3: 512, 512 - metadataOverhead - 2: 1024, 1024 - metadataOverhead - 3: 1024} {
		envelope, err := SealWorkspaceMeta(key, "user-1", "workspace-1", &leapmuxv1.WorkspacePrivateMeta{Title: strings.Repeat("a", title)})
		require.NoError(t, err)
		assert.Len(t, envelope, want, "a title of %d bytes", title)
		meta, err := OpenWorkspaceMeta(key, "user-1", "workspace-1", envelope)
		require.NoError(t, err)
		assert.Len(t, meta.GetTitle(), title)
	}
	_, err = SealWorkspaceMeta(key, "user-1", "workspace-1", &leapmuxv1.WorkspacePrivateMeta{Title: strings.Repeat("a", 1024-metadataOverhead-2)})
	require.ErrorContains(t, err, "an envelope holds at most")
}

func TestSealWorkspaceMetaRefusesAnUnusableKey(t *testing.T) {
	t.Parallel()
	meta := &leapmuxv1.WorkspacePrivateMeta{Title: "x"}
	for name, key := range map[string]*leapmuxv1.AccountMetadataKey{
		"no key":         nil,
		"no epoch":       {KeyMaterial: patterned(32, 1)},
		"a short key":    {Epoch: 1, KeyMaterial: patterned(31, 1)},
		"a key too long": {Epoch: 1, KeyMaterial: patterned(33, 1)},
	} {
		_, err := SealWorkspaceMeta(key, "user-1", "workspace-1", meta)
		require.Error(t, err, name)
	}
	key, err := NewMetadataKey(1)
	require.NoError(t, err)
	_, err = SealWorkspaceMeta(key, "", "workspace-1", meta)
	require.Error(t, err, "an envelope binds its owner")
	_, err = SealWorkspaceMeta(key, "user-1", "", meta)
	require.Error(t, err, "an envelope binds its workspace")
	_, err = NewMetadataKey(0)
	require.Error(t, err, "epoch 0 is the absence of a head")
}

func TestValidateWorkspaceMetaHeader(t *testing.T) {
	t.Parallel()
	key, err := NewMetadataKey(1)
	require.NoError(t, err)
	envelope, err := SealWorkspaceMeta(key, "user-1", "workspace-1", &leapmuxv1.WorkspacePrivateMeta{Title: "x"})
	require.NoError(t, err)
	require.NoError(t, ValidateWorkspaceMetaHeader(envelope))
	change := func(offset int, value byte) []byte {
		out := slices.Clone(envelope)
		out[offset] = value
		return out
	}
	for name, tc := range map[string]struct {
		envelope []byte
		want     string
	}{
		"nothing":               {nil, "0 bytes"},
		"a plain title":         {[]byte("Auth PKCE"), "9 bytes"},
		"an empty JSON object":  {[]byte("{}"), "2 bytes"},
		"a blob of 300 bytes":   {make([]byte, 300), "300 bytes"},
		"a blob of 256 zeros":   {make([]byte, 256), "does not start with LMXM"},
		"the magic of a Worker": {change(3, 'S'), "does not start with LMXM"},
		"version 2":             {change(4, 2), "version 2"},
		"epoch 0":               {change(8, 0), "no key epoch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, ValidateWorkspaceMetaHeader(tc.envelope), tc.want)
		})
	}
}

func TestKeyFingerprintCoversTheEpochAndTheKey(t *testing.T) {
	t.Parallel()
	key := &leapmuxv1.AccountMetadataKey{Epoch: 1, KeyMaterial: patterned(32, 1)}
	assert.Len(t, KeyFingerprint(key), 64)
	assert.NotEqual(t, KeyFingerprint(key), KeyFingerprint(&leapmuxv1.AccountMetadataKey{Epoch: 2, KeyMaterial: key.GetKeyMaterial()}))
	assert.NotEqual(t, KeyFingerprint(key), KeyFingerprint(&leapmuxv1.AccountMetadataKey{Epoch: 1, KeyMaterial: patterned(32, 2)}))
}

func TestRecoveryKey(t *testing.T) {
	t.Parallel()
	keyring := &leapmuxv1.AccountMetadataKeyring{}
	for epoch := range uint32(300) {
		keyring.Keys = append(keyring.Keys, &leapmuxv1.AccountMetadataKey{Epoch: epoch + 1, KeyMaterial: patterned(32, byte(epoch))})
	}
	text, err := FormatRecoveryKey(keyring)
	require.NoError(t, err)
	assert.NotContains(t, text, "=")
	assert.NotContains(t, text, "\n")
	parsed, err := ParseRecoveryKey(text)
	require.NoError(t, err)
	assert.True(t, proto.Equal(keyring, parsed), "300 keys round-trip")

	short, err := FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: keyring.GetKeys()[:1]})
	require.NoError(t, err)
	wrapped := "  " + strings.ToLower(short[:20]) + "\r\n\t" + short[20:] + "\n"
	parsed, err = ParseRecoveryKey(wrapped)
	require.NoError(t, err, "white space and the case of a letter carry no information")
	assert.Len(t, parsed.GetKeys(), 1)

	// Change each character of the text in turn. The last one also carries unused bits.
	for i := len(recoveryKeyPrefix); i < len(short); i++ {
		changed := []byte(short)
		if changed[i] == 'A' {
			changed[i] = 'B'
		} else {
			changed[i] = 'A'
		}
		_, err := ParseRecoveryKey(string(changed))
		require.ErrorIs(t, err, errMistypedRecoveryKey, "character %d", i)
	}
	last := []byte(short)
	last[len(last)-1]++
	_, err = ParseRecoveryKey(string(last))
	require.ErrorIs(t, err, errMistypedRecoveryKey, "a change in the unused bits of the last character")

	for name, tc := range map[string]struct {
		text string
		want error
	}{
		"an empty string":                   {"", errNotRecoveryKey},
		"another text":                      {"hunter2", errNotRecoveryKey},
		"another version":                   {"LMXR2-" + short[6:], errNotRecoveryKey},
		"only the prefix":                   {recoveryKeyPrefix, errMistypedRecoveryKey},
		"a missing last character":          {short[:len(short)-1], errMistypedRecoveryKey},
		"a character that is not in base32": {short[:10] + "1" + short[11:], errMistypedRecoveryKey},
	} {
		_, err := ParseRecoveryKey(tc.text)
		require.ErrorIs(t, err, tc.want, name)
	}

	_, err = FormatRecoveryKey(nil)
	require.Error(t, err, "an empty keyring has no Recovery Key")
	_, err = FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{{Epoch: 1}}})
	require.Error(t, err)
}

// Only a client with the key can write such an envelope, so this protects against its defects.
func TestOpenWorkspaceMetaRefusesAMalformedContent(t *testing.T) {
	t.Parallel()
	key, err := NewMetadataKey(1)
	require.NoError(t, err)
	valid, err := SealWorkspaceMeta(key, "user-1", "workspace-1", &leapmuxv1.WorkspacePrivateMeta{Title: "x"})
	require.NoError(t, err)
	header, nonce := valid[:metadataHeaderEnd], valid[metadataHeaderEnd:metadataNonceEnd]
	aad, err := workspaceMetaAAD(header, "user-1", "workspace-1")
	require.NoError(t, err)
	aead, err := workspaceMetaAEAD(key)
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		length  uint32
		content []byte
		want    string
	}{
		"a length beyond the envelope": {uint32(256 - metadataOverhead + 1), nil, "states a length beyond its envelope"},
		"the largest length":           {1<<32 - 1, nil, "states a length beyond its envelope"},
		"no protobuf message":          {2, []byte{0xff, 0xff}, "decode the workspace metadata"},
	} {
		padded := make([]byte, 256-metadataOverhead+lengthSize)
		binary.BigEndian.PutUint32(padded, tc.length)
		copy(padded[lengthSize:], tc.content)
		envelope := aead.Seal(slices.Clone(valid[:metadataNonceEnd]), nonce, padded, aad)
		require.Len(t, envelope, 256, name)
		_, err := OpenWorkspaceMeta(key, "user-1", "workspace-1", envelope)
		require.ErrorContains(t, err, tc.want, name)
	}
}

// The Hub supplies the public keys of a Worker, so a client seals nothing to a malformed one.
func TestSealHybridRefusesAMalformedWorkerKey(t *testing.T) {
	t.Parallel()
	pair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	for name, change := range map[string]func(*leapmuxv1.WorkerPublicKeys){
		"no P-521 key":                     func(k *leapmuxv1.WorkerPublicKeys) { k.P521 = nil },
		"a P-521 key outside of the curve": func(k *leapmuxv1.WorkerPublicKeys) { k.P521[len(k.P521)-1] ^= 1 },
		"a short ML-KEM key":               func(k *leapmuxv1.WorkerPublicKeys) { k.Mlkem = k.GetMlkem()[1:] },
		"an ML-KEM key of another form":    func(k *leapmuxv1.WorkerPublicKeys) { copy(k.GetMlkem(), bytes.Repeat([]byte{0xff}, 64)) },
	} {
		keys, err := workerkeys.Of(pair)
		require.NoError(t, err)
		keys = proto.CloneOf(keys)
		change(keys)
		envelope, err := SealHybrid(keys, "worker-1", PurposeAccountKeyring, []byte("keyring"))
		require.Error(t, err, name)
		assert.Empty(t, envelope, name)
	}
}

func TestParseRecoveryKeyRefusesAContentThatNoClientWrites(t *testing.T) {
	t.Parallel()
	entry := append([]byte{0, 0, 0, 1}, patterned(32, 1)...)
	for name, tc := range map[string]struct {
		body []byte
		want string
	}{
		"no key":                  {[]byte{0, 0}, errMistypedRecoveryKey.Error()},
		"more keys than it says":  {slices.Concat([]byte{0, 1}, entry, entry), errMistypedRecoveryKey.Error()},
		"fewer keys than it says": {slices.Concat([]byte{0, 2}, entry), errMistypedRecoveryKey.Error()},
		"a key without an epoch":  {slices.Concat([]byte{0, 1}, make([]byte, 4), patterned(32, 1)), "the Recovery Key holds an unusable key"},
	} {
		text := recoveryKeyPrefix + recoveryKeyEncoding.EncodeToString(slices.Concat(tc.body, recoveryKeyCheck(tc.body)))
		_, err := ParseRecoveryKey(text)
		require.ErrorContains(t, err, tc.want, name)
	}
}
