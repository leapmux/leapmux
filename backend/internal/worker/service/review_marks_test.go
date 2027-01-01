package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	"github.com/leapmux/leapmux/internal/reviewmessage"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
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

func newFileDiffAnchor(filePath string, side leapmuxv1.ReviewCommentSide, oldStart, oldEnd, newStart, newEnd int32) *leapmuxv1.ReviewCommentAnchor {
	return &leapmuxv1.ReviewCommentAnchor{
		Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{
			FileDiff: &leapmuxv1.FileDiffAnchor{
				FilePath:     filePath,
				Side:         side,
				OldStartLine: oldStart,
				OldEndLine:   oldEnd,
				NewStartLine: newStart,
				NewEndLine:   newEnd,
			},
		},
	}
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
		Anchor:     newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 2, 3),
		QuotedHunk: "  indented\n\tand tabbed",
		Body:       "Say why.",
	}
	first := decodeResponse(t, save(draft), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.NotEmpty(t, first.GetId())
	assert.Equal(t, f.now.UnixMilli(), first.GetCreatedAtMs())
	assert.Equal(t, "feat", first.GetBranchName())
	assert.NotEmpty(t, first.GetRepoRoot())
	second := decodeResponse(t, save(draft), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.NotEqual(t, first.GetId(), second.GetId())

	first.Body = "Say why, please."
	first.GetAnchor().GetFileDiff().NewEndLine = 4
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
		"no anchor":        func(c *leapmuxv1.ReviewDraftComment) { c.Anchor = nil },
		"no file":          func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().FilePath = "" },
		"an absolute file": func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().FilePath = "/etc/hosts" },
		"a file outside":   func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().FilePath = "../other" },
		"line 0":           func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().NewStartLine = 0 },
		"lines in reverse": func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().NewEndLine = 1 },
		"old lines on NEW": func(c *leapmuxv1.ReviewDraftComment) {
			c.GetAnchor().GetFileDiff().OldStartLine = 1
			c.GetAnchor().GetFileDiff().OldEndLine = 1
		},
		"no side":         func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().Side = 0 },
		"an unknown side": func(c *leapmuxv1.ReviewDraftComment) { c.GetAnchor().GetFileDiff().Side = 4 },
		"BOTH missing old": func(c *leapmuxv1.ReviewDraftComment) {
			c.GetAnchor().GetFileDiff().Side = leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH
		},
		"a blank text":      func(c *leapmuxv1.ReviewDraftComment) { c.Body = " \n" },
		"null byte in body": func(c *leapmuxv1.ReviewDraftComment) { c.Body = "bad\x00body" },
	} {
		invalid := proto.CloneOf(draft)
		change(invalid)
		assert.Equal(t, codeInvalidArgument, f.refusal(save(invalid)).code, name)
	}
	assert.Equal(t, codeInvalidArgument, f.refusal(save(nil)).code)
}

