package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

const automationsDomain = leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AUTOMATIONS

// sentLevels has the last level of each Automation that the open private streams got. The engine asks for a publication
// after each look of a check, and most looks change nothing, so a level goes out only when it says something new.
//
// A new stream starts with the present levels, and it can get a newer one than the others. So its snapshot forgets
// everything here before it reads (see AutomationEngine.levelsForSnapshot).
type sentLevels struct {
	mu     sync.Mutex
	levels map[string]*leapmuxv1.Automation
}

func (s *sentLevels) forget(automationID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.levels, automationID)
}

func (s *sentLevels) forgetAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.levels)
}

// isNews reports whether the streams must get a level, and remembers it then.
func (s *sentLevels) isNews(level *leapmuxv1.Automation) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sent := s.levels[level.GetAutomationId()]; sent != nil && saysTheSame(sent, level) {
		return false
	}
	if s.levels == nil {
		s.levels = make(map[string]*leapmuxv1.Automation)
	}
	s.levels[level.GetAutomationId()] = level
	return true
}

// saysTheSame reports whether a level tells a client nothing that it does not know from the one that it got. A client
// calculates the later looks of a check from the look that it knows (see AutomationEventState.next_due_at).
func saysTheSame(sent, level *leapmuxv1.Automation) bool {
	if len(sent.GetEvents()) != len(level.GetEvents()) {
		return false
	}
	compared := level
	for i, known := range sent.GetEvents() {
		event := level.GetEvents()[i]
		if proto.Equal(known.GetNextDueAt(), event.GetNextDueAt()) || !isLaterLook(known, event) {
			continue
		}
		if compared == level {
			compared = proto.CloneOf(level)
		}
		compared.Events[i].NextDueAt = known.GetNextDueAt()
	}
	return proto.Equal(sent, compared)
}

// isLaterLook reports whether the next look of a check is the known one plus whole intervals.
func isLaterLook(known, event *leapmuxv1.AutomationEventState) bool {
	interval := time.Duration(event.GetCheck().GetIntervalSeconds()) * time.Second
	if interval == 0 || known.GetNextDueAt() == nil || event.GetNextDueAt() == nil {
		return false
	}
	passed := event.GetNextDueAt().AsTime().Sub(known.GetNextDueAt().AsTime())
	return passed > 0 && passed%interval == 0
}

// levelsForSnapshot returns the levels with which a new private stream starts. The caller took the versions of the domain
// before, so the stream gets each later level also, although it can be older than the one here.
func (e *AutomationEngine) levelsForSnapshot(ctx context.Context) ([]*leapmuxv1.Automation, error) {
	e.sent.forgetAll()
	return e.allLevels(ctx)
}

// publishAutomation sends the level of an Automation to the open private streams when it says something new. The engine
// calls it after each commit that can change it.
func (svc *Service) publishAutomation(automationID string) {
	e, owner := svc.automations, svc.RegisteredBy()
	if !svc.PrivateEvents.HasSubscribers(owner) {
		e.sent.forget(automationID)
		return
	}
	// The lock covers the read, so of two publications the later one has the newer state.
	defer svc.PrivateEvents.LockEntityPublish(automationsDomain, automationID)()
	row, err := svc.shownAutomation(e.ctx, svc.Queries, automationID)
	if errors.Is(err, errAutomationGone) {
		e.sent.forget(automationID)
		svc.PrivateEvents.PublishState(owner, &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRemoved{
			AutomationRemoved: &leapmuxv1.AutomationRemoved{AutomationId: automationID},
		}})
		return
	}
	var level *leapmuxv1.Automation
	if err == nil {
		level, err = e.level(e.ctx, &row)
	}
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("read an Automation for the open apps failed", "automation_id", automationID, "error", err)
		}
		return
	}
	if e.sent.isNews(level) {
		svc.PrivateEvents.PublishState(owner, automationUpdate(level))
	}
}

func automationUpdate(level *leapmuxv1.Automation) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_Automation{Automation: level}}
}

