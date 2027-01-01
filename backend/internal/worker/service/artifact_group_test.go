package service

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	groupPublishProcedure = leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure
	groupStageProcedure   = leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure
	groupTreeProcedure    = leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure
	groupArchiveProcedure = leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure
)

// groupFixture has an agent with an active turn, the owner, and two terminals of two
// workspaces.
type groupFixture struct {
	svc        *Service
	dispatcher *testServiceDispatcher
	agent      channel.Caller
	direct     channel.Caller
	tabA, tabB channel.Caller
	dirB       string
	requests   int
}

func newGroupFixture(t *testing.T, opts ...setupOption) *groupFixture {
	t.Helper()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t, opts...)
	f := &groupFixture{
		svc: svc, dispatcher: dispatcher, agent: publisher, direct: artifactTestCaller(t, svc),
		dirB: pathutil.CanonicalizeAbsent(t.TempDir()),
	}
	seedArtifactTerminal(t, svc, "tab-a", t.TempDir())
	seedArtifactTerminal(t, svc, "tab-b", f.dirB)
	f.tabA = terminalArtifactCaller(t, svc, "tab-a", "launch-a")
	f.tabB = terminalArtifactCaller(t, svc, "tab-b", "launch-b")
	return f
}

func groupItem(path, content string) *leapmuxv1.ArtifactGroupItemInput {
	return &leapmuxv1.ArtifactGroupItemInput{RelativePath: path, Source: []byte(content)}
}

func groupImage(t *testing.T, path string) *leapmuxv1.ArtifactGroupItemInput {
	t.Helper()
	return &leapmuxv1.ArtifactGroupItemInput{RelativePath: path, Source: testPNGBytes(t, 8, 8)}
}

func groupBatchRequest(batch *leapmuxv1.ArtifactGroupBatch) *leapmuxv1.PublishArtifactGroupRequest {
	return &leapmuxv1.PublishArtifactGroupRequest{Input: &leapmuxv1.PublishArtifactGroupRequest_Batch{Batch: batch}}
}

// publish sends one batch and requires that it succeeds.
func (f *groupFixture) publish(t *testing.T, caller channel.Caller, batch *leapmuxv1.ArtifactGroupBatch) *leapmuxv1.PublishArtifactGroupResponse {
	t.Helper()
	if batch.RequestId == "" {
		f.requests++
		batch.RequestId = fmt.Sprintf("request-%d", f.requests)
	}
	var response leapmuxv1.PublishArtifactGroupResponse
	callArtifactRPC(t, f.dispatcher, caller, groupPublishProcedure, groupBatchRequest(batch), &response)
	require.NotEmpty(t, response.GetGroup().GetGroupId())
	return &response
}

func (f *groupFixture) refuse(t *testing.T, caller channel.Caller, procedure string, request proto.Message, code codes.Code, label string) string {
	t.Helper()
	writer := callArtifactRPC(t, f.dispatcher, caller, procedure, request, nil)
	if !assert.Len(t, writer.errors, 1, label) {
		return ""
	}
	assert.Equal(t, code.String(), codes.Code(writer.errors[0].code).String(), "%s: %s", label, writer.errors[0].message)
	return writer.errors[0].message
}

func (f *groupFixture) refuseBatch(t *testing.T, caller channel.Caller, batch *leapmuxv1.ArtifactGroupBatch, code codes.Code, label string) string {
	t.Helper()
	f.requests++
	batch.RequestId = fmt.Sprintf("request-%d", f.requests)
	return f.refuse(t, caller, groupPublishProcedure, groupBatchRequest(batch), code, label)
}

// tree reads a group with its descendants as "path" entries, groups with a slash.
func (f *groupFixture) tree(t *testing.T, caller channel.Caller, address *leapmuxv1.ArtifactGroupAddress) *leapmuxv1.GetArtifactGroupTreeResponse {
	t.Helper()
	var response leapmuxv1.GetArtifactGroupTreeResponse
	callArtifactRPC(t, f.dispatcher, caller, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: address}, &response)
	return &response
}

func libraryGroup(groupID string) *leapmuxv1.ArtifactGroupAddress {
	return &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: groupID}, Source: artifactGroupLibrarySource()}
}

func nodePaths(nodes []*leapmuxv1.ArtifactGroupNode) []string {
	paths := []string{}
	for _, node := range nodes {
		if node.GetGroup() != nil {
			paths = append(paths, node.GetRelativePath()+"/")
			paths = append(paths, nodePaths(node.GetChildren())...)
			continue
		}
		paths = append(paths, node.GetRelativePath())
	}
	return paths
}

// find returns the node at a path of a tree.
func findNode(t *testing.T, nodes []*leapmuxv1.ArtifactGroupNode, path string) *leapmuxv1.ArtifactGroupNode {
	t.Helper()
	for _, node := range nodes {
		if node.GetRelativePath() == path {
			return node
		}
		if strings.HasPrefix(path, node.GetRelativePath()+"/") {
			return findNode(t, node.GetChildren(), path)
		}
	}
	require.Failf(t, "the tree has no entry", "%s in %v", path, nodePaths(nodes))
	return nil
}

func (f *groupFixture) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	_, err := f.svc.DB.ExecContext(t.Context(), statement, args...)
	require.NoError(t, err)
}

// pinGroup binds a viewer tab to a group.
func (f *groupFixture) pinGroup(t *testing.T, tabID, groupID string) {
	t.Helper()
	owner := f.direct.UserID.String()
	require.NoError(t, f.svc.Queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
		UserID: owner, TabID: tabID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP), Payload: []byte{},
	}))
	require.NoError(t, f.svc.Queries.BindArtifactGroupTab(t.Context(), db.BindArtifactGroupTabParams{UserID: owner, TabID: tabID, GroupID: groupID}))
}

func (f *groupFixture) read(t *testing.T, caller channel.Caller, address *leapmuxv1.ArtifactAddress) *leapmuxv1.GetArtifactResponse {
	t.Helper()
	return readArtifactTestSource(t, f.dispatcher, caller, address)
}

func readRequest(address *leapmuxv1.ArtifactAddress) *leapmuxv1.GetArtifactRequest {
	return &leapmuxv1.GetArtifactRequest{Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE}
}

func (f *groupFixture) groupRow(t *testing.T, groupID string) db.ArtifactGroup {
	t.Helper()
	row, err := f.svc.Queries.GetArtifactGroupByID(t.Context(), db.GetArtifactGroupByIDParams{OwnerUserID: f.direct.UserID.String(), ID: groupID})
	require.NoError(t, err)
	return row
}

func (f *groupFixture) familyRow(t *testing.T, artifactID string) db.ArtifactFamily {
	t.Helper()
	row, err := f.svc.Queries.GetArtifactFamilyOwner(t.Context(), db.GetArtifactFamilyOwnerParams{OwnerUserID: f.direct.UserID.String(), ID: artifactID})
	require.NoError(t, err)
	return row
}

func (f *groupFixture) card(t *testing.T, messageID string) artifactGroupCard {
	t.Helper()
	row, err := f.svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{AgentID: f.agent.SourceTabID, ID: messageID})
	require.NoError(t, err)
	raw, err := msgcodec.Decompress(row.Content, row.ContentCompression)
	require.NoError(t, err)
	var envelope artifactGroupPublicationEnvelope
	require.NoError(t, json.Unmarshal(raw, &envelope))
	return envelope.Publication
}

// watchArtifactChanges records every ArtifactRevisionsChanged command of the owner.
func (f *groupFixture) watchArtifactChanges(t *testing.T) <-chan *leapmuxv1.ArtifactRevisionsChanged {
	t.Helper()
	changes := make(chan *leapmuxv1.ArtifactRevisionsChanged, 64)
	ctx, cancel := context.WithCancel(t.Context())
	done := subscribeReady(t, ctx, f.svc.PrivateEvents, f.direct.UserID.String(), PrivateSubscribeOptions{}, func(event *leapmuxv1.WorkerPrivateEvent) error {
		if changed := event.GetCommand().GetArtifactRevisionsChanged(); changed != nil {
			changes <- changed
		}
		return nil
	})
	t.Cleanup(func() { cancel(); <-done })
	return changes
}

func checkoutBatch(t *testing.T) *leapmuxv1.ArtifactGroupBatch {
	t.Helper()
	return &leapmuxv1.ArtifactGroupBatch{
		Title: "Checkout Flow Verification", Summary: "Post-fix audit",
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("summary.md", "# Checkout\n\nAll captures passed."),
			groupImage(t, "desktop/step-1.png"), groupImage(t, "desktop/step-2.png"), groupImage(t, "mobile/step-1.png"),
		},
	}
}

func TestPublishArtifactGroupAtomicTreeAndSingleChatCard(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	changes := f.watchArtifactChanges(t)
	batch := checkoutBatch(t)
	published := f.publish(t, f.agent, batch)
	assert.EqualValues(t, 4, published.GetCreatedCount())
	assert.Zero(t, published.GetRevisedCount()+published.GetUnchangedCount())
	assert.False(t, published.GetItemsTruncated())
	require.Len(t, published.GetItems(), 4)
	group := published.GetGroup()
	assert.EqualValues(t, 4, group.GetItemCount())
	assert.EqualValues(t, 2, group.GetSubgroupCount())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, group.GetKindCounts()[0].GetKind())
	assert.EqualValues(t, 3, group.GetKindCounts()[0].GetCount())
	assertArtifactTableCounts(t, f.svc, map[string]int{
		"artifact_groups": 3, "artifact_families": 4, "artifact_revisions": 4, "messages": 1,
		"artifact_group_message_refs": 1, "artifact_group_publication_receipts": 1,
	})

	tree := f.tree(t, f.direct, libraryGroup(group.GetGroupId()))
	assert.Equal(t, []string{"summary.md", "desktop/", "desktop/step-1.png", "desktop/step-2.png", "mobile/", "mobile/step-1.png"}, nodePaths(tree.GetNodes()))
	assert.False(t, tree.GetTruncated())
	for _, item := range published.GetItems() {
		family := f.familyRow(t, item.GetView().GetRevision().GetRef().GetArtifactId())
		assert.Zero(t, family.RetainedInLibrary, "the root group owns the retention")
		assert.Equal(t, group.GetGroupId(), family.RootGroupID)
		assert.Equal(t, family.GroupRelativePath, item.GetRelativePath())
	}

	messageID := group.GetOrigin().GetMessageId()
	require.NotEmpty(t, messageID)
	assert.Equal(t, messageID, group.GetSource().GetMessageId())
	card := f.card(t, messageID)
	assert.Equal(t, group.GetGroupId(), card.GroupID)
	assert.EqualValues(t, 4, card.ItemCount)
	assert.Equal(t, []artifactGroupCardKind{{"image", 3}, {"markdown", 1}}, card.KindCounts)
	require.Len(t, card.PreviewItems, 3)
	assert.Equal(t, "summary.md", card.PreviewItems[0].RelativePath)
	assert.EqualValues(t, 1, card.PreviewItems[0].Ordinal)
	assert.True(t, card.PreviewItems[1].IsGroup)
	assert.EqualValues(t, 2, card.PreviewItems[1].ItemCount)
	require.Len(t, card.MediaPreviews, 3)
	assert.Equal(t, "desktop/step-1.png", card.MediaPreviews[0].RelativePath)
	for _, entry := range append(card.MediaPreviews, card.PreviewItems[0]) {
		read := f.read(t, f.direct, &leapmuxv1.ArtifactAddress{
			Ref: &leapmuxv1.ArtifactRef{ArtifactId: entry.ArtifactID, RevisionId: entry.RevisionID}, Source: artifactMessageSource(messageID),
		})
		assert.Equal(t, messageID, read.GetView().GetOrigin().GetMessageId(), "the card is the destination of %s", entry.RelativePath)
	}

	change := testutil.Receive(t, changes, "the change of the group")
	assert.Equal(t, group.GetGroupId(), change.GetGroupId())
	assert.Len(t, change.GetArtifactIds(), 4)

	var replay leapmuxv1.PublishArtifactGroupResponse
	callArtifactRPC(t, f.dispatcher, f.agent, groupPublishProcedure, groupBatchRequest(batch), &replay)
	assert.True(t, proto.Equal(published, &replay))
	conflicting := proto.CloneOf(batch)
	conflicting.Title = "Another title"
	f.refuse(t, f.agent, groupPublishProcedure, groupBatchRequest(conflicting), codes.AlreadyExists, "another batch with one request ID")
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_groups": 3, "messages": 1})

	// Without a card, the library keeps the group, because no message refers to it.
	quiet := checkoutBatch(t)
	quiet.SuppressCard = true
	hidden := f.publish(t, f.agent, quiet)
	assert.Nil(t, hidden.GetGroup().GetOrigin())
	assert.True(t, hidden.GetGroup().GetSource().GetLibrary())
	assert.EqualValues(t, 1, f.groupRow(t, hidden.GetGroup().GetGroupId()).RetainedInLibrary)
	assert.Zero(t, f.groupRow(t, group.GetGroupId()).RetainedInLibrary)
	assertArtifactTableCounts(t, f.svc, map[string]int{"messages": 1})
	assert.Len(t, testutil.Receive(t, changes, "the change of the second group").GetArtifactIds(), 4)
	assert.Empty(t, changes, "each batch reports one change")
}

func TestArtifactGroupCardLimitsItsPreviews(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	batch := &leapmuxv1.ArtifactGroupBatch{Title: "Many"}
	for i := range 12 {
		batch.Items = append(batch.Items, groupImage(t, fmt.Sprintf("shot-%02d.png", i)))
	}
	published := f.publish(t, f.agent, batch)
	card := f.card(t, published.GetGroup().GetOrigin().GetMessageId())
	assert.Len(t, card.PreviewItems, contracts.MaxArtifactGroupPreviewItems)
	assert.Len(t, card.MediaPreviews, contracts.MaxArtifactGroupThumbnailStrip)
	assert.EqualValues(t, 12, card.ItemCount)
	// A thumbnail that is also a preview row needs one reference only.
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_message_refs": contracts.MaxArtifactGroupPreviewItems})
}

func TestPublishArtifactGroupResponseFitsTheChannel(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	batch := &leapmuxv1.ArtifactGroupBatch{RequestId: "budget", Title: "Many"}
	for i := range 60 {
		batch.Items = append(batch.Items, groupItem(fmt.Sprintf("d%d/note-%02d.md", i%3, i), fmt.Sprintf("# Note %d", i)))
	}
	send := func(budget int) *leapmuxv1.PublishArtifactGroupResponse {
		response, err := f.svc.publishArtifactGroup(t.Context(), f.direct, groupBatchRequest(batch), &budgetWriter{budget: budget})
		require.NoError(t, err)
		assert.LessOrEqual(t, proto.Size(response), budget)
		return response
	}
	full := send(1 << 20)
	assert.Len(t, full.GetItems(), 60)
	assert.False(t, full.GetItemsTruncated())
	narrow := send(4096)
	assert.True(t, narrow.GetItemsTruncated())
	assert.Less(t, len(narrow.GetItems()), 60)
	assert.NotEmpty(t, narrow.GetItems())
	assert.EqualValues(t, 60, narrow.GetCreatedCount())

	// The first answer of a request obeys the limit too. A failure at that point would
	// lose the result of a publication that is already in the library.
	batch.RequestId = "narrow-first"
	first := send(4096)
	assert.True(t, first.GetItemsTruncated())
	assert.EqualValues(t, 60, first.GetCreatedCount())
	for _, budget := range []int{4096, 1 << 20} {
		assert.True(t, proto.Equal(first, send(budget)), "a retry repeats the first answer, also on a channel with room for more")
	}
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_group_publication_receipts": 2, "artifact_families": 120})

	address := libraryGroup(full.GetGroup().GetGroupId())
	read := func(budget int, depth uint32) (*leapmuxv1.GetArtifactGroupTreeResponse, error) {
		return f.svc.getArtifactGroupTree(t.Context(), f.direct, &leapmuxv1.GetArtifactGroupTreeRequest{Address: address, MaxDepth: depth}, &budgetWriter{budget: budget})
	}
	shallow, err := read(1<<20, 1)
	require.NoError(t, err)
	assert.Len(t, shallow.GetNodes(), 3)
	assert.False(t, shallow.GetTruncated(), "a depth that the caller chose is no truncation")
	cut, err := read(4096, 0)
	require.NoError(t, err)
	assert.True(t, cut.GetTruncated())
	assert.LessOrEqual(t, proto.Size(cut), 4096)
	require.Len(t, cut.GetNodes(), 3)
	for _, node := range cut.GetNodes() {
		assert.Empty(t, node.GetChildren(), "a subgroup lists all of its children or none")
		assert.EqualValues(t, 20, node.GetGroup().GetItemCount())
	}
	partial, err := read(proto.Size(shallow)-1, 0)
	require.NoError(t, err)
	assert.True(t, partial.GetTruncated())
	assert.Len(t, partial.GetNodes(), 2)
	_, err = read(proto.Size(shallow.GetGroup())+16, 0)
	var status *rpcStatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, codes.ResourceExhausted, status.code)
}

