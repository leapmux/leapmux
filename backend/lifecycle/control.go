package lifecycle

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/strictjson"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// The control protocol's operations and their shapes. Every request
// authenticates with the per-run bearer token in control.token; the
// lifecycle operations never ride the Hub's network listeners.
const (
	controlStatusPath    = "/v1/status"
	controlStopPath      = "/v1/stop"
	controlReconnectPath = "/v1/reconnect"
	// controlMaxBody limits a control request; anything larger is a
	// refusal before the body is parsed.
	controlMaxBody = 4 << 10
)

// StopRequest is the exact body a stop client sends. The instance and
// attempt identities must match the live runtime, so an old client
// cannot stop a newer process that replaced the one it inspected.
type StopRequest struct {
	InstanceID string `json:"instance_id"`
	AttemptID  string `json:"attempt_id"`
}

// StopResponse is the accepted reply. Acceptance means the shutdown was
// requested; the client still waits for the actual shutdown.
type StopResponse struct {
	Accepted  bool   `json:"accepted"`
	AttemptID string `json:"attempt_id"`
}

// ReconnectRequest is the body posted to /v1/reconnect.
type ReconnectRequest struct {
	InstanceID  string `json:"instance_id"`
	AttemptID   string `json:"attempt_id"`
	DisplayName string `json:"display_name,omitempty"`
}

// ReconnectResponse is the JSON reply from /v1/reconnect.
type ReconnectResponse struct {
	Accepted  bool   `json:"accepted"`
	Stopping  bool   `json:"stopping,omitempty"`
	AttemptID string `json:"attempt_id"`
	Error     string `json:"error,omitempty"`
}

// ReconnectRequester is an optional interface implemented by Worker runtimes
// to wake their Hub reconnect loop immediately.
type ReconnectRequester interface {
	RequestReconnect() bool
}

// ReconnectDisplayNameHandler is an optional interface implemented by Worker
// runtimes to persist and apply an updated display name delivered on
// /v1/reconnect (for example when an SSH gateway reconnects after an offline
// rename).
type ReconnectDisplayNameHandler interface {
	ApplyDisplayName(ctx context.Context, name string) error
}

// controlServer serves the private local control endpoint of one
// running instance.
type controlServer struct {
	reporter Reporter
	token    string

	// liveID is the identity this server's process runs as; a stop
	// request that identifies any other instance or attempt is stale, and
	// refusing it makes zero shutdown calls.
	liveID RuntimeRecord

	ln      net.Listener
	httpSrv *http.Server

	closeOnce sync.Once
	closeErr  error
}

// serveControl starts the control endpoint for the instance the record
// describes. token is the fresh per-run bearer; the endpoint is private
// to the account by its socket or pipe security, and private to this
// instance by the identity a stop request must echo.
func serveControl(record RuntimeRecord, token string, reporter Reporter) (*controlServer, error) {
	if token == "" {
		return nil, errors.New("lifecycle: the control endpoint requires a token")
	}
	if reporter == nil {
		return nil, errors.New("lifecycle: the control endpoint requires a reporter")
	}
	// A short, account-owned socket directory keeps the path inside the
	// kernel's sockaddr_un limit whatever the data directory's depth.
	if dir, err := runtimeDir(); err == nil {
		if err := atomicfile.MkdirAllPrivate(dir); err != nil {
			return nil, err
		}
	}
	ln, err := locallisten.Listen(record.ControlURL)
	if err != nil {
		// A socket path the kernel cannot hold is a named, actionable
		// failure rather than a raw bind error.
		if errors.Is(err, locallisten.ErrSocketPathTooLong) {
			return nil, controlSocketPathError(strings.TrimPrefix(record.ControlURL, "unix:"))
		}
		return nil, fmt.Errorf("lifecycle: open the control endpoint %s: %w", record.ControlURL, err)
	}
	s := &controlServer{reporter: reporter, token: token, liveID: record, ln: ln}
	mux := http.NewServeMux()
	mux.HandleFunc(controlStatusPath, s.handleStatus)
	mux.HandleFunc(controlStopPath, s.handleStop)
	mux.HandleFunc(workerLifecyclePath, s.handleWorkerLifecycle)
	mux.HandleFunc(controlReconnectPath, s.handleReconnect)
	s.httpSrv = &http.Server{Handler: mux, ReadHeaderTimeout: controlReadHeaderTimeout}
	go func() { _ = s.httpSrv.Serve(ln) }()
	return s, nil
}