func TestReviewDraftComments_UniversalAnchorsAndAttachments(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	homeDir := t.TempDir()
	f.svc.HomeDir = homeDir
	scratchDir := filepath.Join(homeDir, "scratch")
	require.NoError(t, os.MkdirAll(scratchDir, 0o755))

	saveWS := func(req *leapmuxv1.SaveReviewDraftCommentRequest) *testResponseWriter {
		return f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, req)
	}

	// 1. Mixed diff BOTH anchor on repo branch + workspace
	bothDraft := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor:      newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH, 1, 2, 1, 3),
			QuotedHunk:  "-old\n+new",
			Body:        "Check mixed diff.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.Equal(t, "ws-1", bothDraft.GetWorkspaceId())
	assert.Equal(t, "feat", bothDraft.GetBranchName())
	assert.Equal(t, leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH, bothDraft.GetAnchor().GetFileDiff().GetSide())

	// 2. Non-Git file_lines anchor inside HomeDir
	nonGitDraft := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Path: scratchDir,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
					FileLines: &leapmuxv1.FileLinesAnchor{
						FilePath:   "notes.txt",
						WorkingDir: scratchDir,
						StartLine:  2,
						EndLine:    4,
					},
				},
			},
			Body: "Non-Git note.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.Empty(t, nonGitDraft.GetRepoRoot())
	assert.Empty(t, nonGitDraft.GetBranchName())

	// Non-Git path traversal is refused with PermissionDenied.
	outsideResp := saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
					FileLines: &leapmuxv1.FileLinesAnchor{
						FilePath:   "passwd",
						WorkingDir: scratchDir + "/../etc",
						StartLine:  1,
						EndLine:    1,
					},
				},
			},
			Body: "Traversal outside dir.",
		},
	})
	assert.Equal(t, codePermissionDenied, f.refusal(outsideResp).code)

	// 3. File quote anchor
	quoteDraft := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
					FileQuote: &leapmuxv1.FileQuoteAnchor{
						FilePath:    "guide.md",
						WorkingDir:  scratchDir,
						StartLine:   5,
						EndLine:     6,
						QuoteExact:  "retry once",
						QuotePrefix: "always ",
						QuoteSuffix: " on 503",
					},
				},
			},
			Body: "Clarify.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.Equal(t, "retry once", quoteDraft.GetAnchor().GetFileQuote().GetQuoteExact())

	// 4. Artifact anchor with 2 attachments — never stamps repo_root/branch_name even when path is set
	artDraft := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
					Artifact: &leapmuxv1.ArtifactAnchor{
						ArtifactId:         "art-1",
						ArtifactRevisionId: "rev-1",
						ArtifactOrdinal:    1,
						ArtifactTitle:      "Spec",
						ElementId:          "el-1",
						ElementLabel:       "Auth",
					},
				},
			},
			Body: "See screenshot.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "shot.png", MimeType: "image/png", Data: []byte("PNGDATA"), SizeBytes: 999999},
				{Filename: "log.txt", MimeType: "text/plain", Data: []byte("hello log")},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.Empty(t, artDraft.GetRepoRoot())
	assert.Empty(t, artDraft.GetBranchName())
	require.Len(t, artDraft.GetAttachments(), 2)
	assert.EqualValues(t, len("PNGDATA"), artDraft.GetAttachments()[0].GetSizeBytes(), "server computes authoritative size_bytes")
	assert.Empty(t, artDraft.GetAttachments()[0].GetData(), "Save returns metadata only")

	// 5. Chat message anchor (requires workspace_id)
	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
					ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "a1", AgentTitle: "Claude", MessageSeq: 3},
				},
			},
			Body: "Needs workspace_id.",
		},
	})).code)

	chatDraft := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
					ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "a1", AgentTitle: "Claude", MessageSeq: 3, MessageId: "m-3"},
				},
			},
			Body: "Check this reply.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.Equal(t, "m-3", chatDraft.GetAnchor().GetChatMessage().GetMessageId())

	// Attachment download via GetReviewDraftAttachment
	attID0 := artDraft.GetAttachments()[0].GetId()
	attID1 := artDraft.GetAttachments()[1].GetId()
	gotAtt := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    artDraft.GetId(),
		AttachmentId: attID0,
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, []byte("PNGDATA"), gotAtt.GetData())
	assert.Equal(t, "shot.png", gotAtt.GetFilename())

	// Foreign/unknown comment or attachment returns NotFound.
	assert.Equal(t, codeNotFound, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    chatDraft.GetId(),
		AttachmentId: attID0,
	})).code)

	// Edit comment: reject foreign keep_attachment_ids.
	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		KeepAttachmentIds: []string{"unknown-att"},
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          artDraft.GetId(),
			WorkspaceId: "ws-1",
			Anchor:      artDraft.GetAnchor(),
			Body:        "Bad keep list.",
		},
	})).code)

	// Edit comment: keep second attachment, drop first, add a third.
	editedArt := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		KeepAttachmentIds: []string{attID1},
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          artDraft.GetId(),
			WorkspaceId: "ws-1",
			Anchor:      artDraft.GetAnchor(),
			Body:        "Updated screenshot.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "new.txt", MimeType: "text/plain", Data: []byte("fresh")},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.Len(t, editedArt.GetAttachments(), 2)
	assert.Equal(t, attID1, editedArt.GetAttachments()[0].GetId())
	assert.Equal(t, "new.txt", editedArt.GetAttachments()[1].GetFilename())
	assert.Equal(t, codeNotFound, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    artDraft.GetId(),
		AttachmentId: attID0,
	})).code, "dropped attachment was removed")

	// Edit comment with empty keep_attachment_ids removes all attachments cleanly.
	clearedArt := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          artDraft.GetId(),
			WorkspaceId: "ws-1",
			Anchor:      artDraft.GetAnchor(),
			Body:        "No attachments.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.Empty(t, clearedArt.GetAttachments())

	// Incoming attachment validation errors.
	badAttCases := map[string]*leapmuxv1.ReviewDraftAttachment{
		"sets id":            {Id: "client-id", Filename: "a.txt", MimeType: "text/plain", Data: []byte("x")},
		"empty filename":     {Filename: "", MimeType: "text/plain", Data: []byte("x")},
		"oversized filename": {Filename: strings.Repeat("a", inputqueue.MaxAttachmentFilenameBytes+1), MimeType: "text/plain", Data: []byte("x")},
		"null filename":      {Filename: "a\x00.txt", MimeType: "text/plain", Data: []byte("x")},
		"empty mime":         {Filename: "a.txt", MimeType: "", Data: []byte("x")},
		"oversized mime":     {Filename: "a.txt", MimeType: strings.Repeat("m", inputqueue.MaxAttachmentMIMETypeBytes+1), Data: []byte("x")},
		"null mime":          {Filename: "a.txt", MimeType: "text/\x00plain", Data: []byte("x")},
		"missing data":       {Filename: "a.txt", MimeType: "text/plain", SizeBytes: 10},
	}
	for name, badAtt := range badAttCases {
		resp := saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
			Comment: &leapmuxv1.ReviewDraftComment{
				WorkspaceId: "ws-1",
				Anchor:      chatDraft.GetAnchor(),
				Body:        "Bad attachment.",
				Attachments: []*leapmuxv1.ReviewDraftAttachment{badAtt},
			},
		})
		assert.Equal(t, codeInvalidArgument, f.refusal(resp).code, name)
	}

	// Null byte in quoted_hunk is rejected.
	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor:      chatDraft.GetAnchor(),
			QuotedHunk:  "bad\x00hunk",
			Body:        "Check hunk.",
		},
	})).code)

	// Invalid anchor field checks across FileLines, FileQuote, Artifact, and ChatMessage.
	invalidAnchorCases := map[string]*leapmuxv1.ReviewCommentAnchor{
		"file_lines empty path": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
				FileLines: &leapmuxv1.FileLinesAnchor{WorkingDir: scratchDir, StartLine: 1, EndLine: 1},
			},
		},
		"file_lines missing working_dir": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
				FileLines: &leapmuxv1.FileLinesAnchor{FilePath: "notes.txt", StartLine: 1, EndLine: 1},
			},
		},
		"file_lines start line 0": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
				FileLines: &leapmuxv1.FileLinesAnchor{FilePath: "notes.txt", WorkingDir: scratchDir, StartLine: 0, EndLine: 2},
			},
		},
		"file_lines reversed range": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
				FileLines: &leapmuxv1.FileLinesAnchor{FilePath: "notes.txt", WorkingDir: scratchDir, StartLine: 5, EndLine: 2},
			},
		},
		"file_lines null in file_path": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
				FileLines: &leapmuxv1.FileLinesAnchor{FilePath: "no\x00tes.txt", WorkingDir: scratchDir, StartLine: 1, EndLine: 1},
			},
		},
		"file_quote empty path": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{WorkingDir: scratchDir, QuoteExact: "hello"},
			},
		},
		"file_quote missing working_dir": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{FilePath: "guide.md", QuoteExact: "hello"},
			},
		},
		"file_quote empty quote_exact": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{FilePath: "guide.md", WorkingDir: scratchDir, StartLine: 1, EndLine: 1},
			},
		},
		"file_quote unpaired start line": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{FilePath: "guide.md", WorkingDir: scratchDir, QuoteExact: "hello", StartLine: 2, EndLine: 0},
			},
		},
		"file_quote unpaired end line": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{FilePath: "guide.md", WorkingDir: scratchDir, QuoteExact: "hello", StartLine: 0, EndLine: 2},
			},
		},
		"file_quote reversed lines": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{FilePath: "guide.md", WorkingDir: scratchDir, QuoteExact: "hello", StartLine: 4, EndLine: 2},
			},
		},
		"file_quote null in quote_exact": {
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{FilePath: "guide.md", WorkingDir: scratchDir, QuoteExact: "he\x00llo"},
			},
		},
		"artifact missing id": {
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{ArtifactRevisionId: "rev-1", ArtifactOrdinal: 1, ArtifactTitle: "Spec"},
			},
		},
		"artifact missing revision_id": {
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-1", ArtifactOrdinal: 1, ArtifactTitle: "Spec"},
			},
		},
		"artifact missing title": {
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-1", ArtifactRevisionId: "rev-1", ArtifactOrdinal: 1},
			},
		},
		"artifact ordinal 0": {
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-1", ArtifactRevisionId: "rev-1", ArtifactOrdinal: 0, ArtifactTitle: "Spec"},
			},
		},
		"artifact ordinal negative": {
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-1", ArtifactRevisionId: "rev-1", ArtifactOrdinal: -1, ArtifactTitle: "Spec"},
			},
		},
		"artifact null in title": {
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-1", ArtifactRevisionId: "rev-1", ArtifactOrdinal: 1, ArtifactTitle: "Sp\x00ec"},
			},
		},
		"chat_message missing agent_id": {
			Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
				ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentTitle: "Claude", MessageSeq: 1},
			},
		},
		"chat_message missing agent_title": {
			Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
				ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "a1", MessageSeq: 1},
			},
		},
		"chat_message seq 0": {
			Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
				ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "a1", AgentTitle: "Claude", MessageSeq: 0},
			},
		},
		"chat_message seq negative": {
			Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
				ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "a1", AgentTitle: "Claude", MessageSeq: -2},
			},
		},
		"chat_message null in agent_title": {
			Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
				ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "a1", AgentTitle: "Cla\x00ude", MessageSeq: 1},
			},
		},
	}
	for name, anchor := range invalidAnchorCases {
		resp := saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
			Comment: &leapmuxv1.ReviewDraftComment{
				WorkspaceId: "ws-1",
				Anchor:      anchor,
				Body:        "Invalid anchor.",
			},
		})
		assert.Equal(t, codeInvalidArgument, f.refusal(resp).code, name)
	}

	// Single-draft save byte-budget rejection: raw body + attachments fits 10 MiB,
	// but compiled reviewMessage(..., WorstCasePart) + attachments exceeds 10 MiB.
	edgeBody := "Check this."
	edgeAttSize := contracts.MaxAgentInputItemBytes - len(edgeBody) - 10
	edgeAttData := bytes.Repeat([]byte("z"), edgeAttSize)
	edgeCandidate := &leapmuxv1.ReviewDraftComment{
		Id:          "candidate",
		WorkspaceId: "ws-budget",
		Anchor:      chatDraft.GetAnchor(),
		Body:        edgeBody,
		Attachments: []*leapmuxv1.ReviewDraftAttachment{
			{Filename: "near-limit.bin", MimeType: "application/octet-stream", SizeBytes: int64(edgeAttSize)},
		},
	}
	require.LessOrEqual(t, len(edgeBody)+edgeAttSize, contracts.MaxAgentInputItemBytes)
	require.Greater(t, len(reviewmessage.FormatMessage([]*leapmuxv1.ReviewDraftComment{edgeCandidate}, reviewmessage.WorstCasePart))+edgeAttSize, contracts.MaxAgentInputItemBytes)
	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-budget",
			Anchor:      chatDraft.GetAnchor(),
			Body:        edgeBody,
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "near-limit.bin", MimeType: "application/octet-stream", Data: edgeAttData},
			},
		},
	})).code)

	// Single-draft save with > 100 attachments is rejected.
	tooManyAtts := make([]*leapmuxv1.ReviewDraftAttachment, contracts.MaxAgentInputAttachmentsPerItem+1)
	for i := range tooManyAtts {
		tooManyAtts[i] = &leapmuxv1.ReviewDraftAttachment{
			Filename: fmt.Sprintf("f-%d.txt", i),
			MimeType: "text/plain",
			Data:     []byte("x"),
		}
	}
	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-budget",
			Anchor:      chatDraft.GetAnchor(),
			Body:        "Too many attachments.",
			Attachments: tooManyAtts,
		},
	})).code)

	// Edit budget rejection: keeping 8 MiB and adding 5 MiB (> 10 MiB) returns InvalidArgument
	// and leaves the existing draft and its attachment completely unchanged.
	eightMiB := bytes.Repeat([]byte("8"), 8*1024*1024)
	fiveMiB := bytes.Repeat([]byte("5"), 5*1024*1024)
	budgetDraft := decodeResponse(t, saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-budget",
			Anchor:      chatDraft.GetAnchor(),
			Body:        "Original 8 MiB draft.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "eight.bin", MimeType: "application/octet-stream", Data: eightMiB},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.Len(t, budgetDraft.GetAttachments(), 1)
	keptAttID := budgetDraft.GetAttachments()[0].GetId()

	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		KeepAttachmentIds: []string{keptAttID},
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          budgetDraft.GetId(),
			WorkspaceId: "ws-budget",
			Anchor:      chatDraft.GetAnchor(),
			Body:        "Oversized edit.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "five.bin", MimeType: "application/octet-stream", Data: fiveMiB},
			},
		},
	})).code)

	// Edit keeping 1 attachment and adding 100 more (> 100) also fails without mutating the draft.
	hundredAtts := make([]*leapmuxv1.ReviewDraftAttachment, contracts.MaxAgentInputAttachmentsPerItem)
	for i := range hundredAtts {
		hundredAtts[i] = &leapmuxv1.ReviewDraftAttachment{
			Filename: fmt.Sprintf("extra-%d.txt", i),
			MimeType: "text/plain",
			Data:     []byte("y"),
		}
	}
	assert.Equal(t, codeInvalidArgument, f.refusal(saveWS(&leapmuxv1.SaveReviewDraftCommentRequest{
		KeepAttachmentIds: []string{keptAttID},
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          budgetDraft.GetId(),
			WorkspaceId: "ws-budget",
			Anchor:      chatDraft.GetAnchor(),
			Body:        "Too many attachments on edit.",
			Attachments: hundredAtts,
		},
	})).code)

	afterRejectedEdits := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId: "ws-budget",
	}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	require.Len(t, afterRejectedEdits, 1)
	assert.Equal(t, "Original 8 MiB draft.", afterRejectedEdits[0].GetBody())
	assert.EqualValues(t, 1, afterRejectedEdits[0].GetRevision())
	require.Len(t, afterRejectedEdits[0].GetAttachments(), 1)
	assert.Equal(t, keptAttID, afterRejectedEdits[0].GetAttachments()[0].GetId())
	assert.EqualValues(t, len(eightMiB), afterRejectedEdits[0].GetAttachments()[0].GetSizeBytes())
	unchangedAtt := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    budgetDraft.GetId(),
		AttachmentId: keptAttID,
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, eightMiB, unchangedAtt.GetData())
}

