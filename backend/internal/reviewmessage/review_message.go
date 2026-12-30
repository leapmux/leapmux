// Package reviewmessage builds and partitions compiled review messages from
// universal ReviewDraftComment records. Both the Worker service and the
// `leapmux git review` CLI import it, and frontend/src/lib/reviewMessage.ts
// implements the same ordering, formatting, and chunking rules against
// testdata/review_message_conformance.json.
package reviewmessage

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Part describes the 1-based position of a chunk when an oversized review send
// is auto-chunked into multiple ordered messages. When Count <= 1, no part
// suffix is added to the header.
type Part struct {
	Index int
	Count int
}

// WorstCasePart reserves the worst-case " (part 9999/9999)" header suffix
// during single-comment save validation and chunk partitioning so chunking and
// save-time budgets stay consistent across Go and TypeScript.
var WorstCasePart = Part{Index: 9999, Count: 9999}

// anchorSortGroup groups comments stably by anchor family:
// files (0) -> artifacts (1) -> chat messages (2) -> unknown (3).
func anchorSortGroup(c *leapmuxv1.ReviewDraftComment) int {
	switch c.GetAnchor().GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff,
		*leapmuxv1.ReviewCommentAnchor_FileLines,
		*leapmuxv1.ReviewCommentAnchor_FileQuote:
		return 0
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		return 1
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		return 2
	default:
		return 3
	}
}

func fileSortKey(c *leapmuxv1.ReviewDraftComment) (path string, start, end int32) {
	switch target := c.GetAnchor().GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		a := target.FileDiff
		if a.GetSide() == leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD || a.GetNewStartLine() == 0 {
			return a.GetFilePath(), a.GetOldStartLine(), a.GetOldEndLine()
		}
		return a.GetFilePath(), a.GetNewStartLine(), a.GetNewEndLine()
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		a := target.FileLines
		return a.GetFilePath(), a.GetStartLine(), a.GetEndLine()
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		a := target.FileQuote
		return a.GetFilePath(), a.GetStartLine(), a.GetEndLine()
	default:
		return "", 0, 0
	}
}

// CompareComments compares two draft comments in canonical compiled-message
// order, using byte/code-point order (`strings.Compare`) for strings.
func CompareComments(a, b *leapmuxv1.ReviewDraftComment) int {
	groupA, groupB := anchorSortGroup(a), anchorSortGroup(b)
	if groupA != groupB {
		return cmp.Compare(groupA, groupB)
	}
	switch groupA {
	case 0:
		pathA, startA, endA := fileSortKey(a)
		pathB, startB, endB := fileSortKey(b)
		return cmp.Or(
			strings.Compare(pathA, pathB),
			cmp.Compare(startA, startB),
			cmp.Compare(endA, endB),
			cmp.Compare(a.GetCreatedAtMs(), b.GetCreatedAtMs()),
			strings.Compare(a.GetId(), b.GetId()),
		)
	case 1:
		artA := a.GetAnchor().GetArtifact()
		artB := b.GetAnchor().GetArtifact()
		return cmp.Or(
			strings.Compare(artA.GetArtifactTitle(), artB.GetArtifactTitle()),
			cmp.Compare(artA.GetArtifactOrdinal(), artB.GetArtifactOrdinal()),
			cmp.Compare(a.GetCreatedAtMs(), b.GetCreatedAtMs()),
			strings.Compare(a.GetId(), b.GetId()),
		)
	case 2:
		chatA := a.GetAnchor().GetChatMessage()
		chatB := b.GetAnchor().GetChatMessage()
		return cmp.Or(
			strings.Compare(chatA.GetAgentTitle(), chatB.GetAgentTitle()),
			cmp.Compare(chatA.GetMessageSeq(), chatB.GetMessageSeq()),
			cmp.Compare(a.GetCreatedAtMs(), b.GetCreatedAtMs()),
			strings.Compare(a.GetId(), b.GetId()),
		)
	default:
		return cmp.Or(
			cmp.Compare(a.GetCreatedAtMs(), b.GetCreatedAtMs()),
			strings.Compare(a.GetId(), b.GetId()),
		)
	}
}

// SortComments sorts comments in place into canonical compiled-message order.
func SortComments(comments []*leapmuxv1.ReviewDraftComment) {
	slices.SortFunc(comments, CompareComments)
}

