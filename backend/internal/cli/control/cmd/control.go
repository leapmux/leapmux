// Package cmd implements `leapmux control` and every command under it.
//
// NewCommand builds the tree. Each group lives in its own file and declares
// its commands with cli.NewLeaf, so the parsing, the help, the completion,
// `leapmux commands` and the reference page of the docs site all read one
// declaration.
package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/sshworker"
)

// leapmuxStateClassifier maps LeapMux agent, terminal, worker, skill, and
// health state tokens to their table cell tones.
func leapmuxStateClassifier(value string) cli.StateTone {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "idle", "ready", "active", "online", "connected", "ok", "pass", "running", "completed", "succeeded", "up_to_date", "allowed":
		return cli.StateToneGreen
	case "working", "starting", "connecting", "reconnecting", "pending", "paused", "warn", "warning", "queued", "dispatching", "outdated", "modified":
		return cli.StateToneYellow
	case "waiting_for_user":
		return cli.StateToneMagenta
	case "error", "exited", "startup_failed", "failed", "stopped", "interrupted", "offline", "fail", "closed", "canceled", "unmanaged", "exceeded":
		return cli.StateToneRed
	case "not_installed", "disconnected", "ended_with_unknown_outcome":
		return cli.StateToneDim
	default:
		return cli.StateToneNone
	}
}

// guideFooter is the last line of each group's help. It points an agent that
// reads the help at the guide, as Herdr's help does.
const guideFooter = `An agent that drives LeapMux reads "leapmux guide" first (or "leapmux guide --topics"); skip if a LeapMux skill is already in your context.`

// Attach registers all control commands and persistent flags directly onto
// root (used by `leapmux`). versionOverride optionally overrides the CLI
// version string reported by `leapmux version` (for binary tests).
func Attach(root *cobra.Command, versionOverride func() string) {
	cli.SetStateClassifier(root, leapmuxStateClassifier)
	controlCmds := []*cobra.Command{
		newTreeCommand(),
		newWorkspaceCommand(),
		newSectionCommand(),
		newTabCommand(),
		newAgentCommand(),
		newArtifactCommand(),
		newTerminalCommand(),
		newBrowserCommand(),
		newEventsCommand(),
		newNotifyCommand(),
		newNotificationCommand(),
		newUsageCommand(),
		newFileCommand(),
		newGitCommand(),
		newWorktreeCommand(),
		newTileCommand(),
		newWindowCommand(),
		newLayoutCommand(),
		newWhoamiCommand(),
		newDoctorCommand(doctorCheckTimeout),
		newAuthCommand(),
		newContextCommand(),
		newSettingsCommand(),
		newWorkerCommand(),
		newSshCommand(),
		newTunnelCommand(),
		newAdminCommand(),
		newRPCCommand(),
		newGuideCommand(),
		newSkillCommand(),
		newSetupCommand(),
		newVersionCommandWithOverride(versionOverride),
	}
	root.AddCommand(controlCmds...)
	attachControlPersistentFlags(root)
	for _, c := range controlCmds {
		configureTargetArguments(c)
	}
}

// attachControlPersistentFlags registers the control tree's root persistent
// flags (--hub, --ssh, --via-worker, and output flags) on root.
func attachControlPersistentFlags(root *cobra.Command) {
	flags := root.PersistentFlags()
	flags.String("hub", "", "Hub URL (default: the socket of the tab, else $LEAPMUX_HUB, else the saved Hub, else the only stored credential, else a running local Hub)")
	_ = root.RegisterFlagCompletionFunc("hub", completeHubFlag)
	flags.String("ssh", "", "use the Worker of this SSH host: a saved host, an alias of ~/.ssh/config, user@host[:port], or ssh://...; LeapMux starts one there when none runs")
	_ = root.RegisterFlagCompletionFunc("ssh", completeSshFlag)
	flags.String(viaWorkerFlag, "", "SSH gateway Worker (id, unique prefix, or name:<name>) used to manage or reach SSH hosts")
	_ = root.RegisterFlagCompletionFunc(viaWorkerFlag, completeViaWorkerFlag)
	cli.AddOutputFlags(root)
}

// NewCommand builds a standalone command tree containing all control commands.
// Unit tests in this package run commands against it directly.
func NewCommand() *cobra.Command {
	root := cli.Group("leapmux", "Control LeapMux from a script or from an agent")
	root.Long = `Control LeapMux from a script or from an agent.

A command acts on the object that its first argument gives. Use a full id, a
unique id prefix of at least 4 characters, or "id:<id>" for an id or id prefix.
"title:<title>" selects a tab or workspace. "name:<name>" selects a Worker.
"self" selects the tab, tile, workspace or Worker that runs the command.
A command that only reads defaults to "self". A command that changes or
removes an object needs an explicit target.

Without --hub, the CLI reaches the Hub through the socket of the LeapMux tab
that runs it. Outside a tab, it uses $LEAPMUX_HUB, then the default Hub of
the stored credentials.`
	Attach(root, nil)
	return root
}

// explicitHub returns the --hub value when the user typed it, and "" when
// the flag kept its default.
func explicitHub(cmd *cobra.Command) string {
	if flag := cmd.Flag("hub"); flag != nil && flag.Changed {
		return strings.TrimSpace(flag.Value.String())
	}
	return ""
}

// hubURLWithSource returns the hub address and its HubSource provenance for a
// command that talks to a hub directly, never through a tab's socket: an
// explicit --hub, else control.DefaultHubWithSource.
func hubURLWithSource(cmd *cobra.Command) (string, control.HubSource, error) {
	if hub := explicitHub(cmd); hub != "" {
		return hub, control.HubSourceFlag, nil
	}
	return control.DefaultHubWithSource()
}

// hubURLFor returns the hub of a command that always talks to a hub
// directly, never through a tab's socket: an explicit --hub, else the
// default hub (see control.DefaultHub).
func hubURLFor(cmd *cobra.Command) (string, error) {
	hub, _, err := hubURLWithSource(cmd)
	return hub, err
}

// errOutOf returns inv.Printer.Err when available, or nil so control helpers
// fall back to os.Stderr.
func errOutOf(inv *cli.Invocation) io.Writer {
	if inv != nil && inv.Printer != nil {
		return inv.Printer.Err
	}
	return nil
}

// attachErrOut wires inv.Printer.Err into c so interactive ceremonies (such as
// browser step-up) write to the invocation's error stream rather than a global.
func attachErrOut(c *control.HubClient, inv *cli.Invocation) *control.HubClient {
	if c != nil {
		if w := errOutOf(inv); w != nil {
			c.SetErrOut(w)
		}
	}
	return c
}

// configurePeer attaches invocation stderr and transport-owned error decoration
// to c.
func configurePeer(c control.Peer, inv *cli.Invocation) {
	switch peer := c.(type) {
	case *control.HubClient:
		attachErrOut(peer, inv)
		peer.SetErrorDecorator(decoratePeerError)
	case *control.WorkerIPCClient:
		peer.SetErrorDecorator(decoratePeerError)
	}
}

// noticeDiscoveredLocalHub writes a one-line stderr notice in text mode when a
// command connected to an auto-discovered local Hub IPC socket rather than an
// explicit --hub flag, LEAPMUX_HUB, a saved default, or a sole stored credential.
func noticeDiscoveredLocalHub(inv *cli.Invocation, c control.Peer) {
	if inv == nil || inv.Printer == nil || inv.Printer.Format != cli.FormatText {
		return
	}
	hub, ok := c.(*control.HubClient)
	if !ok || hub == nil || hub.Source != control.HubSourceDiscovered {
		return
	}
	_ = inv.Printer.Notice("using discovered local Hub %s (override with --hub or LEAPMUX_HUB)", hub.HubURL)
}

// noticeIgnoredHubEnv writes a one-line stderr notice in text mode when the
// CLI runs inside a LeapMux tab and connects via LEAPMUX_CONTROL_SOCK while
// LEAPMUX_HUB is also set in the environment.
func noticeIgnoredHubEnv(inv *cli.Invocation, c control.Peer) {
	if inv == nil || inv.Printer == nil || inv.Printer.Format != cli.FormatText {
		return
	}
	if _, ok := c.(*control.WorkerIPCClient); !ok {
		return
	}
	if strings.TrimSpace(os.Getenv("LEAPMUX_HUB")) == "" {
		return
	}
	_ = inv.Printer.Notice("connected via tab socket (ignoring LEAPMUX_HUB; pass --hub to override)")
}

// newClient builds the client of an invocation, with the precedence that
// control.NewClientFromEnv states. When connecting outside a tab by
// auto-discovering a local solo/dev Hub, it prints a one-line stderr notice
// in text mode so the operator knows which Hub answered.
func newClient(inv *cli.Invocation) (control.Peer, error) {
	explicit := explicitHub(inv.Command)
	c, err := control.NewClientFromEnv(explicit)
	if err != nil {
		return nil, err
	}
	configurePeer(c, inv)
	noticeDiscoveredLocalHub(inv, c)
	noticeIgnoredHubEnv(inv, c)
	return c, nil
}

type resolvedSshEntry struct {
	target     string
	hostTarget string
	workerID   string
}

// locatedTabCache stores located WorkspaceTab rows and per-session memoized
// lookup data safely across goroutines and derived sessions (such as
// session.timed).
type locatedTabCache struct {
	mu   sync.Mutex
	byID map[string]*leapmuxv1.WorkspaceTab

	workerScopeCached bool
	workerScopeKey    string
	workerScopeID     string
	workerScopeErr    error

	allTabsLoaded     bool
	allTabs           []*leapmuxv1.WorkspaceTab
	tabDetails        map[string]tabDetail
	tabDetailsQueried map[string]bool

	allWorkspacesLoaded bool
	allWorkspaces       []*leapmuxv1.Workspace

	allWorkersLoaded bool
	allWorkers       []*leapmuxv1.Worker

	sshResolved []resolvedSshEntry
}

func newLocatedTabCache() *locatedTabCache {
	return &locatedTabCache{
		byID:              map[string]*leapmuxv1.WorkspaceTab{},
		tabDetails:        map[string]tabDetail{},
		tabDetailsQueried: map[string]bool{},
	}
}

// session is one invocation's connection: the client, the context that
// limits its calls, and the cache of the tabs it located.
type session struct {
	inv    *cli.Invocation
	c      control.Peer
	ctx    context.Context
	cancel context.CancelFunc
	// located caches the hub's row of each tab that the session resolved,
	// so a prefix that already listed a tab does not locate it again.
	located *locatedTabCache
	// sshWorkerID holds the Worker ID pinned by --ssh, --worker ssh:<target>,
	// $LEAPMUX_SSH, or context.json ssh when opened for this session.
	sshWorkerID string
	// targetIntent holds the unified Worker/SSH target intent parsed at session
	// open (when targetIntentSet is true).
	targetIntent    workerTargetIntent
	targetIntentSet bool
	// completionReadOnly prevents shell completion sessions from starting SSH
	// connections or ephemeral Hubs within the 750ms completion timeout.
	completionReadOnly bool
	// ephemeral is true when openSessionWith started a temporary in-process
	// Solo Hub because no persistent Hub was reachable.
	ephemeral            bool
	ephemeralWorkspaceID string
	// owner points to the root session that owns cleanup (set on session.timed()
	// children so lazy SSH bridge cleanup survives timed.Close()).
	owner *session
	// cleanup tears down a temporary CLI SSH bridge or ephemeral Hub on Close.
	// Derived sessions (session.timed) intentionally leave cleanup nil.
	cleanup func()
}

func (s *session) ensureLocatedCache() *locatedTabCache {
	if s.located == nil {
		s.located = newLocatedTabCache()
	}
	return s.located
}