func TestReviewDraftComments_ZeroByteAttachmentRoundTrip(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)

	anchor := &leapmuxv1.ReviewCommentAnchor{
		Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
			ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-1", AgentTitle: "Claude", MessageSeq: 1},
		},
	}

	// Create with a 0-byte attachment (proto3 marshals empty bytes as nil on the wire).
	created := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-empty-att",
			Anchor:      anchor,
			Body:        "Empty file attached on create.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "empty-create.txt", MimeType: "text/plain", Data: []byte{}, SizeBytes: 0},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.Len(t, created.GetAttachments(), 1)
	assert.Equal(t, "empty-create.txt", created.GetAttachments()[0].GetFilename())
	assert.EqualValues(t, 0, created.GetAttachments()[0].GetSizeBytes())

	gotCreatedAtt := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    created.GetId(),
		AttachmentId: created.GetAttachments()[0].GetId(),
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, "empty-create.txt", gotCreatedAtt.GetFilename())
	assert.Empty(t, gotCreatedAtt.GetData())
	assert.EqualValues(t, 0, gotCreatedAtt.GetSizeBytes())

	// Edit to keep the first 0-byte attachment and add a second 0-byte attachment.
	edited := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		KeepAttachmentIds: []string{created.GetAttachments()[0].GetId()},
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          created.GetId(),
			WorkspaceId: "ws-empty-att",
			Anchor:      anchor,
			Body:        "Empty file attached on edit.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "empty-edit.txt", MimeType: "text/plain", Data: nil, SizeBytes: 0},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.Len(t, edited.GetAttachments(), 2)
	assert.Equal(t, "empty-create.txt", edited.GetAttachments()[0].GetFilename())
	assert.Equal(t, "empty-edit.txt", edited.GetAttachments()[1].GetFilename())
	assert.EqualValues(t, 0, edited.GetAttachments()[1].GetSizeBytes())

	// Claim returns both 0-byte attachments cleanly.
	claimed := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-empty-att",
		AgentId:     "agent-1",
		Ids:         []string{created.GetId()},
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	require.Len(t, claimed.GetComments(), 1)
	require.Len(t, claimed.GetComments()[0].GetAttachments(), 2)
	assert.Empty(t, claimed.GetComments()[0].GetAttachments()[0].GetData())
	assert.Empty(t, claimed.GetComments()[0].GetAttachments()[1].GetData())
	f.release(claimed.GetClaimId())
}

