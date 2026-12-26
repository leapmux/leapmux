package cmd

import (
	"context"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
)

// workerAnswerTimeout is how long one Worker has for its answer, so a slow one does not hold the command.
const workerAnswerTimeout = 30 * time.Second

// workerWarning says why the answer of one Worker is missing.
type workerWarning struct {
	WorkerID string `json:"worker_id" table:"WORKER,short"`
	Reason   string `json:"reason" table:"REASON"`
}

// workerPlan has the Workers that a command asks. explicit is true for one that the user stated, and its
// failure then fails the command.
type workerPlan struct {
	explicit    bool
	workerIDs   []string
	offlineWarn []workerWarning
}

// planWorkers returns the Worker that the flags state, or else every online one.
func planWorkers(s *session) (workerPlan, error) {
	if s.hasActiveWorkerFilter() {
		wid, err := s.resolveFilterWorker()
		if err != nil {
			return workerPlan{}, err
		}
		return workerPlan{
			explicit:  true,
			workerIDs: []string{wid},
		}, nil
	}
	if s.sshWorkerID != "" {
		return workerPlan{
			explicit:  true,
			workerIDs: []string{s.sshWorkerID},
		}, nil
	}
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		return workerPlan{}, err
	}
	plan := workerPlan{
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
			plan.offlineWarn = append(plan.offlineWarn, workerWarning{
				WorkerID: id,
				Reason:   "offline",
			})
		}
	}
	return plan, nil
}

type workerAnswer[T any] struct {
	workerID string
	value    T
	err      error
}

// askWorkers runs one call at each Worker at the same time. The answers have the order of workerIDs.
func askWorkers[T any](
	ctx context.Context,
	peer control.Peer,
	workerIDs []string,
	fn func(callCtx context.Context, workerID string, call workerCall) (T, error),
) []workerAnswer[T] {
	results := make([]workerAnswer[T], len(workerIDs))
	if len(workerIDs) == 0 {
		return results
	}
	var g errgroup.Group
	g.SetLimit(min(detailFanoutLimit, len(workerIDs)))
	for i, wid := range workerIDs {
		idx := i
		workerID := wid
		g.Go(func() error {
			callCtx, cancel := context.WithTimeout(ctx, workerAnswerTimeout)
			defer cancel()
			var value T
			err := withWorkerChannel(callCtx, peer, workerID, func(w workerCall) error {
				var callErr error
				value, callErr = fn(callCtx, workerID, w)
				return callErr
			})
			results[idx] = workerAnswer[T]{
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

// collectAnswers splits the answers from the failures. It fails when the stated Worker failed, or when
// every Worker did.
func collectAnswers[T any](
	plan workerPlan,
	rawResults []workerAnswer[T],
) ([]T, []workerWarning, error) {
	warnings := append([]workerWarning(nil), plan.offlineWarn...)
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
			warnings = append(warnings, workerWarning{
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

// warnOfSkippedWorkers prints a notice for each missing answer. JSON has them in the result.
func warnOfSkippedWorkers(inv *cli.Invocation, warnings []workerWarning, queried int) {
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