func (s *session) cacheLocatedTab(tabID string, row *leapmuxv1.WorkspaceTab) {
	if tabID == "" || row == nil {
		return
	}
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.byID == nil {
		cache.byID = map[string]*leapmuxv1.WorkspaceTab{}
	}
	cache.byID[tabID] = row
	cache.mu.Unlock()
}

func (s *session) cacheLocatedTabs(tabs []*leapmuxv1.WorkspaceTab) {
	if len(tabs) == 0 {
		return
	}
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.byID == nil {
		cache.byID = map[string]*leapmuxv1.WorkspaceTab{}
	}
	for _, t := range tabs {
		if id := t.GetTab().GetTabId(); id != "" && t != nil {
			cache.byID[id] = t
		}
	}
	cache.mu.Unlock()
}

func (s *session) lookupLocatedTab(tabType leapmuxv1.TabType, tabID string) (*leapmuxv1.WorkspaceTab, bool) {
	if s.located == nil || tabID == "" {
		return nil, false
	}
	s.located.mu.Lock()
	row, ok := s.located.byID[tabID]
	s.located.mu.Unlock()
	if !ok || row == nil {
		return nil, false
	}
	if tabType != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && row.GetTab().GetTabType() != tabType {
		return nil, false
	}
	return row, true
}

// invalidateLocatedTab removes tabID from the session's LocateTab and detail
// caches after a mutation (such as closing or moving a tab) changes its state.
func (s *session) invalidateLocatedTab(tabID string) {
	if s.located == nil || tabID == "" {
		return
	}
	s.located.mu.Lock()
	delete(s.located.byID, tabID)
	s.located.allTabsLoaded = false
	s.located.allTabs = nil
	delete(s.located.tabDetails, tabID)
	delete(s.located.tabDetailsQueried, tabID)
	s.located.mu.Unlock()
}

// listAllTabs lists every visible tab across all workspaces, memoizing the
// result on the session so target resolution and uniqueness checks share one
// ListTabs RPC.
func (s *session) listAllTabs(ctx context.Context) ([]*leapmuxv1.WorkspaceTab, error) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.allTabsLoaded {
		tabs := cache.allTabs
		cache.mu.Unlock()
		return tabs, nil
	}
	cache.mu.Unlock()

	tabs, err := listTabsInWorkspaces(ctx, s.c, nil)
	if err != nil {
		return nil, err
	}
	cache.mu.Lock()
	cache.allTabs = tabs
	cache.allTabsLoaded = true
	if cache.byID == nil {
		cache.byID = map[string]*leapmuxv1.WorkspaceTab{}
	}
	for _, t := range tabs {
		if id := t.GetTab().GetTabId(); id != "" && t != nil {
			cache.byID[id] = t
		}
	}
	cache.mu.Unlock()
	return tabs, nil
}

// listTabsByIDPrefix filters the session's cached full tab list when already
// populated; otherwise it runs a server-side id_prefix query without
// overwriting the full-list cache.
func (s *session) listTabsByIDPrefix(ctx context.Context, workspaceIDs []string, idPrefix string) ([]*leapmuxv1.WorkspaceTab, error) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.allTabsLoaded {
		tabs := filterTabsByWorkspaceAndIDPrefix(cache.allTabs, workspaceIDs, idPrefix)
		cache.mu.Unlock()
		return tabs, nil
	}
	cache.mu.Unlock()

	tabs, err := listTabsInWorkspacesWithPrefix(ctx, s.c, workspaceIDs, idPrefix)
	if err != nil {
		return nil, err
	}
	s.cacheLocatedTabs(tabs)
	return tabs, nil
}

func filterTabsByWorkspaceAndIDPrefix(tabs []*leapmuxv1.WorkspaceTab, workspaceIDs []string, idPrefix string) []*leapmuxv1.WorkspaceTab {
	out := make([]*leapmuxv1.WorkspaceTab, 0)
	for _, t := range tabs {
		if idPrefix != "" && !strings.HasPrefix(t.GetTab().GetTabId(), idPrefix) {
			continue
		}
		if len(workspaceIDs) > 0 && !slices.Contains(workspaceIDs, t.GetWorkspaceId()) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// listAllWorkspaces lists every readable workspace, memoizing the full list on
// the session.
func (s *session) listAllWorkspaces(ctx context.Context) ([]*leapmuxv1.Workspace, error) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.allWorkspacesLoaded {
		workspaces := cache.allWorkspaces
		cache.mu.Unlock()
		return workspaces, nil
	}
	cache.mu.Unlock()

	workspaces, err := listWorkspacesWithPrefix(ctx, s.c, "")
	if err != nil {
		return nil, err
	}
	cache.mu.Lock()
	cache.allWorkspaces = workspaces
	cache.allWorkspacesLoaded = true
	cache.mu.Unlock()
	return workspaces, nil
}

// listWorkspacesByIDPrefix filters the session's cached full workspace list
// when already populated; otherwise it runs a server-side id_prefix query
// without overwriting the full-list cache.
func (s *session) listWorkspacesByIDPrefix(ctx context.Context, idPrefix string) ([]*leapmuxv1.Workspace, error) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.allWorkspacesLoaded {
		workspaces := filterWorkspacesByIDPrefix(cache.allWorkspaces, idPrefix)
		cache.mu.Unlock()
		return workspaces, nil
	}
	cache.mu.Unlock()

	return listWorkspacesWithPrefix(ctx, s.c, idPrefix)
}

func filterWorkspacesByIDPrefix(workspaces []*leapmuxv1.Workspace, idPrefix string) []*leapmuxv1.Workspace {
	out := make([]*leapmuxv1.Workspace, 0)
	for _, w := range workspaces {
		if idPrefix == "" || strings.HasPrefix(w.GetId(), idPrefix) {
			out = append(out, w)
		}
	}
	return out
}

// listAllWorkersCached lists every Worker on the account, memoizing the full
// list on the session.
func (s *session) listAllWorkersCached(ctx context.Context) ([]*leapmuxv1.Worker, error) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.allWorkersLoaded {
		workers := cache.allWorkers
		cache.mu.Unlock()
		return workers, nil
	}
	cache.mu.Unlock()

	workers, err := listAllWorkers(ctx, s.c)
	if err != nil {
		return nil, err
	}
	cache.mu.Lock()
	cache.allWorkers = workers
	cache.allWorkersLoaded = true
	cache.mu.Unlock()
	return workers, nil
}

// listWorkersByIDPrefixCached filters the session's cached full Worker list
// when already populated; otherwise it runs a single-page server-side
// id_prefix query without overwriting the full-list cache.
func (s *session) listWorkersByIDPrefixCached(ctx context.Context, idPrefix string) ([]*leapmuxv1.Worker, error) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.allWorkersLoaded {
		workers := filterWorkersByIDPrefix(cache.allWorkers, idPrefix)
		cache.mu.Unlock()
		return workers, nil
	}
	cache.mu.Unlock()

	return listWorkersByIDPrefix(ctx, s.c, idPrefix)
}

func filterWorkersByIDPrefix(workers []*leapmuxv1.Worker, idPrefix string) []*leapmuxv1.Worker {
	out := make([]*leapmuxv1.Worker, 0)
	for _, w := range workers {
		if idPrefix == "" || strings.HasPrefix(w.GetId(), idPrefix) {
			out = append(out, w)
		}
	}
	return out
}

// fetchTabDetailsCached returns Worker-reported details for tabs, fetching
// only the tabs that this session has not already queried.
func (s *session) fetchTabDetailsCached(ctx context.Context, tabs []*leapmuxv1.WorkspaceTab) map[string]tabDetail {
	if len(tabs) == 0 {
		return map[string]tabDetail{}
	}
	cache := s.ensureLocatedCache()
	var missing []*leapmuxv1.WorkspaceTab
	cache.mu.Lock()
	for _, t := range tabs {
		id := t.GetTab().GetTabId()
		if id == "" || cache.tabDetailsQueried[id] {
			continue
		}
		missing = append(missing, t)
	}
	cache.mu.Unlock()

	if len(missing) > 0 {
		fetched := fetchTabDetails(ctx, s.c, missing)
		cache.mu.Lock()
		if cache.tabDetails == nil {
			cache.tabDetails = map[string]tabDetail{}
		}
		if cache.tabDetailsQueried == nil {
			cache.tabDetailsQueried = map[string]bool{}
		}
		for _, t := range missing {
			if id := t.GetTab().GetTabId(); id != "" {
				cache.tabDetailsQueried[id] = true
			}
		}
		maps.Copy(cache.tabDetails, fetched)
		cache.mu.Unlock()
	}

	out := make(map[string]tabDetail, len(tabs))
	cache.mu.Lock()
	for _, t := range tabs {
		id := t.GetTab().GetTabId()
		if d, ok := cache.tabDetails[id]; ok {
			out[id] = d
		}
	}
	cache.mu.Unlock()
	return out
}

const (
	sshFlag        = "ssh"
	viaWorkerFlag  = "via-worker"
	sshEnvVariable = "LEAPMUX_SSH"
	// sshBootstrapTimeout limits the SSH bootstrap of an --ssh target. A
	// command's --timeout never shortens it: every such flag limits a wait or
	// a stream that begins after the bootstrap. A bootstrap takes seconds on
	// a loaded machine, so a short wait would otherwise fail the bootstrap
	// with "the call timed out" before the wait began.
	sshBootstrapTimeout = 3 * time.Minute
)

func changedTrimmedFlag(cmd *cobra.Command, name string) (string, bool) {
	if cmd == nil {
		return "", false
	}
	f := cmd.Flag(name)
	if f == nil || !f.Changed {
		return "", false
	}
	return strings.TrimSpace(f.Value.String()), true
}

func explicitSsh(cmd *cobra.Command) (string, bool) {
	return changedTrimmedFlag(cmd, sshFlag)
}

func explicitViaWorker(cmd *cobra.Command) (string, bool) {
	return changedTrimmedFlag(cmd, viaWorkerFlag)
}

func explicitWorkerFlag(cmd *cobra.Command) (string, bool) {
	return changedTrimmedFlag(cmd, workerFlag)
}

// hasActiveWorkerFilter reports whether a listing/filtering command should
// restrict results to a specific Worker (explicit --worker or explicit --ssh).
func (s *session) hasActiveWorkerFilter() bool {
	intent, err := s.effectiveTargetIntent()
	if err == nil && intent.isExplicit() {
		return true
	}
	return s.targetIntent.isExplicit() && s.sshWorkerID != ""
}

// resolveFilterWorker resolves the Worker ID for a listing/filtering command
// where hasActiveWorkerFilter() is true. Preserves the historical behavior of
// treating an explicit empty `--worker ""` as "self".
func (s *session) resolveFilterWorker() (string, error) {
	return s.resolveWorkerTarget(workerTargetFilter)
}

func sameSshTarget(a, b string) bool {
	ta := strings.TrimSpace(a)
	tb := strings.TrimSpace(b)
	if ta == "" || tb == "" {
		return false
	}
	if strings.EqualFold(ta, tb) {
		return true
	}
	pa, errA := sshworker.ParseTarget(ta)
	pb, errB := sshworker.ParseTarget(tb)
	if errA == nil && errB == nil && pa.Canonical != "" && pb.Canonical != "" {
		return strings.EqualFold(pa.Canonical, pb.Canonical)
	}
	return false
}

func commandPathSegments(cmd *cobra.Command) []string {
	if cmd == nil {
		return nil
	}
	fields := strings.Fields(cmd.CommandPath())
	if len(fields) <= 1 {
		return nil
	}
	return fields[1:]
}

type temporarySshPolicy uint8

const (
	temporarySshUnset temporarySshPolicy = iota
	temporarySshAllow
	temporarySshDryRun
	temporarySshRequireWait
)