func TestListReviewDraftComments_WorkspaceUnionAndSecurity(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	// Ensure f.repo is inside HomeDir for checkout_paths tests.
	f.svc.HomeDir = filepath.Dir(f.repo)

	// CLI-created branch draft (workspace_id == "")
	cliDraft := f.draft("from cli")
	// Workspace draft on the same branch
	wsBranchDraft := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor:      newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
			Body:        "from ws",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "a.bin", MimeType: "application/octet-stream", Data: []byte("bytes")},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	// Another workspace's draft on the same branch must NOT bleed into ws-1.
	_ = decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-2",
			Anchor:      newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
			Body:        "from ws-2",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()

	nonGitDir := filepath.Join(f.svc.HomeDir, "not-a-repo")
	require.NoError(t, os.MkdirAll(nonGitDir, 0o755))
	missingDir := filepath.Join(f.svc.HomeDir, "does-not-exist")

	// Workspace list unions ws-1 + CLI drafts on checkout_paths while skipping non-Git/missing paths best-effort.
	listed := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId:   "ws-1",
		CheckoutPaths: []string{f.repo, f.repo, nonGitDir, missingDir},
	}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	require.Len(t, listed, 2)
	ids := []string{listed[0].GetId(), listed[1].GetId()}
	assert.ElementsMatch(t, []string{cliDraft.GetId(), wsBranchDraft.GetId()}, ids)
	for _, c := range listed {
		for _, att := range c.GetAttachments() {
			assert.Empty(t, att.GetData(), "ListReviewDraftComments returns metadata only")
		}
	}

	// Excess checkout_paths (> 64) rejected with InvalidArgument.
	tooMany := make([]string, contracts.MaxCheckoutRootPaths+1)
	for i := range tooMany {
		tooMany[i] = f.repo
	}
	assert.Equal(t, codeInvalidArgument, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId:   "ws-1",
		CheckoutPaths: tooMany,
	})).code)

	// Invalid/traversal checkout_paths rejected with PermissionDenied.
	assert.Equal(t, codePermissionDenied, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId:   "ws-1",
		CheckoutPaths: []string{f.repo + "/../escape"},
	})).code)

	// Agent callers cannot query workspace_id or checkout_paths.
	for name, req := range map[string]*leapmuxv1.ListReviewDraftCommentsRequest{
		"workspace_id":   {WorkspaceId: "ws-1"},
		"checkout_paths": {Path: f.repo, CheckoutPaths: []string{f.repo}},
	} {
		w := newTestWriter()
		dispatchWithCaller(f.d, agentTabCaller("agent-1"), leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, req, w)
		assert.Equal(t, testError{code: codePermissionDenied, message: msgReviewWorkspaceByAgent}, f.refusal(w), name)
	}
}

func TestReviewDraftComments_SecurityAndDestructiveGuards(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	f.svc.HomeDir = filepath.Dir(f.repo)

	ws1Draft := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor:      newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
			Body:        "Owner ws-1 draft.",
			Attachments: []*leapmuxv1.ReviewDraftAttachment{
				{Filename: "secret.txt", MimeType: "text/plain", Data: []byte("private-bytes")},
			},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.Len(t, ws1Draft.GetAttachments(), 1)
	ws1AttID := ws1Draft.GetAttachments()[0].GetId()

	ws2BranchDraft := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-2",
			Anchor:      newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
			Body:        "Owner ws-2 branch draft.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()

	ws2ChatDraft := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-2",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
					ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-2", AgentTitle: "Codex", MessageSeq: 2},
				},
			},
			Body: "Owner ws-2 chat draft.",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()

	// Cross-user RPC boundary: a second user caller is rejected with PermissionDenied on every RPC.
	otherUser := userid.MustNew("user-2")
	for name, tc := range map[string]struct {
		method string
		req    proto.Message
	}{
		"list workspace": {
			method: leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure,
			req:    &leapmuxv1.ListReviewDraftCommentsRequest{WorkspaceId: "ws-1", CheckoutPaths: []string{f.repo}},
		},
		"save create": {
			method: leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure,
			req: &leapmuxv1.SaveReviewDraftCommentRequest{
				Comment: &leapmuxv1.ReviewDraftComment{
					WorkspaceId: "ws-1",
					Anchor:      ws2ChatDraft.GetAnchor(),
					Body:        "Other user create.",
				},
			},
		},
		"save edit": {
			method: leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure,
			req: &leapmuxv1.SaveReviewDraftCommentRequest{
				Comment: &leapmuxv1.ReviewDraftComment{
					Id:          ws1Draft.GetId(),
					WorkspaceId: "ws-1",
					Anchor:      ws1Draft.GetAnchor(),
					Body:        "Other user overwrite.",
				},
			},
		},
		"get attachment": {
			method: leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure,
			req:    &leapmuxv1.GetReviewDraftAttachmentRequest{CommentId: ws1Draft.GetId(), AttachmentId: ws1AttID},
		},
		"claim": {
			method: leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure,
			req:    &leapmuxv1.ClaimReviewDraftCommentsRequest{WorkspaceId: "ws-1", AgentId: "agent-1", Ids: []string{ws1Draft.GetId()}},
		},
		"delete": {
			method: leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure,
			req:    &leapmuxv1.DeleteReviewDraftCommentsRequest{Ids: []string{ws1Draft.GetId()}},
		},
	} {
		w := newTestWriter()
		dispatchAs(f.d, otherUser, tc.method, tc.req, w)
		assert.Equal(t, codePermissionDenied, f.refusal(w).code, name)
	}

	// Cross-user DB isolation: handler queries filter strictly by caller user_id.
	otherCaller := channel.LocalAgentCaller(otherUser)
	listW := newTestWriter()
	f.svc.handleListReviewDraftComments(t.Context(), otherCaller, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId:   "ws-1",
		CheckoutPaths: []string{f.repo},
	}, listW)
	assert.Empty(t, decodeResponse(t, listW, &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments())

	editW := newTestWriter()
	f.svc.handleSaveReviewDraftComment(t.Context(), otherCaller, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          ws1Draft.GetId(),
			WorkspaceId: "ws-1",
			Anchor:      ws1Draft.GetAnchor(),
			Body:        "Direct handler overwrite.",
		},
	}, editW)
	assert.Equal(t, codeNotFound, f.refusal(editW).code)

	attW := newTestWriter()
	f.svc.handleGetReviewDraftAttachment(t.Context(), otherCaller, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    ws1Draft.GetId(),
		AttachmentId: ws1AttID,
	}, attW)
	assert.Equal(t, codeNotFound, f.refusal(attW).code)

	claimW := newTestWriter()
	f.svc.handleClaimReviewDraftComments(t.Context(), otherCaller, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId:   "ws-1",
		CheckoutPaths: []string{f.repo},
		AgentId:       "agent-1",
		Ids:           []string{ws1Draft.GetId()},
	}, claimW)
	assert.Equal(t, reviewDraftsGone, f.refusal(claimW))

	delW := newTestWriter()
	f.svc.handleDeleteReviewDraftComments(t.Context(), otherCaller, &leapmuxv1.DeleteReviewDraftCommentsRequest{
		Ids: []string{ws1Draft.GetId()},
	}, delW)
	assert.Empty(t, delW.rejections())

	// Owner's draft and attachment remain completely intact after all cross-user attempts.
	ownerList := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId: "ws-1",
	}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	require.Len(t, ownerList, 1)
	assert.Equal(t, "Owner ws-1 draft.", ownerList[0].GetBody())
	ownerAtt := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    ws1Draft.GetId(),
		AttachmentId: ws1AttID,
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, []byte("private-bytes"), ownerAtt.GetData())

	// Cross-workspace claim refusal: claiming ws-2 drafts with WorkspaceId "ws-1" fails with Aborted
	// even when checkout_paths includes the shared repo, and acquires no claim lock.
	for name, targetID := range map[string]string{
		"ws-2 branch draft": ws2BranchDraft.GetId(),
		"ws-2 chat draft":   ws2ChatDraft.GetId(),
	} {
		crossClaim := f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
			WorkspaceId:   "ws-1",
			CheckoutPaths: []string{f.repo},
			AgentId:       "agent-1",
			Ids:           []string{targetID},
		})
		assert.Equal(t, reviewDraftsGone, f.refusal(crossClaim), name)
	}
	ws2Claim := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-2",
		AgentId:     "agent-2",
		Ids:         []string{ws2BranchDraft.GetId(), ws2ChatDraft.GetId()},
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	require.Len(t, ws2Claim.GetComments(), 2)
	f.release(ws2Claim.GetClaimId())

	// Destructive guard: deleting a claimed draft without its claim_id is refused and preserves attachments;
	// deleting with the active claim_id succeeds and cascade-deletes attachments.
	ws1Claim := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-1",
		AgentId:     "agent-1",
		Ids:         []string{ws1Draft.GetId()},
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	assert.Equal(t, reviewClaimed, f.refusal(f.remove("", ws1Draft.GetId())))
	assert.Equal(t, reviewClaimed, f.refusal(f.remove("wrong-claim", ws1Draft.GetId())))

	stillThere := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    ws1Draft.GetId(),
		AttachmentId: ws1AttID,
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, []byte("private-bytes"), stillThere.GetData())

	require.Empty(t, f.remove(ws1Claim.GetClaimId(), ws1Draft.GetId()).rejections())
	assert.Empty(t, decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{
		WorkspaceId: "ws-1",
	}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments())
	assert.Equal(t, codeNotFound, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    ws1Draft.GetId(),
		AttachmentId: ws1AttID,
	})).code, "deleting a comment cascade-deletes its attachments")
}

