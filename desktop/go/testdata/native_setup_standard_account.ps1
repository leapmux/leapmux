# Run only on the disposable Windows package runner.
param(
    [Parameter(Mandatory)][string]$Cli,
    [ValidateSet('Parent','Skills','Prepare','Apply','Uninstall')][string]$Phase = 'Parent',
    [string]$ExpectedSid
)

function Invoke-NativeSetupCli([string]$Program, [string]$Step, [string[]]$Arguments) {
    $PSNativeCommandUseErrorActionPreference = $false
    $output = & $Program @Arguments
    $code = $LASTEXITCODE
    if ($code -ne 0) {
        if ($output) { [Console]::Error.WriteLine(($output -join [Environment]::NewLine)) }
        throw "Standard-user $Step exited with $code."
    }
    return $output
}

function Test-FirstUseSkillTarget([string]$Program, [string]$HomeDir) {
    $agents = Join-Path $HomeDir '.agents'
    $root = Join-Path $agents 'skills'
    if (Test-Path -LiteralPath $agents) { throw "The first-use check expected the profile to be the first existing parent of $root." }
    $json = Invoke-NativeSetupCli $Program 'first-use skill inspection' @('setup','status','--this-computer','--json')
    $destinations = @(($json | ConvertFrom-Json).data.destinations)
    if ($destinations.Count -ne 1 -or $destinations[0].status.home -ne $HomeDir) {
        throw 'Setup did not inspect the disposable account home.'
    }
    $targets = @($destinations[0].status.options | Where-Object { $_.key.skill_target -eq 'agents' })
    if ($targets.Count -ne 1 -or @($targets[0].resolved_paths).Count -ne 1 -or $targets[0].resolved_paths[0] -ne $root) {
        throw "Setup did not report the default agents target at $root."
    }
    if (Test-Path -LiteralPath $agents) { throw "Inspection created a parent of the skill directory at $root." }
    if (!$targets[0].applicable) { throw "Setup refused the absent skill directory at $root. $($targets[0].reason)" }
    return $root
}

function Test-FirstUseSkillInstall([string]$Program, [string]$HomeDir, [string]$UserSid) {
    $sections = [Security.AccessControl.AccessControlSections]::Owner -bor [Security.AccessControl.AccessControlSections]::Access
    $profileAcl = Get-Acl -LiteralPath $HomeDir
    $profileDescriptor = $profileAcl.GetSecurityDescriptorSddlForm($sections)
    $ownerSid = $profileAcl.GetOwner([Security.Principal.SecurityIdentifier]).Value
    $privilegedProfile = $ownerSid -in @('S-1-5-18', 'S-1-5-32-544')
    if (!$privilegedProfile -and $ownerSid -cne $UserSid) {
        throw "The first-use skill profile has unexpected initial owner SID $ownerSid."
    }
    $profileCase = if ($privilegedProfile) { 'privileged-owner fallback' } else { 'account-owned profile' }
    [Console]::WriteLine("The first-use skill profile initially had owner SID $ownerSid ($profileCase).")
    $root = Test-FirstUseSkillTarget $Program $HomeDir
    $agents = [IO.Path]::GetDirectoryName($root)
    $setupArgs = @('setup','--skills','--target','agents','--this-computer','--json')
    $preview = Invoke-NativeSetupCli $Program 'first-use skill preview' ($setupArgs + '--dry-run')
    $review = ($preview | ConvertFrom-Json).data.destinations[0].review
    if (!@($review.changes | Where-Object { $_.actionable -and $_.action -eq 'SETUP_ACTION_INSTALL_SKILL' }).Count) {
        throw 'The first-use preview did not include a skill install.'
    }
    if (Test-Path -LiteralPath $agents) { throw "The skill preview created a parent of $root." }
    $applied = Invoke-NativeSetupCli $Program 'first-use skill install' ($setupArgs + '--yes')
    $receipt = ($applied | ConvertFrom-Json).data.destinations[0].receipt
    $skill = Join-Path $root 'leapmux'
    $payload = Join-Path $skill 'SKILL.md'
    $marker = Join-Path $skill '.leapmux-skill.json'
    $installed = @($receipt.items | Where-Object { $_.outcome -eq 'SETUP_OUTCOME_APPLIED' -and $_.paths -contains $payload })
    if ($receipt.state -ne 'SETUP_RUN_STATE_COMPLETE' -or $installed.Count -ne 1 -or
        !(Test-Path -LiteralPath $payload -PathType Leaf) -or !(Test-Path -LiteralPath $marker -PathType Leaf)) {
        throw 'Setup did not complete the first skill install and publish its ownership marker.'
    }
    $trustedWriters = @($UserSid, 'S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464')
    $writeRights = [Security.AccessControl.FileSystemRights]::Write -bor
        [Security.AccessControl.FileSystemRights]::DeleteSubdirectoriesAndFiles -bor
        [Security.AccessControl.FileSystemRights]::Delete -bor
        [Security.AccessControl.FileSystemRights]::ChangePermissions -bor
        [Security.AccessControl.FileSystemRights]::TakeOwnership
    $protected = 0
    foreach ($path in @($agents, $root, $skill, $payload, $marker)) {
        $acl = Get-Acl -LiteralPath $path
        if ($acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -ne $UserSid) {
            throw "Setup did not create a skill entry owned by the disposable account at $path."
        }
        if ($acl.AreAccessRulesProtected) { $protected++ }
        $foreignWrites = @($acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier]) | Where-Object {
            $_.AccessControlType -eq [Security.AccessControl.AccessControlType]::Allow -and
            $_.IdentityReference.Value -notin $trustedWriters -and
            !($_.PropagationFlags -band [Security.AccessControl.PropagationFlags]::InheritOnly) -and
            ($_.FileSystemRights -band $writeRights)
        })
        if ($foreignWrites.Count) {
            throw "The installed skill entry at $path allows another account or group to write."
        }
    }
    [Console]::WriteLine("The skill install verified five account-owned entries with safe write access ($protected protected DACLs).")
    $currentDescriptor = (Get-Acl -LiteralPath $HomeDir).GetSecurityDescriptorSddlForm($sections)
    if ($currentDescriptor -cne $profileDescriptor) { throw 'The skill install changed the existing profile owner or access rules.' }
    return "The packaged CLI installed the first skill and its ownership marker at $skill ($profileCase)."
}