// controlReadHeaderTimeout limits a request whose headers never finish;
// the endpoint is local, and a stuck header must not hold a handler.
const controlReadHeaderTimeout = 5 * time.Second

// handleStatus answers the authenticated status snapshot.
func (s *controlServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(r) {
		controlRefuse(w, http.StatusUnauthorized, "a valid bearer token is required")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		controlRefuse(w, http.StatusMethodNotAllowed, "status requires GET")
		return
	}
	writeControlJSON(w, http.StatusOK, s.reporter.Status())
}

// parseControlAttemptRequest enforces bearer auth, POST method, body size
// limits, JSON decoding, and instance/attempt identity match for control
// mutation endpoints.
func (s *controlServer) parseControlAttemptRequest(w http.ResponseWriter, r *http.Request, action string) (attemptID string, body []byte, ok bool) {
	if !s.authorize(r) {
		controlRefuse(w, http.StatusUnauthorized, "a valid bearer token is required")
		return "", nil, false
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		controlRefuse(w, http.StatusMethodNotAllowed, action+" requires POST")
		return "", nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, controlMaxBody+1))
	if err != nil || len(body) > controlMaxBody {
		controlRefuse(w, http.StatusBadRequest, "a "+action+" request must contain at most 4096 bytes")
		return "", nil, false
	}
	var req struct {
		InstanceID string `json:"instance_id"`
		AttemptID  string `json:"attempt_id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		controlRefuse(w, http.StatusBadRequest, "a "+action+" request must contain one JSON object")
		return "", nil, false
	}
	if req.InstanceID != s.liveID.InstanceID || req.AttemptID != s.liveID.AttemptID {
		controlRefuse(w, http.StatusConflict,
			"the request identifies another attempt; the inspected process was replaced")
		return "", nil, false
	}
	return req.AttemptID, body, true
}

// handleStop authenticates, then matches the request's instance and
// attempt against the live runtime before any shutdown call happens.
func (s *controlServer) handleStop(w http.ResponseWriter, r *http.Request) {
	attemptID, _, ok := s.parseControlAttemptRequest(w, r, "stop")
	if !ok {
		return
	}
	// A shutdown already in flight accepts the request too: the outcome
	// the caller waits for is the same.
	s.reporter.RequestStop()
	writeControlJSON(w, http.StatusOK, StopResponse{Accepted: true, AttemptID: attemptID})
}

// handleReconnect authenticates, validates instance/attempt identity, rejects
// non-worker roles with 501, rejects stopping workers with 409 (Accepted=false),
// optionally persists and applies an updated display name, and wakes a live
// Worker's Hub reconnect loop immediately.
func (s *controlServer) handleReconnect(w http.ResponseWriter, r *http.Request) {
	attemptID, body, ok := s.parseControlAttemptRequest(w, r, "reconnect")
	if !ok {
		return
	}
	var req ReconnectRequest
	if err := json.Unmarshal(body, &req); err != nil {
		controlRefuse(w, http.StatusBadRequest, "a reconnect request must contain one JSON object")
		return
	}
	requester, ok := s.reporter.(ReconnectRequester)
	if !ok || s.liveID.Mode != RoleWorker {
		controlRefuse(w, http.StatusNotImplemented, "reconnect is supported only on worker instances")
		return
	}
	if req.DisplayName != "" {
		if handler, hasHandler := s.reporter.(ReconnectDisplayNameHandler); hasHandler {
			if err := handler.ApplyDisplayName(r.Context(), req.DisplayName); err != nil {
				if errors.Is(err, ErrInstanceStopping) {
					writeControlJSON(w, http.StatusConflict, ReconnectResponse{
						Accepted:  false,
						Stopping:  true,
						AttemptID: attemptID,
						Error:     ErrInstanceStopping.Error(),
					})
					return
				}
				controlRefuse(w, http.StatusInternalServerError, fmt.Sprintf("apply display name: %v", err))
				return
			}
		}
	}
	if !requester.RequestReconnect() {
		writeControlJSON(w, http.StatusConflict, ReconnectResponse{
			Accepted:  false,
			Stopping:  true,
			AttemptID: attemptID,
			Error:     ErrInstanceStopping.Error(),
		})
		return
	}
	writeControlJSON(w, http.StatusOK, ReconnectResponse{Accepted: true, AttemptID: attemptID})
}

// authorize checks the bearer token in constant time.
func (s *controlServer) authorize(r *http.Request) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	got, bearer := strings.CutPrefix(values[0], "Bearer ")
	if !bearer || got == "" || len(got) != len(s.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// Close stops the endpoint and releases its socket or pipe. The
// listener that http.Server.Close already closed is not an error: one
// endpoint, one release.
func (s *controlServer) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = errors.Join(ignoreClosed(s.httpSrv.Close()), ignoreClosed(s.ln.Close()))
		locallisten.CloseAccepted(s.ln)
	})
	return s.closeErr
}

// ignoreClosed maps the network stack's "already closed" to nil.
func ignoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// writeControlJSON emits one JSON document with the content type the
// protocol states.
func writeControlJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// controlRefuse emits the error shape every refusal shares.
func controlRefuse(w http.ResponseWriter, code int, message string) {
	writeControlJSON(w, code, map[string]string{"error": message})
}

const workerLifecyclePath = "/v1/worker-lifecycle"

type WorkerLifecycleRequest struct {
	InstanceID string `json:"instance_id"`
	AttemptID  string `json:"attempt_id"`
	WorkerID   string `json:"worker_id"`
	ReviewID   string `json:"review_id"`
	Action     string `json:"action"`
	StageID    string `json:"stage_id"`
	Probe      bool   `json:"probe"`
}

type WorkerLifecycleResponse struct {
	Accepted    bool   `json:"accepted,omitempty"`
	AttemptID   string `json:"attempt_id,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	Executable  string `json:"executable"`
}

