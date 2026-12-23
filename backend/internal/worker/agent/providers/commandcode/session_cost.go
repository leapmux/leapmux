package commandcode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/regularfile"
)

const (
	sessionCostWork = "session-cost"
	// sessionCostDelay is the time between the end of a turn and the read of the
	// session file. Command Code appends the last reply after it reports the end.
	sessionCostDelay = time.Second
)

// sessionCost is the sum of the costs in one session file.
//
// Command Code 1.100.1 calculates a cost for each reply and stores it in the
// session file. Its own total is the sum of these costs. Its RPC interface states
// no cost, and its mod API gives no access to the total.
type sessionCost struct {
	path   string
	offset int64
	usd    float64
	// stated is false while no reply has a cost: Command Code writes none for a
	// model without a price.
	stated bool
}

// read adds the replies that the file at path gained after the former read. The
// file only grows, so a file that is shorter than before is another file.
func (c *sessionCost) read(path string) error {
	file, info, err := regularfile.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if path != c.path || info.Size() < c.offset {
		*c = sessionCost{path: path}
	}
	if _, err := file.Seek(c.offset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			// The next read starts at an incomplete last line again.
			return nil
		}
		if err != nil {
			return err
		}
		c.offset += int64(len(line))
		c.add(line)
	}
}

func (c *sessionCost) add(line []byte) {
	// Most lines hold no cost, and some hold a large tool result.
	if !bytes.Contains(line, []byte(`"costUsd"`)) {
		return
	}
	var entry struct {
		Type    string `json:"type"`
		Message struct {
			Role string `json:"role"`
		} `json:"message"`
		Usage struct {
			CostUSD *float64 `json:"costUsd"`
		} `json:"usage"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "message" || entry.Message.Role != "assistant" ||
		entry.Usage.CostUSD == nil || *entry.Usage.CostUSD < 0 {
		return
	}
	c.usd += *entry.Usage.CostUSD
	c.stated = true
}

// readSessionCostLater reads the cost of the session after sessionCostDelay. A
// turn that ends before that moves the read back.
func (a *Agent) readSessionCostLater() {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.StoppedLocked() {
		return
	}
	if a.costRead != nil {
		a.costRead.Stop()
	}
	a.costRead = a.clock.AfterFunc(sessionCostDelay, func() {
		a.costWork.Run(sessionCostWork, a.publishSessionCost)
	}, "commandcode", sessionCostWork)
}

// stopSessionCostReads stops the timer and waits for a read that runs.
func (a *Agent) stopSessionCostReads() {
	a.Mu.Lock()
	if a.costRead != nil {
		a.costRead.Stop()
	}
	a.Mu.Unlock()
	a.costWork.CloseAndWait()
}

// publishSessionCost reads the session file and publishes a new sum. Only
// costWork runs it, so nothing else touches sessionCost.
func (a *Agent) publishSessionCost() {
	a.Mu.Lock()
	home, sessionID := a.homeDir, a.sessionID
	a.Mu.Unlock()
	path := sessionFile(home, sessionID)
	if path == "" {
		return
	}
	before := a.sessionCost
	if err := a.sessionCost.read(path); err != nil {
		slog.Debug("read the cost of the Command Code session", "agent_id", a.AgentID(), "error", err)
		return
	}
	after := a.sessionCost
	if after.stated && (!before.stated || after.usd != before.usd) {
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyTotalCostUsd: after.usd})
	}
}

// sessionFile returns the file of a session, or "" when it does not exist. The
// name of the project directory comes from a rule of Command Code, so this
// function looks for the file instead of repeating the rule.
func sessionFile(home, sessionID string) string {
	if home == "" || sessionID == "" || filepath.Base(sessionID) != sessionID {
		return ""
	}
	projects := filepath.Join(home, ".commandcode", "projects")
	dirs, err := os.ReadDir(projects)
	if err != nil {
		return ""
	}
	for _, dir := range dirs {
		path := filepath.Join(projects, dir.Name(), sessionID+".jsonl")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}
