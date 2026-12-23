package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/id"
)

var (
	// ErrApprovalDenied reports that a user refused to approve this machine.
	ErrApprovalDenied = errors.New("the registration was denied in LeapMux")
	// ErrApprovalExpired reports that nobody decided while the code was valid, or that
	// the Hub restarted and forgot the code.
	ErrApprovalExpired = errors.New("nobody approved the registration before its code expired")
)

// approvalPollTimerTag identifies the wait between two polls in a test.
const approvalPollTimerTag = "hub-approval-poll"

// approvalGrace is how much longer than the code the Worker waits, so that the Hub,
// which decides when the code expires, gives the answer.
const approvalGrace = time.Minute

// RegistrationApprovalPrompt is what a user needs to approve this machine.
type RegistrationApprovalPrompt struct {
	// UserCode is the code to compare or to type.
	UserCode string
	// URL opens the approval of the code in the app.
	URL string
	// ExpiresIn is how long the code stays valid.
	ExpiresIn time.Duration
}

// RegistrationApprovalOptions states how a machine asks for its approval.
type RegistrationApprovalOptions struct {
	// Prompt shows the code to the user. It runs once.
	Prompt func(RegistrationApprovalPrompt)
	// RequestDeadline limits the wait for the first answer of the Hub, retries
	// included. Zero applies DefaultRegistrationDeadline. It does not limit the wait
	// for the user, which ends when the code expires.
	RequestDeadline time.Duration
}

// ApprovedRegistration is a registration key that a user approved.
type ApprovedRegistration struct {
	Key string
	// ApprovedBy is the username of the account that the Worker will belong to.
	ApprovedBy string
}

// AwaitRegistrationApproval generates a registration key, and waits until a user approves
// it in the app. The key leaves this machine only in requests to the Hub, so no command
// line, no message, and no screen holds it.
func AwaitRegistrationApproval(ctx context.Context, endpoint *hubtransport.Endpoint, opts RegistrationApprovalOptions) (ApprovedRegistration, error) {
	return awaitApprovalWithClient(ctx, newConnectorClient(endpoint), quartz.NewReal(), newDefaultBackoff(), opts)
}

func awaitApprovalWithClient(
	ctx context.Context,
	client leapmuxv1connect.WorkerConnectorServiceClient,
	clock quartz.Clock,
	retry backoff,
	opts RegistrationApprovalOptions,
) (ApprovedRegistration, error) {
	key := id.Generate()
	asked, err := requestApproval(ctx, client, clock, retry, key, opts.RequestDeadline)
	if err != nil {
		return ApprovedRegistration{}, err
	}
	expiresIn := time.Duration(asked.GetExpiresInSeconds()) * time.Second
	opts.Prompt(RegistrationApprovalPrompt{UserCode: asked.GetUserCode(), URL: asked.GetApprovalUrl(), ExpiresIn: expiresIn})

	end := clock.Now().Add(expiresIn + approvalGrace)
	interval := max(time.Duration(asked.GetPollIntervalSeconds())*time.Second, time.Second)
	var lastFailure error
	for clock.Now().Before(end) {
		if !waitOrCancel(ctx, clock, interval, approvalPollTimerTag) {
			return ApprovedRegistration{}, withLastFailure(ctx.Err(), lastFailure)
		}
		polled, err := client.PollRegistrationApproval(bearerCall(ctx, key), &leapmuxv1.PollRegistrationApprovalRequest{})
		switch {
		case err == nil:
			lastFailure = nil
			switch polled.GetState() {
			case leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_APPROVED:
				return ApprovedRegistration{Key: key, ApprovedBy: polled.GetApprovedBy()}, nil
			case leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_DENIED:
				return ApprovedRegistration{}, ErrApprovalDenied
			case leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING,
				leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_UNSPECIFIED:
			}
		case connect.CodeOf(err) == connect.CodeNotFound:
			return ApprovedRegistration{}, ErrApprovalExpired
		case isApprovalRefusal(err):
			return ApprovedRegistration{}, fmt.Errorf("wait for the approval: %w", err)
		default:
			// The user can approve while the Hub is out of reach, so a failed poll ends
			// nothing.
			lastFailure = err
			slog.Debug("could not read the approval of this registration, retrying...", "error", err)
		}
	}
	return ApprovedRegistration{}, withLastFailure(ErrApprovalExpired, lastFailure)
}

// requestApproval asks the Hub for a code, and retries while the Hub is out of reach. The
// Hub returns the same code for the same key, so a lost answer costs nothing.
func requestApproval(
	ctx context.Context,
	client leapmuxv1connect.WorkerConnectorServiceClient,
	clock quartz.Clock,
	retry backoff,
	key string,
	deadline time.Duration,
) (*leapmuxv1.RequestRegistrationApprovalResponse, error) {
	if deadline == 0 {
		deadline = DefaultRegistrationDeadline
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	for {
		asked, err := client.RequestRegistrationApproval(bearerCall(ctx, key), &leapmuxv1.RequestRegistrationApprovalRequest{})
		if err == nil {
			return asked, nil
		}
		if isApprovalRefusal(err) || ctx.Err() != nil {
			return nil, fmt.Errorf("ask the Hub for a registration code: %w", err)
		}
		interval := retry.Next()
		slog.Warn("could not ask the Hub for a registration code, retrying...", "error", err, "backoff", interval)
		if !waitOrCancel(ctx, clock, interval, registerRetryTimerTag) {
			return nil, fmt.Errorf("ask the Hub for a registration code: %w", withLastFailure(ctx.Err(), err))
		}
	}
}

// bearerCall returns the context of a call that presents the registration key.
func bearerCall(ctx context.Context, key string) context.Context {
	callCtx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+key)
	return callCtx
}

// isApprovalRefusal reports an answer that a retry cannot change soon.
func isApprovalRefusal(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated, connect.CodePermissionDenied, connect.CodeInvalidArgument,
		connect.CodeFailedPrecondition, connect.CodeResourceExhausted, connect.CodeUnimplemented, connect.CodeNotFound:
		return true
	default:
		return false
	}
}
