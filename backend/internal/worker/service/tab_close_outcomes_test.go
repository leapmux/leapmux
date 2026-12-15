package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func newTestTabCloseOutcomes(t *testing.T) (*tabCloseOutcomes, func(time.Duration)) {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	return newTabCloseOutcomes(clock, NewPrivateEventsBus()), func(d time.Duration) { advanceMockClock(t, clock, d) }
}

func replayedCloseIDs(updates []*leapmuxv1.WorkerStateUpdate) []string {
	ids := make([]string, 0, len(updates))
	for _, update := range updates {
		ids = append(ids, update.GetTabCloseFinished().GetCloseId())
	}
	return ids
}

func TestTabCloseOutcomesReplay(t *testing.T) {
	t.Parallel()
	owner, other := userid.MustNew("owner"), userid.MustNew("other")
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}
	confirmed := &leapmuxv1.TabCloseOutcome{TeardownState: teardownConfirmed}

	t.Run("it keeps no outcome for an empty close_id", func(t *testing.T) {
		t.Parallel()
		outcomes, _ := newTestTabCloseOutcomes(t)
		outcomes.report(owner, tab, "", confirmed)
		assert.Empty(t, outcomes.replay(owner))
	})
	t.Run("it replays each owner's outcomes to that owner only, oldest first", func(t *testing.T) {
		t.Parallel()
		outcomes, advance := newTestTabCloseOutcomes(t)
		outcomes.report(owner, tab, "first", confirmed)
		advance(time.Second)
		outcomes.report(other, tab, "another-owner", confirmed)
		advance(time.Second)
		outcomes.report(owner, tab, "second", confirmed)

		assert.Equal(t, []string{"first", "second"}, replayedCloseIDs(outcomes.replay(owner)))
		assert.Equal(t, []string{"another-owner"}, replayedCloseIDs(outcomes.replay(other)))
		replayed := outcomes.replay(owner)[0].GetTabCloseFinished()
		assert.True(t, proto.Equal(tab, replayed.GetTab()))
		assert.True(t, proto.Equal(confirmed, replayed.GetOutcome()))
	})
	t.Run("it replays an outcome until its lifetime ends", func(t *testing.T) {
		t.Parallel()
		outcomes, advance := newTestTabCloseOutcomes(t)
		outcomes.report(owner, tab, "kept", confirmed)
		advance(contracts.TabCloseOutcomeLifetime - time.Nanosecond)
		assert.Equal(t, []string{"kept"}, replayedCloseIDs(outcomes.replay(owner)))
		advance(time.Nanosecond)
		assert.Empty(t, outcomes.replay(owner))
	})
	t.Run("it keeps a copy, so the caller's later change does not reach it", func(t *testing.T) {
		t.Parallel()
		outcomes, _ := newTestTabCloseOutcomes(t)
		outcome := &leapmuxv1.TabCloseOutcome{TeardownState: teardownPending}
		outcomes.report(owner, tab, "copied", outcome)
		outcome.TeardownState = teardownFailed
		assert.Equal(t, teardownPending, outcomes.replay(owner)[0].GetTabCloseFinished().GetOutcome().GetTeardownState())
	})
}

func TestTabCloseOutcomesWait(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "terminal-1"}

	t.Run("it returns an outcome that a later report keeps", func(t *testing.T) {
		t.Parallel()
		outcomes, _ := newTestTabCloseOutcomes(t)
		got := make(chan *leapmuxv1.TabCloseOutcome, 1)
		go func() {
			outcome, err := outcomes.wait(testutil.DeadlineContext(t), "later")
			if err == nil {
				got <- outcome
			}
			close(got)
		}()
		outcomes.report(owner, tab, "unrelated", &leapmuxv1.TabCloseOutcome{TeardownState: teardownFailed})
		outcomes.report(owner, tab, "later", &leapmuxv1.TabCloseOutcome{TeardownState: teardownConfirmed})
		select {
		case outcome := <-got:
			require.NotNil(t, outcome)
			assert.Equal(t, teardownConfirmed, outcome.GetTeardownState())
		case <-testutil.DeadlineContext(t).Done():
			require.FailNow(t, "the wait did not return")
		}
	})
	t.Run("it ends with its context", func(t *testing.T) {
		t.Parallel()
		outcomes, _ := newTestTabCloseOutcomes(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := outcomes.wait(ctx, "never")
		require.ErrorIs(t, err, context.Canceled)
	})
}
