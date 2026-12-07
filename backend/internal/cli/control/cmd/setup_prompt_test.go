package cmd

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupPromptPreservesMixedSkillSelection(t *testing.T) {
	tool := &pb.SetupOption{Key: &pb.SetupKey{Option: &pb.SetupKey_Tool{Tool: skillsTool}}, Applicable: true}
	skill := func(selected bool) *pb.SetupOption {
		return &pb.SetupOption{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: "leapmux"}}, Applicable: true, SavedChoice: &selected}
	}
	rows := []*setupDestinationResult{{Status: &pb.InspectSetupResponse{Options: []*pb.SetupOption{tool, skill(true)}}}, {Status: &pb.InspectSetupResponse{Options: []*pb.SetupOption{tool, skill(false)}}}}
	var prompt bytes.Buffer
	inv := &cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("+1\n"), Printer: &cli.Printer{Err: &prompt}}
	selection := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
	require.NoError(t, chooseSetupOptions(inv, rows, &selection))
	assert.Contains(t, prompt.String(), "[mixed] skill leapmux")
	for _, row := range rows {
		intent := selection.intent(row.Status)
		assert.Equal(t, []pb.SetupTool{skillsTool}, intent.Tools)
		assert.Empty(t, intent.Changes)
	}
}

func TestSetupChooserPreservesUntouchedMixedTool(t *testing.T) {
	option := func(on bool) *pb.InspectSetupResponse {
		return &pb.InspectSetupResponse{Options: []*pb.SetupOption{{Key: &pb.SetupKey{Option: &pb.SetupKey_Tool{Tool: skillsTool}}, Applicable: true, SavedChoice: &on}}}
	}
	rows := []*setupDestinationResult{{Status: option(false)}, {Status: option(true)}}
	s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
	require.NoError(t, chooseSetupOptions(&cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("\n"), Printer: &cli.Printer{Err: &bytes.Buffer{}}}, rows, &s))
	assert.Empty(t, s.intent(rows[0].Status).Tools)
	assert.Equal(t, []pb.SetupTool{skillsTool}, s.intent(rows[1].Status).Tools)
}

func TestFormatSetupHubWorkersPrompt(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "Also configure 1 Worker connected to https://hub.example? [y/N] ",
		formatSetupHubWorkersPrompt("https://hub.example", 1))
	assert.Equal(t, "Also configure 3 Workers connected to https://hub.example? [y/N] ",
		formatSetupHubWorkersPrompt("https://hub.example", 3))
	assert.NotContains(t, formatSetupHubWorkersPrompt("https://hub\x1b[31m.example\nnext", 2), "\n")
	assert.NotContains(t, formatSetupHubWorkersPrompt("https://hub\x1b[31m.example\nnext", 2), "\x1b")
}

func TestSetupPromptGroupsChildrenUnderParentAndHintsSkills(t *testing.T) {
	t.Parallel()
	// Mirror inventory.go's raw order where cli-dir and shell options appear
	// before their parent tool options.
	rows := []*setupDestinationResult{{Status: &pb.InspectSetupResponse{
		Options: []*pb.SetupOption{
			{Key: &pb.SetupKey{Option: &pb.SetupKey_CliDirectory{CliDirectory: pb.SetupDirectory_SETUP_DIRECTORY_USER}}, Applicable: true, SelectedByDefault: true},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_Completion{Completion: pb.SetupShell_SETUP_SHELL_ZSH}}, Applicable: true, SelectedByDefault: true},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_Tool{Tool: commandsTool}}, Applicable: true, SelectedByDefault: true},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_Tool{Tool: completionTool}}, Applicable: true, SelectedByDefault: false},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_Tool{Tool: skillsTool}}, Applicable: true, SelectedByDefault: false},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "agents"}}, Applicable: true, SelectedByDefault: true},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: "leapmux"}}, Applicable: true, SelectedByDefault: true},
		},
	}}}
	var prompt bytes.Buffer
	inv := &cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("\n"), Printer: &cli.Printer{Err: &prompt}}
	s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
	require.NoError(t, chooseSetupOptions(inv, rows, &s))

	text := prompt.String()
	cmdIdx := strings.Index(text, " 1. [x] Command-line tools\n")
	cliDirIdx := strings.Index(text, "   2. [x] cli-dir user\n")
	compIdx := strings.Index(text, " 3. [ ] Shell completion (off)\n")
	shellIdx := strings.Index(text, "   4. [x] shell zsh\n")
	skillsIdx := strings.Index(text, " 5. [ ] Agent Skills (off)\n")
	targetIdx := strings.Index(text, "   6. [x] target agents\n")
	skillIdx := strings.Index(text, "   7. [x] skill leapmux\n")
	require.GreaterOrEqual(t, cmdIdx, 0, text)
	assert.Less(t, cmdIdx, cliDirIdx, text)
	assert.Less(t, cliDirIdx, compIdx, text)
	assert.Less(t, compIdx, shellIdx, text)
	assert.Less(t, shellIdx, skillsIdx, text)
	assert.Less(t, skillsIdx, targetIdx, text)
	assert.Less(t, targetIdx, skillIdx, text)
	assert.Contains(t, text, "(e.g. +5 to enable Agent Skills)")
}

