package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/nilcheck"
)

// ChannelService implements the Hub-side relay for encrypted Frontend <-> Worker channels.
type ChannelService struct {
	store           store.Store
	workerMgr       *workermgr.Manager
	channelMgr      *channelmgr.Manager
	pending         *workermgr.PendingRequests
	authFreshness   AuthFreshnessChecker
	closeDispatcher *workerCloseDispatcher
	scheduleUnbound func(string, time.Duration, func(channelmgr.ClosedChannel)) bool
}

const unboundChannelRegistrationTimeout = 30 * time.Second

// workerUnreachableMetaKey marks a CodeUnavailable as the Hub's own verdict about
// a specific WORKER, as opposed to the many transport-shaped Unavailables a client
// also sees (an edge 503, a proxy hiccup, the Hub restarting).
//
// The distinction is load-bearing on the client: an offline close skips the
// uncommitted-work dialog and commits a tombstone, so it must fire on a positive
// "this worker is offline" and not on "something between us broke". Both arrive as
// CodeUnavailable from the same RPC, so the client cannot tell them apart from the
// code alone -- hence an explicit header rather than a guess about which
// Unavailables carry response metadata. See isWorkerUnreachable in
// frontend/src/api/workerErrors.ts, which reads it.
const workerUnreachableMetaKey = "leapmux-worker-unreachable"

// errWorkerUnreachable builds the Hub's worker-offline verdict, tagged so a client
// may trust it as a statement about the worker.
//
// ctx supplies the response header the tag rides: connect v2 carries no metadata
// on an error, and the transport writes this header when it writes the error
// status.
func errWorkerUnreachable(ctx context.Context, err error) error {
	cErr := wrappedConnectError(connect.CodeUnavailable, err)
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		info.ResponseHeader().Set(workerUnreachableMetaKey, "1")
	}
	return cErr
}

func (s *ChannelService) enqueueChannelCloses(closed []channelmgr.ClosedChannel) {
	s.closeDispatcher.enqueueChannelCloses(closed)
}

// AuthFreshnessChecker rejects channel opens that authenticated from a cache
// generation older than the latest local revocation sweep.
type AuthFreshnessChecker interface {
	IsAuthContextCurrent(user *auth.UserInfo) bool
	// CurrentCredentialExpiry returns the latest known expiry for the request's
	// credential, so a channel is armed at the current (not stale connect-time)
	// deadline even when a concurrent session slide raced its registration. It
	// takes a context because a session cache-miss falls back to an authoritative
	// DB read of the session's current expiry.
	CurrentCredentialExpiry(ctx context.Context, user *auth.UserInfo) auth.CredentialDeadline
}

// NewChannelService creates a new ChannelService. The Hub's resolved payload
// budget is read from channelMgr.MaxMessageSize() at open time.
func NewChannelService(
	st store.Store,
	wMgr *workermgr.Manager,
	cMgr *channelmgr.Manager,
	pr *workermgr.PendingRequests,
	freshness AuthFreshnessChecker,
) *ChannelService {
	if nilcheck.IsNilDependency(freshness) {
		panic("channel service requires an auth freshness checker")
	}
	return &ChannelService{
		store:           st,
		workerMgr:       wMgr,
		channelMgr:      cMgr,
		pending:         pr,
		closeDispatcher: newWorkerCloseDispatcher(wMgr),
		authFreshness:   freshness,
		scheduleUnbound: cMgr.ScheduleUnboundExpiry,
	}
}

// WithUnboundSchedulerForTest replaces the setup-deadline scheduler. Tests use
// it to trigger expiry after OpenChannel commits without waiting on wall time.
func (s *ChannelService) WithUnboundSchedulerForTest(
	schedule func(string, time.Duration, func(channelmgr.ClosedChannel)) bool,
) *ChannelService {
	s.scheduleUnbound = schedule
	return s
}

// GetWorkerHandshakeParams returns the public keys and the encryption mode a
// client needs to start a Noise_NK handshake. Both come from the hello of the
// one connection that requireOnlineWorker selects, so the keys and the mode can
// never come from two different connections. It reads no store row.
func (s *ChannelService) GetWorkerHandshakeParams(
	ctx context.Context,
	req *leapmuxv1.GetWorkerHandshakeParamsRequest,
) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	user, err := s.requireCurrentAuth(ctx)
	if err != nil {
		return nil, err
	}

	workerID := req.GetWorkerId()
	if workerID == "" {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "worker_id is required")
	}

	conn, err := s.requireOnlineWorker(ctx, user, workerID)
	if err != nil {
		return nil, err
	}

	// The keys and the mode both come from the WorkerHello of the connection
	// requireOnlineWorker selected, which the hub validated before it
	// registered that connection. No store row is read, so the two can never
	// belong to two different connections.
	return conn.Handshake(), nil
}