type rejectingClaimWriter struct {
	*testResponseWriter
	budget  int
	reject  bool
	sendErr error
}

func (w *rejectingClaimWriter) MaxPayloadBudget() int { return w.budget }

func (w *rejectingClaimWriter) SendResponse(resp *leapmuxv1.InnerRpcResponse) error {
	if w.sendErr != nil {
		return w.sendErr
	}
	if w.reject {
		return channel.ErrMessageRejected
	}
	return w.testResponseWriter.SendResponse(resp)
}

func TestClaimReviewDraftComments_PreLockValidationAndRejectedRelease(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)

	// Save two drafts with 6 MiB each (each valid alone under 10 MiB, combined 12 MiB > 10 MiB).
	bigBytes := bytes.Repeat([]byte("a"), 6*1024*1024)
	saveBig := func(body string) *leapmuxv1.ReviewDraftComment {
		return decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
			Comment: &leapmuxv1.ReviewDraftComment{
				WorkspaceId: "ws-big",
				Anchor: &leapmuxv1.ReviewCommentAnchor{
					Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
						ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-1", AgentTitle: "Claude", MessageSeq: 1},
					},
				},
				Body: body,
				Attachments: []*leapmuxv1.ReviewDraftAttachment{
					{Filename: body + ".bin", MimeType: "application/octet-stream", Data: bigBytes},
				},
			},
		}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	}
	d1 := saveBig("one")
	d2 := saveBig("two")

	// Claiming both together exceeds 10 MiB: returns InvalidArgument WITHOUT acquiring the 60s lock.
	oversizeResp := f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-big",
		AgentId:     "agent-1",
		Ids:         []string{d1.GetId(), d2.GetId()},
	})
	assert.Equal(t, codeInvalidArgument, f.refusal(oversizeResp).code)

	// Because no lock was acquired, claiming d1 alone succeeds immediately (with part 1/2).
	c1 := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-big",
		AgentId:     "agent-1",
		Ids:         []string{d1.GetId()},
		PartIndex:   1,
		PartCount:   2,
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	require.Len(t, c1.GetComments(), 1)
	require.Len(t, c1.GetComments()[0].GetAttachments(), 1)
	assert.Len(t, c1.GetComments()[0].GetAttachments()[0].GetData(), len(bigBytes))
	f.release(c1.GetClaimId())

	dispatchClaimWithWriter := func(w channel.ResponseWriter, req *leapmuxv1.ClaimReviewDraftCommentsRequest) {
		t.Helper()
		payload, err := proto.Marshal(req)
		require.NoError(t, err)
		f.d.DispatchWith(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure,
			Payload: payload,
		}, w)
	}

	// Channel payload budget overflow also fails pre-lock without holding a claim.
	smallBudgetWriter := &rejectingClaimWriter{testResponseWriter: newTestWriter(), budget: 1024}
	dispatchClaimWithWriter(smallBudgetWriter, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-big",
		AgentId:     "agent-1",
		Ids:         []string{d1.GetId()},
	})
	assert.Equal(t, codeInvalidArgument, f.refusal(smallBudgetWriter.testResponseWriter).code)

	// A send rejected by the channel releases the claim immediately so a retry succeeds.
	rejectWriter := &rejectingClaimWriter{testResponseWriter: newTestWriter(), budget: contracts.MaxMessageSize, reject: true}
	dispatchClaimWithWriter(rejectWriter, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-big",
		AgentId:     "agent-1",
		Ids:         []string{d1.GetId()},
	})
	assert.Equal(t, int32(codes.ResourceExhausted), f.refusal(rejectWriter.testResponseWriter).code)

	// Claim is released so d1 can be claimed again immediately.
	retryClaim := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-big",
		AgentId:     "agent-1",
		Ids:         []string{d1.GetId()},
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	assert.NotEmpty(t, retryClaim.GetClaimId())
	f.release(retryClaim.GetClaimId())

	// Over 100 attachments across two drafts fails pre-lock.
	makeManyAtts := func(prefix string, count int) *leapmuxv1.ReviewDraftComment {
		atts := make([]*leapmuxv1.ReviewDraftAttachment, count)
		for i := range count {
			atts[i] = &leapmuxv1.ReviewDraftAttachment{
				Filename: fmt.Sprintf("%s-%d.txt", prefix, i),
				MimeType: "text/plain",
				Data:     []byte("x"),
			}
		}
		return decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
			Comment: &leapmuxv1.ReviewDraftComment{
				WorkspaceId: "ws-many",
				Anchor: &leapmuxv1.ReviewCommentAnchor{
					Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
						ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-1", AgentTitle: "Claude", MessageSeq: 1},
					},
				},
				Body:        prefix,
				Attachments: atts,
			},
		}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	}
	m1 := makeManyAtts("m1", 60)
	m2 := makeManyAtts("m2", 50)
	assert.Equal(t, codeInvalidArgument, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-many",
		AgentId:     "agent-1",
		Ids:         []string{m1.GetId(), m2.GetId()},
	})).code)
	// Neither m1 nor m2 was locked.
	m1Claim := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-many",
		AgentId:     "agent-1",
		Ids:         []string{m1.GetId()},
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	f.release(m1Claim.GetClaimId())

	// Invalid part_index / part_count combinations are rejected.
	for _, tc := range []struct{ idx, cnt int32 }{{1, 1}, {0, 2}, {3, 2}, {1, 0}} {
		resp := f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
			WorkspaceId: "ws-many",
			AgentId:     "agent-1",
			Ids:         []string{m1.GetId()},
			PartIndex:   tc.idx,
			PartCount:   tc.cnt,
		})
		assert.Equal(t, codeInvalidArgument, f.refusal(resp).code)
	}
}

