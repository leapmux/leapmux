package developertools

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestJournalAccessAndCursorStayWithOriginalAuthority(t *testing.T) {
	t.Parallel()
	const op = "8de5457b-ae21-4193-a904-757ec9aa61e5"
	a := Account{ID: "os-user", InstallationID: "installation"}
	p := Principal{Kind: "worker", AuthorityID: "hub", UserID: "user", WorkerID: "worker", PolicyOwnerID: "user"}
	j := &leapmuxv1.SetupJournal{AuthorityId: p.journalAuthority(a), PrincipalId: p.UserID, Receipt: &leapmuxv1.SetupReceipt{
		OperationId: op, DestinationId: a.destinationID(), State: leapmuxv1.SetupRunState_SETUP_RUN_STATE_COMPLETE,
		Items: []*leapmuxv1.SetupResultItem{{NextAction: leapmuxv1.SetupRecovery_SETUP_RECOVERY_VERIFY}, {Outcome: leapmuxv1.SetupOutcome_SETUP_OUTCOME_SKIPPED}},
	}}
	assert.True(t, p.ownsJournal(a, j, op))
	cursor := resultCursor(p.namespace(a), op)
	got, err := cursorOperation(p.namespace(a), cursor)
	require.NoError(t, err)
	assert.Equal(t, op, got)
	for _, change := range []func(*Principal, *Account){
		func(p *Principal, _ *Account) { p.Kind = "local" },
		func(p *Principal, _ *Account) { p.AuthorityID = "other hub" },
		func(p *Principal, _ *Account) { p.UserID = "other user" },
		func(p *Principal, _ *Account) { p.WorkerID = "other worker" },
		func(p *Principal, _ *Account) { p.PolicyOwnerID = "new owner" },
		func(_ *Principal, a *Account) { a.InstallationID = "another installation" },
		func(_ *Principal, a *Account) { a.ID = "other account" },
	} {
		other, b := p, a
		change(&other, &b)
		assert.False(t, other.ownsJournal(b, j, op))
		_, err := cursorOperation(other.namespace(b), cursor)
		assert.Error(t, err)
	}
	assert.EqualValues(t, 1, receiptSummary(j.Receipt).OutstandingItems)
	require.NoError(t, reviseJournal(j))
	before := j.Receipt.JournalRevision
	require.NoError(t, reviseJournal(j))
	assert.Equal(t, before, j.Receipt.JournalRevision)
	j.Receipt.Items[0].NextAction = leapmuxv1.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
	require.NoError(t, reviseJournal(j))
	assert.NotEqual(t, before, j.Receipt.JournalRevision)
	assert.Zero(t, receiptSummary(j.Receipt).OutstandingItems)
}

func TestAdmissionReplayRequiresTheOriginalRequest(t *testing.T) {
	t.Parallel()
	req := &leapmuxv1.ApplySetupRequest{OperationId: "a", ReviewDigest: "old"}
	same := proto.CloneOf(req)
	assert.True(t, identicalAdmission(req, same))
	same.ReviewDigest = "new"
	assert.False(t, identicalAdmission(req, same))
	assert.False(t, identicalAdmission(req, &leapmuxv1.RetireSetupRequest{OperationId: "a"}))
	assert.True(t, reviewMatches("expected", "expected"))
	assert.False(t, reviewMatches("expected", "different"))
	assert.False(t, reviewMatches("", ""))
}
