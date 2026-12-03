param([Parameter(Mandatory)][string]$Executable)
$ErrorActionPreference = 'Stop'
$session = (Get-Process -Id $PID).SessionId
if ($session -eq 0 -or -not [Environment]::UserInteractive) {
    Write-Output "Windows session $session has no interactive desktop. The packaged sidecar runs over stdio."
    exit 0
}

$app = Start-Process -FilePath $Executable -PassThru
try {
    $deadline = [DateTime]::UtcNow.AddSeconds(60)
    while (-not $app.HasExited -and [DateTime]::UtcNow -lt $deadline) {
        $app.Refresh()
        if ($app.MainWindowHandle -ne [IntPtr]::Zero) {
            Write-Output "Windows session $session displayed the packaged Desktop window for PID $($app.Id), handle $($app.MainWindowHandle)."
            $null = $app.CloseMainWindow()
            $null = $app.WaitForExit(10000)
            return
        }
        Start-Sleep -Milliseconds 100
    }
    throw "LeapMux Desktop did not open a window in interactive session $session"
}
finally {
    if (-not $app.HasExited) {
        $app.Kill($true)
        if (-not $app.WaitForExit(10000)) { throw "The packaged Desktop process did not exit after the window check" }
    }
    $app.Dispose()
}