func stageGroupBatch(t *testing.T, f *groupFixture, caller channel.Caller, batch *leapmuxv1.ArtifactGroupBatch, chunk int) (string, []byte) {
	t.Helper()
	data, err := proto.Marshal(batch)
	require.NoError(t, err)
	digest := sha256.Sum256(data)
	var started leapmuxv1.ArtifactGroupUploadProgress
	callArtifactRPC(t, f.dispatcher, caller, groupStageProcedure, startGroupUpload(uint64(len(data)), digest[:]), &started)
	require.NotEmpty(t, started.GetTransferId())
	for offset := 0; offset < len(data) && chunk > 0; offset += chunk {
		var progress leapmuxv1.ArtifactGroupUploadProgress
		callArtifactRPC(t, f.dispatcher, caller, groupStageProcedure,
			appendGroupUpload(started.GetTransferId(), uint64(offset), data[offset:min(offset+chunk, len(data))]), &progress)
		assert.EqualValues(t, min(offset+chunk, len(data)), progress.GetReceived())
	}
	return started.GetTransferId(), data
}

func startGroupUpload(size uint64, digest []byte) *leapmuxv1.StageArtifactGroupUploadRequest {
	return &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_Start{
		Start: &leapmuxv1.StartArtifactGroupUpload{Size: size, Sha256: digest},
	}}
}

func appendGroupUpload(id string, offset uint64, data []byte) *leapmuxv1.StageArtifactGroupUploadRequest {
	return &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_Append{
		Append: &leapmuxv1.AppendArtifactGroupUpload{TransferId: id, Offset: offset, Data: data},
	}}
}

func stagedGroupRequest(id string) *leapmuxv1.PublishArtifactGroupRequest {
	return &leapmuxv1.PublishArtifactGroupRequest{Input: &leapmuxv1.PublishArtifactGroupRequest_StagedTransferId{StagedTransferId: id}}
}

func TestPublishArtifactGroupStagedUpload(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newGroupFixture(t, withClock(clock))
	// A small message size of the Worker must not restrict a chunk of local IPC.
	f.svc.MaxMessageSize = 64 * 1024
	large := func(requestID string) *leapmuxv1.ArtifactGroupBatch {
		return &leapmuxv1.ArtifactGroupBatch{RequestId: requestID, Title: "Large", Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("large.txt", strings.Repeat("line\n", 600_000)),
		}}
	}
	for name, tc := range map[string]struct {
		caller channel.Caller
		chunk  int
	}{
		"local":  {f.tabA, artifact.MaxGroupUploadChunkBytes},
		"direct": {f.direct, 512 * 1024},
	} {
		id, data := stageGroupBatch(t, f, tc.caller, large("staged-"+name), tc.chunk)
		require.Greater(t, len(data), artifact.MaxInlineGroupBatchBytes)
		var response leapmuxv1.PublishArtifactGroupResponse
		callArtifactRPC(t, f.dispatcher, tc.caller, groupPublishProcedure, stagedGroupRequest(id), &response)
		assert.EqualValues(t, 1, response.GetCreatedCount(), name)
		f.refuse(t, tc.caller, groupPublishProcedure, stagedGroupRequest(id), codes.PermissionDenied, name+": a committed transfer is gone")
	}
	f.refuse(t, f.tabA, groupPublishProcedure, groupBatchRequest(large("inline")), codes.InvalidArgument, "a large inline batch")

	small := &leapmuxv1.ArtifactGroupBatch{RequestId: "small", Title: "Small", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")}}
	id, data := stageGroupBatch(t, f, f.tabA, small, 0)
	f.refuse(t, f.tabA, groupPublishProcedure, stagedGroupRequest(id), codes.InvalidArgument, "an incomplete transfer")
	f.refuse(t, f.tabA, groupStageProcedure, appendGroupUpload(id, 1, data[1:]), codes.InvalidArgument, "a gap before the chunk")
	f.refuse(t, f.tabA, groupStageProcedure, appendGroupUpload(id, 0, append(slices.Clone(data), 0)), codes.InvalidArgument, "more bytes than declared")
	f.refuse(t, f.tabA, groupStageProcedure, appendGroupUpload(id, 0, make([]byte, artifact.MaxGroupUploadChunkBytes+1)), codes.InvalidArgument, "a chunk past the limit")
	for name, stranger := range map[string]channel.Caller{"another tab": f.tabB, "the owner": f.direct} {
		f.refuse(t, stranger, groupStageProcedure, appendGroupUpload(id, 0, data), codes.PermissionDenied, name+" appends")
		f.refuse(t, stranger, groupPublishProcedure, stagedGroupRequest(id), codes.PermissionDenied, name+" commits")
		f.refuse(t, stranger, groupStageProcedure, cancelGroupUpload(id), codes.PermissionDenied, name+" cancels")
	}
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, cancelGroupUpload(id), &leapmuxv1.ArtifactGroupUploadProgress{})
	f.refuse(t, f.tabA, groupStageProcedure, appendGroupUpload(id, 0, data), codes.PermissionDenied, "a cancelled transfer")

	f.refuse(t, f.tabA, groupStageProcedure, startGroupUpload(contracts.MaxArtifactGroupBatchBytes+1, make([]byte, 32)), codes.InvalidArgument, "an oversize batch")
	f.refuse(t, f.tabA, groupStageProcedure, startGroupUpload(1, make([]byte, 31)), codes.InvalidArgument, "a short digest")
	var wrong leapmuxv1.ArtifactGroupUploadProgress
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, startGroupUpload(uint64(len(data)), make([]byte, 32)), &wrong)
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, appendGroupUpload(wrong.GetTransferId(), 0, data), &leapmuxv1.ArtifactGroupUploadProgress{})
	f.refuse(t, f.tabA, groupPublishProcedure, stagedGroupRequest(wrong.GetTransferId()), codes.InvalidArgument, "bytes with another digest")

	// A declared size reserves no memory, and an idle transfer releases its slot.
	for range maxStagedUploads {
		var started leapmuxv1.ArtifactGroupUploadProgress
		callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, startGroupUpload(contracts.MaxArtifactGroupBatchBytes, make([]byte, 32)), &started)
		f.svc.groupUploads.mu.Lock()
		assert.LessOrEqual(t, cap(f.svc.groupUploads.uploads[started.GetTransferId()].data), stagedUploadInitialBytes)
		f.svc.groupUploads.mu.Unlock()
	}
	f.refuse(t, f.tabA, groupStageProcedure, startGroupUpload(1, make([]byte, 32)), codes.ResourceExhausted, "one transfer too many")
	clock.Advance(stagedUploadIdleTimeout).MustWait(t.Context())
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, startGroupUpload(1, make([]byte, 32)), &leapmuxv1.ArtifactGroupUploadProgress{})
}

func TestArtifactGroupRequestsWithoutAUsableInput(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	f.refuse(t, f.tabA, groupStageProcedure, &leapmuxv1.StageArtifactGroupUploadRequest{}, codes.InvalidArgument, "an upload without an action")
	f.refuse(t, f.tabA, groupPublishProcedure, &leapmuxv1.PublishArtifactGroupRequest{}, codes.InvalidArgument, "a publication without a batch")

	// The digest is right, but the bytes hold no batch.
	garbage := []byte{0xff, 0xff, 0xff}
	digest := sha256.Sum256(garbage)
	var started leapmuxv1.ArtifactGroupUploadProgress
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, startGroupUpload(uint64(len(garbage)), digest[:]), &started)
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, appendGroupUpload(started.GetTransferId(), 0, garbage), &leapmuxv1.ArtifactGroupUploadProgress{})
	f.refuse(t, f.tabA, groupPublishProcedure, stagedGroupRequest(started.GetTransferId()), codes.InvalidArgument, "bytes that are no batch")
	f.refuse(t, f.tabA, groupPublishProcedure, stagedGroupRequest(started.GetTransferId()), codes.PermissionDenied, "the refused transfer released its slot")

	// Nobody can change or cancel a transfer while a commit owns its bytes.
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, startGroupUpload(uint64(len(garbage)), digest[:]), &started)
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, appendGroupUpload(started.GetTransferId(), 0, garbage), &leapmuxv1.ArtifactGroupUploadProgress{})
	_, _, finish, err := f.svc.groupUploads.take(f.tabA, f.svc.artifactLaunch(f.tabA), started.GetTransferId())
	require.NoError(t, err)
	f.refuse(t, f.tabA, groupStageProcedure, cancelGroupUpload(started.GetTransferId()), codes.InvalidArgument, "a cancellation during the commit")
	f.refuse(t, f.tabA, groupPublishProcedure, stagedGroupRequest(started.GetTransferId()), codes.InvalidArgument, "a second commit")
	finish()
	f.refuse(t, f.tabA, groupStageProcedure, cancelGroupUpload(started.GetTransferId()), codes.PermissionDenied, "a finished transfer")
}

func cancelGroupUpload(id string) *leapmuxv1.StageArtifactGroupUploadRequest {
	return &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_CancelTransferId{CancelTransferId: id}}
}

func TestReviseArtifactGroupMatchesPathsInPlace(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	original := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Report", Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("summary.md", "# v1"), groupItem("same.md", "# Same"),
			{RelativePath: "docs/renamed.md", Source: []byte("# Title"), Title: "Old title", Summary: "Kept summary"},
			groupItem("left.md", "# Left alone"),
		},
	})
	groupID := original.GetGroup().GetGroupId()
	ids := map[string]string{}
	tree := f.tree(t, f.direct, libraryGroup(groupID))
	for _, path := range []string{"summary.md", "same.md", "docs/renamed.md", "left.md"} {
		ids[path] = findNode(t, tree.GetNodes(), path).GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId()
	}
	// Hide an unchanged child, its sibling group, and the root.
	f.exec(t, "UPDATE artifact_families SET hidden_from_library_at = ? WHERE id = ?", sqltime.NewSQLiteTime(time.Now()), ids["same.md"])
	f.exec(t, "UPDATE artifact_groups SET hidden_from_library_at = ? WHERE relative_path IN ('docs', '')", sqltime.NewSQLiteTime(time.Now()))

	revised := f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("summary.md", "# v2"), groupItem("same.md", "# Same"),
			{RelativePath: "docs/renamed.md", Source: []byte("# Title"), Title: "New title"},
			groupItem("docs/deep/new.md", "# New"),
		},
	})
	assert.EqualValues(t, 2, revised.GetRevisedCount())
	assert.EqualValues(t, 1, revised.GetUnchangedCount())
	assert.EqualValues(t, 1, revised.GetCreatedCount())
	assert.Equal(t, "Report", revised.GetGroup().GetTitle(), "an omitted title keeps the title of the group")

	after := f.tree(t, f.direct, libraryGroup(groupID))
	assert.Equal(t, []string{"summary.md", "same.md", "left.md", "docs/", "docs/renamed.md", "docs/deep/", "docs/deep/new.md"}, nodePaths(after.GetNodes()),
		"the revision shows each hidden entry that it lists")
	summary := findNode(t, after.GetNodes(), "summary.md").GetArtifact().GetLatest().GetRevision()
	assert.Equal(t, ids["summary.md"], summary.GetRef().GetArtifactId())
	assert.EqualValues(t, 2, summary.GetOrdinal())
	assert.Equal(t, f.dirB, summary.GetWorkingDir())
	assert.Equal(t, "tab-b", summary.GetAuthorTerminalId())
	assert.EqualValues(t, 1, findNode(t, after.GetNodes(), "same.md").GetArtifact().GetLatest().GetRevision().GetOrdinal())
	renamed := findNode(t, after.GetNodes(), "docs/renamed.md").GetArtifact().GetLatest().GetRevision()
	assert.EqualValues(t, 2, renamed.GetOrdinal())
	assert.Equal(t, "New title", renamed.GetTitle())
	assert.Equal(t, "Kept summary", renamed.GetSummary(), "an omitted summary keeps the current one")

	f.refuseBatch(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "summary.md", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Source: []byte("x")},
	}}, codes.InvalidArgument, "another kind at the path of an artifact")
	metadata := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: groupID, Title: "Final report", Summary: "Reviewed",
		Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "docs", Title: "Documents"}},
	})
	assert.Equal(t, "Final report", metadata.GetGroup().GetTitle())
	assert.Equal(t, "Documents", findNode(t, f.tree(t, f.direct, libraryGroup(groupID)).GetNodes(), "docs").GetGroup().GetTitle())
}

func TestReviseArtifactGroupPrunesOnlyBelowItsTarget(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{
		Title: "Site", Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("summary.md", "# Summary"), groupItem("app/keep.md", "# Keep"), groupItem("app/drop.md", "# Drop"),
			groupItem("app/a/b/deep.md", "# Deep"), groupItem("app/pinned/leaf.md", "# Leaf"), groupItem("app-v2/other.md", "# Other"),
		},
	})
	messageID := published.GetGroup().GetOrigin().GetMessageId()
	tree := f.tree(t, f.direct, libraryGroup(published.GetGroup().GetGroupId()))
	app := findNode(t, tree.GetNodes(), "app").GetGroup()
	pinned := findNode(t, tree.GetNodes(), "app/pinned").GetGroup()
	drop := findNode(t, tree.GetNodes(), "app/drop.md").GetArtifact().GetLatest()
	f.pinGroup(t, "group-viewer", pinned.GetGroupId())
	viewer := pinArtifactForTest(t, f.svc, f.dispatcher, f.direct, "leaf-viewer", &leapmuxv1.ArtifactAddress{
		Ref: drop.GetRevision().GetRef(), Source: artifactLibrarySource(),
	})
	f.exec(t, "UPDATE artifact_groups SET updated_at = '2026-01-01T00:00:00.000Z'")

	kept := f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: app.GetGroupId(), Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("keep.md", "# Keep")}})
	assert.EqualValues(t, 1, kept.GetUnchangedCount())
	assert.Contains(t, nodePaths(f.tree(t, f.direct, libraryGroup(published.GetGroup().GetGroupId())).GetNodes()), "app/drop.md", "a revision without prune keeps every entry")

	f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: app.GetGroupId(), PruneMissing: true, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("keep.md", "# Keep")}})
	after := f.tree(t, f.direct, libraryGroup(published.GetGroup().GetGroupId()))
	assert.Equal(t, []string{"summary.md", "app/", "app/keep.md", "app-v2/", "app-v2/other.md"}, nodePaths(after.GetNodes()))
	assert.NotEqual(t, "2026-01-01T00:00:00Z", after.GetGroup().GetUpdatedAt(), "a removal below a subgroup changes the root")

	// The removed artifact stays readable through its open tab and the chat card.
	assert.Equal(t, []byte("# Drop"), f.read(t, f.direct, viewer).GetChunk())
	card := f.card(t, messageID)
	assert.Equal(t, "summary.md", card.PreviewItems[0].RelativePath)
	family := f.familyRow(t, drop.GetRevision().GetRef().GetArtifactId())
	assert.False(t, family.ParentGroupID.Valid)
	assert.True(t, family.HiddenFromLibraryAt.Valid)
	assert.Zero(t, family.RetainedInLibrary)
	// The pinned subgroup became a hidden root, and the unpinned empty ones are gone.
	detached := f.groupRow(t, pinned.GetGroupId())
	assert.False(t, detached.ParentGroupID.Valid)
	assert.True(t, detached.HiddenFromLibraryAt.Valid)
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_groups": 4})
	assert.Equal(t, pinned.GetGroupId(), f.tree(t, f.direct, &leapmuxv1.ArtifactGroupAddress{
		Ref:    &leapmuxv1.ArtifactGroupRef{GroupId: pinned.GetGroupId()},
		Source: &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_TabId{TabId: "group-viewer"}},
	}).GetGroup().GetGroupId())

	// A file can replace a directory in one revision.
	f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: published.GetGroup().GetGroupId(), PruneMissing: true,
		Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("summary.md", "# Summary"), {RelativePath: "app", FileName: "app.md", Source: []byte("# App")}},
	})
	assert.Equal(t, []string{"summary.md", "app"}, nodePaths(f.tree(t, f.direct, libraryGroup(published.GetGroup().GetGroupId())).GetNodes()))
}

