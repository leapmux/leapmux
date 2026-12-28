package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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

const (
	// catalogProbeTimeout caps the runtime of one live catalog probe after it
	// acquires a slot. A smaller configured startup timeout still wins.
	catalogProbeTimeout = 60 * time.Second
	// catalogProbeTTL is how long a non-fault probe result is reused without
	// refresh.
	catalogProbeTTL = 60 * time.Second
)

type catalogProbeKey struct {
	provider   leapmuxv1.AgentProvider
	shell      string
	loginShell bool
	workingDir string
	homeDir    string
	agentDirs  *agentdir.Dirs
	extraEnv   string
	options    string
}

func catalogProbeKeyFor(provider leapmuxv1.AgentProvider, opts Options, defaultAgentDirs *agentdir.Dirs) catalogProbeKey {
	agentDirs := opts.AgentDirs
	if agentDirs == nil {
		agentDirs = defaultAgentDirs
	}
	var optsEncoded string
	if len(opts.Options) > 0 {
		keys := make([]string, 0, len(opts.Options))
		for k := range opts.Options {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var b strings.Builder
		for _, k := range keys {
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(opts.Options[k])
			b.WriteByte(0)
		}
		optsEncoded = b.String()
	}
	return catalogProbeKey{
		provider:   provider,
		shell:      opts.Shell,
		loginShell: opts.LoginShell,
		workingDir: opts.WorkingDir,
		homeDir:    opts.HomeDir,
		agentDirs:  agentDirs,
		extraEnv:   strings.Join(opts.ExtraEnv, "\x00"),
		options:    optsEncoded,
	}
}

type cachedCatalogProbe struct {
	probe    CatalogProbe
	storedAt time.Time
}

func isCatalogProbeFault(probe CatalogProbe, err error) bool {
	return err != nil || probe.SignIn == leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
}

// catalogProbeCall tracks one in-flight live catalog probe shared by concurrent
// callers for the same provider and options key.
type catalogProbeCall struct {
	done            chan struct{}
	cancel          context.CancelFunc
	waiters         int
	detached        bool
	superseded      bool
	closedByStopAll atomic.Bool
	probe           CatalogProbe
	err             error
}

// ProbeProviderOptionCatalog discovers a provider's live model, effort, and
// mode catalog without registering a live tab or leaving a persistent session
// behind. Concurrent calls for the same provider share one in-flight probe;
// the probe cancels only when every waiter has canceled or StopAll runs.
//
// Without refresh, a non-fault probe result newer than catalogProbeTTL answers
// the call immediately with Cached=true. A fault (an error or SIGNED_OUT) is
// never cached and clears any existing cached entry. A caller that joined an
// already-running probe and receives a fault from it runs one fresh probe (or
// joins one started by another retrying caller), unless its context ended or
// the Manager closed.
//
// Probes of different providers run together up to the capacity of
// catalogProbeSlots, and the rest wait for a permit. The probe timeout starts
// when the probe gets its permit, so a caller must not put its own timeout
// around this call: that timeout would also count the wait.
func (m *Manager) ProbeProviderOptionCatalog(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	opts Options,
	refresh bool,
) (CatalogProbe, error) {
	if err := ctx.Err(); err != nil {
		return CatalogProbe{}, err
	}
	reg, ok := m.registry.Registration(provider)
	if !ok {
		return CatalogProbe{}, fmt.Errorf("unknown agent provider %v", provider)
	}
	if reg.ProbeCatalog == nil {
		return CatalogProbe{}, fmt.Errorf("provider %v does not declare a catalog probe", provider)
	}

	for attempt := range 2 {
		if err := ctx.Err(); err != nil {
			return CatalogProbe{}, err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return CatalogProbe{}, ErrManagerClosed
		}
		key := catalogProbeKeyFor(provider, opts, m.agentDirs)
		if !refresh {
			if entry, ok := m.catalogProbeCache[key]; ok && time.Since(entry.storedAt) < catalogProbeTTL {
				m.mu.Unlock()
				return CatalogProbe{
					OptionGroups: cloneCatalogProbeGroups(entry.probe.OptionGroups),
					SignIn:       entry.probe.SignIn,
					Cached:       true,
				}, nil
			}
		} else {
			delete(m.catalogProbeCache, key)
		}
		if m.catalogProbes == nil {
			m.catalogProbes = make(map[catalogProbeKey]*catalogProbeCall)
		}
		if m.activeCatalogProbes == nil {
			m.activeCatalogProbes = make(map[*catalogProbeCall]struct{})
		}
		var (
			call   *catalogProbeCall
			joined bool
		)
		if !refresh {
			call, joined = m.catalogProbes[key]
		} else if prev := m.catalogProbes[key]; prev != nil {
			// A refresh call must not join a pre-refresh in-flight probe or allow
			// that older probe to overwrite the cache when it finishes.
			prev.superseded = true
		}
		if joined {
			call.waiters++
			m.mu.Unlock()
		} else {
			probeCtx, probeCancel := context.WithCancel(context.Background())
			call = &catalogProbeCall{
				done:    make(chan struct{}),
				cancel:  probeCancel,
				waiters: 1,
			}
			m.catalogProbes[key] = call
			m.activeCatalogProbes[call] = struct{}{}
			m.catalogProbeWG.Add(1)
			agentDirs := m.agentDirs
			m.mu.Unlock()

			go func(call *catalogProbeCall) {
				defer func() {
					probeCancel()
					m.mu.Lock()
					delete(m.activeCatalogProbes, call)
					if m.catalogProbes[key] == call {
						delete(m.catalogProbes, key)
					}
					if !m.closed && !call.closedByStopAll.Load() && !call.detached && !call.superseded {
						if m.catalogProbeCache == nil {
							m.catalogProbeCache = make(map[catalogProbeKey]cachedCatalogProbe)
						}
						if isCatalogProbeFault(call.probe, call.err) {
							delete(m.catalogProbeCache, key)
						} else {
							m.catalogProbeCache[key] = cachedCatalogProbe{
								probe: CatalogProbe{
									OptionGroups: cloneCatalogProbeGroups(call.probe.OptionGroups),
									SignIn:       call.probe.SignIn,
								},
								storedAt: time.Now(),
							}
						}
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
				call.probe, call.err = runCatalogProbe(probeCtx, reg, opts, agentDirs)
			}(call)
		}

		select {
		case <-call.done:
			if call.closedByStopAll.Load() && call.err != nil {
				return CatalogProbe{}, ErrManagerClosed
			}
			if joined && attempt == 0 && isCatalogProbeFault(call.probe, call.err) && ctx.Err() == nil && !call.closedByStopAll.Load() {
				continue
			}
			return CatalogProbe{
				OptionGroups: cloneCatalogProbeGroups(call.probe.OptionGroups),
				SignIn:       call.probe.SignIn,
				Cached:       false,
			}, call.err
		case <-ctx.Done():
			m.mu.Lock()
			call.waiters--
			shouldCancel := call.waiters <= 0
			if shouldCancel {
				call.detached = true
				if m.catalogProbes[key] == call {
					delete(m.catalogProbes, key)
				}
			}
			m.mu.Unlock()
			if shouldCancel {
				call.cancel()
			}
			return CatalogProbe{}, ctx.Err()
		}
	}
	return CatalogProbe{}, ctx.Err()
}

func (m *Manager) invalidateCatalogProbeCache(provider leapmuxv1.AgentProvider, opts Options) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := catalogProbeKeyFor(provider, opts, m.agentDirs)
	delete(m.catalogProbeCache, key)
}

// CatalogProbeWaitersForTest reports the number of active callers attached to
// an in-flight catalog probe for provider.
func (m *Manager) CatalogProbeWaitersForTest(provider leapmuxv1.AgentProvider) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := 0
	for key, call := range m.catalogProbes {
		if key.provider == provider && call != nil {
			total += call.waiters
		}
	}
	return total
}

func runCatalogProbe(
	ctx context.Context,
	reg Registration,
	opts Options,
	agentDirs *agentdir.Dirs,
) (CatalogProbe, error) {
	timeout := min(catalogProbeTimeout, opts.EffectiveStartupTimeout())
	opts.StartupTimeout = timeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if opts.WorkingDir == "" {
		tempDir, err := os.MkdirTemp("", "leapmux-catalog-probe-*")
		if err != nil {
			return CatalogProbe{}, fmt.Errorf("create catalog probe directory: %w", err)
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

	sink := newProbeSink()
	probe, err := reg.ProbeCatalog(ctx, opts, NewProviderServices(sink))
	if err != nil && sink.controlRefused.Load() && !errors.Is(err, ErrCatalogProbeControlRefused) {
		err = errors.Join(err, ErrCatalogProbeControlRefused)
	}
	// A provider can report the end of its process or a closed pipe instead of
	// the timeout that caused it. Keep the timeout visible to errors.Is.
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("%w: %w", context.DeadlineExceeded, err)
	}
	return probe, err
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

func newProbeSink() *probeSink {
	return &probeSink{
		queue:          &OutputQueue{},
		controlRefused: &atomic.Bool{},
	}
}

// NewProbeProviderServices returns a side-effect-free ProviderServices sink for
// ephemeral catalog probes. It discards transcript/session writes and refuses
// interactive control requests so a probe never stalls waiting for user input.
func NewProbeProviderServices() ProviderServices {
	return NewProviderServices(newProbeSink())
}

type probeSink struct {
	NopServiceFacets
	queue          *OutputQueue
	controlRefused *atomic.Bool
	mu             sync.Mutex
	children       map[string]*probeSink
}

var _ ServiceFacets = (*probeSink)(nil)

func (s *probeSink) OutputQueue() *OutputQueue { return s.queue }

func (s *probeSink) TranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return &probeTranscriptScope{sink: s}, nil
}

func (s *probeSink) HistoricalTranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return &probeTranscriptScope{sink: s}, nil
}

func (s *probeSink) PublishControlRequest(ControlRequest) error {
	if s.controlRefused != nil {
		s.controlRefused.Store(true)
	}
	return ErrCatalogProbeControlRefused
}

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
		child = &probeSink{
			queue:          &OutputQueue{},
			controlRefused: s.controlRefused,
		}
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
