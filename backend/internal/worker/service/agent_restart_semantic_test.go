package service

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/eventjournal"
)

type restartCatalogPublisher struct {
	*recoveryAgent
	catalog    catalogObservationAgent
	beforeStop func()
}

func (a *restartCatalogPublisher) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	return a.catalog.OptionGroups()
}

func (a *restartCatalogPublisher) Stop() {
	if a.beforeStop != nil {
		a.beforeStop()
	}
	a.recoveryAgent.Stop()
}

func TestRestartAgentSuppressesDelayedCatalogAndPermissionStatus(t *testing.T) {
	t.Parallel()
	for _, retiring := range []bool{true, false} {
		for _, permission := range []bool{false, true} {
			t.Run(fmt.Sprintf("retiring=%t permission=%t", retiring, permission), func(t *testing.T) {
				t.Parallel()
				svc, _, starts := manualRestartFixture(t)
				row := seedRecoveryAgent(t, svc, "delayed-publisher", "thread")
				ctx := testutil.DeadlineContext(t)
				svc.EnableSemanticEvents()
				t.Cleanup(func() { svc.Shutdown(); svc.FinalizeSemanticEvents(true) })
				sampled, continueSample := make(chan struct{}), make(chan struct{})
				entered, finishBoundary := make(chan struct{}), make(chan struct{})
				releaseSample := sync.OnceFunc(func() { close(continueSample) })
				releaseBoundary := sync.OnceFunc(func() { close(finishBoundary) })
				holdBoundary := sync.OnceFunc(func() { close(entered); <-finishBoundary })
				defer releaseSample()
				defer releaseBoundary()
				publishingProviders := make(chan *restartCatalogPublisher, 2)
				starts.prepareFor = func(launch int) func(int) error {
					if retiring || launch != 2 {
						return nil
					}
					return func(int) error { holdBoundary(); return nil }
				}
				svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
					return svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
						if opts.ResumeOutput != nil {
							id := opts.Session.ResumeID()
							if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: id, ObservedID: id}); err != nil {
								return nil, err
							}
						}
						process, err := starts.start(ctx, opts, destination)
						if err != nil {
							return nil, err
						}
						publisher := &restartCatalogPublisher{recoveryAgent: process.(*recoveryAgent)}
						publisher.catalog.Agent = process
						if retiring && starts.count() == 1 {
							publisher.beforeStop = holdBoundary
						}
						publishingProviders <- publisher
						return publisher, nil
					})
				}
				require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
				old := <-publishingProviders
				svc.Output.WaitActivityRefreshes()
				tab := eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_AGENT, ID: row.ID}
				journal := svc.semanticEvents.journal.Load()
				_, checkpoint, err := journal.Open(ctx, tab, nil)
				require.NoError(t, err)
				watcher := newTestWriter()
				registerAgentWatch(svc, "delayed-options", row.ID, watcher)
				setOut := func(publisher *restartCatalogPublisher, sink agent.ProviderServices) <-chan struct{} {
					publisher.catalog.observeNext(func() { close(sampled); <-continueSample })
					done := make(chan struct{})
					go func() {
						defer close(done)
						if permission {
							sink.UpdatePermissionMode("never")
						} else {
							sink.BroadcastStatusActive(row.AgentSessionID)
						}
					}()
					return done
				}
				var published <-chan struct{}
				if retiring {
					published = setOut(old, starts.sinkOf(1))
					select {
					case <-sampled:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				restarted := make(chan error, 1)
				go func() {
					_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
					restarted <- err
				}()
				select {
				case <-entered:
				case err := <-restarted:
					t.Fatalf("restart returned before the held phase: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if !retiring {
					select {
					case replacement := <-publishingProviders:
						published = setOut(replacement, starts.sinkOf(2))
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					select {
					case <-sampled:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				before := len(agentOptionGroupChanges(watcher, row.ID))
				releaseSample()
				select {
				case <-published:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				assert.Greater(t, len(agentOptionGroupChanges(watcher, row.ID)), before)
				reader, _, err := journal.Open(ctx, tab, checkpoint.GetCursor())
				require.NoError(t, err)
				frames, _, err := reader.Read(ctx, checkpoint.GetAfterSequence())
				require.NoError(t, err)
				var statuses []leapmuxv1.AgentStatus
				for _, frame := range frames {
					if status := frame.GetRecord().GetFact().GetAgentStatus(); status != nil {
						statuses = append(statuses, status.GetStatus())
					}
				}
				assert.Equal(t, []leapmuxv1.AgentStatus{leapmuxv1.AgentStatus_AGENT_STATUS_STARTING}, statuses)
				releaseBoundary()
				select {
				case err := <-restarted:
					require.NoError(t, err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				assert.Equal(t, 2, starts.count())
			})
		}
	}
}
