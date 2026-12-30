package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
)

// reviewClaimDuration is longer than a send takes. When a client disappears during one, nobody
// can send or change its comments for this time.
const reviewClaimDuration = time.Minute

// reviewInputIDs is how many input IDs a claim offers. The second one serves a message that
// somebody removed from the queue of the agent, and each further one a repetition of that.
const reviewInputIDs = 3

var (
	errReviewClaimed       = errors.New("another client sends these comments")
	errReviewDraftsChanged = errors.New("a comment is gone")
)

// reviewClaims reserves draft comments for one send at a time, so two devices never send the same
// one. The claims are only in memory. After a restart of the Worker, the input IDs still keep the
// same message from arriving twice.
//
// One case stays open: a client sends the comments and disappears before it deletes them. After
// the claim ends, another device can send them to a different agent, because the Worker cannot
// know that the first agent has them. That agent can run on another Worker.
//
// Each method holds the lock during its database call, so no claim starts between the check and
// the change.
type reviewClaims struct {
	mu sync.Mutex
	// held is keyed by the ID of the comment.
	held map[string]reviewClaim
}

type reviewClaim struct {
	id    string
	until time.Time
}

// otherHoldsLocked reports whether a claim other than claimID holds one of the comments.
func (c *reviewClaims) otherHoldsLocked(now time.Time, claimID string, comments []string) bool {
	return slices.ContainsFunc(comments, func(comment string) bool {
		claim, ok := c.held[comment]
		return ok && claim.id != claimID && now.Before(claim.until)
	})
}

// take claims the comments after read confirmed that they exist, and returns the ID of the claim.
func (c *reviewClaims) take(now time.Time, comments []string, read func() error) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.otherHoldsLocked(now, "", comments) {
		return "", errReviewClaimed
	}
	if err := read(); err != nil {
		return "", err
	}
	if c.held == nil {
		c.held = map[string]reviewClaim{}
	}
	for comment, claim := range c.held {
		if !now.Before(claim.until) {
			delete(c.held, comment)
		}
	}
	claim := reviewClaim{id: id.Generate(), until: now.Add(reviewClaimDuration)}
	for _, comment := range comments {
		c.held[comment] = claim
	}
	return claim.id, nil
}

// change runs apply, which changes or deletes the comments, unless another claim holds one of them.
func (c *reviewClaims) change(now time.Time, claimID string, comments []string, apply func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.otherHoldsLocked(now, claimID, comments) {
		return errReviewClaimed
	}
	return apply()
}

// release ends a claim. An unknown one already ended.
func (c *reviewClaims) release(claimID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for comment, claim := range c.held {
		if claim.id == claimID {
			delete(c.held, comment)
		}
	}
}

// reviewMessageInputIDs derives the input IDs for the message that holds the comments. The same
// comments with the same text, anchor, attachments, and chunk coordinates for the same agent always
// give the same IDs. So the queue of the agent recognizes a message that another device or an
// earlier attempt already sent, matching inputqueue's stored idempotency key 1:1.
func reviewMessageInputIDs(agentID string, partIndex, partCount int, comments []*leapmuxv1.ReviewDraftComment) []string {
	ordered := slices.Clone(comments)
	slices.SortFunc(ordered, func(a, b *leapmuxv1.ReviewDraftComment) int {
		return strings.Compare(a.GetId(), b.GetId())
	})
	parts := []string{
		agentID,
		strconv.Itoa(partIndex),
		strconv.Itoa(partCount),
	}
	for _, comment := range ordered {
		parts = append(parts,
			comment.GetId(),
			comment.GetRepoRoot(),
			comment.GetBranchName(),
		)
		parts = appendAnchorInputIDParts(parts, comment.GetAnchor())
		parts = append(parts,
			comment.GetQuotedHunk(),
			comment.GetBody(),
			strconv.Itoa(len(comment.GetAttachments())),
		)
		for _, att := range comment.GetAttachments() {
			sum := sha256.Sum256(att.GetData())
			parts = append(parts,
				att.GetFilename(),
				att.GetMimeType(),
				hex.EncodeToString(sum[:]),
			)
		}
	}
	inputIDs := make([]string, reviewInputIDs)
	for i := range inputIDs {
		inputIDs[i] = id.Derive("leapmux review message", append(slices.Clone(parts), strconv.Itoa(i+1))...)
	}
	return inputIDs
}

func appendAnchorInputIDParts(parts []string, anchor *leapmuxv1.ReviewCommentAnchor) []string {
	switch target := anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		a := target.FileDiff
		return append(parts,
			"file_diff",
			a.GetFilePath(),
			a.GetWorkingDir(),
			a.GetDiffBase(),
			a.GetSide().String(),
			strconv.FormatInt(int64(a.GetOldStartLine()), 10),
			strconv.FormatInt(int64(a.GetOldEndLine()), 10),
			strconv.FormatInt(int64(a.GetNewStartLine()), 10),
			strconv.FormatInt(int64(a.GetNewEndLine()), 10),
		)
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		a := target.FileLines
		return append(parts,
			"file_lines",
			a.GetFilePath(),
			a.GetWorkingDir(),
			a.GetDiffBase(),
			strconv.FormatInt(int64(a.GetStartLine()), 10),
			strconv.FormatInt(int64(a.GetEndLine()), 10),
		)
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		a := target.FileQuote
		return append(parts,
			"file_quote",
			a.GetFilePath(),
			a.GetWorkingDir(),
			strconv.FormatInt(int64(a.GetStartLine()), 10),
			strconv.FormatInt(int64(a.GetEndLine()), 10),
			a.GetQuoteExact(),
			a.GetQuotePrefix(),
			a.GetQuoteSuffix(),
		)
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		a := target.Artifact
		return append(parts,
			"artifact",
			a.GetArtifactId(),
			a.GetArtifactRevisionId(),
			strconv.FormatInt(int64(a.GetArtifactOrdinal()), 10),
			a.GetArtifactTitle(),
			a.GetElementId(),
			a.GetElementLabel(),
			a.GetQuoteExact(),
			a.GetQuotePrefix(),
			a.GetQuoteSuffix(),
		)
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		a := target.ChatMessage
		return append(parts,
			"chat_message",
			a.GetAgentId(),
			a.GetAgentTitle(),
			strconv.FormatInt(int64(a.GetMessageSeq()), 10),
			a.GetMessageId(),
			a.GetQuoteExact(),
			a.GetQuotePrefix(),
			a.GetQuoteSuffix(),
		)
	default:
		return append(parts, "unknown")
	}
}
