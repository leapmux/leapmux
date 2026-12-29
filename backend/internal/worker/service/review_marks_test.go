package service

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

type reviewFixture struct {
	t     *testing.T
	repo  string
	svc   *Service
	d     *testServiceDispatcher
	clock *quartz.Mock
	now   time.Time
}

func newReviewFixture(t *testing.T) *reviewFixture {
	t.Helper()
	repo := initRepo(t)
	run(t, repo, "git", "switch", "-c", "feat")
	writeRepoFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "feat")
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	clock.Set(now).MustWait(t.Context())
	svc, d, _ := setupTestService(t, withClock(clock))
	return &reviewFixture{t: t, repo: repo, svc: svc, d: d, clock: clock, now: now}
}

func (f *reviewFixture) call(procedure string, request proto.Message) *testResponseWriter {
	w := newTestWriter()
	dispatch(f.d, procedure, request, w)
	return w
}

func (f *reviewFixture) refusal(w *testResponseWriter) testError {
	f.t.Helper()
	require.Len(f.t, w.rejections(), 1)
	return w.rejections()[0]
}

func (f *reviewFixture) mark(name, expected string) *testResponseWriter {
	return f.call(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, &leapmuxv1.MarkFileReviewedRequest{
		Path: filepath.Join(f.repo, name), Reviewed: true, ExpectedBlobOid: expected,
	})
}

func (f *reviewFixture) marks(dir string) map[string]string {
	f.t.Helper()
	got := decodeResponse(f.t, f.call(leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, &leapmuxv1.ListReviewMarksRequest{Path: dir}), &leapmuxv1.ListReviewMarksResponse{})
	out := map[string]string{}
	for _, mark := range got.GetMarks() {
		assert.Equal(f.t, f.now.UnixMilli(), mark.GetReviewedAtMs())
		out[mark.GetFilePath()] = mark.GetReviewedBlobOid()
	}
	return out
}

func (f *reviewFixture) reviewed(name string) *leapmuxv1.ReadGitFileResponse {
	f.t.Helper()
	return decodeResponse(f.t, f.call(leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filepath.Join(f.repo, name), Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_REVIEWED,
	}), &leapmuxv1.ReadGitFileResponse{})
}

func TestMarkFileReviewed_KeepsTheContentThatTheUserSaw(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	// The working file differs from every commit, so only the mark keeps this version.
	writeRepoFile(t, f.repo, "a.txt", "seen by the user\n")
	seen := workingOID(t, f.repo, "a.txt")
	assert.False(t, f.reviewed("a.txt").GetExists(), "a file without a mark has no reviewed version")

	got := decodeResponse(t, f.mark("a.txt", seen), &leapmuxv1.MarkFileReviewedResponse{})
	assert.True(t, proto.Equal(&leapmuxv1.ReviewMark{FilePath: "a.txt", ReviewedBlobOid: seen, ReviewedAtMs: f.now.UnixMilli()}, got.GetMark()))

	writeRepoFile(t, f.repo, "a.txt", "edited later\n")
	assert.Equal(t, map[string]string{"a.txt": seen}, f.marks(f.repo))
	assert.NotEqual(t, seen, workingOID(t, f.repo, "a.txt"))
	assert.Equal(t, "seen by the user\n", string(f.reviewed("a.txt").GetContent()))

	// The user looks at the first version while the file already has the second one.
	assert.Equal(t, testError{code: codeAborted, message: msgReviewFileChanged}, f.refusal(f.mark("a.txt", seen)))
	assert.Equal(t, map[string]string{"a.txt": seen}, f.marks(f.repo))

	// Git prunes an object that no ref holds.
	run(t, f.repo, "git", "prune", "--expire=now")
	pruned := f.reviewed("a.txt")
	assert.False(t, pruned.GetExists())
	assert.Empty(t, pruned.GetContent())

	unmarked := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, &leapmuxv1.MarkFileReviewedRequest{
		Path: filepath.Join(f.repo, "a.txt"),
	}), &leapmuxv1.MarkFileReviewedResponse{})
	assert.Nil(t, unmarked.GetMark())
	assert.Empty(t, f.marks(f.repo))
}

