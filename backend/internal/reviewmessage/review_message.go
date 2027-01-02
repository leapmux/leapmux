// Package reviewmessage builds and partitions compiled review messages from
// universal ReviewDraftComment records. Both the Worker service and the
// `leapmux git review` CLI import it, and frontend/src/lib/reviewMessage.ts
// implements the same ordering, formatting, and chunking rules against
// testdata/review_message_conformance.json.
package reviewmessage

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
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
// files (0) -> artifacts (1) -> chat messages (2) -> terminals (3) -> unknown (4).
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
	case *leapmuxv1.ReviewCommentAnchor_Terminal:
		return 3
	default:
		return 4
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
	case 3:
		return cmp.Or(
			strings.Compare(a.GetAnchor().GetTerminal().GetTerminalTitle(), b.GetAnchor().GetTerminal().GetTerminalTitle()),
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

func formatLineCount(count int32) string {
	if count == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", count)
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

// AnchorLocation returns the line that tells a reader where the anchor points.
func AnchorLocation(anchor *leapmuxv1.ReviewCommentAnchor) string {
	switch target := anchor.GetTarget().(type) {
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
		base := fmt.Sprintf("@%s, %s", a.GetFilePath(), formatLineSpec(a.GetStartLine(), a.GetEndLine()))
		if suffix := fileLinesVersionSuffix(a.GetDiffBase()); suffix != "" {
			return base + " " + suffix
		}
		return base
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
	case *leapmuxv1.ReviewCommentAnchor_Terminal:
		a := target.Terminal
		return fmt.Sprintf("From terminal %s (%s)", a.GetTerminalTitle(), formatLineCount(a.GetLineCount()))
	default:
		return ""
	}
}

func fileLinesVersionSuffix(diffBase string) string {
	switch diffBase {
	case "", "working":
		return ""
	case "merge-base", "base":
		return "(base version)"
	case "head":
		return "(HEAD version)"
	case "staged":
		return "(staged version)"
	default:
		return "(" + diffBase + " version)"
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

func formatCommentBlock(comment *leapmuxv1.ReviewDraftComment) string {
	var sections []string
	if loc := AnchorLocation(comment.GetAnchor()); loc != "" {
		sections = append(sections, loc)
	}
	if quote := formatQuoteBlock(comment); quote != "" {
		sections = append(sections, quote)
	}
	sections = append(sections, comment.GetBody())
	if atts := comment.GetAttachments(); len(atts) > 0 {
		names := make([]string, len(atts))
		for i, att := range atts {
			names[i] = att.GetFilename()
		}
		sections = append(sections, "Attachments: "+strings.Join(names, ", "))
	}
	return strings.Join(sections, "\n\n")
}

func messageHeader(branch string, hasSharedBranch bool, part Part) string {
	baseHeader := "Review comments"
	if hasSharedBranch {
		baseHeader = "Review comments on the branch " + branch
	}
	if part.Count > 1 && part.Index >= 1 {
		return fmt.Sprintf("%s (part %d/%d):", baseHeader, part.Index, part.Count)
	}
	return baseHeader + ":"
}

// FormatMessage builds the compiled Markdown message for comments. When
// part.Count > 1, the header includes " (part <Index>/<Count>)".
func FormatMessage(comments []*leapmuxv1.ReviewDraftComment, part Part) string {
	sorted := slices.Clone(comments)
	SortComments(sorted)

	branch, hasShared := sharedBranch(sorted)
	parts := make([]string, 0, len(sorted)+1)
	parts = append(parts, messageHeader(branch, hasShared, part))
	for _, comment := range sorted {
		parts = append(parts, formatCommentBlock(comment))
	}
	return strings.Join(parts, "\n\n")
}

// InputIDCount is how many idempotency input IDs a review chunk offers.
// The second serves a message that somebody removed from the agent queue,
// and the third a repetition of that.
const InputIDCount = 3

// DeriveInputIDs derives InputIDCount deterministic 48-char input IDs for a
// compiled review chunk. Both single-Worker claims (Go) and multi-Worker browser
// sends (TypeScript) use this exact formula over:
//
//	(agentID, sorted comment IDs, compiled message, canonical attachment tuples, attempt index)
//
// Including sorted comment IDs prevents newly created comments whose text happens
// to match an earlier deleted review from being silently deduplicated by inputqueue.
func DeriveInputIDs(agentID string, part Part, comments []*leapmuxv1.ReviewDraftComment) []string {
	sorted := slices.Clone(comments)
	SortComments(sorted)
	message := FormatMessage(sorted, part)

	sortedIDs := make([]string, len(sorted))
	attCount := 0
	for i, c := range sorted {
		sortedIDs[i] = c.GetId()
		attCount += len(c.GetAttachments())
	}
	slices.Sort(sortedIDs)

	parts := make([]string, 0, 4+len(sortedIDs)+3*attCount+1)
	parts = append(parts, agentID, strconv.Itoa(len(sortedIDs)))
	parts = append(parts, sortedIDs...)
	parts = append(parts, message, strconv.Itoa(attCount))
	for _, c := range sorted {
		for _, att := range c.GetAttachments() {
			sum := sha256.Sum256(att.GetData())
			parts = append(parts,
				att.GetFilename(),
				att.GetMimeType(),
				hex.EncodeToString(sum[:]),
			)
		}
	}

	inputIDs := make([]string, InputIDCount)
	for i := range inputIDs {
		inputIDs[i] = id.Derive("leapmux review message", append(slices.Clone(parts), strconv.Itoa(i+1))...)
	}
	return inputIDs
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

	blockBytes := make([]int64, len(sorted))
	attCounts := make([]int, len(sorted))
	attBytes := make([]int64, len(sorted))
	totalAttCount := 0
	var totalAttBytes int64
	var totalBodyBytes int64
	for i, c := range sorted {
		blockBytes[i] = int64(len(formatCommentBlock(c)))
		attCounts[i] = len(c.GetAttachments())
		attBytes[i] = AttachmentBytes(c)
		totalAttCount += attCounts[i]
		totalAttBytes += attBytes[i]
		totalBodyBytes += 2 + blockBytes[i]
	}

	allBranch, allShared := sharedBranch(sorted)
	singleHeaderBytes := int64(len(messageHeader(allBranch, allShared, Part{})))
	if totalAttCount <= maxAttachments && singleHeaderBytes+totalBodyBytes+totalAttBytes <= int64(maxBytes) {
		return [][]*leapmuxv1.ReviewDraftComment{sorted}
	}

	var chunks [][]*leapmuxv1.ReviewDraftComment
	var current []*leapmuxv1.ReviewDraftComment
	currentAttCount := 0
	var currentAttBytes int64
	var currentBodyBytes int64
	var chunkRepoRoot, chunkBranch string
	chunkSameBranch := false

	startChunk := func(i int, c *leapmuxv1.ReviewDraftComment) {
		current = []*leapmuxv1.ReviewDraftComment{c}
		currentAttCount = attCounts[i]
		currentAttBytes = attBytes[i]
		currentBodyBytes = 2 + blockBytes[i]
		chunkRepoRoot = c.GetRepoRoot()
		chunkBranch = c.GetBranchName()
		chunkSameBranch = chunkRepoRoot != "" && chunkBranch != ""
	}

	for i, c := range sorted {
		if len(current) == 0 {
			startChunk(i, c)
			continue
		}
		candAttCount := currentAttCount + attCounts[i]
		candAttBytes := currentAttBytes + attBytes[i]
		candBodyBytes := currentBodyBytes + 2 + blockBytes[i]
		candSameBranch := chunkSameBranch && c.GetRepoRoot() == chunkRepoRoot && c.GetBranchName() == chunkBranch
		headerBytes := int64(len(messageHeader(chunkBranch, candSameBranch, WorstCasePart)))
		if candAttCount <= maxAttachments && headerBytes+candBodyBytes+candAttBytes <= int64(maxBytes) {
			current = append(current, c)
			currentAttCount = candAttCount
			currentAttBytes = candAttBytes
			currentBodyBytes = candBodyBytes
			chunkSameBranch = candSameBranch
			continue
		}
		chunks = append(chunks, current)
		startChunk(i, c)
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}
