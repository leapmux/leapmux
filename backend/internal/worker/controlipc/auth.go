// Package controlipc implements the worker's local-IPC ConnectRPC server
// and authentication map. Spawned agents (and opt-in terminals) talk to
// this server over a per-process Unix-domain socket / named pipe; the
// server forwards calls either to the local worker handlers, to a
// sibling worker via the cross-worker channel, or to the hub via the
// worker's hub client (with a delegation token).
package controlipc

import (
	"crypto/sha256"
	"errors"
	"slices"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/service"
)

// TokenInfo describes the credentials a spawned process presents over
// the local IPC socket.
type TokenInfo struct {
	ResumeAuthority service.ResumeAuthority `json:"-"`
	// UserID is the typed identity the factory already proved non-zero;
	// carrying userid.UserID rather than a string keeps this from becoming a
	// second, untyped copy of Router.UserID that could drift from it and that
	// would compare with a fail-open `!= ""` instead of IsZero. TokenInfo is a
	// purely in-process record (no struct tags, never marshalled), so the
	// string projections belong at its readers -- the Whoami proto field, the
	// LEAPMUX_CONTROL_USER_ID env var, the local stream-id segment -- not here.
	UserID   userid.UserID
	WorkerID string // The spawning worker.
	TabID    string // The spawned tab (agent or terminal). Anchor for LocateTab-based derivations.
	// TerminalID is the terminal the process is running INSIDE, and it is set
	// for every terminal spawn -- a tab or a quake shell -- and empty for an
	// agent.
	//
	// It exists because those two are not always the same id. A terminal TAB
	// advertises itself as TabID, so this merely repeats it. A QUAKE terminal
	// cannot: it has no CRDT tab, so its TabID is empty (see the Factory's
	// TerminalSpawning). Without this field the shell the user is actually
	// typing in would have no name at all, so `terminal send` / `terminal get`
	// could not address it.
	TerminalID string
	// Agents are the agents that the process acts for; see channel.Caller.Agents.
	Agents []channel.CallingAgent
	// Run is set for a shell whose run stands in no tab row of this Worker, or when a sibling Worker stated it; see service.TerminalSpawnInfo.Run.
	Run               *leapmuxv1.CallingRun
	TabType           leapmuxv1.TabType // Determines which inner-RPC the CLI uses to derive working_dir / etc.
	ControlLaunchID   string            // Set for local agent and workspace terminal IPC resources (empty for quake terminals).
	IssuedAt          time.Time
	DelegationTokenID string // Set lazily when a delegation token has been minted.

	// Context snapshot baked into LEAPMUX_CONTROL_* env vars so the
	// spawned process can default CLI flags. These are stable for the
	// lifetime of the spawn — working dir and provider are set at
	// agent creation and don't change. Workspace id and tile id are
	// intentionally NOT here: they're derivable from the stable tab id
	// via a single hub LocateTab call, so there's no env var to go
	// stale on tab move / cross-workspace move. UserID above is the one
	// identity that IS baked in (emitted as LEAPMUX_CONTROL_USER_ID): it
	// is the spawn's own authenticated principal, fixed when the process
	// is launched rather than looked up from a row, so there is nothing
	// for it to drift against.
	//
	// It is INFORMATIONAL only -- no CLI flag defaults from it, and no
	// code reads it. There is deliberately no user-id axis in the
	// resolver (see cli/control/resolve.Resolve): the tenant is implied by
	// the authenticated session, so no hub RPC takes one. It is shipped
	// because the LEAPMUX_CONTROL_*_ID env contract is documented surface
	// that agent scripts read to learn who they are running as.
	WorkingDir    string
	AgentProvider string // Empty for terminals.
}

// TokenStore maps LEAPMUX_CONTROL_TOKEN values to their TokenInfo. The
// store is per-process, in-memory, and tied to the worker's lifetime —
// agents that survive the worker process get fresh sockets+tokens on
// the next launch.
type TokenStore struct {
	mu     sync.RWMutex
	byHash map[[32]byte]TokenInfo
}

// NewTokenStore returns an empty store.
func NewTokenStore() *TokenStore {
	return &TokenStore{byHash: map[[32]byte]TokenInfo{}}
}

// Register adds a token. Returns the raw token; callers should set it
// in the spawned process's environment as LEAPMUX_CONTROL_TOKEN. We hash
// the raw token before storing so a memory dump doesn't expose the
// bearer in a directly-usable form.
func (s *TokenStore) Register(rawToken string, info TokenInfo) {
	hash := hashToken(rawToken)
	s.mu.Lock()
	s.byHash[hash] = info
	s.mu.Unlock()
}

// Lookup returns the TokenInfo for the given raw token, or
// ErrUnknownToken if the token isn't registered. The comparison is
// constant-time.
func (s *TokenStore) Lookup(rawToken string) (TokenInfo, error) {
	hash := hashToken(rawToken)
	s.mu.RLock()
	info, ok := s.byHash[hash]
	s.mu.RUnlock()
	if !ok {
		return TokenInfo{}, ErrUnknownToken
	}
	return info, nil
}

// RewriteCallingAgent updates the ancestry of calls admitted after failover.
// Lookups already in progress keep their original immutable ancestry.
func (s *TokenStore) RewriteCallingAgent(owner userid.UserID, workerID, sourceID string, replacement channel.CallingAgent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, info := range s.byHash {
		if !info.UserID.MatchesUser(owner) || info.WorkerID != workerID || info.TabID == sourceID {
			continue
		}
		at := slices.IndexFunc(info.Agents, func(agent channel.CallingAgent) bool { return agent.ID == sourceID })
		if at == -1 {
			continue
		}
		info.Agents = slices.Clone(info.Agents)
		info.Agents[at] = replacement
		s.byHash[hash] = info
	}
}

// SetDelegationTokenID records that a delegation token has been minted
// for this raw token (so subsequent hub/cross-worker calls reuse the
// same delegation rather than minting per-call).
func (s *TokenStore) SetDelegationTokenID(rawToken, delegationTokenID string) {
	hash := hashToken(rawToken)
	s.mu.Lock()
	if info, ok := s.byHash[hash]; ok {
		info.DelegationTokenID = delegationTokenID
		s.byHash[hash] = info
	}
	s.mu.Unlock()
}

// Revoke removes a token. Idempotent.
func (s *TokenStore) Revoke(rawToken string) {
	hash := hashToken(rawToken)
	s.mu.Lock()
	delete(s.byHash, hash)
	s.mu.Unlock()
}

// hashToken returns a deterministic 32-byte hash of the raw token so
// the in-memory map can compare without storing the bearer verbatim.
// Uses SHA-256 for collision resistance: the previous XOR-window
// reduction collided trivially (any two tokens that differed only at
// positions 32 apart hashed identically), which would let a forged
// token resolve to a real bearer's TokenInfo.
func hashToken(raw string) [32]byte {
	return sha256.Sum256([]byte(raw))
}

// ErrUnknownToken is returned by Lookup when the raw token is not
// registered.
var ErrUnknownToken = errors.New("controlipc: unknown token")
