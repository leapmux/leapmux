package cmd

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newSearchShowCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "show <locator>",
		Short: "Open and print the authoritative item identified by a search locator",
		Long: `Fetch and print the full context for a hit locator returned by "leapmux search"
(such as chat:<agent>:<seq>, code:<worker>:<path>:<line>, artifact:<id>:<rev>,
or memory:<entry_id>).`,
		Examples: []cli.Example{
			{Command: "leapmux search show chat:87a19d5f:42"},
			{Command: "leapmux search show memory:8f2k"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Int("context", 5, "number of surrounding messages or lines to include")
			fs.Bool("include-closed", false, "allow reading a retained closed agent transcript")
			addWorkerFilterFlag(fs)
		},
		Run: runSearchShow,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

func runSearchShow(inv *cli.Invocation) (any, error) {
	loc := strings.TrimSpace(inv.Arg("locator"))
	if loc == "" {
		return nil, cli.Usagef("locator is required")
	}
	parts := strings.SplitN(loc, ":", 3)
	if len(parts) < 2 {
		return nil, cli.Usagef("invalid locator %q", loc)
	}
	ctxCount, _ := inv.Command.Flags().GetInt("context")
	if ctxCount < 0 {
		ctxCount = 5
	}

	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	switch parts[0] {
	case "chat":
		if len(parts) != 3 {
			return nil, cli.Usagef("chat locator must be chat:<agent_id>:<seq>")
		}
		seq, parseErr := strconv.ParseInt(parts[2], 10, 64)
		if parseErr != nil || seq < 1 {
			return nil, cli.Usagef("invalid seq in chat locator %q", loc)
		}
		wid := ""
		probedClosed := false
		if s.hasActiveWorkerFilter() {
			wid, err = s.workerScope()
			if err != nil {
				return nil, err
			}
		} else if got, resErr := s.resolveTab(resolve.KindAgent, parts[1], resolve.Need{WorkerID: true}); resErr == nil {
			wid = got.WorkerID
		} else {
			// Open-tab failover predecessors and retained closed chats are not in LocateTab;
			// probe online Workers with IncludeClosed: true so both work seamlessly.
			if probed := probeClosedAgentWorkerWithSeq(s.ctx, s.c, parts[1], seq, ctxCount); probed != "" {
				wid = probed
				probedClosed = true
			}
		}
		if wid == "" {
			return nil, cli.Newf(cli.CodeNotFound, "could not locate agent %s (pass --worker and --include-closed for closed agents)", parts[1])
		}
		var resp leapmuxv1.GetAgentMessagesResponse
		if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
			AgentId:       parts[1],
			Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: seq, PrecedingRows: int32(ctxCount)}},
			IncludeClosed: boolFlag(inv, "include-closed") || probedClosed,
		}, &resp); err != nil {
			return nil, err
		}
		rows := make([]agentMessage, 0, len(resp.GetMessages()))
		for _, m := range resp.GetMessages() {
			rows = append(rows, renderAgentMessage(m))
		}
		return agentMessageList{Messages: rows}, nil

	case "code":
		// Format: code:<worker_id>:<abs_path>:<line>
		rest := strings.TrimPrefix(loc, "code:")
		firstColon := strings.IndexByte(rest, ':')
		lastColon := strings.LastIndexByte(rest, ':')
		if firstColon <= 0 || lastColon <= firstColon {
			return nil, cli.Usagef("code locator must be code:<worker_id>:<path>:<line>")
		}
		wid := rest[:firstColon]
		filePath := rest[firstColon+1 : lastColon]
		lineNum, parseErr := strconv.Atoi(rest[lastColon+1:])
		if parseErr != nil || lineNum < 1 {
			return nil, cli.Usagef("invalid line number in code locator %q", loc)
		}
		content, readErr := readFileUpToLine(s.ctx, s.c, wid, filePath, lineNum+ctxCount)
		if readErr != nil {
			return nil, readErr
		}
		startLine, endLine, excerpt := sliceCodeContextLines(content, lineNum, ctxCount)
		return searchShowCodeResult{
			Locator:   loc,
			WorkerID:  wid,
			Path:      filePath,
			Line:      lineNum,
			StartLine: startLine,
			EndLine:   endLine,
			Content:   excerpt,
		}, nil

	case "artifact":
		rest := strings.TrimPrefix(loc, "artifact:")
		artifactID, revisionID, _ := strings.Cut(rest, ":")
		artifactID = strings.TrimSpace(artifactID)
		revisionID = strings.TrimSpace(revisionID)
		if artifactID == "" {
			return nil, cli.Usagef("artifact locator must be artifact:<artifact_id>[:<revision_id>]")
		}
		workers, wErr := resolveSearchTargetWorkers(s)
		if wErr != nil {
			return nil, wErr
		}
		for _, wid := range workers {
			addr := &leapmuxv1.ArtifactAddress{
				Ref:    &leapmuxv1.ArtifactRef{ArtifactId: artifactID, RevisionId: revisionID},
				Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
			}
			if addr.Ref.RevisionId == "" {
				var revResp leapmuxv1.ListArtifactRevisionsResponse
				if callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, &leapmuxv1.ListArtifactRevisionsRequest{
					Address: addr,
					Limit:   1,
				}, &revResp) == nil && len(revResp.GetRevisions()) > 0 {
					addr.Ref.RevisionId = revResp.GetRevisions()[0].GetRevision().GetRef().GetRevisionId()
				}
			}
			data, view, ok := fetchArtifactForShow(s, wid, addr)
			if !ok {
				continue
			}
			rev := view.GetRevision()
			revID := addr.GetRef().GetRevisionId()
			if rev.GetRef().GetRevisionId() != "" {
				revID = rev.GetRef().GetRevisionId()
			}
			content := string(data)
			if !utf8.Valid(data) {
				content = fmt.Sprintf("<binary artifact: %d bytes>", len(data))
			}
			return searchShowArtifactResult{
				Locator:    loc,
				WorkerID:   wid,
				ArtifactID: artifactID,
				RevisionID: revID,
				Title:      rev.GetTitle(),
				Content:    content,
			}, nil
		}
		return nil, cli.Newf(cli.CodeNotFound, "artifact %s not found", artifactID)

	case "artifact-group", "artifact_group":
		groupID := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(loc, "artifact-group:"), "artifact_group:"))
		if groupID == "" {
			return nil, cli.Usagef("artifact-group locator must be artifact-group:<group_id>")
		}
		workers, wErr := resolveSearchTargetWorkers(s)
		if wErr != nil {
			return nil, wErr
		}
		req := groupLookup(groupID)
		for _, wid := range workers {
			var resp leapmuxv1.GetArtifactGroupTreeResponse
			if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, req, &resp); err != nil {
				continue
			}
			items := make([]artifactCLIListEntry, 0, len(resp.GetNodes()))
			for _, node := range resp.GetNodes() {
				items = append(items, artifactListEntry(wid, node))
			}
			return searchShowArtifactGroupResult{
				Locator:  loc,
				WorkerID: wid,
				GroupID:  groupID,
				Title:    resp.GetGroup().GetTitle(),
				Summary:  resp.GetGroup().GetSummary(),
				Items:    items,
			}, nil
		}
		return nil, cli.Newf(cli.CodeNotFound, "artifact group %s not found", groupID)

	case "memory":
		rest := strings.TrimSpace(strings.TrimPrefix(loc, "memory:"))
		if rest == "" {
			return nil, cli.Usagef("memory locator must be memory:<entry_id>")
		}
		workers, wErr := resolveSearchTargetWorkers(s)
		if wErr != nil {
			return nil, wErr
		}
		if wantLabel, ok := strings.CutPrefix(rest, "instructions:"); ok {
			for _, wid := range workers {
				var resp leapmuxv1.ListMemoryResponse
				if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{}, &resp); err != nil {
					continue
				}
				for _, iv := range resp.GetInstructions() {
					ins := iv.GetInstructions()
					if ins == nil {
						continue
					}
					if formatProtoMemoryLevelLabel(ins.GetLevel()) == wantLabel {
						return searchShowMemoryResult{
							Locator:  loc,
							WorkerID: wid,
							EntryID:  rest,
							Title:    "Instructions (" + wantLabel + ")",
							Text:     ins.GetText(),
							Revision: iv.GetRevision(),
						}, nil
					}
				}
			}
			return nil, cli.Newf(cli.CodeNotFound, "memory instructions %s not found", wantLabel)
		}
		if wantRole, ok := strings.CutPrefix(rest, "role:"); ok {
			for _, wid := range workers {
				var resp leapmuxv1.ListMemoryRolesResponse
				if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, &resp); err != nil {
					continue
				}
				for _, rv := range resp.GetRoles() {
					if rv.GetRoleId() == wantRole || rv.GetRole().GetName() == wantRole {
						return searchShowMemoryResult{
							Locator:  loc,
							WorkerID: wid,
							EntryID:  rest,
							Title:    rv.GetRole().GetName(),
							Text:     rv.GetRole().GetInstructions(),
							Revision: rv.GetRevision(),
						}, nil
					}
				}
			}
			return nil, cli.Newf(cli.CodeNotFound, "memory role %s not found", wantRole)
		}
		entryID, _, _ := strings.Cut(rest, ":")
		for _, wid := range workers {
			var resp leapmuxv1.GetMemoryEntryResponse
			if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{
				EntryId: entryID,
			}, &resp); err != nil || resp.GetEntry() == nil {
				continue
			}
			view := resp.GetEntry()
			entry := view.GetEntry()
			return searchShowMemoryResult{
				Locator:  loc,
				WorkerID: wid,
				EntryID:  view.GetEntryId(),
				Title:    entry.GetTitle(),
				Text:     entry.GetText(),
				Revision: view.GetRevision(),
			}, nil
		}
		return nil, cli.Newf(cli.CodeNotFound, "memory entry %s not found", entryID)

	case "review":
		rest := strings.TrimSpace(strings.TrimPrefix(loc, "review:"))
		if rest == "" {
			return nil, cli.Usagef("review locator must be review:<comment_id> or review:<repo_root>:<file_path>[:<line>]")
		}
		workers, wErr := resolveSearchTargetWorkers(s)
		if wErr != nil {
			return nil, wErr
		}
		return showReviewLocator(s, loc, rest, workers)

	case "automation":
		autoID := strings.TrimSpace(strings.TrimPrefix(loc, "automation:"))
		if autoID == "" {
			return nil, cli.Usagef("automation locator must be automation:<automation_id>")
		}
		workers, wErr := resolveSearchTargetWorkers(s)
		if wErr != nil {
			return nil, wErr
		}
		for _, wid := range workers {
			var resp leapmuxv1.GetAutomationResponse
			if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, &leapmuxv1.GetAutomationRequest{
				AutomationId: autoID,
			}, &resp); err != nil || resp.GetAutomation() == nil {
				continue
			}
			auto := resp.GetAutomation()
			return searchShowAutomationResult{
				Locator:      loc,
				WorkerID:     wid,
				AutomationID: auto.GetAutomationId(),
				Name:         auto.GetName(),
				Instruction:  resp.GetSpec().GetInstruction(),
				State:        automationState(auto),
			}, nil
		}
		return nil, cli.Newf(cli.CodeNotFound, "automation %s not found", autoID)

	default:
		return nil, cli.Usagef("unsupported locator prefix %q", parts[0])
	}
}