$ErrorActionPreference = 'Stop'
if ($Phase -ne 'Parent') {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = [Security.Principal.WindowsPrincipal]::new($identity)
    if ($identity.User.Value -ne $ExpectedSid -or $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'The CLI must run as the disposable standard user.'
    }
    $homeDir = [Environment]::GetFolderPath('UserProfile')
    $env:USERPROFILE = $homeDir
    $env:HOME = $homeDir
    $env:LOCALAPPDATA = [Environment]::GetFolderPath('LocalApplicationData')
    $env:APPDATA = [Environment]::GetFolderPath('ApplicationData')
    $env:TEMP = Join-Path $env:LOCALAPPDATA 'Temp'
    $env:TMP = $env:TEMP
    if ($Phase -eq 'Skills') {
        Test-FirstUseSkillInstall $Cli $homeDir $ExpectedSid
        return
    }
    [IO.Directory]::CreateDirectory($env:TEMP) | Out-Null
    $profilePath = $PROFILE.CurrentUserAllHosts
    if (!$homeDir -or ![IO.Path]::GetFullPath($profilePath).StartsWith($homeDir+'\', [StringComparison]::OrdinalIgnoreCase)) {
        throw 'The disposable account did not resolve its own PowerShell profile.'
    }
    $original = "# Standard-user completion fixture" + [Environment]::NewLine
    $encoding = [Text.UTF8Encoding]::new($false)
    if ($Phase -eq 'Prepare') {
        if (Test-Path -LiteralPath $profilePath) { throw 'The disposable profile already exists.' }
        [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($profilePath)) | Out-Null
        [IO.File]::WriteAllText($profilePath, $original, $encoding)
        $json = Invoke-NativeSetupCli $Cli 'completion preview' @('completion','install','powershell','--this-computer','--no-startup-file','powershell','--dry-run','--json')
        $changes = ($json | ConvertFrom-Json).data.destinations[0].review.changes
        $paths = @($changes | Where-Object { $_.actionable -and $_.action -eq 'SETUP_ACTION_WRITE_COMPLETION' } | ForEach-Object { $_.paths } | Sort-Object -Unique)
        if (!$paths.Count) { throw 'The package did not identify a new completion script.' }
        foreach ($path in $paths) {
            if (![IO.Path]::GetFullPath($path).StartsWith($homeDir+'\', [StringComparison]::OrdinalIgnoreCase) -or (Test-Path -LiteralPath $path)) {
                throw 'The completion fixture requires a new script under the standard user home.'
            }
            [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($path)) | Out-Null
        }
        [Console]::WriteLine((@{ profile = $profilePath; scripts = $paths } | ConvertTo-Json -Compress))
        return
    }
    if ($Phase -eq 'Uninstall') {
        foreach ($run in 1..2) {
            $null = Invoke-NativeSetupCli $Cli "uninstall $run" @('completion','uninstall','powershell','--this-computer','--yes','--json')
            $contents = [IO.File]::ReadAllBytes($profilePath)
            if ([Convert]::ToBase64String($contents) -ne [Convert]::ToBase64String($encoding.GetBytes($original))) {
                throw "Standard-user uninstall $run changed the original profile contents."
            }
        }
        return
    }
    $json = Invoke-NativeSetupCli $Cli 'completion install' @('completion','install','powershell','--this-computer','--startup-file','powershell','--yes','--json')
    $row = ($json | ConvertFrom-Json).data.destinations[0]
    $items = @($row.receipt.items | Where-Object { $_.paths -contains $profilePath -and $_.action -eq 'SETUP_ACTION_EDIT_PROFILE' })
    if ($items.Count -ne 1 -or $items[0].outcome -ne 'SETUP_OUTCOME_APPLIED') { throw 'Setup did not apply the reviewed profile edit automatically.' }
    $backup = [IO.File]::ReadAllBytes($items[0].backup_path)
    if ([Convert]::ToBase64String($backup) -ne [Convert]::ToBase64String($encoding.GetBytes($original))) { throw 'The standard-user backup differs from the original profile.' }
    if (![IO.File]::ReadAllText($profilePath).Contains('# >>> LeapMux completion >>>')) { throw 'The standard-user profile has no completion loader.' }
    return
}

if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or $env:RUNNER_OS -ne 'Windows') {
    throw 'This fixture requires a disposable GitHub-hosted Windows runner.'
}
$tag = [Guid]::NewGuid().ToString('N')
$userName = 'lmsetup' + $tag.Substring(0, 10)
$secret = [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(36)) + 'aA1!'
$password = ConvertTo-SecureString $secret -AsPlainText -Force
$stage = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) "LeapMux-setup-$tag"
$account = $null
function Invoke-StandardUser([string]$Step) {
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = (Get-Process -Id $PID).Path
    $start.UseShellExecute = $false
    $start.LoadUserProfile = $true
    $start.Domain = $env:COMPUTERNAME
    $start.UserName = $userName
    $start.Password = $password
    $start.WorkingDirectory = $stage
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    foreach ($arg in @('-NoLogo','-NoProfile','-NonInteractive','-File',(Join-Path $stage 'check.ps1'),'-Cli',(Join-Path $stage 'leapmux.exe'),'-Phase',$Step,'-ExpectedSid',$account.SID.Value)) {
        $start.ArgumentList.Add($arg)
    }
    $child = [Diagnostics.Process]::Start($start)
    try {
        $output = $child.StandardOutput.ReadToEndAsync()
        $diagnostic = $child.StandardError.ReadToEndAsync()
        if (!$child.WaitForExit(120000)) { $child.Kill($true); throw "Standard-user $Step timed out." }
        $trace = $output.GetAwaiter().GetResult().Trim()
        if ($child.ExitCode -ne 0) {
            $details = $diagnostic.GetAwaiter().GetResult()
            if ($Step -eq 'Skills' -and $trace) { $details = "$trace$([Environment]::NewLine)$details" }
            throw "Standard-user $Step failed. $details"
        }
        return $trace
    } finally { $child.Dispose() }
}