type commandSshPolicy struct {
	sshManagement  bool
	ambientWorker  bool
	temporary      temporarySshPolicy
	temporaryCheck func(*cli.Invocation) (allowed, waitHint bool)
}

var (
	commandSshPolicyMu    sync.RWMutex
	commandSshPolicyStore = map[weak.Pointer[cobra.Command]]commandSshPolicy{}
)

func withSshPolicy(cmd *cobra.Command, p commandSshPolicy) *cobra.Command {
	if cmd == nil {
		return nil
	}
	wp := weak.Make(cmd)
	commandSshPolicyMu.Lock()
	if _, exists := commandSshPolicyStore[wp]; !exists {
		runtime.AddCleanup(cmd, cleanupCommandSshPolicy, wp)
	}
	commandSshPolicyStore[wp] = p
	commandSshPolicyMu.Unlock()
	return cmd
}

func readCommandSshPolicy(cmd *cobra.Command) (commandSshPolicy, bool) {
	if cmd == nil {
		return commandSshPolicy{}, false
	}
	wp := weak.Make(cmd)
	commandSshPolicyMu.RLock()
	p, ok := commandSshPolicyStore[wp]
	commandSshPolicyMu.RUnlock()
	return p, ok
}

func cleanupCommandSshPolicy(wp weak.Pointer[cobra.Command]) {
	commandSshPolicyMu.Lock()
	delete(commandSshPolicyStore, wp)
	commandSshPolicyMu.Unlock()
}

func isSshManagementCommand(cmd *cobra.Command) bool {
	for cur := cmd; cur != nil; cur = cur.Parent() {
		if p, ok := readCommandSshPolicy(cur); ok && p.sshManagement {
			return true
		}
	}
	return false
}

type workerTargetSource uint8

const (
	targetSourceNone workerTargetSource = iota
	targetSourceExplicitWorkerFlag
	targetSourceExplicitWorkerArg
	targetSourceExplicitSshFlag
	targetSourceExplicitSshArg
	targetSourceEnvSsh
	targetSourceTabWorkerEnv
	targetSourceTabIDEnv
	targetSourceContextSsh
	targetSourceContextWorker
)

// workerTargetIntent captures the single precedence verdict for how a CLI
// invocation selects its Worker or SSH host:
//  1. Explicit --worker (or --worker ssh:<target>)
//  2. Explicit positional <worker> argument (or ssh:<target>)
//  3. Explicit --ssh <target>
//  4. $LEAPMUX_SSH (ambient, overrides tab env)
//  5. $LEAPMUX_CONTROL_WORKER_ID (tab env)
//  6. $LEAPMUX_CONTROL_TAB_ID (tab env)
//  7. context.json ssh / worker
//  8. None (caller falls back to sole online Worker or placement defaults)
type workerTargetIntent struct {
	source workerTargetSource
	value  string
}

func (i workerTargetIntent) isSSH() bool {
	switch i.source {
	case targetSourceExplicitSshFlag, targetSourceExplicitSshArg, targetSourceEnvSsh, targetSourceContextSsh:
		return true
	case targetSourceNone, targetSourceExplicitWorkerFlag, targetSourceExplicitWorkerArg,
		targetSourceTabWorkerEnv, targetSourceTabIDEnv, targetSourceContextWorker:
		return false
	default:
		return false
	}
}

func (i workerTargetIntent) sshTarget() string {
	if i.isSSH() {
		return i.value
	}
	return ""
}

func (i workerTargetIntent) isExplicit() bool {
	switch i.source {
	case targetSourceExplicitWorkerFlag, targetSourceExplicitWorkerArg,
		targetSourceExplicitSshFlag, targetSourceExplicitSshArg:
		return true
	case targetSourceNone, targetSourceEnvSsh, targetSourceTabWorkerEnv,
		targetSourceTabIDEnv, targetSourceContextSsh, targetSourceContextWorker:
		return false
	default:
		return false
	}
}

func resolveExplicitWorkerOrSshIntent(
	rawVal, kindLabel, sshVal string,
	sshChanged bool,
	sshSource, workerSource workerTargetSource,
) (workerTargetIntent, error) {
	if target, isSsh := resolve.StripSshPrefix(rawVal); isSsh {
		if target == "" {
			return workerTargetIntent{}, cli.Usagef(`"ssh:" needs an SSH target after the colon`)
		}
		if sshChanged && !sameSshTarget(sshVal, target) {
			return workerTargetIntent{}, cli.Usagef("--ssh %q and %s %q specify different targets", sshVal, kindLabel, rawVal)
		}
		return workerTargetIntent{
			source: sshSource,
			value:  target,
		}, nil
	}
	if sshChanged {
		return workerTargetIntent{}, cli.Usagef("--ssh %q and %s %q cannot be combined", sshVal, kindLabel, rawVal)
	}
	return workerTargetIntent{
		source: workerSource,
		value:  rawVal,
	}, nil
}

func loadContextWorkerIntent() workerTargetIntent {
	ctxCfg, err := control.LoadContext()
	if err != nil {
		return workerTargetIntent{}
	}
	if target := strings.TrimSpace(ctxCfg.SSH); target != "" {
		return workerTargetIntent{source: targetSourceContextSsh, value: target}
	}
	if rawWorker := strings.TrimSpace(ctxCfg.Worker); rawWorker != "" {
		if target, isSsh := resolve.StripSshPrefix(rawWorker); isSsh {
			if target != "" {
				return workerTargetIntent{source: targetSourceContextSsh, value: target}
			}
			return workerTargetIntent{}
		}
		return workerTargetIntent{source: targetSourceContextWorker, value: rawWorker}
	}
	return workerTargetIntent{}
}

func positionalArg(inv *cli.Invocation, name string) (string, bool) {
	if inv == nil || inv.Command == nil || len(inv.Args) == 0 {
		return "", false
	}
	args := inv.Args
	if cli.DeclaresDash(inv.Command.Use) {
		if dash := cli.ArgsLenAtDash(inv.Command); dash >= 0 && dash <= len(args) {
			args = args[:dash]
		}
	}
	for i, spec := range cli.ParseArgSpecs(inv.Command.Use) {
		if spec.Name == name {
			if i < len(args) {
				return args[i], true
			}
			return "", false
		}
	}
	return "", false
}

func extractWorkerTargetIntent(inv *cli.Invocation) (workerTargetIntent, error) {
	if inv != nil && inv.Command != nil {
		if isSshManagementCommand(inv.Command) {
			return workerTargetIntent{}, nil
		}
		sshVal, sshChanged := explicitSsh(inv.Command)
		if sshChanged && sshVal == "" {
			return workerTargetIntent{}, cli.Usagef("--ssh is empty")
		}
		workerVal, workerChanged := explicitWorkerFlag(inv.Command)
		if workerChanged {
			return resolveExplicitWorkerOrSshIntent(
				workerVal, "--worker", sshVal, sshChanged,
				targetSourceExplicitSshFlag, targetSourceExplicitWorkerFlag,
			)
		}
		if rawPosWorker, ok := positionalArg(inv, "worker"); ok {
			if posWorker := strings.TrimSpace(rawPosWorker); posWorker != "" {
				return resolveExplicitWorkerOrSshIntent(
					posWorker, "Worker argument", sshVal, sshChanged,
					targetSourceExplicitSshArg, targetSourceExplicitWorkerArg,
				)
			}
		}
		if sshChanged {
			return workerTargetIntent{
				source: targetSourceExplicitSshFlag,
				value:  sshVal,
			}, nil
		}
	}
	if envSsh := strings.TrimSpace(os.Getenv(sshEnvVariable)); envSsh != "" {
		return workerTargetIntent{source: targetSourceEnvSsh, value: envSsh}, nil
	}
	if envWorkerID := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)); envWorkerID != "" {
		return workerTargetIntent{source: targetSourceTabWorkerEnv, value: envWorkerID}, nil
	}
	if tabID := strings.TrimSpace(os.Getenv(controlenv.TabIDVariable)); tabID != "" {
		return workerTargetIntent{source: targetSourceTabIDEnv, value: tabID}, nil
	}
	return loadContextWorkerIntent(), nil
}

func (s *session) effectiveTargetIntent() (workerTargetIntent, error) {
	if s.targetIntentSet {
		return s.targetIntent, nil
	}
	return extractWorkerTargetIntent(s.inv)
}

func (s *session) isTargetingSsh() bool {
	if s.sshWorkerID != "" {
		return true
	}
	intent, err := s.effectiveTargetIntent()
	return err == nil && intent.isSSH()
}

// isTargetingTabEnvWorker reports whether workerID refers to the calling tab's
// own local worker (never true when targeting an SSH host or an explicit
// non-matching worker).
func (s *session) isTargetingTabEnvWorker(workerID string) bool {
	if s.isTargetingSsh() {
		return false
	}
	intent, err := s.effectiveTargetIntent()
	if err != nil {
		return false
	}
	envWorkerID := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	if envWorkerID != "" {
		return workerID == envWorkerID
	}
	return !intent.isExplicit()
}

// commandUsesAmbientWorker reports whether cmd consumes an ambient Worker
// default from $LEAPMUX_SSH or context.json (used so an ambient SSH target does
// not hijack pure Hub-listing commands or tab-scoped mutations).
func commandUsesAmbientWorker(cmd *cobra.Command) bool {
	for cur := cmd; cur != nil; cur = cur.Parent() {
		if p, ok := readCommandSshPolicy(cur); ok && p.ambientWorker {
			return true
		}
	}
	return false
}

// commandAllowsTemporarySsh reports whether inv can run with a short-lived SSH
// bridge or an ephemeral standalone Solo Hub that tears down when the command
// exits. waitHint is true when adding --wait makes the command eligible.
func commandAllowsTemporarySsh(inv *cli.Invocation) (allowed bool, waitHint bool) {
	if inv == nil || inv.Command == nil {
		return false, false
	}
	for cur := inv.Command; cur != nil; cur = cur.Parent() {
		p, ok := readCommandSshPolicy(cur)
		if !ok {
			continue
		}
		if p.temporaryCheck != nil {
			return p.temporaryCheck(inv)
		}
		switch p.temporary {
		case temporarySshUnset:
		case temporarySshAllow:
			return true, false
		case temporarySshDryRun:
			return boolFlag(inv, "dry-run"), false
		case temporarySshRequireWait:
			if flag := inv.Command.Flags().Lookup("wait"); flag != nil && flag.Value.String() == "true" {
				return true, false
			}
			return false, true
		}
	}
	return false, false
}

func canFallbackToEphemeralHub(inv *cli.Invocation, clientErr error) bool {
	if inv == nil || inv.Command == nil || clientErr == nil {
		return false
	}
	if explicitHub(inv.Command) != "" || inTabEnv() {
		return false
	}
	if _, viaChanged := explicitViaWorker(inv.Command); viaChanged {
		return false
	}
	var noHub *control.NoHubError
	return errors.As(clientErr, &noHub) && noHub.Stored == 0
}

func wrapCleanupOnce(fn func() error) func() {
	if fn == nil {
		return nil
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = fn()
		})
	}
}

func resolveSshWorkerReadOnlyForPeer(ctx context.Context, peer control.Peer, viaRef string, viaChanged bool, target string) (string, string, error) {
	entries, gateways, _, err := listManagedSshHosts(ctx, peer, viaRef, viaChanged)
	if err != nil {
		return "", "", err
	}
	entry, err := resolveManagedSshHost(entries, target)
	if err != nil {
		return "", "", err
	}
	host := entry.Host
	workerID := strings.TrimSpace(host.GetWorkerId())
	if workerID == "" {
		return "", "", cli.Newf(cli.CodeNotFound, "SSH host %q is not connected", target).
			WithHint(`connect it with "leapmux ssh connect %s" first`, target)
	}
	if host.GetStatus().GetState() != leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED {
		if len(gateways) > 0 {
			return "", "", cli.Newf(cli.CodeNotFound, "SSH host %q is not connected (state: %s)", target, sshStateLabel(host.GetStatus().GetState())).
				WithHint(`connect it with "leapmux ssh connect %s" first`, target)
		}
		return "", "", cli.Newf(cli.CodeNotFound, "SSH host %q is not connected", target).
			WithHint(`connect it with "leapmux ssh bridge %s" or "leapmux ssh connect %s" first`, target, target)
	}
	return workerID, cmp.Or(host.GetConfig().GetTarget(), target), nil
}

