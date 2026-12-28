package service

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// refusedArtifactIdentities pairs a caller with the Worker owner in each way
// that an artifact gate must refuse. A zero id on EITHER side must refuse: an
// unnamed caller must not reach the owner's artifacts, and a Worker whose
// owner the Hub has not delivered must authorize nobody.
var refusedArtifactIdentities = []struct {
	name       string
	callerID   func(owner userid.UserID) userid.UserID
	clearOwner bool
}{
	{name: "zero caller", callerID: func(userid.UserID) userid.UserID { return userid.UserID{} }},
	{name: "foreign caller", callerID: func(userid.UserID) userid.UserID { return userid.MustNew("artifact-stranger") }},
	{name: "owner not delivered", callerID: func(owner userid.UserID) userid.UserID { return owner }, clearOwner: true},
	{name: "zero caller and owner not delivered", callerID: func(userid.UserID) userid.UserID { return userid.UserID{} }, clearOwner: true},
}

// artifactIdentityFixture is the Worker state that every identity gate case
// starts from: an owned Worker with an active agent turn and one stored
// agent message.
type artifactIdentityFixture struct {
	svc       *Service
	publisher channel.Caller
	message   db.Message
}

func artifactIdentityPublishRequest() *leapmuxv1.PublishArtifactRequest {
	return &leapmuxv1.PublishArtifactRequest{
		RequestId: "identity-gate", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Identity gate", Source: []byte("<p>Identity gate</p>"),
	}
}

func publishArtifactForIdentityControl(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
	_, err := f.svc.publishArtifactRevision(t.Context(), caller, artifactIdentityPublishRequest(), nil)
	return err
}

func directArtifactOwner(t *testing.T, f artifactIdentityFixture) channel.Caller {
	return artifactTestCaller(t, f.svc)
}