func (f *reviewFixture) draft(body string) *leapmuxv1.ReviewDraftComment {
	f.t.Helper()
	return decodeResponse(f.t, f.save(&leapmuxv1.ReviewDraftComment{
		Anchor: newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
		Body:   body,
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
	require.Len(t, claim.GetComments(), 2, "the third comment is not part of the message")
	assert.Equal(t, "feat", claim.GetComments()[0].GetBranchName())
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
	again := func(agentID string, partIdx, partCnt int32, ids ...string) []string {
		claim := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
			Path:      f.repo,
			AgentId:   agentID,
			Ids:       ids,
			PartIndex: partIdx,
			PartCount: partCnt,
		}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
		f.release(claim.GetClaimId())
		return claim.GetInputIds()
	}
	first := again("agent-1", 0, 0, one.GetId(), two.GetId())
	assert.Len(t, first, 3)
	assert.NotEqual(t, first[0], first[1])
	for _, inputID := range first {
		assert.True(t, id.IsGenerated(inputID))
	}
	assert.Equal(t, first, again("agent-1", 0, 0, two.GetId(), one.GetId()), "a retry, also from another device")
	assert.NotEqual(t, first, again("agent-2", 0, 0, one.GetId(), two.GetId()))
	assert.NotEqual(t, first, again("agent-1", 0, 0, one.GetId()))
	assert.NotEqual(t, first, again("agent-1", 1, 2, one.GetId(), two.GetId()), "chunk part coordinates alter input IDs")
	two.Body = "two, please"
	decodeResponse(t, f.save(two), &leapmuxv1.SaveReviewDraftCommentResponse{})
	afterBody := again("agent-1", 0, 0, one.GetId(), two.GetId())
	assert.NotEqual(t, first, afterBody, "another text is another message")

	// Quoted hunk changes alter input_ids.
	twoWithHunk := proto.CloneOf(two)
	twoWithHunk.QuotedHunk = "+added line"
	savedWithHunk := decodeResponse(t, f.save(twoWithHunk), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	afterHunk := again("agent-1", 0, 0, one.GetId(), savedWithHunk.GetId())
	assert.NotEqual(t, afterBody, afterHunk, "different quoted_hunk produces different input IDs")

	// Attachment byte, filename, and mime_type changes each alter input_ids.
	twoWithAtt := proto.CloneOf(savedWithHunk)
	twoWithAtt.Attachments = []*leapmuxv1.ReviewDraftAttachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("v1")}}
	savedWithAtt := decodeResponse(t, f.save(twoWithAtt), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	withV1 := again("agent-1", 0, 0, one.GetId(), savedWithAtt.GetId())

	twoWithAtt2 := proto.CloneOf(savedWithAtt)
	twoWithAtt2.Attachments = []*leapmuxv1.ReviewDraftAttachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("v2")}}
	savedWithAtt2 := decodeResponse(t, f.save(twoWithAtt2), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	withV2 := again("agent-1", 0, 0, one.GetId(), savedWithAtt2.GetId())
	assert.NotEqual(t, withV1, withV2, "different attachment bytes produce different input IDs")

	twoWithRenamedAtt := proto.CloneOf(savedWithAtt2)
	twoWithRenamedAtt.Attachments = []*leapmuxv1.ReviewDraftAttachment{{Filename: "renamed.txt", MimeType: "text/plain", Data: []byte("v2")}}
	savedWithRenamedAtt := decodeResponse(t, f.save(twoWithRenamedAtt), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	withRenamed := again("agent-1", 0, 0, one.GetId(), savedWithRenamedAtt.GetId())
	assert.NotEqual(t, withV2, withRenamed, "different attachment filename produces different input IDs")

	twoWithMimeAtt := proto.CloneOf(savedWithRenamedAtt)
	twoWithMimeAtt.Attachments = []*leapmuxv1.ReviewDraftAttachment{{Filename: "renamed.txt", MimeType: "text/markdown", Data: []byte("v2")}}
	decodeResponse(t, f.save(twoWithMimeAtt), &leapmuxv1.SaveReviewDraftCommentResponse{})
	withNewMime := again("agent-1", 0, 0, one.GetId(), savedWithRenamedAtt.GetId())
	assert.NotEqual(t, withRenamed, withNewMime, "different attachment mime_type produces different input IDs")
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
// expected_revisions prevents the delayed delete from wiping out the newer revision and its attachments.
func TestDeleteReviewDraftComments_PreservesEditedDraftAfterClaimExpiry(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	one := decodeResponse(t, f.save(&leapmuxv1.ReviewDraftComment{
		Anchor: newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
		Body:   "one",
		Attachments: []*leapmuxv1.ReviewDraftAttachment{
			{Filename: "one-v1.txt", MimeType: "text/plain", Data: []byte("one-v1")},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	two := decodeResponse(t, f.save(&leapmuxv1.ReviewDraftComment{
		Anchor: newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 2, 2),
		Body:   "two",
		Attachments: []*leapmuxv1.ReviewDraftAttachment{
			{Filename: "two-v1.txt", MimeType: "text/plain", Data: []byte("two-v1")},
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.EqualValues(t, 1, one.GetRevision())
	assert.EqualValues(t, 1, two.GetRevision())
	require.Len(t, one.GetAttachments(), 1)
	require.Len(t, two.GetAttachments(), 1)
	oneAtt1ID := one.GetAttachments()[0].GetId()
	twoAtt1ID := two.GetAttachments()[0].GetId()

	claim := f.claimed("agent-1", one.GetId(), two.GetId())
	// Let the claim expire, then edit `one` to revision 2 (keeping its attachment and adding a second)
	// while leaving `two` at revision 1.
	f.clock.Set(f.now.Add(reviewClaimDuration)).MustWait(t.Context())
	edited := proto.CloneOf(one)
	edited.Body = "edited after claim expiry"
	edited.Attachments = []*leapmuxv1.ReviewDraftAttachment{
		{Filename: "one-v2.txt", MimeType: "text/plain", Data: []byte("one-v2")},
	}
	saved := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path:              f.repo,
		KeepAttachmentIds: []string{oneAtt1ID},
		Comment:           edited,
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	require.EqualValues(t, 2, saved.GetRevision())
	require.Len(t, saved.GetAttachments(), 2)
	oneAtt2ID := saved.GetAttachments()[1].GetId()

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
	require.Len(t, remaining[0].GetAttachments(), 2)

	// Both attachments of the preserved draft remain downloadable; the deleted draft's attachment is gone.
	gotOneAtt1 := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    one.GetId(),
		AttachmentId: oneAtt1ID,
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, []byte("one-v1"), gotOneAtt1.GetData())
	gotOneAtt2 := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    one.GetId(),
		AttachmentId: oneAtt2ID,
	}), &leapmuxv1.GetReviewDraftAttachmentResponse{}).GetAttachment()
	assert.Equal(t, []byte("one-v2"), gotOneAtt2.GetData())
	assert.Equal(t, codeNotFound, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId:    two.GetId(),
		AttachmentId: twoAtt1ID,
	})).code)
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

// reviewSignals subscribes caller to the events of the Worker, and collects ReviewChanged events.
func (f *reviewFixture) reviewSignals(caller channel.Caller) <-chan *leapmuxv1.ReviewChanged {
	f.t.Helper()
	booted, signals := make(chan struct{}), make(chan *leapmuxv1.ReviewChanged, 16)
	writer := &syncBroadcastInspectWriter{testResponseWriter: newTestWriter(), onStream: func(frame *leapmuxv1.InnerStreamMessage) {
		var event leapmuxv1.WorkerPrivateEvent
		if frame.GetEnd() || proto.Unmarshal(frame.GetPayload(), &event) != nil {
			return
		}
		if event.GetStateUpdate().GetBootstrapComplete() != nil {
			close(booted)
		}
		if changed := event.GetStateUpdate().GetReviewChanged(); changed != nil {
			signals <- changed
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
	listed := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, &leapmuxv1.ListGitBranchChangesRequest{Path: f.repo}), &leapmuxv1.ListGitBranchChangesResponse{})
	owner := channel.LocalAgentCaller(userid.MustNew("user-1"))
	apps := []<-chan *leapmuxv1.ReviewChanged{f.reviewSignals(owner), f.reviewSignals(owner)}
	agent := f.reviewSignals(agentTabCaller("agent-1"))
	expectBranch := func(write, branch string) {
		t.Helper()
		for _, app := range apps {
			got := testutil.Receive(t, app, "the signal of "+write)
			assert.Equal(t, listed.GetRepoRoot(), got.GetRepoRoot())
			assert.Equal(t, branch, got.GetBranch())
		}
	}
	oid := workingOID(t, f.repo, "a.txt")
	decodeResponse(t, f.mark("a.txt", oid), &leapmuxv1.MarkFileReviewedResponse{})
	expectBranch("mark", "feat")
	f.call(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, &leapmuxv1.MarkFileReviewedRequest{Path: filepath.Join(f.repo, "a.txt")})
	expectBranch("unmark", "feat")
	draft := f.draft("one")
	expectBranch("save", "feat")
	draft.Body = "other"
	f.save(draft)
	expectBranch("change", "feat")
	claim := f.claimed("agent-1", draft.GetId())
	run(t, f.repo, "git", "switch", "-c", "another")
	f.remove(claim.GetClaimId(), draft.GetId())
	expectBranch("delete, from the branch of the comment", "feat")
	f.remove("", draft.GetId())
	f.mark("a.txt", "another content")

	// Nothing follows for the last two calls, which changed nothing. The next change proves it.
	f.draft("two")
	expectBranch("save", "another")

	// Workspace-scoped draft emits workspace_id and still does not wake agents.
	wsSaved := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-notify",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
					ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-1", AgentTitle: "Claude", MessageSeq: 1},
				},
			},
			Body: "ws comment",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	for _, app := range apps {
		got := testutil.Receive(t, app, "workspace save")
		assert.Equal(t, "ws-notify", got.GetWorkspaceId())
		assert.Empty(t, got.GetBranch())
	}
	f.remove("", wsSaved.GetId())
	for _, app := range apps {
		got := testutil.Receive(t, app, "workspace delete")
		assert.Equal(t, "ws-notify", got.GetWorkspaceId())
	}

	for _, app := range apps {
		assert.Empty(t, app)
	}
	assert.Empty(t, agent, "the review of the user wakes no agent")
}

func TestReview_NeedsABranch(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	oid := workingOID(t, f.repo, "a.txt")
	comment := &leapmuxv1.ReviewDraftComment{
		Anchor: newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
		Body:   "x",
	}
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
			Anchor: newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
			Body:   "x",
		}},
		leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure:   &leapmuxv1.ClaimReviewDraftCommentsRequest{Path: f.repo, Ids: []string{"draft-1"}, AgentId: "agent-2"},
		leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure: &leapmuxv1.ReleaseReviewDraftCommentsRequest{ClaimId: "claim-1"},
		leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure:  &leapmuxv1.DeleteReviewDraftCommentsRequest{},
	} {
		w := newTestWriter()
		dispatchWithCaller(f.d, agentTabCaller("agent-1"), procedure, request, w)
		assert.Equal(t, testError{code: codePermissionDenied, message: msgReviewByAgent}, f.refusal(w), procedure)
	}
	// Agent cannot download private draft attachments.
	attW := newTestWriter()
	dispatchWithCaller(f.d, agentTabCaller("agent-1"), leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, &leapmuxv1.GetReviewDraftAttachmentRequest{
		CommentId: "draft-1", AttachmentId: "att-1",
	}, attW)
	assert.Equal(t, testError{code: codePermissionDenied, message: msgReviewWorkspaceByAgent}, f.refusal(attW))

	// An agent can read the branch review marks.
	w := newTestWriter()
	dispatchWithCaller(f.d, agentTabCaller("agent-1"), leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, &leapmuxv1.ListReviewMarksRequest{Path: f.repo}, w)
	assert.Len(t, decodeResponse(t, w, &leapmuxv1.ListReviewMarksResponse{}).GetMarks(), 1)
}

