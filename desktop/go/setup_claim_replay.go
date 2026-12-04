package main

import (
	"context"
	"errors"
	"slices"
	"sync"
)

const setupClaimReplayCapacity = 1024

type setupClaimKey struct {
	binding, requestID string
}

type setupClaimOutcome struct {
	done    chan struct{}
	claimed bool
	err     error
}

type setupClaimReplay struct {
	mu      sync.Mutex
	results map[setupClaimKey]*setupClaimOutcome
	order   []setupClaimKey
}

// claim replays a logical request even when a retry receives a new frame ID.
func (r *setupClaimReplay) claim(ctx context.Context, key setupClaimKey, execute func(context.Context) (bool, error)) (bool, error) {
	r.mu.Lock()
	if prior := r.results[key]; prior != nil {
		r.mu.Unlock()
		select {
		case <-prior.done:
			return prior.claimed, prior.err
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if r.results == nil {
		r.results = make(map[setupClaimKey]*setupClaimOutcome)
	}
	if len(r.order) == setupClaimReplayCapacity {
		i := slices.IndexFunc(r.order, func(key setupClaimKey) bool {
			select {
			case <-r.results[key].done:
				return true
			default:
				return false
			}
		})
		if i < 0 {
			r.mu.Unlock()
			return false, errors.New("too many pending setup invitation requests")
		}
		delete(r.results, r.order[i])
		r.order = slices.Delete(r.order, i, i+1)
	}
	outcome := &setupClaimOutcome{done: make(chan struct{})}
	r.results[key] = outcome
	r.order = append(r.order, key)
	r.mu.Unlock()

	outcome.claimed, outcome.err = execute(ctx)
	close(outcome.done)
	return outcome.claimed, outcome.err
}
