package cmd

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
)

const (
	maxUsageFanOut        = 8
	defaultUsageRange     = "7d"
	defaultUsageScope     = "all"
	defaultUsageLimit     = 50
	usageWorkerRPCTimeout = 30 * time.Second
	usageWarningThreshold = 0.80
)

type usageTestPeerKey struct{}
type usageTestNowKey struct{}

func withUsageTestPeer(ctx context.Context, peer control.Peer) context.Context {
	return context.WithValue(ctx, usageTestPeerKey{}, peer)
}

func withUsageTestNow(ctx context.Context, now func() time.Time) context.Context {
	return context.WithValue(ctx, usageTestNowKey{}, now)
}

func usageNow(ctx context.Context) time.Time {
	if fn, ok := ctx.Value(usageTestNowKey{}).(func() time.Time); ok && fn != nil {
		return fn()
	}
	return time.Now()
}

func openUsageSession(inv *cli.Invocation) (*session, error) {
	if peer, ok := inv.Context.Value(usageTestPeerKey{}).(control.Peer); ok && peer != nil {
		ctx, cancel := rpcDeadline(inv.Context)
		return &session{
			inv:     inv,
			c:       peer,
			ctx:     ctx,
			cancel:  cancel,
			located: newLocatedTabCache(),
		}, nil
	}
	return openSession(inv)
}

func newUsageCommand() *cobra.Command {
	root := withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "usage",
		Short: "Inspect AI agent token usage, estimated costs, model prices, subscription quotas, and sessions",
		Long: `Inspect AI agent token usage, estimated costs, model prices, subscription quotas, and sessions across online Workers.

Running "leapmux usage" without a subcommand runs "leapmux usage overview".
Omit --worker to aggregate across all online Workers; unreachable or offline Workers degrade gracefully with a warning.`,
		Examples: []cli.Example{
			{Comment: "Show aggregated token usage and estimated cost across all online Workers for the last 7 days.", Command: "leapmux usage"},
			{Comment: "Show 30-day Claude usage as JSON.", Command: "leapmux usage --range 30d --provider claude --json"},
		},
		Flags:        addUsageOverviewFlags,
		FlagComplete: usageOverviewFlagCompletions(),
		Run:          runUsageOverview,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})

	root.AddCommand(
		newUsageOverviewCommand(),
		newUsageLimitsCommand(),
		newUsagePricesCommand(),
		newUsageSessionsCommand(),
	)
	return root
}

func newUsageOverviewCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "overview",
		Aliases: []string{"summary"},
		Short:   "Show aggregated token usage, estimated costs, and cache efficiency",
		Long: `Aggregate token buckets, estimated costs, cache hit rate, and turn counts across online Workers.

Omit --worker to query all online Workers concurrently. When multiple Workers share session history on a shared filesystem, overlapping events are deduplicated automatically.`,
		Examples: []cli.Example{
			{Command: "leapmux usage overview"},
			{Comment: "Filter usage to one Worker and a custom date range.", Command: "leapmux usage overview --worker name:build-box --range 2026-04-01..2026-04-15"},
			{Comment: "Show only LeapMux-launched agent activity for Claude as JSON.", Command: "leapmux usage overview --provider claude --scope leapmux --json"},
		},
		Flags:        addUsageOverviewFlags,
		FlagComplete: usageOverviewFlagCompletions(),
		Run:          runUsageOverview,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

func newUsageLimitsCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "limits",
		Aliases: []string{"quotas"},
		Short:   "Show deduplicated subscription quota windows, credit balances, and live burn",
		Long: `Show subscription quota windows, credit balances, active burning tabs, and scheduled usage-limit retries across online Workers.

Cross-Worker subscription quotas for the same provider account and bucket are deduplicated so percentages are never summed or double-counted.`,
		Examples: []cli.Example{
			{Command: "leapmux usage limits"},
			{Comment: "Trigger a live quota refresh across online Workers.", Command: "leapmux usage limits --refresh"},
			{Comment: "Inspect Claude subscription limits as JSON.", Command: "leapmux usage limits --provider claude --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFilterFlag(fs)
			fs.String("provider", "", "filter by agent provider (comma-separated, such as claude, codex)")
			fs.Bool("refresh", false, "trigger a live quota refresh across online Workers")
		},
		FlagComplete: map[string]cobra.CompletionFunc{
			"provider": completeProviderFlag,
		},
		Run: runUsageLimits,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

func newUsageSessionsCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "sessions",
		Short: "List AI agent sessions with token counts and estimated costs",
		Long: `List AI agent sessions across online Workers, sorted by most recent activity.

Shared sessions seen by multiple Workers are deduplicated by provider and session ID.`,
		Examples: []cli.Example{
			{Command: "leapmux usage sessions"},
			{Comment: "List the 20 most recent Claude sessions from the last 30 days.", Command: "leapmux usage sessions --provider claude --range 30d --limit 20"},
			{Comment: "Search the sessions of one working folder as JSON.", Command: "leapmux usage sessions --folder leapmux --search auth --json"},
		},
		Flags:        addUsageSessionsFlags,
		FlagComplete: usageOverviewFlagCompletions(),
		Run:          runUsageSessions,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

func addUsageOverviewFlags(fs *pflag.FlagSet) {
	addWorkerFilterFlag(fs)
	fs.String("scope", defaultUsageScope, "activity scope")
	cli.SetEnum(fs, "scope", "all", "leapmux")
	fs.String("provider", "", "filter by agent provider (comma-separated, such as claude, codex)")
	fs.String("range", defaultUsageRange, "time range: today, 7d, 30d, 90d, or YYYY-MM-DD..YYYY-MM-DD")
	fs.String("model", "", "filter by model ID (comma-separated)")
	fs.String("folder", "", "filter by the name of a repository or a working folder")

	for _, name := range []string{workerFlag, "scope"} {
		cli.SetFlagGroup(fs, name, "Scope")
	}
	for _, name := range []string{"provider", "range", "model", "folder"} {
		cli.SetFlagGroup(fs, name, "Filter")
	}
}

func addUsageSessionsFlags(fs *pflag.FlagSet) {
	addUsageOverviewFlags(fs)
	fs.String("search", "", "filter sessions by title, model, working folder, or session ID")
	fs.Int("limit", defaultUsageLimit, "maximum number of sessions to return")
	cli.SetFlagGroup(fs, "search", "Filter")
	cli.SetFlagGroup(fs, "limit", "Output")
}

func usageOverviewFlagCompletions() map[string]cobra.CompletionFunc {
	return map[string]cobra.CompletionFunc{
		"provider": completeProviderFlag,
		"range":    completeUsageRangeFlag,
	}
}

func completeUsageRangeFlag(_ *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
	presets := []string{"today", "7d", "30d", "90d"}
	var matches []string
	for _, p := range presets {
		if strings.HasPrefix(p, word) {
			matches = append(matches, p)
		}
	}
	return matches, cobra.ShellCompDirectiveNoFileComp
}

type usageRange struct {
	Label        string
	StartRFC3339 string
	EndRFC3339   string
}

func parseUsageRange(raw string, now time.Time) (usageRange, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = defaultUsageRange
	}
	loc := now.Location()
	if loc == nil {
		loc = time.UTC
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch strings.ToLower(trimmed) {
	case "today":
		return usageRange{
			Label:        "today",
			StartRFC3339: dayStart.UTC().Format(time.RFC3339),
			EndRFC3339:   now.UTC().Format(time.RFC3339),
		}, nil
	case "7d":
		return usageRange{
			Label:        "7d",
			StartRFC3339: dayStart.AddDate(0, 0, -6).UTC().Format(time.RFC3339),
			EndRFC3339:   now.UTC().Format(time.RFC3339),
		}, nil
	case "30d":
		return usageRange{
			Label:        "30d",
			StartRFC3339: dayStart.AddDate(0, 0, -29).UTC().Format(time.RFC3339),
			EndRFC3339:   now.UTC().Format(time.RFC3339),
		}, nil
	case "90d":
		return usageRange{
			Label:        "90d",
			StartRFC3339: dayStart.AddDate(0, 0, -89).UTC().Format(time.RFC3339),
			EndRFC3339:   now.UTC().Format(time.RFC3339),
		}, nil
	}

	startPart, endPart, ok := strings.Cut(trimmed, "..")
	if !ok {
		return usageRange{}, cli.Usagef("invalid --range %q", trimmed).
			WithHint("use today, 7d, 30d, 90d, or YYYY-MM-DD..YYYY-MM-DD")
	}
	startDate, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(startPart), loc)
	if err != nil {
		return usageRange{}, cli.Usagef("invalid --range start date %q", strings.TrimSpace(startPart)).
			WithHint("use YYYY-MM-DD..YYYY-MM-DD")
	}
	endDate, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(endPart), loc)
	if err != nil {
		return usageRange{}, cli.Usagef("invalid --range end date %q", strings.TrimSpace(endPart)).
			WithHint("use YYYY-MM-DD..YYYY-MM-DD")
	}
	if startDate.After(endDate) {
		return usageRange{}, cli.Usagef("invalid --range %q: start date is after end date", trimmed)
	}
	endOfDay := endDate.AddDate(0, 0, 1).Add(-time.Nanosecond)
	return usageRange{
		Label:        startDate.Format("2006-01-02") + ".." + endDate.Format("2006-01-02"),
		StartRFC3339: startDate.UTC().Format(time.RFC3339),
		EndRFC3339:   endOfDay.UTC().Format(time.RFC3339Nano),
	}, nil
}