func TestSaveReviewDraftComment_ScopeWorkingDirAnchorAndBudgetValidation(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	f.svc.HomeDir = filepath.Dir(f.repo)

	// Invalid workingDir (relative traversal) is rejected even when request.Path points to a valid Git repo.
	badDirAnchor := newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1)
	badDirAnchor.GetFileDiff().WorkingDir = "../escape-outside"
	refusal := f.refusal(f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor:      badDirAnchor,
			Body:        "invalid traversal workingDir",
		},
	}))
	assert.Equal(t, codePermissionDenied, refusal.code)

	// Create a workspace-scoped file_diff comment.
	saved := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor:      newFileDiffAnchor("a.txt", leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW, 0, 0, 1, 1),
			Body:        "original",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()

	// Update with empty workspace_id and empty path is refused.
	assert.Equal(t, codeInvalidArgument, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:     saved.GetId(),
			Anchor: saved.GetAnchor(),
			Body:   "hijack without scope",
		},
	})).code)

	// Update with a mismatched workspace_id is refused with NotFound (does not leak existence).
	assert.Equal(t, codeNotFound, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          saved.GetId(),
			WorkspaceId: "ws-other",
			Anchor:      saved.GetAnchor(),
			Body:        "cross-workspace overwrite",
		},
	})).code)

	// Mutating a file anchor into a non-file anchor is refused.
	assert.Equal(t, codeInvalidArgument, f.refusal(f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Path: f.repo,
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          saved.GetId(),
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
					Artifact: &leapmuxv1.ArtifactAnchor{
						ArtifactId:         "art-1",
						ArtifactRevisionId: "rev-1",
						ArtifactOrdinal:    1,
						ArtifactTitle:      "Spec",
					},
				},
			},
			Body: "cross-family mutation",
		},
	})).code)

	// Saving a comment whose prospective claim response exceeds the sender payload budget is refused.
	smallWriter := &rejectingClaimWriter{testResponseWriter: newTestWriter(), budget: 256}
	smallPayload, err := proto.Marshal(&leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
					ChatMessage: &leapmuxv1.ChatMessageAnchor{
						AgentId:    "agent-1",
						AgentTitle: "Reviewer",
						MessageSeq: 1,
						QuoteExact: strings.Repeat("q", 512),
					},
				},
			},
			Body: "oversized for small transport budget",
		},
	})
	require.NoError(t, err)
	f.d.DispatchWith(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure,
		Payload: smallPayload,
	}, smallWriter)
	assert.Equal(t, codeInvalidArgument, f.refusal(smallWriter.testResponseWriter).code)
}

