package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The words Smart and Bypass also belong to the permissions of an agent. The mode of the memory is
// another setting, and neither one changes the other.
func TestMemoryMode_IsNoPermissionOfAnAgent(t *testing.T) {
	t.Parallel()
	enums := func(m protoreflect.MessageDescriptor) map[protoreflect.FullName]bool {
		found := map[protoreflect.FullName]bool{}
		var visit func(protoreflect.MessageDescriptor, map[protoreflect.FullName]bool)
		visit = func(m protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) {
			if seen[m.FullName()] {
				return
			}
			seen[m.FullName()] = true
			for i := range m.Fields().Len() {
				if e := m.Fields().Get(i).Enum(); e != nil {
					found[e.FullName()] = true
				}
				if sub := m.Fields().Get(i).Message(); sub != nil {
					visit(sub, seen)
				}
			}
		}
		visit(m, map[protoreflect.FullName]bool{})
		return found
	}
	ofMemory := enums((&leapmuxv1.MemorySettings{}).ProtoReflect().Descriptor())
	ofAgent := enums((&leapmuxv1.AgentSettings{}).ProtoReflect().Descriptor())
	require.NotEmpty(t, ofMemory)
	for name := range ofMemory {
		assert.NotContains(t, ofAgent, name)
	}

	f := newMemoryFixture(t)
	stored := marshalOptions(OptionMap{agent.OptionIDPermissionMode: "on-request"})
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: f.repo, Options: stored})
	f.enable(memorySmart)
	f.enable(memoryBypass)
	row, err := f.svc.Queries.GetAgentByID(t.Context(), "agent-2")
	require.NoError(t, err)
	assert.Equal(t, stored, row.Options, "the permissions of an agent stay")
	require.NoError(t, f.svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{ID: "agent-2", Options: marshalOptions(OptionMap{agent.OptionIDPermissionMode: "never"})}))
	resp := &leapmuxv1.GetMemoryStateResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, resp)
	assert.Equal(t, memoryBypass, resp.GetState().GetMode())
}

// A running program keeps its own memory until its next start, and the app says how many do.
func TestMemory_TheOwnMemoryOfARunningProgram(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t, agent.MemorySupport{StartText: agent.MemoryStartNative})
	count := func() uint32 {
		resp := &leapmuxv1.GetMemoryStateResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, resp)
		return resp.GetState().GetAgentsAtNextStart()
	}
	f.sendFirst("one")
	assert.False(t, f.programs.lastStart(t).SharedMemory)
	assert.Zero(t, count())
	resp := &leapmuxv1.SetMemorySettingsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(true), ChangeId: "on"}, resp)
	assert.EqualValues(t, 1, resp.GetState().GetAgentsAtNextStart())
	assert.EqualValues(t, 1, count())

	f.svc.Agents.StopAndWaitAgent("agent-1")
	assert.Zero(t, count(), "a stopped program starts with the present setting")
	f.send("two")
	assert.True(t, f.programs.lastStart(t).SharedMemory)
	assert.Zero(t, count())
}

// A machine without its first copy does not know the setting, so a program starts as before.
func TestMemory_TheOwnMemoryWithoutACopy(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t, agent.MemorySupport{StartText: agent.MemoryStartNative})
	f.waitForCopy()
	assert.False(t, f.svc.sharedMemoryOn(t.Context()))
}
