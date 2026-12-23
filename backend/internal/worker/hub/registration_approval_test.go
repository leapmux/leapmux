package hub

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

const (
	approvalPending  = leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING
	approvalApproved = leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_APPROVED
	approvalDenied   = leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_DENIED
)

// approvalHub plays the Hub. It answers each call with the next step, and the last step
// repeats.
type approvalHub struct {
	leapmuxv1connect.UnimplementedWorkerConnectorServiceHandler
	requests []error
	polls    []approvalStep

	requestCount, pollCount int
	keys                    map[string]bool
}

type approvalStep struct {
	state leapmuxv1.RegistrationApprovalState
	err   error
}

func step[T any](steps []T, count *int) T {
	current := steps[min(*count, len(steps)-1)]
	*count++
	return current
}

func (h *approvalHub) recordKey(ctx context.Context) {
	info, _ := connect.CallInfoForClientContext(ctx)
	if h.keys == nil {
		h.keys = map[string]bool{}
	}
	h.keys[info.RequestHeader().Get("Authorization")] = true
}

func (h *approvalHub) RequestRegistrationApproval(ctx context.Context, _ *leapmuxv1.RequestRegistrationApprovalRequest) (*leapmuxv1.RequestRegistrationApprovalResponse, error) {
	h.recordKey(ctx)
	if err := step(h.requests, &h.requestCount); err != nil {
		return nil, err
	}
	return &leapmuxv1.RequestRegistrationApprovalResponse{
		UserCode: "ABC-234", ApprovalUrl: "https://hub.example/?registerWorker=ABC-234", ExpiresInSeconds: 600, PollIntervalSeconds: 3,
	}, nil
}

func (h *approvalHub) PollRegistrationApproval(ctx context.Context, _ *leapmuxv1.PollRegistrationApprovalRequest) (*leapmuxv1.PollRegistrationApprovalResponse, error) {
	h.recordKey(ctx)
	next := step(h.polls, &h.pollCount)
	if next.err != nil {
		return nil, next.err
	}
	return &leapmuxv1.PollRegistrationApprovalResponse{State: next.state, ApprovedBy: "alice"}, nil
}

type approvalRun struct {
	result  ApprovedRegistration
	err     error
	prompts []RegistrationApprovalPrompt
	took    time.Duration
}

// awaitInBubble runs one wait on the virtual clock of a synctest bubble.
func awaitInBubble(t *testing.T, hub *approvalHub, check func(t *testing.T, run approvalRun)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		var run approvalRun
		start := time.Now()
		run.result, run.err = awaitApprovalWithClient(t.Context(), hub, quartz.NewReal(), newFastBackoff(), RegistrationApprovalOptions{
			Prompt: func(prompt RegistrationApprovalPrompt) { run.prompts = append(run.prompts, prompt) },
		})
		run.took = time.Since(start)
		check(t, run)
	})
}

func TestAwaitApproval_ReturnsTheKeyThatTheUserApproved(t *testing.T) {
	t.Parallel()
	unreachable := connect.NewError(connect.CodeUnavailable, "hub restarts")
	hub := &approvalHub{
		requests: []error{unreachable, nil},
		polls:    []approvalStep{{state: approvalPending}, {err: unreachable}, {state: approvalPending}, {state: approvalApproved}},
	}
	awaitInBubble(t, hub, func(t *testing.T, run approvalRun) {
		require.NoError(t, run.err)
		assert.Equal(t, "alice", run.result.ApprovedBy)
		assert.Equal(t, []RegistrationApprovalPrompt{{UserCode: "ABC-234", URL: "https://hub.example/?registerWorker=ABC-234", ExpiresIn: 10 * time.Minute}}, run.prompts)
		assert.GreaterOrEqual(t, len(run.result.Key), 40)
		assert.Equal(t, map[string]bool{"Bearer " + run.result.Key: true}, hub.keys, "each call presents the one key")
		assert.Equal(t, 4, hub.pollCount)
		assert.InDelta(t, 12, run.took.Seconds(), 1, "the Worker polls at the interval of the Hub")
	})
}

func TestAwaitApproval_EndsWithoutAKey(t *testing.T) {
	t.Parallel()
	unreachable := connect.NewError(connect.CodeUnavailable, "hub is gone")
	refused := connect.NewError(connect.CodePermissionDenied, "a proxy refused")
	for name, tc := range map[string]struct {
		polls []approvalStep
		want  error
		took  time.Duration
	}{
		"the user denied it":                 {[]approvalStep{{state: approvalPending}, {state: approvalDenied}}, ErrApprovalDenied, 6 * time.Second},
		"the code expired":                   {[]approvalStep{{err: connect.NewError(connect.CodeNotFound, "expired")}}, ErrApprovalExpired, 3 * time.Second},
		"a permanent refusal":                {[]approvalStep{{err: refused}}, refused, 3 * time.Second},
		"nobody decided, and no Hub says so": {[]approvalStep{{state: approvalPending}}, ErrApprovalExpired, 11 * time.Minute},
		"the Hub went away for good":         {[]approvalStep{{err: unreachable}}, unreachable, 11 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			awaitInBubble(t, &approvalHub{requests: []error{nil}, polls: tc.polls}, func(t *testing.T, run approvalRun) {
				require.ErrorIs(t, run.err, tc.want)
				assert.Empty(t, run.result)
				assert.InDelta(t, tc.took.Seconds(), run.took.Seconds(), 1)
			})
		})
	}
}

func TestAwaitApproval_TheHubGivesNoCode(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeResourceExhausted, connect.CodeUnimplemented, connect.CodeInvalidArgument} {
		t.Run(code.String(), func(t *testing.T) {
			hub := &approvalHub{requests: []error{connect.NewError(code, "refused")}}
			awaitInBubble(t, hub, func(t *testing.T, run approvalRun) {
				assert.Equal(t, code, connect.CodeOf(run.err))
				assert.Equal(t, 1, hub.requestCount, "a retry cannot change this answer")
				assert.Empty(t, run.prompts)
			})
		})
	}
	t.Run("out of reach until the deadline", func(t *testing.T) {
		hub := &approvalHub{requests: []error{connect.NewError(connect.CodeUnavailable, "no route")}}
		awaitInBubble(t, hub, func(t *testing.T, run approvalRun) {
			require.ErrorIs(t, run.err, context.DeadlineExceeded)
			require.ErrorContains(t, run.err, "no route")
			assert.InDelta(t, DefaultRegistrationDeadline.Seconds(), run.took.Seconds(), 1)
			assert.Empty(t, run.prompts)
		})
	})
}

func TestAwaitApproval_ACancelledWaitEndsAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		start := time.Now()
		_, err := awaitApprovalWithClient(ctx, &approvalHub{requests: []error{nil}, polls: []approvalStep{{state: approvalPending}}},
			quartz.NewReal(), newFastBackoff(), RegistrationApprovalOptions{Prompt: func(RegistrationApprovalPrompt) { cancel(errors.New("interrupted")) }})
		require.ErrorIs(t, err, context.Canceled)
		assert.Zero(t, time.Since(start))
	})
}
