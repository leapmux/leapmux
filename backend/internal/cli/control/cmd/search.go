package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/quartz"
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

	var parsed query.ParsedQuery
	if !boolFlag(inv, "literal") && !boolFlag(inv, "regex") {
		parsed = query.Parse(rawQuery)
		if parsed.Error != "" {
			return nil, cli.Usagef("%s", parsed.Error)
		}
	}

	now := time.Now()
	sinceRaw := stringFlag(inv, "since")
	if !inv.Changed("since") {
		if vals := filterValues(parsed.Filters, "since"); len(vals) > 0 {
			sinceRaw = vals[len(vals)-1]
		}
	}
	sinceStr, err := parseSinceFlag(sinceRaw, now)
	if err != nil {
		return nil, err
	}
	beforeRaw := stringFlag(inv, "before")
	if !inv.Changed("before") {
		if vals := filterValues(parsed.Filters, "before"); len(vals) > 0 {
			beforeRaw = vals[len(vals)-1]
		}
	}
	beforeStr, err := parseSinceFlag(beforeRaw, now)
	if err != nil {
		return nil, err
	}
	var providers []leapmuxv1.AgentProvider
	if p, pErr := parseProviderFlag(stringFlag(inv, "provider")); pErr != nil {
		return nil, pErr
	} else if p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		providers = append(providers, p)
	}
	for _, rawProv := range filterValues(parsed.Filters, "provider") {
		p, pErr := parseProviderFlag(rawProv)
		if pErr != nil {
			return nil, pErr
		}
		if p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !slices.Contains(providers, p) {
			providers = append(providers, p)
		}
	}
	sortRaw := stringFlag(inv, "sort")
	if !inv.Changed("sort") {
		if vals := filterValues(parsed.Filters, "sort"); len(vals) > 0 {
			sortRaw = vals[len(vals)-1]
		}
	}
	sortMode, err := parseSearchSortStrict(sortRaw)
	if err != nil {
		return nil, err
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
	includeDeleted := hasIsFilter(parsed.Filters, "deleted")
	allVersions := boolFlag(inv, "all-versions") || hasFilterVal(parsed.Filters, "versions", "all")

	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	// Scope resolution: inside a tab defaults to current workspace unless --everywhere or explicit worker/root/agent.
	everywhere := boolFlag(inv, "everywhere")
	explicitRoots, _ := inv.Command.Flags().GetStringArray("root")
	repoFilterVals := filterValues(parsed.Filters, "repo")
	for _, rv := range repoFilterVals {
		if strings.HasPrefix(rv, "/") || strings.HasPrefix(rv, "~") || strings.HasPrefix(rv, ".") {
			explicitRoots = appendUniqueStrings(explicitRoots, []string{rv})
		}
	}
	workspaceID := ""
	ambientWorkspace := false
	var targetWorkers []string
	var offlineWorkers []string
	workerCodeRoots := map[string][]string{}
	var agentIDs []string

	inlineWorkspaceVals := filterValues(parsed.Filters, "workspace")
	inlineWorkerVals := filterValues(parsed.Filters, "worker")
	inlineAgentVals := filterValues(parsed.Filters, "agent")

	if inv.Changed("workspace") {
		ws, wsErr := s.resolveWorkspaceOrDefault(stringFlag(inv, "workspace"))
		if wsErr != nil {
			return nil, wsErr
		}
		workspaceID = ws.ID
	} else if len(inlineWorkspaceVals) > 0 {
		if ws, wsErr := s.resolveWorkspaceOrDefault(inlineWorkspaceVals[len(inlineWorkspaceVals)-1]); wsErr == nil && ws.ID != "" {
			workspaceID = ws.ID
		} else {
			workspaceID = inlineWorkspaceVals[len(inlineWorkspaceVals)-1]
		}
	} else if !everywhere && len(explicitRoots) == 0 && !inv.Changed("agent") && len(inlineAgentVals) == 0 && !s.hasActiveWorkerFilter() && len(inlineWorkerVals) == 0 && s.selfTabID() != "" {
		if ws, wsErr := s.resolveWorkspaceOrDefault(""); wsErr == nil && ws.ID != "" {
			workspaceID = ws.ID
			ambientWorkspace = true
		}
	}

	switch {
	case inv.Changed("agent"):
		got, resErr := s.resolveTab(resolve.KindAgent, stringFlag(inv, "agent"), resolve.Need{WorkerID: true})
		if resErr != nil {
			return nil, resErr
		}
		targetWorkers = []string{got.WorkerID}
		agentIDs = []string{got.ID}
	default:
		online, offline, listErr := resolveSearchWorkersWithOffline(s)
		if listErr != nil {
			return nil, listErr
		}
		targetWorkers = online
		offlineWorkers = offline
		if len(inlineWorkerVals) > 0 && !s.hasActiveWorkerFilter() {
			var narrowed []string
			for _, w := range targetWorkers {
				if slices.Contains(inlineWorkerVals, w) {
					narrowed = append(narrowed, w)
				}
			}
			if len(narrowed) == 0 {
				narrowed = inlineWorkerVals
			}
			targetWorkers = narrowed
		}
		for _, ag := range inlineAgentVals {
			if got, resErr := s.resolveTab(resolve.KindAgent, ag, resolve.Need{WorkerID: true}); resErr == nil {
				agentIDs = appendUniqueStrings(agentIDs, []string{got.ID})
				if got.WorkerID != "" && !s.hasActiveWorkerFilter() && len(inlineWorkerVals) == 0 && len(inlineAgentVals) == 1 {
					targetWorkers = []string{got.WorkerID}
				}
			} else {
				agentIDs = appendUniqueStrings(agentIDs, []string{ag})
			}
		}
	}

	// If workspace-scoped and searching CODE or REVIEW without explicit roots, discover workspace roots per Worker in parallel.
	if workspaceID != "" && len(explicitRoots) == 0 && (slices.Contains(domains, leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE) || slices.Contains(domains, leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW)) {
		var rootMu sync.Mutex
		addRoot := func(wid, wd string) {
			wid = strings.TrimSpace(wid)
			wd = strings.TrimSpace(wd)
			if wid == "" || wd == "" {
				return
			}
			rootMu.Lock()
			if !slices.Contains(workerCodeRoots[wid], wd) {
				workerCodeRoots[wid] = append(workerCodeRoots[wid], wd)
			}
			rootMu.Unlock()
		}
		if ambientWorkspace && s.selfTabID() != "" {
			addRoot(os.Getenv(controlenv.WorkerIDVariable), os.Getenv(controlenv.WorkingDirVariable))
		}
		if tabs, tErr := listTabsInWorkspaces(s.ctx, s.c, []string{workspaceID}); tErr == nil {
			agentTabsByWorker := map[string]map[string]struct{}{}
			termTabsByWorker := map[string][]string{}
			for _, t := range tabs {
				if t.GetWorkspaceId() != "" && t.GetWorkspaceId() != workspaceID {
					continue
				}
				wid := t.GetWorkerId()
				if wid == "" || !slices.Contains(targetWorkers, wid) {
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
			var discWG sync.WaitGroup
			for wid, tabSet := range agentTabsByWorker {
				discWG.Add(1)
				go func(w string, set map[string]struct{}) {
					defer discWG.Done()
					var resp leapmuxv1.ListAgentsResponse
					if err := callInnerRPC(s.ctx, s.c, w, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{}, &resp); err == nil {
						for _, ag := range resp.GetAgents() {
							if _, ok := set[ag.GetId()]; ok {
								addRoot(w, ag.GetWorkingDir())
							}
						}
					}
				}(wid, tabSet)
			}
			for wid, tabIDs := range termTabsByWorker {
				discWG.Add(1)
				go func(w string, ids []string) {
					defer discWG.Done()
					var resp leapmuxv1.ListTerminalsResponse
					if err := callInnerRPC(s.ctx, s.c, w, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{TabIds: ids}, &resp); err == nil {
						for _, term := range resp.GetTerminals() {
							addRoot(w, term.GetWorkingDir())
						}
					}
				}(wid, tabIDs)
			}
			discWG.Wait()
		}
	}

	caseMode := leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART
	if boolFlag(inv, "case-sensitive") {
		caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE
	} else if caseVals := filterValues(parsed.Filters, "case"); len(caseVals) > 0 {
		switch strings.ToLower(strings.TrimSpace(caseVals[len(caseVals)-1])) {
		case "sensitive", "exact", "true", "yes":
			caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE
		case "insensitive", "ignore", "false", "no":
			caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_INSENSITIVE
		case "smart":
			caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART
		}
	}
	wholeWord := boolFlag(inv, "whole-word") || parseInlineBoolFilter(parsed.Filters, "word") || parseInlineBoolFilter(parsed.Filters, "exact")
	baseCommon := &leapmuxv1.SearchCommonQuery{
		RawQuery:          rawQuery,
		Literal:           boolFlag(inv, "literal"),
		Regex:             boolFlag(inv, "regex"),
		CaseMode:          caseMode,
		WholeWord:         wholeWord,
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
	var (
		onHit        func(*leapmuxv1.SearchHit) error
		streamMu     sync.Mutex
		emittedCount int
		emittedBytes int
		streamCapped bool
	)
	if streamNDJSON {
		onHit = func(h *leapmuxv1.SearchHit) error {
			hitJSON := toSearchHitJSON(h)
			var lineBytes int
			if maxBytes > 0 {
				b, err := json.Marshal(hitJSON)
				if err != nil {
					return err
				}
				// Printer.Event in NDJSON mode writes compact JSON + '\n'.
				lineBytes = len(b) + 1
			}
			streamMu.Lock()
			defer streamMu.Unlock()
			if streamCapped {
				return errStreamCapReached
			}
			if limit > 0 && emittedCount >= limit {
				streamCapped = true
				return errStreamCapReached
			}
			if maxBytes > 0 && emittedBytes+lineBytes > maxBytes {
				streamCapped = true
				return errStreamCapReached
			}
			if err := inv.Printer.Event(hitJSON); err != nil {
				return err
			}
			emittedCount++
			emittedBytes += lineBytes
			if limit > 0 && emittedCount >= limit {
				streamCapped = true
			}
			return nil
		}
	}

	partsFlag, _ := inv.Command.Flags().GetStringArray("in")
	parts := appendUniqueStrings(partsFlag, filterValues(parsed.Filters, "in", "part"))
	globsFlag, _ := inv.Command.Flags().GetStringArray("glob")
	pathFilters := filterValues(parsed.Filters, "path")
	extGlobs := extFiltersToGlobs(filterValues(parsed.Filters, "ext"))
	negExtGlobs := extFiltersToGlobs(negatedFilterValues(parsed.Filters, "ext"))
	globs := appendUniqueStrings(globsFlag, appendUniqueStrings(pathFilters, extGlobs))
	excludeGlobsFlag, _ := inv.Command.Flags().GetStringArray("exclude-glob")
	excludeGlobs := appendUniqueStrings(excludeGlobsFlag, appendUniqueStrings(negatedFilterValues(parsed.Filters, "path"), negExtGlobs))
	langsFlag, _ := inv.Command.Flags().GetStringArray("lang")
	langs := appendUniqueStrings(langsFlag, filterValues(parsed.Filters, "lang"))
	kindsFlag, _ := inv.Command.Flags().GetStringArray("kind")
	kinds := appendUniqueStrings(kindsFlag, filterValues(parsed.Filters, "kind"))
	levelsFlag, _ := inv.Command.Flags().GetStringArray("level")
	levels := appendUniqueStrings(levelsFlag, filterValues(parsed.Filters, "level"))
	for _, rv := range repoFilterVals {
		levels = appendUniqueStrings(levels, []string{"repo:" + rv})
	}
	branchFilter := ""
	if bVals := filterValues(parsed.Filters, "branch"); len(bVals) > 0 {
		branchFilter = bVals[len(bVals)-1]
	}
	reviewPathGlob := ""
	if len(globs) > 0 {
		reviewPathGlob = globs[0]
	}
	artifactSourcePath := ""
	if len(pathFilters) > 0 {
		artifactSourcePath = pathFilters[0]
	}
	codeIncludeHidden := boolFlag(inv, "hidden") || includeHidden
	codeNoIgnore := boolFlag(inv, "no-ignore") || hasIsFilter(parsed.Filters, "noignore") || hasIsFilter(parsed.Filters, "unignored")

	rawCursor := strings.TrimSpace(stringFlag(inv, "cursor"))
	domainCursorsIn, exhaustedDomainsIn, isMultiCursor, cursorErr := rank.DecodeMultiDomainCursor(rawCursor)
	if cursorErr != nil {
		return nil, cli.Usagef("%s", cursorErr.Error())
	}

	// Resolve preferred memory Worker once if searching MEMORY across multiple Workers.
	memoryWorkers := targetWorkers
	if slices.Contains(domains, leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY) && len(memoryWorkers) > 1 {
		if machine, mErr := s.findMemoryMachine(quartz.NewReal()); mErr == nil && machine != nil {
			wid := ""
			if machine.channel != nil {
				wid = machine.channel.workerID
			}
			machine.close()
			if wid != "" {
				memoryWorkers = []string{wid}
			} else {
				memoryWorkers = memoryWorkers[:1]
			}
		} else {
			memoryWorkers = memoryWorkers[:1]
		}
	}

	type domainExecResult struct {
		dom        leapmuxv1.SearchDomain
		domWorkers []string
		exhausted  bool
		res        searchFanoutResult
	}
	domExecs := make([]domainExecResult, len(domains))

	runOneDomain := func(idx int, dom leapmuxv1.SearchDomain) {
		if exhaustedDomainsIn[dom] {
			domExecs[idx] = domainExecResult{dom: dom, exhausted: true}
			return
		}
		if streamNDJSON {
			streamMu.Lock()
			capped := streamCapped
			streamMu.Unlock()
			if capped {
				domExecs[idx] = domainExecResult{dom: dom, res: searchFanoutResult{domain: dom, complete: true, hasMore: true}}
				return
			}
		}
		domWorkers := targetWorkers
		if dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY {
			domWorkers = memoryWorkers
		}
		if dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE && workspaceID != "" && len(explicitRoots) == 0 {
			var filtered []string
			for _, w := range domWorkers {
				if len(workerCodeRoots[w]) > 0 {
					filtered = append(filtered, w)
				}
			}
			domWorkers = filtered
		}
		domCursor := ""
		if isMultiCursor {
			domCursor = domainCursorsIn[dom]
		} else if len(domains) == 1 {
			domCursor = rawCursor
		}

		res := executeDomainFanout(s.ctx, s.c, searchFanoutSpec{
			domain:      dom,
			procedure:   procedureForDomain(dom),
			workerIDs:   domWorkers,
			sortMode:    sortMode,
			limit:       limit,
			cursor:      domCursor,
			activeWS:    baseCommon.GetActiveWorkspaceId(),
			baseCommon:  baseCommon,
			onStreamHit: onHit,
			buildRequest: func(wid string, common *leapmuxv1.SearchCommonQuery) proto.Message {
				switch dom {
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT:
					return &leapmuxv1.SearchTranscriptsRequest{
						Common:          common,
						AgentIds:        agentIDs,
						WorkspaceId:     workspaceID,
						Providers:       providers,
						Parts:           parts,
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
						Glob:                globs,
						ExcludeGlob:         excludeGlobs,
						Languages:           langs,
						IncludeHidden:       codeIncludeHidden,
						NoIgnore:            codeNoIgnore,
						IncludeAllWorktrees: boolFlag(inv, "all-worktrees"),
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT:
					return &leapmuxv1.SearchArtifactsRequest{
						Common:          common,
						Kinds:           parseArtifactKindsFlag(kinds),
						AgentIds:        agentIDs,
						SourcePath:      artifactSourcePath,
						AllVersions:     allVersions,
						IncludeHidden:   includeHidden,
						IncludeArchived: includeArchived,
					}
				case leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY:
					return &leapmuxv1.SearchMemoryRequest{
						Common:              common,
						Levels:              levels,
						IncludeDeleted:      includeDeleted,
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
						Branch:      branchFilter,
						PathGlob:    reviewPathGlob,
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
		domExecs[idx] = domainExecResult{
			dom:        dom,
			domWorkers: domWorkers,
			res:        res,
		}
	}

	if len(domains) == 1 || streamNDJSON {
		for i, dom := range domains {
			runOneDomain(i, dom)
		}
	} else {
		var domWG sync.WaitGroup
		for i, dom := range domains {
			domWG.Add(1)
			go func(idx int, d leapmuxv1.SearchDomain) {
				defer domWG.Done()
				runOneDomain(idx, d)
			}(i, dom)
		}
		domWG.Wait()
	}

	var (
		allProtoHits []*leapmuxv1.SearchHit
		domainStats  = make(map[leapmuxv1.SearchDomain]*leapmuxv1.SearchCorpusStats, len(domains))
		warnings     []string
		anyMore      bool
		anyApprox    bool
		anyWarming   bool
		complete     = len(offlineWorkers) == 0
		queriedSet   = map[string]struct{}{}
		failedSet    = map[string]struct{}{}
	)
	for _, wid := range offlineWorkers {
		warnings = append(warnings, fmt.Sprintf("worker %s: offline", wid))
	}
	for _, de := range domExecs {
		if de.exhausted {
			continue
		}
		for _, w := range de.domWorkers {
			queriedSet[w] = struct{}{}
		}
		res := de.res
		allProtoHits = append(allProtoHits, res.hits...)
		if res.corpusStats != nil {
			domainStats[de.dom] = res.corpusStats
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
		warnings = append(warnings, res.warnings...)
		for _, f := range res.failures {
			failedSet[f.workerID] = struct{}{}
		}
	}

	rank.SortHitsByDomain(allProtoHits, sortMode, domainStats, time.Now().UnixMilli(), baseCommon.GetActiveWorkspaceId())
	if len(allProtoHits) > limit {
		allProtoHits = allProtoHits[:limit]
		anyMore = true
	}

	// Build exact consumed-offset cursor after final cross-domain merge & truncation.
	consumedPerDomain := make(map[leapmuxv1.SearchDomain]map[string]int, len(domains))
	for _, h := range allProtoHits {
		d := h.GetDomain()
		if consumedPerDomain[d] == nil {
			consumedPerDomain[d] = make(map[string]int)
		}
		consumedPerDomain[d][h.GetWorkerId()]++
	}
	nextCursor := ""
	if len(domains) == 1 {
		if !domExecs[0].exhausted {
			if cur, more := domExecs[0].res.buildCompositeNextCursor(consumedPerDomain[domains[0]]); more {
				nextCursor = cur
				anyMore = true
			}
		}
	} else {
		nextDomainCursors := make(map[leapmuxv1.SearchDomain]string, len(domains))
		var nextExhaustedDomains []leapmuxv1.SearchDomain
		hasAnyDomainMore := false
		for i := range domExecs {
			de := &domExecs[i]
			if de.exhausted {
				nextExhaustedDomains = append(nextExhaustedDomains, de.dom)
				continue
			}
			if cur, more := de.res.buildCompositeNextCursor(consumedPerDomain[de.dom]); more {
				nextDomainCursors[de.dom] = cur
				hasAnyDomainMore = true
			} else {
				nextExhaustedDomains = append(nextExhaustedDomains, de.dom)
			}
		}
		if hasAnyDomainMore {
			anyMore = true
			nextCursor = rank.EncodeMultiDomainCursor(nextDomainCursors, nextExhaustedDomains)
		}
	}

	jsonHits := make([]searchHitJSON, 0, len(allProtoHits))
	for _, h := range allProtoHits {
		jsonHits = append(jsonHits, toSearchHitJSON(h))
	}

	failedWorkers := make([]string, 0, len(failedSet))
	for wid := range failedSet {
		failedWorkers = append(failedWorkers, wid)
	}
	slices.Sort(failedWorkers)
	succeededCount := 0
	for wid := range queriedSet {
		if _, failed := failedSet[wid]; !failed {
			succeededCount++
		}
	}
	coverageComplete := complete && len(failedWorkers) == 0 && len(offlineWorkers) == 0

	var colorMode cli.ColorMode
	if inv.Printer != nil {
		colorMode = inv.Printer.Color
	}

	out := unifiedSearchResult{
		Query: rawQuery,
		Hits:  jsonHits,
		Coverage: searchCoverageJSON{
			Complete:         coverageComplete,
			WorkersQueried:   len(queriedSet),
			WorkersSucceeded: succeededCount,
			WorkersFailed:    len(failedWorkers),
			OfflineWorkers:   offlineWorkers,
			FailedWorkers:    failedWorkers,
			Warnings:         warnings,
		},
		Complete:     coverageComplete,
		More:         anyMore,
		Approximate:  anyApprox,
		IndexWarming: anyWarming,
		NextCursor:   nextCursor,
		colorMode:    colorMode,
	}

	if maxBytes > 0 && !streamNDJSON {
		out = applyMaxBytesCap(out, maxBytes)
	}

	if boolFlag(inv, "require-complete") && (!out.Complete || out.Coverage.WorkersFailed > 0 || len(out.Coverage.OfflineWorkers) > 0) {
		return nil, cli.Newf(cli.CodeUnavailable, "search coverage incomplete (%d/%d Workers succeeded, %d offline)", out.Coverage.WorkersSucceeded, out.Coverage.WorkersQueried, len(out.Coverage.OfflineWorkers))
	}
	if boolFlag(inv, "exit-code") {
		if (streamNDJSON && emittedCount == 0) || (!streamNDJSON && len(out.Hits) == 0) {
			return nil, &cli.Error{Code: cli.CodeInternal, Message: "no matches"}
		}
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

func parseSearchSortStrict(raw string) (leapmuxv1.SearchSort, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "best":
		return leapmuxv1.SearchSort_SEARCH_SORT_BEST, nil
	case "newest":
		return leapmuxv1.SearchSort_SEARCH_SORT_NEWEST, nil
	case "oldest":
		return leapmuxv1.SearchSort_SEARCH_SORT_OLDEST, nil
	case "source":
		return leapmuxv1.SearchSort_SEARCH_SORT_SOURCE, nil
	default:
		return leapmuxv1.SearchSort_SEARCH_SORT_UNSPECIFIED, cli.Usagef("unknown sort %q (want best, newest, oldest, source)", raw)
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
		trimmed := strings.ToLower(strings.TrimSpace(k))
		if trimmed == "md" {
			trimmed = "markdown"
		}
		if kind, err := parseArtifactKindToken(trimmed); err == nil && !slices.Contains(out, kind) {
			out = append(out, kind)
		}
	}
	return out
}

func filterValuesByNegation(filters []query.Filter, negated bool, keys ...string) []string {
	var out []string
	for _, f := range filters {
		if f.Negated != negated {
			continue
		}
		for _, k := range keys {
			if strings.EqualFold(f.Key, k) {
				out = append(out, f.Value)
				break
			}
		}
	}
	return out
}

func filterValues(filters []query.Filter, keys ...string) []string {
	return filterValuesByNegation(filters, false, keys...)
}

func negatedFilterValues(filters []query.Filter, keys ...string) []string {
	return filterValuesByNegation(filters, true, keys...)
}

func parseInlineBoolFilter(filters []query.Filter, key string) bool {
	vals := filterValues(filters, key)
	if len(vals) == 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(vals[len(vals)-1])) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

func extFiltersToGlobs(exts []string) []string {
	if len(exts) == 0 {
		return nil
	}
	out := make([]string, 0, len(exts))
	for _, ext := range exts {
		clean := strings.TrimPrefix(strings.TrimSpace(ext), ".")
		if clean != "" {
			out = append(out, "**/*."+clean)
		}
	}
	return out
}

func appendUniqueStrings(base, extra []string) []string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range base {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if !slices.Contains(out, s) {
			out = append(out, s)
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

func appendSearchStatusRows(rows []searchStatusRow, wid string, domains []*leapmuxv1.SearchIndexDomainStatus) []searchStatusRow {
	for _, d := range domains {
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
	return rows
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
	type statusOut struct {
		wid     string
		domains []*leapmuxv1.SearchIndexDomainStatus
		err     error
	}
	outs := make([]statusOut, len(workers))
	var wg sync.WaitGroup
	for i, wid := range workers {
		wg.Add(1)
		go func(idx int, w string) {
			defer wg.Done()
			var resp leapmuxv1.GetSearchIndexStatusResponse
			callErr := callInnerRPC(s.ctx, s.c, w, leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure, &leapmuxv1.GetSearchIndexStatusRequest{}, &resp)
			outs[idx] = statusOut{wid: w, domains: resp.GetDomains(), err: callErr}
		}(i, wid)
	}
	wg.Wait()
	var rows []searchStatusRow
	for _, o := range outs {
		if o.err != nil {
			if len(workers) == 1 {
				return nil, o.err
			}
			continue
		}
		rows = appendSearchStatusRows(rows, o.wid, o.domains)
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

	type manageOut struct {
		wid     string
		domains []*leapmuxv1.SearchIndexDomainStatus
		err     error
	}
	outs := make([]manageOut, len(workers))
	var wg sync.WaitGroup
	for i, wid := range workers {
		wg.Add(1)
		go func(idx int, w string) {
			defer wg.Done()
			var resp leapmuxv1.ManageSearchIndexResponse
			callErr := callInnerRPC(s.ctx, s.c, w, leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, req, &resp)
			outs[idx] = manageOut{wid: w, domains: resp.GetDomains(), err: callErr}
		}(i, wid)
	}
	wg.Wait()
	var rows []searchStatusRow
	for _, o := range outs {
		if o.err != nil {
			return nil, o.err
		}
		rows = appendSearchStatusRows(rows, o.wid, o.domains)
	}
	return map[string]any{"domains": rows}, nil
}

func resolveSearchTargetWorkers(s *session) ([]string, error) {
	online, _, err := resolveSearchWorkersWithOffline(s)
	return online, err
}

func resolveSearchWorkersWithOffline(s *session) ([]string, []string, error) {
	if s.hasActiveWorkerFilter() {
		wid, err := s.workerScope()
		if err != nil {
			return nil, nil, err
		}
		return []string{wid}, nil, nil
	}
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		if _, isIPC := s.c.(*control.WorkerIPCClient); isIPC {
			if wid, wErr := s.workerScope(); wErr == nil && wid != "" {
				return []string{wid}, nil, nil
			}
		}
		return nil, nil, err
	}
	var online, offline []string
	for _, w := range workers {
		if w.GetOnline() {
			online = append(online, w.GetId())
		} else if w.GetId() != "" {
			offline = append(offline, w.GetId())
		}
	}
	slices.Sort(offline)
	return online, offline, nil
}

func probeClosedAgentWorker(ctx context.Context, peer control.Peer, agentID string) string {
	workers, err := listAllWorkers(ctx, peer)
	if err != nil {
		return ""
	}
	for _, w := range workers {
		if !w.GetOnline() {
			continue
		}
		var probe leapmuxv1.ListAgentMessagesResponse
		if callInnerRPC(ctx, peer, w.GetId(), leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
			AgentId:       agentID,
			Limit:         1,
			IncludeClosed: true,
		}, &probe) == nil && (len(probe.GetMessages()) > 0 || probe.LatestSeq != nil) {
			return w.GetId()
		}
	}
	return ""
}

func probeClosedAgentWorkerWithSeq(ctx context.Context, peer control.Peer, agentID string, seq int64, ctxCount int) string {
	workers, err := listAllWorkers(ctx, peer)
	if err != nil {
		return ""
	}
	for _, w := range workers {
		if !w.GetOnline() {
			continue
		}
		var probe leapmuxv1.GetAgentMessagesResponse
		if callInnerRPC(ctx, peer, w.GetId(), leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
			AgentId:       agentID,
			Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: seq, PrecedingRows: int32(ctxCount)}},
			IncludeClosed: true,
		}, &probe) == nil && len(probe.GetMessages()) > 0 {
			return w.GetId()
		}
	}
	return ""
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
