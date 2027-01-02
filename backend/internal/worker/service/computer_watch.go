package service

import (
	"context"
	"log/slog"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
)

// computerWatch is the controller of one WatchComputer stream. OnClientFrame runs on the
// receive loop of all streams of the channel, so it only stores the update. A goroutine
// of the stream applies it, because that can wait for the companion.
type computerWatch struct {
	cancel  context.CancelFunc
	updates *unreadUpdate[leapmuxv1.WatchComputerRequest]
}

func (w *computerWatch) OnClientFrame(payload []byte) {
	var update leapmuxv1.WatchComputerRequest
	if err := proto.Unmarshal(payload, &update); err != nil {
		slog.Warn("WatchComputer: dropping an undecodable frame", "error", err)
		return
	}
	w.updates.put(&update)
}

func (w *computerWatch) OnCancel() { w.cancel() }

// mergeComputerUpdate returns the update that replaces unread. A viewer states a display
// and a configuration only when they change, so newest takes over the ones of unread
// that it does not state.
func mergeComputerUpdate(unread, newest *leapmuxv1.WatchComputerRequest) *leapmuxv1.WatchComputerRequest {
	if unread == nil {
		return newest
	}
	if newest.GetDisplayId() == "" {
		newest.DisplayId = unread.GetDisplayId()
	}
	if newest.GetConfig() == nil {
		newest.Config = unread.GetConfig()
	}
	newest.Feedback = mergeMediaFeedback(unread.GetFeedback(), newest.GetFeedback())
	return newest
}

func (svc *Service) handleWatchComputer(ctx context.Context, caller channel.Caller, req *leapmuxv1.WatchComputerRequest, sender channel.ResponseWriter) {
	call, err := svc.resolveComputerCall(ctx, caller, req.GetTabId())
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	defer call.release()

	streamCtx, cancel := context.WithCancel(call.ctx)
	defer cancel()
	sender = watchSender{ResponseWriter: sender, ctx: streamCtx}
	watcher, err := svc.Computer.Watch(streamCtx, req, caller.IsDirectAccount())
	if err != nil {
		sendComputerError(sender, call.outcome(err))
		return
	}
	defer watcher.Close()

	watch := &computerWatch{cancel: cancel, updates: newUnreadUpdate(mergeComputerUpdate)}
	unbind, bound := sender.BindStream(watch)
	if !bound {
		sendFailedPrecondition(sender, msgStreamUnavailable)
		return
	}
	defer unbind()

	refused := make(chan *computer.DomainError, 1)
	var applying sync.WaitGroup
	applying.Go(func() {
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-watch.updates.ready:
			}
			update := watch.updates.take()
			if update == nil {
				continue
			}
			if err := watcher.ApplyFeedback(streamCtx, update.GetDisplayId(), update.GetConfig(), update.GetFeedback()); err != nil {
				refused <- err
				return
			}
		}
	})
	defer func() {
		cancel()
		// The close releases the held inputs of the viewer. It must not wait for an update
		// that still waits for the companion.
		watcher.Close()
		applying.Wait()
	}()

	for {
		select {
		case <-watcher.Context().Done():
			_ = sender.SendStream(streamCtx, &leapmuxv1.InnerStreamMessage{End: true})
			return
		case err := <-refused:
			_ = sender.SendStream(streamCtx, computerStreamError(err))
			return
		case event, open := <-watcher.Events():
			if !open {
				_ = sender.SendStream(streamCtx, &leapmuxv1.InnerStreamMessage{End: true})
				return
			}
			if !sendComputerEvent(watcher.Context(), sender, event) {
				return
			}
		}
	}
}

func computerStreamError(err error) *leapmuxv1.InnerStreamMessage {
	status := computerRPCError(err)
	return channelwire.NewStreamErrorWithDetails(int32(status.code), status.message, status.domain, status.reason)
}

var errComputerPictureTooLarge = computerRefusal(codes.ResourceExhausted, noComputerReason,
	"A picture of this desktop is larger than one message can be. Raise the limit, which is max_message_size_bytes on the Hub and max_message_size on the Worker, or select a smaller display.")

// sendComputerEvent sends one event of a WatchComputer stream, and reports whether the
// stream can go on. A stream that cannot go on ends with an error, because the viewer
// otherwise shows its last picture as a live one.
func sendComputerEvent(ctx context.Context, sender channel.ResponseWriter, event *leapmuxv1.ComputerEvent) bool {
	fail := func(err error) bool {
		if ctx.Err() == nil {
			_ = sender.SendStream(ctx, computerStreamError(err))
		}
		return false
	}
	raw, err := proto.Marshal(event)
	if err != nil {
		return fail(computerRefusal(codes.Internal, noComputerReason, "could not encode a computer event"))
	}
	if budget := sender.MaxPayloadBudget(); budget != 0 && len(raw) > budget {
		if !computerEventIsOptional(event) {
			slog.Warn("WatchComputer: an event is larger than the message limit", "bytes", len(raw), "limit", budget)
			return fail(errComputerPictureTooLarge)
		}
		slog.Debug("WatchComputer: dropping an event larger than the message limit", "bytes", len(raw), "limit", budget)
		return true
	}
	if err := sender.SendStream(ctx, &leapmuxv1.InnerStreamMessage{Payload: raw}); err != nil {
		return fail(computerRefusal(codes.Unavailable, computerUnavailable, "the Worker could not send the picture of the desktop"))
	}
	return true
}

// computerEventIsOptional reports whether the later events of a stream stay correct
// without this one. The next video pictures refer to a dropped one, and a dropped state
// leaves a wrong view.
func computerEventIsOptional(event *leapmuxv1.ComputerEvent) bool {
	switch {
	case event.GetKeycap() != nil,
		event.GetMedia().GetStillPatch() != nil, event.GetMedia().GetCursor() != nil, event.GetMedia().GetAudio() != nil:
		return true
	default:
		return false
	}
}
