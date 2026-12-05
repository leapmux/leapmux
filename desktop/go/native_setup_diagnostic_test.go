package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nativeSetupFixtureCommand(t *testing.T, file, function, script string) *exec.Cmd {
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
$path = (Resolve-Path -LiteralPath (Join-Path 'testdata' $env:LEAPMUX_NATIVE_FIXTURE_FILE)).Path
$ast = [System.Management.Automation.Language.Parser]::ParseFile($path, [ref]$tokens, [ref]$errors)
if ($errors) { throw $errors[0].Message }
$helper = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $env:LEAPMUX_NATIVE_FIXTURE_FUNCTION
}, $false)
if (!$helper) { throw "The fixture is missing $env:LEAPMUX_NATIVE_FIXTURE_FUNCTION." }
. ([scriptblock]::Create($helper.Extent.Text))
`
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", load+script)
	cmd.Env = append(cmd.Environ(), "LEAPMUX_NATIVE_FIXTURE_FILE="+file, "LEAPMUX_NATIVE_FIXTURE_FUNCTION="+function)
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
	cmd := nativeSetupFixtureCommand(t, "native_setup_standard_account.ps1", "Invoke-NativeSetupCli", script)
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
	cmd := nativeSetupFixtureCommand(t, "native_setup_standard_account.ps1", "Test-FirstUseSkillTarget", script)
	home := t.TempDir()
	cmd.Env = append(cmd.Env, "LEAPMUX_NATIVE_FIXTURE_HOME="+home)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	message := string(out)
	assert.Contains(t, message, "Setup refused the absent skill directory")
	assert.Contains(t, message, "owner differs")
}

func TestWindowsSetupWindowChecksThePreviewAndInstalledSkill(t *testing.T) {
	const script = `
$script:phase = 'launcher'
$script:observedChoices = @()
$skill = Join-Path $env:LEAPMUX_NATIVE_FIXTURE_HOME 'SKILL.md'
function Wait-SetupUI($app, $description, $read, $seconds) {
    $result = & $read 'owned-window'
    if ($null -eq $result) { throw "No control for $description." }
    return $result
}
function Find-SetupControl($root, $name, $type, [switch]$prefix, [switch]$enabled) {
    if ($root -cne 'owned-window') { throw 'The driver left the owned window.' }
    switch ($script:phase) {
        'launcher' { if ($name -ceq 'Connect') { return $true } }
        'workspace' { if ($name -ceq 'Toggle left sidebar') { return $true } }
        'review' { if ($name -ceq $skill) { return $true } }
        'applied' { if ($name -ceq 'Results by destination') { return $true } }
    }
}
function Find-AppliedSkill($root, $path) {
    if ($root -ceq 'owned-window' -and $script:phase -ceq 'applied' -and $path -ceq $skill) { return $true }
}
function Invoke-SetupControl($app, $name, $type, [switch]$expand) {
    switch ("$script:phase/$name") {
        'launcher/Connect' { $script:phase = 'workspace' }
        'workspace/Menu' { $script:phase = 'menu' }
        'menu/Developer tools...' { $script:phase = 'status' }
        'status/Review setup' { $script:phase = 'choices' }
        'choices/Review changes' { $script:phase = 'review' }
        'review/Apply selected' {
            $script:phase = 'applied'
            [IO.File]::WriteAllText($skill, $env:LEAPMUX_NATIVE_FIXTURE_SKILL)
        }
        default { throw "Unexpected action '$name' during $script:phase." }
    }
}
function Set-SetupChoice($app, $label, $selected) {
    if ($script:phase -cne 'choices') { throw 'Changed choices outside the setup form.' }
    $script:observedChoices += "$label=$selected"
}
$choices = @(@{label='Command-line tools';selected=$false}, @{label='leapmux-review';selected=$true})
Invoke-PackagedSkillSetup 'app' $skill $choices
if ($script:phase -cne 'applied' -or ($script:observedChoices -join ',') -cne 'Command-line tools=False,leapmux-review=True') {
    throw 'The driver did not apply exactly the reviewed choices.'
}
`
	for _, tc := range []struct {
		name, diskContent, wantError string
		preexisting                  bool
	}{
		{"reviewed skill", "name: leapmux-review\n", "", false},
		{"incorrect installed skill", "name: leapmux\n", "does not identify leapmux-review", false},
		{"file already present at preview", "name: leapmux-review\n", "Preview already created", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.preexisting {
				require.NoError(t, os.WriteFile(filepath.Join(home, "SKILL.md"), []byte("existing"), 0o600))
			}
			cmd := nativeSetupFixtureCommand(t, "native_setup_uia.ps1", "Invoke-PackagedSkillSetup", script)
			cmd.Env = append(cmd.Env, "LEAPMUX_NATIVE_FIXTURE_HOME="+home, "LEAPMUX_NATIVE_FIXTURE_SKILL="+tc.diskContent)
			output, err := cmd.CombinedOutput()
			if tc.wantError != "" {
				require.Error(t, err)
				require.Contains(t, string(output), tc.wantError)
			} else {
				require.NoError(t, err, "%s", output)
			}
			if tc.preexisting {
				actual, err := os.ReadFile(filepath.Join(home, "SKILL.md"))
				require.NoError(t, err)
				require.Equal(t, "existing", string(actual))
			}
		})
	}
}