// Each artifact entry point compares its caller with the Worker owner itself,
// in addition to the dispatcher's owner gate. The commit-time comparisons run
// again because the owner can change between admission and commit, so each one
// is driven directly with the identity that it must refuse.
func TestArtifactGatesRefuseZeroAndForeignIdentities(t *testing.T) {
	t.Parallel()
	gates := []struct {
		name string
		// owner returns the owner's caller for this gate.
		owner func(t *testing.T, f artifactIdentityFixture) channel.Caller
		// refuse drives the comparison with a caller that it must refuse.
		refuse func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error
		// control drives the same gate as the owner, so each refusal is about
		// the identity rather than a broken path. Without one, refuse runs as
		// the owner.
		control func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error
	}{
		{
			name:  "relay refusal",
			owner: func(_ *testing.T, f artifactIdentityFixture) channel.Caller { return f.publisher },
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				refusal := f.svc.ArtifactRelayRefusal(t.Context(), caller)
				if refusal == nil {
					return nil
				}
				require.EqualValues(t, codes.PermissionDenied, refusal.Code)
				require.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, refusal.Domain)
				require.Equal(t, errArtifactAccess.Error(), refusal.Message)
				return errArtifactAccess
			},
		},
		{
			name:  "caller identity",
			owner: directArtifactOwner,
			refuse: func(_ *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.authorizeArtifactCallerIdentity(caller, artifactLaunch{})
				return err
			},
		},
		{
			name:  "publisher authorization",
			owner: func(_ *testing.T, f artifactIdentityFixture) channel.Caller { return f.publisher },
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				launch, err := f.svc.authorizeArtifactPublisher(caller)
				if err == nil {
					require.Equal(t, f.publisher.SourceTabID, launch.agentID)
					return nil
				}
				require.Zero(t, launch)
				return err
			},
		},
		{
			name:   "publication admission",
			owner:  directArtifactOwner,
			refuse: publishArtifactForIdentityControl,
		},
		{
			name:  "direct commit",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.directArtifactPrincipal().commit(t.Context(), caller, preparedArtifactPublication{})
				return err
			},
			control: publishArtifactForIdentityControl,
		},
		{
			name: "terminal commit",
			owner: func(t *testing.T, f artifactIdentityFixture) channel.Caller {
				const terminalID = "identity-terminal"
				seedArtifactTerminal(t, f.svc, terminalID, t.TempDir())
				return terminalArtifactCaller(t, f.svc, terminalID, "identity-launch")
			},
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				principal := f.svc.terminalArtifactPrincipal(artifactLaunch{terminalID: caller.SourceTabID})
				_, err := principal.commit(t.Context(), caller, preparedArtifactPublication{})
				return err
			},
			control: publishArtifactForIdentityControl,
		},
		{
			name:  "agent commit",
			owner: func(_ *testing.T, f artifactIdentityFixture) channel.Caller { return f.publisher },
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				turn := f.svc.Output.captureArtifactTurn(caller.SourceTabID)
				require.NotNil(t, turn, "the fixture keeps the agent turn active")
				_, err := f.svc.commitAgentArtifactPublication(t.Context(), caller, turn, preparedArtifactPublication{})
				return err
			},
			control: publishArtifactForIdentityControl,
		},
		{
			name:  "discovery",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				request := discoverArtifactRequest(f.message, testDiscoveryCSV("md:v1:0:0:20", "Name\nidentity"))
				_, err := f.svc.discoverArtifacts(t.Context(), caller, request, nil)
				return err
			},
		},
		{
			name:  "message artifact listing",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.listMessageArtifacts(t.Context(), caller, &leapmuxv1.ListMessageArtifactsRequest{
					MessageIds: []string{f.message.ID},
				}, nil)
				return err
			},
		},
		{
			name:  "group upload staging",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.stageArtifactGroupUpload(t.Context(), caller, &leapmuxv1.StageArtifactGroupUploadRequest{
					Action: &leapmuxv1.StageArtifactGroupUploadRequest_Start{Start: &leapmuxv1.StartArtifactGroupUpload{Size: 1, Sha256: make([]byte, 32)}},
				}, nil)
				return err
			},
		},
		{
			name:  "group publication",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.publishArtifactGroup(t.Context(), caller, emptyGroupRequest("identity-group"), nil)
				return err
			},
		},
		{
			name:  "group publication of an agent",
			owner: func(_ *testing.T, f artifactIdentityFixture) channel.Caller { return f.publisher },
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.publishArtifactGroup(t.Context(), caller, emptyGroupRequest("identity-agent-group"), nil)
				return err
			},
		},
		{
			name:  "group change",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				group, err := f.svc.publishArtifactGroup(t.Context(), f.publisher, emptyGroupRequest("identity-target"), nil)
				if err != nil {
					// The gate under test refuses before it reads the group, so a
					// Worker without an owner needs none.
					group = &leapmuxv1.PublishArtifactGroupResponse{Group: &leapmuxv1.ArtifactGroupSummary{GroupId: "absent"}}
				}
				_, err = f.svc.hideArtifactGroup(t.Context(), caller, &leapmuxv1.HideArtifactGroupRequest{GroupId: group.GetGroup().GetGroupId()}, nil)
				return err
			},
		},
		{
			name:  "discovery staging",
			owner: directArtifactOwner,
			refuse: func(t *testing.T, f artifactIdentityFixture, caller channel.Caller) error {
				_, err := f.svc.stageArtifactDiscovery(t.Context(), caller, &leapmuxv1.StageArtifactDiscoveryRequest{
					Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{Start: &leapmuxv1.StartArtifactDiscovery{
						MessageId: f.message.ID, Sha256: make([]byte, 32), Size: 1,
					}},
				}, nil)
				return err
			},
		},
	}
	for _, gate := range gates {
		setup := func(t *testing.T) (artifactIdentityFixture, channel.Caller) {
			svc, _, publisher, _ := artifactPublicationFixture(t)
			f := artifactIdentityFixture{
				svc: svc, publisher: publisher,
				message: seedArtifactMessage(t, svc, publisher.SourceTabID, "identity-message"),
			}
			return f, gate.owner(t, f)
		}
		t.Run(gate.name+"/owner control", func(t *testing.T) {
			t.Parallel()
			f, owner := setup(t)
			control := gate.control
			if control == nil {
				control = gate.refuse
			}
			require.NoError(t, control(t, f, owner))
		})
		for _, identity := range refusedArtifactIdentities {
			t.Run(gate.name+"/"+identity.name, func(t *testing.T) {
				t.Parallel()
				f, owner := setup(t)
				caller := owner
				caller.UserID = identity.callerID(owner.UserID)
				if identity.clearOwner {
					f.svc.owner.Store(nil)
				}
				require.ErrorIs(t, gate.refuse(t, f, caller), errArtifactAccess)
			})
		}
	}
}