func TestReviseArtifactGroupKeepsAListedEmptySubgroup(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Site", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")},
		Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "keep"}, {RelativePath: "drop"}},
	}).GetGroup().GetGroupId()
	kept := findNode(t, f.tree(t, f.direct, libraryGroup(group)).GetNodes(), "keep").GetGroup().GetGroupId()
	f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: group, PruneMissing: true, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")},
		Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "keep"}},
	})
	after := f.tree(t, f.direct, libraryGroup(group)).GetNodes()
	assert.ElementsMatch(t, []string{"a.md", "keep/"}, nodePaths(after))
	// A new subgroup at the same path would break each link and each tab of the old one.
	assert.Equal(t, kept, findNode(t, after, "keep").GetGroup().GetGroupId())
}

func TestReviseArtifactGroupKeepsTheKindThatTheNameDoesNotTell(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Site", Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "timings", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Source: []byte("n\n1")},
	}})
	revised := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: published.GetGroup().GetGroupId(), Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("timings", "n\n2")},
	})
	require.EqualValues(t, 1, revised.GetRevisedCount())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, revised.GetItems()[0].GetView().GetRevision().GetKind())
	assert.EqualValues(t, 2, revised.GetItems()[0].GetView().GetRevision().GetOrdinal())
	f.refuseBatch(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: published.GetGroup().GetGroupId(), Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "timings", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Source: []byte("# No table")},
	}}, codes.InvalidArgument, "a stated kind that differs")
}

func TestPrunedCardPreviewStaysReadable(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Shots", Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupImage(t, "a.png"), groupImage(t, "deep/b.png"),
	}})
	messageID := published.GetGroup().GetOrigin().GetMessageId()
	card := f.card(t, messageID)
	f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: published.GetGroup().GetGroupId(), PruneMissing: true, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("only.md", "# Only")},
	})
	require.Len(t, card.MediaPreviews, 2)
	for _, entry := range card.MediaPreviews {
		ref := &leapmuxv1.ArtifactRef{ArtifactId: entry.ArtifactID, RevisionId: entry.RevisionID}
		assert.NotEmpty(t, f.read(t, f.direct, &leapmuxv1.ArtifactAddress{Ref: ref, Source: artifactMessageSource(messageID)}).GetChunk(), entry.RelativePath)
		f.refuse(t, f.direct, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, readRequest(&leapmuxv1.ArtifactAddress{
			Ref: ref, Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupMessageId{GroupMessageId: messageID}},
		}), codes.PermissionDenied, "the group no longer contains the artifact")
	}
}

func TestReviseArtifactGroupRespectsArchivedContributors(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Shared", Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "empty"}},
		Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("private.md", "# Private"), groupItem("shared.md", "# v1"), groupItem("old/own.md", "# Own")},
	})
	groupID := published.GetGroup().GetGroupId()
	f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("shared.md", "# v2"), groupItem("mine.md", "# Mine")}})
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-a'")

	// Tab B still sees the group through its own contributions, and nothing else.
	visible := f.tree(t, f.tabB, libraryGroup(groupID))
	assert.Equal(t, []string{"shared.md", "mine.md"}, nodePaths(visible.GetNodes()))
	assert.EqualValues(t, 2, visible.GetGroup().GetItemCount())
	assert.Zero(t, visible.GetGroup().GetSubgroupCount())
	assert.Empty(t, visible.GetGroup().GetAuthorTerminalId(), "the archived creator stays private")
	assert.Empty(t, visible.GetGroup().GetWorkingDir())
	assert.Len(t, nodePaths(f.tree(t, f.direct, libraryGroup(groupID)).GetNodes()), 6)

	for name, item := range map[string]*leapmuxv1.ArtifactGroupItemInput{
		"another kind at an archived path":       {RelativePath: "private.md", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Source: []byte("x")},
		"the same content as an archived head":   groupItem("private.md", "# Private"),
		"a new entry below an archived subgroup": groupItem("old/new.md", "# New"),
	} {
		f.refuseBatch(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{item}}, codes.PermissionDenied, name)
	}

	pruned := f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, PruneMissing: true, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("shared.md", "# v2")}})
	assert.EqualValues(t, 1, pruned.GetGroup().GetItemCount(), "the response leaves out archived entries")
	assert.Len(t, pruned.GetItems(), 1)
	assert.Equal(t, []string{"private.md", "shared.md", "empty/", "old/", "old/own.md"}, nodePaths(f.tree(t, f.direct, libraryGroup(groupID)).GetNodes()),
		"prune leaves the entries that only an archived tab wrote")

	// Archive tab B instead. Its version 2 is now the archived head of an artifact
	// that tab A can still see through version 1.
	f.exec(t, "UPDATE terminals SET workspace_archived = CASE id WHEN 'tab-b' THEN 1 ELSE 0 END WHERE id IN ('tab-a', 'tab-b')")
	projected := findNode(t, f.tree(t, f.tabA, libraryGroup(groupID)).GetNodes(), "shared.md").GetArtifact()
	assert.EqualValues(t, 1, projected.GetLatest().GetRevision().GetOrdinal())
	f.refuseBatch(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, PruneMissing: true, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("private.md", "# Private")}},
		codes.PermissionDenied, "a prune of an artifact with an archived head")
	assert.Contains(t, nodePaths(f.tree(t, f.direct, libraryGroup(groupID)).GetNodes()), "shared.md", "a refused prune changes nothing")
}

func TestReviseArtifactGroupKeepsRetentionOfAgentGroups(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Agent", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# v1")}})
	groupID := published.GetGroup().GetGroupId()
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, &leapmuxv1.HideArtifactGroupRequest{GroupId: groupID}, &leapmuxv1.HideArtifactGroupResponse{})
	require.True(t, f.groupRow(t, groupID).HiddenFromLibraryAt.Valid)
	f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# v2")}})
	row := f.groupRow(t, groupID)
	assert.False(t, row.HiddenFromLibraryAt.Valid)
	assert.Zero(t, row.RetainedInLibrary, "a chat card keeps the group, so the library need not")
	f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# v3")}})
	assert.EqualValues(t, 1, f.groupRow(t, groupID).RetainedInLibrary)
}

func TestPublishArtifactGroupCreateEmptyAndAdoptExisting(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	root := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Results", AllowEmpty: true}).GetGroup()
	nested := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Phase 1: Build / Test", ParentGroupId: root.GetGroupId(), AllowEmpty: true}).GetGroup()
	assert.Equal(t, "Phase 1: Build - Test", nested.GetRelativePath())
	assert.EqualValues(t, 1, nested.GetDepth())
	named := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Phase 2", ParentGroupId: nested.GetGroupId(), SubgroupPath: "p2", AllowEmpty: true}).GetGroup()
	assert.Equal(t, "Phase 1: Build - Test/p2", named.GetRelativePath())
	f.refuseBatch(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Again", ParentGroupId: nested.GetGroupId(), SubgroupPath: "p2", AllowEmpty: true}, codes.InvalidArgument, "a taken path")

	standalone := func(caller channel.Caller, requestID string) *leapmuxv1.ArtifactRevisionView {
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
			RequestId: requestID, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: requestID, Source: []byte("# " + requestID),
		}, &view)
		return &view
	}
	adopt := func(id string) *leapmuxv1.ArtifactGroupItemInput {
		return &leapmuxv1.ArtifactGroupItemInput{RelativePath: "adopted-" + id[:6] + ".md", ExistingArtifactId: id}
	}
	first := standalone(f.tabA, "first")
	firstID := first.GetRevision().GetRef().GetArtifactId()
	callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "first-v2", Base: testArtifactAddress(first), Title: "first", Source: []byte("# first v2"),
	}, &leapmuxv1.ArtifactRevisionView{})
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure, &leapmuxv1.HideArtifactRequest{ArtifactId: firstID}, &leapmuxv1.HideArtifactResponse{})

	agentGroup := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Agent", AllowEmpty: true}).GetGroup()
	require.Zero(t, f.groupRow(t, agentGroup.GetGroupId()).RetainedInLibrary)
	adopted := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: agentGroup.GetGroupId(), Items: []*leapmuxv1.ArtifactGroupItemInput{adopt(firstID)}})
	assert.EqualValues(t, 1, adopted.GetCreatedCount())
	assert.EqualValues(t, 2, adopted.GetItems()[0].GetView().GetRevision().GetOrdinal(), "adoption keeps every version")
	family := f.familyRow(t, firstID)
	assert.False(t, family.HiddenFromLibraryAt.Valid)
	assert.Zero(t, family.RetainedInLibrary)
	assert.EqualValues(t, 1, f.groupRow(t, agentGroup.GetGroupId()).RetainedInLibrary, "the group takes over the retention of the artifact")

	second := standalone(f.tabB, "second").GetRevision().GetRef().GetArtifactId()
	contested := standalone(f.tabA, "contested")
	callArtifactRPC(t, f.dispatcher, f.tabB, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "contested-v2", Base: testArtifactAddress(contested), Title: "contested", Source: []byte("# contested v2"),
	}, &leapmuxv1.ArtifactRevisionView{})
	foreign := standalone(f.direct, "foreign").GetRevision().GetRef().GetArtifactId()
	f.exec(t, "UPDATE artifact_families SET owner_user_id = 'other-owner' WHERE id = ?", foreign)
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-b'")
	withSource := adopt(second)
	withSource.Source = []byte("x")
	withTitle := adopt(second)
	withTitle.Title = "Another title"
	otherKind := adopt(contested.GetRevision().GetRef().GetArtifactId())
	otherKind.Kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML
	twice := adopt(second)
	twice.RelativePath = "twice.md"
	for name, tc := range map[string]struct {
		caller channel.Caller
		items  []*leapmuxv1.ArtifactGroupItemInput
		code   codes.Code
	}{
		"an artifact of another group":           {f.direct, []*leapmuxv1.ArtifactGroupItemInput{adopt(firstID)}, codes.InvalidArgument},
		"an artifact of another owner":           {f.direct, []*leapmuxv1.ArtifactGroupItemInput{adopt(foreign)}, codes.NotFound},
		"an artifact of an archived tab":         {f.tabA, []*leapmuxv1.ArtifactGroupItemInput{adopt(second)}, codes.PermissionDenied},
		"an artifact with an archived head":      {f.tabA, []*leapmuxv1.ArtifactGroupItemInput{adopt(contested.GetRevision().GetRef().GetArtifactId())}, codes.PermissionDenied},
		"one artifact at two paths":              {f.direct, []*leapmuxv1.ArtifactGroupItemInput{adopt(second), twice}, codes.InvalidArgument},
		"an existing artifact with new content":  {f.direct, []*leapmuxv1.ArtifactGroupItemInput{withSource}, codes.InvalidArgument},
		"an existing artifact with a new title":  {f.direct, []*leapmuxv1.ArtifactGroupItemInput{withTitle}, codes.InvalidArgument},
		"an existing artifact with another kind": {f.direct, []*leapmuxv1.ArtifactGroupItemInput{otherKind}, codes.InvalidArgument},
	} {
		f.refuseBatch(t, tc.caller, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: root.GetGroupId(), Items: tc.items}, tc.code, name)
	}
}

func TestArtifactGroupValidationBoundaries(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	target := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Target", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("desktop/a.md", "# A"), groupItem("file.md", "# F")}}).GetGroup().GetGroupId()
	one := []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")}
	many := func(count int) []*leapmuxv1.ArtifactGroupItemInput {
		items := make([]*leapmuxv1.ArtifactGroupItemInput, count)
		for i := range items {
			items[i] = groupItem(fmt.Sprintf("n%d.md", i), "# N")
		}
		return items
	}
	groups := func(count int) []*leapmuxv1.ArtifactGroupSubgroupInput {
		inputs := make([]*leapmuxv1.ArtifactGroupSubgroupInput, count)
		for i := range inputs {
			inputs[i] = &leapmuxv1.ArtifactGroupSubgroupInput{RelativePath: fmt.Sprintf("g%d", i)}
		}
		return inputs
	}
	deep := func(levels int) string { return strings.Repeat("d/", levels) + "leaf.md" }
	before := artifactTableCounts(t, f.svc)
	invalid := map[string]*leapmuxv1.ArtifactGroupBatch{
		"no title":                           {Items: one},
		"a title past the limit":             {Title: strings.Repeat("t", contracts.MaxArtifactTitleChars+1), Items: one},
		"an empty batch":                     {Title: "Empty"},
		"an empty revision":                  {TargetGroupId: target, AllowEmpty: true},
		"a parent and a target":              {Title: "Both", ParentGroupId: target, TargetGroupId: target, Items: one},
		"a subgroup path without a parent":   {Title: "Orphan", SubgroupPath: "p", Items: one},
		"a nested subgroup path":             {Title: "Nested", ParentGroupId: target, SubgroupPath: "a/b", Items: one},
		"a prune without a target":           {Title: "Prune", PruneMissing: true, Items: one},
		"too many levels":                    {Title: "Deep", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem(deep(contracts.MaxArtifactGroupDepth+1), "# D")}},
		"too many artifacts":                 {Title: "Many", Items: many(contracts.MaxArtifactGroupItems + 1)},
		"too many artifacts with the others": {TargetGroupId: target, Items: many(contracts.MaxArtifactGroupItems - 1)},
		"too many subgroups":                 {Title: "Groups", Subgroups: groups(contracts.MaxArtifactGroupSubgroups + 1)},
		"too many subgroups with the others": {TargetGroupId: target, Subgroups: groups(contracts.MaxArtifactGroupSubgroups)},
		"a repeated path":                    {Title: "Twice", Items: append(slices.Clone(one), one...)},
		"a repeated subgroup":                {Title: "Twice", Subgroups: append(groups(1), groups(1)...)},
		"a file that is also a directory":    {Title: "Both", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("desktop", "x"), groupItem("desktop/a.md", "# A")}},
		"a file at the path of a subgroup":   {TargetGroupId: target, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("desktop", "x")}},
		"a subgroup at the path of a file":   {TargetGroupId: target, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("file.md/a.md", "# A")}},
		"an artifact without content":        {Title: "Void", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "")}},
		"content of another kind": {Title: "Kind", Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "a.png", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, Source: []byte("text")},
		}},
	}
	for _, path := range []string{"../secret", "/abs", "a//b", "a/", ".", `a\b`, "C:/x"} {
		invalid["the path "+path] = &leapmuxv1.ArtifactGroupBatch{Title: "Path", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem(path, "x")}}
	}
	for name, batch := range invalid {
		f.refuseBatch(t, f.direct, batch, codes.InvalidArgument, name)
	}
	assert.Equal(t, before, artifactTableCounts(t, f.svc), "a refused batch writes nothing")
	message := f.refuseBatch(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Named", Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupItem("ok.md", "# Ok"), {RelativePath: "bad.csv", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Source: []byte("a,b\n\"")},
	}}, codes.InvalidArgument, "an invalid item")
	assert.Contains(t, message, "bad.csv", "the error specifies the item")

	// The limits themselves are valid.
	f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Deep", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem(deep(contracts.MaxArtifactGroupDepth), "# D")}})
	f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Full", Items: many(contracts.MaxArtifactGroupItems), Subgroups: groups(contracts.MaxArtifactGroupSubgroups)})
}

