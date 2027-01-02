package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/lifecycle"
)

func TestInputDiagnostic(t *testing.T) {
	t.Parallel()
	status := &lifecycle.Status{}
	addInputDiagnostic(status, nil)
	a := &v1.ComputerAvailability{Os: "linux", EffectivePolicy: v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL}
	addInputDiagnostic(status, a)
	a.LinuxInputSetup = &v1.LinuxInputSetup{}
	a.EffectivePolicy = v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	addInputDiagnostic(status, a)
	require.Empty(t, status.Diagnostics)
	a.EffectivePolicy = v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL
	addInputDiagnostic(status, a)
	require.Len(t, status.Diagnostics, 1)
	require.Contains(t, status.Diagnostics[0].Body, "computer check")
	var report bytes.Buffer
	printStatusReport(&report, "worker", *status, "")
	require.Contains(t, report.String(), "Keyboard access: The stop shortcut")
}
func TestOptionalSetupPrompt(t *testing.T) {
	t.Parallel()
	for answer, want := range map[string]bool{"\n": true, " yes\n": true, "Y\n": true, "n\n": false, "yes": false, "": false, "maybe\n": false} {
		var out bytes.Buffer
		require.Equal(t, want, confirmLocalSetup(t.Context(), &out, strings.NewReader(answer), "Run?"), answer)
		require.Contains(t, out.String(), "[Y/n]")
	}
}