func resolveSshTargetForPeer(
	ctx context.Context,
	inv *cli.Invocation,
	peer control.Peer,
	target string,
	ephemeral bool,
) (string, string, func(), error) {
	var (
		viaRef     string
		viaChanged bool
	)
	if inv != nil {
		viaRef, viaChanged = explicitViaWorker(inv.Command)
	}
	switch p := peer.(type) {
	case *control.WorkerIPCClient:
		// Inside a LeapMux tab, resolve SSH targets read-only from online
		// gateway Workers without ever starting local SSH or mutating SSH hosts.
		wid, hostTarget, err := resolveSshWorkerReadOnlyForPeer(ctx, p, viaRef, viaChanged, target)
		return wid, hostTarget, nil, err
	case *control.HubClient:
		gw, existing, workerOnline, hasGateway, err := resolveGatewayForTarget(ctx, p, target, viaRef, viaChanged)
		if err != nil {
			return "", "", nil, err
		}
		if hasGateway {
			wid, hostTarget, err := ensureGatewaySshHostForSession(ctx, inv, p, gw, workerOnline, existing, target, ephemeral)
			return wid, hostTarget, nil, err
		}
		return ensureLocalSshForSession(ctx, inv, p, existing, target)
	default:
		return "", "", nil, cli.Newf(cli.CodeUnavailable, `"ssh:" Worker resolution is unavailable`)
	}
}

func ensureGatewaySshHostForSession(
	ctx context.Context,
	inv *cli.Invocation,
	hc *control.HubClient,
	gw sshGateway,
	workerOnline map[string]bool,
	existing *leapmuxv1.SshHost,
	target string,
	ephemeral bool,
) (string, string, error) {
	var cfg *leapmuxv1.SshHostConfig
	if !ephemeral && existing != nil {
		workerID := strings.TrimSpace(existing.GetWorkerId())
		if existing.GetStatus().GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED && workerID != "" && workerOnline[workerID] {
			return workerID, cmp.Or(existing.GetConfig().GetTarget(), target), nil
		}
		cfg = existing.GetConfig()
	}
	if cfg == nil {
		cfg = &leapmuxv1.SshHostConfig{
			Target:        target,
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
			AutoConnect:   false,
		}
		if err := sshworker.ValidateConfig(cfg); err != nil {
			return "", "", cli.Usagef("invalid SSH target %q: %v", target, err)
		}
	}
	host, err := connectOrEnsureGatewaySshHost(ctx, inv, hc, gatewayConnectOptions{
		gateway:      gw,
		workerOnline: workerOnline,
		existing:     existing,
		config:       cfg,
		useEnsure:    true,
		waitOnline:   true,
		abortedMsg:   "host key not trusted; connection aborted",
	})
	if err != nil {
		return "", "", err
	}
	workerID := strings.TrimSpace(host.GetWorkerId())
	if workerID == "" {
		return "", "", cli.Newf(cli.CodeUnavailable, "SSH host %q connected without a registered Worker ID", target)
	}
	return workerID, cmp.Or(host.GetConfig().GetTarget(), cfg.GetTarget(), target), nil
}

func ensureLocalSshForSession(
	ctx context.Context,
	inv *cli.Invocation,
	hc *control.HubClient,
	saved *leapmuxv1.SshHost,
	target string,
) (string, string, func(), error) {
	if saved != nil && saved.GetWorkerId() != "" && saved.GetStatus().GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED {
		return saved.GetWorkerId(), cmp.Or(saved.GetConfig().GetTarget(), target), nil, nil
	}

	mgr, err := control.NewLocalSshManager(hc, nil)
	if err != nil {
		return "", "", nil, err
	}

	var cfg *leapmuxv1.SshHostConfig
	if saved != nil && saved.GetConfig() != nil {
		cfg = saved.GetConfig()
	} else {
		cfg = &leapmuxv1.SshHostConfig{
			Target:        target,
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		}
		if err := sshworker.ValidateConfig(cfg); err != nil {
			return "", "", nil, cli.Usagef("invalid SSH target %q: %v", target, err)
		}
	}

	if cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT {
		host, cleanupFn, err := connectLocalSshWithPrompt(ctx, inv, mgr, control.LocalConnectOptions{
			Config:     cfg,
			WaitOnline: true,
		}, false)
		if cleanupFn != nil {
			_ = cleanupFn()
		}
		if err != nil {
			return "", "", nil, err
		}
		return host.GetWorkerId(), cmp.Or(host.GetConfig().GetTarget(), cfg.GetTarget(), target), nil, nil
	}

	allowed, waitHint := commandAllowsTemporarySsh(inv)
	if !allowed {
		cmdName := strings.Join(commandPathSegments(inv.Command), " ")
		e := cli.Usagef("SSH host %q is not connected and no online SSH-capable gateway Worker is available; %q requires a persistent Worker connection", target, cmdName)
		if waitHint {
			e = e.WithHint(`run "leapmux ssh bridge %s" in another terminal, pass --wait, configure --transport direct if the remote host can reach the Hub directly, or start an SSH-enabled Worker`, target)
		} else {
			e = e.WithHint(`run "leapmux ssh bridge %s" in another terminal, configure --transport direct if the remote host can reach the Hub directly, or start an SSH-enabled Worker`, target)
		}
		return "", "", nil, e
	}

	host, cleanupFn, err := connectLocalSshWithPrompt(ctx, inv, mgr, control.LocalConnectOptions{
		Config:     cfg,
		WaitOnline: true,
	}, true)
	if err != nil {
		if cleanupFn != nil {
			_ = cleanupFn()
		}
		return "", "", nil, err
	}
	return host.GetWorkerId(), cmp.Or(host.GetConfig().GetTarget(), cfg.GetTarget(), target), wrapCleanupOnce(cleanupFn), nil
}

func openEphemeralSshSession(
	inv *cli.Invocation,
	intent workerTargetIntent,
	limit func(context.Context) (context.Context, context.CancelFunc),
) (*session, error) {
	allowed, waitHint := commandAllowsTemporarySsh(inv)
	if !allowed {
		cmdName := strings.Join(commandPathSegments(inv.Command), " ")
		e := cli.Newf(cli.CodeUnavailable, "%q requires a running Hub when targeting SSH host %q", cmdName, intent.sshTarget())
		if waitHint {
			e = e.WithHint(`run "leapmux up" first, or pass --wait to run in standalone ephemeral SSH mode`)
		} else {
			e = e.WithHint(`run "leapmux up" to start a local Hub, or sign in with "leapmux auth login --hub <url>"`)
		}
		return nil, e
	}
	cfg := &leapmuxv1.SshHostConfig{
		Target:        intent.sshTarget(),
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
	}
	if err := sshworker.ValidateConfig(cfg); err != nil {
		return nil, cli.Usagef("invalid SSH target %q: %v", intent.sshTarget(), err)
	}
	bootCtx, bootCancel := context.WithTimeout(inv.Context, sshBootstrapTimeout)
	defer bootCancel()
	ephem, err := control.StartEphemeralSshHub(bootCtx)
	if err != nil {
		return nil, err
	}
	configurePeer(ephem.Client, inv)
	store := control.NewLocalSshHostStore(filepath.Join(ephem.TmpDir, "ssh-hosts.json"))
	mgr, err := control.NewLocalSshManager(ephem.Client, store)
	if err != nil {
		_ = ephem.Close()
		return nil, err
	}
	mgr.DialPipe = ephem.BridgeDial
	runID := "ephem-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	host, bridgeCleanup, err := connectLocalSshWithPrompt(bootCtx, inv, mgr, control.LocalConnectOptions{
		Config:         cfg,
		WaitOnline:     true,
		EphemeralRunID: runID,
	}, true)
	if err != nil {
		_ = ephem.CloseWithBridge(bridgeCleanup)
		return nil, err
	}
	workerID := strings.TrimSpace(host.GetWorkerId())
	if workerID == "" {
		_ = ephem.CloseWithBridge(bridgeCleanup)
		return nil, cli.Newf(cli.CodeUnavailable, "SSH host %q connected without a registered Worker ID", intent.sshTarget())
	}
	ctx, cancel := limit(inv.Context)
	sess := &session{
		inv:                  inv,
		c:                    ephem.Client,
		ctx:                  ctx,
		cancel:               cancel,
		located:              newLocatedTabCache(),
		sshWorkerID:          workerID,
		targetIntent:         intent,
		targetIntentSet:      true,
		ephemeral:            true,
		ephemeralWorkspaceID: ephem.WorkspaceID,
		cleanup: wrapCleanupOnce(func() error {
			return ephem.CloseWithBridge(bridgeCleanup)
		}),
	}
	sess.cacheResolvedSsh(intent.sshTarget(), host.GetConfig().GetTarget(), workerID)
	return sess, nil
}

func openSessionWith(inv *cli.Invocation, limit func(context.Context) (context.Context, context.CancelFunc)) (*session, error) {
	intent, err := extractWorkerTargetIntent(inv)
	if err != nil {
		return nil, err
	}
	return openSessionForIntent(inv, intent, limit, true)
}
func openSessionForIntent(inv *cli.Invocation, intent workerTargetIntent, limit func(context.Context) (context.Context, context.CancelFunc), allowEphemeral bool) (*session, error) {
	needSsh := intent.isSSH() && (intent.isExplicit() || commandUsesAmbientWorker(inv.Command))

	pool := browserRunPoolFromContext(inv.Context)
	var (
		c         control.Peer
		clientErr error
	)
	if pool != nil {
		pool.mu.Lock()
		c = pool.peer
		pool.mu.Unlock()
	}
	if c == nil {
		c, clientErr = newClient(inv)
		if clientErr != nil {
			if needSsh && canFallbackToEphemeralHub(inv, clientErr) {
				if !allowEphemeral {
					return nil, cli.Usagef("select a persistent Worker before writing developer tools so the receipt remains accessible")
				}
				return openEphemeralSshSession(inv, intent, limit)
			}
			return nil, clientErr
		}
		if pool != nil {
			pool.mu.Lock()
			if pool.peer == nil {
				pool.peer = c
			} else {
				c = pool.peer
			}
			pool.mu.Unlock()
		}
	} else {
		configurePeer(c, inv)
	}

	located := newLocatedTabCache()
	if pool != nil {
		located = pool.located
	}

	var (
		sshWorkerID   string
		sshHostTarget string
		cleanup       func()
	)
	if needSsh {
		if cached, ok := (&session{located: located}).lookupCachedSshWorker(intent.sshTarget()); ok {
			sshWorkerID = cached
		} else {
			bootCtx, bootCancel := context.WithTimeout(inv.Context, sshBootstrapTimeout)
			wid, hostTarget, cl, rErr := resolveSshTargetForPeer(bootCtx, inv, c, intent.sshTarget(), false)
			bootCancel()
			if rErr != nil {
				return nil, rErr
			}
			sshWorkerID = wid
			sshHostTarget = hostTarget
			if pool != nil && cl != nil {
				pool.mu.Lock()
				pool.cleanups = append(pool.cleanups, cl)
				pool.mu.Unlock()
			} else {
				cleanup = cl
			}
		}
	}

	ctx, cancel := limit(inv.Context)
	sess := &session{
		inv:             inv,
		c:               c,
		ctx:             ctx,
		cancel:          cancel,
		located:         located,
		sshWorkerID:     sshWorkerID,
		targetIntent:    intent,
		targetIntentSet: true,
		cleanup:         cleanup,
	}
	if sshWorkerID != "" && sshHostTarget != "" {
		sess.cacheResolvedSsh(intent.sshTarget(), sshHostTarget, sshWorkerID)
	}
	return sess, nil
}

