package cmd

import (
	"bytes"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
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