func parseUsageScope(raw string) (leapmuxv1.UsageScopeFilter, string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_ALL_ACTIVITY, "all", nil
	case "leapmux":
		return leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY, "leapmux", nil
	default:
		return leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_UNSPECIFIED, "", cli.Usagef("invalid --scope %q", raw).
			WithHint("accepted values: all, leapmux")
	}
}

func parseUsageProviders(raw string) ([]leapmuxv1.AgentProvider, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]leapmuxv1.AgentProvider, 0, len(parts))
	seen := make(map[leapmuxv1.AgentProvider]bool, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			return nil, cli.Usagef("invalid --provider %q: empty provider entry", raw)
		}
		p, err := parseProviderFlag(token)
		if err != nil {
			return nil, err
		}
		if p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func parseUsageCSVFlag(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for part := range strings.SplitSeq(trimmed, ",") {
		v := strings.TrimSpace(part)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func buildUsageFilter(inv *cli.Invocation) (*leapmuxv1.UsageFilter, usageRange, string, error) {
	rng, err := parseUsageRange(stringFlag(inv, "range"), usageNow(inv.Context))
	if err != nil {
		return nil, usageRange{}, "", err
	}
	scopeEnum, scopeLabel, err := parseUsageScope(stringFlag(inv, "scope"))
	if err != nil {
		return nil, usageRange{}, "", err
	}
	providers, err := parseUsageProviders(stringFlag(inv, "provider"))
	if err != nil {
		return nil, usageRange{}, "", err
	}
	filter := &leapmuxv1.UsageFilter{
		StartRfc3339:   rng.StartRFC3339,
		EndRfc3339:     rng.EndRFC3339,
		Providers:      providers,
		ModelIds:       parseUsageCSVFlag(stringFlag(inv, "model")),
		WorkspaceHints: parseUsageCSVFlag(stringFlag(inv, "folder")),
		Scope:          scopeEnum,
	}
	return filter, rng, scopeLabel, nil
}

type usageWorkerWarning struct {
	WorkerID string `json:"worker_id" table:"WORKER,short"`
	Reason   string `json:"reason" table:"REASON"`
}

type usageTargetPlan struct {
	explicit    bool
	workerIDs   []string
	offlineWarn []usageWorkerWarning
}

func resolveUsageWorkers(s *session) (usageTargetPlan, error) {
	if s.hasActiveWorkerFilter() {
		wid, err := s.resolveFilterWorker()
		if err != nil {
			return usageTargetPlan{}, err
		}
		return usageTargetPlan{
			explicit:  true,
			workerIDs: []string{wid},
		}, nil
	}
	if s.sshWorkerID != "" {
		return usageTargetPlan{
			explicit:  true,
			workerIDs: []string{s.sshWorkerID},
		}, nil
	}
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		return usageTargetPlan{}, err
	}
	plan := usageTargetPlan{
		workerIDs: make([]string, 0, len(workers)),
	}
	for _, w := range workers {
		id := w.GetId()
		if id == "" {
			continue
		}
		if w.GetOnline() {
			plan.workerIDs = append(plan.workerIDs, id)
		} else {
			plan.offlineWarn = append(plan.offlineWarn, usageWorkerWarning{
				WorkerID: id,
				Reason:   "offline",
			})
		}
	}
	return plan, nil
}

type usageWorkerCallResult[T any] struct {
	workerID string
	value    T
	err      error
}

func fanOutUsageWorkers[T any](
	ctx context.Context,
	peer control.Peer,
	workerIDs []string,
	fn func(callCtx context.Context, workerID string, call workerCall) (T, error),
) []usageWorkerCallResult[T] {
	results := make([]usageWorkerCallResult[T], len(workerIDs))
	if len(workerIDs) == 0 {
		return results
	}
	var g errgroup.Group
	g.SetLimit(min(maxUsageFanOut, len(workerIDs)))
	for i, wid := range workerIDs {
		idx := i
		workerID := wid
		g.Go(func() error {
			callCtx, cancel := context.WithTimeout(ctx, usageWorkerRPCTimeout)
			defer cancel()
			var value T
			err := withWorkerChannel(callCtx, peer, workerID, func(w workerCall) error {
				var callErr error
				value, callErr = fn(callCtx, workerID, w)
				return callErr
			})
			results[idx] = usageWorkerCallResult[T]{
				workerID: workerID,
				value:    value,
				err:      err,
			}
			return nil
		})
	}
	_ = g.Wait()
	return results
}

func collectUsageWorkerResults[T any](
	plan usageTargetPlan,
	rawResults []usageWorkerCallResult[T],
) ([]T, []usageWorkerWarning, error) {
	warnings := append([]usageWorkerWarning(nil), plan.offlineWarn...)
	values := make([]T, 0, len(rawResults))
	var firstErr error
	for _, res := range rawResults {
		if res.err != nil {
			if plan.explicit {
				return nil, nil, res.err
			}
			if firstErr == nil {
				firstErr = res.err
			}
			warnings = append(warnings, usageWorkerWarning{
				WorkerID: res.workerID,
				Reason:   cli.FromError(res.err).Message,
			})
			continue
		}
		values = append(values, res.value)
	}
	if len(values) == 0 && firstErr != nil && len(plan.offlineWarn) == 0 {
		return nil, nil, firstErr
	}
	return values, warnings, nil
}

func emitUsageWarnings(inv *cli.Invocation, warnings []usageWorkerWarning, queried int) {
	if inv == nil || inv.Printer == nil || inv.Printer.Format != cli.FormatText {
		return
	}
	for _, w := range warnings {
		_ = inv.Printer.Notice("Worker %s skipped: %s", cli.ShortID(w.WorkerID), w.Reason)
	}
	if queried == 0 && len(warnings) == 0 {
		_ = inv.Printer.Notice("no online Workers available")
	}
}