func formatLineRange(start, end int32) string {
	if start == end {
		return strconv.Itoa(int(start))
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func formatLineSpec(start, end int32) string {
	if start == end {
		return fmt.Sprintf("line %d", start)
	}
	return fmt.Sprintf("lines %d-%d", start, end)
}

func sharedBranch(comments []*leapmuxv1.ReviewDraftComment) (string, bool) {
	if len(comments) == 0 {
		return "", false
	}
	repoRoot := comments[0].GetRepoRoot()
	branchName := comments[0].GetBranchName()
	if repoRoot == "" || branchName == "" {
		return "", false
	}
	for _, c := range comments[1:] {
		if c.GetRepoRoot() != repoRoot || c.GetBranchName() != branchName {
			return "", false
		}
	}
	return branchName, true
}

func locationLine(comment *leapmuxv1.ReviewDraftComment) string {
	switch target := comment.GetAnchor().GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		a := target.FileDiff
		switch a.GetSide() {
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD:
			return fmt.Sprintf("@%s, %s (old version)", a.GetFilePath(), formatLineSpec(a.GetOldStartLine(), a.GetOldEndLine()))
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH:
			return fmt.Sprintf("@%s, diff (old %s, new %s)", a.GetFilePath(), formatLineRange(a.GetOldStartLine(), a.GetOldEndLine()), formatLineRange(a.GetNewStartLine(), a.GetNewEndLine()))
		default:
			return fmt.Sprintf("@%s, %s", a.GetFilePath(), formatLineSpec(a.GetNewStartLine(), a.GetNewEndLine()))
		}
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		a := target.FileLines
		return fmt.Sprintf("@%s, %s", a.GetFilePath(), formatLineSpec(a.GetStartLine(), a.GetEndLine()))
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		a := target.FileQuote
		if a.GetStartLine() > 0 {
			end := a.GetEndLine()
			if end < a.GetStartLine() {
				end = a.GetStartLine()
			}
			return fmt.Sprintf("@%s, %s", a.GetFilePath(), formatLineSpec(a.GetStartLine(), end))
		}
		return "@" + a.GetFilePath()
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		a := target.Artifact
		base := fmt.Sprintf("At %s v%d", a.GetArtifactTitle(), a.GetArtifactOrdinal())
		if label := a.GetElementLabel(); label != "" {
			return base + ", " + label
		}
		return base
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		a := target.ChatMessage
		return fmt.Sprintf("From %s (message #%d)", a.GetAgentTitle(), a.GetMessageSeq())
	default:
		return ""
	}
}

func formatQuoteBlock(comment *leapmuxv1.ReviewDraftComment) string {
	quoted := comment.GetQuotedHunk()
	if quoted == "" {
		return ""
	}
	if diff := comment.GetAnchor().GetFileDiff(); diff != nil && diff.GetSide() == leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH {
		return "> ```diff\n> " + strings.ReplaceAll(quoted, "\n", "\n> ") + "\n> ```"
	}
	return "> " + strings.ReplaceAll(quoted, "\n", "\n> ")
}

// FormatMessage builds the compiled Markdown message for comments. When
// part.Count > 1, the header includes " (part <Index>/<Count>)".
func FormatMessage(comments []*leapmuxv1.ReviewDraftComment, part Part) string {
	sorted := slices.Clone(comments)
	SortComments(sorted)

	baseHeader := "Review comments"
	if branch, ok := sharedBranch(sorted); ok {
		baseHeader = "Review comments on the branch " + branch
	}
	header := baseHeader + ":"
	if part.Count > 1 && part.Index >= 1 {
		header = fmt.Sprintf("%s (part %d/%d):", baseHeader, part.Index, part.Count)
	}

	parts := []string{header}
	for _, comment := range sorted {
		if loc := locationLine(comment); loc != "" {
			parts = append(parts, loc)
		}
		if quote := formatQuoteBlock(comment); quote != "" {
			parts = append(parts, quote)
		}
		parts = append(parts, comment.GetBody())
		if atts := comment.GetAttachments(); len(atts) > 0 {
			names := make([]string, len(atts))
			for i, att := range atts {
				names[i] = att.GetFilename()
			}
			parts = append(parts, "Attachments: "+strings.Join(names, ", "))
		}
	}
	return strings.Join(parts, "\n\n")
}

// AttachmentBytes returns the total byte size of all attachments on comment,
// preferring loaded Data bytes when present and falling back to SizeBytes for
// metadata-only list rows.
func AttachmentBytes(comment *leapmuxv1.ReviewDraftComment) int64 {
	var total int64
	for _, att := range comment.GetAttachments() {
		if len(att.GetData()) > 0 {
			total += int64(len(att.GetData()))
		} else {
			total += att.GetSizeBytes()
		}
	}
	return total
}

// PartitionChunks partitions comments in canonical sorted order into ordered
// batches that each satisfy the agent input item byte and attachment limits.
func PartitionChunks(comments []*leapmuxv1.ReviewDraftComment) [][]*leapmuxv1.ReviewDraftComment {
	return PartitionChunksWithLimits(comments, contracts.MaxAgentInputItemBytes, contracts.MaxAgentInputAttachmentsPerItem)
}

// PartitionChunksWithLimits partitions comments using explicit byte and
// attachment limits. Single-chunk batches check against the unchunked header;
// multi-chunk batches reserve WorstCasePart so Go and TypeScript produce
// identical splits.
func PartitionChunksWithLimits(comments []*leapmuxv1.ReviewDraftComment, maxBytes, maxAttachments int) [][]*leapmuxv1.ReviewDraftComment {
	if len(comments) == 0 {
		return nil
	}
	sorted := slices.Clone(comments)
	SortComments(sorted)

	totalAttCount := 0
	var totalAttBytes int64
	for _, c := range sorted {
		totalAttCount += len(c.GetAttachments())
		totalAttBytes += AttachmentBytes(c)
	}
	if totalAttCount <= maxAttachments && int64(len(FormatMessage(sorted, Part{})))+totalAttBytes <= int64(maxBytes) {
		return [][]*leapmuxv1.ReviewDraftComment{sorted}
	}

	var chunks [][]*leapmuxv1.ReviewDraftComment
	var current []*leapmuxv1.ReviewDraftComment
	currentAttCount := 0
	var currentAttBytes int64

	for _, c := range sorted {
		cAttCount := len(c.GetAttachments())
		cAttBytes := AttachmentBytes(c)
		if len(current) == 0 {
			current = []*leapmuxv1.ReviewDraftComment{c}
			currentAttCount = cAttCount
			currentAttBytes = cAttBytes
			continue
		}
		candidate := append(slices.Clone(current), c)
		candAttCount := currentAttCount + cAttCount
		candAttBytes := currentAttBytes + cAttBytes
		if candAttCount <= maxAttachments && int64(len(FormatMessage(candidate, WorstCasePart)))+candAttBytes <= int64(maxBytes) {
			current = candidate
			currentAttCount = candAttCount
			currentAttBytes = candAttBytes
			continue
		}
		chunks = append(chunks, current)
		current = []*leapmuxv1.ReviewDraftComment{c}
		currentAttCount = cAttCount
		currentAttBytes = cAttBytes
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}
