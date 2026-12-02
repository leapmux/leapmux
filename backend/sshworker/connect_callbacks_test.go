package sshworker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

type fakeWorkerMgmtClient struct {
	leapmuxv1connect.WorkerManagementServiceClient

	mu           sync.Mutex
	createFn     func(context.Context, *leapmuxv1.CreateRegistrationKeyRequest) (*leapmuxv1.CreateRegistrationKeyResponse, error)
	revokeFn     func(context.Context, *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error)
	getWorkerFn  func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error)
	revokedKeys  []string
	getWorkerIDs []string
}

func (f *fakeWorkerMgmtClient) CreateRegistrationKey(ctx context.Context, req *leapmuxv1.CreateRegistrationKeyRequest) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
	if f.createFn != nil {
		return f.createFn(ctx, req)
	}
	return &leapmuxv1.CreateRegistrationKeyResponse{RegistrationKey: "lmx_reg_123"}, nil
}

func (f *fakeWorkerMgmtClient) RevokeRegistrationKey(ctx context.Context, req *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
	f.mu.Lock()
	f.revokedKeys = append(f.revokedKeys, req.GetRegistrationKey())
	fn := f.revokeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return &leapmuxv1.RevokeRegistrationKeyResponse{}, nil
}

func (f *fakeWorkerMgmtClient) GetWorker(ctx context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
	f.mu.Lock()
	f.getWorkerIDs = append(f.getWorkerIDs, req.GetWorkerId())
	fn := f.getWorkerFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: req.GetWorkerId(), Online: true}}, nil
}

