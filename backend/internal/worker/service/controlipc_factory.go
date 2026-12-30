package service

import (
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// ErrMissingIdentity reports a spawn whose user id was never minted.
//
// It is part of the ControlIPCFactory contract rather than an implementation
// detail, because the service layer must tell it apart from every other
// factory failure. Those are degradable -- the tab starts without remote
// control -- but this one is not: a spawn that cannot name its user would run
// every handler as nobody, so it fails the tab outright, matching HandleOpen,
// which refuses the whole channel rather than installing an unnamed session.
var ErrMissingIdentity = errors.New("remote IPC spawn requires a non-empty user id")

// ControlIPCFactory abstracts the per-agent local-IPC server lifecycle so
// the service layer doesn't depend on the worker's runtime
// (cmd/leapmux/worker.go) directly. Implementations live there and wire
// in the actual controlipc.Server + crossworker.Client.
type ControlIPCFactory interface {
	// AgentSpawning is called just before exec. info describes the
	// spawned tab; the implementation creates a per-agent socket and
	// returns env vars to inject + a cleanup func to call on
	// agent close.
	//
	// Returning (nil, nil, nil) is fine when remote control is
	// disabled for this spawn; the caller proceeds without injecting
	// env vars.
	AgentSpawning(info AgentSpawnInfo) (envVars []string, cleanup func(), err error)
	// TerminalSpawning is the terminal counterpart.
	TerminalSpawning(info TerminalSpawnInfo) (envVars []string, cleanup func(), err error)
	// HoldDelegation keeps userID's hub delegation alive across a swap, and
	// returns the release. It exists because a relaunch has to RETIRE the
	// previous spawn's token before it mints the next one -- the two share a
	// socket path -- and the retire releases that user's delegation. For a user
	// whose only live spawn is the one being replaced, the reference count then
	// reaches zero, which revokes the token through a blocking call to the hub
	// and forces the next call from the tab to mint a fresh one. Holding one
	// reference across the swap keeps the count off zero, so a relaunch costs no
	// hub round trip at all.
	//
	// A nil return is fine: an implementation with no delegation to hold answers
	// with nothing to release.
	HoldDelegation(userID userid.UserID) (release func())
	// RewriteCallingAgent replaces sourceID with replacement in the live
	// calling-agent ancestry of surviving child processes owned by owner on
	// workerID after a failover settles.
	RewriteCallingAgent(owner userid.UserID, workerID, sourceID string, replacement channel.CallingAgent)
}

// ResumeAuthority permits control requests only after the provider proves
// that this process owns the saved session.
type ResumeAuthority interface {
	OutputAdmitted() bool
}

// AgentSpawnInfo identifies a spawning agent so the IPC factory can
// scope its bearer / socket name appropriately. UserID / WorkerID /
// TabID / WorkingDir / AgentProvider feed into LEAPMUX_CONTROL_* env
// vars (TAB_ID, TAB_TYPE=agent, USER_ID, WORKER_ID, WORKING_DIR,
// AGENT_PROVIDER) so child CLI invocations can default flags. Neither
// workspace id nor tile id is here -- the CLI derives both from the tab
// id at command time via the hub's LocateTab RPC.
type AgentSpawnInfo struct {
	ResumeAuthority ResumeAuthority `json:"-"`
	// UserID is already minted: the identity descends from the channel
	// session, whose HandleOpen refuses a blank one. Carrying the type here
	// rather than a string removes a String()/re-mint round-trip and makes a
	// blank spawn identity a compile-time impossibility at every call site.
	UserID          userid.UserID
	WorkerID        string
	TabID           string // The spawned agent's id (becomes LEAPMUX_CONTROL_TAB_ID).
	ControlLaunchID string
	WorkingDir      string
	AgentProvider   string
	// Agents are the agents that the process acts for: this one first, then the
	// agents that opened it. See channel.Caller.Agents.
	Agents []channel.CallingAgent
}

// TerminalSpawnInfo identifies a spawning terminal.
type TerminalSpawnInfo struct {
	// UserID is already minted -- see AgentSpawnInfo.UserID.
	UserID          userid.UserID
	WorkerID        string
	TabID           string // The spawned terminal's id. Always the socket's name.
	ControlLaunchID string
	// IsQuake is true for the shell behind a quake panel, false for a terminal
	// TAB.
	//
	// It decides whether the spawn advertises an ambient TAB at all. A terminal
	// tab advertises itself. A quake terminal advertises NOTHING: it has no
	// CRDT tab, so the hub answers NotFound for its id, and no other tab is
	// honestly "the tab you are in" -- a shell keyed on a working directory can
	// be reached from several tabs, and picking one of them would hand every
	// `leapmux control` command in the panel a target the user did not choose.
	//
	// So LEAPMUX_CONTROL_TAB_ID and _TAB_TYPE are omitted for a quake terminal,
	// and a command that acts on a tab asks for --tab-id. The shell itself is
	// still nameable through LEAPMUX_CONTROL_TERMINAL_ID, and the commands that
	// need only the worker and the directory -- `terminal quake ...` among them
	// -- keep working with no flags at all.
	IsQuake    bool
	WorkingDir string
	// Agents are the agents that the shell acts for, the nearest one first. See
	// channel.Caller.Agents.
	Agents []channel.CallingAgent
	// commandAgents are the callers who chose a restart command.
	commandAgents []channel.CallingAgent
	// Run is the run of an Automation that the shell belongs to, when no tab row of
	// this Worker holds it for this shell (a Quake terminal or a shell restarted
	// with a command) or when a sibling Worker stated it. See channel.Caller.Run.
	Run *leapmuxv1.CallingRun
}