func (s *ChannelService) OpenChannel(
	ctx context.Context,
	req *leapmuxv1.OpenChannelRequest,
) (*leapmuxv1.OpenChannelResponse, error) {
	user, err := s.requireCurrentAuth(ctx)
	if err != nil {
		return nil, err
	}

	workerID := req.GetWorkerId()
	if workerID == "" {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "worker_id is required")
	}

	var channelClass leapmuxv1.ChannelClass
	switch req.GetChannelClass() {
	case leapmuxv1.ChannelClass_CHANNEL_CLASS_UNSPECIFIED, leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL:
		channelClass = leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL
	case leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA:
		channelClass = leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA
	default:
		return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid channel_class")
	}

	// Verify access (and delegation scope) and fetch the live connection in one
	// step, so the online check can never run ahead of the access check.
	conn, err := s.requireOnlineWorker(ctx, user, workerID)
	if err != nil {
		return nil, err
	}

	var mediaConn *workermgr.Conn
	var mediaConnID uint64
	if channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		mediaConn = conn.MediaConn()
		if mediaConn == nil {
			// Return plain CodeUnavailable (not errWorkerUnreachable): the
			// worker itself is online, only its dedicated media stream is not
			// currently attached.
			return nil, connect.Errorf(connect.CodeUnavailable, "worker media stream is not connected")
		}
		mediaConnID = mediaConn.ConnID()
	}

	channelID := id.Generate()

	// Register in channel manager (no cancel func yet -- WebSocket will set it).
	// The credential identity is recorded so per-token revoke paths
	// (CloseChannelsByBearer / CloseChannelsByUserRevocation) can find every
	// channel an `lmx_…` token authorized.
	if !s.channelMgr.RegisterForWorkerConnWithClass(channelID, workerID, conn.ConnID(), mediaConnID, channelClass, user.ID.String(), channelAuthInfo(user), nil) {
		return nil, connect.Errorf(connect.CodeInternal, "channel id collision")
	}
	openAttempted := false
	registrationCommitted := false
	defer func() {
		if !registrationCommitted {
			closed := s.channelMgr.CloseByID(channelID)
			if openAttempted {
				s.notifyWorkersClosed(closed)
			}
		}
	}()
	if err := s.validateCurrentAuth(user); err != nil {
		return nil, err
	}

	// Relay the handshake while holding the channel operation lock. Revocation
	// teardown waits for this attempt, guaranteeing its close cannot reach the
	// worker before a later open for the same channel. Echo validation and
	// SetChannelMaxMessageSize also run under opMu so RelayWorkerMessage (which
	// acquires the same opMu) cannot track w2fe chunks at the hub-default
	// ceiling before the negotiated per-channel limit is installed.
	var openResp *leapmuxv1.ChannelOpenResponse
	var openReject error
	var effectiveMax int
	_, channelLive, err := s.channelMgr.UseChannelIf(
		channelID,
		func(info channelmgr.ChannelInfo) bool {
			return userCanUseChannel(user, info.AuthInfo, info.UserID)
		},
		func(channelmgr.ChannelInfo) error {
			if err := s.validateCurrentAuth(user); err != nil {
				return err
			}
			// Re-verify the attached media connection after registering this
			// channel so a media detach or replacement that raced registration
			// cannot open a media channel pinned to a dead mediaConnID. Assign
			// openReject and return nil so OpenChannel returns plain
			// CodeUnavailable without errWorkerUnreachable's header.
			if channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA && conn.MediaConn() != mediaConn {
				openReject = connect.Errorf(connect.CodeUnavailable, "worker media stream disconnected before channel open")
				return nil
			}
			openAttempted = true
			resp, sendErr := s.pending.SendAndWait(ctx, conn, &leapmuxv1.ConnectResponse{
				Payload: &leapmuxv1.ConnectResponse_ChannelOpen{
					ChannelOpen: &leapmuxv1.ChannelOpenRequest{
						ChannelId: channelID,
						UserId:    user.ID.String(),
						// The GRANT rides the handshake, on the same terms as
						// the identity beside it. The Worker enforces it on
						// every inner method, because a hub-side scope check
						// would hand a read-only app a shell: a bearer that can
						// open a channel reaches ReadFile, SendInput,
						// PushBranch and OpenTunnelConn alike.
						//
						// A first-party credential sends the explicit
						// [SCOPE_ALL], which is what makes a DROPPED field
						// distinguishable from an unscoped one -- the worker
						// refuses an empty list outright, so a hub that stopped
						// sending this opens no channel at all rather than
						// silently promoting a narrow app to full authority.
						GrantedScopes: authscope.ScopesToWire(user.Scopes),
						// Only a Worker mints a delegation bearer, and it opens a
						// channel with one to relay the calls of its tabs. The
						// minter rides the handshake on the same terms as the
						// identity, so the target trusts the call source that
						// such a channel states and refuses it on any other.
						RelayWorkerId:    user.Credential.WorkerScopeID(),
						HandshakePayload: req.GetHandshakePayload(),
						MaxMessageSize:   uint64(s.channelMgr.MaxMessageSize()),
						ChannelClass:     channelClass,
					},
				},
			})
			if sendErr != nil {
				return sendErr
			}
			openResp = resp.GetChannelOpenResp()
			if openResp == nil {
				openReject = connect.Errorf(connect.CodeInternal, "unexpected response from worker")
				return nil
			}
			// Fail closed on structured reject: ErrorCode alone (empty Error) must
			// not fall through to the success path.
			if openResp.GetError() != "" || openResp.GetErrorCode() != leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_UNSPECIFIED {
				msg := openResp.GetError()
				if msg == "" {
					msg = openResp.GetErrorCode().String()
				}
				code := channelwire.ConnectCodeFromChannelOpenError(openResp.GetErrorCode())
				openReject = connect.Errorf(code, "worker rejected channel: %s", msg)
				return nil
			}
			var adoptErr error
			effectiveMax, adoptErr = channelwire.AdoptWireMaxMessageSize(openResp.GetMaxMessageSize())
			if adoptErr != nil {
				if openResp.GetMaxMessageSize() == 0 {
					openReject = connect.Errorf(connect.CodeInternal,
						"worker echoed no max_message_size (0); upgrade the worker or check Hub↔Worker version skew")
				} else {
					openReject = wrappedConnectError(connect.CodeInternal, fmt.Errorf("worker echoed invalid max_message_size: %w", adoptErr))
				}
				return nil
			}
			hubMax := s.channelMgr.MaxMessageSize()
			if effectiveMax > hubMax {
				openReject = connect.Errorf(connect.CodeInternal,
					"worker echoed max_message_size %d above hub max %d", effectiveMax, hubMax)
				return nil
			}
			s.channelMgr.SetChannelMaxMessageSize(channelID, effectiveMax)
			return nil
		},
	)
	if !channelLive {
		if currentErr := s.validateCurrentAuth(user); currentErr != nil {
			return nil, currentErr
		}
		return nil, connect.Errorf(connect.CodeUnavailable, "channel closed before open attempt")
	}
	if err != nil {
		if connect.CodeOf(err) == connect.CodeUnauthenticated {
			return nil, err
		}
		return nil, errWorkerUnreachable(ctx, fmt.Errorf("worker handshake failed: %w", err))
	}
	if openReject != nil {
		return nil, openReject
	}
	if err := s.ensureRegisteredChannelStillAuthorized(user, channelID); err != nil {
		return nil, err
	}
	// Arm the channel at the credential's CURRENT deadline, not the value
	// captured when this request was validated. A concurrent session slide may
	// have extended the deadline after that capture but before the channel was
	// indexed (so RescheduleExpiryBySession could not re-time it); re-reading here
	// -- after registration, so any later slide is caught by the rescheduled flag
	// inside ScheduleExpiry -- keeps a still-valid channel from being torn down at
	// the stale connect-time deadline.
	expiresAt := s.authFreshness.CurrentCredentialExpiry(ctx, user)
	if !s.channelMgr.ScheduleExpiry(channelID, expiresAt, func(closed channelmgr.ClosedChannel) {
		s.notifyWorkersClosed([]channelmgr.ClosedChannel{closed})
	}) {
		// The channel closed between handshake success and expiry scheduling --
		// most likely a concurrent bearer/user revocation sweep that found the
		// channel in the reverse index after RegisterForWorkerConn published it and
		// tore it down. Re-validate auth so a revoked credential earns
		// CodeUnauthenticated (the error it just earned) instead of a generic
		// CodeUnavailable that reads as a transient server fault a client would
		// retry. Mirrors the same re-check the !channelLive branch above does for
		// the pre-handshake close.
		if currentErr := s.validateCurrentAuth(user); currentErr != nil {
			return nil, currentErr
		}
		return nil, connect.Errorf(connect.CodeUnavailable, "channel closed before expiry scheduling completed")
	}
	if !s.scheduleUnbound(channelID, unboundChannelRegistrationTimeout, func(closed channelmgr.ClosedChannel) {
		s.notifyWorkersClosed([]channelmgr.ClosedChannel{closed})
	}) {
		if currentErr := s.validateCurrentAuth(user); currentErr != nil {
			return nil, currentErr
		}
		return nil, connect.Errorf(connect.CodeUnavailable, "channel closed before relay binding deadline was scheduled")
	}
	registrationCommitted = true

	return &leapmuxv1.OpenChannelResponse{
		ChannelId:        channelID,
		HandshakePayload: openResp.GetHandshakePayload(),
		UserId:           user.ID.String(),
		MaxMessageSize:   uint64(effectiveMax),
	}, nil
}

