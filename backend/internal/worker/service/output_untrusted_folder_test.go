package service

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// The report of an untrusted folder goes to the wired function with its agent and its
// provider. Without a function, it is dropped.
func TestNoteUntrustedFolderReachesTheWiredFunction(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	h := NewOutputHandler(nil, nil, NewWatcherManager(), agent.NewManager(testRegistry, nil), nil, nil)
	sink := &agentOutputSink{h: h, agentID: "agent-1", rootAgentID: "agent-1", agentProvider: provider}
	sink.NoteUntrustedFolder("/work/run-1", []string{"MCP servers"})

	type report struct {
		agentID       string
		provider      leapmuxv1.AgentProvider
		path          string
		configuration []string
	}
	var got []report
	h.SetUntrustedFolderFunc(func(agentID string, provider leapmuxv1.AgentProvider, path string, configuration []string) {
		got = append(got, report{agentID, provider, path, configuration})
	})
	sink.NoteUntrustedFolder("/work/run-1", []string{"MCP servers"})
	assert.Equal(t, []report{{"agent-1", provider, "/work/run-1", []string{"MCP servers"}}}, got)
}
