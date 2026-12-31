package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	agentCommandsDiskCacheTTL        = 10 * time.Second
	agentCommandsDiskCacheMaxEntries = 256
	agentCommandsLastSessionMax      = 128
	agentCommandsSessionlessTimeout  = 2 * time.Second
)

type liveAgentCommandsSnapshot struct {
	provider leapmuxv1.AgentProvider
	plugin   agent.Provider
	commands []agent.CommandEntry
	names    []string
	revision uint64
}

type lastSessionCommandKey struct {
	provider   leapmuxv1.AgentProvider
	workingDir string
}

type diskRootCacheKey struct {
	dir                string
	source             leapmuxv1.AgentCommandSource
	sourceLabel        string
	kind               leapmuxv1.AgentCommandKind
	flatMarkdown       bool
	maxDepth           int
	namespacePrefix    string
	namespaceSeparator string
	repoRoot           string
}

type diskRootCacheEntry struct {
	key        diskRootCacheKey
	entries    []skills.DiscoveredEntry
	scannedAt  time.Time
	dirModTime time.Time
	exists     bool
	lastUsedAt time.Time
}

type agentCommandsStore struct {
	clock quartz.Clock

	// liveSnapshots stores immutable per-agent live command snapshots for
	// lock-free steering gates and fast command-name lookups.
	liveSnapshots sync.Map // agentID -> *liveAgentCommandsSnapshot

	revision atomic.Uint64

	diskMu    sync.Mutex
	diskCache map[diskRootCacheKey]*diskRootCacheEntry

	lastSessionMu    sync.RWMutex
	lastSession      map[lastSessionCommandKey][]agent.CommandEntry
	lastSessionOrder []lastSessionCommandKey
}

func newAgentCommandsStore(clock quartz.Clock) *agentCommandsStore {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &agentCommandsStore{
		clock:       clock,
		diskCache:   make(map[diskRootCacheKey]*diskRootCacheEntry),
		lastSession: make(map[lastSessionCommandKey][]agent.CommandEntry),
	}
}

func (c *agentCommandsStore) nextRevision() uint64 {
	return c.revision.Add(1)
}

func (c *agentCommandsStore) noteProvider(agentID string, provider leapmuxv1.AgentProvider, plugin agent.Provider) {
	if agentID == "" || plugin == nil {
		return
	}
	if existing, ok := c.liveSnapshots.Load(agentID); ok {
		snap := existing.(*liveAgentCommandsSnapshot)
		if snap.provider == provider && snap.plugin != nil {
			return
		}
	}
	c.liveSnapshots.Store(agentID, &liveAgentCommandsSnapshot{
		provider: provider,
		plugin:   plugin,
	})
}

func (c *agentCommandsStore) updateLive(agentID string, provider leapmuxv1.AgentProvider, plugin agent.Provider, commands []agent.CommandEntry) uint64 {
	rev := c.nextRevision()
	cloned := agent.CloneCommands(commands)
	c.liveSnapshots.Store(agentID, &liveAgentCommandsSnapshot{
		provider: provider,
		plugin:   plugin,
		commands: cloned,
		names:    agent.CommandNames(cloned),
		revision: rev,
	})
	return rev
}

func (c *agentCommandsStore) liveSnapshot(agentID string) *liveAgentCommandsSnapshot {
	if agentID == "" {
		return nil
	}
	v, ok := c.liveSnapshots.Load(agentID)
	if !ok {
		return nil
	}
	return v.(*liveAgentCommandsSnapshot)
}

func (c *agentCommandsStore) recordLastSession(provider leapmuxv1.AgentProvider, workingDir string, commands []agent.CommandEntry) {
	if len(commands) == 0 {
		return
	}
	key := lastSessionCommandKey{provider: provider, workingDir: workingDir}
	cloned := agent.CloneCommands(commands)
	c.lastSessionMu.Lock()
	defer c.lastSessionMu.Unlock()
	if _, exists := c.lastSession[key]; !exists {
		if len(c.lastSessionOrder) >= agentCommandsLastSessionMax {
			evict := c.lastSessionOrder[0]
			c.lastSessionOrder = c.lastSessionOrder[1:]
			delete(c.lastSession, evict)
		}
		c.lastSessionOrder = append(c.lastSessionOrder, key)
	}
	c.lastSession[key] = cloned
}

