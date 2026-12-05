# A real native control with no WebView or debugging endpoint.
param([Parameter(Mandatory)][string]$Directory, [switch]$ShowForm)
$ErrorActionPreference = 'Stop'
$report = Join-Path $Directory 'selection.txt'
if ($ShowForm) {
    Add-Type -AssemblyName PresentationFramework
    $window = [Windows.Window]::new()
    $window.Title = 'LeapMux UI Automation fixture'
    $window.SizeToContent = 'WidthAndHeight'
    $panel = [Windows.Controls.StackPanel]::new()
    $window.Content = $panel
    $box = [Windows.Controls.CheckBox]::new()
    $box.Content = 'leapmux 1 of 1 machines'
    $other = [Windows.Controls.CheckBox]::new()
    $other.Content = 'leapmux-review 1 of 1 machines'
    $other.IsChecked = $true
    $save = [Windows.Controls.Button]::new()
    $save.Content = 'Save selection'
    $save.Add_Click({
        [IO.File]::WriteAllText($report, "$($box.IsChecked),$($other.IsChecked)")
    })
    $null = $panel.Children.Add($box)
    $null = $panel.Children.Add($other)
    $null = $panel.Children.Add($save)
    $null = $window.ShowDialog()
    return
}
if ((Get-Process -Id $PID).SessionId -eq 0 -or ![Environment]::UserInteractive) {
    Write-Output 'PACKAGED_GUI_UNEXECUTED The control fixture requires an interactive desktop.'
    return
}
. (Join-Path $PSScriptRoot 'native_setup_uia.ps1')
$exe = (Get-Process -Id $PID).MainModule.FileName
$argsForForm = @('-NoLogo','-NoProfile','-STA','-File',('"{0}"' -f $PSCommandPath),('"{0}"' -f $Directory),'-ShowForm')
$app = Start-Process -FilePath $exe -ArgumentList $argsForForm -WindowStyle Hidden -PassThru
try {
    $null = $app.Handle
    Set-SetupChoice $app 'leapmux' $true
    # Reusing its HWND with another PID must fail before any control is used.
    $other = [pscustomobject]@{ HasExited = $false; Id = $PID; MainWindowHandle = $app.MainWindowHandle }
    $other | Add-Member -MemberType ScriptMethod -Name Refresh -Value {}
    $refusal = $null
    try { $null = Get-SetupWindow $other }
    catch { $refusal = $_.Exception.Message }
    if ($refusal -notlike '*does not belong to the launched process*') { throw 'Window ownership was not verified.' }
    Set-SetupChoice $app 'leapmux-review' $false
    Invoke-SetupControl $app 'Save selection'
    $null = Wait-SetupUI $app 'written checkbox values' {
        if ((Test-Path -LiteralPath $report) -and [IO.File]::ReadAllText($report) -ceq 'True,False') { return $true }
    }
    Write-Output 'CONTROL_WINDOW_APPLIED The owned native window wrote the two reviewed checkbox values.'
}
finally {
    if (!$app.HasExited) {
        $null = $app.CloseMainWindow()
        if (!$app.WaitForExit(5000)) { $app.Kill(); $app.WaitForExit() }
    }
    $app.Dispose()
}
