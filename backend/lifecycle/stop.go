package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// ValidateDirectorySelection refuses another account, mode, or containing
// instance before a command reads or changes that instance's resources.
func ValidateDirectorySelection(role Role, canonical string) error {
	if _, err := ParseRole(role.String()); err != nil {
		return err
	}
	owner, err := VerifyOwnership(canonical)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	expected := NewDirectoryOwner(role, canonical)
	if owner.movedTo(expected, role, canonical) {
		// The next command that takes the data lock adopts the directory.
		return nil
	}
	if owner.AccountID != expected.AccountID || owner.Mode != role || owner.DataDirectory != canonical || owner.OwnerMode != role || owner.OwnerDataDir != canonical {
		return &OwnershipConflict{OwningMode: owner.OwnerMode, OwningRoot: owner.OwnerDataDir, Component: owner.Mode, Path: canonical}
	}
	return nil
}

// ShutdownTimeout is how long an instance may take to finish its shutdown
// after a stop request or SIGTERM. launchd and systemd send SIGKILL to an
// instance that outlives it after SIGTERM, and `stop` waits that long by
// default.
const ShutdownTimeout = 3 * time.Minute

// ShutdownDrainTimeout is how long after its start a shutdown may wait for
// work to finish. Every wait of the shutdown ends by then, at its own limit or
// at this one, so every step that persists state starts before it: a database
// write, a database close, the runtime record, a lock release. The time from
// here to ShutdownTimeout, at least one minute, is the reserve for those
// steps, because a SIGKILL ends the steps that it interrupts.
//
// Each mode holds one drain.Deadline with this budget for its shutdown, and a
// combined instance shares one between its Hub and its Worker.
const ShutdownDrainTimeout = 2 * time.Minute

// Stop requests authenticated shutdown and waits for the runtime lock to be
// released after the complete application join. The result reports whether
// the command found an active runtime. It never terminates a process by PID.
func Stop(ctx context.Context, role Role, dataDirectory string) (bool, error) {
	return stopWithRequester(ctx, role, dataDirectory, RequestStop)
}

// StopAttempt refuses a replacement even if the first endpoint closes
// without replying and discovery reads a different runtime record.
func StopAttempt(ctx context.Context, role Role, dataDirectory, attemptID string) (bool, error) {
	if attemptID == "" {
		return false, errors.New("a stop requires a nonempty attempt ID")
	}
	return stopWithRequester(ctx, role, dataDirectory, func(ctx context.Context, r RuntimeRecord) (StopResponse, error) {
		if r.AttemptID != attemptID {
			return StopResponse{}, errors.New("the running attempt changed before shutdown")
		}
		return RequestStop(ctx, r)
	})
}

func stopWithRequester(ctx context.Context, role Role, dataDirectory string, request func(context.Context, RuntimeRecord) (StopResponse, error)) (bool, error) {
	var response StopResponse
	var record RuntimeRecord
	paths, responded, wasActive, err := requestRunningInstance(ctx, role, dataDirectory, "stop", func(r RuntimeRecord) error {
		resp, reqErr := request(ctx, r)
		if reqErr != nil {
			return reqErr
		}
		record = r
		response = resp
		return nil
	})
	if err != nil {
		return wasActive, err
	}
	if !responded {
		return wasActive, nil
	}
	if !response.Accepted || response.AttemptID != record.AttemptID {
		return true, fmt.Errorf("the instance refused the stop request for this attempt")
	}
	if err := WaitForRuntimeRelease(ctx, paths); err != nil {
		return true, fmt.Errorf("shutdown could not be confirmed: %w", err)
	}
	return true, nil
}

// Reconnect discovers a live Worker instance in dataDirectory via its runtime
// lock and asks it to wake its Hub reconnect loop immediately.
//
// Returns (true, nil) ONLY when RequestReconnect receives an accepted response
// matching the inspected AttemptID. Returns (false, nil) whenever the runtime
// lock is not held (including if an exiting instance releases it mid-retry),
// and returns (false, ErrInstanceStopping) if the instance is already shutting
// down.
func Reconnect(ctx context.Context, role Role, dataDirectory string) (bool, error) {
	return ReconnectWithOptions(ctx, role, dataDirectory, ReconnectOptions{})
}

// ReconnectWithOptions discovers a live Worker instance in dataDirectory via
// its runtime lock, applies opts (such as an updated display name), and wakes
// its Hub reconnect loop immediately.
func ReconnectWithOptions(ctx context.Context, role Role, dataDirectory string, opts ReconnectOptions) (bool, error) {
	return reconnectWithRequester(ctx, role, dataDirectory, func(reqCtx context.Context, record RuntimeRecord) (ReconnectResponse, error) {
		return RequestReconnectWithOptions(reqCtx, record, opts)
	})
}

func reconnectWithRequester(ctx context.Context, role Role, dataDirectory string, request func(context.Context, RuntimeRecord) (ReconnectResponse, error)) (bool, error) {
	var response ReconnectResponse
	var record RuntimeRecord
	_, responded, _, err := requestRunningInstance(ctx, role, dataDirectory, "reconnect", func(r RuntimeRecord) error {
		resp, reqErr := request(ctx, r)
		if reqErr != nil {
			return reqErr
		}
		record = r
		response = resp
		return nil
	})
	if err != nil || !responded {
		return false, err
	}
	if response.Accepted && response.AttemptID == record.AttemptID {
		return true, nil
	}
	return false, fmt.Errorf("the instance refused the reconnect request for this attempt")
}

// requestRunningInstance probes the runtime lock, reads and verifies the
// runtime record against expected identity, and calls send with retry across
// retryable control-endpoint publication errors.
//
// responded is true only when send returned nil. wasActive records whether the
// runtime lock was observed held during at least one iteration.
func requestRunningInstance(
	ctx context.Context,
	role Role,
	dataDirectory string,
	action string,
	send func(RuntimeRecord) error,
) (Paths, bool, bool, error) {
	canonical, err := CanonicalDir(dataDirectory)
	if err != nil {
		return Paths{}, false, false, err
	}
	if err := ValidateDirectorySelection(role, canonical); err != nil {
		return Paths{}, false, false, err
	}
	paths := pathsFor(canonical)
	expected := NewInstanceID(CurrentAccountID(), role, canonical)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	wasActive := false

	for {
		held, err := ProbeRuntimeLock(paths)
		if err != nil {
			return paths, false, wasActive, err
		}
		if !held {
			return paths, false, wasActive, nil
		}
		wasActive = true
		record, err := ReadRuntimeRecord(paths.RuntimeRecord)
		if err == nil {
			if record.InstanceID != expected.String() || record.DataDir != canonical || record.Mode != role {
				return paths, false, wasActive, fmt.Errorf("the runtime record belongs to another instance")
			}
			err = send(record)
			if err == nil {
				return paths, true, true, nil
			}
			if errors.Is(err, ErrInstanceStopping) {
				return paths, false, false, ErrInstanceStopping
			}
		}
		if !retryableControlPublication(err) {
			return paths, false, wasActive, fmt.Errorf("the instance did not accept the %s request: %w", action, err)
		}
		select {
		case <-ctx.Done():
			return paths, false, wasActive, fmt.Errorf("the instance did not accept the %s request before its wait ended: %w", action, errors.Join(ctx.Err(), err))
		case <-ticker.C:
		}
	}
}

func retryableControlPublication(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrUnresponsive)
}
