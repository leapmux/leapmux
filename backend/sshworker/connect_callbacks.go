package sshworker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
)

const (
	// WaitOnlinePollTimerTag tags the quartz timer used between WaitWorkerOnline
	// GetWorker polls so tests can drive backoff deterministically.
	WaitOnlinePollTimerTag = "sshworker.wait_worker_online"

	// WaitOnlineDeadlineTimerTag tags the quartz timer that enforces the default
	// WaitWorkerOnline maximum wait duration when the caller passes no deadline.
	WaitOnlineDeadlineTimerTag = "sshworker.wait_worker_online_deadline"

	// DefaultWaitOnlineInitialDelay is the initial poll interval in
	// ConnectRegistrationCallbacks.WaitWorkerOnline.
	DefaultWaitOnlineInitialDelay = 200 * time.Millisecond

	// DefaultWaitOnlineMaxDelay caps the exponential poll backoff in
	// ConnectRegistrationCallbacks.WaitWorkerOnline.
	DefaultWaitOnlineMaxDelay = 2 * time.Second

	// DefaultWaitOnlineMaxElapsed caps WaitWorkerOnline when ctx has no deadline.
	DefaultWaitOnlineMaxElapsed = 3 * time.Minute
)

// ConnectRegistrationCallbacksConfig configures a ConnectRegistrationCallbacks
// adapter backed by a remote Hub's WorkerManagementService.
type ConnectRegistrationCallbacksConfig struct {
	// Client is the authenticated WorkerManagementServiceClient for the Hub.
	// Required.
	Client leapmuxv1connect.WorkerManagementServiceClient

	// IsWorkerLinkedElsewhere reports whether workerID is already associated
	// with a different SSH host record than sshHostID. Optional.
	IsWorkerLinkedElsewhere func(ctx context.Context, sshHostID, workerID string) (bool, error)

	// WaitOnlineInitialDelay overrides DefaultWaitOnlineInitialDelay.
	WaitOnlineInitialDelay time.Duration

	// WaitOnlineMaxDelay overrides DefaultWaitOnlineMaxDelay.
	WaitOnlineMaxDelay time.Duration

	// WaitOnlineMaxElapsed overrides DefaultWaitOnlineMaxElapsed.
	WaitOnlineMaxElapsed time.Duration

	// Clock overrides real time for deterministic backoff and deadline tests.
	Clock quartz.Clock
}

// ConnectRegistrationCallbacks implements RegistrationCallbacks against a
// remote Hub's ConnectRPC WorkerManagementService for CLI local SSH
// supervision, handling registration minting, idempotent key revocation,
// Worker validation, and online-wait backoff.
type ConnectRegistrationCallbacks struct {
	client                  leapmuxv1connect.WorkerManagementServiceClient
	isWorkerLinkedElsewhere func(ctx context.Context, sshHostID, workerID string) (bool, error)
	initialDelay            time.Duration
	maxDelay                time.Duration
	maxElapsed              time.Duration
	clock                   quartz.Clock
}

var _ RegistrationCallbacks = (*ConnectRegistrationCallbacks)(nil)

// NewConnectRegistrationCallbacks creates a ConnectRegistrationCallbacks adapter
// from cfg, filling default timings and clock where omitted.
func NewConnectRegistrationCallbacks(cfg ConnectRegistrationCallbacksConfig) *ConnectRegistrationCallbacks {
	initial := cfg.WaitOnlineInitialDelay
	if initial <= 0 {
		initial = DefaultWaitOnlineInitialDelay
	}
	maxDelay := cfg.WaitOnlineMaxDelay
	if maxDelay <= 0 {
		maxDelay = DefaultWaitOnlineMaxDelay
	}
	if maxDelay < initial {
		maxDelay = initial
	}
	maxElapsed := cfg.WaitOnlineMaxElapsed
	if maxElapsed <= 0 {
		maxElapsed = DefaultWaitOnlineMaxElapsed
	}
	clk := cfg.Clock
	if clk == nil {
		clk = quartz.NewReal()
	}
	return &ConnectRegistrationCallbacks{
		client:                  cfg.Client,
		isWorkerLinkedElsewhere: cfg.IsWorkerLinkedElsewhere,
		initialDelay:            initial,
		maxDelay:                maxDelay,
		maxElapsed:              maxElapsed,
		clock:                   clk,
	}
}

