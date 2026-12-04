package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/coder/quartz"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/filelock"
)

const notifyCoordinatorFlag = "notify"

func newAgentWatchRequestsCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "watch-requests", Short: "Follow requests from the agents this tab spawns",
		Mutates: true, QuietUnsupported: true,
		Long: `Run inside a LeapMux agent tab. Watch pending requests from agent tabs
that this tab opened or forked, including tabs on other Workers. Start
before opening any children. The watch follows new tabs and stays active
as requests are answered.

Print each ready request with its handle. Use --notify self to also send
a steer alert to this tab. A replacement request gets its own alert.
Reconnecting checks requests that still need an answer.

One watcher runs per calling tab. A second launch reports the existing
watcher and exits. Stop the watcher with Ctrl-C. Closing or relaunching
the calling tab also ends the watch.`,
		Examples: []cli.Example{
			{Command: "leapmux agent watch-requests --json"},
			{Command: "leapmux agent watch-requests --notify self"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String(notifyCoordinatorFlag, "", `deliver a steer alert to "self" for each request`)
			cli.SetEnum(fs, notifyCoordinatorFlag, "self")
		},
		Run: runAgentWatchRequests,
	})
}

func runAgentWatchRequests(inv *cli.Invocation) (any, error) {
	notify := inv.Changed(notifyCoordinatorFlag)
	if notify && stringFlag(inv, notifyCoordinatorFlag) != "self" {
		return nil, cli.Usagef("--notify takes self")
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	// Resolve self from the socket credential. Environment variables cannot
	// select another coordinator or recipient.
	identity := targetListing(s.c, s.deps()).SelfIdentity
	if identity == nil {
		return nil, cli.Usagef("run agent watch-requests inside a LeapMux agent tab")
	}
	ctx, cancel := rpcDeadline(s.ctx)
	coordinator, err := identity(ctx)
	cancel()
	if err != nil {
		return nil, err
	}
	if coordinator.TabType != leapmuxv1.TabType_TAB_TYPE_AGENT || coordinator.TabID == "" || coordinator.WorkerID == "" {
		return nil, cli.Usagef("run agent watch-requests inside a LeapMux agent tab")
	}
	configDir, err := control.ConfigDir()
	if err != nil {
		return nil, err
	}
	lock, err := lockRequestWatcher(configDir, coordinator)
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return nil, inv.Printer.Notice("a request watcher already runs for this agent")
	}
	defer func() { _ = lock.Close() }()

	watch := newRequestWatcher(s.c, coordinator, inv.Printer, quartz.NewReal(), notify)
	return nil, watch.run(s.ctx)
}

// lockRequestWatcher holds one process-wide claim per coordinator. Leave
// the file in place when closing it so every process locks the same inode.
func lockRequestWatcher(configDir string, coordinator resolve.SelfInfo) (*os.File, error) {
	dir := filepath.Join(configDir, "request-watch-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the request watcher lock directory: %w", err)
	}
	key := requestScopedID(coordinator.TabID, "agent watch-requests lock", coordinator.WorkerID)
	lock, err := filelock.Open(filepath.Join(dir, key+".lock"), false)
	if err != nil {
		return nil, fmt.Errorf("open the request watcher lock: %w", err)
	}
	held, err := filelock.TryLock(lock)
	if !held || err != nil {
		_ = lock.Close()
		if err != nil {
			return nil, fmt.Errorf("lock the request watcher: %w", err)
		}
		return nil, nil
	}
	return lock, nil
}

// enqueueRequestAlert uses the input queue's idempotency key on every
// attempt. Request handles and agent IDs stay stable across retries.
func enqueueRequestAlert(ctx context.Context, c control.Peer, coordinator resolve.SelfInfo, childID, handle string) error {
	requestID := requestScopedID(handle, "agent watch-requests alert", coordinator.TabID, childID)
	inputID := requestScopedID(requestID, requestScopeAgentSend, coordinator.TabID)
	msg := userMessage{text: fmt.Sprintf("Child agent %s needs input for request %s. Run leapmux agent requests %s to inspect its current requests.", childID, handle, childID)}
	err := withWorkerChannel(ctx, c, coordinator.WorkerID, func(w workerCall) error {
		var ack leapmuxv1.EnqueueAgentInputResponse
		if err := w.Call(ctx, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, msg.request(coordinator.TabID, inputID), &ack); err != nil {
			return err
		}
		if ack.GetAcceptedSeq() > 0 || !queueHolds(ack.GetSnapshot(), inputID) {
			return nil
		}
		call := func(method string, in, out proto.Message) error { return w.Call(ctx, method, in, out) }
		err := deliverQueuedInput(call, coordinator.TabID, inputID, sendDeliverySteer)
		var held *heldBackInputError
		if errors.As(err, &held) {
			return nil
		}
		return err
	})
	if err == nil || ctx.Err() != nil {
		return err
	}
	var queue leapmuxv1.ListAgentInputQueueResponse
	checkErr := callInnerRPC(ctx, c, coordinator.WorkerID, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure,
		&leapmuxv1.ListAgentInputQueueRequest{AgentId: coordinator.TabID, ReplyInputId: inputID}, &queue)
	if checkErr == nil && (queue.GetAcceptedSeq() > 0 || queueHolds(queue.GetSnapshot(), inputID)) {
		return nil
	}
	return err
}