func (c *agentCommandsStore) getLastSession(provider leapmuxv1.AgentProvider, workingDir string) ([]agent.CommandEntry, bool) {
	key := lastSessionCommandKey{provider: provider, workingDir: workingDir}
	c.lastSessionMu.RLock()
	entries, ok := c.lastSession[key]
	c.lastSessionMu.RUnlock()
	if !ok {
		return nil, false
	}
	return agent.CloneCommands(entries), true
}

func (c *agentCommandsStore) invalidateDiskCache() {
	c.diskMu.Lock()
	clear(c.diskCache)
	c.diskMu.Unlock()
}

func (c *agentCommandsStore) scanRoots(ctx context.Context, roots []skills.ScanRoot, forceRefresh bool) []skills.DiscoveredEntry {
	if len(roots) == 0 {
		return nil
	}
	now := c.clock.Now()
	var out []skills.DiscoveredEntry
	seenPaths := make(map[string]struct{})

	for _, root := range roots {
		dir := strings.TrimSpace(root.Dir)
		if dir == "" {
			continue
		}
		key := diskRootCacheKey{
			dir:                dir,
			source:             root.Source,
			sourceLabel:        root.SourceLabel,
			kind:               root.Kind,
			flatMarkdown:       root.FlatMarkdown,
			maxDepth:           root.MaxDepth,
			namespacePrefix:    root.NamespacePrefix,
			namespaceSeparator: root.NamespaceSeparator,
			repoRoot:           root.RepoRoot,
		}
		info, statErr := os.Stat(dir)
		exists := statErr == nil && info.IsDir()
		var modTime time.Time
		if exists {
			modTime = info.ModTime()
		}

		var entries []skills.DiscoveredEntry
		var hit bool
		if !forceRefresh {
			c.diskMu.Lock()
			if cached, ok := c.diskCache[key]; ok {
				if now.Sub(cached.scannedAt) < agentCommandsDiskCacheTTL &&
					cached.exists == exists &&
					(!exists || cached.dirModTime.Equal(modTime)) {
					cached.lastUsedAt = now
					entries = cached.entries
					hit = true
				}
			}
			c.diskMu.Unlock()
		}

		if !hit {
			if exists {
				discovered, err := skills.DiscoverEntries(ctx, skills.ScanConfig{
					Roots: []skills.ScanRoot{root},
				})
				if err != nil {
					slog.Warn("discover agent commands on disk failed", "dir", dir, "error", err)
				}
				entries = discovered
			}
			c.diskMu.Lock()
			if len(c.diskCache) >= agentCommandsDiskCacheMaxEntries {
				c.evictOldestDiskEntryLocked()
			}
			c.diskCache[key] = &diskRootCacheEntry{
				key:        key,
				entries:    entries,
				scannedAt:  now,
				dirModTime: modTime,
				exists:     exists,
				lastUsedAt: now,
			}
			c.diskMu.Unlock()
		}

		for _, entry := range entries {
			if entry.SourcePath != "" {
				if _, dup := seenPaths[entry.SourcePath]; dup {
					continue
				}
				seenPaths[entry.SourcePath] = struct{}{}
			}
			out = append(out, entry)
		}
	}
	return out
}

func (c *agentCommandsStore) evictOldestDiskEntryLocked() {
	var oldestKey diskRootCacheKey
	var oldestTime time.Time
	first := true
	for k, v := range c.diskCache {
		if first || v.lastUsedAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastUsedAt
			first = false
		}
	}
	if !first {
		delete(c.diskCache, oldestKey)
	}
}

