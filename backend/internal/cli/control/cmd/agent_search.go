package cmd

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/timefmt"
)

func newAgentSearchCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "search <query>",
		Short: "Search agent transcripts locally on Workers over E2EE",
		Long: `Search agent conversation transcripts across one or more Workers.

Plaintext transcripts stay on each Worker and are searched locally over E2EE;
a Hub that only observes cannot read them. Omit --worker and --agent to fan out
across every online Worker in parallel.`,
		Examples: []cli.Example{
			{Command: `leapmux agent search "race condition"`},
			{Command: `leapmux agent search "v[0-9]+\.[0-9]+" --regex --provider claude --since 24h`},
			{Command: `leapmux agent search "timeout" --agent 87a19d5f --limit 20`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("agent", "", `search only this agent (id, prefix, title, or "self")`)
			fs.String("provider", "", "search only agents using this provider (such as claude, codex)")
			fs.String("since", "", "include only messages at or after this RFC 3339 time or lookback duration (such as 24h, 30m)")
			fs.StringArray("in", nil, "limit matches to these transcript parts (prompt, reply, thinking, plan, tool_call, tool_output, error, notification)")
			fs.Bool("include-archived", false, "include messages from archived workspaces")
			fs.Bool("include-closed", false, "include retained messages from closed agents")
			addTargetWorkspaceFlagWithUsage(fs, "search only agents belonging to this workspace")
			addWorkerFilterFlag(fs)
			for _, name := range []string{"agent", "provider", "since", "in", "include-archived", "include-closed", "workspace", "worker"} {
				cli.SetFlagGroup(fs, name, "Filter")
			}
			fs.Bool("regex", false, "treat <query> as an RE2 regular expression")
			fs.Bool("case-sensitive", false, "match case-sensitively (default is case-insensitive)")
			fs.String("sort", "newest", "result ordering")
			cli.SetEnum(fs, "sort", "best", "newest", "oldest", "source")
			fs.String("cursor", "", "pagination cursor from a previous search response")
			fs.IntP("limit", "n", 50, "maximum number of hits to return (max 200)")
			for _, name := range []string{"regex", "case-sensitive", "sort", "cursor", "limit"} {
				cli.SetFlagGroup(fs, name, "Match")
			}
			fs.Bool("require-complete", false, "fail with non-zero exit if any Worker fails or is offline")
			cli.SetFlagGroup(fs, "require-complete", "Output")
		},
		FlagComplete: map[string]cobra.CompletionFunc{
			"provider": completeProviderFlag,
		},
		Run: runAgentSearch,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

type agentSearchHit struct {
	AgentID   string `json:"agent_id" table:"AGENT,short"`
	Title     string `json:"title,omitempty" table:"TITLE"`
	Provider  string `json:"provider,omitempty" table:"PROVIDER"`
	WorkerID  string `json:"worker_id,omitempty"`
	Seq       int64  `json:"seq" table:"SEQ"`
	Source    string `json:"source" table:"SOURCE"`
	CreatedAt string `json:"created_at,omitempty" table:"TIME,dim"`
	Snippet   string `json:"snippet" table:"SNIPPET"`
}

type agentSearchResult struct {
	Query      string              `json:"query"`
	Hits       []agentSearchHit    `json:"hits"`
	Truncated  bool                `json:"truncated,omitempty"`
	NextCursor string              `json:"next_cursor,omitempty"`
	Warnings   []string            `json:"warnings,omitempty"`
	Coverage   *searchCoverageJSON `json:"coverage,omitempty"`
}

func (r agentSearchResult) QuietLines() []string {
	out := make([]string, 0, len(r.Hits))
	for _, h := range r.Hits {
		out = append(out, fmt.Sprintf("%s:%d", h.AgentID, h.Seq))
	}
	return out
}

func parseSinceFlag(raw string, now time.Time) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return timefmt.Format(t.UTC()), nil
	}
	if !strings.HasPrefix(v, "+") {
		durRaw := strings.TrimPrefix(v, "-")
		if !strings.HasPrefix(durRaw, "+") {
			if d, err := time.ParseDuration(durRaw); err == nil && d > 0 {
				return timefmt.Format(now.Add(-d).UTC()), nil
			}
		}
	}
	return "", cli.Usagef("--since %q must be an RFC 3339 timestamp or positive duration (such as 24h or 30m)", raw)
}

