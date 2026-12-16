package streamevents

import (
	"context"
	"errors"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// PrivateStreamFilter configures a filtered WatchWorkerPrivateEvents stream.
type PrivateStreamFilter struct {
	ClientID    string
	Domains     []leapmuxv1.WorkerStateDomain
	AgentIDs    []string
	TerminalIDs []string
}

// PrivateStreamHandlers receives decoded Option 1b frames from a WorkerPrivateStream.
// Every callback runs on the transport receive goroutine in wire order and must
// not block on RPCs over the same transport.
type PrivateStreamHandlers struct {
	// OnEvent receives every raw WorkerPrivateEvent frame (optional).
	OnEvent func(*leapmuxv1.WorkerPrivateEvent)
	// OnStateUpdate receives each WorkerStateUpdate frame (including BootstrapComplete).
	OnStateUpdate func(rev uint64, ackedClientSeq uint64, update *leapmuxv1.WorkerStateUpdate)
	// OnCommand receives each WorkerLiveCommand frame.
	OnCommand func(rev uint64, ackedClientSeq uint64, cmd *leapmuxv1.WorkerLiveCommand)
	// OnBootstrapComplete fires once when the stream delivers WorkerBootstrapComplete.
	OnBootstrapComplete func(boot *leapmuxv1.WorkerBootstrapComplete)
}

// WorkerPrivateStream wraps a live filtered WatchWorkerPrivateEvents stream
// opened over either a tunnel ChannelTransport or a LocalIPCTransport.
type WorkerPrivateStream struct {
	handle       PrivateStreamHandle
	bootstrapped chan struct{}
	bootMu       sync.Mutex
	bootInfo     *leapmuxv1.WorkerBootstrapComplete
}

// OpenWorkerPrivateStream opens a WatchWorkerPrivateEvents stream using filter
// and routes state updates, commands, and bootstrap completion to handlers.
func OpenWorkerPrivateStream(
	ctx context.Context,
	tr PrivateTransport,
	filter PrivateStreamFilter,
	handlers PrivateStreamHandlers,
) (*WorkerPrivateStream, error) {
	if tr == nil {
		return nil, errors.New("streamevents: nil PrivateTransport")
	}
	req := &leapmuxv1.WatchWorkerPrivateEventsRequest{
		ClientId:    filter.ClientID,
		Domains:     append([]leapmuxv1.WorkerStateDomain(nil), filter.Domains...),
		AgentIds:    append([]string(nil), filter.AgentIDs...),
		TerminalIds: append([]string(nil), filter.TerminalIDs...),
	}
	stream := &WorkerPrivateStream{
		bootstrapped: make(chan struct{}),
	}
	var bootOnce sync.Once
	handle, err := tr.OpenWorkerPrivateEvents(ctx, req, func(evt *leapmuxv1.WorkerPrivateEvent) {
		if evt == nil {
			return
		}
		if handlers.OnEvent != nil {
			handlers.OnEvent(evt)
		}
		switch payload := evt.GetPayload().(type) {
		case *leapmuxv1.WorkerPrivateEvent_StateUpdate:
			update := payload.StateUpdate
			if handlers.OnStateUpdate != nil {
				handlers.OnStateUpdate(evt.GetRev(), evt.GetAckedClientSeq(), update)
			}
			if boot := update.GetBootstrapComplete(); boot != nil {
				bootOnce.Do(func() {
					stream.bootMu.Lock()
					stream.bootInfo = boot
					stream.bootMu.Unlock()
					close(stream.bootstrapped)
					if handlers.OnBootstrapComplete != nil {
						handlers.OnBootstrapComplete(boot)
					}
				})
			}
		case *leapmuxv1.WorkerPrivateEvent_Command:
			if handlers.OnCommand != nil {
				handlers.OnCommand(evt.GetRev(), evt.GetAckedClientSeq(), payload.Command)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	stream.handle = handle
	return stream, nil
}

// WaitBootstrap blocks until the Worker sends WorkerBootstrapComplete, the
// stream ends, or ctx is cancelled.
func (s *WorkerPrivateStream) WaitBootstrap(ctx context.Context) (*leapmuxv1.WorkerBootstrapComplete, error) {
	select {
	case <-s.bootstrapped:
		s.bootMu.Lock()
		defer s.bootMu.Unlock()
		return s.bootInfo, nil
	case <-s.handle.Done():
		select {
		case <-s.bootstrapped:
			s.bootMu.Lock()
			defer s.bootMu.Unlock()
			return s.bootInfo, nil
		default:
		}
		if err := s.handle.EndErr(); err != nil {
			return nil, err
		}
		return nil, errors.New("streamevents: private stream closed before bootstrap completed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Cancel stops the underlying WatchWorkerPrivateEvents stream.
func (s *WorkerPrivateStream) Cancel() {
	if s != nil && s.handle != nil {
		s.handle.Cancel()
	}
}

// Done closes when the underlying stream ends.
func (s *WorkerPrivateStream) Done() <-chan struct{} {
	return s.handle.Done()
}

// EndErr returns the error that terminated the stream, or nil on clean end.
func (s *WorkerPrivateStream) EndErr() error {
	return s.handle.EndErr()
}
