package cmd

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/reviewmessage"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	oldSide = leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD
	newSide = leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW
)

// reviewWorker is a Worker with one checkout. The blob ID of a content is "oid:" and the content, so
// a test reads which content a call meant.
type reviewWorker struct {
	mu sync.Mutex
	// root is the root of the checkout, as Git writes it: /repo, or C:/src for a Worker on Windows.
	root string
	// working holds the files of the checkout, and base those of the merge base.
	working, base map[string]string
	// marks holds the content that the user viewed. nil is a viewed deletion.
	marks map[string]*string
	// lostBlobs are the viewed files whose content Git removed.
	lostBlobs map[string]bool
	comments  []*leapmuxv1.ReviewDraftComment
	// truncated and noBase change the answer of ListGitBranchChanges.
	truncated, noBase bool
	// detached reports a checkout without a branch.
	detached bool
	// readLimit cuts each read of a file.
	readLimit int
	// callerIsAgent refuses each change, as the Worker does for an agent.
	callerIsAgent bool
	// failDelete fails each deletion.
	failDelete bool
	// claims holds the ID of the claim of each comment that a client sends now, by the ID of the comment.
	claims map[string]string
	// queue holds the inputs that wait, accepted those that the agent read, and gone those that
	// somebody removed. steerErr fails a steer.
	queue, accepted, gone map[string]string
	steerErr              codes.Code
	steerRemoves          bool
	// steerState is the state that a steer leaves in the queue. UNSPECIFIED gives the message to the agent.
	steerState leapmuxv1.AgentInputState
	// inputErr refuses each input. failInputAt fails the Nth (1-based) enqueue call.
	// loseInputAnswers is how many inputs the Worker stores and loses the
	// answer of, and onInput runs before each input.
	inputErr         codes.Code
	failInputAt      int
	inputAttempts    int
	loseInputAnswers int
	onInput          func()
	onMark           func(path string)
	// editsAfterList changes files after the next list of the branch.
	editsAfterList map[string]string

	calls           []string
	marked          []*leapmuxv1.MarkFileReviewedRequest
	baseRefs        []string
	texts           []string
	sentAttachments [][]*leapmuxv1.Attachment
}

func newReviewWorker() *reviewWorker {
	return &reviewWorker{
		root: "/repo", working: map[string]string{}, base: map[string]string{}, marks: map[string]*string{}, lostBlobs: map[string]bool{},
		claims: map[string]string{}, queue: map[string]string{}, accepted: map[string]string{}, gone: map[string]string{}, readLimit: 1 << 20,
	}
}

func blobOID(content string) string { return "oid:" + content }

func (w *reviewWorker) called(procedure string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return countOf(w.calls, procedure)
}

func (w *reviewWorker) changedFiles() []*leapmuxv1.GitBranchChange {
	var files []*leapmuxv1.GitBranchChange
	for path, content := range w.working {
		if before, existed := w.base[path]; !existed {
			files = append(files, &leapmuxv1.GitBranchChange{Path: path, Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_ADDED, LinesAdded: int32(strings.Count(content, "\n")), BlobOid: blobOID(content)})
		} else if before != content {
			files = append(files, &leapmuxv1.GitBranchChange{Path: path, Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED, LinesAdded: int32(strings.Count(content, "\n")), LinesDeleted: int32(strings.Count(before, "\n")), BlobOid: blobOID(content)})
		}
	}
	for path, before := range w.base {
		if _, exists := w.working[path]; !exists {
			files = append(files, &leapmuxv1.GitBranchChange{Path: path, Status: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_DELETED, LinesDeleted: int32(strings.Count(before, "\n"))})
		}
	}
	slices.SortFunc(files, func(a, b *leapmuxv1.GitBranchChange) int { return strings.Compare(a.GetPath(), b.GetPath()) })
	return files
}

func (w *reviewWorker) page(content string, offset int64) []byte {
	rest := content[min(int(offset), len(content)):]
	return []byte(rest[:min(len(rest), w.readLimit)])
}