// openSession builds the client and a context limited by rpcDeadline.
func openSession(inv *cli.Invocation) (*session, error) {
	return openSessionWith(inv, rpcDeadline)
}

// newCompletionSession wraps an already-opened peer and deadline-limited
// context in a session so shell completion can reuse session resolution
// helpers without re-dialing.
func newCompletionSession(ctx context.Context, cmd *cobra.Command, args []string, c control.Peer) *session {
	var inv *cli.Invocation
	if cmd != nil {
		inv = &cli.Invocation{Command: cmd, Args: args, Context: ctx}
	}
	return &session{
		inv:                inv,
		c:                  c,
		ctx:                ctx,
		cancel:             func() {},
		located:            newLocatedTabCache(),
		completionReadOnly: true,
	}
}

// openStreamSession builds the client and a context that only the process
// ends, for a command that streams until the user stops it.
func openStreamSession(inv *cli.Invocation) (*session, error) {
	return openSessionWith(inv, context.WithCancel)
}

// openWaitableSession opens a session pair for a command with a --wait mode.
// When wait is true, stream runs without an RPC deadline and call carries
// rpcDeadline for setup RPCs; when wait is false, both refer to one
// deadline-limited session. closeAll releases every opened context.
func openWaitableSession(inv *cli.Invocation, wait bool) (stream, call *session, closeAll func(), err error) {
	if !wait {
		s, err := openSession(inv)
		if err != nil {
			return nil, nil, nil, err
		}
		return s, s, s.Close, nil
	}
	stream, err = openStreamSession(inv)
	if err != nil {
		return nil, nil, nil, err
	}
	call = stream.timed()
	return stream, call, func() {
		call.Close()
		stream.Close()
	}, nil
}

// Close releases the session's context and tears down any temporary SSH bridge
// or ephemeral standalone Hub owned by this session.
func (s *session) Close() {
	s.cancel()
	if s.cleanup != nil {
		s.cleanup()
	}
}

// ensureWorkspaceExists confirms that workspaceID exists on the Hub and is
// readable by the caller.
func (s *session) ensureWorkspaceExists(workspaceID string) error {
	var resp leapmuxv1.GetWorkspaceResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: workspaceID}, &resp); err != nil {
		return fmt.Errorf("get workspace %s: %w", workspaceID, err)
	}
	return nil
}

// resolveExistingWorkspace resolves input to a workspace ID and confirms its
// existence on the Hub when input bypassed ListWorkspaces (a full ID or
// "id:<id>").
func (s *session) resolveExistingWorkspace(input string) (resolve.Target, error) {
	ws, err := s.resolveOne(resolve.KindWorkspace, input)
	if err != nil {
		return resolve.Target{}, err
	}
	if resolve.ExplicitID(resolve.KindWorkspace, input) != "" {
		if err := s.ensureWorkspaceExists(ws.ID); err != nil {
			return resolve.Target{}, err
		}
	}
	return ws, nil
}

// listWorkspaceTabs lists tabs in the workspace selected by --workspace (when
// set) or across every readable workspace, filtered by tabType (or all types
// when TAB_TYPE_UNSPECIFIED).
func (s *session) listWorkspaceTabs(tabType leapmuxv1.TabType) ([]*leapmuxv1.WorkspaceTab, error) {
	var workspaceIDs []string
	if s.inv.Changed("workspace") {
		ws, err := s.resolveExistingWorkspace(stringFlag(s.inv, "workspace"))
		if err != nil {
			return nil, err
		}
		workspaceIDs = []string{ws.ID}
	}
	tabs, err := listTabsInWorkspaces(s.ctx, s.c, workspaceIDs)
	if err != nil {
		return nil, err
	}
	return filterTabsByType(tabs, tabType), nil
}

func (s *session) rootOwner() *session {
	if s.owner != nil {
		return s.owner
	}
	return s
}

func (s *session) addCleanup(cl func()) {
	if cl == nil {
		return
	}
	root := s.rootOwner()
	prev := root.cleanup
	root.cleanup = func() {
		cl()
		if prev != nil {
			prev()
		}
	}
}

// timed returns a session that shares this one's client and cache, with a
// context that rpcDeadline limits. A streaming command resolves its target
// through it, so the resolution cannot hang while the stream itself runs
// until the user stops it. The caller closes the returned session.
func (s *session) timed() *session {
	ctx, cancel := rpcDeadline(s.ctx)
	return &session{
		inv:                  s.inv,
		c:                    s.c,
		ctx:                  ctx,
		cancel:               cancel,
		located:              s.ensureLocatedCache(),
		sshWorkerID:          s.sshWorkerID,
		targetIntent:         s.targetIntent,
		targetIntentSet:      s.targetIntentSet,
		completionReadOnly:   s.completionReadOnly,
		ephemeral:            s.ephemeral,
		ephemeralWorkspaceID: s.ephemeralWorkspaceID,
		owner:                s.rootOwner(),
		// Deliberately do not copy cleanup: the parent stream session owns
		// temporary bridge and ephemeral Hub teardown (including any lazy SSH
		// bridge opened via resolveSshWorker on this timed child).
	}
}

// deps returns the resolver's dependencies, with LocateTab answered from the
// session's cache first.
func (s *session) deps() resolve.Deps {
	deps := resolveDeps(s.c)
	locate := deps.LocateTab
	deps.LocateTab = func(ctx context.Context, tabType leapmuxv1.TabType, tabID string) (*leapmuxv1.WorkspaceTab, error) {
		if row, ok := s.lookupLocatedTab(tabType, tabID); ok {
			return row, nil
		}
		row, err := locate(ctx, tabType, tabID)
		if err == nil && row != nil {
			s.cacheLocatedTab(tabID, row)
		}
		return row, err
	}
	return deps
}

// listing returns what resolve.Canonical needs to resolve a short form,
// memoizing full-account listings and Worker tab details on the session while
// routing id-prefix queries to server-side id_prefix RPCs.
func (s *session) listing() resolve.Listing {
	l := targetListing(s.c, s.deps())
	l.Tabs = s.listAllTabs
	l.TabsByIDPrefix = func(ctx context.Context, idPrefix string) ([]*leapmuxv1.WorkspaceTab, error) {
		return s.listTabsByIDPrefix(ctx, nil, idPrefix)
	}
	l.Workspaces = s.listAllWorkspaces
	l.WorkspacesByIDPrefix = s.listWorkspacesByIDPrefix
	l.Workers = s.listAllWorkersCached
	l.WorkersByIDPrefix = s.listWorkersByIDPrefixCached
	l.ResolveSshWorker = s.resolveSshWorker
	l.TabTitles = func(ctx context.Context, tabs []*leapmuxv1.WorkspaceTab) map[string]string {
		details := s.fetchTabDetailsCached(ctx, tabs)
		titles := make(map[string]string, len(details))
		for id, d := range details {
			titles[id] = d.Title
		}
		return titles
	}
	return l
}

func (s *session) cacheResolvedSsh(target, hostTarget, workerID string) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return
	}
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for i := range cache.sshResolved {
		e := &cache.sshResolved[i]
		if e.workerID == workerID && sameSshTarget(e.target, target) {
			if e.hostTarget == "" && hostTarget != "" {
				e.hostTarget = strings.TrimSpace(hostTarget)
			}
			return
		}
	}
	cache.sshResolved = append(cache.sshResolved, resolvedSshEntry{
		target:     strings.TrimSpace(target),
		hostTarget: strings.TrimSpace(hostTarget),
		workerID:   workerID,
	})
}

func (s *session) lookupCachedSshWorker(target string) (string, bool) {
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for _, e := range cache.sshResolved {
		if sameSshTarget(e.target, target) || (e.hostTarget != "" && sameSshTarget(e.hostTarget, target)) {
			return e.workerID, true
		}
	}
	return "", false
}

func (s *session) resolvedSshTargetFor(workerID string) string {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return ""
	}
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	for _, e := range cache.sshResolved {
		if e.workerID == workerID {
			target := cmp.Or(e.hostTarget, e.target)
			cache.mu.Unlock()
			return target
		}
	}
	cache.mu.Unlock()
	if s.sshWorkerID == workerID {
		return s.targetIntent.sshTarget()
	}
	return ""
}

