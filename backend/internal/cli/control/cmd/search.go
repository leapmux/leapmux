package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newSearchCommand() *cobra.Command {
	cmd := withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "search [query]",
		Short: "Search chats, code, artifacts, memory, reviews, and automations over E2EE",
		Long: `Search across agent transcripts, workspace files, saved artifacts, shared
memory, draft review comments, and automations directly on Workers over E2EE.

Inside a LeapMux tab, search defaults to the current workspace; pass --everywhere
to widen across all online Workers and workspaces. Plaintext never passes through
the Hub.`,
		Args: map[string]string{
			"query": "Query text with optional inline filters (such as type:code, is:closed, /regex/).",
		},
		Examples: []cli.Example{
			{Command: `leapmux search "retry backoff"`},
			{Comment: "Search code and chats across every Worker.", Command: `leapmux search "authMiddleware" --type code --type chat --everywhere`},
			{Comment: "Stream NDJSON hits with a byte ceiling.", Command: `leapmux search "timeout" --format ndjson --stream --max-bytes 65536`},
		},
		Flags: func(fs *pflag.FlagSet) {
			// Scope flags
			addTargetWorkspaceFlagWithUsage(fs, "limit search to this workspace")
			addWorkerFilterFlag(fs)
			fs.Bool("everywhere", false, "search across all workspaces and online Workers")
			fs.StringArray("root", nil, "explicit directory root to search for code; repeat for several")
			for _, name := range []string{"workspace", "worker", "everywhere", "root"} {
				cli.SetFlagGroup(fs, name, "Scope")
			}

			// Filter flags
			fs.StringArray("type", nil, "domain to search; repeat for several (chat, code, file, artifact, memory, review, automation)")
			fs.StringArray("in", nil, "transcript part to match; repeat for several (prompt, reply, thinking, plan, tool_call, tool_output, error, notification)")
			fs.String("provider", "", "limit chat search to this agent provider (such as claude, codex)")
			fs.String("agent", "", `limit search to this agent (id, prefix, title, or "self")`)
			fs.StringArray("glob", nil, `include only files matching this glob (such as "**/*.go")`)
			fs.StringArray("exclude-glob", nil, "exclude files matching this glob")
			fs.StringArray("lang", nil, "limit code search to this language (such as go, ts)")
			fs.StringArray("kind", nil, "limit artifact search to this artifact kind (such as markdown, html, binary)")
			fs.StringArray("level", nil, "limit memory search to this level (such as user, workspace:<id>)")
			fs.String("since", "", "include only items at or after this RFC 3339 time or duration (such as 24h)")
			fs.String("before", "", "include only items at or before this RFC 3339 time or duration")
			fs.Bool("include-archived", false, "include archived workspaces and artifacts")
			fs.Bool("include-closed", false, "include retained closed agent transcripts")
			fs.Bool("include-hidden", false, "include artifacts hidden from the library")
			fs.Bool("all-versions", false, "search all artifact revisions, not only the latest")
			fs.Bool("all-worktrees", false, "do not collapse identical hits across linked Git worktrees")
			fs.Bool("no-ignore", false, "do not skip files excluded by .gitignore")
			fs.Bool("hidden", false, "include hidden dotfiles and dot-directories in code search")
			for _, name := range []string{
				"type", "in", "provider", "agent", "glob", "exclude-glob", "lang", "kind", "level",
				"since", "before", "include-archived", "include-closed", "include-hidden",
				"all-versions", "all-worktrees", "no-ignore", "hidden",
			} {
				cli.SetFlagGroup(fs, name, "Filter")
			}

			// Match flags
			fs.Bool("regex", false, "treat query as an RE2 regular expression")
			fs.Bool("literal", false, "match query literally without query operators")
			fs.Bool("case-sensitive", false, "match case-sensitively")
			fs.Bool("whole-word", false, "match whole words only")
			fs.Bool("exhaustive", false, "bypass scan caps for thorough code search")
			fs.String("sort", "best", "result ordering")
			cli.SetEnum(fs, "sort", "best", "newest", "oldest", "source")
			fs.IntP("limit", "n", contracts.SearchDefaultLimit, "maximum number of hits to return")
			fs.String("cursor", "", "pagination cursor from a previous search response")
			for _, name := range []string{"regex", "literal", "case-sensitive", "whole-word", "exhaustive", "sort", "limit", "cursor"} {
				cli.SetFlagGroup(fs, name, "Match")
			}

			// Output flags
			fs.IntP("context", "C", 0, "number of surrounding context lines for code matches")
			fs.Int("max-bytes", 0, "truncate serialized output to stay within this byte ceiling")
			fs.String("query-file", "", `read query text from a file, or "-" for standard input`)
			fs.Bool("stream", false, "emit hits incrementally as Workers respond (NDJSON)")
			fs.Bool("require-complete", false, "fail with non-zero exit if any Worker fails or coverage is incomplete")
			fs.Bool("exit-code", false, "exit with code 1 when zero hits match")
			for _, name := range []string{"context", "max-bytes", "query-file", "stream", "require-complete", "exit-code"} {
				cli.SetFlagGroup(fs, name, "Output")
			}
		},
		FlagComplete: map[string]cobra.CompletionFunc{
			"provider": completeProviderFlag,
		},
		Run: runUnifiedSearch,
	}), commandSshPolicy{temporary: temporarySshAllow})

	cmd.AddCommand(
		newSearchShowCommand(),
		newSearchStatusCommand(),
		newSearchRebuildCommand(),
	)
	return cmd
}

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

func newSearchStatusCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "status",
		Short: "Show Worker search index health, counts, quotas, and indexed roots",
		Long:  "Inspect local search index status across one or all online Workers.",
		Examples: []cli.Example{
			{Command: "leapmux search status"},
			{Command: "leapmux search status --worker w1 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFilterFlag(fs)
		},
		Run: runSearchStatus,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

func newSearchRebuildCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "rebuild",
		Short:   "Rebuild, pause, resume, clear, or configure Worker search indexes",
		Mutates: true,
		Long:    "Manage the disposable search indexes on one or all online Workers.",
		Examples: []cli.Example{
			{Command: "leapmux search rebuild --worker w1"},
			{Comment: "Pause code indexing on all Workers.", Command: "leapmux search rebuild --domain code --action pause"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFilterFlag(fs)
			fs.String("domain", "all", "search domain to manage")
			cli.SetEnum(fs, "domain", "all", "chat", "code", "artifact")
			fs.String("action", "rebuild", "management action to run")
			cli.SetEnum(fs, "action", "rebuild", "pause", "resume", "clear", "forget-root", "set-quotas")
			fs.String("root", "", "canonical root path for --action forget-root")
			fs.Uint64("doc-quota-bytes", 0, "document index quota in bytes for --action set-quotas")
			fs.Uint64("code-quota-bytes", 0, "code index quota in bytes for --action set-quotas")
		},
		Run: runSearchRebuild,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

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
	WorkersQueried   int      `json:"workers_queried"`
	WorkersSucceeded int      `json:"workers_succeeded"`
	WorkersFailed    int      `json:"workers_failed"`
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
}

func (r unifiedSearchResult) QuietLines() []string {
	out := make([]string, 0, len(r.Hits))
	for _, h := range r.Hits {
		out = append(out, h.Locator)
	}
	return out
}

func (r unifiedSearchResult) RenderText(w io.Writer) error {
	for _, h := range r.Hits {
		var snip strings.Builder
		for _, seg := range h.Segments {
			snip.WriteString(termsanitize.SingleLine(seg.Text))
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

func runUnifiedSearch(inv *cli.Invocation) (any, error) {
	rawQuery := strings.TrimSpace(inv.Arg("query"))
	if qf := strings.TrimSpace(stringFlag(inv, "query-file")); qf != "" {
		var data []byte
		var err error
		if qf == "-" {
			data, err = io.ReadAll(inv.Stdin)
		} else {
			data, err = os.ReadFile(qf)
		}
		if err != nil {
			return nil, cli.Wrap(cli.CodeUsage, err, "read --query-file")
		}
		rawQuery = strings.TrimSpace(string(data))
	}
	if rawQuery == "" {
		return nil, cli.Usagef("query is required (pass <query> or --query-file)")
	}

	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if !inv.Changed("limit") && inv.Printer != nil && inv.Printer.Format == cli.FormatJSON {
		limit = contracts.SearchDefaultJSONLimit
	}
	if limit <= 0 || limit > contracts.SearchMaxLimit {
		return nil, cli.Usagef("--limit must be between 1 and %d", contracts.SearchMaxLimit)
	}
	maxBytes, err := inv.Command.Flags().GetInt("max-bytes")
	if err != nil {
		return nil, err
	}
	if maxBytes < 0 {
		return nil, cli.Usagef("--max-bytes must not be negative")
	}
	ctxLines, err := inv.Command.Flags().GetInt("context")
	if err != nil {
		return nil, err
	}
	if ctxLines < 0 {
		return nil, cli.Usagef("--context must not be negative")
	}

	sinceStr, err := parseSinceFlag(stringFlag(inv, "since"), time.Now())
	if err != nil {
		return nil, err
	}
	beforeStr, err := parseSinceFlag(stringFlag(inv, "before"), time.Now())
	if err != nil {
		return nil, err
	}
	provider, err := parseProviderFlag(stringFlag(inv, "provider"))
	if err != nil {
		return nil, err
	}
	sortMode := parseSearchSortFlag(stringFlag(inv, "sort"))

	parsed := query.Parse(rawQuery)
	if parsed.Error != "" && !boolFlag(inv, "literal") {
		return nil, cli.Usagef("%s", parsed.Error)
	}

	// Merge inline query filters with CLI flags.
	typesFlag, _ := inv.Command.Flags().GetStringArray("type")
	domains, err := resolveSearchDomains(typesFlag, parsed.Filters)
	if err != nil {
		return nil, err
	}
	includeArchived := boolFlag(inv, "include-archived") || hasIsFilter(parsed.Filters, "archived")
	includeClosed := boolFlag(inv, "include-closed") || hasIsFilter(parsed.Filters, "closed")
	includeHidden := boolFlag(inv, "include-hidden") || hasIsFilter(parsed.Filters, "hidden")
	allVersions := boolFlag(inv, "all-versions") || hasFilterVal(parsed.Filters, "versions", "all")

	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	// Scope resolution: inside a tab defaults to current workspace unless --everywhere or explicit worker/root/agent.
	everywhere := boolFlag(inv, "everywhere")
	explicitRoots, _ := inv.Command.Flags().GetStringArray("root")
	workspaceID := ""
	var targetWorkers []string
	workerCodeRoots := map[string][]string{}
	var agentIDs []string

	switch {
	case inv.Changed("agent"):
		got, resErr := s.resolveTab(resolve.KindAgent, stringFlag(inv, "agent"), resolve.Need{WorkerID: true})
		if resErr != nil {
			return nil, resErr
		}
		targetWorkers = []string{got.WorkerID}
		agentIDs = []string{got.ID}
	case s.hasActiveWorkerFilter():
		wid, wErr := s.workerScope()
		if wErr != nil {
			return nil, wErr
		}
		targetWorkers = []string{wid}
	default:
		// Check workspace scoping (explicit --workspace or ambient tab workspace when !everywhere).
		if inv.Changed("workspace") {
			ws, wsErr := s.resolveWorkspaceOrDefault(stringFlag(inv, "workspace"))
			if wsErr != nil {
				return nil, wsErr
			}
			workspaceID = ws.ID
		} else if !everywhere && len(explicitRoots) == 0 && s.selfTabID() != "" {
			if ws, wsErr := s.resolveWorkspaceOrDefault(""); wsErr == nil && ws.ID != "" {
				workspaceID = ws.ID
			}
		}

		workers, listErr := listAllWorkers(s.ctx, s.c)
		if listErr != nil {
			if _, isIPC := s.c.(*control.WorkerIPCClient); isIPC {
				if wid, wErr := s.workerScope(); wErr == nil && wid != "" {
					targetWorkers = []string{wid}
				}
			}
			if len(targetWorkers) == 0 {
				return nil, listErr
			}
		} else {
			for _, w := range workers {
				if w.GetOnline() {
					targetWorkers = append(targetWorkers, w.GetId())
				}
			}
		}
	}

	// If workspace-scoped and searching CODE or REVIEW without explicit roots, discover workspace roots per Worker.
	if workspaceID != "" && len(explicitRoots) == 0 && (slices.Contains(domains, leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE) || slices.Contains(domains, leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW)) {
		addRoot := func(wid, wd string) {
			wid = strings.TrimSpace(wid)
			wd = strings.TrimSpace(wd)
			if wid == "" || wd == "" {
				return
			}
			if !slices.Contains(workerCodeRoots[wid], wd) {
				workerCodeRoots[wid] = append(workerCodeRoots[wid], wd)
			}
		}
		if s.selfTabID() != "" {
			addRoot(os.Getenv(controlenv.WorkerIDVariable), os.Getenv(controlenv.WorkingDirVariable))
		}
		if tabs, tErr := s.listWorkspaceTabs(leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED); tErr == nil {
			agentTabsByWorker := map[string]map[string]struct{}{}
			termTabsByWorker := map[string][]string{}
			for _, t := range tabs {
				wid := t.GetWorkerId()
				if wid == "" {
					continue
				}
				switch t.GetTab().GetTabType() {
				case leapmuxv1.TabType_TAB_TYPE_AGENT:
					if agentTabsByWorker[wid] == nil {
						agentTabsByWorker[wid] = map[string]struct{}{}
					}
					agentTabsByWorker[wid][t.GetTab().GetTabId()] = struct{}{}
				case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
					termTabsByWorker[wid] = append(termTabsByWorker[wid], t.GetTab().GetTabId())
				default:
				}
			}
			for wid, tabSet := range agentTabsByWorker {
				var resp leapmuxv1.ListAgentsResponse
				if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{}, &resp); err == nil {
					for _, ag := range resp.GetAgents() {
						if _, ok := tabSet[ag.GetId()]; ok {
							addRoot(wid, ag.GetWorkingDir())
						}
					}
				}
			}
			for wid, tabIDs := range termTabsByWorker {
				var resp leapmuxv1.ListTerminalsResponse
				if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{TabIds: tabIDs}, &resp); err == nil {
					for _, term := range resp.GetTerminals() {
						addRoot(wid, term.GetWorkingDir())
					}
				}
			}
		}
	}

	caseMode := leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART
	if boolFlag(inv, "case-sensitive") {
		caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE
	}
	baseCommon := &leapmuxv1.SearchCommonQuery{
		RawQuery:          rawQuery,
		Literal:           boolFlag(inv, "literal"),
		Regex:             boolFlag(inv, "regex"),
		CaseMode:          caseMode,
		WholeWord:         boolFlag(inv, "whole-word"),
		Sort:              sortMode,
		ResultMode:        leapmuxv1.SearchResultMode_SEARCH_RESULT_MODE_RANKED,
		Limit:             uint32(limit),
		ActiveWorkspaceId: workspaceID,
		ActiveWorkingDir:  strings.TrimSpace(os.Getenv(controlenv.WorkingDirVariable)),
		SinceRfc3339:      sinceStr,
		BeforeRfc3339:     beforeStr,
		ContextLines:      uint32(ctxLines),
		Exhaustive:        boolFlag(inv, "exhaustive"),
	}

	streamNDJSON := boolFlag(inv, "stream") && inv.Printer != nil && inv.Printer.Format == cli.FormatNDJSON
	var onHit func(*leapmuxv1.SearchHit) error
	if streamNDJSON {
		onHit = func(h *leapmuxv1.SearchHit) error {
			return inv.Printer.Event(toSearchHitJSON(h))
		}
	}

	partsFlag, _ := inv.Command.Flags().GetStringArray("in")
	globsFlag, _ := inv.Command.Flags().GetStringArray("glob")
	excludeGlobsFlag, _ := inv.Command.Flags().GetStringArray("exclude-glob")
	langsFlag, _ := inv.Command.Flags().GetStringArray("lang")
	kindsFlag, _ := inv.Command.Flags().GetStringArray("kind")
	levelsFlag, _ := inv.Command.Flags().GetStringArray("level")

	var (
		allProtoHits []*leapmuxv1.SearchHit
		allStats     []*leapmuxv1.SearchCorpusStats
		warnings     []string
		anyMore      bool
		anyApprox    bool
		anyWarming   bool
		complete     = true
		nextCursor   string
		queriedSet   = map[string]struct{}{}
		succeededSet = map[string]struct{}{}
		failedSet    = map[string]struct{}{}
	)

	for _, dom := range domains {
		domWorkers := targetWorkers
		if dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY && len(domWorkers) > 1 {
			// Route shared memory to a single leader Worker so entries are never duplicated.
			domWorkers = domWorkers[:1]
		}
		if dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE && workspaceID != "" && len(explicitRoots) == 0 && len(workerCodeRoots) > 0 {
			// Skip Workers without roots in this workspace.
			var filtered []string
			for _, w := range domWorkers {
				if len(workerCodeRoots[w]) > 0 {
					filtered = append(filtered, w)
				}
			}
			domWorkers = filtered
		}
		for _, w := range domWorkers {
			queriedSet[w] = struct{}{}
		}

		res := executeDomainFanout(s.ctx, s.c, searchFanoutSpec{
			domain:      dom,
			procedure:   procedureForDomain(dom),
			workerIDs:   domWorkers,
			sortMode:    sortMode,
			limit:       limit,
			cursor:      stringFlag(inv, "cursor"),
			activeWS:    baseCommon.GetActiveWorkspaceId(),
			baseCommon:  baseCommon,
			onStreamHit: onHit,
			buildRequest: func(wid string, common *leapmuxv1.SearchCommonQuery) proto.Message {
				switch dom {
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT:
					var provs []leapmuxv1.AgentProvider
					if provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
						provs = []leapmuxv1.AgentProvider{provider}
					}
					return &leapmuxv1.SearchTranscriptsRequest{
						Common:          common,
						AgentIds:        agentIDs,
						WorkspaceId:     workspaceID,
						Providers:       provs,
						Parts:           partsFlag,
						IncludeArchived: includeArchived,
						IncludeClosed:   includeClosed,
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE:
					roots := explicitRoots
					if len(roots) == 0 && len(workerCodeRoots[wid]) > 0 {
						roots = workerCodeRoots[wid]
					}
					return &leapmuxv1.SearchCodeRequest{
						Common:              common,
						Roots:               roots,
						Glob:                globsFlag,
						ExcludeGlob:         excludeGlobsFlag,
						Languages:           langsFlag,
						IncludeHidden:       boolFlag(inv, "hidden"),
						NoIgnore:            boolFlag(inv, "no-ignore"),
						IncludeAllWorktrees: boolFlag(inv, "all-worktrees"),
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT:
					return &leapmuxv1.SearchArtifactsRequest{
						Common:          common,
						Kinds:           parseArtifactKindsFlag(kindsFlag),
						AgentIds:        agentIDs,
						AllVersions:     allVersions,
						IncludeHidden:   includeHidden,
						IncludeArchived: includeArchived,
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY:
					return &leapmuxv1.SearchMemoryRequest{
						Common:              common,
						Levels:              levelsFlag,
						IncludeRoles:        true,
						IncludeInstructions: true,
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW:
					roots := explicitRoots
					if len(roots) == 0 && len(workerCodeRoots[wid]) > 0 {
						roots = workerCodeRoots[wid]
					}
					return &leapmuxv1.SearchReviewsRequest{
						Common:      common,
						WorkspaceId: workspaceID,
						RepoRoots:   roots,
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION:
					return &leapmuxv1.SearchAutomationsRequest{
						Common:      common,
						WorkspaceId: workspaceID,
						IncludeRuns: true,
					}
				default:
					return nil
				}
			},
		})

		allProtoHits = append(allProtoHits, res.hits...)
		if res.corpusStats != nil {
			allStats = append(allStats, res.corpusStats)
		}
		if !res.complete {
			complete = false
		}
		if res.hasMore {
			anyMore = true
		}
		if res.approximate {
			anyApprox = true
		}
		if res.indexWarming {
			anyWarming = true
		}
		if nextCursor == "" && res.nextCursor != "" {
			nextCursor = res.nextCursor
		}
		warnings = append(warnings, res.warnings...)
		for _, f := range res.failures {
			failedSet[f.workerID] = struct{}{}
		}
		for _, w := range domWorkers {
			if _, failed := failedSet[w]; !failed {
				succeededSet[w] = struct{}{}
			}
		}
	}

	mergedStats := rank.MergeCorpusStats(allStats)
	rank.SortHits(allProtoHits, sortMode, mergedStats, time.Now().UnixMilli(), baseCommon.GetActiveWorkspaceId())
	if len(allProtoHits) > limit {
		allProtoHits = allProtoHits[:limit]
		anyMore = true
	}

	jsonHits := make([]searchHitJSON, 0, len(allProtoHits))
	for _, h := range allProtoHits {
		jsonHits = append(jsonHits, toSearchHitJSON(h))
	}

	out := unifiedSearchResult{
		Query: rawQuery,
		Hits:  jsonHits,
		Coverage: searchCoverageJSON{
			WorkersQueried:   len(queriedSet),
			WorkersSucceeded: len(succeededSet),
			WorkersFailed:    len(failedSet),
			Warnings:         warnings,
		},
		Complete:     complete,
		More:         anyMore,
		Approximate:  anyApprox,
		IndexWarming: anyWarming,
		NextCursor:   nextCursor,
	}

	if maxBytes > 0 {
		out = applyMaxBytesCap(out, maxBytes)
	}

	if boolFlag(inv, "require-complete") && (!out.Complete || out.Coverage.WorkersFailed > 0) {
		return nil, cli.Newf(cli.CodeUnavailable, "search coverage incomplete (%d/%d Workers succeeded)", out.Coverage.WorkersSucceeded, out.Coverage.WorkersQueried)
	}
	if boolFlag(inv, "exit-code") && len(out.Hits) == 0 {
		return nil, &cli.Error{Code: cli.CodeInternal, Message: "no matches"}
	}
	if streamNDJSON {
		return nil, nil
	}
	return out, nil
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

func searchDomainWireName(d leapmuxv1.SearchDomain) string {
	switch d {
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT:
		return "chat"
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE:
		return "code"
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT:
		return "artifact"
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY:
		return "memory"
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW:
		return "review"
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION:
		return "automation"
	default:
		return "unknown"
	}
}

func parseSearchSortFlag(raw string) leapmuxv1.SearchSort {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "newest":
		return leapmuxv1.SearchSort_SEARCH_SORT_NEWEST
	case "oldest":
		return leapmuxv1.SearchSort_SEARCH_SORT_OLDEST
	case "source":
		return leapmuxv1.SearchSort_SEARCH_SORT_SOURCE
	default:
		return leapmuxv1.SearchSort_SEARCH_SORT_BEST
	}
}

func resolveSearchDomains(typesFlag []string, filters []query.Filter) ([]leapmuxv1.SearchDomain, error) {
	var rawTokens []string
	rawTokens = append(rawTokens, typesFlag...)
	for _, f := range filters {
		if f.Key == "type" && !f.Negated {
			rawTokens = append(rawTokens, f.Value)
		}
	}
	if len(rawTokens) == 0 {
		return []leapmuxv1.SearchDomain{
			leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
			leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
			leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY,
			leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
			leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION,
		}, nil
	}
	var out []leapmuxv1.SearchDomain
	for _, tok := range rawTokens {
		var d leapmuxv1.SearchDomain
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "chat", "chats":
			d = leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT
		case "code", "file", "files":
			d = leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE
		case "artifact", "artifacts":
			d = leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT
		case "memory", "memories":
			d = leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY
		case "review", "reviews":
			d = leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW
		case "automation", "automations":
			d = leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION
		default:
			return nil, cli.Usagef("unknown search domain %q (want chat, code, file, artifact, memory, review, automation)", tok)
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out, nil
}

func parseArtifactKindsFlag(raw []string) []leapmuxv1.ArtifactKind {
	var out []leapmuxv1.ArtifactKind
	for _, k := range raw {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "markdown", "md":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN)
		case "html":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML)
		case "svg":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG)
		case "mermaid":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID)
		case "table":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE)
		case "chart":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART)
		case "csv":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV)
		case "tsv":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV)
		case "image":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE)
		case "pdf":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF)
		case "carousel":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL)
		case "binary":
			out = append(out, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY)
		}
	}
	return out
}

