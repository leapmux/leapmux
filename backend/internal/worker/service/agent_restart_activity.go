package service

import (
	"context"
	"errors"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var errRestartActivity = errors.New("agent activity changed during inspection. Check the tab again")

type restartObservation struct {
	row      db.Agent
	target   agent.StopTarget
	sink     *agentOutputSink
	session  *nativeSessionFact
	snapshot *leapmuxv1.AgentRestartConfirmation
}

func (o *restartObservation) busy() bool {
	s := o.snapshot
	return s.TurnActive || s.BackgroundWork || s.OtherWork || s.PromptPending
}

func (h *OutputHandler) restartBackgroundWork(ctx context.Context, root string) (*bgTaskCache, bool, error) {
	cache := h.bgTaskCache(root)
	cache.Mu.Lock()
	defer cache.Mu.Unlock()
	if cache.seeded {
		return cache, false, nil
	}
	// The ordinary display loader also deletes surplus finished rows.
	entries, err := cache.ops.listWorkingEntries(ctx, h.queries, root)
	return cache, len(entries) > 0, err
}

type restartActivitySample struct {
	tree                        []string
	cache                       *bgTaskCache
	coldWorking, retainedPrompt bool
}

func (h *OutputHandler) sampleRestartActivity(ctx context.Context, root string) (restartActivitySample, error) {
	var sample restartActivitySample
	tree, err := h.queries.ListAgentTreeIDs(ctx, root)
	if err != nil {
		return sample, err
	}
	sample.tree = tree
	requests, err := h.controls.listByAgentIDs(ctx, h.queries, tree)
	if err != nil {
		return sample, err
	}
	for _, list := range requests {
		for _, record := range list {
			if record.NonBlocking {
				sample.retainedPrompt = true
			}
		}
	}
	sample.cache, sample.coldWorking, err = h.restartBackgroundWork(ctx, root)
	return sample, err
}

// restartActivity runs under transcript ownership. Never wait for a cache
// or activity lock here. Their holders can need the transcript lock.
func (h *OutputHandler) restartActivity(o *restartObservation, sample restartActivitySample, queueTurnActive bool, hasOpenSpans func() bool) error {
	root := o.row.ID
	cache := sample.cache
	if !cache.Mu.TryLock() {
		return errRestartActivity
	}
	defer cache.Mu.Unlock()
	if current, _ := h.bgtasks.Load(root); current != cache {
		return errRestartActivity
	}
	facts := o.snapshot
	facts.BackgroundWork = sample.coldWorking
	if cache.seeded {
		facts.BackgroundWork = backgroundTaskActivityFor(cache.Rows, "").working || cache.evictedActive.hasWorking()
	}
	value, exists := h.activity.Load(root)
	if !exists {
		return errRestartActivity
	}
	parent := value.(*agentActivity)
	retired := parent.childRetireGen.Load()
	children := h.treeChildIDs(root, nil)
	ids := append(slices.Clone(sample.tree), children...)
	ids = append(ids, root)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	entries := make(map[string]*agentActivity, len(ids))
	for _, id := range ids {
		if v, ok := h.activity.Load(id); ok {
			entry := v.(*agentActivity)
			if !entry.mu.TryLock() {
				return errRestartActivity
			}
			defer entry.mu.Unlock()
			entries[id] = entry
		}
	}
	if !h.controls.mu.TryRLock() {
		return errRestartActivity
	}
	defer h.controls.mu.RUnlock()
	unchanged := func() bool {
		if entries[root] != parent {
			return false
		}
		for _, id := range ids {
			current, found := h.activity.Load(id)
			if found != (entries[id] != nil) || found && current != entries[id] {
				return false
			}
		}
		current := h.treeChildIDs(root, nil)
		slices.Sort(current)
		return slices.Equal(children, current) && parent.childRetireGen.Load() == retired
	}
	slices.Sort(children)
	if !unchanged() {
		return errRestartActivity
	}
	facts.PromptPending = sample.retainedPrompt || h.controls.hasBlockingForRestartLocked(ids, o.sink)
	for id, entry := range entries {
		if entry.controlMutations != 0 || entry.rootAgentID != "" && entry.rootAgentID != root {
			return errRestartActivity
		}
		if entry.scope == nil && entry.turnActive {
			return errRestartActivity
		}
		if entry.scope != nil && entry.scope.publisher != o.sink && (id == root || entry.turnActive) {
			return errRestartActivity
		}
		if id == root {
			facts.TurnActive = entry.turnActive
			if entry.scope != nil {
				facts.TurnSequence = entry.scope.turnSequence
			}
		} else if entry.turnActive {
			facts.BackgroundWork = true
		}
		facts.PromptPending = facts.PromptPending || len(entry.pendingControl) > 0
		facts.OtherWork = facts.OtherWork || entry.wakeupPending
	}
	spans := hasOpenSpans()
	if !unchanged() {
		return errRestartActivity
	}
	facts.OtherWork = facts.OtherWork || spans || queueTurnActive && !facts.TurnActive
	return nil
}