// resolveSshWorker implements resolve.Listing.ResolveSshWorker for ssh:<target>
// Worker selectors.
func (s *session) resolveSshWorker(ctx context.Context, target string) (string, error) {
	if wid, ok := s.lookupCachedSshWorker(target); ok {
		return wid, nil
	}
	if s.sshWorkerID != "" && sameSshTarget(s.targetIntent.sshTarget(), target) {
		return s.sshWorkerID, nil
	}
	if s.completionReadOnly {
		var (
			viaRef     string
			viaChanged bool
		)
		if s.inv != nil {
			viaRef, viaChanged = explicitViaWorker(s.inv.Command)
		}
		wid, hostTarget, err := resolveSshWorkerReadOnlyForPeer(ctx, s.c, viaRef, viaChanged, target)
		if err == nil {
			s.cacheResolvedSsh(target, hostTarget, wid)
		}
		return wid, err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Derive the lazy SSH bootstrap deadline from the root invocation context so
	// a 30s per-RPC deadline does not abort a 3-minute SSH bootstrap.
	baseCtx := ctx
	if root := s.rootOwner(); root != nil && root.inv != nil && root.inv.Context != nil {
		baseCtx = root.inv.Context
	}
	bootCtx, bootCancel := context.WithTimeout(baseCtx, sshBootstrapTimeout)
	defer bootCancel()
	wid, hostTarget, cl, err := resolveSshTargetForPeer(bootCtx, s.inv, s.c, target, s.ephemeral)
	if err != nil {
		return "", err
	}
	s.addCleanup(cl)
	s.cacheResolvedSsh(target, hostTarget, wid)
	return wid, nil
}

// selfTabID returns the calling tab's ID from LEAPMUX_CONTROL_TAB_ID, falling
// back to the local Worker IPC Whoami RPC when the env var is absent.
func (s *session) selfTabID() string {
	if id := callingTabID(); id != "" {
		return id
	}
	if selfIdentity := s.listing().SelfIdentity; selfIdentity != nil {
		if info, err := selfIdentity(s.ctx); err == nil {
			return strings.TrimSpace(info.TabID)
		}
	}
	return ""
}

// tabTarget is a tab target with its placement.
type tabTarget struct {
	ID          string
	Type        leapmuxv1.TabType
	WorkerID    string
	WorkspaceID string
	TileID      string
	// Self reports that the target is the caller's own tab.
	Self bool
	// Row is the hub's row for the tab, when the resolution read it.
	Row *leapmuxv1.WorkspaceTab
}

// verifyTabInWorkspace ensures a tab resolved under a --workspace target scope
// belongs to scopedWS.
func verifyTabInWorkspace(tabID, actualWS, scopedWS string) error {
	if scopedWS == "" || actualWS == scopedWS {
		return nil
	}
	if actualWS == "" {
		return cli.Newf(cli.CodeNotFound, "tab %s is not in workspace %s", tabID, scopedWS)
	}
	return cli.Newf(cli.CodeNotFound, "tab %s is in workspace %s, not %s", tabID, actualWS, scopedWS)
}

// resolveTabInputs resolves inputs through resolve.Resolve. When parent is
// true, the calling Worker is not pinned up front so Hub LocateTab can locate
// a cross-Worker spawner (spawned_by_agent_id); if the Hub holds no placement
// (an unopened virtual subagent on the calling Worker), it retries with
// fallbackWorkerID.
func resolveTabInputs(ctx context.Context, deps resolve.Deps, need resolve.Need, in resolve.Inputs, parent bool, fallbackWorkerID string) (resolve.Resolved, error) {
	if parent {
		in.WorkerID = ""
	}
	got, err := resolve.Resolve(ctx, deps, need, in)
	if err != nil && parent && fallbackWorkerID != "" && errors.Is(err, resolve.ErrTabNotLocatable) {
		in.WorkerID = fallbackWorkerID
		return resolve.Resolve(ctx, deps, need, in)
	}
	return got, err
}

// resolveTab resolves the tab target input of kind and derives what need
// asks for. An empty input selects the caller's own tab. The command parser
// rejects explicit blank targets, so empty input here means an omitted target.
//
// When kind accepts an agent and input is "parent", it resolves the calling
// agent's parent_agent_id or spawned_by_agent_id.
//
// When the command declares a scoping --workspace flag (not a destination
// flag like `tab move --workspace`), tab listings are narrowed to that
// workspace and every resolved target — including explicit IDs, "self", and
// "parent" — is verified to belong to that workspace.
func (s *session) resolveTab(kind resolve.Kind, input string, need resolve.Need) (tabTarget, error) {
	if input == "" {
		input = resolve.SelfTarget
	}
	listing := s.listing()
	var scopedWS string
	if s.hasTargetWorkspaceScope() {
		ws, err := s.resolveExistingWorkspace(stringFlag(s.inv, "workspace"))
		if err != nil {
			return tabTarget{}, err
		}
		scopedWS = ws.ID
		listing.Tabs = func(ctx context.Context) ([]*leapmuxv1.WorkspaceTab, error) {
			tabs, err := listTabsInWorkspaces(ctx, s.c, []string{ws.ID})
			if err != nil {
				return nil, err
			}
			s.cacheLocatedTabs(tabs)
			return tabs, nil
		}
		listing.TabsByIDPrefix = func(ctx context.Context, idPrefix string) ([]*leapmuxv1.WorkspaceTab, error) {
			return s.listTabsByIDPrefix(ctx, []string{ws.ID}, idPrefix)
		}
	}
	t, err := resolve.Canonical(s.ctx, listing, kind, input)
	if err != nil {
		return tabTarget{}, err
	}
	if t.Tab != nil {
		s.cacheLocatedTab(t.ID, t.Tab)
	}
	need.TabID = true
	if scopedWS != "" {
		need.Want.WorkspaceID = true
	}
	fixedType := kind.TabType()
	if t.Parent && fixedType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
		fixedType = leapmuxv1.TabType_TAB_TYPE_AGENT
	}
	workerID := t.WorkerID
	if workerID == "" {
		workerID = strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	}
	got, err := resolveTabInputs(s.ctx, s.deps(), need, resolve.Inputs{
		TabID:         t.ID,
		ExplicitTabID: !t.Self && !t.Parent,
		WorkerID:      workerID,
		FixedTabType:  fixedType,
		TabType:       t.TabType,
	}, t.Parent, workerID)
	if err != nil {
		return tabTarget{}, err
	}
	if err := verifyTabInWorkspace(got.TabID, got.WorkspaceID, scopedWS); err != nil {
		return tabTarget{}, err
	}
	return tabTarget{
		ID:          got.TabID,
		Type:        got.TabType,
		WorkerID:    got.WorkerID,
		WorkspaceID: got.WorkspaceID,
		TileID:      got.TileID,
		Self:        t.Self,
		Row:         got.Tab,
	}, nil
}

// targetWorkspaceFlagAnnotation marks --workspace flags that narrow target
// lookup, distinguishing them from destination, creation, or listing filters.
const targetWorkspaceFlagAnnotation = "leapmux_target_workspace_scope"

// hasTargetWorkspaceScope reports whether the command supplied a target-scoping
// --workspace flag (annotated by addTargetWorkspaceFlag or
// addTargetWorkspaceFlagWithUsage).
func (s *session) hasTargetWorkspaceScope() bool {
	if s.inv == nil || s.inv.Command == nil || !s.inv.Changed("workspace") {
		return false
	}
	flag := s.inv.Command.Flag("workspace")
	if flag == nil {
		return false
	}
	vals := flag.Annotations[targetWorkspaceFlagAnnotation]
	return len(vals) > 0 && vals[0] == "true"
}

// addTargetWorkspaceFlag registers the optional --workspace target-scope flag
// on a tab, agent, or terminal command so bare titles and prefixes can be
// narrowed to one workspace.
func addTargetWorkspaceFlag(fs *pflag.FlagSet) {
	addTargetWorkspaceFlagWithUsage(fs, `narrow target lookup to this workspace (an id, a prefix, "title:<title>" or "self")`)
}

// addTargetWorkspaceFlagWithUsage registers a target-scoping --workspace flag
// with custom help text and marks it for hasTargetWorkspaceScope.
func addTargetWorkspaceFlagWithUsage(fs *pflag.FlagSet, usage string) {
	fs.String("workspace", "", usage)
	_ = fs.SetAnnotation("workspace", targetWorkspaceFlagAnnotation, []string{"true"})
}

// childrenTarget selects all direct child subagents of the calling agent on
// multi-agent commands.
const childrenTarget = "children"

// resolveSelfAgentIdentity resolves the calling agent's (tabID, workerID) from
// environment variables, falling back to local Worker IPC Whoami when absent.
func (s *session) resolveSelfAgentIdentity(listing resolve.Listing) (tabID, workerID string, err error) {
	tabID = listing.SelfTabID(resolve.KindAgent)
	workerID = strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	envTabID := strings.TrimSpace(os.Getenv(controlenv.TabIDVariable))
	envTabType, _ := resolve.ParseTabType(os.Getenv(controlenv.TabTypeVariable))
	explicitMismatch := envTabID != "" && envTabType != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && envTabType != leapmuxv1.TabType_TAB_TYPE_AGENT
	if !explicitMismatch && (tabID == "" || workerID == "") && listing.SelfIdentity != nil {
		info, idErr := listing.SelfIdentity(s.ctx)
		if idErr != nil {
			return "", "", idErr
		}
		info.TabID = strings.TrimSpace(info.TabID)
		info.WorkerID = strings.TrimSpace(info.WorkerID)
		if info.TabID != "" && info.TabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
			if tabID == "" {
				tabID = info.TabID
			}
			if workerID == "" {
				workerID = info.WorkerID
			}
		}
	}
	return tabID, workerID, nil
}

// resolveChildAgents resolves the "children" relational selector to the
// deduplicated union of direct virtual child subagents (parent_agent_id) on
// the calling Worker and open spawned peer agents (spawned_by_agent_id) in
// listing.Tabs (scoped to --workspace when set, otherwise across all workspaces).
func (s *session) resolveChildAgents(listing resolve.Listing) ([]tabTarget, error) {
	parentID, workerID, err := s.resolveSelfAgentIdentity(listing)
	if err != nil {
		return nil, err
	}
	if parentID == "" || workerID == "" {
		return nil, cli.Usagef(`"children" selects subagents of the calling agent, and this shell does not run inside a LeapMux agent tab`)
	}

	listTabs := listing.Tabs
	if listTabs == nil {
		listTabs = s.listAllTabs
	}

	var (
		resp    leapmuxv1.ListAgentsResponse
		tabs    []*leapmuxv1.WorkspaceTab
		tabsErr error
	)
	g, gctx := errgroup.WithContext(s.ctx)
	g.Go(func() error {
		return callInnerRPC(gctx, s.c, workerID, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{
			TabIds:             []string{parentID},
			IncludeDescendants: true,
			SpawnedByAgentIds:  []string{parentID},
		}, &resp)
	})
	g.Go(func() error {
		listed, err := listTabs(gctx)
		if err != nil {
			code := connect.CodeOf(err)
			if code == connect.CodePermissionDenied || code == connect.CodeUnimplemented {
				tabsErr = err
				return nil
			}
			return err
		}
		tabs = listed
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var out []tabTarget
	for _, a := range resp.GetAgents() {
		if a.GetParentAgentId() == parentID && !seen[a.GetId()] {
			seen[a.GetId()] = true
			out = append(out, tabTarget{
				ID:       a.GetId(),
				Type:     leapmuxv1.TabType_TAB_TYPE_AGENT,
				WorkerID: workerID,
			})
		}
	}

	if tabsErr == nil {
		openTabByID := map[string]*leapmuxv1.WorkspaceTab{}
		otherWorkerSet := map[string]struct{}{}
		for _, t := range filterTabsByType(tabs, leapmuxv1.TabType_TAB_TYPE_AGENT) {
			tid := t.GetTab().GetTabId()
			if tid == "" || tid == parentID || seen[tid] {
				continue
			}
			openTabByID[tid] = t
			if wk := t.GetWorkerId(); wk != "" && wk != workerID {
				otherWorkerSet[wk] = struct{}{}
			}
		}

		if len(openTabByID) > 0 {
			var spawned []tabTarget
			appendSpawned := func(agents []*leapmuxv1.AgentInfo) {
				for _, a := range agents {
					if a.GetParentAgentId() != "" || a.GetSpawnedByAgentId() != parentID {
						continue
					}
					aid := a.GetId()
					if aid == "" || aid == parentID || seen[aid] {
						continue
					}
					t, open := openTabByID[aid]
					if !open {
						continue
					}
					seen[aid] = true
					spawned = append(spawned, tabTarget{
						ID:          aid,
						Type:        leapmuxv1.TabType_TAB_TYPE_AGENT,
						WorkerID:    t.GetWorkerId(),
						WorkspaceID: t.GetWorkspaceId(),
						TileID:      t.GetTileId(),
						Row:         t,
					})
				}
			}

			// The calling Worker was already queried with SpawnedByAgentIds above.
			appendSpawned(resp.GetAgents())

			if len(otherWorkerSet) > 0 {
				otherWorkers := make([]string, 0, len(otherWorkerSet))
				for wk := range otherWorkerSet {
					otherWorkers = append(otherWorkers, wk)
				}
				slices.Sort(otherWorkers)

				otherResults := make([][]*leapmuxv1.AgentInfo, len(otherWorkers))
				var otherGroup errgroup.Group
				otherGroup.SetLimit(detailFanoutLimit)
				for i, wk := range otherWorkers {
					otherGroup.Go(func() error {
						var wkResp leapmuxv1.ListAgentsResponse
						if err := callInnerRPC(s.ctx, s.c, wk, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{
							SpawnedByAgentIds: []string{parentID},
						}, &wkResp); err != nil {
							return nil
						}
						otherResults[i] = wkResp.GetAgents()
						return nil
					})
				}
				_ = otherGroup.Wait()
				for _, agents := range otherResults {
					appendSpawned(agents)
				}
			}

			slices.SortFunc(spawned, func(a, b tabTarget) int {
				return strings.Compare(a.ID, b.ID)
			})
			out = append(out, spawned...)
		}
	}

	if len(out) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "agent %s has no child agents", parentID)
	}
	return out, nil
}

// variadicTabOptions tunes edge-case handling in resolveVariadicTabsWithOptions.
type variadicTabOptions struct {
	// SkipUnopenedChildren drops child subagents expanded from "children" that
	// have no CRDT tab placement on the Hub instead of failing resolution.
	SkipUnopenedChildren bool
}