func hasIsFilter(filters []query.Filter, val string) bool {
	return hasFilterVal(filters, "is", val)
}

func hasFilterVal(filters []query.Filter, key, val string) bool {
	for _, f := range filters {
		if f.Key == key && !f.Negated && strings.EqualFold(f.Value, val) {
			return true
		}
	}
	return false
}

func applyMaxBytesCap(res unifiedSearchResult, maxBytes int) unifiedSearchResult {
	for len(res.Hits) > 0 {
		b, err := json.Marshal(res)
		if err != nil || len(b) <= maxBytes {
			return res
		}
		res.Hits = res.Hits[:len(res.Hits)-1]
		res.Truncated = true
		res.More = true
	}
	return res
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
		if s.hasActiveWorkerFilter() {
			wid, err = s.workerScope()
			if err != nil {
				return nil, err
			}
		} else if got, resErr := s.resolveTab(resolve.KindAgent, parts[1], resolve.Need{WorkerID: true}); resErr == nil {
			wid = got.WorkerID
		} else if boolFlag(inv, "include-closed") {
			if workers, wErr := listAllWorkers(s.ctx, s.c); wErr == nil {
				for _, w := range workers {
					if w.GetOnline() {
						var probe leapmuxv1.GetAgentMessagesResponse
						if callInnerRPC(s.ctx, s.c, w.GetId(), leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
							AgentId:       parts[1],
							Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: seq, PrecedingRows: int32(ctxCount)}},
							IncludeClosed: true,
						}, &probe) == nil && len(probe.GetMessages()) > 0 {
							wid = w.GetId()
							break
						}
					}
				}
			}
		}
		if wid == "" {
			return nil, cli.Newf(cli.CodeNotFound, "could not locate agent %s (pass --worker and --include-closed for closed agents)", parts[1])
		}
		var resp leapmuxv1.GetAgentMessagesResponse
		if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
			AgentId:       parts[1],
			Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: seq, PrecedingRows: int32(ctxCount)}},
			IncludeClosed: boolFlag(inv, "include-closed"),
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
		var resp leapmuxv1.ReadFileResponse
		if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerFileServiceReadFileProcedure, &leapmuxv1.ReadFileRequest{
			Path: filePath,
		}, &resp); err != nil {
			return nil, err
		}
		return map[string]any{
			"locator": loc,
			"path":    filePath,
			"content": string(resp.GetContent()),
		}, nil

	default:
		return nil, cli.Usagef("unsupported locator prefix %q", parts[0])
	}
}

