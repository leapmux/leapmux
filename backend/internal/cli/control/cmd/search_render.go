package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

type searchSegmentJSON struct {
	Text    string `json:"text"`
	Matched bool   `json:"matched,omitempty"`
}

type searchHitJSON struct {
	Domain              string              `json:"domain"`
	HitID               string              `json:"hit_id"`
	WorkerID            string              `json:"worker_id"`
	Title               string              `json:"title"`
	Subtitle            string              `json:"subtitle,omitempty"`
	Segments            []searchSegmentJSON `json:"segments"`
	Locator             string              `json:"locator"`
	FollowUp            string              `json:"follow_up,omitempty"`
	TimestampMs         int64               `json:"timestamp_ms,omitempty"`
	IsArchived          bool                `json:"is_archived,omitempty"`
	IsClosed            bool                `json:"is_closed,omitempty"`
	IsHidden            bool                `json:"is_hidden,omitempty"`
	IsHistoricalAttempt bool                `json:"is_historical_attempt,omitempty"`
	LiveAgentID         string              `json:"live_agent_id,omitempty"`
	AnchorKind          string              `json:"anchor_kind,omitempty"`
	AttachmentNames     []string            `json:"attachment_names,omitempty"`
	DuplicateSummary    string              `json:"duplicate_summary,omitempty"`
}

