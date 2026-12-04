package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// The agent policy of a Worker (Design → Trust and evidence) says whether
// agents may use its browsers: OFF refuses them, ASK makes each agent's first
// call in a session wait for the user's approval, and ON lets them work. The
// file <DataDir>/browser-policy.json keeps it as {"agent_policy": <ordinal>},
// the ordinal of WorkerBrowserAgentPolicy.

// policyFileName is the policy file's name in the Worker's data directory.
const policyFileName = "browser-policy.json"

// MsgAgentBrowsersOff refuses an agent's browser call under the policy OFF.
const MsgAgentBrowsersOff = "the user turned off browser use for agents on this Worker"

// policyFile is the file's JSON shape.
type policyFile struct {
	AgentPolicy int32 `json:"agent_policy"`
}

// PolicyStore holds a Worker's agent policy and keeps it in its file.
type PolicyStore struct {
	dataDir string

	mu     sync.Mutex
	policy leapmuxv1.WorkerBrowserAgentPolicy
}

// LoadPolicyStore reads the policy of the Worker whose data directory is
// dataDir. An absent file, and an empty dataDir, mean ON. A file that cannot
// be read or parsed, or that holds a value outside 1 to 3, is logged, and ASK
// applies: an invalid file never gives agents more than the user chose.
func LoadPolicyStore(dataDir string) *PolicyStore {
	return &PolicyStore{dataDir: dataDir, policy: readPolicy(dataDir)}
}

func readPolicy(dataDir string) leapmuxv1.WorkerBrowserAgentPolicy {
	if strings.TrimSpace(dataDir) == "" {
		return leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON
	}
	path := filepath.Join(dataDir, policyFileName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON
	}
	if err != nil {
		slog.Warn("browser: the agent policy file cannot be read; agents must ask", "path", path, "error", err)
		return leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK
	}
	var file policyFile
	if err := json.Unmarshal(raw, &file); err != nil {
		slog.Warn("browser: the agent policy file does not parse; agents must ask", "path", path, "error", err)
		return leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK
	}
	policy := leapmuxv1.WorkerBrowserAgentPolicy(file.AgentPolicy)
	if !validPolicy(policy) {
		slog.Warn("browser: the agent policy file holds an unknown policy; agents must ask", "path", path, "agent_policy", file.AgentPolicy)
		return leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK
	}
	return policy
}

// validPolicy reports whether policy is OFF, ASK, or ON.
func validPolicy(policy leapmuxv1.WorkerBrowserAgentPolicy) bool {
	switch policy {
	case leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF,
		leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK,
		leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON:
		return true
	default:
		return false
	}
}

// Get returns the policy. A change applies to the next call: a call that
// already waits for an approval keeps waiting.
func (p *PolicyStore) Get() leapmuxv1.WorkerBrowserAgentPolicy {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.policy
}

// Set writes policy to the file, with mode 0600, and then applies it. A
// policy other than OFF, ASK, or ON is an ArgumentError; a Worker with no
// data directory cannot keep one.
func (p *PolicyStore) Set(policy leapmuxv1.WorkerBrowserAgentPolicy) error {
	if !validPolicy(policy) {
		return &ArgumentError{Message: "the agent policy must be OFF, ASK, or ON"}
	}
	if strings.TrimSpace(p.dataDir) == "" {
		return errors.New("the Worker has no data directory to keep the agent policy in")
	}
	raw, err := json.Marshal(policyFile{AgentPolicy: int32(policy)})
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := os.MkdirAll(p.dataDir, 0o700); err != nil {
		return fmt.Errorf("create the Worker's data directory: %w", err)
	}
	if err := atomicfile.WriteFile(filepath.Join(p.dataDir, policyFileName), raw, 0o600); err != nil {
		return fmt.Errorf("write the agent policy: %w", err)
	}
	p.policy = policy
	return nil
}

// AgentAdmitted reports whether the user admitted the agent to this session.
// The tab list uses it to disclose details without starting an OPEN approval.
func (s *Session) AgentAdmitted(agentTabID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.trust.admitted[agentTabID]
}