var ErrReviewRefused = errors.New("the Worker refused the lifecycle review")

func (s *controlServer) handleWorkerLifecycle(w http.ResponseWriter, r *http.Request) {
	attempt, body, ok := s.parseControlAttemptRequest(w, r, "Worker lifecycle")
	if !ok {
		return
	}
	var req WorkerLifecycleRequest
	if err := strictjson.Decode(body, &req); err != nil || attempt == "" || req.WorkerID == "" || req.ReviewID == "" || req.Probe && req.Action != "restart" ||
		(req.Action != "stop" && req.Action != "restart" && req.Action != "refresh_and_restart") || (req.Action == "refresh_and_restart") != (req.StageID != "") {
		controlRefuse(w, http.StatusBadRequest, "invalid Worker lifecycle request")
		return
	}
	runtime, ok := s.reporter.(*Runtime)
	if !ok || s.liveID.Mode != RoleWorker {
		controlRefuse(w, http.StatusNotImplemented, "this instance cannot accept SSH Worker operations")
		return
	}
	runtime.workerLifecycleMu.RLock()
	verify := runtime.workerLifecycle
	runtime.workerLifecycleMu.RUnlock()
	if verify == nil {
		controlRefuse(w, http.StatusNotImplemented, "this Worker is not managed through SSH")
		return
	}
	registration := runtime.Status().Registration
	if runtime.StopRequested() || registration.WorkerID == nil || *registration.WorkerID != req.WorkerID || registration.State != RegistrationRegistered {
		controlRefuse(w, http.StatusConflict, "the Worker registration changed")
		return
	}
	reply, err := verify(r.Context(), req)
	if err != nil {
		controlRefuse(w, http.StatusConflict, "the Worker review changed or expired")
		return
	}
	if reply.Accepted && !req.Probe {
		defer runtime.RequestStop()
	}
	data, err := json.Marshal(reply)
	if err != nil {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
	_ = http.NewResponseController(w).Flush()
}
