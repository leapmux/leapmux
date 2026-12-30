package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// memoryIncorporationRetention is how long a task of the user counts. An agent that reports a
// passage later still can, and the user then decides about a confirmed entry.
const memoryIncorporationRetention = 30 * 24 * time.Hour

// handleGetMemoryIncorporationPrompt returns the task that moves entries into the AGENTS.md of their
// repository. A task of the user is stored, because an entry of it can go without a question.
func (svc *Service) handleGetMemoryIncorporationPrompt(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetMemoryIncorporationPromptRequest, sender channel.ResponseWriter) {
	const what = "prepare the task for AGENTS.md"
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	if m.store.NeverHadCopy() {
		sendMemoryError(sender, what, accountstore.ErrWaitsForCopy)
		return
	}
	if !m.Enabled() {
		// The agent of the task could not report anything.
		sendMemoryError(sender, what, memory.ErrOff)
		return
	}
	folder, err := svc.memoryFolder(&leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: r.GetWorkingDir()}})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	keys, err := repoidentity.Keys(ctx, gitutil.RepositorySource, folder)
	if err != nil {
		sendMemoryError(sender, what, repositoryRefusal(err))
		return
	}
	if len(keys) == 0 {
		sendMemoryError(sender, what, errNoRepository)
		return
	}
	resp := &leapmuxv1.GetMemoryIncorporationPromptResponse{}
	if len(caller.Agents) == 0 {
		resp.TaskId = id.Generate()
	}
	prompt, entryIDs, err := m.IncorporationPrompt(keys, r.GetEntryIds(), resp.GetTaskId())
	if err == nil && resp.GetTaskId() != "" {
		err = svc.storeMemoryIncorporation(ctx, resp.GetTaskId(), entryIDs)
	}
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	resp.Prompt = prompt
	sendProtoResponse(sender, resp)
}

func (svc *Service) storeMemoryIncorporation(ctx context.Context, taskID string, entryIDs []string) error {
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return errors.New("this machine has no owner")
	}
	now := sqltime.NewSQLiteTime(svc.Clock.Now())
	return svc.inTransaction(ctx, func(tx *sql.Tx) error {
		queries := svc.Queries.WithTx(tx)
		for _, entryID := range entryIDs {
			if err := queries.AddMemoryIncorporation(ctx, db.AddMemoryIncorporationParams{TaskID: taskID, OwnerUserID: owner, EntryID: entryID, CreatedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
}

// startedByUser reports whether the user started a task on this Worker for an entry.
func (svc *Service) startedByUser(ctx context.Context, taskID, entryID string) bool {
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return false
	}
	found, err := svc.Queries.HasMemoryIncorporation(ctx, db.HasMemoryIncorporationParams{TaskID: taskID, OwnerUserID: owner, EntryID: entryID})
	return err == nil && found
}