// resolveVariadicTabs resolves a list of tab selectors of kind in order,
// deduplicating by tab ID while preserving first-seen order. When kind accepts
// an agent (KindAgent or KindTab), "children" (case-insensitive) expands to
// all direct child subagents of the calling agent. Workspace scope, ListTabs,
// and TabTitles are memoized across inputs, and uncached LocateTab calls run
// concurrently.
func (s *session) resolveVariadicTabs(kind resolve.Kind, inputs []string, need resolve.Need) ([]tabTarget, error) {
	return s.resolveVariadicTabsWithOptions(kind, inputs, need, variadicTabOptions{})
}

func (s *session) resolveVariadicTabsWithOptions(kind resolve.Kind, inputs []string, need resolve.Need, opts variadicTabOptions) ([]tabTarget, error) {
	need.TabID = true

	var (
		scopedWS     string
		workspaceIDs []string
	)
	if s.hasTargetWorkspaceScope() {
		ws, err := s.resolveExistingWorkspace(stringFlag(s.inv, "workspace"))
		if err != nil {
			return nil, err
		}
		scopedWS = ws.ID
		workspaceIDs = []string{ws.ID}
		need.Want.WorkspaceID = true
	}

	listing := s.listing()
	allowChildren := kind == resolve.KindAgent || kind == resolve.KindTab
	distinctListable := make(map[string]struct{}, len(inputs))
	for _, raw := range inputs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == resolve.SelfTarget || resolve.ExplicitID(kind, trimmed) != "" {
			continue
		}
		if allowChildren && (strings.EqualFold(trimmed, resolve.ParentTarget) || strings.EqualFold(trimmed, childrenTarget)) {
			continue
		}
		distinctListable[trimmed] = struct{}{}
	}
	var (
		tabsLoaded     bool
		cachedTabs     []*leapmuxv1.WorkspaceTab
		prefixCache    map[string][]*leapmuxv1.WorkspaceTab
		titlesLoaded   bool
		cachedTitles   map[string]string
		childrenLoaded bool
		cachedChildren []tabTarget
	)
	listing.Tabs = func(ctx context.Context) ([]*leapmuxv1.WorkspaceTab, error) {
		if tabsLoaded {
			return cachedTabs, nil
		}
		var (
			tabs []*leapmuxv1.WorkspaceTab
			err  error
		)
		if len(workspaceIDs) == 0 {
			tabs, err = s.listAllTabs(ctx)
		} else {
			tabs, err = listTabsInWorkspaces(ctx, s.c, workspaceIDs)
			if err == nil {
				s.cacheLocatedTabs(tabs)
			}
		}
		if err != nil {
			return nil, err
		}
		cachedTabs = tabs
		tabsLoaded = true
		return tabs, nil
	}
	if len(distinctListable) > 1 {
		// Multiple distinct targets share one cached ListTabs call instead of
		// issuing N sequential server-side id_prefix round trips.
		listing.TabsByIDPrefix = nil
	} else {
		listing.TabsByIDPrefix = func(ctx context.Context, idPrefix string) ([]*leapmuxv1.WorkspaceTab, error) {
			if tabsLoaded {
				return filterTabsByWorkspaceAndIDPrefix(cachedTabs, nil, idPrefix), nil
			}
			if cached, ok := prefixCache[idPrefix]; ok {
				return cached, nil
			}
			tabs, err := s.listTabsByIDPrefix(ctx, workspaceIDs, idPrefix)
			if err != nil {
				return nil, err
			}
			if prefixCache == nil {
				prefixCache = map[string][]*leapmuxv1.WorkspaceTab{}
			}
			prefixCache[idPrefix] = tabs
			return tabs, nil
		}
	}
	rawTitles := listing.TabTitles
	listing.TabTitles = func(ctx context.Context, tabs []*leapmuxv1.WorkspaceTab) map[string]string {
		if titlesLoaded {
			return cachedTitles
		}
		cachedTitles = rawTitles(ctx, tabs)
		titlesLoaded = true
		return cachedTitles
	}

	type pendingTarget struct {
		tabID         string
		explicitTabID bool
		workerID      string
		fixedTabType  leapmuxv1.TabType
		tabType       leapmuxv1.TabType
		self          bool
		parent        bool
		fromChildren  bool
	}

	envWorkerID := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	seen := make(map[string]struct{}, len(inputs))
	pending := make([]pendingTarget, 0, len(inputs))
	addPending := func(p pendingTarget) {
		if _, dup := seen[p.tabID]; dup {
			return
		}
		seen[p.tabID] = struct{}{}
		pending = append(pending, p)
	}

	for _, input := range inputs {
		if allowChildren && strings.EqualFold(strings.TrimSpace(input), childrenTarget) {
			if !childrenLoaded {
				children, err := s.resolveChildAgents(listing)
				if err != nil {
					return nil, err
				}
				cachedChildren = children
				childrenLoaded = true
			}
			for _, child := range cachedChildren {
				addPending(pendingTarget{
					tabID:         child.ID,
					explicitTabID: false,
					workerID:      child.WorkerID,
					fixedTabType:  leapmuxv1.TabType_TAB_TYPE_AGENT,
					tabType:       leapmuxv1.TabType_TAB_TYPE_AGENT,
					fromChildren:  true,
				})
			}
			continue
		}
		if input == "" {
			input = resolve.SelfTarget
		}
		t, err := resolve.Canonical(s.ctx, listing, kind, input)
		if err != nil {
			return nil, err
		}
		if t.Tab != nil {
			s.cacheLocatedTab(t.ID, t.Tab)
		}
		fixedType := kind.TabType()
		if t.Parent && fixedType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			fixedType = leapmuxv1.TabType_TAB_TYPE_AGENT
		}
		workerID := t.WorkerID
		if workerID == "" {
			workerID = envWorkerID
		}
		addPending(pendingTarget{
			tabID:         t.ID,
			explicitTabID: !t.Self && !t.Parent,
			workerID:      workerID,
			fixedTabType:  fixedType,
			tabType:       t.TabType,
			self:          t.Self,
			parent:        t.Parent,
		})
	}

	deps := s.deps()
	resolved := make([]tabTarget, len(pending))
	skipped := make([]bool, len(pending))
	g, gctx := errgroup.WithContext(s.ctx)
	g.SetLimit(detailFanoutLimit)
	for i, p := range pending {
		g.Go(func() error {
			got, err := resolveTabInputs(gctx, deps, need, resolve.Inputs{
				TabID:         p.tabID,
				ExplicitTabID: p.explicitTabID,
				WorkerID:      p.workerID,
				FixedTabType:  p.fixedTabType,
				TabType:       p.tabType,
			}, p.parent, p.workerID)
			if err != nil {
				if p.fromChildren && opts.SkipUnopenedChildren && errors.Is(err, resolve.ErrTabNotLocatable) {
					skipped[i] = true
					return nil
				}
				return err
			}
			if err := verifyTabInWorkspace(got.TabID, got.WorkspaceID, scopedWS); err != nil {
				return err
			}
			resolved[i] = tabTarget{
				ID:          got.TabID,
				Type:        got.TabType,
				WorkerID:    got.WorkerID,
				WorkspaceID: got.WorkspaceID,
				TileID:      got.TileID,
				Self:        p.self,
				Row:         got.Tab,
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	targets := make([]tabTarget, 0, len(resolved))
	for i, t := range resolved {
		if !skipped[i] {
			targets = append(targets, t)
		}
	}
	return targets, nil
}

// resolveOne resolves a target of a kind that is not a tab: a tile, a
// workspace or a worker. An empty input selects the caller's own.
func (s *session) resolveOne(kind resolve.Kind, input string) (resolve.Target, error) {
	if input == "" {
		input = resolve.SelfTarget
	}
	t, err := resolve.Canonical(s.ctx, s.listing(), kind, input)
	if err != nil {
		return resolve.Target{}, err
	}
	if t.Tab != nil {
		s.cacheLocatedTab(t.ID, t.Tab)
	}
	return t, nil
}

// resolveWorkspaceOrDefault resolves an optional workspace selector. When
// input is omitted outside a tab, it falls back to defaultWorkspaceID; inside
// a tab it resolves the calling tab's workspace. Explicit full IDs and "id:"
// selectors are verified to exist on the Hub.
func (s *session) resolveWorkspaceOrDefault(input string) (resolve.Target, error) {
	if strings.TrimSpace(input) == "" && s.selfTabID() == "" {
		def, err := s.defaultWorkspaceID()
		if err != nil {
			return resolve.Target{}, err
		}
		if def != "" {
			return resolve.Target{ID: def}, nil
		}
	}
	return s.resolveExistingWorkspace(input)
}

// workerFlag is the scope flag that selects a worker.
const workerFlag = "worker"

// addWorkerFlag registers --worker. The flag accepts every target form, and
// it defaults to the worker of the tab that runs the command.
func addWorkerFlag(fs *pflag.FlagSet) {
	fs.String(workerFlag, "", "Worker: "+workerSelectorForms)
	cli.SetEnvDefault(fs, workerFlag, controlenv.WorkerIDVariable)
}

// workerSelectorForms lists the target forms that --worker accepts.
const workerSelectorForms = `an id, a unique id prefix, "name:<name>", "ssh:<target>", or "self"`

// addWorkerFilterFlag registers the --worker of a command that reads every
// online Worker when the flag is absent, inside a tab also.
func addWorkerFilterFlag(fs *pflag.FlagSet) {
	fs.String(workerFlag, "", "read only this Worker (default: every online Worker): "+workerSelectorForms)
}

type workerTargetMode uint8

const (
	// workerTargetScope resolves the full precedence chain:
	// explicit flag/arg -> $LEAPMUX_SSH -> tab env -> context.json -> sole online Worker.
	workerTargetScope workerTargetMode = iota
	// workerTargetExplicitOrTab resolves explicit flag/arg, $LEAPMUX_SSH, or tab env,
	// returning ("", nil) when none of those sources identifies a worker.
	workerTargetExplicitOrTab
	// workerTargetFilter resolves an explicit --worker or --ssh filter, preserving
	// the historical behavior of treating an explicit empty `--worker ""` as "self".
	workerTargetFilter
	// workerTargetExplicitStrict requires an explicit --worker or --ssh flag
	// (never defaulting to tab env, $LEAPMUX_SSH, or context.json).
	workerTargetExplicitStrict
	// workerTargetCompletion resolves the full chain read-only (never bootstrapping SSH,
	// returning ("", nil) when an active SSH host is offline or unknown so completion
	// never leaks a local sole Worker).
	workerTargetCompletion
)

func (s *session) resolveWorkerTarget(mode workerTargetMode) (string, error) {
	return s.resolveWorkerTargetCtx(s.ctx, mode)
}

func (s *session) resolveCompletionWorkerFallback(ctx context.Context, intent workerTargetIntent) (string, error) {
	var (
		workersLoaded bool
		cachedWorkers []*leapmuxv1.Worker
		workersErr    error
	)
	loadWorkers := func(lctx context.Context) ([]*leapmuxv1.Worker, error) {
		if !workersLoaded {
			cachedWorkers, workersErr = listAllWorkers(lctx, s.c)
			workersLoaded = true
		}
		return cachedWorkers, workersErr
	}
	if intent.source == targetSourceContextWorker {
		listing := s.listing()
		listing.Workers = loadWorkers
		// completion falls back to loadWorkers when saved.Worker is stale,
		// so sharing loadWorkers avoids a second ListWorkers RPC.
		listing.WorkersByIDPrefix = nil
		if t, err := resolve.Canonical(ctx, listing, resolve.KindWorker, intent.value); err == nil {
			return t.ID, nil
		}
	}
	workers, err := loadWorkers(ctx)
	if err != nil {
		return "", err
	}
	var online []string
	for _, w := range workers {
		if w.GetOnline() {
			online = append(online, w.GetId())
		}
	}
	if len(online) == 1 {
		return online[0], nil
	}
	return "", nil
}

func (s *session) resolveWorkerTargetCtx(ctx context.Context, mode workerTargetMode) (string, error) {
	intent, err := s.effectiveTargetIntent()
	if err != nil {
		return "", err
	}
	switch mode {
	case workerTargetScope, workerTargetExplicitOrTab, workerTargetFilter, workerTargetExplicitStrict, workerTargetCompletion:
	default:
		return "", fmt.Errorf("unknown Worker target mode %d", mode)
	}

	resolveExplicitWorker := func(val string, allowEmptySelf bool) (string, error) {
		if strings.TrimSpace(val) == "" {
			if allowEmptySelf {
				val = resolve.SelfTarget
			} else {
				return "", cli.Usagef("--worker is empty")
			}
		}
		t, err := resolve.Canonical(ctx, s.listing(), resolve.KindWorker, val)
		if err != nil {
			return "", err
		}
		return t.ID, nil
	}

	resolveSsh := func(target string) (string, error) {
		if s.sshWorkerID != "" && (s.targetIntent.sshTarget() == "" || sameSshTarget(s.targetIntent.sshTarget(), target)) {
			return s.sshWorkerID, nil
		}
		if mode == workerTargetCompletion || s.completionReadOnly {
			var (
				viaRef     string
				viaChanged bool
			)
			if s.inv != nil {
				viaRef, viaChanged = explicitViaWorker(s.inv.Command)
			}
			wid, hostTarget, rErr := resolveSshWorkerReadOnlyForPeer(ctx, s.c, viaRef, viaChanged, target)
			if rErr != nil {
				return "", nil
			}
			s.cacheResolvedSsh(target, hostTarget, wid)
			return wid, nil
		}
		return s.resolveSshWorker(ctx, target)
	}

	resolveTabID := func(tabID string) (string, error) {
		tab, err := s.deps().LocateTab(ctx, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, tabID)
		if err == nil && tab.GetWorkerId() != "" {
			return tab.GetWorkerId(), nil
		}
		if err != nil && !errors.Is(err, resolve.ErrTabNotLocatable) {
			return "", err
		}
		return "", nil
	}

	// Stage 1: explicit --worker, positional <worker>, or --ssh target.
	switch intent.source {
	case targetSourceExplicitWorkerFlag, targetSourceExplicitWorkerArg:
		return resolveExplicitWorker(intent.value, mode == workerTargetFilter)
	case targetSourceExplicitSshFlag, targetSourceExplicitSshArg:
		return resolveSsh(intent.value)
	default:
	}

	// Stage 2: modes that resolve only explicit targets.
	switch mode {
	case workerTargetExplicitStrict:
		return "", cli.Usagef("no explicit --worker or --ssh target specified")
	case workerTargetFilter:
		if s.sshWorkerID != "" && s.targetIntent.isExplicit() {
			return s.sshWorkerID, nil
		}
		return s.workerScope()
	default:
	}

	// Stage 3: ambient $LEAPMUX_SSH and calling-tab environment.
	fromTabIDFallback := false
	switch intent.source {
	case targetSourceEnvSsh:
		return resolveSsh(intent.value)
	case targetSourceTabWorkerEnv:
		return intent.value, nil
	case targetSourceTabIDEnv:
		if wid, err := resolveTabID(intent.value); err != nil || wid != "" {
			return wid, err
		}
		if mode == workerTargetExplicitOrTab {
			return "", nil
		}
		intent = loadContextWorkerIntent()
		fromTabIDFallback = true
	default:
	}

	if mode == workerTargetExplicitOrTab {
		return "", nil
	}

	// Stage 4: context.json SSH / worker and sole-Worker fallback.
	if intent.source == targetSourceContextSsh {
		return resolveSsh(intent.value)
	}
	if mode == workerTargetCompletion {
		return s.resolveCompletionWorkerFallback(ctx, intent)
	}
	if intent.source == targetSourceContextWorker {
		return resolveExplicitWorker(intent.value, false)
	}
	if !fromTabIDFallback && s.sshWorkerID != "" {
		return s.sshWorkerID, nil
	}
	return s.autoSelectSoleWorker()
}

func (s *session) workerScopeCacheKey() string {
	if s.inv != nil && s.inv.Command != nil && s.inv.Changed(workerFlag) {
		return "flag:" + s.inv.Command.Flag(workerFlag).Value.String() + "|ssh:" + s.sshWorkerID
	}
	return "ssh:" + s.sshWorkerID +
		"|envssh:" + strings.TrimSpace(os.Getenv(sshEnvVariable)) +
		"|env:" + strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)) +
		"|tab:" + strings.TrimSpace(os.Getenv(controlenv.TabIDVariable))
}

// workerScope resolves the --worker flag of a command that runs on one
// worker. Resolution order when --worker is omitted:
//  1. Explicit --ssh or $LEAPMUX_SSH
//  2. $LEAPMUX_CONTROL_WORKER_ID (inside a LeapMux tab)
//  3. The Worker of $LEAPMUX_CONTROL_TAB_ID (when inside a tab without a worker id)
//  4. context.json's saved ssh host or worker
//  5. The sole online Worker on the account (when outside a tab)
func (s *session) workerScope() (string, error) {
	key := s.workerScopeCacheKey()
	cache := s.ensureLocatedCache()
	cache.mu.Lock()
	if cache.workerScopeCached && cache.workerScopeKey == key {
		id, err := cache.workerScopeID, cache.workerScopeErr
		cache.mu.Unlock()
		return id, err
	}
	cache.mu.Unlock()

	id, err := s.resolveWorkerTarget(workerTargetScope)
	if s.ctx == nil || s.ctx.Err() == nil {
		cache.mu.Lock()
		cache.workerScopeCached = true
		cache.workerScopeKey = key
		cache.workerScopeID = id
		cache.workerScopeErr = err
		cache.mu.Unlock()
	}
	return id, err
}

// autoSelectSoleWorker returns the only online Worker when outside a tab, or
// a clear usage error listing online Workers when 2+ are online.
// PermissionDenied from a narrow delegation bearer that cannot list workers
// falls back to the "no worker selected" usage prompt; every other Hub or
// transport error propagates directly.
func (s *session) autoSelectSoleWorker() (string, error) {
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return "", cli.Usagef("no Worker selected").
				WithHint("pass --worker <worker>, or run the command inside a LeapMux tab")
		}
		return "", err
	}
	var online []*leapmuxv1.Worker
	for _, w := range workers {
		if w.GetOnline() {
			online = append(online, w)
		}
	}
	switch len(online) {
	case 1:
		return online[0].GetId(), nil
	case 0:
		return "", cli.Usagef("no Worker selected").
			WithHint("pass --worker <worker>, or run the command inside a LeapMux tab")
	default:
		ids := make([]string, 0, len(online))
		for _, w := range online {
			ids = append(ids, w.GetId())
		}
		names := fetchWorkerNames(s.ctx, s.c, ids)
		labels := make([]string, 0, len(online))
		for _, w := range online {
			if n := names[w.GetId()]; n != "" {
				labels = append(labels, n+" ("+cli.ShortID(w.GetId())+")")
			} else {
				labels = append(labels, cli.ShortID(w.GetId()))
			}
		}
		return "", cli.Usagef("no Worker selected (%d Workers online: %s)", len(online), strings.Join(labels, ", ")).
			WithHint("pass --worker <worker>, or save a default with \"leapmux context use --worker <worker>\"")
	}
}

