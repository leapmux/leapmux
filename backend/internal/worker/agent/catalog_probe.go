package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
)

// ErrCatalogProbeControlRefused is returned when a probed provider emits an
// interactive control request (such as folder trust) during a non-interactive
// catalog probe.
var ErrCatalogProbeControlRefused = errors.New("interactive control request refused during catalog probe")

// catalogProbeCall tracks one in-flight live catalog probe shared by concurrent
// callers for the same provider.
type catalogProbeCall struct {
	done            chan struct{}
	cancel          context.CancelFunc
	waiters         int
	closedByStopAll atomic.Bool
	groups          []*leapmuxv1.AvailableOptionGroup
	err             error
}

// ProbeProviderOptionCatalog discovers a provider's live model, effort, and
// mode catalog without registering a live tab or leaving a persistent session
// behind. Concurrent calls for the same provider share one in-flight probe;
// the probe cancels only when every waiter has canceled or StopAll runs.
//
// Probes of different providers run together up to the capacity of
// catalogProbeSlots, and the rest wait for a permit. The startup timeout of
// opts starts when the probe gets its permit, so a caller must not put its own
// timeout around this call: that timeout would also count the wait.
func (m *Manager) ProbeProviderOptionCatalog(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	opts Options,
) ([]*leapmuxv1.AvailableOptionGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reg, ok := m.registry.Registration(provider)
	if !ok {
		return nil, fmt.Errorf("unknown agent provider %v", provider)
	}
	if reg.StaticCatalogOnly {
		return nil, nil
	}
	if reg.ProbeCatalog == nil {
		return nil, fmt.Errorf("provider %v does not declare a catalog probe", provider)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	if m.catalogProbes == nil {
		m.catalogProbes = make(map[leapmuxv1.AgentProvider]*catalogProbeCall)
	}
	call, active := m.catalogProbes[provider]
	if active {
		call.waiters++
		m.mu.Unlock()
	} else {
		probeCtx, probeCancel := context.WithCancel(context.Background())
		call = &catalogProbeCall{
			done:    make(chan struct{}),
			cancel:  probeCancel,
			waiters: 1,
		}
		m.catalogProbes[provider] = call
		m.catalogProbeWG.Add(1)
		agentDirs := m.agentDirs
		m.mu.Unlock()

		go func() {
			defer func() {
				probeCancel()
				m.mu.Lock()
				if m.catalogProbes[provider] == call {
					delete(m.catalogProbes, provider)
				}
				m.mu.Unlock()
				close(call.done)
				m.catalogProbeWG.Done()
			}()
			release, err := acquireSlot(probeCtx, m.catalogProbeSlots)
			if err != nil {
				call.err = err
				return
			}
			defer release()
			call.groups, call.err = runCatalogProbe(probeCtx, reg, opts, agentDirs)
		}()
	}

	select {
	case <-call.done:
		if call.err != nil && call.closedByStopAll.Load() {
			return nil, ErrManagerClosed
		}
		return cloneCatalogProbeGroups(call.groups), call.err
	case <-ctx.Done():
		m.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters <= 0
		if shouldCancel && m.catalogProbes[provider] == call {
			delete(m.catalogProbes, provider)
		}
		m.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return nil, ctx.Err()
	}
}

// CatalogProbeWaitersForTest reports the number of active callers attached to
// an in-flight catalog probe for provider.
func (m *Manager) CatalogProbeWaitersForTest(provider leapmuxv1.AgentProvider) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if call := m.catalogProbes[provider]; call != nil {
		return call.waiters
	}
	return 0
}

