package developertools

import (
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDesktopRecoveryScopeRequiresTheAuthenticatedJournalOwner(t *testing.T) {
	base, account := newTestHost(t)
	owner := Principal{Kind: "desktop", AuthorityID: "fixture-Hub", UserID: "owner", DesktopSession: "native-binding", CanReadFiles: true}
	formerOwner := owner
	formerOwner.WorkerID, formerOwner.PolicyOwnerID, formerOwner.PolicyStoreID = "Worker", owner.UserID, "old-store"
	formerlyBound := base.config
	formerlyBound.WorkerID = formerOwner.WorkerID
	old := New(formerlyBound).ForPrincipal(formerOwner)
	current := base.ForPrincipal(owner)
	intent := &pb.SetupIntent{DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_MUTED}
	request, reviewed := reviewedRequest(t, old, intent)
	result, err := old.Apply(t.Context(), request)
	require.NoError(t, err)
	scope := reviewed.GetRecoveryScopeId()
	require.NotEmpty(t, scope)
	require.Equal(t, scope, result.Receipt.RecoveryScopeId)
	inventory, err := current.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, reviewed.DestinationId, inventory.DestinationId)
	require.NotEqual(t, scope, inventory.RecoveryScopeId)
	lookup := &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: request.OperationId}
	_, err = current.Result(t.Context(), lookup)
	require.ErrorIs(t, err, ErrResultUnavailable)
	lookup.RecoveryScopeId = scope
	historic, err := current.Result(t.Context(), lookup)
	require.NoError(t, err)
	assert.Equal(t, result.Receipt.JournalRevision, historic.Receipt.JournalRevision)
	assert.Equal(t, scope, historic.Receipt.RecoveryScopeId)
	for _, other := range []Principal{
		{Kind: owner.Kind, UserID: "other-user", AuthorityID: owner.AuthorityID, DesktopSession: "fixture"},
		{Kind: owner.Kind, UserID: owner.UserID, AuthorityID: "other-Hub", DesktopSession: "fixture"},
	} {
		_, err := base.ForPrincipal(other).Result(t.Context(), lookup)
		require.ErrorIs(t, err, errSetupRecoveryScopeUnavailable)
	}
	absent := uuid.NewString()
	_, err = current.Retire(t.Context(), &pb.RetireSetupRequest{
		DestinationId: inventory.DestinationId, OperationId: absent, RecoveryScopeId: scope,
	})
	require.ErrorIs(t, err, errSetupRecoveryScopeUnavailable)
	lookup.OperationId, lookup.RecoveryScopeId = absent, inventory.RecoveryScopeId
	_, err = current.Result(t.Context(), lookup)
	require.ErrorIs(t, err, ErrResultUnavailable)
}