type searchShowCodeResult struct {
	Locator   string `json:"locator"`
	WorkerID  string `json:"worker_id"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Content   string `json:"content"`
}

func (r searchShowCodeResult) RenderText(w io.Writer) error {
	if r.Content == "" {
		return nil
	}
	lines := strings.Split(r.Content, "\n")
	for i, line := range lines {
		num := r.StartLine + i
		marker := " "
		if num == r.Line {
			marker = ">"
		}
		if _, err := fmt.Fprintf(w, "%s %d: %s\n", marker, num, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

type searchShowArtifactResult struct {
	Locator    string `json:"locator"`
	WorkerID   string `json:"worker_id"`
	ArtifactID string `json:"artifact_id"`
	RevisionID string `json:"revision_id,omitempty"`
	Title      string `json:"title,omitempty"`
	Content    string `json:"content"`
}

func (r searchShowArtifactResult) RenderText(w io.Writer) error {
	if r.Title != "" {
		if _, err := fmt.Fprintf(w, "%s (%s)\n", termsanitize.SingleLine(r.Title), r.ArtifactID); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w, termsanitize.Text(r.Content))
	return err
}

type searchShowArtifactGroupResult struct {
	Locator  string                 `json:"locator"`
	WorkerID string                 `json:"worker_id"`
	GroupID  string                 `json:"group_id"`
	Title    string                 `json:"title,omitempty"`
	Summary  string                 `json:"summary,omitempty"`
	Items    []artifactCLIListEntry `json:"items"`
}

func (r searchShowArtifactGroupResult) RenderText(w io.Writer) error {
	if r.Title != "" {
		if _, err := fmt.Fprintf(w, "%s (%s)\n", termsanitize.SingleLine(r.Title), r.GroupID); err != nil {
			return err
		}
	}
	if r.Summary != "" {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(r.Summary)); err != nil {
			return err
		}
	}
	for _, it := range r.Items {
		if _, err := fmt.Fprintf(w, "  - %s (%s)\n", termsanitize.SingleLine(it.Title), it.id()); err != nil {
			return err
		}
	}
	return nil
}

type searchShowMemoryResult struct {
	Locator  string `json:"locator"`
	WorkerID string `json:"worker_id"`
	EntryID  string `json:"entry_id"`
	Title    string `json:"title,omitempty"`
	Text     string `json:"text"`
	Revision uint64 `json:"revision,omitempty"`
}

func (r searchShowMemoryResult) RenderText(w io.Writer) error {
	if r.Title != "" {
		if _, err := fmt.Fprintf(w, "%s (%s)\n", termsanitize.SingleLine(r.Title), r.EntryID); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w, termsanitize.Text(r.Text))
	return err
}

type searchShowReviewComment struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	RepoRoot    string `json:"repo_root,omitempty"`
	FilePath    string `json:"file_path,omitempty"`
	AnchorKind  string `json:"anchor_kind,omitempty"`
	Body        string `json:"body"`
}

type searchShowReviewResult struct {
	Locator  string                    `json:"locator"`
	WorkerID string                    `json:"worker_id"`
	Comments []searchShowReviewComment `json:"comments"`
}

func (r searchShowReviewResult) RenderText(w io.Writer) error {
	for _, c := range r.Comments {
		loc := c.FilePath
		if loc == "" {
			loc = c.AnchorKind
		}
		if _, err := fmt.Fprintf(w, "[%s] %s: %s\n", c.ID, termsanitize.SingleLine(loc), termsanitize.SingleLine(c.Body)); err != nil {
			return err
		}
	}
	return nil
}

type searchShowAutomationResult struct {
	Locator      string `json:"locator"`
	WorkerID     string `json:"worker_id"`
	AutomationID string `json:"automation_id"`
	Name         string `json:"name,omitempty"`
	State        string `json:"state,omitempty"`
	Instruction  string `json:"instruction,omitempty"`
}

func (r searchShowAutomationResult) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "%s (%s) [%s]\n", termsanitize.SingleLine(r.Name), r.AutomationID, r.State); err != nil {
		return err
	}
	if r.Instruction != "" {
		_, err := fmt.Fprintln(w, termsanitize.Text(r.Instruction))
		return err
	}
	return nil
}

func sliceCodeContextLines(content string, targetLine, ctxCount int) (startLine, endLine int, excerpt string) {
	if content == "" {
		return 0, 0, ""
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	allLines := strings.Split(normalized, "\n")
	if len(allLines) == 0 {
		return 0, 0, ""
	}
	startLine = max(1, targetLine-ctxCount)
	endLine = min(len(allLines), targetLine+ctxCount)
	if startLine > len(allLines) || startLine > endLine {
		return startLine, endLine, ""
	}
	return startLine, endLine, strings.Join(allLines[startLine-1:endLine], "\n")
}

func fetchArtifactForShow(s *session, wid string, addr *leapmuxv1.ArtifactAddress) ([]byte, *leapmuxv1.ArtifactRevisionView, bool) {
	var data []byte
	var view *leapmuxv1.ArtifactRevisionView
	for {
		var resp leapmuxv1.GetArtifactResponse
		if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, &leapmuxv1.GetArtifactRequest{
			Address:        addr,
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
			Offset:         uint64(len(data)),
			Limit:          contracts.MaxArtifactSourceBytes,
		}, &resp); err != nil {
			return nil, nil, false
		}
		if view == nil {
			view = resp.GetView()
		}
		chunk := resp.GetChunk()
		data = append(data, chunk...)
		total := resp.GetTotalSize()
		if total == 0 || uint64(len(data)) >= total || len(chunk) == 0 {
			return data, view, true
		}
	}
}

func showReviewLocator(s *session, loc, rest string, workers []string) (any, error) {
	var (
		commentID string
		repoRoot  string
		filePath  string
		wantLine  int32
	)
	switch {
	case strings.HasPrefix(rest, "artifact:"):
		// review:artifact:<artifact_id>:<comment_id>
		after := strings.TrimPrefix(rest, "artifact:")
		if idx := strings.LastIndexByte(after, ':'); idx > 0 {
			commentID = after[idx+1:]
		}
	case strings.HasPrefix(rest, "chat:"):
		// review:chat:<agent_id>:<seq>:<comment_id>
		after := strings.TrimPrefix(rest, "chat:")
		if idx := strings.LastIndexByte(after, ':'); idx > 0 {
			commentID = after[idx+1:]
		}
	case strings.HasPrefix(rest, "terminal:"):
		// review:terminal:<terminal_id>:<comment_id>
		after := strings.TrimPrefix(rest, "terminal:")
		if idx := strings.LastIndexByte(after, ':'); idx > 0 {
			commentID = after[idx+1:]
		}
	case strings.Contains(rest, ":"):
		// review:<repo_root>:<file_path>[:<line>]
		rem := rest
		if last := strings.LastIndexByte(rem, ':'); last > 0 {
			if n, err := strconv.ParseInt(rem[last+1:], 10, 32); err == nil && n > 0 {
				wantLine = int32(n)
				rem = rem[:last]
			}
		}
		if split := strings.LastIndexByte(rem, ':'); split > 0 {
			repoRoot = rem[:split]
			filePath = rem[split+1:]
		} else {
			commentID = rest
		}
	default:
		commentID = rest
	}

	matchComment := func(c *leapmuxv1.ReviewDraftComment) bool {
		if commentID != "" {
			return c.GetId() == commentID
		}
		if filePath != "" {
			fp := reviewCommentFilePath(c.GetAnchor())
			if fp != filePath {
				return false
			}
			if wantLine > 0 {
				if line := reviewCommentStartLine(c.GetAnchor()); line > 0 && line != wantLine {
					return false
				}
			}
			return true
		}
		return false
	}
	toView := func(c *leapmuxv1.ReviewDraftComment) searchShowReviewComment {
		return searchShowReviewComment{
			ID:          c.GetId(),
			WorkspaceID: c.GetWorkspaceId(),
			RepoRoot:    c.GetRepoRoot(),
			FilePath:    reviewCommentFilePath(c.GetAnchor()),
			AnchorKind:  reviewAnchorKindWireName(c.GetAnchor()),
			Body:        c.GetBody(),
		}
	}

	var reqs []*leapmuxv1.ListReviewDraftCommentsRequest
	if repoRoot != "" {
		reqs = append(reqs, &leapmuxv1.ListReviewDraftCommentsRequest{Path: repoRoot})
	} else {
		if workspaces, err := listActiveWorkspaces(s.ctx, s.c, ""); err == nil && len(workspaces) > 0 {
			for _, ws := range workspaces {
				reqs = append(reqs, &leapmuxv1.ListReviewDraftCommentsRequest{WorkspaceId: ws.GetId()})
			}
		}
		reqs = append(reqs, &leapmuxv1.ListReviewDraftCommentsRequest{})
	}

	for _, wid := range workers {
		for _, req := range reqs {
			var resp leapmuxv1.ListReviewDraftCommentsResponse
			if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, req, &resp); err != nil {
				continue
			}
			var matched []searchShowReviewComment
			for _, c := range resp.GetComments() {
				if matchComment(c) {
					matched = append(matched, toView(c))
				}
			}
			if len(matched) > 0 {
				return searchShowReviewResult{
					Locator:  loc,
					WorkerID: wid,
					Comments: matched,
				}, nil
			}
		}
	}
	return nil, cli.Newf(cli.CodeNotFound, "review comment not found for locator %q", loc)
}

func reviewCommentFilePath(anchor *leapmuxv1.ReviewCommentAnchor) string {
	switch t := anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		return t.FileDiff.GetFilePath()
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		return t.FileLines.GetFilePath()
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		return t.FileQuote.GetFilePath()
	default:
		return ""
	}
}

func reviewCommentStartLine(anchor *leapmuxv1.ReviewCommentAnchor) int32 {
	switch t := anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		if t.FileDiff.GetNewStartLine() > 0 {
			return t.FileDiff.GetNewStartLine()
		}
		return t.FileDiff.GetOldStartLine()
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		return t.FileLines.GetStartLine()
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		return t.FileQuote.GetStartLine()
	default:
		return 0
	}
}

func readFileUpToLine(ctx context.Context, peer control.Peer, workerID, filePath string, targetEndLine int) (string, error) {
	var buf strings.Builder
	var offset int64
	linesSeen := 0
	for {
		var resp leapmuxv1.ReadFileResponse
		if err := callInnerRPC(ctx, peer, workerID, leapmuxv1connect.WorkerFileServiceReadFileProcedure, &leapmuxv1.ReadFileRequest{
			Path:   filePath,
			Offset: offset,
		}, &resp); err != nil {
			return "", err
		}
		chunk := resp.GetContent()
		if len(chunk) == 0 {
			break
		}
		buf.Write(chunk)
		offset += int64(len(chunk))
		linesSeen += strings.Count(string(chunk), "\n")
		if targetEndLine > 0 && linesSeen >= targetEndLine {
			break
		}
		if resp.GetTotalSize() > 0 && offset >= resp.GetTotalSize() {
			break
		}
		if resp.GetTotalSize() == 0 {
			break
		}
	}
	return buf.String(), nil
}

func formatProtoMemoryLevelLabel(lvl *leapmuxv1.MemoryLevel) string {
	if lvl == nil {
		return ""
	}
	switch t := lvl.Level.(type) {
	case *leapmuxv1.MemoryLevel_User:
		return "user"
	case *leapmuxv1.MemoryLevel_RepositoryKey:
		return "repository:" + t.RepositoryKey
	case *leapmuxv1.MemoryLevel_RepositoryPath:
		return "repository:" + t.RepositoryPath
	case *leapmuxv1.MemoryLevel_WorkspaceId:
		return "workspace:" + t.WorkspaceId
	case *leapmuxv1.MemoryLevel_RoleId:
		return "role:" + t.RoleId
	default:
		return ""
	}
}