func artifactTableCounts(t *testing.T, svc *Service) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range []string{"artifact_groups", "artifact_families", "artifact_revisions", "artifact_snapshots", "artifact_group_publication_receipts"} {
		var count int
		require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&count))
		counts[table] = count
	}
	return counts
}

// Fill a group to just below its size limit without storing that many bytes.
func (f *groupFixture) fillGroup(t *testing.T, groupID string, bytes int64) {
	t.Helper()
	for i := int64(0); bytes > 0; i++ {
		size := min(bytes, contracts.MaxArtifactSourceBytes)
		bytes -= size
		id := fmt.Sprintf("filler-%d", i)
		f.exec(t, `INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
			VALUES (?1, 7, 1, 'application/octet-stream', X'01', CASE WHEN ?2 = 1 THEN 1 ELSE 2 END, ?2)`, id, size)
		owner := f.direct.UserID.String()
		root := f.groupRow(t, groupID)
		require.NoError(t, f.svc.Queries.CreateArtifactFamily(t.Context(), db.CreateArtifactFamilyParams{
			ID: id, OwnerUserID: owner, ParentGroupID: sql.NullString{String: groupID, Valid: true}, RootGroupID: root.RootGroupID,
			GroupRelativePath: joinArtifactGroupPath(root.RelativePath, id), CreatedAt: sqltime.NewSQLiteTime(time.Now()),
		}))
		_, err := f.svc.Queries.AppendArtifactRevision(t.Context(), db.AppendArtifactRevisionParams{
			ID: id, ArtifactID: id, SnapshotID: id, Title: id, CreatedAt: sqltime.NewSQLiteTime(time.Now()),
		})
		require.NoError(t, err)
	}
}

func TestArtifactGroupTotalSizeLimitsEveryWayToGrow(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Full", Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "sub/data.csv", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Source: []byte("n\n1")},
	}})
	groupID := published.GetGroup().GetGroupId()
	leaf := published.GetItems()[0].GetView()
	const headBytes = 3
	f.fillGroup(t, groupID, contracts.MaxArtifactGroupTotalBytes-headBytes)

	grow := &leapmuxv1.PublishArtifactRequest{RequestId: "grow", Base: testArtifactAddress(leaf), Title: "Data", Source: []byte("n\n12")}
	f.refuse(t, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, grow, codes.InvalidArgument, "a revision in place")
	attach := &leapmuxv1.PublishArtifactRequest{
		RequestId: "attach", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Title: "More", Source: []byte("n"), ParentGroupId: groupID, GroupRelativePath: "more.csv",
	}
	f.refuse(t, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, attach, codes.InvalidArgument, "a new artifact")
	f.refuseBatch(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("more.md", "m")}}, codes.InvalidArgument, "a batch")
	seedArtifactAgent(t, f.svc, "observer")
	candidate := observeCSV(t, f.svc, f.direct, "observer", "table", "n\n12")
	link := &leapmuxv1.LinkArtifactRevisionRequest{Base: testArtifactAddress(leaf), Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: "table"}
	f.refuse(t, f.direct, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, link, codes.InvalidArgument, "a linked version")

	same := proto.CloneOf(grow)
	same.RequestId, same.Source = "same-size", []byte("n\n2")
	var revised leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, same, &revised)
	assert.EqualValues(t, 2, revised.GetRevision().GetOrdinal(), "a full group still accepts a version of the same size")
}

func TestArtifactPublicationSuppressCardAndAttachToGroup(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	publish := func(caller channel.Caller, request *leapmuxv1.PublishArtifactRequest) *leapmuxv1.ArtifactRevisionView {
		t.Helper()
		f.requests++
		request.RequestId, request.Title = fmt.Sprintf("single-%d", f.requests), "Notes"
		request.Source = []byte("# " + request.RequestId)
		if request.Base == nil {
			request.Kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
		}
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &view)
		return &view
	}
	standalone := publish(f.agent, &leapmuxv1.PublishArtifactRequest{SuppressCard: true})
	assert.True(t, standalone.GetSource().GetLibrary())
	assert.EqualValues(t, 1, f.familyRow(t, standalone.GetRevision().GetRef().GetArtifactId()).RetainedInLibrary)
	assertArtifactTableCounts(t, f.svc, map[string]int{"messages": 0})

	group := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Group", Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "sub"}}}).GetGroup()
	subgroup := findNode(t, f.tree(t, f.direct, libraryGroup(group.GetGroupId())).GetNodes(), "sub").GetGroup().GetGroupId()
	reset := func() {
		f.exec(t, "UPDATE artifact_groups SET retained_in_library = 0, hidden_from_library_at = '2026-01-01T00:00:00.000Z' WHERE root_group_id = ?", group.GetGroupId())
	}
	verify := func(label string, view *leapmuxv1.ArtifactRevisionView, retained int64) {
		t.Helper()
		family := f.familyRow(t, view.GetRevision().GetRef().GetArtifactId())
		assert.Equal(t, group.GetGroupId(), family.RootGroupID, label)
		assert.Zero(t, family.RetainedInLibrary, label)
		assert.Equal(t, retained, f.groupRow(t, group.GetGroupId()).RetainedInLibrary, label)
		assert.False(t, f.groupRow(t, group.GetGroupId()).HiddenFromLibraryAt.Valid, label)
		assert.False(t, f.groupRow(t, subgroup).HiddenFromLibraryAt.Valid, label)
	}
	var leaf *leapmuxv1.ArtifactRevisionView
	for _, tc := range []struct {
		label    string
		caller   channel.Caller
		quiet    bool
		retained int64
	}{
		{"an agent with a card", f.agent, false, 0},
		{"an agent without a card", f.agent, true, 1},
		{"a terminal", f.tabA, false, 1},
		{"the owner", f.direct, false, 1},
	} {
		reset()
		leaf = publish(tc.caller, &leapmuxv1.PublishArtifactRequest{ParentGroupId: subgroup, GroupRelativePath: strings.ReplaceAll(tc.label, " ", "-"), SuppressCard: tc.quiet})
		verify(tc.label+" attaches", leaf, tc.retained)
		assert.Equal(t, "sub/"+strings.ReplaceAll(tc.label, " ", "-"), f.familyRow(t, leaf.GetRevision().GetRef().GetArtifactId()).GroupRelativePath)
		reset()
		revised := publish(tc.caller, &leapmuxv1.PublishArtifactRequest{Base: testArtifactAddress(leaf), SuppressCard: tc.quiet})
		assert.EqualValues(t, 2, revised.GetRevision().GetOrdinal())
		verify(tc.label+" revises in place", revised, tc.retained)
		leaf = revised
	}
	fork := publish(f.tabB, &leapmuxv1.PublishArtifactRequest{Base: testArtifactAddress(leaf), Fork: true, ParentGroupId: group.GetGroupId(), GroupRelativePath: "fork.md"})
	assert.EqualValues(t, 1, fork.GetRevision().GetOrdinal())
	assert.Equal(t, "fork.md", f.familyRow(t, fork.GetRevision().GetRef().GetArtifactId()).GroupRelativePath)

	refuse := func(label string, caller channel.Caller, groupID, path string, code codes.Code) {
		t.Helper()
		f.requests++
		f.refuse(t, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
			RequestId: fmt.Sprintf("refused-%d", f.requests), Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Notes",
			Source: []byte("# Notes"), ParentGroupId: groupID, GroupRelativePath: path,
		}, code, label)
	}
	refuse("a taken path", f.direct, group.GetGroupId(), "fork.md", codes.InvalidArgument)
	refuse("the path of a subgroup", f.direct, group.GetGroupId(), "sub", codes.InvalidArgument)
	refuse("an absent group", f.direct, "absent", "a.md", codes.NotFound)
	private := f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{Title: "Private", AllowEmpty: true}).GetGroup().GetGroupId()
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-b'")
	refuse("an archived group", f.tabA, private, "a.md", codes.PermissionDenied)
	f.exec(t, "UPDATE artifact_groups SET owner_user_id = 'other-owner' WHERE id = ?", private)
	refuse("a group of another owner", f.direct, private, "a.md", codes.NotFound)
	full := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Full", AllowEmpty: true}).GetGroup().GetGroupId()
	batch := &leapmuxv1.ArtifactGroupBatch{TargetGroupId: full}
	for i := range contracts.MaxArtifactGroupItems {
		batch.Items = append(batch.Items, groupItem(fmt.Sprintf("n%d.md", i), "# N"))
	}
	f.publish(t, f.direct, batch)
	refuse("a full group", f.direct, full, "one-more.md", codes.InvalidArgument)
}

// The reply of a publication lists what the same tab published one by one a short time ago, so that the
// CLI can suggest one group.
func TestPublicationListsTheUngroupedArtifactsOfTheTab(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	f := newGroupFixture(t, withClock(clock))
	publish := func(caller channel.Caller, request *leapmuxv1.PublishArtifactRequest) (string, []string) {
		t.Helper()
		f.requests++
		if request.RequestId == "" {
			request.RequestId = fmt.Sprintf("single-%d", f.requests)
		}
		request.Title, request.Source = "Notes", []byte("# "+request.RequestId)
		if request.Base == nil {
			request.Kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
		}
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &view)
		return view.GetRevision().GetRef().GetArtifactId(), view.GetUngroupedArtifactIds()
	}
	plain := func(caller channel.Caller) (string, []string) {
		t.Helper()
		return publish(caller, &leapmuxv1.PublishArtifactRequest{})
	}

	// The mock clock cannot pass the timer of another part of the service in one step.
	advance := func(rest time.Duration) {
		t.Helper()
		for rest > 0 {
			step := rest
			if next, exists := clock.Peek(); exists {
				step = min(step, next)
			}
			clock.Advance(step).MustWait(t.Context())
			rest -= step
		}
	}

	first, others := plain(f.tabA)
	assert.Empty(t, others, "the first artifact of a tab")
	advance(time.Minute)
	_, others = plain(f.tabB)
	assert.Empty(t, others, "another terminal")
	_, others = plain(f.agent)
	assert.Empty(t, others, "an agent after a terminal")
	_, others = plain(f.direct)
	assert.Empty(t, others, "the owner has no tab")
	second, others := plain(f.tabA)
	assert.Equal(t, []string{first}, others)
	advance(time.Minute)
	_, others = publish(f.agent, &leapmuxv1.PublishArtifactRequest{SuppressCard: true})
	assert.Len(t, others, 1, "an agent with its earlier artifact")

	var head leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "third", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Notes", Source: []byte("# third"),
	}, &head)
	third := head.GetRevision().GetRef().GetArtifactId()
	assert.Equal(t, []string{first, second}, head.GetUngroupedArtifactIds(), "the oldest comes first")
	_, others = publish(f.tabA, &leapmuxv1.PublishArtifactRequest{Base: testArtifactAddress(&head)})
	assert.Empty(t, others, "a new version in place")

	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Group", Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "first.md", ExistingArtifactId: first},
	}}).GetGroup().GetGroupId()
	_, others = publish(f.tabA, &leapmuxv1.PublishArtifactRequest{ParentGroupId: group, GroupRelativePath: "inside.md"})
	assert.Empty(t, others, "an artifact inside a group")
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure, &leapmuxv1.HideArtifactRequest{ArtifactId: second}, &leapmuxv1.HideArtifactResponse{})
	f.exec(t, "INSERT INTO artifact_discovery_identities (original_message_id, block_locator, revision_id) SELECT 'm', 'b', latest_revision_id FROM artifact_families WHERE id = ?", third)
	fourth, others := plain(f.tabA)
	assert.Empty(t, others, "a grouped, a hidden, and a discovered artifact do not count")

	advance(ungroupedArtifactWindow)
	fifth, others := plain(f.tabA)
	assert.Equal(t, []string{fourth}, others, "the start of the window counts")
	advance(ungroupedArtifactWindow + time.Millisecond)
	_, others = plain(f.tabA)
	assert.NotContains(t, others, fifth, "an artifact before the window")

	var published []string
	for range maxUngroupedArtifacts + 2 {
		advance(time.Millisecond)
		id, earlier := plain(f.tabB)
		published, others = append(published, id), earlier
	}
	before := published[:len(published)-1]
	assert.Equal(t, before[len(before)-maxUngroupedArtifacts:], others, "the limit keeps the newest artifacts, and the oldest of them comes first")
}

func TestArtifactInAGroupTakesItsNameFromTheFileOrTheTitle(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	group := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Group", AllowEmpty: true}).GetGroup().GetGroupId()
	request := func(id, fileName, title string) *leapmuxv1.PublishArtifactRequest {
		return &leapmuxv1.PublishArtifactRequest{
			RequestId: id, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, FileName: fileName, Title: title,
			Source: []byte("# Report"), ParentGroupId: group,
		}
	}
	for _, tc := range []struct{ id, fileName, title, want string }{
		{"file", "report.md", "Quarter", "report.md"},
		{"title", "", "Login / v2", "Login - v2"},
	} {
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request(tc.id, tc.fileName, tc.title), &view)
		assert.Equal(t, tc.want, f.familyRow(t, view.GetRevision().GetRef().GetArtifactId()).GroupRelativePath, tc.id)
	}
	f.refuse(t, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request("again", "report.md", "Other"), codes.InvalidArgument, "a second artifact with the same name")
}

// Each screenshot of a browser has the file name screenshot.png, so an existing artifact without a path takes
// a free one.
func TestExistingArtifactWithoutAPathTakesAFreeOne(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	standalone := func(fileName, title string) *leapmuxv1.ArtifactGroupItemInput {
		t.Helper()
		f.requests++
		request := &leapmuxv1.PublishArtifactRequest{
			RequestId: fmt.Sprintf("single-%d", f.requests), Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			FileName: fileName, Title: title, Source: []byte("# " + title),
		}
		if path.Ext(fileName) == ".png" {
			request.Kind, request.Source = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, testPNGBytes(t, 8, 8)
		}
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &view)
		return &leapmuxv1.ArtifactGroupItemInput{ExistingArtifactId: view.GetRevision().GetRef().GetArtifactId()}
	}
	screenshot := func() *leapmuxv1.ArtifactGroupItemInput { return standalone("screenshot.png", "Login") }
	paths := func(response *leapmuxv1.PublishArtifactGroupResponse) []string {
		found := []string{}
		for _, item := range response.GetItems() {
			found = append(found, item.GetRelativePath())
		}
		return found
	}

	created := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Login", Items: []*leapmuxv1.ArtifactGroupItemInput{
		screenshot(), screenshot(), standalone("", "Plan 1.5 / draft"), standalone("", "Plan 1.5 / draft"),
		standalone("Makefile", "Build"), standalone("Makefile", "Build"),
	}})
	assert.Equal(t, []string{
		"screenshot.png", "screenshot-2.png", "Plan 1.5 - draft", "Plan 1.5 - draft-2", "Makefile", "Makefile-2",
	}, paths(created), "a number stands before the extension of a file name, and at the end of a title")
	group := created.GetGroup().GetGroupId()

	revised := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: group, Items: []*leapmuxv1.ArtifactGroupItemInput{screenshot()}})
	assert.Equal(t, []string{"screenshot-3.png"}, paths(revised), "the names of the group are taken")

	// An item without a path comes first here, and still leaves the paths that the batch states to their items.
	named := screenshot()
	named.RelativePath = "screenshot-4.png"
	mixed := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: group, Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "screenshot-5.png"}},
		Items: []*leapmuxv1.ArtifactGroupItemInput{screenshot(), named, groupImage(t, "screenshot-6.png")},
	})
	assert.Equal(t, []string{"screenshot-7.png", "screenshot-4.png", "screenshot-6.png"}, paths(mixed))

	nested := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Nested", ParentGroupId: group, SubgroupPath: "nested", Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupImage(t, "screenshot.png"), screenshot(),
	}})
	assert.Equal(t, []string{"screenshot.png", "screenshot-2.png"}, paths(nested), "a name is free in another group")

	replaced := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: nested.GetGroup().GetGroupId(), PruneMissing: true, Items: []*leapmuxv1.ArtifactGroupItemInput{screenshot()},
	})
	assert.Equal(t, []string{"screenshot.png"}, paths(replaced), "a removed artifact leaves its name free")
	assert.EqualValues(t, 1, replaced.GetGroup().GetItemCount())

	taken := screenshot()
	taken.RelativePath = "screenshot.png"
	twice := screenshot()
	withTitle := screenshot()
	withTitle.Title = "Another title"
	absent := &leapmuxv1.ArtifactGroupItemInput{ExistingArtifactId: "absent"}
	for name, tc := range map[string]struct {
		items   []*leapmuxv1.ArtifactGroupItemInput
		code    codes.Code
		message string
	}{
		"a stated path that is taken":   {[]*leapmuxv1.ArtifactGroupItemInput{taken}, codes.InvalidArgument, `already has an entry at "screenshot.png"`},
		"one artifact twice":            {[]*leapmuxv1.ArtifactGroupItemInput{twice, twice}, codes.InvalidArgument, "the batch adds the existing artifact " + twice.GetExistingArtifactId() + " twice"},
		"a new title without a path":    {[]*leapmuxv1.ArtifactGroupItemInput{withTitle}, codes.InvalidArgument, "artifact " + withTitle.GetExistingArtifactId() + ": an existing artifact keeps its own title"},
		"an absent artifact":            {[]*leapmuxv1.ArtifactGroupItemInput{absent}, codes.NotFound, "artifact"},
		"a new artifact without a path": {[]*leapmuxv1.ArtifactGroupItemInput{groupItem("", "# A")}, codes.InvalidArgument, "a group path must not be empty"},
	} {
		message := f.refuseBatch(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: group, Items: tc.items}, tc.code, name)
		assert.Contains(t, message, tc.message, name)
	}
}