type searchCoverageJSON struct {
	Complete         bool     `json:"complete"`
	WorkersQueried   int      `json:"workers_queried"`
	WorkersSucceeded int      `json:"workers_succeeded"`
	WorkersFailed    int      `json:"workers_failed"`
	OfflineWorkers   []string `json:"offline_workers,omitempty"`
	FailedWorkers    []string `json:"failed_workers,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

type unifiedSearchResult struct {
	Query        string             `json:"query"`
	Hits         []searchHitJSON    `json:"hits"`
	Coverage     searchCoverageJSON `json:"coverage"`
	Complete     bool               `json:"complete"`
	More         bool               `json:"more"`
	Approximate  bool               `json:"approximate,omitempty"`
	IndexWarming bool               `json:"index_warming,omitempty"`
	Truncated    bool               `json:"truncated,omitempty"`
	NextCursor   string             `json:"next_cursor,omitempty"`

	colorMode cli.ColorMode
}

func (r unifiedSearchResult) QuietLines() []string {
	out := make([]string, 0, len(r.Hits))
	for _, h := range r.Hits {
		out = append(out, h.Locator)
	}
	return out
}

func (r unifiedSearchResult) RenderText(w io.Writer) error {
	highlight := cli.ColorEnabled(w, r.colorMode)
	for _, h := range r.Hits {
		var snip strings.Builder
		for _, seg := range h.Segments {
			clean := termsanitize.SingleLine(seg.Text)
			if highlight && seg.Matched && clean != "" {
				snip.WriteString("\x1b[1;33m")
				snip.WriteString(clean)
				snip.WriteString("\x1b[0m")
			} else {
				snip.WriteString(clean)
			}
		}
		meta := h.Subtitle
		if h.IsHistoricalAttempt {
			meta = strings.TrimSpace(meta + " · Earlier attempt")
		}
		if len(h.AttachmentNames) > 0 {
			meta = strings.TrimSpace(meta + " · attachments: " + strings.Join(h.AttachmentNames, ", "))
		}
		if h.DuplicateSummary != "" {
			meta = strings.TrimSpace(meta + " (" + h.DuplicateSummary + ")")
		}
		if _, err := fmt.Fprintf(w, "[%s] %s (%s)\n  %s\n",
			h.Domain,
			termsanitize.SingleLine(h.Title),
			termsanitize.SingleLine(meta),
			snip.String(),
		); err != nil {
			return err
		}
		if h.FollowUp != "" {
			if _, err := fmt.Fprintf(w, "  -> %s\n", h.FollowUp); err != nil {
				return err
			}
		}
	}
	if len(r.Hits) == 0 {
		if _, err := fmt.Fprintln(w, "No matches."); err != nil {
			return err
		}
	}
	for _, warn := range r.Coverage.Warnings {
		if _, err := fmt.Fprintf(w, "warning: %s\n", termsanitize.SingleLine(warn)); err != nil {
			return err
		}
	}
	return nil
}

func toSearchHitJSON(h *leapmuxv1.SearchHit) searchHitJSON {
	segs := make([]searchSegmentJSON, 0, len(h.GetSnippet()))
	for _, s := range h.GetSnippet() {
		segs = append(segs, searchSegmentJSON{Text: s.GetText(), Matched: s.GetMatched()})
	}
	loc, followUp := formatHitLocatorAndFollowUp(h)
	out := searchHitJSON{
		Domain:           searchDomainWireName(h.GetDomain()),
		HitID:            h.GetHitId(),
		WorkerID:         h.GetWorkerId(),
		Title:            h.GetTitle(),
		Subtitle:         h.GetSubtitle(),
		Segments:         segs,
		Locator:          loc,
		FollowUp:         followUp,
		TimestampMs:      h.GetTimestampMs(),
		IsArchived:       h.GetIsArchived(),
		IsClosed:         h.GetIsClosed(),
		IsHidden:         h.GetIsHidden(),
		DuplicateSummary: h.GetDuplicateSummary(),
	}
	if chat := h.GetChat(); chat != nil {
		out.IsHistoricalAttempt = chat.GetIsHistoricalAttempt()
		out.LiveAgentID = chat.GetLiveAgentId()
	}
	if rev := h.GetReview(); rev != nil {
		out.AnchorKind = reviewAnchorKindWireName(rev.GetAnchor())
		out.AttachmentNames = rev.GetAttachmentNames()
	}
	return out
}

func reviewAnchorKindWireName(anchor *leapmuxv1.ReviewCommentAnchor) string {
	switch anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		return "file_diff"
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		return "file_lines"
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		return "file_quote"
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		return "artifact"
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		return "chat_message"
	case *leapmuxv1.ReviewCommentAnchor_Terminal:
		return "terminal"
	default:
		return ""
	}
}

func formatHitLocatorAndFollowUp(h *leapmuxv1.SearchHit) (string, string) {
	switch t := h.Target.(type) {
	case *leapmuxv1.SearchHit_Chat:
		loc := fmt.Sprintf("chat:%s:%d", t.Chat.GetAgentId(), t.Chat.GetSeq())
		cmd := fmt.Sprintf("leapmux agent messages %s --around %d", t.Chat.GetAgentId(), t.Chat.GetSeq())
		if h.GetIsClosed() || t.Chat.GetIsHistoricalAttempt() {
			cmd += " --include-closed"
			if h.GetWorkerId() != "" {
				cmd += " --worker " + h.GetWorkerId()
			}
		}
		return loc, cmd
	case *leapmuxv1.SearchHit_Code:
		line := h.GetLocator().GetLine()
		loc := fmt.Sprintf("code:%s:%s:%d", h.GetWorkerId(), t.Code.GetAbsPath(), line)
		cmd := fmt.Sprintf("leapmux file read %q --worker %s", t.Code.GetAbsPath(), h.GetWorkerId())
		return loc, cmd
	case *leapmuxv1.SearchHit_Artifact:
		if t.Artifact.GetIsGroup() {
			loc := fmt.Sprintf("artifact-group:%s", t.Artifact.GetGroupId())
			return loc, fmt.Sprintf("leapmux artifact group get %s", t.Artifact.GetGroupId())
		}
		loc := fmt.Sprintf("artifact:%s:%s", t.Artifact.GetArtifactId(), t.Artifact.GetRevisionId())
		return loc, fmt.Sprintf("leapmux artifact get %s --revision %s", t.Artifact.GetArtifactId(), t.Artifact.GetRevisionId())
	case *leapmuxv1.SearchHit_Memory:
		loc := fmt.Sprintf("memory:%s", t.Memory.GetEntryId())
		return loc, fmt.Sprintf("leapmux memory get %s", t.Memory.GetEntryId())
	case *leapmuxv1.SearchHit_Review:
		rev := t.Review
		follow := "leapmux git review list"
		if rev.GetRepoRoot() != "" {
			follow = fmt.Sprintf("leapmux git review list %q", rev.GetRepoRoot())
		}
		switch anchor := rev.GetAnchor().GetTarget().(type) {
		case *leapmuxv1.ReviewCommentAnchor_FileDiff:
			line := anchor.FileDiff.GetNewStartLine()
			if line == 0 {
				line = anchor.FileDiff.GetOldStartLine()
			}
			return fmt.Sprintf("review:%s:%s:%d", rev.GetRepoRoot(), rev.GetFilePath(), line), follow
		case *leapmuxv1.ReviewCommentAnchor_FileLines:
			return fmt.Sprintf("review:%s:%s:%d", rev.GetRepoRoot(), rev.GetFilePath(), anchor.FileLines.GetStartLine()), follow
		case *leapmuxv1.ReviewCommentAnchor_FileQuote:
			if anchor.FileQuote.GetStartLine() > 0 {
				return fmt.Sprintf("review:%s:%s:%d", rev.GetRepoRoot(), rev.GetFilePath(), anchor.FileQuote.GetStartLine()), follow
			}
			return fmt.Sprintf("review:%s:%s", rev.GetRepoRoot(), rev.GetFilePath()), follow
		case *leapmuxv1.ReviewCommentAnchor_Artifact:
			return fmt.Sprintf("review:artifact:%s:%s", anchor.Artifact.GetArtifactId(), rev.GetCommentId()), follow
		case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
			return fmt.Sprintf("review:chat:%s:%d:%s", anchor.ChatMessage.GetAgentId(), anchor.ChatMessage.GetMessageSeq(), rev.GetCommentId()), follow
		case *leapmuxv1.ReviewCommentAnchor_Terminal:
			return fmt.Sprintf("review:terminal:%s:%s", anchor.Terminal.GetTerminalId(), rev.GetCommentId()), follow
		default:
			return fmt.Sprintf("review:%s", rev.GetCommentId()), follow
		}
	case *leapmuxv1.SearchHit_Automation:
		loc := fmt.Sprintf("automation:%s", t.Automation.GetAutomationId())
		return loc, fmt.Sprintf("leapmux automation get %s", t.Automation.GetAutomationId())
	default:
		return h.GetHitId(), ""
	}
}

func applyMaxBytesCap(res unifiedSearchResult, maxBytes int) unifiedSearchResult {
	if len(res.Hits) == 0 {
		return res
	}
	if b, err := json.Marshal(res); err != nil || len(b) <= maxBytes {
		return res
	}
	// Binary search the largest hit prefix whose serialized result fits in maxBytes.
	allHits := res.Hits
	best := sort.Search(len(allHits)+1, func(n int) bool {
		if n == 0 {
			return false
		}
		cand := res
		cand.Hits = allHits[:n]
		cand.Truncated = true
		cand.More = true
		b, err := json.Marshal(cand)
		return err == nil && len(b) > maxBytes
	}) - 1
	best = max(best, 0)
	res.Hits = allHits[:best]
	res.Truncated = true
	res.More = true
	return res
}
