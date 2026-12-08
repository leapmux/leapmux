package channel

import (
	"context"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// CallerOrigin describes the authenticated route of an inner RPC.
type CallerOrigin uint8

const (
	CallerOriginUnknown CallerOrigin = iota
	CallerOriginDirect
	CallerOriginLocalIPC
	CallerOriginRelay
)

// Caller is WHO made an inner RPC and WHAT they were granted, together.
//
// It replaces the bare userid.UserID that every handler used to take, and the
// pairing is the whole point. The Worker restricted each method on identity
// alone -- "is this the registrant", one bit -- so a credential that could open a
// channel reached ReadFile, SendInput, PushBranch and OpenTunnelConn alike.
// Threading a value that carries BOTH facts is what makes forgetting the second
// one impossible rather than merely unlikely: the compiler refuses every
// unconverted call site.
//
// The ZERO Caller grants nothing. Its Scopes are the empty set, which allows no
// scope at all, so a path that constructs one by accident denies rather than
// admits. The one site that legitimately has no limit says so explicitly; see
// LocalAgentCaller.
//
// It is a VALUE, comparable and copyable, so a handler can hold one without a
// lifetime question.
type Caller struct {
	// UserID is the identity the HUB established. A worker never derives it
	// from anything the E2EE client sent; see ChannelOpenRequest.user_id.
	UserID userid.UserID
	// Scopes is what the credential that opened this channel was granted, as
	// the Hub announced it at the handshake.
	Scopes authscope.ScopeSet
	// Origin comes from the channel handshake or the local IPC server.
	Origin CallerOrigin
	// SourceTabID is the tab whose process made the call: the agent or
	// terminal tab that the local IPC control token was minted for, or the tab
	// that a sibling Worker states for a call that it relays from one of its
	// own tabs (see RelayWorkerID). The Worker reads it from its own token
	// store or from that sibling, never from the client, so a caller cannot
	// forge it, and a handler can stamp it as provenance. It is empty for a
	// call that the browser or the CLI outside a tab makes over an E2EE
	// channel, and for a quake terminal, which has no tab.
	SourceTabID string
	// SourceTabType is the kind of tab that made a local control IPC call
	// (TAB_TYPE_AGENT or TAB_TYPE_TERMINAL). Unspecified for direct E2EE,
	// relayed, and quake-terminal callers.
	SourceTabType leapmuxv1.TabType
	// SourceProvider is the provider of the agent of SourceTabID when a
	// sibling Worker relayed the call and stated it, and UNSPECIFIED otherwise,
	// as for a terminal tab. This Worker holds no row for an agent of another
	// Worker, so it reads the provider from here; for a local call it reads
	// its own row.
	SourceProvider leapmuxv1.AgentProvider
	// RelayWorkerID is the sibling Worker that opened this channel to relay
	// the calls of the processes in its tabs, as the Hub announced it at the
	// handshake (ChannelOpenRequest.relay_worker_id). It is empty for every
	// other caller. Only such a caller may state a CallSource (see
	// withSource).
	RelayWorkerID string
	// ControlLaunchID identifies the Worker-owned IPC resource for one active
	// agent or workspace terminal tab launch. Quake terminals and direct E2EE
	// callers never receive it.
	ControlLaunchID string
	// ChannelLifetime identifies one encrypted session, even when the Hub
	// later reuses its channel ID.
	ChannelLifetime *ChannelLifetime
	// InitiatingWorkerID limits publication reach for relayed and local IPC
	// calls. An empty ID identifies a direct client.
	InitiatingWorkerID string
}

// ChannelLifetime pairs an in-process session identity with its cancellation.
type ChannelLifetime struct{ ctx context.Context }

func NewChannelLifetime(ctx context.Context) *ChannelLifetime {
	return &ChannelLifetime{ctx: ctx}
}

func (l *ChannelLifetime) Context() context.Context { return l.ctx }

// Err reports whether the channel lifetime has ended.
func (l *ChannelLifetime) Err() error {
	if l == nil || l.ctx == nil {
		return context.Canceled
	}
	return l.ctx.Err()
}

// withSource returns the caller of a request that states source, the tab of
// a sibling Worker that made a relayed call. A request with no source keeps
// the caller as it is.
//
// Only a caller with a RelayWorkerID may state a source, because the Hub
// vouches for that relay alone. The browser, the CLI and a local process are
// refused: a source that one of them could state would claim a tab, and so
// an agent, of the caller's choosing.
func (c Caller) withSource(source *leapmuxv1.CallSource) (Caller, error) {
	if source == nil {
		return c, nil
	}
	if c.RelayWorkerID == "" {
		return Caller{}, errors.New("only a sibling Worker that relays a call may state its source")
	}
	if source.GetTabId() == "" {
		return Caller{}, errors.New("the call source states no tab")
	}
	provider := source.GetAgentProvider()
	if _, known := leapmuxv1.AgentProvider_name[int32(provider)]; !known {
		return Caller{}, fmt.Errorf("the call source states no known provider: %d", provider)
	}
	// UNSPECIFIED states a terminal tab, which no agent runs in.
	c.SourceTabID, c.SourceProvider = source.GetTabId(), provider
	return c, nil
}

// NewCaller pairs a direct account identity with a grant.
func NewCaller(userID userid.UserID, scopes authscope.ScopeSet) Caller {
	return Caller{UserID: userID, Scopes: scopes, Origin: CallerOriginDirect}
}

// LocalAgentCaller builds an unscoped Caller for trusted owner contexts (such
// as service unit tests that exercise full owner authority). Same-Worker local
// IPC from tab and quake-terminal processes uses LocalIPCCaller instead so
// untrusted agent processes cannot reach SCOPE_WORKER_ADMIN procedures.
func LocalAgentCaller(userID userid.UserID) Caller {
	return NewCaller(userID, authscope.UnscopedGrant())
}

// LocalIPCCaller builds the Caller for requests arriving over the Worker's
// local control IPC socket (tab agents, terminal tabs, and quake terminals).
// Its scope set matches authscope.DelegationCeiling(), keeping same-Worker
// local IPC consistent with cross-Worker delegation and refusing
// SCOPE_WORKER_ADMIN procedures (such as mutating SSH host management).
func LocalIPCCaller(userID userid.UserID) Caller {
	return Caller{UserID: userID, Scopes: authscope.DelegationCeiling(), Origin: CallerOriginLocalIPC}
}

func (c Caller) IsDirectAccount() bool {
	return c.Origin == CallerOriginDirect
}

// IsLocalIPC reports whether the request arrived over the Worker's local
// control IPC socket (tab agent, workspace terminal, or quake terminal).
func (c Caller) IsLocalIPC() bool {
	return c.Origin == CallerOriginLocalIPC
}

// IsLiveDirectAccount reports whether the request arrived over an active
// direct E2EE channel owned by the account user (neither local IPC nor a
// relayed tab call).
func (c Caller) IsLiveDirectAccount() bool {
	return c.Origin == CallerOriginDirect &&
		c.RelayWorkerID == "" &&
		c.SourceTabID == "" &&
		c.ChannelLifetime != nil &&
		c.ChannelLifetime.Err() == nil
}

// Allows reports whether this caller's grant reaches one scope.
func (c Caller) Allows(scope leapmuxv1.Scope) bool { return c.Scopes.Allows(scope) }