func TestLinkArtifactAcceptsEverySourceOfTheBase(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	seedArtifactAgent(t, f.svc, "observer")
	for _, name := range []string{"library", "tab", "group tab", "group message"} {
		published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: name, Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "data.csv", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Source: []byte("n\n1")},
		}})
		group, leaf := published.GetGroup(), published.GetItems()[0].GetView().GetRevision().GetRef()
		id := strings.ReplaceAll(name, " ", "-")
		var source *leapmuxv1.ArtifactSource
		archive := ""
		switch name {
		case "library":
			source = artifactLibrarySource()
		case "tab":
			source = pinArtifactForTest(t, f.svc, f.dispatcher, f.direct, id, &leapmuxv1.ArtifactAddress{Ref: leaf, Source: artifactLibrarySource()}).GetSource()
			archive = "UPDATE worker_tab_payloads SET workspace_archived = ? WHERE tab_id = 'tab'"
		case "group tab":
			f.pinGroup(t, id, group.GetGroupId())
			source = &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupTabId{GroupTabId: id}}
			archive = "UPDATE worker_tab_payloads SET workspace_archived = ? WHERE tab_id = 'group-tab'"
		case "group message":
			source = &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupMessageId{GroupMessageId: group.GetOrigin().GetMessageId()}}
			archive = "UPDATE agents SET workspace_archived = ? WHERE id = (SELECT agent_id FROM messages WHERE id = '" + group.GetOrigin().GetMessageId() + "')"
		}
		candidate := observeCSV(t, f.svc, f.direct, "observer", "table-"+id, "n\n12")
		link := &leapmuxv1.LinkArtifactRevisionRequest{
			Base:      &leapmuxv1.ArtifactAddress{Ref: leaf, Source: source},
			Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: "table-" + id,
		}
		if archive != "" {
			f.exec(t, archive, 1)
			f.refuse(t, f.direct, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, link, codes.PermissionDenied, name+" of an archived workspace")
			f.exec(t, archive, 0)
		}
		var linked leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, link, &linked)
		assert.Equal(t, leaf.GetArtifactId(), linked.GetRevision().GetRef().GetArtifactId(), name)
		assert.EqualValues(t, 2, linked.GetRevision().GetOrdinal(), name)
	}
}

func TestLinkedVersionUnhidesItsGroup(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Timings", Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "sub/data.csv", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Source: []byte("n\n1")},
	}})
	group := published.GetGroup()
	f.pinGroup(t, "viewer", group.GetGroupId())
	seedArtifactAgent(t, f.svc, "observer")
	candidate := observeCSV(t, f.svc, f.direct, "observer", "table", "n\n12")
	f.exec(t, "UPDATE artifact_groups SET hidden_from_library_at = '2026-01-01T00:00:00.000Z'")
	changes := f.watchArtifactChanges(t)
	leaf := published.GetItems()[0].GetView().GetRevision().GetRef()
	var linked leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, &leapmuxv1.LinkArtifactRevisionRequest{
		Base:      &leapmuxv1.ArtifactAddress{Ref: leaf, Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupTabId{GroupTabId: "viewer"}}},
		Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: "table",
	}, &linked)
	assert.EqualValues(t, 2, linked.GetRevision().GetOrdinal())
	var hidden int
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM artifact_groups WHERE hidden_from_library_at IS NOT NULL").Scan(&hidden))
	assert.Zero(t, hidden)
	change := testutil.Receive(t, changes, "the change of the link")
	assert.Equal(t, group.GetGroupId(), change.GetGroupId())
	assert.Equal(t, []string{leaf.GetArtifactId()}, change.GetArtifactIds())
}

func TestArtifactGroupSubtreeAuthorizationIsolation(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	root := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Site", Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupItem("summary.md", "# Summary"), groupItem("app-v2/step-1.md", "# Other"),
	}}).GetGroup()
	// The agent publishes the subgroup, so a chat card pins the subgroup alone.
	app := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "app", ParentGroupId: root.GetGroupId(), Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupItem("step-1.md", "# One"), groupItem("nested/step-2.md", "# Two"),
	}}).GetGroup()
	messageID := app.GetOrigin().GetMessageId()
	f.pinGroup(t, "app-viewer", app.GetGroupId())
	tree := f.tree(t, f.direct, libraryGroup(root.GetGroupId())).GetNodes()
	groupOf := func(path string) *leapmuxv1.ArtifactGroupRef {
		return &leapmuxv1.ArtifactGroupRef{GroupId: findNode(t, tree, path).GetGroup().GetGroupId()}
	}
	artifactOf := func(path string) *leapmuxv1.ArtifactRef {
		return findNode(t, tree, path).GetArtifact().GetLatest().GetRevision().GetRef()
	}
	for name, source := range map[string]struct {
		group    *leapmuxv1.ArtifactGroupSource
		artifact *leapmuxv1.ArtifactSource
	}{
		"tab": {
			&leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_TabId{TabId: "app-viewer"}},
			&leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupTabId{GroupTabId: "app-viewer"}},
		},
		"message": {
			&leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: messageID}},
			&leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupMessageId{GroupMessageId: messageID}},
		},
	} {
		for _, path := range []string{"app", "app/nested"} {
			address := &leapmuxv1.ArtifactGroupAddress{Ref: groupOf(path), Source: source.group}
			response := f.tree(t, f.direct, address)
			assert.Equal(t, path, response.GetGroup().GetRelativePath(), name)
			callArtifactRPC(t, f.dispatcher, f.direct, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{Address: address}, &leapmuxv1.GetArtifactGroupArchiveResponse{})
		}
		leaf := findNode(t, f.tree(t, f.direct, &leapmuxv1.ArtifactGroupAddress{Ref: groupOf("app"), Source: source.group}).GetNodes(), "app/step-1.md")
		assert.True(t, proto.Equal(source.artifact, leaf.GetArtifact().GetLatest().GetSource()), "a leaf opens through the reference of its group")
		for _, path := range []string{"app/step-1.md", "app/nested/step-2.md"} {
			assert.NotEmpty(t, f.read(t, f.direct, &leapmuxv1.ArtifactAddress{Ref: artifactOf(path), Source: source.artifact}).GetChunk(), name)
		}
		for _, ref := range []*leapmuxv1.ArtifactGroupRef{{GroupId: root.GetGroupId()}, groupOf("app-v2")} {
			address := &leapmuxv1.ArtifactGroupAddress{Ref: ref, Source: source.group}
			f.refuse(t, f.direct, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: address}, codes.PermissionDenied, name+": a tree outside the pin")
			f.refuse(t, f.direct, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{Address: address}, codes.PermissionDenied, name+": an archive outside the pin")
		}
		for _, path := range []string{"summary.md", "app-v2/step-1.md"} {
			f.refuse(t, f.direct, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
				readRequest(&leapmuxv1.ArtifactAddress{Ref: artifactOf(path), Source: source.artifact}), codes.PermissionDenied, name+": "+path)
		}
	}
	absentTab := &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_TabId{TabId: "closed"}}
	f.refuse(t, f.direct, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: &leapmuxv1.ArtifactGroupAddress{Ref: groupOf("app"), Source: absentTab}}, codes.NotFound, "a closed tab")
	absentMessage := &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: "deleted"}}
	f.refuse(t, f.direct, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: &leapmuxv1.ArtifactGroupAddress{Ref: groupOf("app"), Source: absentMessage}}, codes.NotFound, "a deleted message")
	f.refuse(t, f.direct, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: libraryGroup("absent")}, codes.NotFound, "an absent group")
	f.refuse(t, f.direct, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: &leapmuxv1.ArtifactGroupAddress{Ref: groupOf("app")}}, codes.PermissionDenied, "no source")
}

func TestArtifactGroupArchiveBoundariesOfEachRPC(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Group", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")}}).GetGroup()
	groupID := group.GetGroupId()
	requests := func() map[string]proto.Message {
		f.requests++
		return map[string]proto.Message{
			groupPublishProcedure: groupBatchRequest(&leapmuxv1.ArtifactGroupBatch{
				RequestId: fmt.Sprintf("request-%d", f.requests), TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("b.md", "# B")},
			}),
			groupTreeProcedure:    &leapmuxv1.GetArtifactGroupTreeRequest{Address: libraryGroup(groupID)},
			groupArchiveProcedure: &leapmuxv1.GetArtifactGroupArchiveRequest{Address: libraryGroup(groupID)},
			leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure: &leapmuxv1.UpdateArtifactGroupRequest{GroupId: groupID, Title: new("Renamed")},
			leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure:   &leapmuxv1.HideArtifactGroupRequest{GroupId: groupID},
			leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure: &leapmuxv1.UnhideArtifactGroupRequest{GroupId: groupID},
		}
	}
	foreign := f.direct
	foreign.UserID = userid.MustNew("other-owner")
	for procedure, request := range requests() {
		f.refuse(t, foreign, procedure, request, codes.PermissionDenied, "another user: "+procedure)
	}
	f.refuse(t, foreign, groupStageProcedure, startGroupUpload(1, make([]byte, 32)), codes.PermissionDenied, "another user stages")
	var preArchiveUpload leapmuxv1.ArtifactGroupUploadProgress
	callArtifactRPC(t, f.dispatcher, f.tabA, groupStageProcedure, startGroupUpload(4, make([]byte, 32)), &preArchiveUpload)
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-a'")
	for procedure, request := range requests() {
		f.refuse(t, f.tabB, procedure, request, codes.PermissionDenied, "an archived group: "+procedure)
		f.refuse(t, f.tabA, procedure, request, codes.PermissionDenied, "an archived caller: "+procedure)
	}
	f.refuse(t, f.tabA, groupStageProcedure, startGroupUpload(1, make([]byte, 32)), codes.PermissionDenied, "an archived caller starts a staged upload")
	f.refuse(t, f.tabA, groupStageProcedure, &leapmuxv1.StageArtifactGroupUploadRequest{
		Action: &leapmuxv1.StageArtifactGroupUploadRequest_Append{
			Append: &leapmuxv1.AppendArtifactGroupUpload{TransferId: preArchiveUpload.GetTransferId(), Data: []byte("abcd")},
		},
	}, codes.PermissionDenied, "an archived caller appends to a staged upload")
	f.refuse(t, f.tabA, groupStageProcedure, &leapmuxv1.StageArtifactGroupUploadRequest{
		Action: &leapmuxv1.StageArtifactGroupUploadRequest_CancelTransferId{CancelTransferId: preArchiveUpload.GetTransferId()},
	}, codes.PermissionDenied, "an archived caller cancels a staged upload")
	for procedure, request := range requests() {
		assert.Empty(t, callArtifactRPC(t, f.dispatcher, f.direct, procedure, request, nil).rejections(), "the owner: %s", procedure)
	}
	var ownerUpload leapmuxv1.ArtifactGroupUploadProgress
	callArtifactRPC(t, f.dispatcher, f.direct, groupStageProcedure, startGroupUpload(1, make([]byte, 32)), &ownerUpload)
	callArtifactRPC(t, f.dispatcher, f.direct, groupStageProcedure, &leapmuxv1.StageArtifactGroupUploadRequest{
		Action: &leapmuxv1.StageArtifactGroupUploadRequest_CancelTransferId{CancelTransferId: ownerUpload.GetTransferId()},
	}, nil)

	var updated leapmuxv1.ArtifactGroupSummary
	update := func(title, summary string) *leapmuxv1.UpdateArtifactGroupRequest {
		return &leapmuxv1.UpdateArtifactGroupRequest{GroupId: groupID, Title: new(title), Summary: new(summary)}
	}
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, update("Final", "Reviewed"), &updated)
	assert.Equal(t, "Final", updated.GetTitle())
	assert.Equal(t, "Reviewed", updated.GetSummary())

	// Partial updates preserve omitted fields, and an explicit empty summary clears it.
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, &leapmuxv1.UpdateArtifactGroupRequest{
		GroupId: groupID, Title: new("Renamed Only"),
	}, &updated)
	assert.Equal(t, "Renamed Only", updated.GetTitle())
	assert.Equal(t, "Reviewed", updated.GetSummary())
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, &leapmuxv1.UpdateArtifactGroupRequest{
		GroupId: groupID, Summary: new(""),
	}, &updated)
	assert.Equal(t, "Renamed Only", updated.GetTitle())
	assert.Empty(t, updated.GetSummary())

	for name, request := range map[string]*leapmuxv1.UpdateArtifactGroupRequest{
		"neither field":  {GroupId: groupID},
		"no title":       update("", ""),
		"a long title":   update(strings.Repeat("t", contracts.MaxArtifactTitleChars+1), ""),
		"a long summary": update("T", strings.Repeat("s", contracts.MaxArtifactSummaryChars+1)),
	} {
		f.refuse(t, f.direct, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, request, codes.InvalidArgument, name)
	}
}

func (f *groupFixture) catalog(t *testing.T, caller channel.Caller, request *leapmuxv1.ListArtifactsRequest) *leapmuxv1.ListArtifactsResponse {
	t.Helper()
	if request.GetMode() == leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_UNSPECIFIED {
		request.Mode = leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL
	}
	var response leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, request, &response)
	return &response
}

func entryIDs(entries []*leapmuxv1.ArtifactCatalogEntry) []string {
	ids := []string{}
	for _, entry := range entries {
		if group := entry.GetGroup(); group != nil {
			ids = append(ids, group.GetGroupId())
			continue
		}
		ids = append(ids, entry.GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())
	}
	return ids
}