func TestClaimReviewDraftComments_ReleasesOnAnySendFailure(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	saved := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-transport",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
					ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-1", AgentTitle: "Agent", MessageSeq: 1},
				},
			},
			Body: "draft",
		},
	}), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()

	// Non-ErrMessageRejected send failure (e.g. ErrTransportGone) still releases the claim immediately.
	goneWriter := &rejectingClaimWriter{
		testResponseWriter: newTestWriter(),
		budget:             contracts.MaxMessageSize,
		sendErr:            channel.ErrTransportGone,
	}
	gonePayload, err := proto.Marshal(&leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-transport",
		AgentId:     "agent-1",
		Ids:         []string{saved.GetId()},
	})
	require.NoError(t, err)
	f.d.DispatchWith(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure,
		Payload: gonePayload,
	}, goneWriter)

	// Immediate follow-up claim succeeds rather than waiting 60s for claim expiry.
	retryClaim := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, &leapmuxv1.ClaimReviewDraftCommentsRequest{
		WorkspaceId: "ws-transport",
		AgentId:     "agent-1",
		Ids:         []string{saved.GetId()},
	}), &leapmuxv1.ClaimReviewDraftCommentsResponse{})
	assert.NotEmpty(t, retryClaim.GetClaimId())
	f.release(retryClaim.GetClaimId())
}

func TestSaveReviewDraftCommentHelpers_RejectUnmintedOwner(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	anchor := &leapmuxv1.ReviewCommentAnchor{
		Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
			ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "agent-1", AgentTitle: "Agent", MessageSeq: 1},
		},
	}

	_, _, err := f.svc.saveNewReviewDraftComment(t.Context(), userid.UserID{}, "ws-unminted", &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-unminted",
			Anchor:      anchor,
			Body:        "should fail",
		},
	}, contracts.MaxMessageSize)
	statusErr, ok := errors.AsType[*rpcStatusError](err)
	require.True(t, ok, "expected rpcStatusError, got %v", err)
	assert.Equal(t, codes.PermissionDenied, statusErr.code)

	_, _, alreadySent, err := f.svc.updateExistingReviewDraftComment(t.Context(), userid.UserID{}, "ws-unminted", &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			Id:          "nonexistent",
			WorkspaceId: "ws-unminted",
			Anchor:      anchor,
			Body:        "should fail",
		},
	}, contracts.MaxMessageSize, newTestWriter())
	assert.False(t, alreadySent)
	statusErr, ok = errors.AsType[*rpcStatusError](err)
	require.True(t, ok, "expected rpcStatusError, got %v", err)
	assert.Equal(t, codes.PermissionDenied, statusErr.code)

	w := newTestWriter()
	f.svc.handleSaveReviewDraftComment(t.Context(), channel.Caller{}, &leapmuxv1.SaveReviewDraftCommentRequest{
		Comment: &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-unminted",
			Anchor:      anchor,
			Body:        "should fail",
		},
	}, w)
	assert.Equal(t, int32(codes.PermissionDenied), f.refusal(w).code)
}

// Code inside the Worker can build an anchor with a kind and no message, which no encoded request holds.
func TestInvalidAnchorStructure_RefusesAnAbsentMessage(t *testing.T) {
	t.Parallel()
	for want, anchor := range map[string]*leapmuxv1.ReviewCommentAnchor{
		"comment file_path is required":           {Target: &leapmuxv1.ReviewCommentAnchor_FileLines{}},
		"comment.anchor.artifact is required":     {Target: &leapmuxv1.ReviewCommentAnchor_Artifact{}},
		"comment.anchor.chat_message is required": {Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{}},
		"comment.anchor.terminal is required":     {Target: &leapmuxv1.ReviewCommentAnchor_Terminal{}},
		"comment.anchor is required":              nil,
	} {
		refusal := invalidAnchorStructure(anchor, "x")
		require.NotNil(t, refusal, want)
		assert.Equal(t, codes.InvalidArgument, refusal.code)
		assert.Equal(t, want, refusal.message)
	}
}

func TestReviewDraftComments_TerminalAnchor(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t)
	save := func(comment *leapmuxv1.ReviewDraftComment) *testResponseWriter {
		return f.call(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{Comment: comment})
	}
	comment := func(edit func(*leapmuxv1.ReviewDraftComment, *leapmuxv1.TerminalAnchor)) *leapmuxv1.ReviewDraftComment {
		anchor := &leapmuxv1.TerminalAnchor{TerminalId: "term-1", TerminalTitle: "Build", WorkingDir: "/gone", LineCount: 2}
		draft := &leapmuxv1.ReviewDraftComment{
			WorkspaceId: "ws-1", Body: "Why does this fail?", QuotedHunk: "FAIL\nexit 1",
			Anchor: &leapmuxv1.ReviewCommentAnchor{Target: &leapmuxv1.ReviewCommentAnchor_Terminal{Terminal: anchor}},
		}
		if edit != nil {
			edit(draft, anchor)
		}
		return draft
	}

	saved := decodeResponse(t, save(comment(nil)), &leapmuxv1.SaveReviewDraftCommentResponse{}).GetComment()
	assert.True(t, proto.Equal(comment(nil).GetAnchor(), saved.GetAnchor()), "the Worker never resolves working_dir")
	edited := comment(func(draft *leapmuxv1.ReviewDraftComment, anchor *leapmuxv1.TerminalAnchor) {
		draft.Id = saved.GetId()
		draft.Body = "Changed."
		anchor.TerminalTitle = "Tests"
		anchor.LineCount = 1
	})
	decodeResponse(t, save(edited), &leapmuxv1.SaveReviewDraftCommentResponse{})
	listed := decodeResponse(t, f.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{WorkspaceId: "ws-1"}), &leapmuxv1.ListReviewDraftCommentsResponse{}).GetComments()
	require.Len(t, listed, 1)
	assert.Equal(t, "Changed.", listed[0].GetBody())
	assert.Equal(t, "FAIL\nexit 1", listed[0].GetQuotedHunk())
	assert.True(t, proto.Equal(edited.GetAnchor(), listed[0].GetAnchor()))

	for name, edit := range map[string]func(*leapmuxv1.ReviewDraftComment, *leapmuxv1.TerminalAnchor){
		"no workspace":       func(d *leapmuxv1.ReviewDraftComment, _ *leapmuxv1.TerminalAnchor) { d.WorkspaceId = "" },
		"no selected text":   func(d *leapmuxv1.ReviewDraftComment, _ *leapmuxv1.TerminalAnchor) { d.QuotedHunk = "" },
		"no ID":              func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.TerminalId = "" },
		"no title":           func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.TerminalTitle = "" },
		"no lines":           func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.LineCount = 0 },
		"negative lines":     func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.LineCount = -1 },
		"NUL in the ID":      func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.TerminalId = "a\x00" },
		"NUL in the title":   func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.TerminalTitle = "a\x00" },
		"NUL in the folder":  func(_ *leapmuxv1.ReviewDraftComment, a *leapmuxv1.TerminalAnchor) { a.WorkingDir = "a\x00" },
		"NUL in the excerpt": func(d *leapmuxv1.ReviewDraftComment, _ *leapmuxv1.TerminalAnchor) { d.QuotedHunk = "a\x00" },
	} {
		assert.Equal(t, codeInvalidArgument, f.refusal(save(comment(edit))).code, name)
	}
}