func TestMarkFileReviewed_MarksADeletedFile(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	oid := workingOID(t, f.repo, "a.txt")
	require.NoError(t, os.Remove(filepath.Join(f.repo, "a.txt")))
	assert.Equal(t, codeAborted, f.refusal(f.mark("a.txt", oid)).code)
	mark := decodeResponse(t, f.mark("a.txt", ""), &leapmuxv1.MarkFileReviewedResponse{}).GetMark()
	assert.Equal(t, "a.txt", mark.GetFilePath())
	assert.Empty(t, mark.GetReviewedBlobOid())
	assert.Equal(t, map[string]string{"a.txt": ""}, f.marks(f.repo))
	assert.False(t, f.reviewed("a.txt").GetExists())

	// The file is back, so the mark of the deletion no longer holds.
	writeRepoFile(t, f.repo, "a.txt", "back\n")
	assert.Equal(t, codeAborted, f.refusal(f.mark("a.txt", "")).code)
}

// Only a missing file is a deletion. Otherwise the mark of a file that Git cannot read would hold
// for each later content of it.
func TestMarkFileReviewed_RefusesAFileThatGitCannotRead(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	// A required filter that fails is a failure on every system, also for an administrator.
	run(t, f.repo, "git", "config", "filter.broken.clean", "exit 1")
	run(t, f.repo, "git", "config", "filter.broken.required", "true")
	writeRepoFile(t, f.repo, ".gitattributes", "*.bin filter=broken\n")
	writeRepoFile(t, f.repo, "new.bin", "secret\n")

	list := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, &leapmuxv1.ListGitBranchChangesRequest{Path: f.repo, BaseRef: "main"}), &leapmuxv1.ListGitBranchChangesResponse{})
	var file *leapmuxv1.GitBranchChange
	for _, change := range list.GetFiles() {
		if change.GetPath() == "new.bin" {
			file = change
		}
	}
	require.NotNil(t, file)
	assert.Empty(t, file.GetBlobOid())

	refusal := f.refusal(f.mark("new.bin", file.GetBlobOid()))
	assert.Equal(t, int32(codes.Internal), refusal.code)
	assert.Contains(t, refusal.message, "clean filter 'broken' failed", "the user needs the reason of Git")
	assert.Empty(t, f.marks(f.repo))
}

func TestReviewMarks_BelongToTheBranchAndNotToTheCheckout(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	writeRepoFile(t, f.repo, "dir/b.txt", "b\n")
	decodeResponse(t, f.mark("dir/b.txt", workingOID(t, f.repo, "dir/b.txt")), &leapmuxv1.MarkFileReviewedResponse{})
	want := map[string]string{"dir/b.txt": workingOID(t, f.repo, "dir/b.txt")}
	assert.Equal(t, want, f.marks(filepath.Join(f.repo, "dir")), "the path of a mark starts at the root of the checkout")

	run(t, f.repo, "git", "switch", "main")
	assert.Empty(t, f.marks(f.repo))
	// The same branch in a linked worktree has the same review.
	linked := filepath.Join(t.TempDir(), "linked")
	run(t, f.repo, "git", "worktree", "add", linked, "feat")
	assert.Equal(t, want, f.marks(linked))
	moved := filepath.Join(t.TempDir(), "moved")
	run(t, f.repo, "git", "worktree", "move", linked, moved)
	assert.Equal(t, want, f.marks(moved))
}