func registerAgentCommandsHandler(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(
		d.withMetadataOnlyPayloadLogs(),
		leapmuxv1connect.WorkerAgentServiceListAgentCommandsProcedure,
		dispatchTracked,
		svc.handleListAgentCommands,
	)
}

func (svc *Service) noteAgentCommandProvider(agentID string, provider leapmuxv1.AgentProvider) {
	if svc.commands == nil {
		return
	}
	p := agent.ProviderOrDefault(provider)
	svc.commands.noteProvider(agentID, p, svc.Agents.Registry().Plugin(p))
}

func (svc *Service) handleCommandsChanged(agentID string, provider leapmuxv1.AgentProvider, commands []agent.CommandEntry) {
	if svc.commands == nil {
		return
	}
	p := agent.ProviderOrDefault(provider)
	plugin := svc.Agents.Registry().Plugin(p)
	rev := svc.commands.updateLive(agentID, p, plugin, commands)
	if len(commands) > 0 && svc.Queries != nil {
		if row, err := svc.Queries.GetAgentByID(bgCtx(), agentID); err == nil {
			svc.commands.recordLastSession(p, row.WorkingDir, commands)
		}
	}
	if owner := svc.RegisteredBy(); svc.PrivateEvents != nil && !owner.IsZero() {
		svc.PrivateEvents.PublishAgentCommandsRevision(owner, agentID, rev)
	}
}

func (svc *Service) invalidateAgentCommandsCache() {
	if svc.commands == nil {
		return
	}
	svc.commands.invalidateDiskCache()
}

func (svc *Service) nextAgentCommandsRevision() uint64 {
	if svc.commands == nil {
		return 1
	}
	return svc.commands.nextRevision()
}

// canSteerText is the lock-free steering gate wired into inputqueue.Store.
// It must never acquire locks held by callers of InputQueue or query SQLite.
func (svc *Service) canSteerText(agentID, text string) bool {
	if svc.commands != nil {
		if snap := svc.commands.liveSnapshot(agentID); snap != nil && snap.plugin != nil {
			return snap.plugin.CanSteerCommand(text, snap.commands)
		}
	}
	return agent.DefaultCanSteerCommand(text, nil)
}

// canSteerTextForProvider enforces CanSteerCommand inside agentInputQueueAdapter.Steer
// as defense in depth when the agent's provider is known from the DB row.
func (svc *Service) canSteerTextForProvider(agentID string, provider leapmuxv1.AgentProvider, text string) bool {
	p := agent.ProviderOrDefault(provider)
	plugin := svc.Agents.Registry().Plugin(p)
	var live []agent.CommandEntry
	if svc.commands != nil {
		if snap := svc.commands.liveSnapshot(agentID); snap != nil {
			live = snap.commands
		}
	}
	return plugin.CanSteerCommand(text, live)
}

// knownCommandNamesForAgent returns the known command names from the agent's
// live snapshot, last-session cache, or cached disk scan for command classification.
func (svc *Service) knownCommandNamesForAgent(ctx context.Context, agentID string, provider leapmuxv1.AgentProvider) []string {
	if svc.commands == nil {
		return nil
	}
	if snap := svc.commands.liveSnapshot(agentID); snap != nil && len(snap.names) > 0 {
		return snap.names
	}
	if svc.Queries == nil {
		return nil
	}
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	if err != nil {
		return nil
	}
	p := agent.ProviderOrDefault(provider)
	if last, ok := svc.commands.getLastSession(p, row.WorkingDir); ok && len(last) > 0 {
		return agent.CommandNames(last)
	}
	roots, _ := storedAgentDirectories(row)
	plugin := svc.Agents.Registry().Plugin(p)
	cfg := plugin.CommandDiscoveryConfig(ctx, agent.CommandDiscoveryQuery{
		WorkingDir:     row.WorkingDir,
		AdditionalDirs: roots.AdditionalDirs,
		HomeDir:        svc.HomeDir,
		Options:        parseOptions(row.Options),
		ShellPath:      svc.agentShell(),
		UseLoginShell:  svc.agentLoginShell(),
	})
	discovered := svc.commands.scanRoots(ctx, cfg.Roots, false)
	if len(discovered) == 0 && len(cfg.Builtins) == 0 {
		return nil
	}
	names := make([]string, 0, len(discovered)+len(cfg.Builtins))
	for _, b := range cfg.Builtins {
		if b.Name != "" {
			names = append(names, b.Name)
		}
		names = append(names, b.Aliases...)
	}
	for _, d := range discovered {
		if d.Name != "" {
			names = append(names, d.Name)
		}
		names = append(names, d.Aliases...)
	}
	return names
}

