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
	ipc := s.c.(*control.WorkerIPCClient)
	lockDir, err := requestWatcherLockDir(ipc.SocketURL)
	if err != nil {
		return nil, err
	}
	lock, err := lockRequestWatcher(lockDir, coordinator, ipc.CredentialFingerprint())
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
func lockRequestWatcher(root string, coordinator resolve.SelfInfo, credentialFingerprint string) (*os.File, error) {
	dir := filepath.Join(root, "request-watch-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the request watcher lock directory: %w", err)
	}
	key := requestScopedID(coordinator.TabID, "agent watch-requests lock", coordinator.WorkerID, credentialFingerprint)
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
	var ack leapmuxv1.EnqueueAgentInputResponse
	enqueueErr := callInnerRPC(ctx, c, coordinator.WorkerID, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure,
		msg.request(coordinator.TabID, inputID), &ack)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	accepted, snapshot := ack.GetAcceptedSeq(), ack.GetSnapshot()
	if enqueueErr != nil {
		var queue leapmuxv1.ListAgentInputQueueResponse
		if err := readRequestAlertReceipt(ctx, c, coordinator, inputID, &queue); err != nil {
			return enqueueErr
		}
		accepted, snapshot = queue.GetAcceptedSeq(), queue.GetSnapshot()
	}
	if accepted > 0 {
		return nil
	}
	item := findQueuedInput(snapshot, inputID)
	if item == nil {
		if enqueueErr != nil {
			return enqueueErr
		}
		return cli.Newf(cli.CodeNotFound, "the alert was removed from the coordinator's input queue before acceptance")
	}
	if err := queuedInputDeliveryFailure(item); err != nil {
		return err
	}
	if requestAlertAlreadyDispatching(item) {
		return nil
	}
	if item.GetState() != leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED {
		return &recordedQueuedInputFailure{cli.Newf(cli.CodeInternal, "the Worker returned an invalid queue state for the request alert")}
	}
	err := withWorkerChannel(ctx, c, coordinator.WorkerID, func(w workerCall) error {
		call := func(method string, in, out proto.Message) error { return w.Call(ctx, method, in, out) }
		_, err := deliverQueuedInput(call, coordinator.TabID, inputID, sendDeliverySteer, func(string, ...any) {})
		if _, ok := errors.AsType[*heldBackInputError](err); ok {
			return nil
		}
		return err
	})
	var recorded *recordedQueuedInputFailure
	if err == nil || ctx.Err() != nil || errors.As(err, &recorded) {
		return err
	}
	var queue leapmuxv1.ListAgentInputQueueResponse
	if checkErr := readRequestAlertReceipt(ctx, c, coordinator, inputID, &queue); checkErr == nil {
		if queue.GetAcceptedSeq() > 0 {
			return nil
		}
		exact := findQueuedInput(queue.GetSnapshot(), inputID)
		if failure := queuedInputDeliveryFailure(exact); failure != nil {
			return failure
		}
		if requestAlertAlreadyDispatching(exact) {
			return nil
		}
	}
	return err
}

func requestAlertAlreadyDispatching(item *leapmuxv1.QueuedAgentInput) bool {
	state := item.GetState()
	return state == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING ||
		state == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO
}

func readRequestAlertReceipt(ctx context.Context, c control.Peer, coordinator resolve.SelfInfo, inputID string, queue *leapmuxv1.ListAgentInputQueueResponse) error {
	return callInnerRPC(ctx, c, coordinator.WorkerID, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure,
		&leapmuxv1.ListAgentInputQueueRequest{AgentId: coordinator.TabID, ReplyInputId: inputID}, queue)
}