func TestReviewDraftComments_RoundTrip(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	save := func(comment *leapmuxv1.ReviewDraftComment) *testResponseWriter {
		return f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{Path: f.repo, Comment: comment})
	}
	list := func() []*leapmuxv1.ReviewDraftComment {
		return decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{Path: f.repo}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	}
	remove := func(ids ...string) *testResponseWriter {
		return f.call(leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, &leapmuxv1.DeleteReviewDraftCommentsRequest{Ids: ids})
	}
	draft := &leapmuxv1.ReviewDraftComment{
		FilePath: "a.txt", StartLine: 2, EndLine: 3, Side: leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW,
		QuotedHunk: "  indented\n\tand tabbed", Body: "Say why.",
	}
	first := decodeResponse(t, save(draft), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.NotEmpty(t, first.GetId())
	assert.Equal(t, f.now.UnixMilli(), first.GetCreatedAtMs())
	second := decodeResponse(t, save(draft), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.NotEqual(t, first.GetId(), second.GetId())

	first.Body, first.EndLine = "Say why, please.", 4
	changed := decodeResponse(t, save(first), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.EqualValues(t, 2, changed.GetRevision())
	first.Revision = 2
	assert.True(t, proto.Equal(first, changed))
	got := list()
	require.Len(t, got, 2)
	for _, comment := range got {
		if comment.GetId() == first.GetId() {
			assert.True(t, proto.Equal(first, comment))
		} else {
			assert.True(t, proto.Equal(second, comment))
		}
	}

	// A comment stays on its branch.
	run(t, f.repo, "git", "switch", "-c", "another")
	assert.Empty(t, list())
	assert.Equal(t, codeNotFound, f.refusal(save(first)).code)
	run(t, f.repo, "git", "switch", "feat")

	assert.Empty(t, remove().rejections(), "a request without an ID deletes nothing")
	assert.Len(t, list(), 2)
	assert.Empty(t, remove(first.GetId(), "unknown").rejections())
	assert.Len(t, list(), 1)
	assert.Empty(t, remove(first.GetId()).rejections())
	assert.Equal(t, codeNotFound, f.refusal(save(first)).code, "a deleted comment does not return")

	for name, change := range map[string]func(*leapmuxv1.ReviewDraftComment){
		"no file":          func(c *leapmuxv1.ReviewDraftComment) { c.FilePath = "" },
		"an absolute file": func(c *leapmuxv1.ReviewDraftComment) { c.FilePath = "/etc/hosts" },
		"a file outside":   func(c *leapmuxv1.ReviewDraftComment) { c.FilePath = "../other" },
		"line 0":           func(c *leapmuxv1.ReviewDraftComment) { c.StartLine = 0 },
		"lines in reverse": func(c *leapmuxv1.ReviewDraftComment) { c.EndLine = 1 },
		"no side":          func(c *leapmuxv1.ReviewDraftComment) { c.Side = 0 },
		"an unknown side":  func(c *leapmuxv1.ReviewDraftComment) { c.Side = 3 },
		"a blank text":     func(c *leapmuxv1.ReviewDraftComment) { c.Body = " \n" },
	} {
		invalid := proto.CloneOf(draft)
		change(invalid)
		assert.Equal(t, codeInvalidArgument, f.refusal(save(invalid)).code, name)
	}
	assert.Equal(t, codeInvalidArgument, f.refusal(save(nil)).code)
}

func (f *reviewFixture) draft(body string) *leapmuxv1.ReviewDraftComment {
	f.t.Helper()
	return decodeResponse(f.t, f.save(&leapmuxv1.ReviewDraftComment{
		FilePath: "a.txt", StartLine: 1, EndLine: 1, Side: leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, Body: body,
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
}

func (f *reviewFixture) save(comment *leapmuxv1.ReviewDraftComment) *testResponseWriter {
	return f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{Path: f.repo, Comment: comment})
}

func (f *reviewFixture) claim(agentID string, ids ...string) *testResponseWriter {
	return f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{Path: f.repo, AgentId: agentID, Ids: ids})
}

func (f *reviewFixture) claimed(agentID string, ids ...string) *leapmuxv1.ClaimReviewDraftCommentsResponse {
	f.t.Helper()
	return decodeResponse(f.t, f.claim(agentID, ids...), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
}

func (f *reviewFixture) release(claimID string) {
	f.t.Helper()
	assert.Empty(f.t, f.call(leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure, &leapmuxv1.ReleaseReviewDraftCommentsRequest{ClaimId: claimID}).rejections())
}

func (f *reviewFixture) remove(claimID string, ids ...string) *testResponseWriter {
	return f.call(leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, &leapmuxv1.DeleteReviewDraftCommentsRequest{Ids: ids, ClaimId: claimID})
}

var (
	reviewClaimed    = testError{code: int32(codes.Aborted), message: msgReviewClaimed}
	reviewDraftsGone = testError{code: int32(codes.Aborted), message: msgReviewDraftsGone}
)

func TestClaimReviewDraftComments_LetsOneClientSend(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	one, two, three := f.draft("one"), f.draft("two"), f.draft("three")
	claim := f.claimed("agent-1", two.GetId(), one.GetId(), one.GetId())
	assert.Equal(t, "feat", claim.GetBranch())
	require.Len(t, claim.GetComments(), 2, "the third comment is not part of the message")
	assert.ElementsMatch(t, []string{"one", "two"}, []string{claim.GetComments()[0].GetBody(), claim.GetComments()[1].GetBody()})

	// Another client gets nothing of the claim, whatever it sends and to whom.
	assert.Equal(t, reviewClaimed, f.refusal(f.claim("agent-1", one.GetId(), two.GetId())))
	assert.Equal(t, reviewClaimed, f.refusal(f.claim("agent-2", two.GetId(), three.GetId())))
	assert.Equal(t, reviewClaimed, f.refusal(f.remove("", one.GetId())))
	assert.Equal(t, reviewClaimed, f.refusal(f.remove("other", one.GetId())))
	edited := proto.CloneOf(one)
	edited.Body = "an edit that the sender would delete"
	assert.Equal(t, reviewClaimed, f.refusal(f.save(edited)))
	other := f.claimed("agent-2", three.GetId())
	f.release(other.GetClaimId())

	assert.Empty(t, f.remove(claim.GetClaimId(), one.GetId(), two.GetId()).rejections())
	assert.Equal(t, reviewDraftsGone, f.refusal(f.claim("agent-1", one.GetId(), two.GetId())), "a client with an old list sends nothing")
	assert.Equal(t, reviewDraftsGone, f.refusal(f.claim("agent-1", one.GetId(), three.GetId())))
	assert.Len(t, f.claimed("agent-1", three.GetId()).GetComments(), 1, "a refused claim holds nothing")
}

func TestClaimReviewDraftComments_LetsOneOfManyCallsWin(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	draft := f.draft("one")
	results := make([]*testResponseWriter, 8)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() { results[i] = f.claim("agent-1", draft.GetId()) })
	}
	wg.Wait()
	won := 0
	for _, w := range results {
		if len(w.rejections()) == 0 {
			won++
		} else {
			assert.Equal(t, reviewClaimed, f.refusal(w))
		}
	}
	assert.Equal(t, 1, won)
}

func TestClaimReviewDraftComments_GivesTheSameMessageTheSameInputIDs(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	one, two := f.draft("one"), f.draft("two")
	again := func(agentID string, ids ...string) []string {
		claim := f.claimed(agentID, ids...)
		f.release(claim.GetClaimId())
		return claim.GetInputIds()
	}
	first := again("agent-1", one.GetId(), two.GetId())
	assert.Len(t, first, 3)
	assert.NotEqual(t, first[0], first[1])
	for _, inputID := range first {
		assert.True(t, id.IsGenerated(inputID))
	}
	assert.Equal(t, first, again("agent-1", two.GetId(), one.GetId()), "a retry, also from another device")
	assert.NotEqual(t, first, again("agent-2", one.GetId(), two.GetId()))
	assert.NotEqual(t, first, again("agent-1", one.GetId()))
	two.Body = "two, please"
	decodeResponse(t, f.save(two), &leapmuxv1.SaveReviewDraftCommentResponse{})
	assert.NotEqual(t, first, again("agent-1", one.GetId(), two.GetId()), "another text is another message")
}

func TestClaimReviewDraftComments_EndsByItself(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	draft := f.draft("one")
	lost := f.claimed("agent-1", draft.GetId())
	f.clock.Set(f.now.Add(reviewClaimDuration - time.Millisecond)).MustWait(t.Context())
	assert.Equal(t, reviewClaimed, f.refusal(f.claim("agent-1", draft.GetId())))
	f.clock.Set(f.now.Add(reviewClaimDuration)).MustWait(t.Context())
	present := f.claimed("agent-1", draft.GetId())
	assert.Equal(t, lost.GetInputIds(), present.GetInputIds(), "the queue of the agent recognizes the lost message")
	assert.Equal(t, reviewClaimed, f.refusal(f.remove(lost.GetClaimId(), draft.GetId())), "the old claim has no right any more")
	f.release(lost.GetClaimId())
	assert.Equal(t, reviewClaimed, f.refusal(f.claim("agent-1", draft.GetId())), "the end of the old claim keeps the present one")
	assert.Empty(t, f.remove(present.GetClaimId(), draft.GetId()).rejections())
}

// The claims are only in memory, so a restart of the Worker forgets them.
func TestClaimReviewDraftComments_AfterARestart(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	one, two := f.draft("one"), f.draft("two")
	before := f.claimed("agent-1", one.GetId(), two.GetId())
	restart := func() {
		f.svc.reviewClaims.mu.Lock()
		defer f.svc.reviewClaims.mu.Unlock()
		f.svc.reviewClaims.held = nil
	}
	restart()
	after := f.claimed("agent-1", one.GetId(), two.GetId())
	assert.Equal(t, before.GetInputIds(), after.GetInputIds(), "the queue of the agent recognizes the message")
	restart()
	assert.Empty(t, f.remove(before.GetClaimId(), one.GetId()).rejections(), "nobody holds the comment")
	f.claimed("agent-2", two.GetId())
	assert.Equal(t, reviewClaimed, f.refusal(f.remove(before.GetClaimId(), two.GetId())))
}

// If a claim expires and another device edits the draft before the original sender deletes it,
// expected_revisions prevents the delayed delete from wiping out the newer revision.
func TestDeleteReviewDraftComments_PreservesEditedDraftAfterClaimExpiry(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	one, two := f.draft("one"), f.draft("two")
	assert.EqualValues(t, 1, one.GetRevision())
	assert.EqualValues(t, 1, two.GetRevision())

	claim := f.claimed("agent-1", one.GetId(), two.GetId())
	// Let the claim expire, then edit `one` to revision 2 while leaving `two` at revision 1.
	f.clock.Set(f.now.Add(reviewClaimDuration)).MustWait(t.Context())
	edited := proto.CloneOf(one)
	edited.Body = "edited after claim expiry"
	saved := decodeResponse(t, f.save(edited), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.EqualValues(t, 2, saved.GetRevision())

	delResp := f.call(leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, &leapmuxv1.DeleteReviewDraftCommentsRequest{
		Ids:               []string{one.GetId(), two.GetId()},
		ClaimId:           claim.GetClaimId(),
		ExpectedRevisions: map[string]int64{one.GetId(): 1, two.GetId(): 1},
	})
	require.Empty(t, delResp.rejections())

	remaining := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{Path: f.repo}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	require.Len(t, remaining, 1)
	assert.Equal(t, one.GetId(), remaining[0].GetId())
	assert.Equal(t, "edited after claim expiry", remaining[0].GetBody())
	assert.EqualValues(t, 2, remaining[0].GetRevision())
}

func TestClaimReviewDraftComments_Refusals(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	draft := f.draft("one")
	assert.Equal(t, codeInvalidArgument, f.refusal(f.claim("agent-1")).code)
	assert.Equal(t, codeInvalidArgument, f.refusal(f.claim("", draft.GetId())).code)
	run(t, f.repo, "git", "switch", "-c", "another")
	assert.Equal(t, reviewDraftsGone, f.refusal(f.claim("agent-1", draft.GetId())), "a comment stays on its branch")
	run(t, f.repo, "git", "switch", "--detach")
	assert.Equal(t, testError{code: codeFailedPrecondition, message: msgReviewDetachedHead}, f.refusal(f.claim("agent-1", draft.GetId())))
}

// reviewSignals subscribes caller to the events of the Worker, and collects the branches whose
// review changed.
func (f *reviewFixture) reviewSignals(caller channel.Caller) <-chan string {
	f.t.Helper()
	// The app compares the signal with the branch that it lists.
	listed := decodeResponse(f.t, f.call(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, &leapmuxv1.ListGitBranchChangesRequest{Path: f.repo}), &leapmuxv1.ListGitBranchChangesResponse{})
	booted, signals := make(chan struct{}), make(chan string, 16)
	writer := &syncBroadcastInspectWriter{testResponseWriter: newTestWriter(), onStream: func(frame *leapmuxv1.InnerStreamMessage) {
		var event leapmuxv1.WorkerPrivateEvent
		if frame.GetEnd() || proto.Unmarshal(frame.GetPayload(), &event) != nil {
			return
		}
		if event.GetStateUpdate().GetBootstrapComplete() != nil {
			close(booted)
		}
		if changed := event.GetStateUpdate().GetReviewChanged(); changed != nil {
			assert.Equal(f.t, listed.GetRepoRoot(), changed.GetRepoRoot())
			signals <- changed.GetBranch()
		}
	}}
	payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{})
	require.NoError(f.t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.d.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, Payload: payload}, writer)
	}()
	f.t.Cleanup(func() { cancel(); <-done })
	testutil.Receive(f.t, booted, "the bootstrap")
	return signals
}