func TestSetupPromptAutoEnablesParentAndRejectsConflicts(t *testing.T) {
	t.Parallel()
	makeRows := func(skillsOn bool) []*setupDestinationResult {
		return []*setupDestinationResult{{Status: &pb.InspectSetupResponse{
			Options: []*pb.SetupOption{
				{Key: &pb.SetupKey{Option: &pb.SetupKey_Tool{Tool: skillsTool}}, Applicable: true, SelectedByDefault: skillsOn},
				{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "agents"}}, Applicable: true, SelectedByDefault: true},
				{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "claude"}}, Applicable: true, SelectedByDefault: false},
				{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: "leapmux"}}, Applicable: true, SelectedByDefault: true},
			},
		}}}
	}

	t.Run("enabling a skill target auto-enables Agent Skills", func(t *testing.T) {
		rows := makeRows(false)
		s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
		inv := &cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("+3 -2\n"), Printer: &cli.Printer{Err: &bytes.Buffer{}}}
		require.NoError(t, chooseSetupOptions(inv, rows, &s))
		assert.True(t, s.tools[skillsTool])
		assert.True(t, s.choices["target claude"])
		assert.False(t, s.choices["target agents"])
		assert.Contains(t, s.intent(rows[0].Status).Tools, skillsTool)
	})

	t.Run("explicitly disabling Agent Skills conflicts with enabling a child", func(t *testing.T) {
		rows := makeRows(false)
		s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
		inv := &cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("-1 +3\n"), Printer: &cli.Printer{Err: &bytes.Buffer{}}}
		err := chooseSetupOptions(inv, rows, &s)
		require.ErrorContains(t, err, "cannot disable Agent Skills while changing its options")
	})

	t.Run("disabling a child alone while Agent Skills is off is rejected", func(t *testing.T) {
		rows := makeRows(false)
		s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
		inv := &cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("-2\n"), Printer: &cli.Printer{Err: &bytes.Buffer{}}}
		err := chooseSetupOptions(inv, rows, &s)
		require.ErrorContains(t, err, "enable Agent Skills in the same answer")
	})

	t.Run("disabling a child while Agent Skills is already enabled succeeds", func(t *testing.T) {
		rows := makeRows(true)
		s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}}
		inv := &cli.Invocation{Context: t.Context(), Stdin: strings.NewReader("-2\n"), Printer: &cli.Printer{Err: &bytes.Buffer{}}}
		require.NoError(t, chooseSetupOptions(inv, rows, &s))
		assert.False(t, s.choices["target agents"])
		assert.Contains(t, s.intent(rows[0].Status).Tools, skillsTool)
	})
}

func TestSetupOptionsPromptText(t *testing.T) {
	t.Parallel()
	assert.Contains(t, setupOptionsPromptText([]*promptOption{
		{label: "Command-line tools", tool: commandsTool, on: 1, eligible: 1},
		{label: "Shell completion", tool: completionTool, on: 0, eligible: 1},
		{label: "Agent Skills", tool: skillsTool, on: 0, eligible: 1},
	}), "(e.g. +3 to enable Agent Skills)")

	assert.Contains(t, setupOptionsPromptText([]*promptOption{
		{label: "Command-line tools", tool: commandsTool, on: 1, eligible: 1},
		{label: "Shell completion", tool: completionTool, on: 0, eligible: 1},
		{label: "Agent Skills", tool: skillsTool, on: 1, eligible: 1},
	}), "(e.g. +2 to enable Shell completion)")

	assert.Contains(t, setupOptionsPromptText([]*promptOption{
		{label: "Command-line tools", tool: commandsTool, on: 1, eligible: 1},
		{label: "Agent Skills", tool: skillsTool, on: 1, eligible: 1},
	}), "(e.g. +1 or -1)")
}

type setupProbeHub struct {
	rpc.UnimplementedWorkerManagementServiceHandler
	owner   string
	workers []*pb.Worker
}

func (h *setupProbeHub) GetWorkerInventory(context.Context, *pb.GetWorkerInventoryRequest) (*pb.GetWorkerInventoryResponse, error) {
	return &pb.GetWorkerInventoryResponse{OwnerUserId: h.owner}, nil
}

func (h *setupProbeHub) ListWorkers(context.Context, *pb.ListWorkersRequest) (*pb.ListWorkersResponse, error) {
	return &pb.ListWorkersResponse{Workers: h.workers}, nil
}

func TestProbeSetupHubWorkers(t *testing.T) {
	isolateCLIEnv(t)

	setupCmd := NewCommand()
	inv := &cli.Invocation{Context: t.Context(), Command: setupCmd}
	hub, count := probeSetupHubWorkers(inv)
	assert.Empty(t, hub)
	assert.Zero(t, count)

	handler := &setupProbeHub{
		owner: "alice",
		workers: []*pb.Worker{
			{Id: "w-foreign", RegisteredBy: "bob", Online: true},
		},
	}
	mux := http.NewServeMux()
	cs := connect.NewServer()
	rpc.RegisterWorkerManagementServiceHandler(cs, handler)
	connecthttp.Mount(mux, cs)
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)

	require.NoError(t, control.SaveCredentials(srv.URL, control.CredentialFile{
		AccessToken: "tok",
	}))
	require.NoError(t, control.SetDefaultHub(srv.URL))

	hub, count = probeSetupHubWorkers(inv)
	assert.Equal(t, srv.URL, hub)
	assert.Zero(t, count, "foreign workers must not be counted")

	handler.workers = append(handler.workers,
		&pb.Worker{Id: "w-1", RegisteredBy: "alice", Online: true},
		&pb.Worker{Id: "w-2", RegisteredBy: "alice", Online: false},
	)
	hub, count = probeSetupHubWorkers(inv)
	assert.Equal(t, srv.URL, hub)
	assert.Equal(t, 2, count)

	srv.Close()
	hub, count = probeSetupHubWorkers(inv)
	assert.Empty(t, hub)
	assert.Zero(t, count)
}