// A staged upload belongs to the caller that started it. A zero ID on either side
// must find no upload, so an unnamed caller cannot append to or commit the upload of
// another caller. A direct caller owns it through its channel, and a local-control
// caller through the launch of its tab.
func TestArtifactDiscoveryStageRefusesZeroAndForeignOwners(t *testing.T) {
	t.Parallel()
	lifetime := channel.NewChannelLifetime(t.Context())
	owner := userid.MustNew("stage-owner")
	launch := artifactLaunch{agentID: "agent"}
	manager := &stagedUploadManager{uploads: map[string]*stagedTransfer{
		"direct":         {id: "direct", principal: stagedUploadPrincipal{owner: owner, lifetime: lifetime}},
		"direct-unowned": {id: "direct-unowned", principal: stagedUploadPrincipal{lifetime: lifetime}},
		"local":          {id: "local", principal: stagedUploadPrincipal{owner: owner, launch: launch, launchID: "launch"}},
		"local-unowned":  {id: "local-unowned", principal: stagedUploadPrincipal{launch: launch, launchID: "launch"}},
		"without-launch": {id: "without-launch", principal: stagedUploadPrincipal{owner: owner}},
	}}
	direct := func(id userid.UserID) channel.Caller {
		c := channel.NewCaller(id, authscope.EveryGrantableScope())
		c.ChannelLifetime = lifetime
		return c
	}
	local := func(id userid.UserID, launchID string) channel.Caller {
		c := channel.LocalIPCCaller(id)
		c.ControlLaunchID = launchID
		return c
	}
	stranger := userid.MustNew("stage-stranger")
	otherChannel := direct(owner)
	otherChannel.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for name, refused := range map[string]struct {
		caller channel.Caller
		launch artifactLaunch
		upload string
	}{
		"zero direct caller":                  {direct(userid.UserID{}), artifactLaunch{}, "direct"},
		"foreign direct caller":               {direct(stranger), artifactLaunch{}, "direct"},
		"zero caller and zero owner":          {direct(userid.UserID{}), artifactLaunch{}, "direct-unowned"},
		"owner on an unowned upload":          {direct(owner), artifactLaunch{}, "direct-unowned"},
		"owner on another channel":            {otherChannel, artifactLaunch{}, "direct"},
		"zero local caller":                   {local(userid.UserID{}, "launch"), launch, "local"},
		"foreign local caller":                {local(stranger, "launch"), launch, "local"},
		"zero local caller and zero owner":    {local(userid.UserID{}, "launch"), launch, "local-unowned"},
		"another launch of the same tab":      {local(owner, "relaunched"), launch, "local"},
		"a blank launch":                      {local(owner, ""), launch, "local"},
		"another tab with the same launch ID": {local(owner, "launch"), artifactLaunch{terminalID: "terminal"}, "local"},
		"a retired launch":                    {local(owner, "launch"), artifactLaunch{}, "local"},
		"an upload without a launch":          {local(owner, ""), artifactLaunch{}, "without-launch"},
		"a local caller on a direct upload":   {local(owner, "launch"), launch, "direct"},
		"a direct caller on a local upload":   {direct(owner), artifactLaunch{}, "local"},
	} {
		require.Nil(t, manager.authorizedUploadLocked(refused.caller, refused.launch, refused.upload), name)
	}
	// Control: each owner finds its own upload.
	require.Same(t, manager.uploads["direct"], manager.authorizedUploadLocked(direct(owner), artifactLaunch{}, "direct"))
	require.Same(t, manager.uploads["local"], manager.authorizedUploadLocked(local(owner, "launch"), launch, "local"))
}