func TestReviewChanged_ReachesEachAppAfterEachWrite(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	owner := channel.LocalAgentCaller(userid.MustNew("user-1"))
	apps := []<-chan string{f.reviewSignals(owner), f.reviewSignals(owner)}
	agent := f.reviewSignals(agentTabCaller("agent-1"))
	expect := func(write, branch string) {
		t.Helper()
		for _, app := range apps {
			assert.Equal(t, branch, testutil.Receive(t, app, "the signal of "+write))
		}
	}
	oid := workingOID(t, f.repo, "a.txt")
	decodeResponse(t, f.mark("a.txt", oid), &leapmuxv1.MarkFileReviewedResponse{})
	expect("mark", "feat")
	f.call(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, &leapmuxv1.MarkFileReviewedRequest{Path: filepath.Join(f.repo, "a.txt")})
	expect("unmark", "feat")
	draft := f.draft("one")
	expect("save", "feat")
	draft.Body = "other"
	f.save(draft)
	expect("change", "feat")
	claim := f.claimed("agent-1", draft.GetId())
	run(t, f.repo, "git", "switch", "-c", "another")
	f.remove(claim.GetClaimId(), draft.GetId())
	expect("delete, from the branch of the comment", "feat")
	f.remove("", draft.GetId())
	f.mark("a.txt", "another content")

	// Nothing follows for the last two calls, which changed nothing. The next change proves it.
	f.draft("two")
	expect("save", "another")
	for _, app := range apps {
		assert.Empty(t, app)
	}
	assert.Empty(t, agent, "the review of the user wakes no agent")
}

