package main

import (
	"bytes"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nativeSetupFixtureCommand(t *testing.T, function, script string) *exec.Cmd {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("requires PowerShell")
	}
	// Load the function without running the Windows account or profile fixture.
	const load = `
$ErrorActionPreference = 'Stop'
$tokens = $null
$errors = $null
$path = (Resolve-Path -LiteralPath 'testdata/native_setup_standard_account.ps1').Path
$ast = [System.Management.Automation.Language.Parser]::ParseFile($path, [ref]$tokens, [ref]$errors)
if ($errors) { throw $errors[0].Message }
$helper = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $env:LEAPMUX_NATIVE_FIXTURE_FUNCTION
}, $false)
if (!$helper) { throw "The fixture is missing $env:LEAPMUX_NATIVE_FIXTURE_FUNCTION." }
. ([scriptblock]::Create($helper.Extent.Text))
`
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", load+script)
	cmd.Env = append(cmd.Environ(), "LEAPMUX_NATIVE_FIXTURE_FUNCTION="+function)
	return cmd
}

func TestNativeSetupCliFailureRetainsPreviewJSON(t *testing.T) {
	const script = `
$pwsh = (Get-Process -Id $PID).Path
function FixtureArguments([string]$text, [int]$exitCode) {
    $command = "[Console]::WriteLine('$text'); exit $exitCode"
    @('-NoLogo','-NoProfile','-NonInteractive','-EncodedCommand',[Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($command)))
}
$success = Invoke-NativeSetupCli $pwsh 'successful preview' (FixtureArguments '{"prepared":true}' 0)
if ($success -cne '{"prepared":true}') { throw 'The successful preview did not retain its JSON.' }
Invoke-NativeSetupCli $pwsh 'completion preview' (FixtureArguments '{"error":"review changed"}' 23)
`
	cmd := nativeSetupFixtureCommand(t, "Invoke-NativeSetupCli", script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_, err := cmd.Output()
	require.Error(t, err)
	assert.Contains(t, stderr.String(), "Standard-user completion preview exited with 23.")
	assert.Contains(t, stderr.String(), `{"error":"review changed"}`)
}

func TestNativeFirstUseSkillCheckReportsThePackagedCLIReason(t *testing.T) {
	const script = `
$homeDir = $env:LEAPMUX_NATIVE_FIXTURE_HOME
$root = Join-Path (Join-Path $homeDir '.agents') 'skills'
$target = @{ key = @{ skill_target = 'agents' }; resolved_paths = @($root); applicable = $true }
function Invoke-NativeSetupCli($program, $step, $arguments) {
    if ($program -cne 'fixture-cli' -or ($arguments -join ' ') -cne 'setup status --this-computer --json') {
        throw 'The fixture did not request a read-only local inspection.'
    }
    @{ data = @{ destinations = @(@{ status = @{ home = $homeDir; options = @($target) } }) } } | ConvertTo-Json -Depth 8
}
$null = Test-FirstUseSkillTarget 'fixture-cli' $homeDir
$target.Remove('applicable')
$target.reason = "Setup cannot use $homeDir for skills because its owner differs."
Test-FirstUseSkillTarget 'fixture-cli' $homeDir
`
	cmd := nativeSetupFixtureCommand(t, "Test-FirstUseSkillTarget", script)
	home := t.TempDir()
	cmd.Env = append(cmd.Env, "LEAPMUX_NATIVE_FIXTURE_HOME="+home)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	message := string(out)
	assert.Contains(t, message, "Setup refused the absent skill directory")
	assert.Contains(t, message, "owner differs")
}