func TestArtifactGroupListCatalogAndRecursiveSearch(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	standalone := func(requestID string) string {
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
			RequestId: requestID, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: requestID, Source: []byte("# " + requestID),
		}, &view)
		return view.GetRevision().GetRef().GetArtifactId()
	}
	loose := []string{standalone("loose one"), standalone("loose two")}
	site := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Überprüfung", Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupItem("summary.md", "# S"), groupImage(t, "desktop/step-1.png"), groupItem("desktop/notes.md", "# N"), groupImage(t, "mobile/deep/step-1.png"),
	}}).GetGroup().GetGroupId()
	other := f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{Title: "Other", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("log.txt", "x")}}).GetGroup().GetGroupId()
	tree := f.tree(t, f.direct, libraryGroup(site)).GetNodes()

	// One instant for every row exercises the rank and the ID of the cursor.
	f.exec(t, "UPDATE artifact_groups SET updated_at = '2026-01-01T00:00:00.000Z'")
	f.exec(t, "UPDATE artifact_families SET latest_revision_created_at = '2026-01-01T00:00:00.000Z'")
	all := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{})
	assert.ElementsMatch(t, append(slices.Clone(loose), site, other), entryIDs(all.GetEntries()))
	assert.Empty(t, all.GetNextCursor())
	for limit := range uint32(4) {
		var paged []string
		cursor := ""
		for {
			page := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{Limit: limit + 1, Cursor: cursor})
			paged = append(paged, entryIDs(page.GetEntries())...)
			if cursor = page.GetNextCursor(); cursor == "" {
				break
			}
		}
		assert.Equal(t, entryIDs(all.GetEntries()), paged, "pages of %d", limit+1)
	}
	for _, entry := range all.GetEntries() {
		assert.Empty(t, entry.GetMatchingNodes(), "a listing without a filter has no matches")
	}
	var flat leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{}, &flat)
	assert.Len(t, flat.GetEntries(), 7, "a flat listing shows every artifact")
	for _, entry := range flat.GetEntries() {
		assert.NotNil(t, entry.GetArtifact())
	}

	matches := func(request *leapmuxv1.ListArtifactsRequest) map[string][]string {
		t.Helper()
		found := map[string][]string{}
		for _, entry := range f.catalog(t, f.direct, request).GetEntries() {
			found[entryIDs([]*leapmuxv1.ArtifactCatalogEntry{entry})[0]] = nodePaths(entry.GetMatchingNodes())
		}
		return found
	}
	image := []leapmuxv1.ArtifactKind{leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE}
	steps := []string{"desktop/", "desktop/step-1.png", "mobile/", "mobile/deep/", "mobile/deep/step-1.png"}
	assert.Equal(t, map[string][]string{site: steps}, matches(&leapmuxv1.ListArtifactsRequest{Query: "STEP-1"}))
	assert.Equal(t, map[string][]string{site: steps}, matches(&leapmuxv1.ListArtifactsRequest{Kinds: image}))
	assert.Equal(t, map[string][]string{site: {"mobile/", "mobile/deep/"}}, matches(&leapmuxv1.ListArtifactsRequest{Query: "deep"}))
	assert.Equal(t, map[string][]string{site: {}}, matches(&leapmuxv1.ListArtifactsRequest{Query: "überprüfung"}), "a title with other letters than ASCII")
	assert.Equal(t, map[string][]string{site: steps}, matches(&leapmuxv1.ListArtifactsRequest{Query: "überprüfung", Kinds: image}), "the title of a group selects its images")
	assert.Equal(t, map[string][]string{loose[0]: {}}, matches(&leapmuxv1.ListArtifactsRequest{Query: "loose one"}))
	assert.Empty(t, matches(&leapmuxv1.ListArtifactsRequest{Query: "nothing"}))
	matched := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{Query: "step-1"}).GetEntries()[0]
	assert.EqualValues(t, 4, matched.GetGroup().GetItemCount(), "the totals count the whole group")
	assert.EqualValues(t, 2, findNode(t, matched.GetMatchingNodes(), "desktop").GetGroup().GetItemCount())

	// Pins of open tabs.
	scoped := func(request *leapmuxv1.ListArtifactsRequest) []string {
		request.Scope = leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED
		return entryIDs(f.catalog(t, f.tabB, request).GetEntries())
	}
	desktop := findNode(t, tree, "desktop").GetGroup().GetGroupId()
	leaf := findNode(t, tree, "mobile/deep/step-1.png").GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId()
	assert.Equal(t, []string{site}, entryIDs(f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{GroupIds: []string{site}}).GetEntries()), "a group ID selects no standalone artifact")
	assert.Equal(t, []string{site}, scoped(&leapmuxv1.ListArtifactsRequest{GroupIds: []string{site}}))
	assert.Equal(t, []string{site}, scoped(&leapmuxv1.ListArtifactsRequest{GroupIds: []string{desktop}}), "the tab of a subgroup pins its root")
	assert.Equal(t, []string{site}, scoped(&leapmuxv1.ListArtifactsRequest{ArtifactIds: []string{leaf}}), "the tab of an artifact pins its root")
	assert.Equal(t, []string{other}, scoped(&leapmuxv1.ListArtifactsRequest{WorkingDirs: []string{f.dirB}}))
	assert.Empty(t, scoped(&leapmuxv1.ListArtifactsRequest{}))
	f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: site, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("summary.md", "# S2")}})
	assert.ElementsMatch(t, []string{site, other}, scoped(&leapmuxv1.ListArtifactsRequest{WorkingDirs: []string{f.dirB}}), "a contributor brings the group into its workspace")

	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-a'")
	assert.Empty(t, scoped(&leapmuxv1.ListArtifactsRequest{GroupIds: []string{desktop}}), "an archived subgroup discloses nothing")
	assert.Empty(t, scoped(&leapmuxv1.ListArtifactsRequest{ArtifactIds: []string{leaf}}))
	assert.Equal(t, []string{site}, scoped(&leapmuxv1.ListArtifactsRequest{GroupIds: []string{site}}))
	assert.Equal(t, []string{other}, entryIDs(f.catalog(t, f.tabB, &leapmuxv1.ListArtifactsRequest{Query: "log"}).GetEntries()))
	assert.Empty(t, f.catalog(t, f.tabB, &leapmuxv1.ListArtifactsRequest{Query: "step-1"}).GetEntries())
	f.exec(t, "UPDATE terminals SET workspace_archived = 0 WHERE id = 'tab-a'")

	// A hidden subgroup hides everything below it.
	mobile := findNode(t, tree, "mobile").GetGroup().GetGroupId()
	hide := func(groupID string) {
		callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, &leapmuxv1.HideArtifactGroupRequest{GroupId: groupID}, &leapmuxv1.HideArtifactGroupResponse{})
	}
	hide(mobile)
	assert.NotContains(t, nodePaths(f.tree(t, f.direct, libraryGroup(site)).GetNodes()), "mobile/deep/step-1.png")
	assert.Equal(t, map[string][]string{site: {"desktop/", "desktop/step-1.png"}}, matches(&leapmuxv1.ListArtifactsRequest{Query: "step-1"}))
	assert.Empty(t, scoped(&leapmuxv1.ListArtifactsRequest{ArtifactIds: []string{leaf}}))
	assert.Empty(t, scoped(&leapmuxv1.ListArtifactsRequest{GroupIds: []string{mobile}}))
	assert.Equal(t, []string{site}, scoped(&leapmuxv1.ListArtifactsRequest{ArtifactIds: []string{leaf}, IncludeHidden: true}))
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{Kinds: image}, &flat)
	assert.Len(t, flat.GetEntries(), 1, "a flat listing leaves out an artifact below a hidden group")
	hide(site)
	assert.NotContains(t, entryIDs(f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{}).GetEntries()), site)
	assert.Contains(t, entryIDs(f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{IncludeHidden: true}).GetEntries()), site)
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, &leapmuxv1.UnhideArtifactGroupRequest{GroupId: site}, &leapmuxv1.UnhideArtifactGroupResponse{})
	assert.Contains(t, entryIDs(f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{}).GetEntries()), site)
}

func TestArtifactCatalogFindsAMatchBehindManyOtherRows(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Prüfbericht", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")}}).GetGroup().GetGroupId()
	var view leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "loose", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Prüfliste", Source: []byte("# L"),
	}, &view)
	loose := view.GetRevision().GetRef().GetArtifactId()
	f.exec(t, "UPDATE artifact_groups SET updated_at = '2026-01-01T00:00:00.000Z'")
	f.exec(t, "UPDATE artifact_families SET latest_revision_created_at = '2026-01-01T00:00:00.000Z'")
	// Each scan reads one batch of rows at a time. Newer rows without a match fill the
	// first batch completely, so the matches stand in the second one.
	owner := f.direct.UserID.String()
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, sort_order, title, retained_in_library, updated_at, created_at)
		SELECT 'g-' || i, ?, 'g-' || i, 0, '', 0, 'Other ' || i, 1, '2026-02-01T00:00:00.000Z', '2026-02-01T00:00:00.000Z' FROM n`, catalogScanBatch, owner)
	f.exec(t, `INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
		VALUES ('filler', 7, 1, 'application/octet-stream', X'01', 1, 1)`)
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO artifact_families (id, owner_user_id, created_at, latest_revision_created_at)
		SELECT 'f-' || i, ?, '2026-02-01T00:00:00.000Z', '2026-02-01T00:00:00.000Z' FROM n`, catalogScanBatch, owner)
	f.exec(t, `INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, summary, created_at)
		SELECT id, id, 1, 'filler', 'Other', '', '2026-02-01T00:00:00.000Z' FROM artifact_families WHERE id LIKE 'f-%'`)

	assert.ElementsMatch(t, []string{group, loose}, entryIDs(f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{Query: "PRÜF"}).GetEntries()))
	assert.Empty(t, f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{Query: "prüfung"}).GetEntries())
	first := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{Query: "prüf", Limit: 1})
	require.Len(t, first.GetEntries(), 1)
	second := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{Query: "prüf", Limit: 1, Cursor: first.GetNextCursor()})
	assert.ElementsMatch(t, []string{group, loose}, append(entryIDs(first.GetEntries()), entryIDs(second.GetEntries())...))
}

func TestArtifactCatalogFiltersGroupsBySourcePath(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	path := func(name string) string { return filepath.Join(f.dirB, name) }
	item := groupItem("docs/a.md", "# A")
	item.SourcePath = path("a.md")
	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Docs", Items: []*leapmuxv1.ArtifactGroupItemInput{item, groupItem("b.md", "# B")}}).GetGroup().GetGroupId()
	find := func(caller channel.Caller, name string) map[string][]string {
		found := map[string][]string{}
		for _, entry := range f.catalog(t, caller, &leapmuxv1.ListArtifactsRequest{SourcePath: path(name)}).GetEntries() {
			found[entry.GetGroup().GetGroupId()] = nodePaths(entry.GetMatchingNodes())
		}
		return found
	}
	assert.Equal(t, map[string][]string{group: {"docs/", "docs/a.md"}}, find(f.direct, "a.md"))
	assert.Empty(t, find(f.direct, "b.md"))

	// The family keeps the path of its first version. A caller that must not see archived
	// work gets the path of the version that it can see.
	moved := groupItem("docs/a.md", "# A2")
	moved.SourcePath = path("moved.md")
	f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: group, Items: []*leapmuxv1.ArtifactGroupItemInput{moved}})
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-a'")
	assert.Equal(t, map[string][]string{group: {"docs/", "docs/a.md"}}, find(f.tabB, "moved.md"))
	assert.Empty(t, find(f.tabB, "a.md"))
}

func TestArtifactListCursorRefusesAnInvalidPosition(t *testing.T) {
	t.Parallel()
	at := sqltime.NewSQLiteTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	for _, rank := range []int{artifact.CatalogRankArtifact, artifact.CatalogRankGroup} {
		want := artifactListPosition{set: true, at: at, rank: rank, id: "x"}
		got, err := decodeArtifactListCursor(encodeArtifactListCursor(want), "worker")
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	start, err := decodeArtifactListCursor("", "worker")
	require.NoError(t, err)
	assert.False(t, start.set)
	for name, text := range map[string]string{
		"no JSON":        "x",
		"no time":        `{"id":"x"}`,
		"no ID":          `{"t":"2026-01-02T03:04:05Z"}`,
		"an invalid day": `{"t":"yesterday","id":"x"}`,
		"a high rank":    fmt.Sprintf(`{"t":"2026-01-02T03:04:05Z","id":"x","k":%d}`, artifact.CatalogRankGroup+1),
		"a low rank":     fmt.Sprintf(`{"t":"2026-01-02T03:04:05Z","id":"x","k":%d}`, artifact.CatalogRankArtifact-1),
	} {
		_, err := decodeArtifactListCursor(base64.RawURLEncoding.EncodeToString([]byte(text)), "worker")
		assert.ErrorContains(t, err, "invalid artifact list cursor", name)
	}
	_, err = decodeArtifactListCursor("not base64!", "worker")
	assert.ErrorContains(t, err, "invalid artifact list cursor")
}

func TestArtifactCatalogShrinksTheMatchesOfTheFirstRow(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	batch := &leapmuxv1.ArtifactGroupBatch{Title: "Notes"}
	for i := range 80 {
		batch.Items = append(batch.Items, groupItem(fmt.Sprintf("d%d/note-%02d.md", i%4, i), "# Note"))
	}
	f.publish(t, f.direct, batch)
	list := func(budget int) (*leapmuxv1.ListArtifactsResponse, error) {
		return f.svc.listArtifacts(t.Context(), f.direct, &leapmuxv1.ListArtifactsRequest{Mode: leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL, Query: "note"}, &budgetWriter{budget: budget})
	}
	full, err := list(1 << 20)
	require.NoError(t, err)
	assert.False(t, full.GetEntries()[0].GetMatchingNodesTruncated())
	assert.Len(t, nodePaths(full.GetEntries()[0].GetMatchingNodes()), 84)
	cut, err := list(8192)
	require.NoError(t, err)
	require.Len(t, cut.GetEntries(), 1)
	assert.LessOrEqual(t, proto.Size(cut), 8192)
	assert.True(t, cut.GetEntries()[0].GetMatchingNodesTruncated())
	assert.Equal(t, []string{"d0/", "d1/", "d2/", "d3/"}, nodePaths(cut.GetEntries()[0].GetMatchingNodes()))
	// Exact boundary: setting matching_nodes_truncated = true adds encoded bytes,
	// so fitNodes must account for the flag before checking the budget.
	withoutFlag := proto.Clone(cut.GetEntries()[0]).(*leapmuxv1.ArtifactCatalogEntry)
	withoutFlag.MatchingNodesTruncated = false
	boundaryBudget := int(encodedEntrySize(withoutFlag) + listCursorReserve)
	boundary, err := list(boundaryBudget)
	require.NoError(t, err)
	require.Len(t, boundary.GetEntries(), 1)
	assert.LessOrEqual(t, proto.Size(boundary), boundaryBudget)
	assert.True(t, boundary.GetEntries()[0].GetMatchingNodesTruncated())
	_, err = list(300)
	var status *rpcStatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, codes.ResourceExhausted, status.code)
}

func (f *groupFixture) download(t *testing.T, caller channel.Caller, address *leapmuxv1.ArtifactGroupAddress, limit uint32) (*leapmuxv1.GetArtifactGroupArchiveResponse, []byte) {
	t.Helper()
	var first *leapmuxv1.GetArtifactGroupArchiveResponse
	var data []byte
	for first == nil || uint64(len(data)) < first.GetTotalSize() {
		var chunk leapmuxv1.GetArtifactGroupArchiveResponse
		callArtifactRPC(t, f.dispatcher, caller, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{
			Address: address, Offset: uint64(len(data)), Limit: limit, ExpectedArchiveEtag: first.GetArchiveEtag(),
		}, &chunk)
		require.NotEmpty(t, chunk.GetChunk())
		if first == nil {
			first = &chunk
		}
		assert.Equal(t, first.GetArchiveEtag(), chunk.GetArchiveEtag())
		assert.Equal(t, first.GetTotalSize(), chunk.GetTotalSize())
		data = append(data, chunk.GetChunk()...)
	}
	return first, data
}

func unzip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	files := map[string]string{}
	for _, file := range reader.File {
		stream, err := file.Open()
		require.NoError(t, err)
		content, err := io.ReadAll(stream)
		require.NoError(t, err)
		require.NoError(t, stream.Close())
		files[file.Name] = string(content)
	}
	return files
}