// sectionIndex groups ranked workspaces by their visible sidebar panel.
// A nil receiver reports every workspace as unassigned and active.
type sectionIndex struct {
	workspaceCounts  map[string]int
	workspaceSection map[string]*leapmuxv1.Section
}

func indexSections(list *leapmuxv1.ListSectionsResponse) *sectionIndex {
	idx := &sectionIndex{
		workspaceCounts:  make(map[string]int, len(list.GetSections())),
		workspaceSection: make(map[string]*leapmuxv1.Section, len(list.GetItems())),
	}
	byID := make(map[string]*leapmuxv1.Section, len(list.GetSections())+1)
	for _, sec := range list.GetSections() {
		byID[sec.GetId()] = sec
		// An empty section ID places the workspace in Workspaces.
		if sec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS {
			byID[""] = sec
		}
	}
	for _, item := range list.GetItems() {
		if sec := byID[item.GetSectionId()]; sec != nil {
			idx.workspaceSection[item.GetWorkspaceId()] = sec
			idx.workspaceCounts[sec.GetId()]++
		}
	}
	return idx
}

func (idx *sectionIndex) sectionOf(wsID string) *leapmuxv1.Section {
	if idx == nil {
		return nil
	}
	return idx.workspaceSection[wsID]
}

func (idx *sectionIndex) isArchived(wsID string) bool {
	sec := idx.sectionOf(wsID)
	return sec != nil && sec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED
}

func (idx *sectionIndex) archiveState(wsID string) leapmuxv1.WorkspaceArchiveState {
	if idx.isArchived(wsID) {
		return leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	}
	return leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
}

// loadSectionIndex fetches sidebar sections from the Hub and indexes them.
func (s *session) loadSectionIndex() (*sectionIndex, error) {
	var resp leapmuxv1.ListSectionsResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.SectionServiceListSectionsProcedure, &leapmuxv1.ListSectionsRequest{}, &resp); err != nil {
		return nil, err
	}
	return indexSections(&resp), nil
}

// loadArchivedSectionIndex loads sidebar sections to classify archived
// workspaces. It tolerates PermissionDenied from a narrow delegation bearer
// that can list workspaces without reading sidebar sections, and propagates
// every other failure (such as Unavailable or Unauthenticated).
func (s *session) loadArchivedSectionIndex() (*sectionIndex, error) {
	idx, err := s.loadSectionIndex()
	if err != nil {
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return &sectionIndex{}, nil
		}
		return nil, err
	}
	return idx, nil
}

// defaultWorkspaceID resolves a default workspace outside a LeapMux tab:
// context.json's workspace, else the sole active (non-archived) workspace on
// the account. Returns "" if no unique default applies.
func (s *session) defaultWorkspaceID() (string, error) {
	if s.ephemeral && s.ephemeralWorkspaceID != "" {
		return s.ephemeralWorkspaceID, nil
	}
	if ctxCfg, err := control.LoadContext(); err == nil && ctxCfg.Workspace != "" {
		ws, err := s.resolveExistingWorkspace(ctxCfg.Workspace)
		if err != nil {
			return "", err
		}
		return ws.ID, nil
	}
	var resp leapmuxv1.ListWorkspacesResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, &leapmuxv1.ListWorkspacesRequest{}, &resp); err != nil {
		return "", err
	}
	sections, err := s.loadArchivedSectionIndex()
	if err != nil {
		return "", err
	}
	var active []*leapmuxv1.Workspace
	for _, w := range resp.GetWorkspaces() {
		if !sections.isArchived(w.GetId()) {
			active = append(active, w)
		}
	}
	if len(active) == 1 {
		return active[0].GetId(), nil
	}
	return "", nil
}

// stringFlag returns the value of the flag name.
func stringFlag(inv *cli.Invocation, name string) string {
	return inv.Command.Flag(name).Value.String()
}

// boolFlag returns the value of the boolean flag name.
func boolFlag(inv *cli.Invocation, name string) bool {
	return inv.Command.Flag(name).Value.String() == "true"
}

// floatFlag reads a floating-point flag and rejects NaN or Inf values.
func floatFlag(inv *cli.Invocation, name string) (float64, error) {
	v, err := inv.Command.Flags().GetFloat64(name)
	if err != nil {
		return 0, cli.Wrap(cli.CodeUsage, err, "read --"+name)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, cli.Usagef("--%s must be a finite number", name)
	}
	return v, nil
}