func (c *ConnectRegistrationCallbacks) requireClient() (leapmuxv1connect.WorkerManagementServiceClient, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("worker management client is not configured")
	}
	return c.client, nil
}

func (c *ConnectRegistrationCallbacks) MintRegistrationKey(ctx context.Context) (string, error) {
	client, err := c.requireClient()
	if err != nil {
		return "", err
	}
	resp, err := client.CreateRegistrationKey(ctx, &leapmuxv1.CreateRegistrationKeyRequest{})
	if err != nil {
		return "", fmt.Errorf("mint registration key on remote Hub: %w", err)
	}
	key := resp.GetRegistrationKey()
	if key == "" {
		return "", errors.New("remote Hub returned an empty registration key")
	}
	return key, nil
}

func (c *ConnectRegistrationCallbacks) RevokeRegistrationKey(ctx context.Context, registrationKey string) error {
	if registrationKey == "" {
		return nil
	}
	client, err := c.requireClient()
	if err != nil {
		return err
	}
	_, err = client.RevokeRegistrationKey(ctx, &leapmuxv1.RevokeRegistrationKeyRequest{
		RegistrationKey: registrationKey,
	})
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	return err
}

func (c *ConnectRegistrationCallbacks) CheckWorkerExists(ctx context.Context, sshHostID, workerID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	client, err := c.requireClient()
	if err != nil {
		return false, err
	}
	resp, err := client.GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	if resp.GetWorker() == nil {
		return false, nil
	}
	if c.isWorkerLinkedElsewhere != nil {
		linked, err := c.isWorkerLinkedElsewhere(ctx, sshHostID, workerID)
		if err != nil {
			return false, err
		}
		if linked {
			return false, nil
		}
	}
	return true, nil
}

func isPermanentConnectError(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated,
		connect.CodePermissionDenied,
		connect.CodeNotFound,
		connect.CodeInvalidArgument,
		connect.CodeFailedPrecondition:
		return true
	default:
		return false
	}
}

func (c *ConnectRegistrationCallbacks) WaitWorkerOnline(ctx context.Context, workerID string) error {
	if workerID == "" {
		return nil
	}
	client, err := c.requireClient()
	if err != nil {
		return err
	}

	waitCtx := ctx
	if c.maxElapsed > 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancelWait context.CancelCauseFunc
			waitCtx, cancelWait = context.WithCancelCause(ctx)
			deadlineTimer := c.clock.NewTimer(c.maxElapsed, WaitOnlineDeadlineTimerTag)
			doneWatch := make(chan struct{})
			go func() {
				defer close(doneWatch)
				select {
				case <-deadlineTimer.C:
					cancelWait(context.DeadlineExceeded)
				case <-waitCtx.Done():
				}
			}()
			defer func() {
				cancelWait(nil)
				deadlineTimer.Stop()
				<-doneWatch
			}()
		}
	}

	retry, err := backoffutil.NewRetry(c.initialDelay, c.maxDelay, 1.5, 0, 0)
	if err != nil {
		return err
	}
	for {
		if waitCtx.Err() != nil {
			return context.Cause(waitCtx)
		}

		resp, err := client.GetWorker(waitCtx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
		if waitCtx.Err() != nil {
			return context.Cause(waitCtx)
		}
		if err == nil {
			if resp.GetWorker().GetOnline() {
				return nil
			}
		} else if isPermanentConnectError(err) {
			return err
		}

		delay, _ := retry.Peek()
		retry.Commit()
		timer := c.clock.NewTimer(delay, WaitOnlinePollTimerTag)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			return context.Cause(waitCtx)
		case <-timer.C:
		}
	}
}