func TestSanitizeArchiveSegment(t *testing.T) {
	t.Parallel()
	for segment, want := range map[string]string{
		"step-1.png": "step-1.png", "a:b|c": "a_b_c", "tail. ": "tail_", "...": "_", " ": "_", "a\nb": "a_b", "left\u202eright": "left_right", "요약.md": "요약.md",
	} {
		assert.Equal(t, want, sanitizeArchiveSegment(segment), "%q", segment)
	}
}

func TestChunkLengthCountsItsOwnHeader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		remaining uint64
		limit     uint32
		space     int64
		want      uint64
	}{
		{remaining: 0, space: 0, want: 0},
		{remaining: 5, space: 7, want: 5},
		{remaining: 5, space: 6, want: 4},
		{remaining: 5, limit: 2, space: 100, want: 2},
		// From 128 bytes on, the length needs a second byte.
		{remaining: 1000, space: 129, want: 127},
		{remaining: 1000, space: 130, want: 127},
		{remaining: 1000, space: 131, want: 128},
	} {
		count, err := chunkLength(tc.remaining, tc.limit, tc.space)
		require.NoError(t, err, "%+v", tc)
		assert.Equal(t, tc.want, count, "%+v", tc)
	}
	for _, space := range []int64{2, 0, -1} {
		_, err := chunkLength(5, 0, space)
		var status *rpcStatusError
		require.ErrorAs(t, err, &status, "%d bytes hold no content", space)
		assert.Equal(t, codes.ResourceExhausted, status.code)
	}
	_, err := chunkLength(0, 0, -1)
	assert.Error(t, err, "a response past the budget is no empty chunk")
}

func TestArtifactGroupArchiveZipDownload(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Checkout: v1/2", Subgroups: []*leapmuxv1.ArtifactGroupSubgroupInput{{RelativePath: "empty"}},
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("summary.md", "# Summary"), groupItem("docs/a?.md", "# Question"), groupItem("docs/a*.md", "# Star"), groupItem("docs/A_.md", "# Upper"),
			groupItem("secret/hidden.md", "# Hidden"), groupItem("gone.md", "# Gone"),
		},
	})
	groupID := published.GetGroup().GetGroupId()
	tree := f.tree(t, f.direct, libraryGroup(groupID)).GetNodes()
	f.exec(t, "UPDATE artifact_groups SET hidden_from_library_at = '2026-01-01T00:00:00.000Z' WHERE relative_path = 'secret'")
	f.exec(t, "UPDATE artifact_families SET hidden_from_library_at = '2026-01-01T00:00:00.000Z' WHERE group_relative_path = 'gone.md'")
	first, data := f.download(t, f.direct, libraryGroup(groupID), 100)
	assert.Equal(t, "Checkout_ v1-2.zip", first.GetFileName())
	files := unzip(t, data)
	assert.Equal(t, "# Summary", files["summary.md"])
	assert.Contains(t, files, "empty/", "an empty subgroup stays in the archive")
	assert.Len(t, files, 5, "hidden entries stay out")
	lower := map[string]struct{}{}
	for name := range files {
		assert.NotContains(t, name, "?")
		lower[strings.ToLower(name)] = struct{}{}
	}
	assert.Len(t, lower, len(files), "no two names collide on a system that ignores letter case")

	// The bytes depend on the content only.
	f.svc.archiveCache.purge()
	_, again := f.download(t, f.direct, libraryGroup(groupID), 0)
	assert.Equal(t, data, again)
	docs := findNode(t, tree, "docs").GetGroup().GetGroupId()
	_, nested := f.download(t, f.direct, libraryGroup(docs), 0)
	for name := range unzip(t, nested) {
		assert.NotContains(t, name, "/", "the archive of a subgroup starts at the subgroup")
	}

	f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("summary.md", "# Summary 2")}})
	f.refuse(t, f.direct, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{
		Address: libraryGroup(groupID), Offset: 100, ExpectedArchiveEtag: first.GetArchiveEtag(),
	}, codes.Aborted, "a revision during the download")
	f.refuse(t, f.direct, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{Address: libraryGroup(groupID), Offset: 1 << 30}, codes.InvalidArgument, "an offset past the end")

	// A caller that must not see archived work never gets the archive of the owner.
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-a'")
	owner, _ := f.download(t, f.direct, libraryGroup(groupID), 0)
	restricted, restrictedData := f.download(t, f.tabB, libraryGroup(groupID), 0)
	assert.NotEqual(t, owner.GetArchiveEtag(), restricted.GetArchiveEtag())
	assert.Equal(t, map[string]string{"summary.md": "# Summary 2"}, unzip(t, restrictedData))

	empty := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{Title: "Empty", AllowEmpty: true}).GetGroup().GetGroupId()
	_, emptyData := f.download(t, f.direct, libraryGroup(empty), 0)
	assert.Empty(t, unzip(t, emptyData))
	f.fillGroup(t, empty, contracts.MaxArtifactGroupTotalBytes+1)
	f.refuse(t, f.direct, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{Address: libraryGroup(empty)}, codes.InvalidArgument, "an archive past the limit")
}

func TestArtifactGroupRetentionPinningAndGC(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller func(*groupFixture) channel.Caller
		quiet  bool
		adopts bool
		change func(*testing.T, *groupFixture, string)
		keeps  bool
	}{
		"a terminal group":              {caller: func(f *groupFixture) channel.Caller { return f.tabA }, keeps: true},
		"an owner group":                {caller: func(f *groupFixture) channel.Caller { return f.direct }, keeps: true},
		"an agent group without a card": {caller: func(f *groupFixture) channel.Caller { return f.agent }, quiet: true, keeps: true},
		"an agent group with a card":    {caller: func(f *groupFixture) channel.Caller { return f.agent }, keeps: true},
		"an agent group whose card is gone": {
			caller: func(f *groupFixture) channel.Caller { return f.agent },
			change: func(t *testing.T, f *groupFixture, _ string) { f.exec(t, "DELETE FROM messages") },
		},
		"a hidden terminal group with an adopted artifact": {
			caller: func(f *groupFixture) channel.Caller { return f.tabA },
			adopts: true,
			change: func(t *testing.T, f *groupFixture, groupID string) {
				callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, &leapmuxv1.HideArtifactGroupRequest{GroupId: groupID}, &leapmuxv1.HideArtifactGroupResponse{})
			},
		},
		"a hidden group with an open tab": {
			caller: func(f *groupFixture) channel.Caller { return f.tabA },
			change: func(t *testing.T, f *groupFixture, groupID string) {
				f.exec(t, "UPDATE artifact_groups SET hidden_from_library_at = updated_at WHERE id = ?", groupID)
				f.pinGroup(t, "viewer", findNode(t, f.tree(t, f.direct, libraryGroup(groupID)).GetNodes(), "sub").GetGroup().GetGroupId())
			},
			keeps: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newGroupFixture(t)
			items := []*leapmuxv1.ArtifactGroupItemInput{groupItem("sub/a.md", "# A")}
			if tc.adopts {
				var standalone leapmuxv1.ArtifactRevisionView
				callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
					RequestId: "standalone", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Adopted", Source: []byte("# Adopted"),
				}, &standalone)
				items = append(items, &leapmuxv1.ArtifactGroupItemInput{RelativePath: "adopted.md", ExistingArtifactId: standalone.GetRevision().GetRef().GetArtifactId()})
			}
			groupID := f.publish(t, tc.caller(f), &leapmuxv1.ArtifactGroupBatch{Title: "Group", SuppressCard: tc.quiet, Items: items}).GetGroup().GetGroupId()
			if tc.change != nil {
				tc.change(t, f, groupID)
			}
			purged := 0
			sweep := func(after time.Duration) {
				runCleanup(t.Context(), f.svc.DB, f.svc.InputQueue, f.svc.Clock.Now().Add(after), func() { purged++ })
			}
			sweep(cleanupRetention - time.Hour)
			assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_groups": 2})
			assert.Zero(t, purged)
			sweep(cleanupRetention + time.Hour)
			if tc.keeps {
				assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_groups": 2, "artifact_families": 1})
				assert.Zero(t, purged)
				return
			}
			assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_groups": 0, "artifact_families": 0, "artifact_revisions": 0, "artifact_snapshots": 0})
			assert.Equal(t, 1, purged, "the sweep reports the deleted content once")
		})
	}
}

func TestArtifactGroupChangeIsSerializedWithTheTurn(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	batch := checkoutBatch(t)
	published := f.publish(t, f.agent, batch)
	f.svc.Output.sinkForAgent(f.agent.SourceTabID).SetTurnState(agent.TurnState{}, 2)
	f.refuseBatch(t, f.agent, checkoutBatch(t), codes.FailedPrecondition, "a publication after the turn")
	// A retry of a committed request still replays after the turn ends.
	var replay leapmuxv1.PublishArtifactGroupResponse
	callArtifactRPC(t, f.dispatcher, f.agent, groupPublishProcedure, groupBatchRequest(batch), &replay)
	assert.True(t, proto.Equal(published, &replay))
}

func TestArtifactGroupMessageRefsSurviveTranscriptResume(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Resumed", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("sub/a.md", "# A")}})
	seedArtifactAgent(t, f.svc, "resumed")
	tx, err := f.svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), f.svc.Queries.WithTx(tx), f.agent.SourceTabID, "resumed"))
	require.NoError(t, tx.Commit())
	clone, err := f.svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{
		AgentID: "resumed", Seq: published.GetGroup().GetOrigin().GetMessageSeq(),
	})
	require.NoError(t, err)
	f.exec(t, "DELETE FROM messages WHERE agent_id = ?", f.agent.SourceTabID)

	tree := f.tree(t, f.direct, &leapmuxv1.ArtifactGroupAddress{
		Ref:    &leapmuxv1.ArtifactGroupRef{GroupId: published.GetGroup().GetGroupId()},
		Source: &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: clone.ID}},
	})
	assert.Equal(t, "resumed", tree.GetGroup().GetOrigin().GetAgentId())
	leaf := findNode(t, tree.GetNodes(), "sub/a.md").GetArtifact().GetLatest()
	assert.Equal(t, clone.ID, leaf.GetSource().GetGroupMessageId())
	assert.Equal(t, clone.ID, leaf.GetOrigin().GetMessageId(), "the card of the group is the destination of its artifacts")
	assert.Equal(t, []byte("# A"), f.read(t, f.direct, testArtifactAddress(leaf)).GetChunk())
	runCleanup(t.Context(), f.svc.DB, f.svc.InputQueue, f.svc.Clock.Now().Add(2*cleanupRetention), nil)
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_groups": 2})
}

func openGroupViewer(tabID string, address *leapmuxv1.ArtifactGroupAddress) *leapmuxv1.RegisterTabPayloadRequest {
	return &leapmuxv1.RegisterTabPayloadRequest{
		Creation: creationIntent(tabID),
		Payload:  &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_ArtifactGroup{ArtifactGroup: address}, WorkingDir: "/ignored"},
	}
}

func TestArtifactGroupViewerTab(t *testing.T) {
	t.Parallel()
	const register = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	const closeTab = leapmuxv1connect.WorkerTabServiceCloseTabProcedure
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Report", Items: []*leapmuxv1.ArtifactGroupItemInput{
		groupItem("a.md", "# A"), groupItem("sub/b.md", "# B"), groupItem("hidden/c.md", "# C"),
	}}).GetGroup()
	f.exec(t, "UPDATE artifact_groups SET hidden_from_library_at = '2026-01-01T00:00:00.000Z' WHERE relative_path = 'hidden'")
	events := subscribeTestPrivateEvents(t, f.svc.PrivateEvents, f.direct.UserID, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
	fromCard := &leapmuxv1.ArtifactGroupAddress{
		Ref:    &leapmuxv1.ArtifactGroupRef{GroupId: published.GetGroupId()},
		Source: &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: published.GetOrigin().GetMessageId()}},
	}
	callArtifactRPC(t, f.dispatcher, f.direct, register, openGroupViewer("viewer", fromCard), &leapmuxv1.RegisterTabPayloadResponse{})
	details := &leapmuxv1.ArtifactGroupTabDetails{Title: "Report", ItemCount: 2, SubgroupCount: 1, OriginAgentId: f.agent.SourceTabID}
	registered := testutil.Receive(t, events, "the event of the group viewer").GetStateUpdate().GetTabPayloadRegistered()
	assert.True(t, proto.Equal(details, registered.GetArtifactGroupDetails()), "%v", registered.GetArtifactGroupDetails())
	assert.Nil(t, registered.GetArtifactDetails())
	assert.Empty(t, registered.GetPayload().GetWorkingDir())
	var got leapmuxv1.GetTabPayloadResponse
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: "viewer"}, &got)
	assert.True(t, proto.Equal(details, got.GetArtifactGroupDetails()))
	snapshot, err := f.svc.TabPayloads.SnapshotForOwner(t.Context(), f.direct.UserID)
	require.NoError(t, err)
	require.Len(t, snapshot, 1)
	assert.True(t, proto.Equal(details, snapshot[0].GetTabPayloadRegistered().GetArtifactGroupDetails()))

	// The tab pins the group, so it stays open after its message is gone.
	stored := got.GetPayload().GetArtifactGroup()
	assert.Equal(t, "viewer", stored.GetSource().GetTabId())
	f.exec(t, "DELETE FROM messages")
	assert.Equal(t, []string{"a.md", "sub/", "sub/b.md"}, nodePaths(f.tree(t, f.direct, stored).GetNodes()))

	// Nothing overwrites the row of an open viewer.
	owner := f.direct.UserID.String()
	file := fileTabPayload(testutil.NativeAbsPath("/work/file.txt"), testutil.NativeAbsPath("/work"))
	require.ErrorIs(t, f.svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: owner, TabID: "viewer", Payload: file}), ErrInvalidTabPayload)
	require.ErrorIs(t, f.svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: owner, TabID: "new", Payload: got.GetPayload()}), ErrInvalidTabPayload)
	require.NoError(t, f.svc.Queries.UpsertWorkerTabPayload(t.Context(), db.UpsertWorkerTabPayloadParams{
		UserID: owner, TabID: "viewer", TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE), Payload: []byte{},
		ArtifactTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT), ArtifactGroupTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
	}))
	kind, err := f.svc.TabPayloads.TabTypeOf(t.Context(), owner, "viewer")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, kind)
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_group_tab_refs": 1})

	groupTab := &leapmuxv1.TabIdent{TabId: "viewer", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP}
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure,
		&leapmuxv1.CleanupWorkspaceRequest{Tabs: []*leapmuxv1.TabIdent{groupTab}}, &leapmuxv1.CleanupWorkspaceResponse{})
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_group_tab_refs": 1})
	for _, wrong := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_FILE} {
		f.refuse(t, f.direct, closeTab, &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabId: "viewer", TabType: wrong}}, codes.PermissionDenied, wrong.String())
	}
	f.refuse(t, f.agent, closeTab, &leapmuxv1.CloseTabRequest{Tab: groupTab}, codes.PermissionDenied, "a local-control caller")

	// A reveal of the tab and the events of the tab reach the owner only.
	reveal := &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_TabRevealCommand{TabRevealCommand: &leapmuxv1.TabRevealCommand{TabId: "viewer", TabType: groupTab.GetTabType()}}}
	domain, ok := classifyWorkerLiveCommand(reveal)
	assert.True(t, ok)
	assert.Equal(t, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS, domain)
	assert.True(t, callerReadsTabType(f.direct, groupTab.GetTabType()))
	assert.False(t, callerReadsTabType(f.agent, groupTab.GetTabType()))

	startCloseAs(t, f.dispatcher, t.Context(), f.direct, &leapmuxv1.CloseTabRequest{Tab: groupTab}).wait(t, f.svc)
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_group_tab_refs": 0, "worker_tab_payloads": 0})
	f.refuse(t, f.direct, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: stored}, codes.NotFound, "a closed viewer")
}

