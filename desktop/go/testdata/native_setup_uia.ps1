# Windows PowerShell provides the .NET Framework UI Automation client.
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes

function Get-SetupWindow($App) {
    $App.Refresh()
    if ($App.HasExited) { throw "The launched process $($App.Id) exited with $($App.ExitCode)." }
    $handle = $App.MainWindowHandle
    if ($handle -eq [IntPtr]::Zero) { return }
    $root = [Windows.Automation.AutomationElement]::FromHandle($handle)
    if ($null -eq $root) { return }
    if ($root.Current.ProcessId -ne $App.Id -or $root.Current.NativeWindowHandle -ne $handle.ToInt64()) {
        throw "HWND $handle does not belong to the launched process $($App.Id)."
    }
    if (!$root.Current.IsOffscreen) { return $root }
}

function Find-SetupControl($Root, [string]$Name, [string]$Type, [switch]$Prefix, [switch]$Enabled) {
    $element = [Windows.Automation.AutomationElement]
    $condition = [Windows.Automation.Condition]::TrueCondition
    if ($Type) {
        $condition = [Windows.Automation.PropertyCondition]::new($element::ControlTypeProperty, [Windows.Automation.ControlType]::$Type)
    }
    if (!$Prefix) {
        $named = [Windows.Automation.PropertyCondition]::new($element::NameProperty, $Name)
        $condition = [Windows.Automation.AndCondition]::new($condition, $named)
    }
    $found = $null
    foreach ($item in $Root.FindAll([Windows.Automation.TreeScope]::Descendants, $condition)) {
        $current = $item.Current
        if ($Prefix -and $current.Name -cne $Name -and !([string]$current.Name).StartsWith($Name+' ', [StringComparison]::Ordinal)) { continue }
        if ($Enabled -and !$current.IsEnabled) { continue }
        # Text can also name its containing group. Only actions need a unique control.
        if (!$Type) { return $item }
        if ($null -ne $found) { throw "More than one $Type matches '$Name' in the packaged window." }
        $found = $item
    }
    return $found
}

function Wait-SetupUI($App, [string]$Description, [scriptblock]$Read, [int]$Seconds = 30) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $root = $null
    do {
        try {
            $root = Get-SetupWindow $App
            if ($null -ne $root) {
                $value = & $Read $root
                if ($null -ne $value) { return $value }
            }
        }
        catch {
            # A navigation or re-render can retire the element between discovery and reading its state.
            $cause = $_.Exception.GetBaseException()
            if ($cause -isnot [Windows.Automation.ElementNotAvailableException]) {
                throw "Cannot inspect $Description (PID $($App.Id), HWND $($App.MainWindowHandle), session $($App.SessionId)): $($cause.Message)"
            }
        }
        Start-Sleep -Milliseconds 100
    } while ($clock.Elapsed.TotalSeconds -lt $Seconds)
    $summary = @()
    if ($null -ne $root) {
        try {
            foreach ($item in $root.FindAll([Windows.Automation.TreeScope]::Descendants, [Windows.Automation.Condition]::TrueCondition)) {
                $current = $item.Current
                $type = $current.ControlType.ProgrammaticName
                if ($current.Name -and $type -match '\.(Button|MenuItem|CheckBox|Document|Text)$') {
                    $name = ($current.Name -replace '\s+', ' ').Trim()
                    $summary += "$type '$($name.Substring(0, [Math]::Min(100, $name.Length)))' enabled=$($current.IsEnabled)"
                    if ($summary.Count -eq 24) { break }
                }
            }
        } catch { $summary += 'The accessible tree changed during diagnostics.' }
    }
    throw "Timed out waiting for $Description (PID $($App.Id), HWND $($App.MainWindowHandle), session $($App.SessionId)). Controls: $($summary -join ', ')"
}

function Show-SetupControl($Item) {
    if (!$Item.Current.IsOffscreen) { return $true }
    $scroll = $null
    if ($Item.TryGetCurrentPattern([Windows.Automation.ScrollItemPattern]::Pattern, [ref]$scroll)) { $scroll.ScrollIntoView() }
    else { $Item.SetFocus() }
    return !$Item.Current.IsOffscreen
}

function Invoke-SetupControl($App, [string]$Name, [string]$Type = 'Button', [switch]$Expand) {
    $item = Wait-SetupUI $App "$Type '$Name'" {
        param($root)
        $current = Find-SetupControl $root $Name $Type -Enabled
        if ($null -ne $current -and (Show-SetupControl $current)) { return $current }
    }
    $pattern = $null
    try {
        if ($item.TryGetCurrentPattern([Windows.Automation.InvokePattern]::Pattern, [ref]$pattern)) { $pattern.Invoke() }
        elseif ($Expand -and $item.TryGetCurrentPattern([Windows.Automation.ExpandCollapsePattern]::Pattern, [ref]$pattern)) { $pattern.Expand() }
        else { throw 'No supported activation action.' }
    } catch {
        throw "Cannot activate $Type '$Name' in PID $($App.Id), HWND $($App.MainWindowHandle): $($_.Exception.GetBaseException().Message)"
    }
}

