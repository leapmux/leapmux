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
    $json = Invoke-NativeSetupCli $Program 'first-use skill inspection' @('setup','status','--json')
    $destinations = @(($json | ConvertFrom-Json).data.destinations)
    if ($destinations.Count -ne 1 -or $destinations[0].status.status.home -ne $HomeDir) {
        throw 'Setup did not inspect the disposable account home.'
    }
    $targets = @($destinations[0].status.status.agents.skill_targets)
    if ($targets -notcontains $root) {
        throw "Setup did not report the default agents target at $root."
    }
    if (Test-Path -LiteralPath $agents) { throw "Inspection created a parent of the skill directory at $root." }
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
    $preview = Invoke-NativeSetupCli $Program 'first-use skill preview' @('setup','agents','--dry-run','--json')
    $changes = @(($preview | ConvertFrom-Json).data.destinations[0].result.changes)
    if (!$changes.Count) {
        throw 'The first-use preview did not include a skill install.'
    }
    if (Test-Path -LiteralPath $agents) { throw "The skill preview created a parent of $root." }
    $applied = Invoke-NativeSetupCli $Program 'first-use skill install' @('setup','agents','--yes','--json')
    $status = ($applied | ConvertFrom-Json).data.destinations[0].result.status
    $skill = Join-Path $root 'leapmux'
    $payload = Join-Path $skill 'SKILL.md'
    $marker = Join-Path $skill '.leapmux-skill.json'
    if ($status.agents.state -ne 'SETUP_CAPABILITY_STATE_ON' -or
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
        $json = Invoke-NativeSetupCli $Cli 'terminal setup preview' @('setup','terminal','--dry-run','--json')
        $changes = @(($json | ConvertFrom-Json).data.destinations[0].result.changes)
        $paths = @($changes | ForEach-Object { $_.paths } | Where-Object { $_ -and $_ -like '*init.ps1' } | Sort-Object -Unique)
        if (!$paths.Count) { throw 'The package did not identify a managed PowerShell init script.' }
        foreach ($path in $paths) {
            if (![IO.Path]::GetFullPath($path).StartsWith($homeDir+'\', [StringComparison]::OrdinalIgnoreCase) -or (Test-Path -LiteralPath $path)) {
                throw 'The terminal fixture requires a new script under the standard user home.'
            }
            [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($path)) | Out-Null
        }
        [Console]::WriteLine((@{ profile = $profilePath; scripts = $paths } | ConvertTo-Json -Compress))
        return
    }
    if ($Phase -eq 'Uninstall') {
        foreach ($run in 1..2) {
            $null = Invoke-NativeSetupCli $Cli "uninstall $run" @('setup','terminal','--off','--yes','--json')
            $contents = [IO.File]::ReadAllBytes($profilePath)
            if ([Convert]::ToBase64String($contents) -ne [Convert]::ToBase64String($encoding.GetBytes($original))) {
                throw "Standard-user uninstall $run changed the original profile contents."
            }
        }
        return
    }
    $json = Invoke-NativeSetupCli $Cli 'terminal setup apply' @('setup','terminal','--yes','--json')
    $row = ($json | ConvertFrom-Json).data.destinations[0]
    if ($row.result.status.terminal.state -ne 'SETUP_CAPABILITY_STATE_ON') { throw 'Setup did not turn Terminal on.' }
    $profileChanges = @($row.result.changes | Where-Object { $_.paths -contains $profilePath -and $_.backup_path })
    if ($profileChanges.Count -lt 1) {
        throw "The standard-user apply did not report a backup for $profilePath."
    }
    $backup = [IO.File]::ReadAllBytes($profileChanges[0].backup_path)
    if ([Convert]::ToBase64String($backup) -ne [Convert]::ToBase64String($encoding.GetBytes($original))) { throw 'The standard-user backup differs from the original profile.' }
    if (![IO.File]::ReadAllText($profilePath).Contains('init.ps1')) { throw 'The standard-user profile has no managed LeapMux init include.' }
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

# The engine creates the LeapMux data directory for the standard account alone,
# so Windows refuses to open it for this administrator, even for its audit list
# alone. An open with backup semantics under SeBackupPrivilege is admitted, and
# SeSecurityPrivilege then grants the audit list. Get-Acl and the .NET access
# control methods use neither, so the helper reads and writes the audit list
# through such a handle.
function Enable-AuditListAccess {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class LeapMuxAuditList
{
    const uint TokenAdjustPrivileges = 0x20, TokenQuery = 0x8, PrivilegeEnabled = 0x2;
    const uint ReadControl = 0x20000, AccessSystemSecurity = 0x01000000, ListDirectory = 0x1, Traverse = 0x20;
    const uint ShareAll = 0x7, OpenExisting = 3, BackupSemantics = 0x02000000;
    const uint FileObject = 1, SaclSecurityInformation = 0x8, ProtectedSaclSecurityInformation = 0x40000000;
    const int NotAllAssigned = 1300, InsufficientBuffer = 122;

    [StructLayout(LayoutKind.Sequential, Pack = 4)]
    struct TokenPrivilege { public uint Count; public long Luid; public uint Attributes; }

    [DllImport("kernel32.dll")]
    static extern IntPtr GetCurrentProcess();
    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool CloseHandle(IntPtr handle);
    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
    [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool LookupPrivilegeValue(string system, string name, out long luid);
    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool AdjustTokenPrivileges(IntPtr token, bool disableAll, ref TokenPrivilege state, uint length, IntPtr previous, IntPtr returned);
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern IntPtr CreateFile(string path, uint access, uint share, IntPtr security, uint disposition, uint flags, IntPtr template);
    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool GetKernelObjectSecurity(IntPtr handle, uint information, byte[] descriptor, uint length, out uint needed);
    [DllImport("advapi32.dll")]
    static extern uint SetSecurityInfo(IntPtr handle, uint objectType, uint information, IntPtr owner, IntPtr group, IntPtr dacl, byte[] sacl);

    static Exception Failure(string operation)
    {
        return new InvalidOperationException(operation + " failed with Windows error " + Marshal.GetLastWin32Error() + ".");
    }

    public static void EnablePrivilege(string name)
    {
        IntPtr token;
        if (!OpenProcessToken(GetCurrentProcess(), TokenAdjustPrivileges | TokenQuery, out token)) throw Failure("OpenProcessToken");
        try
        {
            var state = new TokenPrivilege { Count = 1, Attributes = PrivilegeEnabled };
            if (!LookupPrivilegeValue(null, name, out state.Luid)) throw Failure("LookupPrivilegeValue " + name);
            if (!AdjustTokenPrivileges(token, false, ref state, 0, IntPtr.Zero, IntPtr.Zero)) throw Failure("AdjustTokenPrivileges " + name);
            // AdjustTokenPrivileges succeeds without a privilege that the token lacks.
            if (Marshal.GetLastWin32Error() == NotAllAssigned) throw new InvalidOperationException("The administrator token does not hold " + name + ".");
        }
        finally { CloseHandle(token); }
    }

    static IntPtr Open(string path, uint access)
    {
        IntPtr handle = CreateFile(path, access, ShareAll, IntPtr.Zero, OpenExisting, BackupSemantics, IntPtr.Zero);
        if (handle == new IntPtr(-1)) throw Failure("CreateFile " + path);
        return handle;
    }

    // ReadAudit returns a self-relative security descriptor that holds the audit list of path alone.
    public static byte[] ReadAudit(string path)
    {
        IntPtr handle = Open(path, AccessSystemSecurity);
        try
        {
            uint needed;
            if (GetKernelObjectSecurity(handle, SaclSecurityInformation, null, 0, out needed) || Marshal.GetLastWin32Error() != InsufficientBuffer)
                throw Failure("GetKernelObjectSecurity size " + path);
            var descriptor = new byte[needed];
            if (!GetKernelObjectSecurity(handle, SaclSecurityInformation, descriptor, needed, out needed)) throw Failure("GetKernelObjectSecurity " + path);
            return descriptor;
        }
        finally { CloseHandle(handle); }
    }

    // WriteProtectedAudit replaces the audit list of the directory at path with
    // acl, and protects the list from the parent directory. SetSecurityInfo
    // marks the list as auto-inherited, as Set-Acl and Explorer do, and a new
    // file marks the entries that it inherits from such a list as inherited.
    // SetKernelObjectSecurity stores the list without that mark. A protected
    // list takes no entry from the parent, which this administrator cannot
    // open. SetSecurityInfo propagates the list to existing children, so the
    // handle also asks for the right to list the directory.
    public static void WriteProtectedAudit(string path, byte[] acl)
    {
        IntPtr handle = Open(path, ReadControl | AccessSystemSecurity | ListDirectory | Traverse);
        try
        {
            uint error = SetSecurityInfo(handle, FileObject, SaclSecurityInformation | ProtectedSaclSecurityInformation, IntPtr.Zero, IntPtr.Zero, IntPtr.Zero, acl);
            if (error != 0) throw new InvalidOperationException("SetSecurityInfo " + path + " failed with Windows error " + error + ".");
        }
        finally { CloseHandle(handle); }
    }
}
'@
    foreach ($name in @('SeBackupPrivilege', 'SeRestorePrivilege', 'SeSecurityPrivilege')) {
        [LeapMuxAuditList]::EnablePrivilege($name)
    }
}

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
    $inherit = [Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [Security.AccessControl.InheritanceFlags]::ObjectInherit
    $inheritableRule = [Security.AccessControl.FileSystemAuditRule]::new($account.SID, [Security.AccessControl.FileSystemRights]::WriteData, $inherit, [Security.AccessControl.PropagationFlags]::None, [Security.AccessControl.AuditFlags]::Success)
    # See Enable-AuditListAccess for why the audit lists are not read with Get-Acl.
    Enable-AuditListAccess
    $auditSection = [Security.AccessControl.AccessControlSections]::Audit
    $autoInherited = [Security.AccessControl.ControlFlags]::SystemAclAutoInherited
    foreach ($directory in @($prepared.scripts | ForEach-Object { [IO.Path]::GetDirectoryName($_) } | Sort-Object -Unique)) {
        if (![IO.Path]::GetFullPath($directory).StartsWith($profileRecord.LocalPath+'\', [StringComparison]::OrdinalIgnoreCase)) { throw 'The completion directory falls outside the disposable home.' }
        $parentAcl = [Security.AccessControl.DirectorySecurity]::new()
        $parentAcl.SetSecurityDescriptorBinaryForm([LeapMuxAuditList]::ReadAudit($directory), $auditSection)
        $parentAcl.AddAuditRule($inheritableRule)
        $auditList = [Security.AccessControl.RawSecurityDescriptor]::new($parentAcl.GetSecurityDescriptorBinaryForm(), 0).SystemAcl
        $binary = [byte[]]::new($auditList.BinaryLength)
        $auditList.GetBinaryForm($binary, 0)
        [LeapMuxAuditList]::WriteProtectedAudit($directory, $binary)
        $written = [Security.AccessControl.RawSecurityDescriptor]::new([LeapMuxAuditList]::ReadAudit($directory), 0)
        if (!($written.ControlFlags -band $autoInherited) -or !$written.GetSddlForm($auditSection).Contains($account.SID.Value)) {
            throw "The fixture did not establish an auto-inherited audit rule on $directory. Its audit list is $($written.GetSddlForm($auditSection))."
        }
    }
    Invoke-StandardUser 'Apply' | Out-Null
    foreach ($path in $prepared.scripts) {
        $binary = [LeapMuxAuditList]::ReadAudit($path)
        $scriptAcl = [Security.AccessControl.FileSecurity]::new()
        $scriptAcl.SetSecurityDescriptorBinaryForm($binary, $auditSection)
        $inherited = @($scriptAcl.GetAuditRules($false, $true, [Security.Principal.SecurityIdentifier]) | Where-Object {
            $_.IsInherited -and $_.IdentityReference.Value -eq $account.SID.Value -and
            ($_.FileSystemRights -band [Security.AccessControl.FileSystemRights]::WriteData) -and
            ($_.AuditFlags -band [Security.AccessControl.AuditFlags]::Success)
        })
        if (!$inherited.Count) {
            $directoryAudit = [Security.AccessControl.RawSecurityDescriptor]::new([LeapMuxAuditList]::ReadAudit([IO.Path]::GetDirectoryName($path)), 0).GetSddlForm($auditSection)
            $scriptAudit = [Security.AccessControl.RawSecurityDescriptor]::new($binary, 0).GetSddlForm($auditSection)
            throw "The new completion script did not inherit the destination directory audit rule. The directory audit list is $directoryAudit, and the script audit list is $scriptAudit."
        }
    }
    Invoke-StandardUser 'Uninstall' | Out-Null
    Write-Output 'The packaged CLI updated a standard-user PowerShell profile, inherited directory audit rules on managed scripts, and restored original bytes on uninstall twice.'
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