type searchStatusRow struct {
	WorkerID        string   `json:"worker_id" table:"WORKER,short"`
	Domain          string   `json:"domain" table:"DOMAIN"`
	State           string   `json:"state" table:"STATE"`
	DocCount        uint64   `json:"doc_count" table:"DOCS"`
	DiskBytes       uint64   `json:"disk_bytes" table:"BYTES"`
	ProgressPercent uint32   `json:"progress_percent" table:"PROGRESS"`
	Paused          bool     `json:"paused" table:"PAUSED"`
	IndexedRoots    []string `json:"indexed_roots,omitempty"`
}

func runSearchStatus(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workers, err := resolveSearchTargetWorkers(s)
	if err != nil {
		return nil, err
	}
	var rows []searchStatusRow
	for _, wid := range workers {
		var resp leapmuxv1.GetSearchIndexStatusResponse
		if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure, &leapmuxv1.GetSearchIndexStatusRequest{}, &resp); err != nil {
			if len(workers) == 1 {
				return nil, err
			}
			continue
		}
		for _, d := range resp.GetDomains() {
			rows = append(rows, searchStatusRow{
				WorkerID:        wid,
				Domain:          searchDomainWireName(d.GetDomain()),
				State:           enumToken(d.GetState()),
				DocCount:        d.GetDocCount(),
				DiskBytes:       d.GetDiskBytes(),
				ProgressPercent: d.GetProgressPercent(),
				Paused:          d.GetPaused(),
				IndexedRoots:    d.GetIndexedRoots(),
			})
		}
	}
	return map[string]any{"domains": rows}, nil
}