// A revocation proof names the owner that the Hub checked. A zero id on either
// side must revoke nothing: a proof that names no owner, a proof for another
// user, and a Worker whose owner is blank all match nobody.
func TestArtifactViewerProofRefusesZeroAndForeignOwners(t *testing.T) {
	t.Parallel()
	const viewerID = "proof-viewer"
	for _, tc := range []struct {
		name             string
		proofOwner       func(owner userid.UserID) string
		blankWorkerOwner bool
		revokes          bool
	}{
		{name: "proof without an owner", proofOwner: func(userid.UserID) string { return "" }},
		{name: "proof for another user", proofOwner: func(userid.UserID) string { return "artifact-stranger" }},
		{name: "blank Worker owner", proofOwner: func(owner userid.UserID) string { return owner.String() }, blankWorkerOwner: true},
		{name: "blank on both sides", proofOwner: func(userid.UserID) string { return "" }, blankWorkerOwner: true},
		// Control: the owner's proof revokes the viewer, so each refusal above
		// is about the identity rather than a broken proof.
		{name: "owner proof", proofOwner: func(owner userid.UserID) string { return owner.String() }, revokes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
			owner := artifactTestCaller(t, svc)
			var publication leapmuxv1.ArtifactRevisionView
			callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
				&leapmuxv1.PublishArtifactRequest{
					RequestId: "publish-for-proof", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
					Title: "Saved report", Source: []byte{0, 255},
				}, &publication)
			address := pinArtifactForTest(t, svc, dispatcher, owner, viewerID, testArtifactAddress(&publication))
			proof := &leapmuxv1.CheckArtifactViewerRevocationsResponse{
				WorkerId: svc.WorkerID, OwnerUserId: tc.proofOwner(owner.UserID), ConfirmedTabIds: []string{viewerID},
			}
			stored := svc.owner.Load()
			if tc.blankWorkerOwner {
				svc.owner.Store(&workerOwner{})
			}
			err := svc.applyArtifactViewerProofs(t.Context(), svc.owner.Load(), proof, map[string]leapmuxv1.TabType{viewerID: leapmuxv1.TabType_TAB_TYPE_ARTIFACT})
			svc.owner.Store(stored)
			read := &leapmuxv1.GetArtifactRequest{Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE}
			_, readErr := svc.getArtifact(t.Context(), owner, read, nil)
			if tc.revokes {
				require.NoError(t, err)
				require.ErrorIs(t, readErr, errArtifactNotFound, "the proof revokes the viewer")
				return
			}
			require.Error(t, err)
			require.NoError(t, readErr, "a refused proof leaves the viewer pinned")
		})
	}
}