func (svc *Service) handleListAgentCommands(ctx context.Context, _ channel.Caller, req *leapmuxv1.ListAgentCommandsRequest, sender channel.ResponseWriter) {
	if req == nil || req.GetTarget() == nil {
		sendInvalidArgument(sender, "target is required")
		return
	}

	var (
		agentID        string
		isDraft        bool
		provider       leapmuxv1.AgentProvider
		workingDir     string
		additionalDirs []string
		options        = parseOptions("")
	)

	switch target := req.GetTarget().(type) {
	case *leapmuxv1.ListAgentCommandsRequest_AgentId:
		agentID = strings.TrimSpace(target.AgentId)
		if agentID == "" {
			sendInvalidArgument(sender, "agent_id is required")
			return
		}
		row, err := svc.Queries.GetAgentByID(ctx, agentID)
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "agent not found")
			return
		}
		if err != nil {
			sendInternalError(sender, "failed to load agent")
			return
		}
		if row.ClosedAt.Valid {
			sendProtoResponse(sender, &leapmuxv1.ListAgentCommandsResponse{
				Origin:          leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_PREDICTED,
				TriggerPrefixes: []string{"/"},
			})
			return
		}
		provider = agent.ProviderOrDefault(row.AgentProvider)
		workingDir = row.WorkingDir
		if dirs, dirErr := storedAgentDirectories(row); dirErr == nil {
			additionalDirs = dirs.AdditionalDirs
		}
		options = parseOptions(row.Options)

	case *leapmuxv1.ListAgentCommandsRequest_Draft:
		isDraft = true
		draft := target.Draft
		if draft == nil {
			sendInvalidArgument(sender, "draft target is required")
			return
		}
		provider = agent.ProviderOrDefault(draft.GetProvider())
		if rawWD := strings.TrimSpace(draft.GetWorkingDir()); rawWD != "" {
			resolved, err := validate.ResolveLiteralPath(rawWD, svc.HomeDir)
			if err != nil {
				sendInvalidArgument(sender, "invalid working_dir: "+err.Error())
				return
			}
			workingDir = pathutil.Canonicalize(resolved)
		}
		for _, rawAdd := range draft.GetAdditionalDirs() {
			trimmed := strings.TrimSpace(rawAdd)
			if trimmed == "" {
				continue
			}
			resolved, err := validate.ResolveLiteralPath(trimmed, svc.HomeDir)
			if err != nil {
				sendInvalidArgument(sender, "invalid additional_dir: "+err.Error())
				return
			}
			additionalDirs = append(additionalDirs, pathutil.Canonicalize(resolved))
		}
	default:
		sendInvalidArgument(sender, "target is required")
		return
	}

	plugin := svc.Agents.Registry().Plugin(provider)
	query := agent.CommandDiscoveryQuery{
		WorkingDir:     workingDir,
		AdditionalDirs: additionalDirs,
		HomeDir:        svc.HomeDir,
		Options:        options,
		ShellPath:      svc.agentShell(),
		UseLoginShell:  svc.agentLoginShell(),
	}
	cfg := plugin.CommandDiscoveryConfig(ctx, query)
	triggers := slices.Clone(cfg.TriggerPrefixes)
	if len(triggers) == 0 {
		triggers = []string{"/"}
	}

	discovered := svc.commands.scanRoots(ctx, cfg.Roots, req.GetForceRefresh())
	diskEntries := discoveredToCommandEntries(discovered, cfg)

	if !isDraft {
		svc.commands.noteProvider(agentID, provider, plugin)
		if running := svc.Agents.RunningAgent(agentID); running != nil {
			if catalog, ok := running.(agent.LiveCommandCatalog); ok {
				if liveCmds, ready, liveRev := catalog.LiveCommands(ctx); ready {
					merged := mergeLiveCommandsWithDisk(liveCmds, diskEntries, cfg.Builtins)
					svc.commands.updateLive(agentID, provider, plugin, merged)
					svc.commands.recordLastSession(provider, workingDir, merged)
					rev := liveRev
					if snap := svc.commands.liveSnapshot(agentID); snap != nil && snap.revision > rev {
						rev = snap.revision
					}
					sendProtoResponse(sender, buildListAgentCommandsResponse(merged, leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_LIVE, rev, triggers))
					return
				}
			}
		}

		// Stopped agent (or live agent whose catalog is not ready yet): prefer last-session cache.
		if lastCmds, ok := svc.commands.getLastSession(provider, workingDir); ok && len(lastCmds) > 0 {
			merged := mergeLiveCommandsWithDisk(lastCmds, diskEntries, cfg.Builtins)
			rev := svc.commands.revision.Load()
			sendProtoResponse(sender, buildListAgentCommandsResponse(merged, leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_LAST_SESSION, rev, triggers))
			return
		}
	}

	// Predicted catalog: disk entries + builtins, optionally enriched by SessionlessCommandProber.
	var probed []agent.CommandEntry
	if prober, ok := plugin.(agent.SessionlessCommandProber); ok {
		probeCtx, cancel := context.WithTimeout(ctx, agentCommandsSessionlessTimeout)
		entries, probedOK, err := prober.ProbeSessionlessCommands(probeCtx, query)
		cancel()
		if err == nil && probedOK && len(entries) > 0 {
			probed = entries
		}
	}

	merged := mergePredictedCommands(probed, diskEntries, cfg.Builtins)
	rev := svc.commands.revision.Load()
	sendProtoResponse(sender, buildListAgentCommandsResponse(merged, leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_PREDICTED, rev, triggers))
}

