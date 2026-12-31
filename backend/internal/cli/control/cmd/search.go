package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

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

	literalMode := boolFlag(inv, "literal")
	regexMode := boolFlag(inv, "regex")
	if literalMode && regexMode {
		return nil, cli.Usagef("cannot combine --literal and --regex")
	}
	queryMode := leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_QUERY
	if literalMode {
		queryMode = leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL
	} else if regexMode {
		queryMode = leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX
	}

	var parsed query.ParsedQuery
	if queryMode == leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_QUERY {
		parsed = query.Parse(rawQuery)
		if parsed.Error != "" {
			return nil, cli.Usagef("%s", parsed.Error)
		}
	}

	now := time.Now()
	tr := TranslateSearchFilters(parsed.Filters, now)

	var sinceStr string
	if inv.Changed("since") {
		sinceStr, err = parseSinceFlag(stringFlag(inv, "since"), now)
		if err != nil {
			return nil, err
		}
	} else if tr.InvalidSince != "" {
		return nil, cli.Usagef("since %q must be an RFC 3339 timestamp, YYYY-MM-DD date, or positive duration (such as 7d, 24h, 30m)", tr.InvalidSince)
	} else {
		sinceStr = tr.SinceRFC3339
	}

	var beforeStr string
	if inv.Changed("before") {
		beforeStr, err = parseSinceFlag(stringFlag(inv, "before"), now)
		if err != nil {
			return nil, err
		}
	} else if tr.InvalidBefore != "" {
		return nil, cli.Usagef("before %q must be an RFC 3339 timestamp, YYYY-MM-DD date, or positive duration (such as 7d, 24h, 30m)", tr.InvalidBefore)
	} else {
		beforeStr = tr.BeforeRFC3339
	}

	var providers []leapmuxv1.AgentProvider
	if p, pErr := parseProviderFlag(stringFlag(inv, "provider")); pErr != nil {
		return nil, pErr
	} else if p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		providers = append(providers, p)
	}
	if len(tr.UnknownProviders) > 0 {
		if _, pErr := parseProviderFlag(tr.UnknownProviders[0]); pErr != nil {
			return nil, pErr
		}
	}
	for _, p := range tr.Providers {
		if !slices.Contains(providers, p) {
			providers = append(providers, p)
		}
	}

	var sortMode leapmuxv1.SearchSort
	if inv.Changed("sort") {
		sortMode, err = parseSearchSortStrict(stringFlag(inv, "sort"))
		if err != nil {
			return nil, err
		}
	} else if tr.InvalidSort != "" {
		return nil, cli.Usagef("unknown sort %q (want best, newest, oldest, source)", tr.InvalidSort)
	} else if tr.HasSort {
		sortMode = tr.Sort
	} else {
		sortMode, err = parseSearchSortStrict(stringFlag(inv, "sort"))
		if err != nil {
			return nil, err
		}
	}

	// Merge inline query filters with CLI flags.
	typesFlag, _ := inv.Command.Flags().GetStringArray("type")
	domains, err := resolveSearchDomains(typesFlag, tr)
	if err != nil {
		return nil, err
	}
	includeArchived := boolFlag(inv, "include-archived") || tr.IncludeArchived
	includeClosed := boolFlag(inv, "include-closed") || tr.IncludeClosed
	includeHidden := boolFlag(inv, "include-hidden") || tr.IncludeHidden
	includeDeleted := tr.IncludeDeleted
	allVersions := boolFlag(inv, "all-versions") || tr.AllVersions

	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	// Scope resolution: inside a tab defaults to current workspace unless --everywhere or explicit worker/root/agent.
	everywhere := boolFlag(inv, "everywhere")
	explicitRoots, _ := inv.Command.Flags().GetStringArray("root")
	explicitRoots = appendUniqueStrings(explicitRoots, tr.RepoRoots)
	workspaceID := ""
	ambientWorkspace := false
	var targetWorkers []string
	var offlineWorkers []string
	workerCodeRoots := map[string][]string{}
	var agentIDs []string

	inlineWorkerVals := tr.Workers
	inlineAgentVals := tr.Agents

	if inv.Changed("workspace") {
		ws, wsErr := s.resolveWorkspaceOrDefault(stringFlag(inv, "workspace"))
		if wsErr != nil {
			return nil, wsErr
		}
		workspaceID = ws.ID
	} else if tr.Workspace != "" {
		if ws, wsErr := s.resolveWorkspaceOrDefault(tr.Workspace); wsErr == nil && ws.ID != "" {
			workspaceID = ws.ID
		} else {
			workspaceID = tr.Workspace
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
	} else if tr.HasCaseMode {
		caseMode = tr.CaseMode
	}
	wholeWord := boolFlag(inv, "whole-word") || tr.WholeWord
	baseCommon := &leapmuxv1.SearchCommonQuery{
		RawQuery:          rawQuery,
		QueryMode:         queryMode,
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
	parts := appendUniqueStrings(partsFlag, tr.Parts)
	globsFlag, _ := inv.Command.Flags().GetStringArray("glob")
	globs := appendUniqueStrings(globsFlag, tr.IncludeGlobs)
	excludeGlobsFlag, _ := inv.Command.Flags().GetStringArray("exclude-glob")
	excludeGlobs := appendUniqueStrings(excludeGlobsFlag, tr.ExcludeGlobs)
	langsFlag, _ := inv.Command.Flags().GetStringArray("lang")
	langs := appendUniqueStrings(langsFlag, tr.Languages)
	kindsFlag, _ := inv.Command.Flags().GetStringArray("kind")
	artifactKinds := parseArtifactKindsFlag(kindsFlag)
	for _, k := range tr.ArtifactKinds {
		if !slices.Contains(artifactKinds, k) {
			artifactKinds = append(artifactKinds, k)
		}
	}
	levelsFlag, _ := inv.Command.Flags().GetStringArray("level")
	levels := appendUniqueStrings(levelsFlag, tr.Levels)
	branchFilter := tr.Branch
	reviewPathGlob := ""
	if len(globs) > 0 {
		reviewPathGlob = globs[0]
	}
	artifactSourcePath := ""
	if len(tr.Paths) > 0 {
		artifactSourcePath = tr.Paths[0]
	}
	codeIncludeHidden := boolFlag(inv, "hidden") || includeHidden
	codeNoIgnore := boolFlag(inv, "no-ignore") || tr.NoIgnore
	chatRoles := slices.Clone(tr.Roles)
	if tr.InvalidRole {
		chatRoles = []leapmuxv1.MessageSource{leapmuxv1.MessageSource_MESSAGE_SOURCE_UNSPECIFIED}
	}
	memoryAgentID := ""
	if len(agentIDs) > 0 {
		memoryAgentID = agentIDs[0]
	}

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
						Common:            common,
						AgentIds:          agentIDs,
						WorkspaceId:       workspaceID,
						Providers:         providers,
						Parts:             parts,
						Roles:             chatRoles,
						ExcludeRoles:      tr.ExcludeRoles,
						IncludeArchived:   includeArchived,
						IncludeClosed:     includeClosed,
						IncludeSuperseded: tr.IncludeSuperseded,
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
						Kinds:           artifactKinds,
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
						AgentId:             memoryAgentID,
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
						IncludeRuns: !tr.IsDefinition,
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