function Set-SetupChoice($App, [string]$Label, [bool]$Selected) {
    $want = if ($Selected) { 'On' } else { 'Off' }
    $readChoice = {
        param($root)
        $item = Find-SetupControl $root $Label 'CheckBox' -Prefix
        if ($null -eq $item) { return }
        $pattern = $item.GetCurrentPattern([Windows.Automation.TogglePattern]::Pattern)
        $state = $pattern.Current.ToggleState.ToString()
        if ($state -ne $want -and $item.Current.IsEnabled -and !(Show-SetupControl $item)) { return }
        return @{ State = $state; Enabled = $item.Current.IsEnabled; Toggle = $pattern }
    }
    $choice = Wait-SetupUI $App "CheckBox '$Label'" $readChoice
    for ($attempt = 0; $choice.State -ne $want -and $attempt -lt 2; $attempt++) {
        if (!$choice.Enabled) {
            $choice = Wait-SetupUI $App "$Label to enable or report $want" {
                param($root)
                $current = & $readChoice $root
                if ($current.Enabled -or $current.State -eq $want) { return $current }
            }
            if ($choice.State -eq $want) { break }
        }
        $previous = $choice.State
        try { $choice.Toggle.Toggle() }
        catch { throw "Cannot toggle CheckBox '$Label' in PID $($App.Id), HWND $($App.MainWindowHandle): $($_.Exception.GetBaseException().Message)" }
        $choice = Wait-SetupUI $App "$Label to change from $previous" {
            param($root)
            $current = & $readChoice $root
            if ($null -ne $current -and $current.State -ne $previous) { return $current }
        }
    }
    if ($choice.State -ne $want) { throw "The '$Label' checkbox reports $($choice.State), expected $want." }
}

function Find-AppliedSkill($Root, [string]$SkillPath) {
    $node = Find-SetupControl $Root $SkillPath
    $walker = [Windows.Automation.TreeWalker]::ControlViewWalker
    while ($null -ne $node -and !$Root.Equals($node)) {
        $kind = $node.Current.ControlType
        if ($kind -eq [Windows.Automation.ControlType]::Document -or $kind -eq [Windows.Automation.ControlType]::Window) { break }
        if ($node.Current.LocalizedControlType -ceq 'article') {
            return Find-SetupControl $node 'applied'
        }
        # In a result item the outcome precedes its paths. Check the sibling
        # or its single text child when the provider exposes a layout group.
        $previous = $walker.GetPreviousSibling($node)
        if ($null -ne $previous) {
            if ($previous.Current.Name -ceq 'applied') { return $node }
            $text = $walker.GetFirstChild($previous)
            if ($null -ne $text -and $text.Current.Name -ceq 'applied' -and $null -eq $walker.GetNextSibling($text)) { return $node }
        }
        $node = $walker.GetParent($node)
    }
}

function Invoke-PackagedSkillSetup($App, [string]$SkillPath, $Choices) {
    $entry = Wait-SetupUI $App 'the launcher or authenticated workspace' {
        param($root)
        if (Find-SetupControl $root 'Toggle left sidebar' 'Button' -Prefix) { return 'workspace' }
        if (Find-SetupControl $root 'Connect' 'Button' -Enabled) { return 'launcher' }
    } 60
    if ($entry -eq 'launcher') {
        Invoke-SetupControl $App 'Connect'
        $null = Wait-SetupUI $App 'the authenticated workspace' {
            param($root) Find-SetupControl $root 'Toggle left sidebar' 'Button' -Prefix
        } 60
    }
    Invoke-SetupControl $App 'Menu' -Expand
    Invoke-SetupControl $App 'Developer tools...' 'MenuItem'
    Invoke-SetupControl $App 'Review setup'
    foreach ($choice in $Choices) { Set-SetupChoice $App $choice.label $choice.selected }
    Invoke-SetupControl $App 'Review changes'
    $null = Wait-SetupUI $App "the reviewed path $SkillPath" { param($root) Find-SetupControl $root $SkillPath }
    if (Test-Path -LiteralPath $SkillPath) { throw "Preview already created $SkillPath." }
    Invoke-SetupControl $App 'Apply selected'
    $null = Wait-SetupUI $App 'Results by destination' { param($root) Find-SetupControl $root 'Results by destination' }
    $null = Wait-SetupUI $App "the applied outcome for $SkillPath" { param($root) Find-AppliedSkill $root $SkillPath }
    if (!(Test-Path -LiteralPath $SkillPath -PathType Leaf) -or
        (Get-Content -LiteralPath $SkillPath -Raw -Encoding UTF8) -notmatch '(?m)^name:\s*leapmux-review\s*$') {
        throw "The installed file at $SkillPath does not identify leapmux-review."
    }
}
