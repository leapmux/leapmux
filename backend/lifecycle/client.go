package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/locallisten"
)

// ErrUnresponsive reports an instance whose runtime lock is held while
// its control endpoint does not answer: evidence says the process still
// exists, so "stopped" would be a guess, and a guess is what this
// package must not make.
var ErrUnresponsive = errors.New("the instance holds its runtime lock but does not answer its control endpoint")

// controlClient talks to one instance's control endpoint.
type controlClient struct {
	url   string
	token string
	http  *http.Client
}

// newControlClient builds a client for the endpoint at url, reachable
// through the local transport the URL identifies.
func newControlClient(url, token string) (*controlClient, error) {
	dial, err := locallisten.Dialer(url)
	if err != nil {
		return nil, err
	}
	return &controlClient{
		url:   url,
		token: token,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: locallisten.HTTPDialContext(dial),
			},
		},
	}, nil
}

// Status fetches the live snapshot.
func (c *controlClient) Status(ctx context.Context) (Status, error) {
	var status Status
	err := c.do(ctx, http.MethodGet, controlStatusPath, nil, &status)
	return status, err
}

// RequestStop posts the stop request with the expected instance and
// attempt identities, so the server can refuse a client that inspected
// a process this one replaced.
func (c *controlClient) RequestStop(ctx context.Context, req StopRequest) (StopResponse, error) {
	var resp StopResponse
	err := c.do(ctx, http.MethodPost, controlStopPath, req, &resp)
	return resp, err
}

// RequestReconnect posts an authenticated reconnect wakeup request.
func (c *controlClient) RequestReconnect(ctx context.Context, req ReconnectRequest) (ReconnectResponse, error) {
	var out ReconnectResponse
	status, refusalMsg, err := c.doStatus(ctx, http.MethodPost, controlReconnectPath, req, &out)
	if err != nil {
		return ReconnectResponse{}, err
	}
	if status == http.StatusOK {
		return out, nil
	}
	if status == http.StatusConflict && out.AttemptID == req.AttemptID && !out.Accepted && out.Stopping {
		return out, ErrInstanceStopping
	}
	msg := out.Error
	if msg == "" {
		msg = refusalMsg
	}
	return out, fmt.Errorf("lifecycle: the control endpoint refused (%d): %s", status, msg)
}

// do performs one authenticated request against the endpoint, treating any
// non-200 status as a refusal error.
func (c *controlClient) do(ctx context.Context, method, path string, body, out any) error {
	status, refusalMsg, err := c.doStatus(ctx, method, path, body, out)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("lifecycle: the control endpoint refused (%d): %s", status, refusalMsg)
	}
	return nil
}

// doStatus executes one authenticated request, decodes the JSON body into out
// (and extracts any standard refusal error string on non-200 replies), and
// returns the HTTP status code.
func (c *controlClient) doStatus(ctx context.Context, method, path string, body, out any) (int, string, error) {
	var reader *bytes.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, "", err
		}
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, "http://leapmux.local"+path, reader)
	if err != nil {
		return 0, "", err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, controlMaxBody))
		_ = json.Unmarshal(rawBody, out)
		var refusal struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rawBody, &refusal)
		return resp.StatusCode, refusal.Error, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, "", nil
}

