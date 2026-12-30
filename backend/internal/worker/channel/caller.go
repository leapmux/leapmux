package channel

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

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
// It is a VALUE that a handler can copy and hold without a lifetime question.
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
	// Agents are the agents that the call acts for, the nearest one first: the
	// agent of an agent tab, then the agent that opened the tab, and so on. A
	// terminal that an agent opened, or restarted with a command, acts for that
	// agent, because the agent chose what runs in it. Empty for a call of the
	// user: from the browser, from the CLI outside a tab, or from any other
	// terminal.
	//
	// Like SourceTabID, it comes from the token store or from a sibling Worker,
	// and never from the client.
	Agents []CallingAgent
	// Run is the Automation run that a sibling Worker states for a call that it
	// relays, or nil. The rows of a run stand only on the Worker that runs it, so
	// the handler of another Worker cannot find the run itself. A call from a shell
	// that such a call started has it also, from its control token. Every other call
	// from a tab of this Worker has no value here: Service.runOfCaller answers for both.
	Run *leapmuxv1.CallingRun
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
	if source.GetTabId() == "" && len(source.GetAgents()) == 0 {
		return Caller{}, errors.New("the call source states no tab and no agent")
	}
	agents := make([]CallingAgent, 0, len(source.GetAgents()))
	for _, stated := range source.GetAgents() {
		provider := stated.GetAgentProvider()
		if _, known := leapmuxv1.AgentProvider_name[int32(provider)]; !known || provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || stated.GetAgentId() == "" {
			return Caller{}, fmt.Errorf("the call source states an unusable agent: %q with provider %d", stated.GetAgentId(), provider)
		}
		agents = append(agents, CallingAgent{
			ID: stated.GetAgentId(), Provider: provider, Title: stated.GetTitle(), WorkspaceID: stated.GetWorkspaceId(),
		})
	}
	c.SourceTabID, c.Agents, c.Run = source.GetTabId(), agents, source.GetRun()
	return c, nil
}

// CallingAgent is one agent that a call acts for; see Caller.Agents.
type CallingAgent struct {
	ID       string                  `json:"id"`
	Provider leapmuxv1.AgentProvider `json:"provider"`
	// Title and WorkspaceID are set only in a call that a sibling Worker relays,
	// because the receiving Worker has no row for the agent. No column and no
	// stored creation keeps them. Both are empty for an agent that lives on a third
	// Worker.
	Title       string `json:"-"`
	WorkspaceID string `json:"-"`
}

// CallingAgents is the form of Caller.Agents that the Worker stores with each tab that
// such a call opens: a JSON array in the columns opened_by_agents.
type CallingAgents []CallingAgent

// Value renders the agents. No agent is an empty array, which is the one form of a tab
// that the user opened.
func (a CallingAgents) Value() (driver.Value, error) {
	if len(a) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal([]CallingAgent(a))
	return string(raw), err
}

// Scan reads the agents.
func (a *CallingAgents) Scan(stored any) error {
	text, ok := stored.(string)
	if !ok {
		return fmt.Errorf("read the agents that opened a tab: the column holds a %T", stored)
	}
	if err := json.Unmarshal([]byte(text), (*[]CallingAgent)(a)); err != nil {
		return fmt.Errorf("read the agents that opened a tab: %w", err)
	}
	return nil
}

// CallSourceOf states the tab, the agents, and the run of c, for a call that is
// relayed to a sibling Worker. withSource reads them there. It returns nil when
// there is nothing to state.
func CallSourceOf(c Caller) *leapmuxv1.CallSource {
	if c.SourceTabID == "" && len(c.Agents) == 0 {
		return nil
	}
	source := &leapmuxv1.CallSource{TabId: c.SourceTabID, Run: c.Run}
	for _, a := range c.Agents {
		source.Agents = append(source.Agents, &leapmuxv1.CallingAgent{
			AgentId: a.ID, AgentProvider: a.Provider, Title: a.Title, WorkspaceId: a.WorkspaceID,
		})
	}
	return source
}

// ActsFor reports whether the call comes from the agent agentID: from its own tab,
// or from a tab that it opened, directly or through other tabs.
func (c Caller) ActsFor(agentID string) bool {
	return slices.ContainsFunc(c.Agents, func(a CallingAgent) bool { return a.ID == agentID })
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