func runCatalogProbe(
	ctx context.Context,
	reg Registration,
	opts Options,
	agentDirs *agentdir.Dirs,
) ([]*leapmuxv1.AvailableOptionGroup, error) {
	ctx, cancel := context.WithTimeout(ctx, opts.EffectiveStartupTimeout())
	defer cancel()
	if opts.WorkingDir == "" {
		tempDir, err := os.MkdirTemp("", "leapmux-catalog-probe-*")
		if err != nil {
			return nil, fmt.Errorf("create catalog probe directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(tempDir) }()
		opts.WorkingDir = tempDir
	}
	if opts.AgentID == "" {
		opts.AgentID = "catalog-probe-" + id.Generate()
	}
	opts.AgentProvider = reg.Provider
	if opts.AgentDirs == nil {
		opts.AgentDirs = agentDirs
	}
	opts.ConfirmStartupPrompt = nil
	opts.Options = opts.Options.Clone()
	if opts.Options == nil {
		opts.Options = make(optionmap.Map)
	}

	groups, err := reg.ProbeCatalog(ctx, opts)
	// A provider can report the end of its process or a closed pipe instead of
	// the timeout that caused it. Keep the timeout visible to errors.Is.
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("%w: %w", context.DeadlineExceeded, err)
	}
	return groups, err
}

func cloneCatalogProbeGroups(groups []*leapmuxv1.AvailableOptionGroup) []*leapmuxv1.AvailableOptionGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.AvailableOptionGroup, 0, len(groups))
	for _, g := range groups {
		if g != nil {
			out = append(out, proto.CloneOf(g))
		}
	}
	return out
}

// NewProbeProviderServices returns a side-effect-free ProviderServices sink for
// ephemeral catalog probes. It discards transcript/session writes and refuses
// interactive control requests so a probe never stalls waiting for user input.
func NewProbeProviderServices() ProviderServices {
	return NewProviderServices(&probeSink{queue: &OutputQueue{}})
}

type probeSink struct {
	NopServiceFacets
	queue    *OutputQueue
	mu       sync.Mutex
	children map[string]*probeSink
}

var _ ServiceFacets = (*probeSink)(nil)

func (s *probeSink) OutputQueue() *OutputQueue { return s.queue }

func (s *probeSink) TranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return &probeTranscriptScope{sink: s}, nil
}

func (s *probeSink) HistoricalTranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return &probeTranscriptScope{sink: s}, nil
}

func (*probeSink) PublishControlRequest(ControlRequest) error { return ErrCatalogProbeControlRefused }

func (*probeSink) GoalWriterFor(CapturedTranscript) (CapturedGoalWriter, error) {
	return probeGoalWriter{}, nil
}

func (s *probeSink) childSink(childID string) ProviderServices {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.children == nil {
		s.children = make(map[string]*probeSink)
	}
	child, ok := s.children[childID]
	if !ok {
		child = &probeSink{queue: &OutputQueue{}}
		s.children[childID] = child
	}
	return NewProviderServices(child)
}

func (s *probeSink) AcquireChildSink(childID string) ChildSinkLease {
	child := s.childSink(childID)
	return ChildSinkLease{
		Sink:                  child,
		CaptureMessage:        func(c MessageContent, _ SpanInfo) MessageContent { return c.Clone() },
		RetainTranscriptSpans: func() bool { return true },
		Activate:              func() {},
		Cleanup:               func() bool { return true },
	}
}

func (s *probeSink) AcquireChildStateSink(id string) ChildSinkLease { return s.AcquireChildSink(id) }
func (s *probeSink) ChildSink(childID string) ProviderServices      { return s.childSink(childID) }

type probeTranscriptScope struct {
	sink *probeSink
}

func (*probeTranscriptScope) OpenSpan(string, string)               {}
func (*probeTranscriptScope) CloseSpan(string)                      {}
func (*probeTranscriptScope) ReleaseSpanRail(string)                {}
func (*probeTranscriptScope) ResetSpans()                           {}
func (*probeTranscriptScope) SetSpanType(string, string)            {}
func (*probeTranscriptScope) GetSpanType(string) string             { return "" }
func (*probeTranscriptScope) ReserveSpanColor(string, string) int32 { return 0 }
func (s *probeTranscriptScope) CaptureTranscript(content MessageContent, span SpanInfo) (CapturedTranscript, error) {
	return CaptureTranscript(s.sink, content, span), nil
}

type probeGoalWriter struct{}

func (probeGoalWriter) UpsertGoal(GoalUpdate) error { return nil }
func (probeGoalWriter) ClearGoal() error            { return nil }