// Observe reconciles the evidence about one instance into a Status:
// the persisted runtime record, the runtime lock, the authenticated
// endpoint, and the saved specification. A missing endpoint alone is
// never evidence that a process stopped.
//
// dataDirectory is the instance's canonical root. The returned Status
// identifies the process state the evidence supports, and holds
// ProcessUnresponsive with ErrUnresponsive when the lock is held and
// the endpoint stays silent.
func Observe(ctx context.Context, dataDirectory string) (Status, error) {
	canonical, err := CanonicalDir(dataDirectory)
	if err != nil {
		return Status{}, err
	}
	paths := pathsFor(canonical)

	status := Status{
		Process:      ProcessStatus{State: ProcessStopped},
		Registration: RegistrationStatus{State: RegistrationNotApplicable},
		Connection:   ConnectionStatus{State: ConnectionNotApplicable},
		Diagnostics:  []Diagnostic{},
	}

	record, recordErr := readRuntimeRecordOf(paths)
	spec, specErr := ReadServiceSpecOf(paths)
	if specErr == nil {
		status.Startup = &spec.Startup
		status.Configured = true
		status.Mode = new(string(spec.Mode))
		status.InstanceID = new(spec.InstanceID)
	}
	if recordErr == nil {
		status.InstanceID = new(record.InstanceID)
		status.Mode = new(string(record.Mode))
		status.Execution = new(record.Execution)
		started := record.StartedAt
		status.Attempt = AttemptStatus{
			ID:        new(record.AttemptID),
			StartedAt: &started,
			LogPath:   new(paths.AttemptLogPath(record.AttemptID)),
		}
		pid := record.PID
		status.Process = ProcessStatus{State: ProcessStopped, PID: &pid, StartedAt: &started}
	}

	lockHeld, probeErr := probeExclusiveLock(paths.RuntimeLock)
	if probeErr != nil {
		return unresponsiveStatus(status, fmt.Errorf("inspect the runtime lock: %w", probeErr))
	}

	// No record and no lock: nothing claims this directory.
	if recordErr != nil {
		if lockHeld {
			return unresponsiveStatus(status, fmt.Errorf("read the runtime record: %w", recordErr))
		}
		if errors.Is(recordErr, os.ErrNotExist) {
			status.Process.State = ProcessStopped
			return status, nil
		}
		return status, fmt.Errorf("read the runtime record: %w", recordErr)
	}

	if !lockHeld {
		if record.Status != nil {
			status = *record.Status
			if !status.matchesAttempt(record) {
				return status, errors.New("the saved status belongs to another process attempt")
			}
			if status.Attempt.EndedAt == nil {
				status.Process.State = ProcessFailed
				status.Readiness = new(ReadinessFailed)
				reason := "the process exited without recording its shutdown outcome"
				status.Attempt.Error = &reason
			}
			return status, nil
		}
		status.Process.State = ProcessStopped
		return status, nil
	}

	// The lock is held. Ask the endpoint; a silent one under a held
	// lock is an unresponsive instance, never a stopped one.
	live, err := requestLiveStatus(ctx, paths, record)
	if err != nil {
		return unresponsiveStatus(status, err)
	}
	return live, nil
}

// ProcessReportsRunning asks the authenticated endpoint of the recorded attempt
// whether the specified process is running. A launcher can call it during startup
// without competing with the child for the runtime lock.
func ProcessReportsRunning(ctx context.Context, dataDirectory string, pid int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if pid <= 0 {
		return false, errors.New("a positive process ID is required")
	}
	paths, err := PathsFor(dataDirectory)
	if err != nil {
		return false, err
	}
	record, err := readRuntimeRecordOf(paths)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || record.PID != pid {
		return false, err
	}
	live, err := requestLiveStatus(ctx, paths, record)
	if err != nil {
		return false, err
	}
	return live.Process.State == ProcessRunning && live.Process.PID != nil && *live.Process.PID == pid, nil
}

func requestLiveStatus(ctx context.Context, paths Paths, record RuntimeRecord) (Status, error) {
	token, tokenErr := ReadControlToken(paths.ControlToken)
	if tokenErr != nil {
		return Status{}, fmt.Errorf("read the control token: %w", tokenErr)
	}
	if token == "" {
		return Status{}, errors.New("the control token is missing or empty")
	}
	client, clientErr := newControlClient(record.ControlURL, token)
	if clientErr != nil {
		return Status{}, fmt.Errorf("create the local control client: %w", clientErr)
	}
	defer client.http.CloseIdleConnections()
	live, liveErr := client.Status(ctx)
	if liveErr != nil {
		return Status{}, fmt.Errorf("request local status: %w", liveErr)
	}
	if !live.matchesAttempt(record) {
		return Status{}, errors.New("the response belongs to another instance or process attempt")
	}
	return live, nil
}

func unresponsiveStatus(status Status, cause error) (Status, error) {
	status.Process.State = ProcessUnresponsive
	status.Diagnostics = append(status.Diagnostics, Diagnostic{Kind: "error", Title: "Local control", Body: cause.Error()})
	return status, fmt.Errorf("%w: %w", ErrUnresponsive, cause)
}

func openControlClientForRecord(record RuntimeRecord) (*controlClient, error) {
	token, err := ReadControlToken(pathsFor(record.DataDir).ControlToken)
	if err != nil {
		return nil, fmt.Errorf("read the control token: %w", err)
	}
	if token == "" {
		return nil, ErrUnresponsive
	}
	return newControlClient(record.ControlURL, token)
}

