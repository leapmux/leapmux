package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/internal/worker/channel"
)

// maxRunningSideChatTurns limits the side chat turns that answer at the same time. A helper that still stops after its
// turn does not count, so a follow-up never waits for it.
const maxRunningSideChatTurns = 4

// The causes that end a run before its answer. sideChatOutcomeOf translates each one.
var (
	errSideChatStopped      = errors.New("the user stopped the side chat")
	errSideChatDeleted      = errors.New("the user deleted the side chat")
	errSideChatOwnerChanged = errors.New("the owner of the Worker changed")
	errSideChatShutdown     = errors.New("the Worker stops")
)

// sideChatRun is one running turn.
type sideChatRun struct {
	chatID string
	turnID string
	cancel context.CancelCauseFunc
	sink   *sideChatSink
	// planned are the options that the helper starts with. started are the ones that it reported, when they differ. Both
	// hold only what the user can choose.
	planned OptionMap
	started atomic.Pointer[OptionMap]
}

// options returns the choice behind the answer, as the card shows it.
func (r *sideChatRun) options() OptionMap {
	if started := r.started.Load(); started != nil {
		return *started
	}
	return r.planned
}

// sideChatWatcher waits for the changes of one side chat. It holds no text: each watch keeps its own
// offset, so a slow watch never blocks the run or another watch.
type sideChatWatcher struct {
	changed chan struct{}
	// stale means that a turn started or ended, or that the chat went away. The registry guards it.
	stale bool
}

// sideChatRegistry holds the running turns and the open watches. The database holds everything else.
// The zero value is ready.
type sideChatRegistry struct {
	mu       sync.Mutex
	runs     map[string]*sideChatRun // By chat ID, because a chat has at most one running turn.
	watchers map[string]map[*sideChatWatcher]struct{}
}

func (r *sideChatRegistry) admit(run *sideChatRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if running := r.runs[run.chatID]; running != nil {
		if running.turnID == run.turnID {
			// The first request with this ID did not store its turn yet. The client does not read this code
			// as a refusal, so its next attempt finds the stored turn.
			return &rpcStatusError{code: codes.Unavailable, message: "The Worker is still accepting this question. Try again."}
		}
		return &rpcStatusError{code: codes.FailedPrecondition, message: "This side chat is still answering."}
	}
	if len(r.runs) >= maxRunningSideChatTurns {
		return &rpcStatusError{code: codes.ResourceExhausted, message: "Too many side chats are answering. Try again when one finishes."}
	}
	if r.runs == nil {
		r.runs = make(map[string]*sideChatRun)
	}
	r.runs[run.chatID] = run
	return nil
}

// release removes run. A follow-up can already have an entry while the helper of run stops, so an
// entry of another turn stays.
func (r *sideChatRegistry) release(run *sideChatRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current := r.runs[run.chatID]; current != nil && current.turnID == run.turnID {
		delete(r.runs, run.chatID)
	}
}

func (r *sideChatRegistry) running(chatID string) *sideChatRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[chatID]
}

func (r *sideChatRegistry) cancelAll(cause error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, run := range r.runs {
		run.cancel(cause)
	}
}

// watch registers a watcher, which is stale at first, so its owner reads the chat.
func (r *sideChatRegistry) watch(chatID string) (watcher *sideChatWatcher, release func()) {
	watcher = &sideChatWatcher{changed: make(chan struct{}, 1), stale: true}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.watchers == nil {
		r.watchers = make(map[string]map[*sideChatWatcher]struct{})
	}
	if r.watchers[chatID] == nil {
		r.watchers[chatID] = make(map[*sideChatWatcher]struct{})
	}
	r.watchers[chatID][watcher] = struct{}{}
	return watcher, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.watchers[chatID], watcher)
		if len(r.watchers[chatID]) == 0 {
			delete(r.watchers, chatID)
		}
	}
}

// takeStale reports whether the watcher must read the chat again, and clears the mark.
func (r *sideChatRegistry) takeStale(watcher *sideChatWatcher) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	stale := watcher.stale
	watcher.stale = false
	return stale
}

// outputChanged wakes the watches of a chat whose running turn has new text or steps.
func (r *sideChatRegistry) outputChanged(chatID string) { r.wake(chatID, false) }

// turnsChanged makes the watches of a chat read it again.
func (r *sideChatRegistry) turnsChanged(chatID string) { r.wake(chatID, true) }

func (r *sideChatRegistry) wake(chatID string, stale bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for watcher := range r.watchers[chatID] {
		watcher.stale = watcher.stale || stale
		select {
		case watcher.changed <- struct{}{}:
		default:
		}
	}
}

// admitSideChat reserves the one place of the chat and one place of the Worker, and counts the run for
// Shutdown. A caller that starts no run must call releaseSideChat.
func (svc *Service) admitSideChat(caller channel.Caller, run *sideChatRun) error {
	svc.ownerChangeMu.Lock()
	defer svc.ownerChangeMu.Unlock()
	svc.lifecycleMu.Lock()
	defer svc.lifecycleMu.Unlock()
	if svc.shuttingDown.Load() || !callerIsWorkerOwner(svc, caller.UserID) {
		return &rpcStatusError{code: codes.Unavailable, message: "the Worker is unavailable"}
	}
	if err := svc.sideChats.admit(run); err != nil {
		return err
	}
	// beginCleanup locks lifecycleMu, so a call of it here would deadlock.
	svc.Cleanup.Add()
	return nil
}

// releaseSideChat takes back an admission that starts no run.
func (svc *Service) releaseSideChat(run *sideChatRun) {
	svc.sideChats.release(run)
	run.cancel(nil)
	svc.Cleanup.Done()
}
