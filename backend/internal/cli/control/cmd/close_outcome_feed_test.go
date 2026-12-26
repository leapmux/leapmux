package cmd

import (
	"context"
	"slices"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// closeOutcomeFeed is the private event stream of a fake Worker. It reports the
// outcome of each CloseTab that the fake answers, as a Worker does: the reply
// acknowledges the request, and a TabCloseFinished with the request's close_id
// carries the outcome. Each subscription first replays every outcome that the
// feed keeps.
type closeOutcomeFeed struct {
	mu       sync.Mutex
	finished []*leapmuxv1.WorkerPrivateEvent
	changed  chan struct{}
}

// report keeps outcome as the TabCloseFinished of req and wakes every
// subscription.
func (f *closeOutcomeFeed) report(req *leapmuxv1.CloseTabRequest, outcome *leapmuxv1.TabCloseOutcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished = append(f.finished, &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
			StateUpdate: &leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_TabCloseFinished{
					TabCloseFinished: &leapmuxv1.TabCloseFinished{
						Tab: req.GetTab(), CloseId: req.GetCloseId(), Outcome: outcome,
					},
				},
			},
		},
	})
	if f.changed != nil {
		close(f.changed)
	}
	f.changed = make(chan struct{})
}

// answer reports outcome for the CloseTab in payload and acknowledges it.
func (f *closeOutcomeFeed) answer(rw channel.ResponseWriter, payload []byte, outcome *leapmuxv1.TabCloseOutcome) *leapmuxv1.CloseTabRequest {
	var req leapmuxv1.CloseTabRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
		return nil
	}
	f.report(&req, outcome)
	writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
	return &req
}

// stream sends every kept outcome, then each new one, until ctx ends.
func (f *closeOutcomeFeed) stream(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent) error) error {
	sent := 0
	for {
		f.mu.Lock()
		pending := slices.Clone(f.finished[sent:])
		if f.changed == nil {
			f.changed = make(chan struct{})
		}
		changed := f.changed
		f.mu.Unlock()
		for _, evt := range pending {
			if err := onEvent(evt); err != nil {
				return err
			}
		}
		sent += len(pending)
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
	}
}

// serve answers a WatchWorkerPrivateEvents dispatch from the feed.
func (f *closeOutcomeFeed) serve(ctx context.Context, rw channel.ResponseWriter) {
	_ = f.stream(ctx, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		data, err := proto.Marshal(evt)
		if err != nil {
			return err
		}
		return rw.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: data})
	})
}

// source is a workerPrivateSource that reads the feed directly.
func (f *closeOutcomeFeed) source(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
	return f.stream(ctx, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		onEvent(evt)
		return nil
	})
}

// closeWatchOf returns a watch that reads feed, on a mock clock that nothing
// advances unless the test does.
func closeWatchOf(t *testing.T, feed *closeOutcomeFeed) closeOutcomeWatch {
	t.Helper()
	return closeOutcomeWatch{source: feed.source, clock: testutil.NewQuartzMock(t)}
}

// answeringWorkerCaller records each call that dispatchWorkerClose issues,
// and answers a CloseTab as a Worker does: it reports outcome on feed under
// the request's close_id.
func answeringWorkerCaller(calls *[]recordedWorkerCall, feed *closeOutcomeFeed, outcome *leapmuxv1.TabCloseOutcome) workerCaller {
	return func(method string, in, _ proto.Message) error {
		*calls = append(*calls, recordedWorkerCall{method: method, in: in})
		if req, ok := in.(*leapmuxv1.CloseTabRequest); ok && method == leapmuxv1connect.WorkerTabServiceCloseTabProcedure {
			feed.report(req, outcome)
		}
		return nil
	}
}