func (w *reviewWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, req.GetMethod())
	fail := func(code codes.Code, message string) { _ = rw.SendError(int32(code), message) }
	decode := func(in proto.Message) { _ = proto.Unmarshal(req.GetPayload(), in) }
	relative := func(path string) string { return strings.TrimPrefix(path, w.root+"/") }
	refused := func() bool {
		if w.callerIsAgent {
			fail(codes.PermissionDenied, "an agent can read the review of the user, but it cannot change it")
		}
		return w.callerIsAgent
	}
	// claimed refuses a call when a claim other than claimID holds one of the comments.
	claimed := func(claimID string, comments []string) bool {
		held := slices.ContainsFunc(comments, func(comment string) bool { return w.claims[comment] != "" && w.claims[comment] != claimID })
		if held {
			fail(codes.Aborted, "Another device or command sends these comments now.")
		}
		return held
	}
	release := func(claimID string) {
		maps.DeleteFunc(w.claims, func(_, claim string) bool { return claim == claimID })
	}
	branch := "feat/pkce"
	if w.detached {
		branch = ""
	}
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure:
		var in leapmuxv1.GetGitInfoRequest
		decode(&in)
		if !strings.HasPrefix(slashWorkerPath(in.GetPath()), w.root) && in.GetPath() != "/link" {
			writeProtoResponse(rw, &leapmuxv1.GetGitInfoResponse{})
			return
		}
		writeProtoResponse(rw, &leapmuxv1.GetGitInfoResponse{IsGitRepo: true, CheckoutRoot: w.root, CurrentBranch: "feat/pkce", AttachedBranch: branch})
	case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
		var in leapmuxv1.StatFileRequest
		decode(&in)
		// /link is a symbolic link to the checkout. The directory gone of the checkout does not exist.
		path := strings.Replace(in.GetPath(), "/link", w.root, 1)
		if strings.HasPrefix(path, w.root+"/gone") {
			fail(codes.NotFound, "no such file")
			return
		}
		if isWindowsWorkerPath(path) {
			if strings.HasSuffix(path, ":") {
				fail(codes.InvalidArgument, "path must be absolute") // C: is the current folder of the drive.
				return
			}
			path = strings.ReplaceAll(path, "/", `\`)
		}
		writeProtoResponse(rw, &leapmuxv1.StatFileResponse{CanonicalPath: path})
	case leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure:
		var in leapmuxv1.ListGitBranchChangesRequest
		decode(&in)
		w.baseRefs = append(w.baseRefs, in.GetBaseRef())
		if w.noBase {
			fail(codes.NotFound, "The base branch does not exist.")
			return
		}
		base := in.GetBaseRef()
		if base == "" {
			base = "main"
		}
		writeProtoResponse(rw, &leapmuxv1.ListGitBranchChangesResponse{RepoRoot: w.root, Branch: branch, BaseRef: base, MergeBaseOid: "abc", Files: w.changedFiles(), Truncated: w.truncated})
		maps.Copy(w.working, w.editsAfterList)
	case leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure:
		resp := &leapmuxv1.ListReviewMarksResponse{}
		for path, content := range w.marks {
			mark := &leapmuxv1.ReviewMark{FilePath: path}
			if content != nil {
				mark.ReviewedBlobOid = blobOID(*content)
			}
			resp.Marks = append(resp.Marks, mark)
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure:
		in := &leapmuxv1.MarkFileReviewedRequest{}
		decode(in)
		if onMark := w.onMark; onMark != nil {
			w.mu.Unlock()
			onMark(in.GetPath())
			w.mu.Lock()
		}
		if refused() {
			return
		}
		if content, exists := w.working[relative(in.GetPath())]; in.GetReviewed() && exists && blobOID(content) != in.GetExpectedBlobOid() {
			fail(codes.Aborted, "The file changed after you opened it. Look at it again.")
			return
		}
		w.marked = append(w.marked, in)
		writeProtoResponse(rw, &leapmuxv1.MarkFileReviewedResponse{})
	case leapmuxv1connect.WorkerFileServiceReadFileProcedure:
		var in leapmuxv1.ReadFileRequest
		decode(&in)
		content, exists := w.working[relative(in.GetPath())]
		if !exists {
			fail(codes.NotFound, "file not found")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ReadFileResponse{Content: w.page(content, in.GetOffset()), TotalSize: int64(len(content))})
	case leapmuxv1connect.WorkerGitServiceReadGitFileProcedure:
		var in leapmuxv1.ReadGitFileRequest
		decode(&in)
		path := relative(in.GetPath())
		content, exists := w.base[path]
		if in.GetRef() == leapmuxv1.GitFileRef_GIT_FILE_REF_REVIEWED {
			exists = w.marks[path] != nil && !w.lostBlobs[path]
			if exists {
				content = *w.marks[path]
			}
		} else {
			w.baseRefs = append(w.baseRefs, in.GetBaseRef())
		}
		if !exists {
			writeProtoResponse(rw, &leapmuxv1.ReadGitFileResponse{})
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ReadGitFileResponse{Exists: true, Content: w.page(content, in.GetOffset()), TotalSize: int64(len(content)), BlobOid: blobOID(content)})
	case leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListReviewDraftCommentsResponse{Comments: w.comments})
	case leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure:
		var in leapmuxv1.SaveReviewDraftCommentRequest
		decode(&in)
		if refused() {
			return
		}
		comment := in.GetComment()
		comment.Id = fmt.Sprintf("comment-%d", len(w.comments)+1)
		comment.RepoRoot = w.root
		comment.BranchName = branch
		comment.CreatedAtMs = 1000
		w.comments = append(w.comments, comment)
		writeProtoResponse(rw, &leapmuxv1.SaveReviewDraftCommentResponse{Comment: comment})
	case leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure:
		var in leapmuxv1.ClaimReviewDraftCommentsRequest
		decode(&in)
		if refused() || claimed("", in.GetIds()) {
			return
		}
		resp := &leapmuxv1.ClaimReviewDraftCommentsResponse{ClaimId: id.Generate()}
		for _, comment := range in.GetIds() {
			w.claims[comment] = resp.GetClaimId()
		}
		parts := []string{in.GetAgentId(), fmt.Sprint(in.GetPartIndex()), fmt.Sprint(in.GetPartCount())}
		for _, comment := range w.comments {
			if slices.Contains(in.GetIds(), comment.GetId()) {
				resp.Comments = append(resp.Comments, comment)
				parts = append(parts, comment.GetId(), comment.GetBody())
			}
		}
		for i := range 3 {
			resp.InputIds = append(resp.InputIds, id.Derive("test", append(slices.Clone(parts), fmt.Sprint(i))...))
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure:
		var in leapmuxv1.ReleaseReviewDraftCommentsRequest
		decode(&in)
		release(in.GetClaimId())
		writeProtoResponse(rw, &leapmuxv1.ReleaseReviewDraftCommentsResponse{})
	case leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure:
		var in leapmuxv1.DeleteReviewDraftCommentsRequest
		decode(&in)
		if refused() {
			return
		}
		if w.failDelete {
			fail(codes.Internal, "failed to delete the draft comments")
			return
		}
		if claimed(in.GetClaimId(), in.GetIds()) {
			return
		}
		release(in.GetClaimId())
		w.comments = slices.DeleteFunc(w.comments, func(c *leapmuxv1.ReviewDraftComment) bool { return slices.Contains(in.GetIds(), c.GetId()) })
		writeProtoResponse(rw, &leapmuxv1.DeleteReviewDraftCommentsResponse{})
	case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
		var in leapmuxv1.EnqueueAgentInputRequest
		decode(&in)
		inputID := in.GetInputId()
		if w.onInput != nil {
			w.onInput()
		}
		w.inputAttempts++
		if _, done := w.accepted[inputID]; done {
			writeProtoResponse(rw, &leapmuxv1.EnqueueAgentInputResponse{AcceptedSeq: 7})
			return
		}
		if w.inputErr != codes.OK && (w.failInputAt == 0 || w.inputAttempts == w.failInputAt) {
			fail(w.inputErr, "the agent does not run")
			return
		}
		if _, removed := w.gone[inputID]; !removed {
			if _, waits := w.queue[inputID]; !waits {
				w.texts = append(w.texts, in.GetText())
				w.sentAttachments = append(w.sentAttachments, in.GetAttachments())
			}
			w.queue[inputID] = in.GetText()
		}
		if w.loseInputAnswers > 0 {
			w.loseInputAnswers--
			fail(codes.Unavailable, "the connection ended")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.EnqueueAgentInputResponse{Snapshot: w.snapshot()})
	case leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure:
		var in leapmuxv1.SteerQueuedAgentInputRequest
		decode(&in)
		if w.steerRemoves {
			delete(w.queue, in.GetInputId())
		}
		if w.steerErr != codes.OK {
			fail(w.steerErr, "the agent takes no message during a turn")
			return
		}
		if w.steerState != leapmuxv1.AgentInputState_AGENT_INPUT_STATE_UNSPECIFIED {
			snapshot := w.snapshot()
			for _, item := range snapshot.GetItems() {
				item.State, item.Error = w.steerState, "the agent did not confirm it"
			}
			writeProtoResponse(rw, &leapmuxv1.SteerQueuedAgentInputResponse{Snapshot: snapshot})
			return
		}
		w.accepted[in.GetInputId()] = w.queue[in.GetInputId()]
		delete(w.queue, in.GetInputId())
		writeProtoResponse(rw, &leapmuxv1.SteerQueuedAgentInputResponse{Snapshot: w.snapshot()})
	case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListAgentInputQueueResponse{Snapshot: w.snapshot()})
	default:
		fail(codes.Unimplemented, "unexpected method: "+req.GetMethod())
	}
}

func (w *reviewWorker) snapshot() *leapmuxv1.AgentInputQueueSnapshot {
	snapshot := &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
	for inputID, text := range w.queue {
		snapshot.Items = append(snapshot.Items, &leapmuxv1.QueuedAgentInput{Id: inputID, Text: text, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED})
	}
	return snapshot
}

// startReviewWorker serves w to a process in a tab. reviewAgent is the agent that receives a
// review.
func startReviewWorker(t *testing.T, w *reviewWorker) {
	t.Helper()
	startAgentWorker(t, reviewAgent, w)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
}

var reviewAgent = fullTestID("ag-1")

func runReview(t *testing.T, args ...string) cliOutcome {
	t.Helper()
	return runControl(t, append([]string{"git", "review"}, append(args, "--dir", "/repo")...)...)
}

func TestGitReviewStatus_GivesTheStateAndTheUnreviewedLines(t *testing.T) {
	w := newReviewWorker()
	w.base = map[string]string{"gone.go": "x\ny\n", "gone-viewed.go": "x\n", "mod.go": "a\n", "same.go": "same\n"}
	w.working = map[string]string{"mod.go": "a\nb\nc\n", "new.go": "1\n2\n", "seen.go": "s\n", "same.go": "same\n"}
	w.marks = map[string]*string{"mod.go": new("a\nb\n"), "seen.go": new("s\n"), "gone-viewed.go": nil}
	startReviewWorker(t, w)

	data := runReview(t, "status").Data(t)
	assert.Equal(t, "feat/pkce", data["branch"])
	assert.Equal(t, "main", data["base"])
	assert.Equal(t, "abc", data["merge_base"])
	states := map[string]any{}
	var order []string
	for _, row := range data["files"].([]any) {
		file := row.(map[string]any)
		order = append(order, file["path"].(string))
		states[file["path"].(string)] = file["viewed"]
	}
	assert.Equal(t, map[string]any{"gone.go": "no", "gone-viewed.go": "viewed", "mod.go": "changed", "new.go": "no", "seen.go": "viewed"}, states)
	assert.True(t, slices.IsSorted(order), "%v", order)
	assert.EqualValues(t, 2+(3+1)+2, data["unreviewed_lines"], "the files that are not viewed: gone.go, mod.go, and new.go")
	assert.NotContains(t, data, "truncated")

	text := runControlText(t, "git", "review", "status", "--dir", "/repo")
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	assert.Regexp(t, `(?s)branch: +feat/pkce\nbase: +main\n.*files:\n +PATH +STATUS +ADDED +DELETED +VIEWED\n.*unreviewed_lines: 8\n`, text.Stdout)
	assert.Empty(t, text.Stderr)
}

func TestGitReviewStatus_SaysThatTheWorkerCutTheListAndPassesTheBase(t *testing.T) {
	w := newReviewWorker()
	w.working = map[string]string{"new.go": "1\n"}
	w.truncated = true
	startReviewWorker(t, w)
	out := runReview(t, "status", "--base", "release/1.4")
	data := out.Data(t)
	assert.Equal(t, true, data["truncated"])
	assert.Equal(t, "release/1.4", data["base"])
	assert.Contains(t, out.Stderr, "not complete")
	assert.Equal(t, []string{"release/1.4"}, w.baseRefs)
}

func TestGitReviewStatus_AnswersForAnEmptyBranch(t *testing.T) {
	startReviewWorker(t, newReviewWorker())
	data := runReview(t, "status").Data(t)
	assert.Equal(t, []any{}, data["files"])
	assert.EqualValues(t, 0, data["unreviewed_lines"])
}

func TestGitReviewMark_SendsTheContentThatTheFileHasNow(t *testing.T) {
	w := newReviewWorker()
	w.base = map[string]string{"gone/old.go": "x\n"}
	w.working = map[string]string{"src/a.go": "a\n", "src/b.go": "b\n", "c.go": "c\n"}
	startReviewWorker(t, w)

	// A relative path starts at --dir, and an absolute path can pass a symbolic link or a
	// directory that the branch deleted.
	data := runControl(t, "git", "review", "mark", "a.go", "../src/b.go", "/link/c.go", "/repo/gone/old.go", "--dir", "/repo/src").Data(t)
	assert.Equal(t, []any{
		map[string]any{"path": "src/a.go", "viewed": true},
		map[string]any{"path": "src/b.go", "viewed": true},
		map[string]any{"path": "c.go", "viewed": true},
		map[string]any{"path": "gone/old.go", "viewed": true},
	}, data["files"])
	var sent []string
	for _, request := range w.marked {
		assert.True(t, request.GetReviewed())
		sent = append(sent, request.GetPath()+" "+request.GetExpectedBlobOid())
	}
	assert.ElementsMatch(t, []string{"/repo/src/a.go oid:a\n", "/repo/src/b.go oid:b\n", "/repo/c.go oid:c\n", "/repo/gone/old.go "}, sent, "a deleted file has no blob")
}

func TestGitReviewMark_FansOutConcurrentlyAndPreservesOrder(t *testing.T) {
	t.Run("mark", func(t *testing.T) {
		w := newReviewWorker()
		total := detailFanoutLimit + 2
		args := make([]string, 0, total+1)
		args = append(args, "mark")
		expected := make([]any, 0, total)
		for i := range total {
			name := fmt.Sprintf("f%02d.go", i)
			w.working[name] = fmt.Sprintf("content-%d\n", i)
			args = append(args, name)
			expected = append(expected, map[string]any{"path": name, "viewed": true})
		}

		var inFlight, maxInFlight atomic.Int32
		secondEntered := make(chan struct{})
		var closeOnce sync.Once
		waitCtx := testutil.DeadlineContext(t)
		w.onMark = func(string) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)
			if cur >= 2 {
				closeOnce.Do(func() { close(secondEntered) })
			}
			// Every call waits for a second one, so concurrent calls always meet. Sequential calls
			// never do, and then the end of the context releases them.
			select {
			case <-secondEntered:
			case <-waitCtx.Done():
			}
		}
		startReviewWorker(t, w)

		data := runReview(t, args...).Data(t)
		assert.GreaterOrEqual(t, int(maxInFlight.Load()), 2, "mark should fan out RPCs concurrently")
		assert.LessOrEqual(t, int(maxInFlight.Load()), detailFanoutLimit, "mark fanout must stay capped at detailFanoutLimit")
		assert.Equal(t, expected, data["files"], "output order must match CLI argument order")
	})

	t.Run("unmark_partial_failure_preserves_first_error_order", func(t *testing.T) {
		w := newReviewWorker()
		w.working["ok.go"] = "ok\n"
		startReviewWorker(t, w)

		// Both "../bad1.go" (InvalidArgument) and "missing" work with concurrent unmark;
		// verify failure order and exit code always reflect CLI argument order.
		out := runReview(t, "unmark", "../outside.go", "ok.go", ".")
		assert.Equal(t, cli.ExitUsage, out.Code)
		assert.Contains(t, out.Stdout, `"path":"ok.go"`)
		idxFirst := strings.Index(out.Stderr, "../outside.go")
		idxSecond := strings.Index(out.Stderr, ". is not a file")
		require.GreaterOrEqual(t, idxFirst, 0)
		require.Greater(t, idxSecond, idxFirst)
	})
}

func TestGitReviewMark_GoesOnAfterAFailure(t *testing.T) {
	w := newReviewWorker()
	w.base = map[string]string{"same.go": "s\n"}
	w.working = map[string]string{"a.go": "a\n", "same.go": "s\n"}
	startReviewWorker(t, w)

	out := runReview(t, "mark", "same.go", "../outside.go", "a.go")
	assert.Equal(t, cli.ExitNotFound, out.Code, "the exit status of the first failure")
	assert.Contains(t, out.Stdout, `"path":"a.go"`)
	assert.Contains(t, out.Stderr, "same.go has no change since main")
	assert.Contains(t, out.Stderr, "../outside.go is not a file in the checkout /repo")
	assert.Len(t, w.marked, 1)

	out = runReview(t, "mark", "same.go", ".")
	f := out.requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "same.go has no change since main", f.Message)
	assert.Contains(t, out.Stderr, ". is not a file in the checkout /repo", "every failure prints, also when every path fails")

	w.truncated = true
	f = runReview(t, "mark", "far.go").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Message, "the branch has more of them")
}

// The mark holds for the content that the command listed, and never for a later one.
func TestGitReviewMark_RefusesAFileThatChangesAfterTheList(t *testing.T) {
	w := newReviewWorker()
	w.working = map[string]string{"a.go": "a\n", "b.go": "b\n"}
	w.editsAfterList = map[string]string{"a.go": "a\nan agent wrote this\n"}
	startReviewWorker(t, w)
	out := runReview(t, "mark", "a.go", "b.go")
	assert.Equal(t, cli.ExitCode(cli.CodeConflict), out.Code)
	assert.Contains(t, out.Stderr, "changed after you opened it")
	assert.Contains(t, out.Stdout, `"path":"b.go"`)
	require.Len(t, w.marked, 1)
	assert.Equal(t, "/repo/b.go", w.marked[0].GetPath())
}

func TestGitReviewUnmark_NeedsNoChangeOnTheBranch(t *testing.T) {
	w := newReviewWorker()
	w.noBase = true
	startReviewWorker(t, w)
	data := runReview(t, "unmark", "a.go").Data(t)
	assert.Equal(t, []any{map[string]any{"path": "a.go", "viewed": false}}, data["files"])
	require.Len(t, w.marked, 1)
	assert.False(t, w.marked[0].GetReviewed())
	assert.Equal(t, "/repo/a.go", w.marked[0].GetPath())
	assert.Zero(t, w.called(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure))
}

func TestGitReview_NeedsACheckout(t *testing.T) {
	startReviewWorker(t, newReviewWorker())
	f := runControl(t, "git", "review", "unmark", "a.go", "--dir", "/elsewhere").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "/elsewhere is not in a Git checkout", f.Message)
}

// The Worker refuses an agent, and the CLI only states the reason. A path of the command line must
// not change the answer.
func TestGitReview_AnAgentReadsButDoesNotChange(t *testing.T) {
	w := newReviewWorker()
	w.callerIsAgent = true
	w.working = map[string]string{"a.go": "a\n", "b.go": "b\n"}
	w.marks = map[string]*string{"a.go": new("old\n")}
	w.comments = []*leapmuxv1.ReviewDraftComment{makeCLIDiffComment("comment-1", "a.go", 1, 1, newSide, "", "Why?")}
	startReviewWorker(t, w)
	for _, args := range [][]string{
		{"mark", "a.go", "b.go"}, {"unmark", "a.go", "b.go"}, {"comment", "create", "a.go:1", "Why?"},
		{"comment", "delete", "comment-1"}, {"send", reviewAgent},
	} {
		out := runReview(t, args...)
		f := out.requireFailure(t, cli.CodePermissionDenied)
		assert.Equal(t, "An agent cannot change the review of the user, because it states what the user read.", f.Message, "%v", args)
		require.Len(t, f.Hints, 1)
		assert.Contains(t, f.Hints[0], "leapmux git review status")
		assert.Equal(t, 1, strings.Count(out.Stderr, "An agent cannot change"), "the refusal prints once")
	}
	assert.Empty(t, w.texts, "nothing leaves")
	assert.Len(t, w.comments, 1)

	runReview(t, "status").Data(t)
	runReview(t, "comment", "list").Data(t)
	assert.Len(t, runReview(t, "diff").Data(t)["files"], 1)
}

// Outside a tab, the caller is the user. A refusal then has another reason, such as a token without
// the permission, so its own text must show.
func TestGitReview_KeepsTheReasonOfARefusalOutsideATab(t *testing.T) {
	w := newReviewWorker()
	w.callerIsAgent = true
	harness := startHubChannelHarness(t, &recordingHub{workers: workerRows("worker-A")}, w)
	harness.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, channel.Registration{}, w.DispatchWith)
	f := runControl(t, "git", "review", "unmark", "a.go", "--dir", "/repo", "--worker", "id:worker-A", "--hub", harness.url).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, f.Message, "it cannot change it")
}

func TestGitReviewDiff_ComparesTheViewedVersionWithTheFile(t *testing.T) {
	w := newReviewWorker()
	w.base = map[string]string{"back.go": "base\n", "deleted.go": "x\n", "restored.go": "x\n"}
	w.working = map[string]string{"back.go": "base\n", "changed.go": "a\nB\n", "same.go": "s\n", "restored.go": "y\n", "unmarked.go": "u\n"}
	w.marks = map[string]*string{
		"back.go": new("mine\n"), "changed.go": new("a\nb\n"), "same.go": new("s\n"), "deleted.go": new("x\n"), "restored.go": nil,
	}
	startReviewWorker(t, w)

	diffs := map[string]string{}
	for _, row := range runReview(t, "diff").Data(t)["files"].([]any) {
		file := row.(map[string]any)
		diffs[file["path"].(string)] = file["diff"].(string)
	}
	assert.Equal(t, map[string]string{
		"back.go":     "--- a/back.go\n+++ b/back.go\n@@ -1 +1 @@\n-mine\n+base\n",
		"changed.go":  "--- a/changed.go\n+++ b/changed.go\n@@ -1,2 +1,2 @@\n a\n-b\n+B\n",
		"deleted.go":  "--- a/deleted.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n",
		"restored.go": "--- /dev/null\n+++ b/restored.go\n@@ -0,0 +1 @@\n+y\n",
	}, diffs)

	text := runControlText(t, "git", "review", "diff", "changed.go", "--dir", "/repo")
	assert.Equal(t, diffs["changed.go"], text.Stdout)
}

func TestGitReviewDiff_WorksWithoutABaseBranch(t *testing.T) {
	w := newReviewWorker()
	w.noBase = true
	w.working = map[string]string{"changed.go": "b\n", "same.go": "s\n"}
	w.marks = map[string]*string{"changed.go": new("a\n"), "same.go": new("s\n")}
	startReviewWorker(t, w)
	files := runReview(t, "diff").Data(t)["files"].([]any)
	require.Len(t, files, 1)
	assert.Equal(t, "changed.go", files[0].(map[string]any)["path"])
}

func TestGitReviewDiff_ShowsNoDiffOfAPart(t *testing.T) {
	w := newReviewWorker()
	w.readLimit = 8
	w.working = map[string]string{"large.txt": "0123456789\n", "image.png": "\x00new", "equal.png": "\x00e"}
	w.marks = map[string]*string{"large.txt": new("01234\n"), "image.png": new("\x00old"), "equal.png": new("\x00e")}
	startReviewWorker(t, w)
	files := runReview(t, "diff", "large.txt", "image.png", "equal.png").Data(t)["files"]
	assert.Equal(t, []any{
		map[string]any{"path": "large.txt", "diff": "", "omitted": "too_large"},
		map[string]any{"path": "image.png", "diff": "", "omitted": "binary"},
		map[string]any{"path": "equal.png", "diff": ""},
	}, files)
	text := runControlText(t, "git", "review", "diff", "large.txt", "image.png", "--dir", "/repo")
	assert.Equal(t, "large.txt: too large to compare\nimage.png: binary file changed\n", text.Stdout)
}

func TestGitReviewDiff_ReportsAMissingVersion(t *testing.T) {
	w := newReviewWorker()
	w.working = map[string]string{"lost.go": "b\n", "ok.go": "b\n", "new.go": "n\n"}
	w.marks = map[string]*string{"lost.go": new("a\n"), "ok.go": new("a\n")}
	w.lostBlobs = map[string]bool{"lost.go": true}
	startReviewWorker(t, w)

	f := runReview(t, "diff", "new.go").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "you did not mark new.go as viewed on this branch", f.Message)
	f = runReview(t, "diff", "lost.go").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "The version that you reviewed is no longer available: lost.go", f.Message)
	out := runReview(t, "diff")
	assert.Equal(t, cli.ExitNotFound, out.Code)
	assert.Contains(t, out.Stdout, `"path":"ok.go"`)
	assert.Contains(t, out.Stderr, "no longer available: lost.go")
}

func TestGitReviewDiff_SaysThatNothingChanged(t *testing.T) {
	w := newReviewWorker()
	w.working = map[string]string{"same.go": "s\n"}
	w.marks = map[string]*string{"same.go": new("s\n")}
	startReviewWorker(t, w)
	for _, args := range [][]string{{"diff"}, {"diff", "same.go"}} {
		out := runControlText(t, append([]string{"git", "review"}, append(args, "--dir", "/repo")...)...)
		assert.Equal(t, cli.ExitOK, out.Code)
		assert.Empty(t, out.Stdout)
		assert.Contains(t, out.Stderr, "no file changed after you viewed it")
	}
}

func TestParseReviewLocation(t *testing.T) {
	t.Parallel()
	for location, want := range map[string]string{
		"a.go:3": "a.go 3 3", "a.go:3-3": "a.go 3 3", "a.go:3-14": "a.go 3 14", "dir:x/a.go:7": "dir:x/a.go 7 7", `C:\src\a.go:1-2`: `C:\src\a.go 1 2`,
	} {
		file, first, last, err := parseReviewLocation(location)
		require.NoError(t, err, location)
		assert.Equal(t, want, fmt.Sprintf("%s %d %d", file, first, last))
	}
	for _, location := range []string{
		"", "a.go", ":3", "a.go:", "a.go:0", "a.go:-1", "a.go:x", "a.go:3-", "a.go:3-x", "a.go:4-3", "a.go:0-3", "a.go:3-4-5", "a.go:99999999999", `C:\src\a.go`,
	} {
		_, _, _, err := parseReviewLocation(location)
		requireUsage(t, err, "<path>:<line>")
	}
}

func TestQuoteLines(t *testing.T) {
	t.Parallel()
	pages := func(content string, size int) filePage {
		return func(offset int64) ([]byte, int64, error) {
			rest := content[min(int(offset), len(content)):]
			return []byte(rest[:min(size, len(rest))]), int64(len(content)), nil
		}
	}
	for _, tc := range []struct {
		name, content, want string
		first, last         int32
		refusal             string
	}{
		{name: "one line", content: "a\nb\nc\n", first: 2, last: 2, want: "b"},
		{name: "every line", content: "a\nb\nc\n", first: 1, last: 3, want: "a\nb\nc"},
		{name: "a last line without a line feed", content: "a\nb", first: 2, last: 2, want: "b"},
		{name: "an empty line", content: "a\n\nc\n", first: 2, last: 3, want: "\nc"},
		{name: "indentation and Windows line ends", content: "\ta\r\n  b\r\n", first: 1, last: 2, want: "\ta\n  b"},
		{name: "bytes that are no text", content: "a\xffb\n", first: 1, last: 1, want: "a\uFFFDb"},
		{name: "a file of one empty line", content: "\n", first: 1, last: 1, want: ""},
		{name: "past the end", content: "a\nb\n", first: 2, last: 3, refusal: "f has 2 lines, so it has no line 3"},
		{name: "an empty file", content: "", first: 1, last: 1, refusal: "f has 0 lines, so it has no line 1"},
		{name: "a binary file", content: "a\x00b\n", first: 1, last: 1, refusal: "f is a binary file"},
	} {
		for _, size := range []int{1, 3, 100} {
			got, err := quoteLines("f", pages(tc.content, size), tc.first, tc.last)
			if tc.refusal != "" {
				requireUsage(t, err, tc.refusal)
				continue
			}
			require.NoError(t, err, "%s, %d bytes in a page", tc.name, size)
			assert.Equal(t, tc.want, got, "%s, %d bytes in a page", tc.name, size)
		}
	}

	reads := 0
	_, err := quoteLines("f", func(offset int64) ([]byte, int64, error) {
		reads++
		return []byte("a\nb\n"), 1 << 40, nil
	}, 1, 2)
	require.NoError(t, err)
	assert.Equal(t, 1, reads, "a comment on the start of a large file reads only the start")
}

func TestGitReviewComment_CreatesListsAndDeletes(t *testing.T) {
	w := newReviewWorker()
	w.working = map[string]string{"src/a.go": "one\n\ttwo\nthree\n"}
	w.base = map[string]string{"src/a.go": "ONE\nTWO\n"}
	startReviewWorker(t, w)

	created := runControl(t, "git", "review", "comment", "create", "a.go:2-3", " Check this. ", "--dir", "/repo/src").Data(t)
	assert.Equal(t, map[string]any{
		"id": "comment-1", "path": "src/a.go", "lines": "2-3", "side": "new", "text": "Check this.", "quoted": "\ttwo\nthree", "created_at": formatUnixMillis(1000),
	}, created)
	w.baseRefs = nil
	old := runControlIn(t, "Why is this gone?\n", "git", "review", "comment", "create", "src/a.go:1", "-", "--side", "old", "--base", "release/1.4", "--dir", "/repo", "--json").Data(t)
	assert.Equal(t, "ONE", old["quoted"], "the lines of the merge base")
	assert.Equal(t, "Why is this gone?", old["text"])
	assert.Equal(t, []string{"release/1.4"}, w.baseRefs)

	rows := runReview(t, "comment", "list").Data(t)["comments"].([]any)
	require.Len(t, rows, 2)
	assert.Equal(t, "1", rows[0].(map[string]any)["lines"], "the list has the order of the message")

	out := runReview(t, "comment", "delete", "comment-1", "nothing", "id:comment-1", "comment-")
	assert.Equal(t, cli.ExitNotFound, out.Code)
	assert.Contains(t, out.Stdout, `{"deleted":["comment-1"]}`)
	assert.Contains(t, out.Stderr, "this branch has no comment nothing")
	assert.Contains(t, out.Stderr, `"comment-" matches 2 comments`)
	require.Len(t, w.comments, 1)
	assert.Equal(t, "comment-2", w.comments[0].GetId())
}

// Another device sends one of the comments at this moment, so the Worker refuses to delete only that one.
func TestGitReviewCommentDelete_GoesOnAfterAFailure(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.claims["comment-1"] = "the claim of another device"
	startReviewWorker(t, w)

	out := runReview(t, "comment", "delete", "nothing", "comment-1", "comment-2")
	assert.Equal(t, cli.ExitNotFound, out.Code, "the exit status of the first failure")
	assert.Contains(t, out.Stdout, `{"deleted":["comment-2"]}`)
	assert.Contains(t, out.Stderr, "this branch has no comment nothing")
	assert.Contains(t, out.Stderr, "Another device or command sends these comments now.")
	require.Len(t, w.comments, 1)
	assert.Equal(t, "comment-1", w.comments[0].GetId())

	out = runReview(t, "comment", "delete", "comment-1", "nothing")
	f := out.requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "Another device or command sends these comments now.")
	assert.Contains(t, out.Stderr, "this branch has no comment nothing", "every failure prints, also when every comment stays")
	assert.Len(t, w.comments, 1)
}

// The Worker can run on Windows although this command does not. A backslash is a separator there, and
// two paths that differ only in case are the same file.
func TestGitReviewCommentCreate_FindsTheFileOnAWorkerOnWindows(t *testing.T) {
	w := newReviewWorker()
	w.root = "C:/src"
	w.working = map[string]string{"a.go": "one\r\ntwo\r\nthree\r\n", "lib/b.go": "only\r\n"}
	startReviewWorker(t, w)
	create := func(dir, location string) cliOutcome {
		return runControl(t, "git", "review", "comment", "create", location, "Check this.", "--dir", dir)
	}
	for _, tc := range []struct{ dir, location, path, lines, quoted string }{
		{`C:\src`, `C:\src\a.go:3`, "a.go", "3", "three"},
		{`C:\src`, `C:\src\a.go:2-3`, "a.go", "2-3", "two\nthree"},
		{`C:\src`, `c:\SRC\a.go:3`, "a.go", "3", "three"},
		{`C:\src`, `C:/src/a.go:3`, "a.go", "3", "three"},
		{`C:\src`, `lib\b.go:1`, "lib/b.go", "1", "only"},
		{`C:\src\lib`, `..\a.go:3`, "a.go", "3", "three"},
	} {
		created := create(tc.dir, tc.location).Data(t)
		assert.Equal(t, tc.path, created["path"], "%s in %s", tc.location, tc.dir)
		assert.Equal(t, tc.lines, created["lines"], "%s in %s", tc.location, tc.dir)
		assert.Equal(t, tc.quoted, created["quoted"], "%s in %s", tc.location, tc.dir)
	}
	f := create(`C:\src`, `C:\a.go:3`).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, `C:\a.go is not a file in the checkout C:/src`, f.Message)
	assert.Len(t, w.comments, 6)
}

func TestGitReviewCommentCreate_Refusals(t *testing.T) {
	w := newReviewWorker()
	w.working = map[string]string{"a.go": "one\n"}
	w.base = map[string]string{"gone.go": "x\n"}
	startReviewWorker(t, w)
	for _, tc := range []struct {
		args []string
		code cli.Code
		text string
	}{
		{[]string{"a.go", "x"}, cli.CodeUsage, "has no line"},
		{[]string{"a.go:1", "  "}, cli.CodeUsage, "the text of the comment is empty"},
		{[]string{"a.go:2", "x"}, cli.CodeUsage, "a.go has 1 lines, so it has no line 2"},
		{[]string{"a.go:1", "x", "--base", "main"}, cli.CodeUsage, "--base applies only with --side old"},
		{[]string{"a.go:1", "x", "--side", "left"}, cli.CodeUsage, "--side must be one of old, new"},
		{[]string{"a.go:1", "x", "--side", "both"}, cli.CodeUsage, "--side must be one of old, new"},
		{[]string{"gone.go:1", "x"}, cli.CodeNotFound, "gone.go does not exist in the checkout"},
		{[]string{"a.go:1", "x", "--side", "old"}, cli.CodeNotFound, "a.go does not exist in the merge base"},
	} {
		f := runReview(t, append([]string{"comment", "create"}, tc.args...)...).requireFailure(t, tc.code)
		assert.Contains(t, f.Message, tc.text, "%v", tc.args)
	}
	assert.Empty(t, w.comments)
}

func makeCLIDiffComment(commentID, filePath string, start, end int32, side leapmuxv1.ReviewCommentSide, quoted, body string, atts ...*leapmuxv1.ReviewDraftAttachment) *leapmuxv1.ReviewDraftComment {
	anchor := &leapmuxv1.FileDiffAnchor{FilePath: filePath, Side: side}
	if side == oldSide {
		anchor.OldStartLine, anchor.OldEndLine = start, end
	} else {
		anchor.NewStartLine, anchor.NewEndLine = start, end
	}
	return &leapmuxv1.ReviewDraftComment{
		Id:          commentID,
		RepoRoot:    "/repo",
		BranchName:  "feat/pkce",
		Anchor:      &leapmuxv1.ReviewCommentAnchor{Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{FileDiff: anchor}},
		QuotedHunk:  quoted,
		Body:        body,
		Attachments: atts,
	}
}

func reviewComments() []*leapmuxv1.ReviewDraftComment {
	return []*leapmuxv1.ReviewDraftComment{
		makeCLIDiffComment("comment-1", "b.go", 1, 1, newSide, "b", "Second."),
		makeCLIDiffComment("comment-2", "a.go", 1, 1, newSide, "a", "First."),
	}
}

const reviewText = "Review comments on the branch feat/pkce:\n\n@a.go, line 1\n\n> a\n\nFirst.\n\n@b.go, line 1\n\n> b\n\nSecond."

func TestGitReviewSend_SendsOneMessageAndDeletesTheComments(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	startReviewWorker(t, w)
	data := runReview(t, "send", reviewAgent).Data(t)
	assert.Equal(t, reviewAgent, data["id"])
	assert.EqualValues(t, 2, data["comments"])
	assert.Equal(t, map[string]string{data["input_id"].(string): reviewText}, w.accepted)
	assert.Empty(t, w.comments)

	f := runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "this branch has no comment to send", f.Message)
	assert.Len(t, w.texts, 1)
}

// The app shows the same comments, and its user clicks Send at the same moment.
func TestGitReviewSend_SendsNothingWhileAnotherDeviceSends(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.claims["comment-1"] = "the claim of another device"
	startReviewWorker(t, w)
	f := runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "Another device or command sends these comments now.")
	assert.Empty(t, w.texts)
	assert.Len(t, w.comments, 2)
}

// An agent that takes no message during a turn reads the comments after it. The queue holds them,
// so they count as sent.
func TestGitReviewSend_CountsAQueuedMessageAsSent(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.steerErr = codes.FailedPrecondition
	startReviewWorker(t, w)
	out := runReview(t, "send", reviewAgent)
	out.Data(t)
	assert.Contains(t, out.Stderr, "they wait in its input queue")
	assert.Len(t, w.queue, 1)
	assert.Empty(t, w.comments)
}

func TestGitReviewSend_KeepsTheCommentsWhenNothingArrived(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	// The message left the queue during the steer, and no receipt says that the agent has it.
	w.steerErr, w.steerRemoves = codes.NotFound, true
	startReviewWorker(t, w)
	runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeNotFound)
	assert.Len(t, w.comments, 2)
}

func TestGitReviewSend_KeepsTheCommentsWhenTheWorkerRefusesTheMessage(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.inputErr = codes.FailedPrecondition
	startReviewWorker(t, w)
	f := runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "the agent does not run")
	assert.Len(t, w.comments, 2)
	assert.Empty(t, w.queue)
	assert.Empty(t, w.claims, "the user can send the comments to another agent at once")
}

// The message stays in the queue, but the agent did not confirm it. A second message would then give
// the agent the comments twice.
func TestGitReviewSend_CountsAnUnconfirmedMessageInTheQueueAsSent(t *testing.T) {
	for _, state := range []leapmuxv1.AgentInputState{
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
	} {
		t.Run(state.String(), func(t *testing.T) {
			w := newReviewWorker()
			w.comments = reviewComments()
			w.steerState = state
			startReviewWorker(t, w)
			out := runReview(t, "send", reviewAgent)
			out.Data(t)
			assert.Contains(t, out.Stderr, "the comments are in the input queue of agent")
			assert.Contains(t, out.Stderr, "the agent did not confirm it")
			assert.Len(t, w.queue, 1)
			assert.Empty(t, w.comments)
		})
	}
}

// The user can write another comment after a failure, and the next message then has another ID. So
// the command must find out itself that the first message arrived.
func TestGitReviewSend_SendsTheSameMessageAgainAfterALostAnswer(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.loseInputAnswers = 1
	startReviewWorker(t, w)
	assert.EqualValues(t, 2, runReview(t, "send", reviewAgent).Data(t)["comments"])
	assert.Len(t, w.texts, 1)
	assert.Empty(t, w.comments)
}

func TestGitReviewSend_AnInterruptReleasesTheComments(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	w.onInput = interrupt
	w.loseInputAnswers = 1
	startReviewWorker(t, w)
	var stdout, stderr bytes.Buffer
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"git", "review", "send", reviewAgent, "--dir", "/repo", "--json"}, strings.NewReader(""), &stdout, &stderr)
	assert.NotEqual(t, cli.ExitOK, code)
	assert.Equal(t, 1, w.called(leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure))
	assert.Empty(t, w.claims, "the next send must not wait for the end of the claim")
	assert.Len(t, w.comments, 2)
}

// The first message still waits in the queue when the user runs the command again.
func TestGitReviewSend_ASecondRunAfterEveryAnswerWasLostQueuesNothingTwice(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.loseInputAnswers = 1 + len(reviewSendAgain)
	w.steerErr = codes.FailedPrecondition
	startReviewWorker(t, w)
	f := runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, "the agent can have the comments already, because its answer did not arrive")
	assert.Equal(t, []string{"send the same comments to the same agent again, which it accepts only once: leapmux git review send " + reviewAgent}, f.Hints)
	assert.Len(t, w.comments, 2)
	assert.Empty(t, w.claims)
	require.Len(t, w.queue, 1)

	runReview(t, "send", reviewAgent).Data(t)
	assert.Len(t, w.queue, 1)
	assert.Len(t, w.texts, 1)
	assert.Empty(t, w.comments)
}

func TestGitReviewSend_ASecondRunSendsNothingTwice(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.failDelete = true
	startReviewWorker(t, w)
	f := runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeInternal)
	assert.Equal(t, "The agent has the comments, but the drafts were not deleted.", f.Message)
	assert.Equal(t, []string{"leapmux git review comment delete comment-2 comment-1"}, f.Hints)
	assert.Len(t, w.comments, 2)
	assert.Empty(t, w.claims, "the command of the hint must work at once")

	w.failDelete = false
	runReview(t, "send", reviewAgent).Data(t)
	assert.Len(t, w.texts, 1, "the Worker knows the message by its ID")
	assert.Empty(t, w.comments)
}

func TestGitReviewSend_SendsAChangedCommentAndARemovedMessageAgain(t *testing.T) {
	w := newReviewWorker()
	w.comments = reviewComments()
	w.failDelete = true
	startReviewWorker(t, w)
	runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeInternal)

	w.comments[0].Body = "Another text."
	runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeInternal)
	require.Len(t, w.texts, 2, "the agent did not see the new text")

	// The user removed the last message from the queue, so the agent never read it.
	for inputID, text := range w.accepted {
		w.gone[inputID] = text
		delete(w.accepted, inputID)
	}
	w.failDelete = false
	runReview(t, "send", reviewAgent).Data(t)
	assert.Len(t, w.texts, 3)
	assert.Empty(t, w.comments)
}

func TestGitReviewSend_AutoChunksOversizedBatchAndForwardsAttachments(t *testing.T) {
	origPartition := reviewPartitionChunks
	reviewPartitionChunks = func(comments []*leapmuxv1.ReviewDraftComment) [][]*leapmuxv1.ReviewDraftComment {
		return reviewmessage.PartitionChunksWithLimits(comments, 150, 10)
	}
	t.Cleanup(func() { reviewPartitionChunks = origPartition })

	w := newReviewWorker()
	w.comments = []*leapmuxv1.ReviewDraftComment{
		makeCLIDiffComment("comment-1", "b.go", 1, 1, newSide, "b", "Second.", &leapmuxv1.ReviewDraftAttachment{
			Id: "att-2", Filename: "b.txt", MimeType: "text/plain", Data: []byte("B-BYTES"), SizeBytes: 7,
		}),
		makeCLIDiffComment("comment-2", "a.go", 1, 1, newSide, "a", "First.", &leapmuxv1.ReviewDraftAttachment{
			Id: "att-1", Filename: "a.txt", MimeType: "text/plain", Data: []byte("A-BYTES"), SizeBytes: 7,
		}),
	}
	startReviewWorker(t, w)

	data := runReview(t, "send", reviewAgent).Data(t)
	assert.EqualValues(t, 2, data["comments"])
	require.Len(t, w.texts, 2)
	assert.Contains(t, w.texts[0], "Review comments on the branch feat/pkce (part 1/2):")
	assert.Contains(t, w.texts[0], "Attachments: a.txt")
	assert.Contains(t, w.texts[1], "Review comments on the branch feat/pkce (part 2/2):")
	assert.Contains(t, w.texts[1], "Attachments: b.txt")
	require.Len(t, w.sentAttachments, 2)
	require.Len(t, w.sentAttachments[0], 1)
	assert.Equal(t, []byte("A-BYTES"), w.sentAttachments[0][0].GetData())
	require.Len(t, w.sentAttachments[1], 1)
	assert.Equal(t, []byte("B-BYTES"), w.sentAttachments[1][0].GetData())
	assert.Empty(t, w.comments)
	assert.Empty(t, w.claims)
}

func TestGitReviewSend_MultiChunkFailureDefersDeletionAndRetriesCleanly(t *testing.T) {
	origPartition := reviewPartitionChunks
	reviewPartitionChunks = func(comments []*leapmuxv1.ReviewDraftComment) [][]*leapmuxv1.ReviewDraftComment {
		return reviewmessage.PartitionChunksWithLimits(comments, 220, 10)
	}
	t.Cleanup(func() { reviewPartitionChunks = origPartition })

	w := newReviewWorker()
	w.comments = []*leapmuxv1.ReviewDraftComment{
		makeCLIDiffComment("comment-1", "b.go", 1, 1, newSide, "b", strings.Repeat("second ", 20)),
		makeCLIDiffComment("comment-2", "a.go", 1, 1, newSide, "a", strings.Repeat("first ", 20)),
	}
	w.inputErr = codes.FailedPrecondition
	w.failInputAt = 2
	startReviewWorker(t, w)

	// Chunk 1 succeeds, chunk 2 fails: drafts stay untouched and all claims are released.
	runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeConflict)
	assert.Len(t, w.comments, 2, "drafts stay until every chunk succeeds")
	assert.Empty(t, w.claims, "all chunk claims are released on failure")
	assert.Len(t, w.texts, 1, "chunk 1 arrived")

	// Retry: chunk 1 deduplicates idempotently via its deterministic input_id, chunk 2 sends, both delete.
	w.inputErr = codes.OK
	w.failInputAt = 0
	runReview(t, "send", reviewAgent).Data(t)
	assert.Len(t, w.texts, 2, "chunk 1 was not duplicated on retry")
	assert.Empty(t, w.comments)
	assert.Empty(t, w.claims)
}

func TestGitReview_SendClaimsAllChunksBeforeDeliveringFirst(t *testing.T) {
	origPartition := reviewPartitionChunks
	reviewPartitionChunks = func(comments []*leapmuxv1.ReviewDraftComment) [][]*leapmuxv1.ReviewDraftComment {
		return reviewmessage.PartitionChunksWithLimits(comments, 220, 10)
	}
	t.Cleanup(func() { reviewPartitionChunks = origPartition })

	w := newReviewWorker()
	w.comments = []*leapmuxv1.ReviewDraftComment{
		makeCLIDiffComment("comment-1", "b.go", 1, 1, newSide, "b", strings.Repeat("second ", 20)),
		makeCLIDiffComment("comment-2", "a.go", 1, 1, newSide, "a", strings.Repeat("first ", 20)),
	}
	// Pre-claim chunk 2's comment ("b.go" sorts after "a.go") so chunk 2 fails claim.
	w.claims["comment-1"] = "foreign-claim"
	startReviewWorker(t, w)

	runReview(t, "send", reviewAgent).requireFailure(t, cli.CodeConflict)
	assert.Empty(t, w.texts, "chunk 1 must not be delivered when chunk 2 fails claim")
	assert.Equal(t, map[string]string{"comment-1": "foreign-claim"}, w.claims, "chunk 1 claim was released")
}

func TestWorkerPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		root, path, want string
		inside           bool
	}{
		{"/repo", "/repo", "", true},
		{"/repo", "/repo/a/b.go", "a/b.go", true},
		{"/repo/", "/repo/a", "a", true},
		{"/", "/a", "a", true},
		{"/repo", "/repository/a", "", false},
		{"/repo", "/rep", "", false},
		{"/repo", "/Repo/a", "", false},
		{"C:/src/app", slashWorkerPath(`c:\Src\app\A.go`), "A.go", true},
	} {
		got, inside := relativeWorkerPath(tc.root, tc.path)
		assert.Equal(t, tc.inside, inside, "%s in %s", tc.path, tc.root)
		assert.Equal(t, tc.want, got, "%s in %s", tc.path, tc.root)
	}
	for path, want := range map[string]bool{"/a": true, "~": true, "~/a": true, `C:\a`: true, "c:/a": true, `\\host\share`: true, "a": false, "./a": false, "~a": false, "": false, "a:b": true} {
		assert.Equal(t, want, isAbsoluteWorkerPath(path), "%q", path)
	}
	assert.Equal(t, `a\b`, slashWorkerPath(`a\b`), "a backslash is a character of a POSIX path")
	r := &reviewCall{root: "C:/src"}
	assert.Equal(t, "a/b", r.slash(`a\b`))
	r.root = "/src"
	assert.Equal(t, `a\b`, r.slash(`a\b`))
}

func TestGitReview_QuietOutput(t *testing.T) {
	w := newReviewWorker()
	w.base = map[string]string{}
	w.working = map[string]string{"src/a.go": "a\n", "c.go": "c\n"}
	w.comments = reviewComments()
	startReviewWorker(t, w)
	stdout := func(args ...string) string {
		out := runControlText(t, append(append([]string{"git", "review"}, args...), "--dir", "/repo", "-q")...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		return out.Stdout
	}
	assert.Equal(t, "src/a.go\nc.go\n", stdout("mark", "src/a.go", "c.go"), "the paths of the files")
	assert.Equal(t, "c.go\n", stdout("unmark", "c.go"))
	inputID := strings.TrimSpace(stdout("send", reviewAgent))
	assert.Contains(t, w.accepted, inputID, "the ID of the message, for leapmux agent queue")
}

func TestReviewCommentPath_ShowsTheTitleOfATerminal(t *testing.T) {
	t.Parallel()
	comment := &leapmuxv1.ReviewDraftComment{Anchor: &leapmuxv1.ReviewCommentAnchor{Target: &leapmuxv1.ReviewCommentAnchor_Terminal{
		Terminal: &leapmuxv1.TerminalAnchor{TerminalId: "term-1", TerminalTitle: "Build", LineCount: 2},
	}}}
	assert.Equal(t, "Build", reviewCommentPath(comment))
}
