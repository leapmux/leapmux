package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// compressCommand is Hermes's own command for a compaction. The gateway leaves it
// to its clients. LeapMux's `/compact` reaches CompactContext instead.
const compressCommand = "/compress"

// compactionTimeout limits a manual compaction. A model call writes the summary.
const compactionTimeout = 15 * time.Minute

// prompt returns the text that the client must submit, or "".
func (r dispatchResult) prompt() string {
	if r.Type == dispatchSend || r.Type == dispatchSkill {
		return r.Message
	}
	return ""
}

// runSlashCommand runs content when it is a command of Hermes. It returns the
// prompt to submit, or done when the command left nothing to submit. Text that
// only looks like a command, such as a path, stays the user's prompt.
func (a *Agent) runSlashCommand(sessionID, content string) (prompt string, done bool, err error) {
	name, argument, ok := slashCommand(content)
	if !ok {
		return content, false, nil
	}
	if name == compressCommand {
		return "", true, a.compact(argument)
	}
	answer, err := a.execSlash(sessionID, strings.TrimSpace(content))
	if err != nil {
		if reason, refused := refusalReason(err); refused && reason == reasonUnsupportedSlash {
			if known := a.hasClientCommand(sessionID, name); known {
				return "", false, fmt.Errorf("%s works only in the terminal UI of Hermes", name)
			}
			return content, false, nil
		}
		return "", false, err
	}
	if prompt := answer.prompt(); prompt != "" {
		return prompt, false, nil
	}
	text := answer.Output
	if text == "" {
		text = answer.Message
	}
	a.persistCommandOutput(text)
	return "", true, nil
}

// slashCommand splits a command into its name and its argument. A command name
// starts with a letter and holds no further slash.
func slashCommand(content string) (name, argument string, ok bool) {
	content = strings.TrimSpace(content)
	name, argument, _ = strings.Cut(content, " ")
	if line, rest, found := strings.Cut(name, "\n"); found {
		name, argument = line, rest+" "+argument
	}
	if len(name) < 2 || name[0] != '/' || strings.Contains(name[1:], "/") || !unicode.IsLetter(rune(name[1])) {
		return "", "", false
	}
	return strings.ToLower(name), strings.TrimSpace(argument), true
}

func (a *Agent) execSlash(sessionID, command string) (dispatchResult, error) {
	var answer dispatchResult
	err := a.gateway.call(a.ctx, methodSlashExec, map[string]any{"session_id": sessionID, "command": command}, &answer)
	return answer, err
}

// hasClientCommand reports whether Hermes lists the command, although its gateway
// does not run it.
func (a *Agent) hasClientCommand(sessionID, name string) bool {
	var catalog struct {
		Pairs [][]string `json:"pairs"`
	}
	if a.gateway.call(a.ctx, methodCommandsCatalog, map[string]any{"session_id": sessionID}, &catalog) != nil {
		return false
	}
	for _, pair := range catalog.Pairs {
		if len(pair) > 0 && strings.EqualFold(pair[0], name) {
			return true
		}
	}
	return false
}

// persistCommandOutput shows the text that a command printed, in the form of
// Hermes's own command result.
func (a *Agent) persistCommandOutput(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	raw, err := json.Marshal(map[string]string{"type": contracts.HermesEventCommandOutput, "output": text})
	if err != nil {
		return
	}
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	a.persistNotification(agent.MessageContent{Original: raw, AgentSessionID: a.session()})
}

// CompactContext compacts the conversation, and returns when the summary is
// stored. The next turn then uses it.
func (a *Agent) CompactContext() error {
	a.mu.Lock()
	err := a.checkInputLocked(nil)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	return a.compact("")
}

// compact runs a manual compaction. The caller holds opMu. The agent counts as
// busy until the end, so the input queue keeps later prompts.
func (a *Agent) compact(focus string) error {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return errAgentStopped
	}
	if a.turn != nil {
		a.mu.Unlock()
		return agent.ErrAgentBusy
	}
	a.compacting = true
	a.mu.Unlock()
	a.PublishTurnActive()
	providerkit.PublishCompaction(a.sink, "manual")
	defer func() {
		a.mu.Lock()
		a.compacting = false
		a.mu.Unlock()
		providerkit.EndCompaction(a.sink)
		a.PublishTurnActive()
	}()
	payload := map[string]any{}
	if focus != "" {
		payload["focus"] = focus
	}
	ctx, cancel := context.WithTimeout(a.ctx, compactionTimeout)
	defer cancel()
	// The session.updated event of the change writes the transcript row.
	if err := a.mutate(ctx, contracts.HermesSessionOperationCompress, payload, nil); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return fmt.Errorf("compact the Hermes conversation: %w", err)
	}
	return nil
}
