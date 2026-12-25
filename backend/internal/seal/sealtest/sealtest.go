// Package sealtest seals workspace titles for tests, with one fixed account metadata key.
package sealtest

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
)

// Key returns the account metadata key of the fixtures. It is epoch 1.
func Key() *leapmuxv1.AccountMetadataKey {
	return &leapmuxv1.AccountMetadataKey{Epoch: 1, KeyMaterial: bytes.Repeat([]byte{0x5e}, contracts.MetadataSealKeySize)}
}

// WorkspaceMeta seals title for the workspace workspaceID of ownerID.
func WorkspaceMeta(t testing.TB, ownerID, workspaceID, title string) []byte {
	t.Helper()
	envelope, err := seal.SealWorkspaceMeta(Key(), ownerID, workspaceID, &leapmuxv1.WorkspacePrivateMeta{Title: title})
	require.NoError(t, err)
	return envelope
}

// Title opens an envelope of WorkspaceMeta.
func Title(t testing.TB, ownerID, workspaceID string, envelope []byte) string {
	t.Helper()
	meta, err := seal.OpenWorkspaceMeta(Key(), ownerID, workspaceID, envelope)
	require.NoError(t, err)
	return meta.GetTitle()
}

// CreateWorkspaceRequest asks for a new workspace of ownerID with title.
func CreateWorkspaceRequest(t testing.TB, ownerID, title string) *leapmuxv1.CreateWorkspaceRequest {
	t.Helper()
	workspaceID := id.Generate()
	return &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: workspaceID, SealedMeta: WorkspaceMeta(t, ownerID, workspaceID, title)}
}

// NewTitleRequest gives the workspace workspaceID of ownerID a new title.
// revision is the revision that the client saw; a new workspace has revision 1.
func NewTitleRequest(t testing.TB, ownerID, workspaceID, title string, revision uint64) *leapmuxv1.UpdateWorkspaceMetaRequest {
	t.Helper()
	return &leapmuxv1.UpdateWorkspaceMetaRequest{WorkspaceId: workspaceID, SealedMeta: WorkspaceMeta(t, ownerID, workspaceID, title), ExpectedRevision: revision}
}
