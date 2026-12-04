package main

import (
	"bytes"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeSetupCliFailureRetainsPreviewJSON(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("requires PowerShell")
	}
	// Extract the invocation helper without creating a Windows user or
	// writing any startup files.
	const script = `
$ErrorActionPreference = 'Stop'
$tokens = $null
$errors = $null
$path = (Resolve-Path -LiteralPath 'testdata/native_setup_standard_account.ps1').Path
$ast = [System.Management.Automation.Language.Parser]::ParseFile($path, [ref]$tokens, [ref]$errors)
if ($errors) { throw $errors[0].Message }
$helper = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Invoke-NativeSetupCli'
}, $false)
if (!$helper) { throw 'The fixture has no CLI invocation helper.' }
. ([scriptblock]::Create($helper.Extent.Text))
$pwsh = (Get-Process -Id $PID).Path
function FixtureArguments([string]$text, [int]$exitCode) {
    $command = "[Console]::WriteLine('$text'); exit $exitCode"
    @('-NoLogo','-NoProfile','-NonInteractive','-EncodedCommand',[Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($command)))
}
$success = Invoke-NativeSetupCli $pwsh 'successful preview' (FixtureArguments '{"prepared":true}' 0)
if ($success -cne '{"prepared":true}') { throw 'The successful preview did not retain its JSON.' }
Invoke-NativeSetupCli $pwsh 'completion preview' (FixtureArguments '{"error":"review changed"}' 23)
`
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_, err = cmd.Output()
	require.Error(t, err)
	assert.Contains(t, stderr.String(), "Standard-user completion preview exited with 23.")
	assert.Contains(t, stderr.String(), `{"error":"review changed"}`)
}