func discoveredToCommandEntries(discovered []skills.DiscoveredEntry, cfg agent.CommandDiscoveryConfig) []agent.CommandEntry {
	if len(discovered) == 0 {
		return nil
	}
	out := make([]agent.CommandEntry, 0, len(discovered))
	for _, d := range discovered {
		leading := "/" + d.Name + " "
		if cfg.LeadingFormat != nil {
			leading = cfg.LeadingFormat(d)
		}
		var inline string
		if cfg.InlineFormat != nil {
			inline = cfg.InlineFormat(d)
		}
		availability := leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE
		if cfg.AvailabilityFor != nil {
			availability = cfg.AvailabilityFor(d)
		}
		out = append(out, agent.CommandEntry{
			Name:          d.Name,
			Description:   d.Description,
			ArgumentHint:  d.ArgumentHint,
			Kind:          d.Kind,
			Source:        d.Source,
			SourceLabel:   d.SourceLabel,
			SourcePath:    d.SourcePath,
			Aliases:       slices.Clone(d.Aliases),
			LeadingText:   leading,
			InlineText:    inline,
			Availability:  availability,
			UserInvocable: d.UserInvocable,
		})
	}
	return out
}

func mergeLiveCommandsWithDisk(live, disk, builtins []agent.CommandEntry) []agent.CommandEntry {
	diskByName := make(map[string]agent.CommandEntry, len(disk))
	for _, d := range disk {
		if d.Name != "" {
			if _, exists := diskByName[d.Name]; !exists {
				diskByName[d.Name] = d
			}
		}
	}
	builtinByName := make(map[string]agent.CommandEntry, len(builtins))
	for _, b := range builtins {
		if b.Name != "" {
			builtinByName[b.Name] = b
		}
	}

	seen := make(map[string]struct{}, len(live)+len(builtins))
	out := make([]agent.CommandEntry, 0, len(live)+len(builtins))

	for _, raw := range live {
		entry := raw.Clone()
		if entry.Name == "" {
			continue
		}
		if _, dup := seen[entry.Name]; dup {
			continue
		}
		seen[entry.Name] = struct{}{}
		if d, ok := diskByName[entry.Name]; ok {
			enrichCommandEntry(&entry, d)
		}
		if b, ok := builtinByName[entry.Name]; ok {
			if b.FastPathBuiltin {
				entry.FastPathBuiltin = true
			}
			enrichCommandEntry(&entry, b)
		}
		out = append(out, entry)
	}

	// Ensure fast-path LeapMux built-ins (/clear, /compact) are always available
	// unless the live catalog already included them.
	for _, b := range builtins {
		if b.Name == "" || !b.FastPathBuiltin {
			continue
		}
		if _, exists := seen[b.Name]; exists {
			continue
		}
		seen[b.Name] = struct{}{}
		out = append(out, b.Clone())
	}

	return out
}