// publishAutomationRuns lets the apps read an open list of runs again.
func (svc *Service) publishAutomationRuns(automationID string) {
	svc.PrivateEvents.PublishState(svc.RegisteredBy(), &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRunsChanged{
		AutomationRunsChanged: &leapmuxv1.AutomationRunsChanged{AutomationId: automationID},
	}})
}

// notice tells `leapmux events` that something happened to an Automation. runID is a line of its list, or "". Nobody gets
// the notice later.
func (e *AutomationEngine) notice(kind leapmuxv1.AutomationNoticeKind, automationID, eventID, runID string) {
	svc, owner := e.svc, e.svc.RegisteredBy()
	if !svc.PrivateEvents.HasSubscribers(owner) {
		return
	}
	notice := &leapmuxv1.AutomationNotice{Kind: kind, AutomationId: automationID, EventId: eventID}
	_, spec, err := svc.automationOf(e.ctx, automationID)
	if err == nil && runID != "" {
		var line []*leapmuxv1.AutomationRun
		run, readErr := svc.Queries.GetAutomationRun(e.ctx, runID)
		if err = readErr; err == nil {
			if line, err = e.runsForClient(e.ctx, []db.AutomationRun{run}); err == nil {
				notice.Run, notice.EventId = line[0], run.EventID
			}
		}
	}
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("read an Automation for a notice failed", "automation_id", automationID, "run_id", runID, "error", err)
		}
		return
	}
	notice.AutomationName = spec.GetName()
	svc.PrivateEvents.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AutomationNotice{AutomationNotice: notice}})
}

func (e *AutomationEngine) noticeRun(kind leapmuxv1.AutomationNoticeKind, automationID, runID string) {
	e.notice(kind, automationID, "", runID)
}

// folderRepositories remembers the repository of each folder of an Automation. A level needs it, and Git is too slow for
// each publication.
type folderRepositories struct {
	mu      sync.Mutex
	folders map[string]*folderRepository
}

type folderRepository struct {
	key string
	// waiting has the Automations whose level needs the key, while Git looks for it.
	waiting []string
	known   bool
}

// repositoryKeyOf returns the key of the repository that holds the folder of a launch, or "" without one. The first time,
// it returns "" and asks Git in the background. The level then comes once more when there is a repository.
func (e *AutomationEngine) repositoryKeyOf(automationID string, launch *leapmuxv1.AgentLaunch) string {
	if launch.GetScratch() || launch.GetWorkingDir() == "" {
		return ""
	}
	dir, err := e.svc.commandFolder(launch)
	if err != nil {
		return ""
	}
	r := &e.repositories
	r.mu.Lock()
	defer r.mu.Unlock()
	folder := r.folders[dir]
	if folder == nil {
		if r.folders == nil {
			r.folders = make(map[string]*folderRepository)
		}
		folder = &folderRepository{}
		r.folders[dir] = folder
		if !e.start(func() { e.findRepository(dir, folder) }) {
			delete(r.folders, dir)
			return ""
		}
	}
	if !folder.known && !slices.Contains(folder.waiting, automationID) {
		folder.waiting = append(folder.waiting, automationID)
	}
	return folder.key
}

func (e *AutomationEngine) findRepository(dir string, folder *folderRepository) {
	ctx, cancel := context.WithTimeout(e.ctx, gitReadTimeout)
	defer cancel()
	key := gitutil.ReadRemoteIdentity(ctx, dir).RepositoryKey
	r := &e.repositories
	r.mu.Lock()
	folder.key, folder.known = key, true
	waiting := folder.waiting
	folder.waiting = nil
	r.mu.Unlock()
	if key == "" {
		return
	}
	for _, automationID := range waiting {
		e.changed(automationID)
	}
}

// forgetRepository lets the next level ask Git again. A save calls it, because the user can have changed the remote.
func (e *AutomationEngine) forgetRepository(launch *leapmuxv1.AgentLaunch) {
	if dir, err := e.svc.commandFolder(launch); err == nil {
		e.repositories.mu.Lock()
		defer e.repositories.mu.Unlock()
		delete(e.repositories.folders, dir)
	}
}
