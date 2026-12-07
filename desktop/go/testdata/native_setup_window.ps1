param(
    [Parameter(Mandatory)][string]$Executable,
    [Parameter(Mandatory)][string]$SkillPath
)
$ErrorActionPreference = 'Stop'
$session = (Get-Process -Id $PID).SessionId
if ($session -eq 0 -or -not [Environment]::UserInteractive) {
    Write-Output "PACKAGED_GUI_UNEXECUTED Windows session $session has no interactive desktop."
    exit 0
}

. (Join-Path $PSScriptRoot 'native_setup_uia.ps1')
$path = (Get-Item -LiteralPath $Executable).FullName
$app = Start-Process -FilePath $path -PassThru
try {
    # Keep the process handle for the whole drive, including cleanup.
    $null = $app.Handle
    if ($app.SessionId -ne $session -or $app.MainModule.FileName -ne $path) {
        throw "The launched process does not match the packaged executable and session: $path, $session."
    }
    Invoke-PackagedSkillSetup $app $SkillPath
    Write-Output "PACKAGED_GUI_APPLIED: PID $($app.Id), HWND $($app.MainWindowHandle), session $session installed the bundled skills."
    $null = $app.CloseMainWindow()
    $null = $app.WaitForExit(10000)
}
finally {
    if (!$app.HasExited) {
        # The Go fixture owns this process tree through its Windows job.
        $app.Kill()
        if (!$app.WaitForExit(10000)) { throw 'The packaged window process did not exit.' }
    }
    $app.Dispose()
}