func mergePredictedCommands(probed, disk, builtins []agent.CommandEntry) []agent.CommandEntry {
	seen := make(map[string]struct{}, len(probed)+len(disk)+len(builtins))
	out := make([]agent.CommandEntry, 0, len(probed)+len(disk)+len(builtins))

	diskByName := make(map[string]agent.CommandEntry, len(disk))
	for _, d := range disk {
		if d.Name != "" {
			if _, exists := diskByName[d.Name]; !exists {
				diskByName[d.Name] = d
			}
		}
	}

	for _, p := range probed {
		entry := p.Clone()
		if entry.Name == "" {
			continue
		}
		if _, dup := seen[entry.Name]; dup {
			continue
		}
		seen[entry.Name] = struct{}{}
		if d, ok := diskByName[entry.Name]; ok {
			enrichCommandEntry(&entry, d)
		}
		out = append(out, entry)
	}

	for _, d := range disk {
		if d.Name == "" {
			continue
		}
		if _, dup := seen[d.Name]; dup {
			continue
		}
		seen[d.Name] = struct{}{}
		out = append(out, d.Clone())
	}

	for _, b := range builtins {
		if b.Name == "" {
			continue
		}
		if _, dup := seen[b.Name]; dup {
			continue
		}
		seen[b.Name] = struct{}{}
		out = append(out, b.Clone())
	}

	return out
}

func enrichCommandEntry(dst *agent.CommandEntry, meta agent.CommandEntry) {
	if dst.Description == "" {
		dst.Description = meta.Description
	}
	if dst.ArgumentHint == "" {
		dst.ArgumentHint = meta.ArgumentHint
	}
	if dst.Source == leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_UNSPECIFIED {
		dst.Source = meta.Source
	}
	if dst.SourceLabel == "" {
		dst.SourceLabel = meta.SourceLabel
	}
	if dst.SourcePath == "" {
		dst.SourcePath = meta.SourcePath
	}
	if dst.Kind == leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_UNSPECIFIED {
		dst.Kind = meta.Kind
	}
	if dst.LeadingText == "" {
		dst.LeadingText = meta.LeadingText
	}
	if dst.InlineText == "" {
		dst.InlineText = meta.InlineText
	}
	if len(dst.Aliases) == 0 && len(meta.Aliases) > 0 {
		dst.Aliases = slices.Clone(meta.Aliases)
	}
}

func buildListAgentCommandsResponse(entries []agent.CommandEntry, origin leapmuxv1.AgentCommandOrigin, revision uint64, triggers []string) *leapmuxv1.ListAgentCommandsResponse {
	commands := make([]*leapmuxv1.AgentCommand, 0, len(entries))
	for _, entry := range entries {
		commands = append(commands, entry.Proto())
	}
	return &leapmuxv1.ListAgentCommandsResponse{
		Commands:        commands,
		Origin:          origin,
		Revision:        revision,
		TriggerPrefixes: slices.Clone(triggers),
	}
}
