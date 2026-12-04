param(
    [Parameter(Mandatory)][string]$Executable,
    [Parameter(Mandatory)][string]$Checkout,
    [Parameter(Mandatory)][string]$SkillPath,
    [Parameter(Mandatory)][string]$ChoicesPath
)
$ErrorActionPreference = 'Stop'
$session = (Get-Process -Id $PID).SessionId
if ($session -eq 0 -or -not [Environment]::UserInteractive) {
    Write-Output "PACKAGED_GUI_UNEXECUTED Windows session $session has no interactive desktop."
    exit 0
}

$listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$listener.Start()
$port = $listener.LocalEndpoint.Port
$listener.Stop()
$previousArguments = $env:WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS
try {
    $env:WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS = "--remote-debugging-address=127.0.0.1 --remote-debugging-port=$port"
    $app = Start-Process -FilePath $Executable -PassThru
}
finally {
    $env:WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS = $previousArguments
}
try {
    $deadline = [DateTime]::UtcNow.AddSeconds(60)
    while (-not $app.HasExited -and [DateTime]::UtcNow -lt $deadline) {
        $app.Refresh()
        if ($app.MainWindowHandle -ne [IntPtr]::Zero) {
            Write-Output "Windows session $session displayed the packaged Desktop window for PID $($app.Id), handle $($app.MainWindowHandle)."
            & node (Join-Path $PSScriptRoot 'native_setup_webview.mjs') $Checkout $port $SkillPath $ChoicesPath
            if ($LASTEXITCODE -ne 0) { throw "Packaged WebView setup did not complete." }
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