func runAgentSearch(inv *cli.Invocation) (any, error) {
	queryText := strings.TrimSpace(inv.Arg("query"))
	if queryText == "" {
		return nil, cli.Usagef("query is empty")
	}
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		return nil, cli.Usagef("--limit must be between 1 and 200")
	}
	since, err := parseSinceFlag(stringFlag(inv, "since"), time.Now())
	if err != nil {
		return nil, err
	}
	provider, err := parseProviderFlag(stringFlag(inv, "provider"))
	if err != nil {
		return nil, err
	}
	regexMode := boolFlag(inv, "regex")
	caseSensitive := boolFlag(inv, "case-sensitive")
	partsFlag, _ := inv.Command.Flags().GetStringArray("in")
	includeArchived := boolFlag(inv, "include-archived")
	includeClosed := boolFlag(inv, "include-closed")
	sortMode, err := parseSearchSortStrict(stringFlag(inv, "sort"))
	if err != nil {
		return nil, err
	}
	cursor := stringFlag(inv, "cursor")

	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	timed := s.timed()
	defer timed.Close()

	// Build map of workerID -> optional agentIDs filter.
	targets := map[string][]string{}
	var offlineWorkers []string
	switch {
	case inv.Changed("agent"):
		agentArg := stringFlag(inv, "agent")
		got, err := timed.resolveTab(resolve.KindAgent, agentArg, resolve.Need{WorkerID: true})
		if err != nil {
			if !includeClosed || !errors.Is(err, resolve.ErrTabNotLocatable) {
				return nil, err
			}
			resolvedID := strings.TrimSpace(agentArg)
			resolvedWorker := ""
			if s.hasActiveWorkerFilter() {
				wid, wErr := timed.resolveFilterWorker()
				if wErr != nil {
					return nil, wErr
				}
				resolvedWorker = wid
			} else {
				resolvedWorker = probeClosedAgentWorker(timed.ctx, s.c, resolvedID)
			}
			if resolvedWorker == "" {
				return nil, err
			}
			got = tabTarget{ID: resolvedID, WorkerID: resolvedWorker}
		}
		if s.hasActiveWorkerFilter() {
			wid, err := timed.resolveFilterWorker()
			if err != nil {
				return nil, err
			}
			if got.WorkerID != wid {
				return agentSearchResult{Query: queryText, Hits: []agentSearchHit{}}, nil
			}
		}
		targets[got.WorkerID] = []string{got.ID}
	case inv.Changed("workspace"):
		tabs, err := timed.listWorkspaceTabs(leapmuxv1.TabType_TAB_TYPE_AGENT)
		if err != nil {
			return nil, err
		}
		filterWorker := ""
		if s.hasActiveWorkerFilter() {
			wid, err := timed.resolveFilterWorker()
			if err != nil {
				return nil, err
			}
			filterWorker = wid
		}
		for _, t := range tabs {
			wid := t.GetWorkerId()
			if wid == "" || (filterWorker != "" && wid != filterWorker) {
				continue
			}
			targets[wid] = append(targets[wid], t.GetTab().GetTabId())
		}
	default:
		online, offline, err := resolveSearchWorkersWithOffline(timed)
		if err != nil {
			return nil, err
		}
		for _, wid := range online {
			targets[wid] = nil
		}
		offlineWorkers = offline
	}

	var offlineWarnings []string
	for _, wid := range offlineWorkers {
		offlineWarnings = append(offlineWarnings, fmt.Sprintf("worker %s: offline", wid))
	}

	if len(targets) == 0 {
		var cov *searchCoverageJSON
		if len(offlineWorkers) > 0 {
			cov = &searchCoverageJSON{
				Complete:       false,
				OfflineWorkers: offlineWorkers,
				Warnings:       offlineWarnings,
			}
			if boolFlag(inv, "require-complete") {
				return nil, cli.Newf(cli.CodeUnavailable, "agent search coverage incomplete (0/0 online Workers, %d offline)", len(offlineWorkers))
			}
		}
		return agentSearchResult{
			Query:    queryText,
			Hits:     []agentSearchHit{},
			Warnings: offlineWarnings,
			Coverage: cov,
		}, nil
	}

	workerIDs := make([]string, 0, len(targets))
	for wid := range targets {
		workerIDs = append(workerIDs, wid)
	}
	sort.Strings(workerIDs)

	caseMode := leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_INSENSITIVE
	if caseSensitive {
		caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE
	}
	var provs []leapmuxv1.AgentProvider
	if provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		provs = []leapmuxv1.AgentProvider{provider}
	}

	fanRes := executeDomainFanout(s.ctx, s.c, searchFanoutSpec{
		domain:    leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
		procedure: leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure,
		workerIDs: workerIDs,
		sortMode:  sortMode,
		limit:     limit,
		cursor:    cursor,
		baseCommon: &leapmuxv1.SearchCommonQuery{
			RawQuery:     queryText,
			Literal:      !regexMode,
			Regex:        regexMode,
			CaseMode:     caseMode,
			Sort:         sortMode,
			ResultMode:   leapmuxv1.SearchResultMode_SEARCH_RESULT_MODE_RANKED,
			Limit:        uint32(limit),
			SinceRfc3339: since,
		},
		buildRequest: func(wid string, common *leapmuxv1.SearchCommonQuery) proto.Message {
			return &leapmuxv1.SearchTranscriptsRequest{
				Common:          common,
				AgentIds:        targets[wid],
				Providers:       provs,
				Parts:           partsFlag,
				IncludeArchived: includeArchived,
				IncludeClosed:   includeClosed,
			}
		},
	})

	if len(fanRes.failures) > 0 {
		if len(workerIDs) == 1 {
			return nil, fanRes.failures[0].err
		}
		if fanRes.succeeded == 0 {
			return nil, selectSearchFailure(fanRes.failures)
		}
		if inv.Printer != nil && inv.Printer.Format == cli.FormatText {
			labels := make([]string, 0, len(fanRes.failures))
			for _, f := range fanRes.failures {
				labels = append(labels, fmt.Sprintf("%s (%v)", cli.ShortID(f.workerID), f.err))
			}
			_ = inv.Printer.Notice("warning: skipped unreachable worker(s): %s", strings.Join(labels, "; "))
		}
	}

	hits := make([]agentSearchHit, 0, len(fanRes.hits))
	for _, h := range fanRes.hits {
		chat := h.GetChat()
		var snip strings.Builder
		for _, seg := range h.GetSnippet() {
			snip.WriteString(seg.GetText())
		}
		createdAt := ""
		if h.GetTimestampMs() > 0 {
			createdAt = timefmt.Format(time.UnixMilli(h.GetTimestampMs()).UTC())
		}
		src := agentSearchSourceFromPartField(chat.GetPartField())
		hits = append(hits, agentSearchHit{
			AgentID:   chat.GetAgentId(),
			Title:     h.GetTitle(),
			Provider:  agentlabels.CLIAlias(chat.GetProvider()),
			WorkerID:  h.GetWorkerId(),
			Seq:       chat.GetSeq(),
			Source:    src,
			CreatedAt: createdAt,
			Snippet:   snip.String(),
		})
	}

	allWarnings := append(append([]string(nil), offlineWarnings...), fanRes.warnings...)
	failedWorkers := make([]string, 0, len(fanRes.failures))
	for _, f := range fanRes.failures {
		failedWorkers = append(failedWorkers, f.workerID)
	}
	sort.Strings(failedWorkers)
	covComplete := fanRes.complete && len(fanRes.failures) == 0 && len(offlineWorkers) == 0
	cov := &searchCoverageJSON{
		Complete:         covComplete,
		WorkersQueried:   fanRes.queried,
		WorkersSucceeded: fanRes.succeeded,
		WorkersFailed:    len(fanRes.failures),
		OfflineWorkers:   offlineWorkers,
		FailedWorkers:    failedWorkers,
		Warnings:         allWarnings,
	}
	if boolFlag(inv, "require-complete") && !cov.Complete {
		return nil, cli.Newf(cli.CodeUnavailable, "agent search coverage incomplete (%d/%d Workers succeeded, %d offline)", cov.WorkersSucceeded, cov.WorkersQueried, len(cov.OfflineWorkers))
	}
	return agentSearchResult{
		Query:      queryText,
		Hits:       hits,
		Truncated:  fanRes.hasMore,
		NextCursor: fanRes.nextCursor,
		Warnings:   allWarnings,
		Coverage:   cov,
	}, nil
}