try {
    $account = New-LocalUser -Name $userName -Password $password -Description 'Temporary LeapMux package acceptance account'
    $users = Get-LocalGroup -SID 'S-1-5-32-545'
    if (!(Get-LocalGroupMember -Group $users | Where-Object SID -eq $account.SID)) {
        Add-LocalGroupMember -Group $users -Member $account
    }
    New-Item -ItemType Directory -Path $stage | Out-Null
    Copy-Item -LiteralPath $Cli -Destination (Join-Path $stage 'leapmux.exe')
    Copy-Item -LiteralPath $PSCommandPath -Destination (Join-Path $stage 'check.ps1')
    # Check first use before creating any profile fixture. Run the profile checks
    # even if this independent first-use installation fails.
    $skillFailure = $null
    try { Write-Output (Invoke-StandardUser 'Skills') }
    catch {
        $skillFailure = $_
        [Console]::Error.WriteLine($_.Exception.Message)
    }
    $prepared = (Invoke-StandardUser 'Prepare') | ConvertFrom-Json
    $profilePath = $prepared.profile
    $profileRecord = Get-CimInstance -ClassName Win32_UserProfile -Filter "SID='$($account.SID.Value)'"
    if (!$profileRecord -or ![IO.Path]::GetFullPath($profilePath).StartsWith($profileRecord.LocalPath+'\', [StringComparison]::OrdinalIgnoreCase)) { throw 'The standard-user profile falls outside its own home.' }
    $acl = Get-Acl -LiteralPath $profilePath -Audit
    $rule = [Security.AccessControl.FileSystemAuditRule]::new($account.SID, [Security.AccessControl.FileSystemRights]::WriteData, [Security.AccessControl.AuditFlags]::Success)
    $acl.AddAuditRule($rule)
    Set-Acl -LiteralPath $profilePath -AclObject $acl
    $before = (Get-Acl -LiteralPath $profilePath -Audit).GetSecurityDescriptorSddlForm([Security.AccessControl.AccessControlSections]::Audit)
    if ([string]::IsNullOrWhiteSpace($before) -or !$before.Contains($account.SID.Value)) { throw 'The fixture did not establish an explicit file audit rule.' }
    $inherit = [Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [Security.AccessControl.InheritanceFlags]::ObjectInherit
    $inheritableRule = [Security.AccessControl.FileSystemAuditRule]::new($account.SID, [Security.AccessControl.FileSystemRights]::WriteData, $inherit, [Security.AccessControl.PropagationFlags]::None, [Security.AccessControl.AuditFlags]::Success)
    foreach ($directory in @($prepared.scripts | ForEach-Object { [IO.Path]::GetDirectoryName($_) } | Sort-Object -Unique)) {
        if (![IO.Path]::GetFullPath($directory).StartsWith($profileRecord.LocalPath+'\', [StringComparison]::OrdinalIgnoreCase)) { throw 'The completion directory falls outside the disposable home.' }
        $parentAcl = Get-Acl -LiteralPath $directory -Audit
        $parentAcl.AddAuditRule($inheritableRule)
        Set-Acl -LiteralPath $directory -AclObject $parentAcl
    }
    Invoke-StandardUser 'Apply' | Out-Null
    foreach ($path in $prepared.scripts) {
        $scriptAcl = Get-Acl -LiteralPath $path -Audit
        $inherited = @($scriptAcl.GetAuditRules($false, $true, [Security.Principal.SecurityIdentifier]) | Where-Object {
            $_.IsInherited -and $_.IdentityReference.Value -eq $account.SID.Value -and
            ($_.FileSystemRights -band [Security.AccessControl.FileSystemRights]::WriteData) -and
            ($_.AuditFlags -band [Security.AccessControl.AuditFlags]::Success)
        })
        if (!$inherited.Count) { throw 'The new completion script did not inherit the destination directory audit rule.' }
    }
    $after = (Get-Acl -LiteralPath $profilePath -Audit).GetSecurityDescriptorSddlForm([Security.AccessControl.AccessControlSections]::Audit)
    if ($before -cne $after) { throw 'Updating a standard-user profile changed its audit rules.' }
    Invoke-StandardUser 'Uninstall' | Out-Null
    $removed = (Get-Acl -LiteralPath $profilePath -Audit).GetSecurityDescriptorSddlForm([Security.AccessControl.AccessControlSections]::Audit)
    if ($removed -cne $before) { throw 'Removing the completion block changed the profile audit rules.' }
    Write-Output 'The packaged CLI updated a standard-user PowerShell profile, removed its managed block twice, and preserved its explicit audit rules and original bytes.'
    if ($skillFailure) { throw $skillFailure }
} finally {
    try {
        if ($account) {
            $profileRecord = Get-CimInstance -ClassName Win32_UserProfile -Filter "SID='$($account.SID.Value)'"
            try { if ($profileRecord) { $profileRecord | Remove-CimInstance } }
            finally { Remove-LocalUser -SID $account.SID }
        }
    } finally {
        if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
        $password.Dispose()
    }
}