func (s *ChannelService) requireCurrentAuth(ctx context.Context) (*auth.UserInfo, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.validateCurrentAuth(user); err != nil {
		return nil, err
	}
	return user, nil
}

func (s *ChannelService) validateCurrentAuth(user *auth.UserInfo) error {
	// IsAuthContextCurrent covers session, bearer, AND user-wide revocation --
	// not only the credential generation -- so it is called inline here rather
	// than behind a generation-specific name.
	if !s.authFreshness.IsAuthContextCurrent(user) {
		return connect.Errorf(connect.CodeUnauthenticated, "authentication was revoked")
	}
	if !user.CredentialCurrent(time.Now()) {
		return connect.Errorf(connect.CodeUnauthenticated, "authentication expired")
	}
	return nil
}

func (s *ChannelService) ensureRegisteredChannelStillAuthorized(
	user *auth.UserInfo,
	channelID string,
) error {
	if err := s.validateCurrentAuth(user); err != nil {
		return err
	}
	info, ok := s.channelMgr.GetChannelInfo(channelID)
	if ok && userCanUseChannel(user, info.AuthInfo, info.UserID) {
		return nil
	}
	if err := s.validateCurrentAuth(user); err != nil {
		return err
	}
	return connect.Errorf(connect.CodeUnavailable, "channel closed before open completed")
}