func agentSearchSourceFromPartField(partField string) string {
	switch strings.ToLower(strings.TrimSpace(partField)) {
	case "prompt":
		return "user"
	case "notification":
		return "system"
	default:
		return "agent"
	}
}

type workerSearchFailure struct {
	workerID string
	err      error
}

// selectSearchFailure picks the returned error deterministically when every
// worker in a multi-worker search failed. Failures are ordered by worker ID,
// and client/argument/permission refusals take precedence over offline/transient
// failures so goroutine scheduling never changes the reported error code.
func selectSearchFailure(failures []workerSearchFailure) error {
	ordered := append([]workerSearchFailure(nil), failures...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].workerID < ordered[j].workerID
	})
	for _, f := range ordered {
		code := cli.FromError(f.err).Code
		if code == cli.CodeUsage || code == cli.CodeInvalidArgument || code == cli.CodePermissionDenied {
			return f.err
		}
	}
	return cli.Wrap(cli.CodeWorkerOffline, ordered[0].err, fmt.Sprintf("agent search failed on all %d Workers", len(ordered)))
}

// sortAgentSearchHits orders search hits newest first using parsed RFC 3339
// instants, falling back to string order for unparseable timestamps, with
// deterministic tie-breakers so concurrent worker responses produce stable
// pagination under --limit.
func sortAgentSearchHits(hits []agentSearchHit) {
	type parsedHit struct {
		hit   agentSearchHit
		ts    time.Time
		valid bool
	}
	parsed := make([]parsedHit, len(hits))
	for i, h := range hits {
		ts, err := time.Parse(time.RFC3339Nano, h.CreatedAt)
		parsed[i] = parsedHit{hit: h, ts: ts, valid: err == nil}
	}
	sort.Slice(parsed, func(i, j int) bool {
		a, b := parsed[i], parsed[j]
		if a.valid != b.valid {
			return a.valid
		}
		if a.valid {
			if !a.ts.Equal(b.ts) {
				return a.ts.After(b.ts)
			}
		} else if a.hit.CreatedAt != b.hit.CreatedAt {
			return a.hit.CreatedAt > b.hit.CreatedAt
		}
		if a.hit.Seq != b.hit.Seq {
			return a.hit.Seq > b.hit.Seq
		}
		if a.hit.AgentID != b.hit.AgentID {
			return a.hit.AgentID < b.hit.AgentID
		}
		return a.hit.WorkerID < b.hit.WorkerID
	})
	for i, p := range parsed {
		hits[i] = p.hit
	}
}
