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
	// ClientForOwner returns the authenticated WorkerManagementServiceClient
	// for ownerUserID. Required.
	ClientForOwner func(ownerUserID string) (leapmuxv1connect.WorkerManagementServiceClient, error)

	// IsWorkerLinkedElsewhere reports whether workerID is already associated
	// with a different SSH host record than sshHostID. Optional.
	IsWorkerLinkedElsewhere func(ctx context.Context, ownerUserID, sshHostID, workerID string) (bool, error)

	// PersistWorkerID stores the association between sshHostID and workerID.
	// Optional.
	PersistWorkerID func(ctx context.Context, ownerUserID, sshHostID, workerID string) error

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
// remote Hub's ConnectRPC WorkerManagementService. Both Desktop Distributed mode
// and CLI Distributed mode use it so registration minting, idempotent key
// revocation, Worker validation, and online-wait backoff stay uniform.
type ConnectRegistrationCallbacks struct {
	clientForOwner          func(ownerUserID string) (leapmuxv1connect.WorkerManagementServiceClient, error)
	isWorkerLinkedElsewhere func(ctx context.Context, ownerUserID, sshHostID, workerID string) (bool, error)
	persistWorkerID         func(ctx context.Context, ownerUserID, sshHostID, workerID string) error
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
		clientForOwner:          cfg.ClientForOwner,
		isWorkerLinkedElsewhere: cfg.IsWorkerLinkedElsewhere,
		persistWorkerID:         cfg.PersistWorkerID,
		initialDelay:            initial,
		maxDelay:                maxDelay,
		maxElapsed:              maxElapsed,
		clock:                   clk,
	}
}

func (c *ConnectRegistrationCallbacks) resolveClient(ownerUserID string) (leapmuxv1connect.WorkerManagementServiceClient, error) {
	if c == nil || c.clientForOwner == nil {
		return nil, errors.New("worker management client resolver is not configured")
	}
	client, err := c.clientForOwner(ownerUserID)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("worker management client is nil")
	}
	return client, nil
}

func (c *ConnectRegistrationCallbacks) MintRegistrationKey(ctx context.Context, ownerUserID, _ string) (string, string, error) {
	client, err := c.resolveClient(ownerUserID)
	if err != nil {
		return "", "", err
	}
	resp, err := client.CreateRegistrationKey(ctx, &leapmuxv1.CreateRegistrationKeyRequest{})
	if err != nil {
		return "", "", fmt.Errorf("mint registration key on remote Hub: %w", err)
	}
	key := resp.GetRegistrationKey()
	if key == "" {
		return "", "", errors.New("remote Hub returned an empty registration key")
	}
	return key, key, nil
}

func (c *ConnectRegistrationCallbacks) RevokeRegistrationKey(ctx context.Context, ownerUserID, keyID string) error {
	if keyID == "" {
		return nil
	}
	client, err := c.resolveClient(ownerUserID)
	if err != nil {
		return err
	}
	_, err = client.RevokeRegistrationKey(ctx, &leapmuxv1.RevokeRegistrationKeyRequest{
		RegistrationKey: keyID,
	})
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	return err
}

func (c *ConnectRegistrationCallbacks) CheckWorkerExists(ctx context.Context, ownerUserID, sshHostID, workerID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	client, err := c.resolveClient(ownerUserID)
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
		linked, err := c.isWorkerLinkedElsewhere(ctx, ownerUserID, sshHostID, workerID)
		if err != nil {
			return false, err
		}
		if linked {
			return false, nil
		}
	}
	return true, nil
}

func (c *ConnectRegistrationCallbacks) SetWorkerID(ctx context.Context, ownerUserID, sshHostID, workerID string) error {
	if c == nil || c.persistWorkerID == nil {
		return nil
	}
	return c.persistWorkerID(ctx, ownerUserID, sshHostID, workerID)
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

func (c *ConnectRegistrationCallbacks) WaitWorkerOnline(ctx context.Context, ownerUserID, workerID string) error {
	if workerID == "" {
		return nil
	}
	client, err := c.resolveClient(ownerUserID)
	if err != nil {
		return err
	}

	var deadlineCh <-chan time.Time
	if c.maxElapsed > 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			deadlineTimer := c.clock.NewTimer(c.maxElapsed, WaitOnlineDeadlineTimerTag)
			defer deadlineTimer.Stop()
			deadlineCh = deadlineTimer.C
		}
	}

	delay := c.initialDelay
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadlineCh:
			return context.DeadlineExceeded
		default:
		}

		resp, err := client.GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
		if err == nil {
			if resp.GetWorker().GetOnline() {
				return nil
			}
		} else if isPermanentConnectError(err) {
			return err
		}

		timer := c.clock.NewTimer(delay, WaitOnlinePollTimerTag)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-deadlineCh:
			timer.Stop()
			return context.DeadlineExceeded
		case <-timer.C:
		}

		next := time.Duration(float64(delay) * 1.5)
		if next > c.maxDelay {
			next = c.maxDelay
		}
		delay = next
	}
}