func (s *ChannelService) CloseChannel(
	ctx context.Context,
	req *leapmuxv1.CloseChannelRequest,
) (*leapmuxv1.CloseChannelResponse, error) {
	user, err := s.requireCurrentAuth(ctx)
	if err != nil {
		return nil, err
	}

	channelID := req.GetChannelId()
	if channelID == "" {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "channel_id is required")
	}

	// Verify the channel exists, belongs to this user, and is inside the
	// caller's bearer scope. Delegation bearers may close only channels
	// opened by the same delegation token.
	closed := s.channelMgr.CloseByIDIf(channelID, func(info channelmgr.ChannelInfo) bool {
		return userCanUseChannel(user, info.AuthInfo, info.UserID)
	})
	if len(closed) == 0 {
		return nil, connect.Errorf(connect.CodeNotFound, "channel not found")
	}

	s.notifyWorkersClosed(closed)

	return &leapmuxv1.CloseChannelResponse{}, nil
}

// CloseChannelsByBearer force-closes every open channel that was
// authenticated by the given bearer token id. Used by per-token
// revocation paths (`/worker/delegation-tokens/revoke`,
// `admin api-token revoke`) so an open Noise_NK session does not
// outlive the bearer that authorized it.
//
// Returns the number of channels torn down. The hub frontends
// receive a CHANNEL_CLOSE notification (handled inside channelmgr)
// and the workers receive a `ChannelClose` payload over their
// existing bidi stream — same code path as a user-initiated
// `CloseChannel`.
func (s *ChannelService) CloseChannelsByBearer(ref auth.BearerRef) int {
	return s.finishChannelClose(s.channelMgr.CloseByBearer(ref))
}

