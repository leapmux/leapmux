package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

func TestNativeFirstUseSkillChecksTheInitialProfileOwner(t *testing.T) {
	const userSid = "S-1-5-21-10-20-30-1001"
	const script = `
$homeDir = $env:LEAPMUX_NATIVE_FIXTURE_HOME
$userSid = $env:LEAPMUX_NATIVE_FIXTURE_USER
$root = Join-Path (Join-Path $homeDir '.agents') 'skills'
$skill = Join-Path $root 'leapmux'
$payload = Join-Path $skill 'SKILL.md'
$marker = Join-Path $skill '.leapmux-skill.json'
$script:installed = $false

function Test-FirstUseSkillTarget($Program, $HomeDir) {
    if ($Program -cne 'fixture-cli' -or $HomeDir -cne $homeDir) { throw 'Unexpected fixture target.' }
    return $root
}

function Get-Acl($LiteralPath) {
    $isHome = $LiteralPath -ceq $homeDir
    if (!$isHome -and !($LiteralPath -in @((Split-Path -Parent $root), $root, $skill, $payload, $marker))) { throw 'Unexpected ACL lookup.' }
    $owner = if ($isHome) { $env:LEAPMUX_NATIVE_FIXTURE_OWNER } else { $userSid }
    $profileDescriptor = if ($isHome -and $script:installed -and $env:LEAPMUX_NATIVE_FIXTURE_CHANGED -ceq 'true') { 'changed' } else { 'original' }
    $rules = @()
    $principals = @{ $userSid = [Security.AccessControl.FileSystemRights]::FullControl }
    switch ($env:LEAPMUX_NATIVE_FIXTURE_ACCESS) {
        'trusted-write' {
            $principals['S-1-5-18'] = [Security.AccessControl.FileSystemRights]::Write
            $principals['S-1-5-32-544'] = [Security.AccessControl.FileSystemRights]::Write
        }
        'ordinary-read' { $principals['S-1-5-32-545'] = [Security.AccessControl.FileSystemRights]::Read }
        'ordinary-write' { $principals['S-1-5-32-545'] = [Security.AccessControl.FileSystemRights]::Write }
    }
    foreach ($principal in $principals.GetEnumerator()) {
        $rules += [pscustomobject]@{
            AccessControlType = [Security.AccessControl.AccessControlType]::Allow
            IdentityReference = @{ Value = $principal.Key }
            FileSystemRights = $principal.Value
            PropagationFlags = [Security.AccessControl.PropagationFlags]::None
        }
    }
    $acl = [pscustomobject]@{
        OwnerSid = $owner
        Descriptor = $profileDescriptor
        Rules = $rules
        AreAccessRulesProtected = $env:LEAPMUX_NATIVE_FIXTURE_PROTECTED -ceq 'true'
    }
    $acl | Add-Member -MemberType ScriptMethod -Name GetOwner -Value { return @{ Value = $this.OwnerSid } }
    $acl | Add-Member -MemberType ScriptMethod -Name GetSecurityDescriptorSddlForm -Value { return $this.Descriptor }
    $acl | Add-Member -MemberType ScriptMethod -Name GetAccessRules -Value { return $this.Rules }
    return $acl
}

function Invoke-NativeSetupCli($Program, $Step, $Arguments) {
    if ($Program -cne 'fixture-cli' -or ($Arguments[0..5] -join ' ') -cne 'setup --skills --target agents --this-computer --json') {
        throw 'Unexpected first-use invocation.'
    }
    switch ($Step) {
        'first-use skill preview' {
            if ($Arguments[-1] -cne '--dry-run' -or $script:installed) { throw 'The preview changed the fixture.' }
            return @{ data = @{ destinations = @(@{ review = @{ changes = @(@{ actionable = $true; action = 'SETUP_ACTION_INSTALL_SKILL' }) } }) } } | ConvertTo-Json -Depth 8
        }
        'first-use skill install' {
            if ($Arguments[-1] -cne '--yes' -or $script:installed) { throw 'The fixture install ran twice or lacked confirmation.' }
            $script:installed = $true
            [IO.Directory]::CreateDirectory($skill) | Out-Null
            [IO.File]::WriteAllText($payload, 'fixture skill')
            [IO.File]::WriteAllText($marker, '{}')
            return @{ data = @{ destinations = @(@{ receipt = @{ state = 'SETUP_RUN_STATE_COMPLETE'; items = @(@{
                outcome = 'SETUP_OUTCOME_APPLIED'; paths = @($payload)
            }) } }) } } | ConvertTo-Json -Depth 8
        }
        default { throw "Unexpected first-use step $Step." }
    }
}

Test-FirstUseSkillInstall 'fixture-cli' $homeDir $userSid
if (!$script:installed) { throw 'The fixture did not install the skill.' }
`
	for _, tc := range []struct {
		name, owner, access, wantCase, wantError string
		protected, changed                       bool
	}{
		{name: "account-owned profile allows inherited trusted writes", owner: userSid, access: "trusted-write", wantCase: "account-owned profile"},
		{name: "SYSTEM profile allows inherited trusted writes", owner: "S-1-5-18", access: "trusted-write", wantCase: "privileged-owner fallback"},
		{name: "Administrators profile allows protected children", owner: "S-1-5-32-544", protected: true, wantCase: "privileged-owner fallback"},
		{name: "privileged profile allows ordinary read", owner: "S-1-5-18", access: "ordinary-read", wantCase: "privileged-owner fallback"},
		{name: "privileged profile rejects ordinary writes even with protection", owner: "S-1-5-32-544", protected: true, access: "ordinary-write", wantError: "allows another account or group to write"},
		{name: "account-owned profile still requires unchanged access rules", owner: userSid, changed: true, wantError: "changed the existing profile owner or access rules"},
		{name: "refuses evidence from a different account", owner: "S-1-5-19", wantError: "unexpected initial owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := nativeSetupFixtureCommand(t, "native_setup_standard_account.ps1", "Test-FirstUseSkillInstall", script)
			home := t.TempDir()
			cmd.Env = append(cmd.Env,
				"LEAPMUX_NATIVE_FIXTURE_HOME="+home,
				"LEAPMUX_NATIVE_FIXTURE_USER="+userSid,
				"LEAPMUX_NATIVE_FIXTURE_OWNER="+tc.owner,
				"LEAPMUX_NATIVE_FIXTURE_PROTECTED="+strconv.FormatBool(tc.protected),
				"LEAPMUX_NATIVE_FIXTURE_ACCESS="+tc.access,
				"LEAPMUX_NATIVE_FIXTURE_CHANGED="+strconv.FormatBool(tc.changed),
			)
			out, err := cmd.CombinedOutput()
			if tc.wantError != "" {
				require.Error(t, err)
				assert.Contains(t, string(out), tc.wantError)
				assert.Contains(t, string(out), tc.owner)
				if tc.owner == "S-1-5-19" {
					assert.NoDirExists(t, filepath.Join(home, ".agents"))
				}
				return
			}
			require.NoError(t, err, string(out))
			assert.Contains(t, string(out), tc.owner)
			assert.Contains(t, string(out), tc.wantCase)
			if tc.wantCase == "account-owned profile" {
				assert.NotContains(t, string(out), "privileged-owner fallback")
			}
		})
	}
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