// Each helper that binds the artifact owner column refuses a zero owner before
// its query runs. A zero owner unwraps to "", and "" would MATCH every
// blank-owner row instead of none.
func TestArtifactOwnerFilteredReadsRefuseZeroOwner(t *testing.T) {
	t.Parallel()
	svc, _, publisher, _ := artifactPublicationFixture(t)
	view, err := svc.publishArtifactRevision(t.Context(), publisher, artifactIdentityPublishRequest(), nil)
	require.NoError(t, err)
	address := testArtifactAddress(view)
	ref, messageID := address.GetRef(), view.GetOrigin().GetMessageId()
	require.NotEmpty(t, messageID, "an agent publication has a source message")
	ctx, q := t.Context(), svc.Queries
	for name, read := range map[string]func(owner userid.UserID) error{
		"loadArtifactRevision": func(owner userid.UserID) error {
			_, err := loadArtifactRevision(ctx, q, owner, ref)
			return err
		},
		"loadArtifactRevisionMetadata": func(owner userid.UserID) error {
			_, err := loadArtifactRevisionMetadata(ctx, q, owner, ref)
			return err
		},
		"findArtifactOrigin": func(owner userid.UserID) error {
			_, err := findArtifactOrigin(ctx, q, owner, ref, address.GetSource(), true)
			return err
		},
		"batchArtifactOrigins": func(owner userid.UserID) error {
			_, err := batchArtifactOrigins(ctx, q, owner, []string{ref.GetRevisionId()}, address.GetSource(), true)
			return err
		},
		"authorizeArtifactSource": func(owner userid.UserID) error {
			return authorizeArtifactSource(ctx, q, owner, address.GetRef(), address.GetSource(), true)
		},
		"loadLinkCandidateOccurrence": func(owner userid.UserID) error {
			_, _, err := loadLinkCandidateOccurrence(ctx, q, owner, &leapmuxv1.LinkArtifactRevisionRequest{
				Candidate: ref, CandidateMessageId: messageID,
			})
			return err
		},
		"loadArtifactPublication": func(owner userid.UserID) error {
			_, err := loadArtifactPublication(ctx, q, owner, true, "user:"+publisher.UserID.String(), "absent-request", make([]byte, 32))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, read(userid.UserID{}), errArtifactAccess)
			// Control: the owner reaches the same rows.
			require.NoError(t, read(publisher.UserID))
		})
	}
}

// The write helpers refuse a zero caller owner, and a blank stored owner,
// before they write. A refused write must leave no row behind.
func TestArtifactOwnerFilteredWritesRefuseZeroOwner(t *testing.T) {
	t.Parallel()
	svc, _, publisher, _ := artifactPublicationFixture(t)
	view, err := svc.publishArtifactRevision(t.Context(), publisher, artifactIdentityPublishRequest(), nil)
	require.NoError(t, err)
	ctx, q := t.Context(), svc.Queries

	_, err = recordArtifactPublicationReceiptAndLoad(ctx, q, userid.UserID{}, preparedArtifactPublication{
		callerScope: "user:zero-owner", requestID: "zero-owner", digest: make([]byte, 32),
	}, view.GetRevision().GetRef().GetRevisionId(), sql.NullString{}, sql.NullString{})
	require.ErrorIs(t, err, errArtifactAccess)
	_, err = createArtifactObservation(ctx, q, userid.UserID{}, "zero-owner-message", publisher.SourceTabID, "",
		discoveryCandidate{}, sqltime.NewSQLiteTime(svc.Clock.Now()))
	require.ErrorIs(t, err, errArtifactAccess)
	// The base row of a link is stored data. A blank stored owner reaches no row.
	_, err = svc.appendLinkedArtifactRevision(ctx, q, db.GetArtifactRevisionMetadataRow{},
		db.GetArtifactRevisionMetadataRow{}, db.GetArtifactMessageAccessRow{})
	require.ErrorIs(t, err, errArtifactAccess)

	assertArtifactTableCounts(t, svc, map[string]int{
		"artifact_families": 1, "artifact_revisions": 1, "artifact_publication_receipts": 1,
	})
}

func emptyGroupRequest(requestID string) *leapmuxv1.PublishArtifactGroupRequest {
	return &leapmuxv1.PublishArtifactGroupRequest{Input: &leapmuxv1.PublishArtifactGroupRequest_Batch{
		Batch: &leapmuxv1.ArtifactGroupBatch{RequestId: requestID, Title: "Group", AllowEmpty: true},
	}}
}
