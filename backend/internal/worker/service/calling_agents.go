package service

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// An agent must not decide its own permission prompts, and must not turn them off.
//
// Each tab holds a control token, and `leapmux` commands in the tab use it. So an
// agent that may run one `leapmux` command could otherwise approve every other
// command itself. It could also open a terminal and let that terminal do it.
// channel.Caller.Agents therefore states every agent that a call acts for, and
// refuseSelfDecision refuses the call when the target is one of them.
//
// The guard lists who may NOT decide, so it stops an agent that acts alone and no
// other one. These ways stay open:
//
//   - Another agent. An agent can answer the prompts and change the permissions of
//     every agent that did not open it, also of one that it did not open. So two
//     agents that nobody opened can decide for each other.
//   - A new agent. An agent can open an agent with wider permissions than its own.
//     The permission prompt for that command is the place to refuse it.
//   - A terminal of the user. An agent can type a `leapmux` command into a terminal
//     that the user opened. The later call carries only the token of the terminal,
//     so the Worker cannot tell who typed the command. A command that an agent runs
//     through a restart is different: see restartedShellAgents.
//   - A saved sign-in. `leapmux --hub` uses the sign-in that the user saved on the
//     machine, and the Worker sees a call of the user.
//   - The local socket of solo mode. A program of the same operating system account
//     can connect to it without a sign-in, and is then an administrator.

// encodeCallingAgents renders agents for the column opened_by_agents.
func encodeCallingAgents(agents []channel.CallingAgent) string {
	if len(agents) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(agents)
	if err != nil {
		// A string and an integer always encode.
		panic(fmt.Sprintf("encode the calling agents: %v", err))
	}
	return string(raw)
}

// decodeCallingAgents reads the column opened_by_agents. An empty column is a row
// that no agent opened.
func decodeCallingAgents(stored string) ([]channel.CallingAgent, error) {
	if stored == "" {
		return nil, nil
	}
	var agents []channel.CallingAgent
	if err := json.Unmarshal([]byte(stored), &agents); err != nil {
		return nil, fmt.Errorf("decode the agents that opened a tab: %w", err)
	}
	return agents, nil
}

// agentSpawnInfo returns what the control token of an agent takes from its row: the tab,
// the provider, and the agents that its process acts for, which are the agent itself and
// the agents that opened it. The caller fills in the fields of the launch.
func agentSpawnInfo(row db.Agent) (AgentSpawnInfo, error) {
	openers, err := decodeCallingAgents(row.OpenedByAgents)
	if err != nil {
		return AgentSpawnInfo{}, err
	}
	return AgentSpawnInfo{
		TabID:         row.ID,
		AgentProvider: agentlabels.CLIAlias(row.AgentProvider),
		Agents:        append([]channel.CallingAgent{{ID: row.ID, Provider: row.AgentProvider}}, openers...),
	}, nil
}

// restartedShellAgents returns the agents that the shell of a restarted terminal acts
// for. The agents that opened the terminal stay in the list, because they chose the
// terminal. The agents of the caller join them only when the restart runs a command,
// because the caller then chose what runs in the shell.
//
// The row of the terminal keeps the openers alone, so the next restart without a
// command gives the user a shell that acts for no other agent. Until then, a
// `leapmux` command that the user types in this shell counts as the agent's.
func restartedShellAgents(caller channel.Caller, command string, openers []channel.CallingAgent) []channel.CallingAgent {
	if command == "" {
		return openers
	}
	agents := slices.Clone(caller.Agents)
	for _, opener := range openers {
		if !caller.ActsFor(opener.ID) {
			agents = append(agents, opener)
		}
	}
	return agents
}

// refuseSelfDecision answers with PermissionDenied and message, and returns true,
// when the call acts for target. A virtual child has no process of its own, so a
// decision about it belongs to its root agent.
func (svc *Service) refuseSelfDecision(caller channel.Caller, target db.Agent, sender channel.ResponseWriter, message string) bool {
	if len(caller.Agents) == 0 {
		return false
	}
	rootID := target.ID
	if target.ParentAgentID.Valid && target.ParentAgentID.String != "" {
		root, err := svc.Queries.GetRootAgentID(bgCtx(), target.ID)
		if err != nil {
			slog.Error("failed to resolve the root agent of a decision", "agent_id", target.ID, "error", err)
			sendInternalError(sender, "failed to verify the caller")
			return true
		}
		rootID = root
	}
	if !caller.ActsFor(rootID) && !caller.ActsFor(target.ID) {
		return false
	}
	sendPermissionDenied(sender, message)
	return true
}

// refuseSelfInput is refuseSelfDecision for a handler that has only the ID of the
// target. It reads the row only for a call that acts for an agent.
func (svc *Service) refuseSelfInput(caller channel.Caller, agentID string, sender channel.ResponseWriter, message string) bool {
	if len(caller.Agents) == 0 {
		return false
	}
	target, ok := svc.requireAgent(sender, agentID)
	return !ok || svc.refuseSelfDecision(caller, target, sender, message)
}

// refuseAgentEdit answers with PermissionDenied, and returns true, when an agent asks to
// edit a queued input, whichever agent holds the queue.
//
// The queue records no writer of an edit, so the recipient and the transcript take the
// edited text for the words of the user. Nothing that an agent wrote needs the edit: the
// queue refuses an edit of an agent message to everybody (see
// inputqueue.ErrAgentMessageEdit). So every input that is still editable is a message of
// the user, or a command such as `/clear`, whose text an edit could replace.
func refuseAgentEdit(caller channel.Caller, sender channel.ResponseWriter) bool {
	if len(caller.Agents) == 0 {
		return false
	}
	sendPermissionDenied(sender, "an agent cannot edit a queued message, because the edited text would count as the words of the user; to change your own message, remove it from the queue and send it again with the new text or the new time")
	return true
}

// The refusals of refuseSelfDecision.
const (
	msgSelfAnswer   = "an agent cannot answer its own requests"
	msgSelfSettings = "an agent can change only its own model and effort; ask the user to change its permissions and other settings"
	msgSelfRaw      = "an agent cannot send a raw message to itself"
	msgSelfCommand  = "an agent cannot send itself this slash command, because it could change its own permissions; describe the task in words, or ask the user"
)

// changesOnlyModelOrEffort reports whether settings leaves every permission alone.
//
// It lists what an agent MAY change. Providers use different options for their
// permissions, and a list of those would miss the option of the next provider.
func changesOnlyModelOrEffort(settings *leapmuxv1.AgentSettings) bool {
	if settings.GetPermissionPreset() != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		return false
	}
	for id := range settings.GetOptions() {
		if id != agent.OptionIDModel && id != agent.OptionIDEffort {
			return false
		}
	}
	return true
}

// isProviderCommand reports whether text starts with a slash command that the
// runtime of an agent interprets, such as `/permission` of DeepSeek Harness. The
// commands that LeapMux handles itself, `/clear` and `/compact`, are none.
func isProviderCommand(text string) bool {
	kind := inputqueue.ExactCommandClassifier{}.Classify(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, text)
	if kind != leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE {
		return false
	}
	name, slash := strings.CutPrefix(strings.TrimSpace(text), "/")
	if !slash {
		return false
	}
	if end := strings.IndexFunc(name, unicode.IsSpace); end >= 0 {
		name = name[:end]
	}
	// A path such as /etc/hosts is no command.
	return name != "" && !strings.Contains(name, "/")
}