func TestReview_NeedsABranch(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	oid := workingOID(t, f.repo, "a.txt")
	comment := &leapmuxv1.ReviewDraftComment{FilePath: "a.txt", StartLine: 1, EndLine: 1, Side: leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, Body: "x"}
	saved := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{Path: f.repo, Comment: comment}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	run(t, f.repo, "git", "switch", "--detach")

	detached := testError{code: codeFailedPrecondition, message: "Check out a branch to review it."}
	assert.Equal(t, detached, f.refusal(f.mark("a.txt", oid)))
	assert.Equal(t, detached, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{Path: f.repo, Comment: comment})))
	assert.Empty(t, f.marks(f.repo))
	assert.False(t, f.reviewed("a.txt").GetExists())
	assert.Empty(t, f.call(leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, &leapmuxv1.DeleteReviewDraftCommentsRequest{Ids: []string{saved.GetId()}}).rejections())
	run(t, f.repo, "git", "switch", "feat")
	comments := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{Path: f.repo}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	assert.Empty(t, comments)
}

func TestReview_RefusesEachWriteOfAnAgent(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	oid := workingOID(t, f.repo, "a.txt")
	decodeResponse(t, f.mark("a.txt", oid), &leapmuxv1.MarkFileReviewedResponse{})
	for procedure, request := range map[string]proto.Message{
		leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure: &leapmuxv1.MarkFileReviewedRequest{Path: filepath.Join(f.repo, "a.txt")},
		leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure: &leapmuxv1.SaveReviewDraftCommentRequest{Path: f.repo, Comment: &leapmuxv1.ReviewDraftComment{
			FilePath: "a.txt", StartLine: 1, EndLine: 1, Side: leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, Body: "x",
		}},
		leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure:   &leapmuxv1.ClaimReviewDraftCommentsRequest{Path: f.repo, Ids: []string{"draft-1"}, AgentId: "agent-2"},
		leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure: &leapmuxv1.ReleaseReviewDraftCommentsRequest{ClaimId: "claim-1"},
		leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure:  &leapmuxv1.DeleteReviewDraftCommentsRequest{},
	} {
		w := newTestWriter()
		dispatchWithCaller(f.d, agentTabCaller("agent-1"), procedure, request, w)
		assert.Equal(t, testError{code: codePermissionDenied, message: msgReviewByAgent}, f.refusal(w), procedure)
	}
	// An agent can read the review.
	w := newTestWriter()
	dispatchWithCaller(f.d, agentTabCaller("agent-1"), leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, &leapmuxv1.ListReviewMarksRequest{Path: f.repo}, w)
	assert.Len(t, decodeResponse(t, w, &leapmuxv1.ListReviewMarksResponse{}).GetMarks(), 1)
}
