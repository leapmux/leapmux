package developertools

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestReviewBindsTheSelectedDestinationAndChanges(t *testing.T) {
	intent := &leapmuxv1.SetupIntent{
		DestinationId: "machine", Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE,
		Changes: []*leapmuxv1.SetupChoice{
			{Key: directoryKey(leapmuxv1.SetupDirectory_SETUP_DIRECTORY_SYSTEM), Selected: false},
			{Key: completionKey(leapmuxv1.SetupShell_SETUP_SHELL_FISH), Selected: true},
		},
	}
	canonical, err := canonicalIntent(intent, "machine")
	require.NoError(t, err)
	reversed := proto.CloneOf(intent)
	reversed.Changes[0], reversed.Changes[1] = reversed.Changes[1], reversed.Changes[0]
	other, err := canonicalIntent(reversed, "machine")
	require.NoError(t, err)
	assert.True(t, proto.Equal(canonical, other))
	_, err = canonicalIntent(reversed, "other")
	require.Error(t, err)
	a := Account{InstallationID: "installation", ID: "account"}
	p := Principal{Kind: "worker", AuthorityID: "hub", UserID: "owner", WorkerID: "one"}
	approvals, err := approvedChanges([]*leapmuxv1.SetupChange{{Id: "x", Actionable: true, UnitId: "unit", Precondition: "r"}, {Id: "note"}, {Id: "y", Actionable: true, UnitId: "unit", Precondition: "s"}})
	require.NoError(t, err)
	require.Len(t, approvals, 2)
	sign := func(key, session, bundle string, principal Principal, req *leapmuxv1.SetupIntent, items []*leapmuxv1.SetupApproval) string {
		t.Helper()
		token, err := reviewSignature([]byte(key), principal.namespace(a), session, bundle, req, items)
		require.NoError(t, err)
		return token
	}
	token := sign("key", "session", "bundle", p, canonical, approvals)
	reviewedUnit := approvals[0].UnitId
	approvals[0].UnitId = "other"
	assert.NotEqual(t, token, sign("key", "session", "bundle", p, canonical, approvals))
	approvals[0].UnitId = reviewedUnit
	assert.NotEqual(t, token, sign("other", "session", "bundle", p, canonical, approvals))
	assert.NotEqual(t, token, sign("key", "new session", "bundle", p, canonical, approvals))
	assert.NotEqual(t, token, sign("key", "session", "new bundle", p, canonical, approvals))
	other.Changes = other.Changes[:1]
	assert.NotEqual(t, token, sign("key", "session", "bundle", p, other, approvals))
	approvals[0], approvals[1] = approvals[1], approvals[0]
	assert.NotEqual(t, token, sign("key", "session", "bundle", p, canonical, approvals))
	approvals[0], approvals[1] = approvals[1], approvals[0]
	p.UserID = "another owner"
	assert.NotEqual(t, token, sign("key", "session", "bundle", p, canonical, approvals))
}

func TestReviewRejectsAmbiguousChoices(t *testing.T) {
	req := &leapmuxv1.SetupIntent{DestinationId: "machine", Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE}
	for _, keys := range [][]*leapmuxv1.SetupKey{
		{nil}, {{}}, {directoryKey(0)}, {completionKey(999)},
		{profileKey("")}, {profileKey("p"), profileKey("p")},
	} {
		r := proto.CloneOf(req)
		for _, key := range keys {
			r.Changes = append(r.Changes, &leapmuxv1.SetupChoice{Key: key})
		}
		_, err := canonicalIntent(r, "machine")
		assert.Error(t, err)
	}
	req.ProtoReflect().SetUnknown([]byte{0xc0, 0x0c, 0x01})
	_, err := canonicalIntent(req, "machine")
	require.Error(t, err)
}