// RequestStop asks the running instance to stop and reports whether the
// request was accepted. The caller supplies the record it inspected, so
// the server can detect a client that raced with a replacement.
func RequestStop(ctx context.Context, record RuntimeRecord) (StopResponse, error) {
	client, err := openControlClientForRecord(record)
	if err != nil {
		return StopResponse{}, err
	}
	defer client.http.CloseIdleConnections()
	return client.RequestStop(ctx, StopRequest{InstanceID: record.InstanceID, AttemptID: record.AttemptID})
}

// ReconnectOptions configures an authenticated /v1/reconnect request.
type ReconnectOptions struct {
	// DisplayName, when non-empty, updates the running Worker's persisted and
	// in-memory display name before waking the Hub reconnect loop.
	DisplayName string
}

// RequestReconnect asks a running Worker instance to wake its Hub reconnect
// loop immediately.
func RequestReconnect(ctx context.Context, record RuntimeRecord) (ReconnectResponse, error) {
	return RequestReconnectWithOptions(ctx, record, ReconnectOptions{})
}

// RequestReconnectWithOptions asks a running Worker instance to apply opts and
// wake its Hub reconnect loop immediately.
func RequestReconnectWithOptions(ctx context.Context, record RuntimeRecord, opts ReconnectOptions) (ReconnectResponse, error) {
	client, err := openControlClientForRecord(record)
	if err != nil {
		return ReconnectResponse{}, err
	}
	defer client.http.CloseIdleConnections()
	return client.RequestReconnect(ctx, ReconnectRequest{
		InstanceID:  record.InstanceID,
		AttemptID:   record.AttemptID,
		DisplayName: opts.DisplayName,
	})
}

// WaitForRuntimeRelease waits until no process holds the runtime lock of
// paths, and returns nil only then. An instance releases that lock as the
// last step of its shutdown, so a nil result means that the instance
// finished its shutdown and a new instance can acquire the lock. It returns
// the context's error when the context ends first. It returns a probe
// failure at once, because a lock that cannot be probed does not prove that
// the shutdown completed.
func WaitForRuntimeRelease(ctx context.Context, paths Paths) error {
	return waitForRuntimeRelease(ctx, paths, quartz.NewReal())
}

// runtimeReleaseRetryTag identifies, for a test clock, the timer that
// waitForRuntimeRelease arms after a probe finds the lock held.
const runtimeReleaseRetryTag = "runtime-release-retry"

// waitForRuntimeRelease is WaitForRuntimeRelease with the clock that spaces
// the probes. It arms the retry timer only after a probe finds the lock
// held, so a test that catches the timer knows that the wait saw the lock
// held.
func waitForRuntimeRelease(ctx context.Context, paths Paths, clock quartz.Clock) error {
	for {
		held, err := ProbeRuntimeLock(paths)
		if err != nil {
			return err
		}
		if !held {
			return nil
		}
		retry := clock.NewTimer(100*time.Millisecond, runtimeReleaseRetryTag)
		select {
		case <-ctx.Done():
			retry.Stop()
			return ctx.Err()
		case <-retry.C:
		}
	}
}

// RequestWorkerLifecycle contacts the inspected endpoint once. Losing a reply
// leaves the outcome unknown and never triggers discovery of another attempt.
func RequestWorkerLifecycle(ctx context.Context, record RuntimeRecord, req WorkerLifecycleRequest) (WorkerLifecycleResponse, error) {
	var reply WorkerLifecycleResponse
	if record.Mode != RoleWorker || req.AttemptID != record.AttemptID || req.InstanceID != record.InstanceID {
		return reply, ErrReviewRefused
	}
	client, err := openControlClientForRecord(record)
	if err != nil {
		return reply, err
	}
	defer client.http.CloseIdleConnections()
	code, _, err := client.doStatus(ctx, http.MethodPost, workerLifecyclePath, req, &reply)
	if err != nil {
		return reply, err
	}
	if code != http.StatusOK {
		return reply, ErrReviewRefused
	}
	if reply.Executable == "" || req.Probe && reply.Accepted || !req.Probe && (!reply.Accepted || reply.AttemptID != record.AttemptID || reply.OperationID == "") {
		return reply, errors.New("invalid Worker lifecycle response")
	}
	return reply, nil
}