func TestConnectRegistrationCallbacks_MintRevokeAndCheck(t *testing.T) {
	t.Parallel()

	client := &fakeWorkerMgmtClient{}
	linkedElsewhere := false
	var linkErr error

	cb := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{
		Client: client,
		IsWorkerLinkedElsewhere: func(_ context.Context, sshHostID, workerID string) (bool, error) {
			return linkedElsewhere && sshHostID == "host-b" && workerID == "wrk-1", linkErr
		},
	})

	// Missing client returns a clear error.
	nilCB := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{})
	_, err := nilCB.MintRegistrationKey(context.Background())
	require.Error(t, err)

	// MintRegistrationKey returns key and rejects empty key.
	regKey, err := cb.MintRegistrationKey(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "lmx_reg_123", regKey)

	client.createFn = func(context.Context, *leapmuxv1.CreateRegistrationKeyRequest) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
		return &leapmuxv1.CreateRegistrationKeyResponse{RegistrationKey: ""}, nil
	}
	_, err = cb.MintRegistrationKey(context.Background())
	require.Error(t, err)

	// RevokeRegistrationKey ignores empty key and treats CodeNotFound as idempotent success.
	require.NoError(t, cb.RevokeRegistrationKey(context.Background(), ""))
	client.revokeFn = func(context.Context, *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
		return nil, connect.NewError(connect.CodeNotFound, "already gone")
	}
	require.NoError(t, cb.RevokeRegistrationKey(context.Background(), "lmx_reg_old"))
	assert.Equal(t, []string{"lmx_reg_old"}, client.revokedKeys)

	client.revokeFn = func(context.Context, *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, "hub unavailable")
	}
	require.Error(t, cb.RevokeRegistrationKey(context.Background(), "lmx_reg_err"))

	// CheckWorkerExists handles empty ID, CodeNotFound, nil worker, link conflict, and link error.
	exists, err := cb.CheckWorkerExists(context.Background(), "host-a", "")
	require.NoError(t, err)
	assert.False(t, exists)

	exists, err = cb.CheckWorkerExists(context.Background(), "host-a", "wrk-1")
	require.NoError(t, err)
	assert.True(t, exists)

	linkedElsewhere = true
	exists, err = cb.CheckWorkerExists(context.Background(), "host-b", "wrk-1")
	require.NoError(t, err)
	assert.False(t, exists)

	linkErr = errors.New("store read error")
	_, err = cb.CheckWorkerExists(context.Background(), "host-b", "wrk-1")
	require.ErrorContains(t, err, "store read error")
	linkErr = nil
	linkedElsewhere = false

	client.getWorkerFn = func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
		return &leapmuxv1.GetWorkerResponse{Worker: nil}, nil
	}
	exists, err = cb.CheckWorkerExists(context.Background(), "host-a", "wrk-1")
	require.NoError(t, err)
	assert.False(t, exists)

	client.getWorkerFn = func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
		return nil, connect.NewError(connect.CodeNotFound, "missing")
	}
	exists, err = cb.CheckWorkerExists(context.Background(), "host-a", "wrk-1")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestConnectRegistrationCallbacks_WaitWorkerOnlineBackoffPermanentAndDeadline(t *testing.T) {
	t.Parallel()

	t.Run("retries transient error and offline state with 1.5x exponential backoff until online", func(t *testing.T) {
		t.Parallel()
		clk := testutil.NewQuartzMock(t)
		pollTrap := clk.Trap().NewTimer(WaitOnlinePollTimerTag)
		defer pollTrap.Close()

		attempts := 0
		client := &fakeWorkerMgmtClient{
			getWorkerFn: func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
				attempts++
				switch attempts {
				case 1:
					return nil, connect.NewError(connect.CodeUnavailable, "transient blip")
				case 2:
					return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "wrk-1", Online: false}}, nil
				case 3:
					return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "wrk-1", Online: false}}, nil
				default:
					return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "wrk-1", Online: true}}, nil
				}
			},
		}

		cb := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{
			Client:                 client,
			WaitOnlineInitialDelay: 200 * time.Millisecond,
			WaitOnlineMaxDelay:     400 * time.Millisecond,
			Clock:                  clk,
		})

		ctx := testutil.DeadlineContext(t)

		errCh := make(chan error, 1)
		go func() {
			errCh <- cb.WaitWorkerOnline(ctx, "wrk-1")
		}()

		d1 := testutil.WaitForTimer(t, ctx, pollTrap)
		assert.Equal(t, 200*time.Millisecond, d1)
		clk.Advance(d1).MustWait(ctx)

		d2 := testutil.WaitForTimer(t, ctx, pollTrap)
		assert.Equal(t, 300*time.Millisecond, d2)
		clk.Advance(d2).MustWait(ctx)

		// 300ms * 1.5 = 450ms, capped to WaitOnlineMaxDelay = 400ms.
		d3 := testutil.WaitForTimer(t, ctx, pollTrap)
		assert.Equal(t, 400*time.Millisecond, d3)
		clk.Advance(d3).MustWait(ctx)

		require.NoError(t, <-errCh)
		assert.Equal(t, 4, attempts)
	})

	t.Run("fails fast on permanent ConnectRPC error without waiting for a poll timer", func(t *testing.T) {
		t.Parallel()
		clk := testutil.NewQuartzMock(t)
		client := &fakeWorkerMgmtClient{
			getWorkerFn: func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
				return nil, connect.NewError(connect.CodePermissionDenied, "denied")
			},
		}
		cb := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{
			Client: client,
			Clock:  clk,
		})

		err := cb.WaitWorkerOnline(context.Background(), "wrk-1")
		require.Error(t, err)
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		assert.Len(t, client.getWorkerIDs, 1)
	})

	t.Run("enforces WaitOnlineMaxElapsed when context carries no deadline", func(t *testing.T) {
		t.Parallel()
		clk := testutil.NewQuartzMock(t)
		pollTrap := clk.Trap().NewTimer(WaitOnlinePollTimerTag)
		defer pollTrap.Close()

		client := &fakeWorkerMgmtClient{
			getWorkerFn: func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "wrk-1", Online: false}}, nil
			},
		}
		cb := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{
			Client:                 client,
			WaitOnlineInitialDelay: 200 * time.Millisecond,
			WaitOnlineMaxDelay:     2 * time.Second,
			WaitOnlineMaxElapsed:   450 * time.Millisecond,
			Clock:                  clk,
		})

		ctx := testutil.DeadlineContext(t)

		errCh := make(chan error, 1)
		go func() {
			errCh <- cb.WaitWorkerOnline(context.Background(), "wrk-1")
		}()

		d1 := testutil.WaitForTimer(t, ctx, pollTrap)
		assert.Equal(t, 200*time.Millisecond, d1)
		clk.Advance(d1).MustWait(ctx)

		d2 := testutil.WaitForTimer(t, ctx, pollTrap)
		assert.Equal(t, 300*time.Millisecond, d2)
		// Advance to 450ms (strictly before d2 at 500ms) so the deadline timer fires.
		clk.Advance(250 * time.Millisecond).MustWait(ctx)

		err := <-errCh
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("stops waiting on context cancellation", func(t *testing.T) {
		t.Parallel()
		clk := testutil.NewQuartzMock(t)
		pollTrap := clk.Trap().NewTimer(WaitOnlinePollTimerTag)
		defer pollTrap.Close()

		client := &fakeWorkerMgmtClient{
			getWorkerFn: func(context.Context, *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "wrk-1", Online: false}}, nil
			},
		}
		cb := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{
			Client: client,
			Clock:  clk,
		})

		waitCtx, waitCancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			errCh <- cb.WaitWorkerOnline(waitCtx, "wrk-1")
		}()

		testCtx := testutil.DeadlineContext(t)
		_ = testutil.WaitForTimer(t, testCtx, pollTrap)
		waitCancel()

		require.ErrorIs(t, <-errCh, context.Canceled)
	})

	t.Run("cancels a stalled GetWorker RPC when WaitOnlineMaxElapsed expires", func(t *testing.T) {
		t.Parallel()
		clk := testutil.NewQuartzMock(t)
		deadlineTrap := clk.Trap().NewTimer(WaitOnlineDeadlineTimerTag)
		defer deadlineTrap.Close()

		rpcEntered := make(chan struct{})
		rpcCanceled := make(chan error, 1)
		client := &fakeWorkerMgmtClient{
			getWorkerFn: func(rpcCtx context.Context, _ *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
				close(rpcEntered)
				<-rpcCtx.Done()
				rpcCanceled <- rpcCtx.Err()
				return nil, connect.NewError(connect.CodeCanceled, rpcCtx.Err().Error())
			},
		}
		cb := NewConnectRegistrationCallbacks(ConnectRegistrationCallbacksConfig{
			Client:                 client,
			WaitOnlineInitialDelay: 200 * time.Millisecond,
			WaitOnlineMaxDelay:     2 * time.Second,
			WaitOnlineMaxElapsed:   450 * time.Millisecond,
			Clock:                  clk,
		})

		callCtx, callCancel := context.WithCancel(context.Background())
		t.Cleanup(callCancel)
		errCh := make(chan error, 1)
		go func() {
			errCh <- cb.WaitWorkerOnline(callCtx, "wrk-1")
		}()

		testCtx := testutil.DeadlineContext(t)
		assert.Equal(t, 450*time.Millisecond, testutil.WaitForTimer(t, testCtx, deadlineTrap))
		select {
		case <-rpcEntered:
		case <-testCtx.Done():
			t.Fatal("GetWorker was not invoked")
		}

		clk.Advance(450 * time.Millisecond).MustWait(testCtx)

		select {
		case err := <-errCh:
			require.ErrorIs(t, err, context.DeadlineExceeded)
		case <-testCtx.Done():
			t.Fatal("WaitWorkerOnline did not cancel stalled GetWorker RPC when WaitOnlineMaxElapsed expired")
		}
		select {
		case rpcErr := <-rpcCanceled:
			require.Error(t, rpcErr)
		case <-testCtx.Done():
			t.Fatal("GetWorker RPC context was not canceled")
		}
	})
}