func runSearchRebuild(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workers, err := resolveSearchTargetWorkers(s)
	if err != nil {
		return nil, err
	}

	var action leapmuxv1.SearchIndexAction
	switch strings.ToLower(stringFlag(inv, "action")) {
	case "rebuild":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD
	case "pause":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE
	case "resume":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME
	case "clear":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_CLEAR
	case "forget-root":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_FORGET_ROOT
	case "set-quotas":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS
	default:
		return nil, cli.Usagef("unsupported --action %q", stringFlag(inv, "action"))
	}

	var dom leapmuxv1.SearchDomain
	switch strings.ToLower(stringFlag(inv, "domain")) {
	case "chat":
		dom = leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT
	case "code":
		dom = leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE
	case "artifact":
		dom = leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT
	}

	docQuota, _ := inv.Command.Flags().GetUint64("doc-quota-bytes")
	codeQuota, _ := inv.Command.Flags().GetUint64("code-quota-bytes")
	req := &leapmuxv1.ManageSearchIndexRequest{
		Action:         action,
		Domain:         dom,
		RootPath:       stringFlag(inv, "root"),
		DocQuotaBytes:  docQuota,
		CodeQuotaBytes: codeQuota,
	}

	var rows []searchStatusRow
	for _, wid := range workers {
		var resp leapmuxv1.ManageSearchIndexResponse
		if err := callInnerRPC(s.ctx, s.c, wid, leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, req, &resp); err != nil {
			return nil, err
		}
		for _, d := range resp.GetDomains() {
			rows = append(rows, searchStatusRow{
				WorkerID:        wid,
				Domain:          searchDomainWireName(d.GetDomain()),
				State:           enumToken(d.GetState()),
				DocCount:        d.GetDocCount(),
				DiskBytes:       d.GetDiskBytes(),
				ProgressPercent: d.GetProgressPercent(),
				Paused:          d.GetPaused(),
				IndexedRoots:    d.GetIndexedRoots(),
			})
		}
	}
	return map[string]any{"domains": rows}, nil
}

func resolveSearchTargetWorkers(s *session) ([]string, error) {
	if s.hasActiveWorkerFilter() {
		wid, err := s.workerScope()
		if err != nil {
			return nil, err
		}
		return []string{wid}, nil
	}
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		if _, isIPC := s.c.(*control.WorkerIPCClient); isIPC {
			if wid, wErr := s.workerScope(); wErr == nil && wid != "" {
				return []string{wid}, nil
			}
		}
		return nil, err
	}
	var out []string
	for _, w := range workers {
		if w.GetOnline() {
			out = append(out, w.GetId())
		}
	}
	return out, nil
}