func TestArtifactGroupViewerCreationRefusals(t *testing.T) {
	t.Parallel()
	const register = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	f := newGroupFixture(t)
	group := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Report", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")}}).GetGroup()
	fromCard := &leapmuxv1.ArtifactGroupAddress{
		Ref:    &leapmuxv1.ArtifactGroupRef{GroupId: group.GetGroupId()},
		Source: &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: group.GetOrigin().GetMessageId()}},
	}
	f.refuse(t, f.agent, register, openGroupViewer("local", fromCard), codes.PermissionDenied, "a local-control caller")
	foreign := f.direct
	foreign.UserID = userid.MustNew("other-owner")
	f.refuse(t, foreign, register, openGroupViewer("foreign", fromCard), codes.PermissionDenied, "another user")
	f.refuse(t, f.direct, register, openGroupViewer("no-group", &leapmuxv1.ArtifactGroupAddress{Source: artifactGroupLibrarySource()}), codes.InvalidArgument, "no group")
	f.refuse(t, f.direct, register, openGroupViewer("no-source", &leapmuxv1.ArtifactGroupAddress{Ref: fromCard.GetRef()}), codes.InvalidArgument, "no source")
	f.refuse(t, f.direct, register, openGroupViewer("absent", libraryGroup("absent")), codes.NotFound, "an absent group")
	f.exec(t, "UPDATE agents SET workspace_archived = 1 WHERE id = ?", f.agent.SourceTabID)
	f.refuse(t, f.direct, register, openGroupViewer("archived", fromCard), codes.PermissionDenied, "a card in an archived workspace")
	assertArtifactTableCounts(t, f.svc, map[string]int{"worker_tab_payloads": 0, "artifact_group_tab_refs": 0})
	callArtifactRPC(t, f.dispatcher, f.direct, register, openGroupViewer("library", libraryGroup(group.GetGroupId())), &leapmuxv1.RegisterTabPayloadResponse{})

	// A leaf of the group opens through the pin of the group.
	leaf := findNode(t, f.tree(t, f.direct, libraryGroup(group.GetGroupId())).GetNodes(), "a.md").GetArtifact().GetLatest().GetRevision().GetRef()
	pinned := pinArtifactForTest(t, f.svc, f.dispatcher, f.direct, "leaf", &leapmuxv1.ArtifactAddress{
		Ref: leaf, Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupTabId{GroupTabId: "library"}},
	})
	assert.Equal(t, "leaf", pinned.GetSource().GetTabId(), "the new tab has a pin of its own")
}

func TestArchiveManifestPreventsFileDirectoryAndSubgroupCollisions(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.direct, &leapmuxv1.ArtifactGroupBatch{
		Title: "Collisions",
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			groupItem("Foo", "# file foo"),
			groupItem("foo/x.txt", "nested under foo"),
			groupItem("a*b", "# file a*b"),
			groupItem("a_b/y.txt", "nested under a_b"),
			groupItem("c*d/one.txt", "nested under c*d"),
			groupItem("c_d/one.txt", "nested under c_d"),
		},
	})
	_, data := f.download(t, f.direct, libraryGroup(published.GetGroup().GetGroupId()), 0)
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	files := map[string]struct{}{}
	dirs := map[string]struct{}{}
	for _, entry := range reader.File {
		lower := strings.ToLower(strings.TrimSuffix(entry.Name, "/"))
		if strings.HasSuffix(entry.Name, "/") {
			assert.NotContains(t, files, lower, "directory collides with file: %s", entry.Name)
			dirs[lower] = struct{}{}
			continue
		}
		assert.NotContains(t, files, lower, "duplicate file path: %s", entry.Name)
		assert.NotContains(t, dirs, lower, "file collides with directory: %s", entry.Name)
		files[lower] = struct{}{}
		parts := strings.Split(lower, "/")
		for i := 1; i < len(parts); i++ {
			prefix := strings.Join(parts[:i], "/")
			assert.NotContains(t, files, prefix, "directory prefix %q collides with file for %s", prefix, entry.Name)
			dirs[prefix] = struct{}{}
		}
	}
	assert.Len(t, reader.File, 6)
}

func TestArtifactGroupRevisionDetectsProvenanceIgnoresSourcePathAndBumpsSubgroupUpdatedAt(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newGroupFixture(t, withClock(clock))
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Suite",
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "sub/nested/a.md", Source: []byte("# Same"), SourcePath: testutil.NativeAbsPath("/work-a/a.md")},
			groupItem("sub/nested/b.md", "# Drop me"),
		},
	})
	groupID := published.GetGroup().GetGroupId()
	subID := findNode(t, f.tree(t, f.direct, libraryGroup(groupID)).GetNodes(), "sub").GetGroup().GetGroupId()
	nestedID := findNode(t, f.tree(t, f.direct, libraryGroup(groupID)).GetNodes(), "sub/nested").GetGroup().GetGroupId()
	beforeSub := f.groupRow(t, subID).UpdatedAt
	beforeNested := f.groupRow(t, nestedID).UpdatedAt

	clock.Advance(2 * time.Minute).MustWait(t.Context())
	// Changing only SourcePath across worktrees must treat identical content as unchanged.
	sameCheckout := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: groupID,
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "sub/nested/a.md", Source: []byte("# Same"), SourcePath: testutil.NativeAbsPath("/work-b/a.md")},
			groupItem("sub/nested/b.md", "# Drop me"),
		},
	})
	assert.EqualValues(t, 0, sameCheckout.GetRevisedCount())
	assert.EqualValues(t, 2, sameCheckout.GetUnchangedCount())

	// Same bytes with changed BrowserProvenance must create revision 2 (SCAN-5).
	clock.Advance(2 * time.Minute).MustWait(t.Context())
	prov := &leapmuxv1.ArtifactBrowserProvenance{
		CaptureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT,
		SanitizedUrl:     "https://example.com/checkout",
		CapturedAtUnixMs: 1_700_000_000_000,
	}
	revised := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: groupID,
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "sub/nested/a.md", Source: []byte("# Same"), SourcePath: testutil.NativeAbsPath("/work-b/a.md"), BrowserProvenance: prov},
			groupItem("sub/nested/b.md", "# Drop me"),
		},
	})
	assert.EqualValues(t, 1, revised.GetRevisedCount())
	assert.EqualValues(t, 1, revised.GetUnchangedCount())

	// Pruning b.md without writing any new revision must bump sub and sub/nested updated_at (RIPPLE-4).
	clock.Advance(2 * time.Minute).MustWait(t.Context())
	pruned := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		TargetGroupId: groupID,
		PruneMissing:  true,
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "sub/nested/a.md", Source: []byte("# Same"), SourcePath: testutil.NativeAbsPath("/work-b/a.md"), BrowserProvenance: prov},
		},
	})
	assert.EqualValues(t, 1, pruned.GetUnchangedCount())
	assert.True(t, f.groupRow(t, subID).UpdatedAt.After(beforeSub.Time), "pruning inside sub/nested must bump sub.updated_at")
	assert.True(t, f.groupRow(t, nestedID).UpdatedAt.After(beforeNested.Time), "pruning inside sub/nested must bump sub/nested.updated_at")
}

func TestArtifactListProjectedRevisionsGroupIdsGroupsOnlyAndArchivedRootShell(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newGroupFixture(t, withClock(clock))

	// Publish a standalone artifact from tabA, then revise from tabB, then archive tabB.
	var standalone leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "s-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Doc", Source: []byte("# v1"),
	}, &standalone)
	clock.Advance(time.Minute).MustWait(t.Context())
	var standaloneV2 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.tabB, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "s-2", Base: testArtifactAddress(&standalone), Title: "Doc", Source: []byte("# v2"),
	}, &standaloneV2)

	// Publish a group with a subgroup and hide the active subgroup while archiving root author tabB.
	clock.Advance(time.Minute).MustWait(t.Context())
	rootByB := f.publish(t, f.tabB, &leapmuxv1.ArtifactGroupBatch{Title: "Archived Root", AllowEmpty: true}).GetGroup()
	clock.Advance(time.Minute).MustWait(t.Context())
	subByA := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		ParentGroupId: rootByB.GetGroupId(), SubgroupPath: "active-sub", Title: "Active Sub",
		Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("note.md", "# Active")},
	}).GetGroup()
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, &leapmuxv1.HideArtifactGroupRequest{GroupId: subByA.GetGroupId()}, &leapmuxv1.HideArtifactGroupResponse{})

	// Publish a normal active group for GroupIds & GroupsOnly checks.
	clock.Advance(time.Minute).MustWait(t.Context())
	activeGroup := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Active Group",
		Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("nested/leaf.md", "# Leaf")},
	}).GetGroup()

	// Archive tabB.
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-b'")

	// REMOVALS-1: !direct caller sees RevisionCount == 1 (only non-archived v1), not 2.
	var flat leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, f.dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{
		ArtifactIds: []string{standalone.GetRevision().GetRef().GetArtifactId()},
	}, &flat)
	require.Len(t, flat.GetEntries(), 1)
	assert.EqualValues(t, 1, flat.GetEntries()[0].GetArtifact().GetRevisionCount(), "archived revisions must not inflate RevisionCount for non-direct callers")

	// REMOVALS-3: GroupIds filter in flat mode returns grouped artifacts inside that group.
	var byGroup leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{
		Scope: leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED, GroupIds: []string{activeGroup.GetGroupId()},
	}, &byGroup)
	require.Len(t, byGroup.GetEntries(), 1)
	assert.Equal(t, "nested/leaf.md", byGroup.GetEntries()[0].GetArtifact().GetGroupRelativePath())

	// HANDOFF-3: !direct catalog listing excludes archived-author root group whose only active child is hidden.
	catalog := f.catalog(t, f.tabA, &leapmuxv1.ListArtifactsRequest{})
	assert.NotContains(t, entryIDs(catalog.GetEntries()), rootByB.GetGroupId())
	assert.Contains(t, entryIDs(catalog.GetEntries()), activeGroup.GetGroupId())

	// ALTITUDE-6: GROUPS_ONLY returns only root groups and omits standalone artifacts.
	var groupsOnly leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{
		Mode: leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY,
	}, &groupsOnly)
	for _, entry := range groupsOnly.GetEntries() {
		assert.NotNil(t, entry.GetGroup(), "GroupsOnly must return only groups")
	}
	assert.NotContains(t, entryIDs(groupsOnly.GetEntries()), standalone.GetRevision().GetRef().GetArtifactId())
	assert.Contains(t, entryIDs(groupsOnly.GetEntries()), activeGroup.GetGroupId())
}

func TestArtifactGroupCardMarksPreviewTruncatedForEmptySubgroups(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	var subgroups []*leapmuxv1.ArtifactGroupSubgroupInput
	for i := range contracts.MaxArtifactGroupPreviewItems + 1 {
		subgroups = append(subgroups, &leapmuxv1.ArtifactGroupSubgroupInput{RelativePath: fmt.Sprintf("dir-%02d", i)})
	}
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{
		Title: "Empty Subgroups", Subgroups: subgroups, AllowEmpty: true,
	})
	card := f.card(t, published.GetGroup().GetOrigin().GetMessageId())
	assert.Len(t, card.PreviewItems, contracts.MaxArtifactGroupPreviewItems)
	assert.True(t, card.PreviewTruncated, "truncating empty subgroups must set previewTruncated")
}

func TestArtifactRevisionOriginsExcludesArchivedAgentsForNonDirectCaller(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	var published leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.agent, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "orig-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Card", Source: []byte("# Card"),
	}, &published)
	revID := published.GetRevision().GetRef().GetRevisionId()
	// Make the revision authored by active tabA while its message belongs to the archived agent.
	f.exec(t, "UPDATE artifact_revisions SET author_agent_id = '', author_terminal_id = 'tab-a' WHERE id = ?", revID)
	f.exec(t, "UPDATE artifact_families SET author_agent_id = '', author_terminal_id = 'tab-a' WHERE id = ?", published.GetRevision().GetRef().GetArtifactId())
	f.exec(t, "UPDATE agents SET workspace_archived = 1 WHERE id = ?", f.agent.SourceTabID)

	directOrigins, err := batchArtifactOrigins(t.Context(), f.svc.Queries, f.direct.UserID, []string{revID}, artifactLibrarySource(), true)
	require.NoError(t, err)
	assert.Contains(t, directOrigins, revID, "direct owner sees archived agent origin")

	activeOrigins, err := batchArtifactOrigins(t.Context(), f.svc.Queries, f.direct.UserID, []string{revID}, artifactLibrarySource(), false)
	require.NoError(t, err)
	assert.NotContains(t, activeOrigins, revID, "non-direct caller must not see archived agent message origin")
}

func TestArtifactCatalogRootGroupContentFiltersAndExplicitReceiptItems(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)

	// Publish items in non-alphabetical order and assert each PublishedArtifactGroupItem pairs path and view.
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Order Check",
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "z-notes.md", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Z Notes", SourcePath: testutil.NativeAbsPath("/work/docs/z.md"), Source: []byte("# Z")},
			{RelativePath: "a/metrics.csv", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Title: "Metrics", SourcePath: testutil.NativeAbsPath("/work/data/metrics.csv"), Source: []byte("k,v\n1,2\n")},
		},
	})
	require.Len(t, published.GetItems(), 2)
	byPath := map[string]*leapmuxv1.ArtifactRevisionView{}
	for _, item := range published.GetItems() {
		byPath[item.GetRelativePath()] = item.GetView()
	}
	require.Contains(t, byPath, "z-notes.md")
	require.Contains(t, byPath, "a/metrics.csv")
	assert.Equal(t, "Z Notes", byPath["z-notes.md"].GetRevision().GetTitle())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, byPath["a/metrics.csv"].GetRevision().GetKind())

	// Publish several non-matching groups after it to exercise SQL content filters + batch ramping.
	for i := range 6 {
		f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
			Title: fmt.Sprintf("Plain Group %d", i),
			Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("readme.md", fmt.Sprintf("# Plain %d", i))},
		})
	}

	csvCatalog := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{
		Mode:  leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY,
		Kinds: []leapmuxv1.ArtifactKind{leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV},
		Limit: 2,
	})
	assert.Equal(t, []string{published.GetGroup().GetGroupId()}, entryIDs(csvCatalog.GetEntries()))

	sourcePathCatalog := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{
		Mode:       leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY,
		SourcePath: testutil.NativeAbsPath("/work/data/metrics.csv"),
		Limit:      2,
	})
	assert.Equal(t, []string{published.GetGroup().GetGroupId()}, entryIDs(sourcePathCatalog.GetEntries()))

	queryCatalog := f.catalog(t, f.direct, &leapmuxv1.ListArtifactsRequest{
		Mode:  leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY,
		Query: "Metrics",
		Limit: 2,
	})
	assert.Equal(t, []string{published.GetGroup().GetGroupId()}, entryIDs(queryCatalog.GetEntries()))
}

func TestQueryArtifactFamiliesRefusesUnmintedOwner(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	for _, tc := range []struct {
		name            string
		excludeArchived int64
		topLevelOnly    bool
	}{
		{name: "active", excludeArchived: 1},
		{name: "top-level", topLevelOnly: true},
		{name: "all"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, err := queryArtifactFamilies(t.Context(), f.svc.Queries, userid.UserID{}, parsedArtifactFilter{excludeArchived: tc.excludeArchived}, tc.topLevelOnly, artifactListPosition{}, 10)
			require.ErrorIs(t, err, errArtifactAccess)
			assert.Nil(t, rows)
		})
	}
}

// Two Workers can return the same timestamp, even for two copies of the same library.
func TestArtifactCatalogCursorBreaksTiesByWorker(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Group", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")},
	}).GetGroup()
	require.NotEmpty(t, f.svc.WorkerID)
	for _, tc := range []struct {
		worker string
		count  int
	}{
		{"!", 1}, {f.svc.WorkerID, 0}, {"~", 0},
	} {
		cursor := artifact.CatalogCursor{CreatedAt: group.GetUpdatedAt(), ID: group.GetGroupId(), KindRank: artifact.CatalogRankGroup, WorkerID: tc.worker}
		page := f.catalog(t, f.tabB, &leapmuxv1.ListArtifactsRequest{Cursor: cursor.Encode()})
		assert.Len(t, page.GetEntries(), tc.count, tc.worker)
	}
}