// CloseChannelsByBearerPolicyGeneration force-closes open channels
// authenticated by ref whose ClientPolicyGeneration predates policyGeneration.
func (s *ChannelService) CloseChannelsByBearerPolicyGeneration(ref auth.BearerRef, policyGeneration int64) int {
	return s.finishChannelClose(s.channelMgr.CloseByBearerPolicyGeneration(ref, policyGeneration))
}

func (s *ChannelService) CloseChannelsBySession(sessionID string) int {
	return s.finishChannelClose(s.channelMgr.CloseBySession(sessionID))
}

// CloseChannelsByUserRevocation force-closes channels owned by userID whose
// authentication basis predates a user-wide revocation event.
func (s *ChannelService) CloseChannelsByUserRevocation(userID string, userAuthGeneration int64) int {
	return s.finishChannelClose(s.channelMgr.CloseByUserRevocation(userID, userAuthGeneration))
}

// RestampSessionGeneration advances the generation stamped on a session's
// channels so a following user-wide revocation spares the surviving session
// (e.g. the acting session after its own password change).
func (s *ChannelService) RestampSessionGeneration(sessionID string, generation int64) {
	s.channelMgr.RestampSessionGeneration(sessionID, generation)
}

func (s *ChannelService) finishChannelClose(closed []channelmgr.ClosedChannel) int {
	s.notifyWorkersClosed(closed)
	return len(closed)
}

// notifyWorkersClosed admits ChannelClose directly to each current connection.
// Transport writes run on that connection's pump. Absent connections are skipped;
// a connection whose control admission saturates fences itself.
func (s *ChannelService) notifyWorkersClosed(closed []channelmgr.ClosedChannel) {
	s.closeDispatcher.enqueueChannelCloses(closed)
}

// requireOnlineWorker verifies the caller may reach workerID -- ownership plus, for
// a delegation bearer, that the token's minter is entitled to reach it (via
// WorkerReachAuthorizer) -- and returns its live connection. Bundling the scope check
// with the registry read is what keeps a worker-directed entrypoint from reaching
// ConnForTrustedPath with a user-supplied id: ConnForTrustedPath is an unfiltered map read, so
// reaching it with an arbitrary worker id would turn the offline/online split into
// a cross-tenant liveness oracle for any caller holding one readable workspace.
// Every legitimate user-gated caller already satisfies the check, so the gate is a
// property of this one primitive rather than a line each entrypoint must remember.
//
// The remaining structure that keeps ConnForTrustedPath from growing unscoped callers:
//
//   - The method name itself (ConnForTrustedPath) signals "no auth here"; rg ConnForTrustedPath
//     is the audit trail.
//   - audit.workerReachSites classifies every call site IN THE REPOSITORY
//     (reachEstablishedChan / reachServerInitiated / reachStoreScoped);
//     TestRepoInvariants fails any new call that is not listed, wherever it is
//     written. A package that takes *workermgr.Manager wholesale and reads a
//     trusted-path accessor does not compile-and-pass: it fails the net until
//     someone adds a classified entry, which is a reviewed decision rather than
//     an omission.
//   - Downstream consumers (notifier, channel-close dispatcher) hold narrow
//     interfaces that expose ConnForTrustedPath but not the rest of *workermgr.Manager,
//     so they cannot grow into Register / OnlineForTrustedPath / WaitFor* casually.
//
// What that does NOT cover, stated plainly so the next reader does not
// over-trust it: ConnForTrustedPath and the liveness probes stay exported on
// *workermgr.Manager, so the gate is "you must justify this in a table", not
// "you cannot write this". Making them unreachable is not simply a matter of an
// internal/ package -- Go's internal/ visibility is path-based, and every
// trusted consumer (notifier, channel-close dispatcher, ws_channel_relay,
// worker_mgmt_service) is a SIBLING of workermgr rather than a descendant, so
// an internal registry package would cut off the legitimate callers along with
// the illegitimate ones. The classification table is the enforcement, not a
// placeholder for a structural change that would work.
func (s *ChannelService) requireOnlineWorker(ctx context.Context, user *auth.UserInfo, workerID string) (*workermgr.Conn, error) {
	// ConnForUser runs the authorizer the registry was CONSTRUCTED with before
	// it touches the map, so the access check cannot be skipped by reaching the
	// registry directly -- that is the whole point of routing through it rather
	// than checking here and then reading.
	conn, err := s.workerMgr.ConnForUser(ctx, user, workerID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, errWorkerUnreachable(ctx, errors.New("worker is offline"))
	}
	return conn, nil
}
