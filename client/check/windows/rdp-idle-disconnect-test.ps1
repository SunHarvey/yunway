# Windows PowerShell 5.1, STA. Supply three distinct authorized test machines.
# Opens the normal login dialog. Select the third desktop for the input check.
param(
    [Parameter(Mandatory=$true)][string]$Exe,
    [Parameter(Mandatory=$true)][ValidateCount(3,3)][string[]]$ServerNames
)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
$assembly = [Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
$private = [Reflection.BindingFlags]'Instance,NonPublic'
function Wait-UI($description, [scriptblock]$ready, [int]$seconds=60) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        [Windows.Forms.Application]::DoEvents()
        if (& $ready) { return }
        Start-Sleep -Milliseconds 20
    } while ($clock.Elapsed.TotalSeconds -lt $seconds)
    throw "Timeout: $description"
}
if (@($ServerNames | Select-Object -Unique).Count -ne 3) { throw 'Choose three different test servers' }
$settings = [Yunway.Client.Services.AppSettings]::Load()
$login = [Yunway.Client.Forms.LoginForm]::new($settings, [Yunway.Client.Forms.LoginMode]::Login, $null)
try {
    if ($login.ShowDialog() -ne 'OK') { throw 'Login cancelled' }
    $api = $login.Api
} finally { $login.Dispose() }

$form = [Yunway.Client.Forms.MainForm]::new($api, $settings)
$type = $form.GetType()
$tabs = $type.GetField('_tabs',$private).GetValue($form)
$open = $type.GetMethod('OpenServerAsync',$private)
$idle = $type.GetMethod('OnIdleTick',$private)
$opened = @()
try {
    $form.Show()
    $list = $api.GetServersAsync()
    Wait-UI 'authorized servers' { $list.IsCompleted }
    $available = $list.GetAwaiter().GetResult().Servers
    foreach ($name in $ServerNames) {
        $matchesByName = @($available | Where-Object { $_.Name -eq $name -and $_.HasCredential })
        if ($matchesByName.Count -ne 1) { throw "Expected one authorized server with credentials: $name" }
        if ($matchesByName[0].OtherConnectedUsers) { throw "Test server in use by another user: $name" }
        $connect = $open.Invoke($form, @($matchesByName[0].PSObject.BaseObject))
        $tab = $tabs.SelectedTab.Tag
        $opened += $tab
        Wait-UI "connection request to $name" { $connect.IsCompleted }
        $connect.GetAwaiter().GetResult()
        Wait-UI "login to $name" { $tab.State -eq 'Connected' -or $tab.State -eq 'Error' }
        if ($tab.State -ne 'Connected') { throw "$name : $($tab.StatusText)" }
    }
    $front = $opened[2]
    $rdpType = $front.GetType()
    $control = $rdpType.GetField('_rdp',$private)
    $release = $rdpType.GetField('_release',$private)
    $transport = $rdpType.GetField('_forwarder',$private)
    $original = $control.GetValue($front)
    $background = $opened[0..1]
    $oldControls = @($background | ForEach-Object { $control.GetValue($_) })
    $now = [DateTime]::Now
    foreach ($tab in $background) { $tab.LastActive = $now.AddHours(-24) }
    $pulse = [Diagnostics.Stopwatch]::StartNew()
    $lastPulse = 0L; $maxGap = 0L
    $savedIdle = $settings.BackgroundDisconnectMinutes
    try {
        $settings.BackgroundDisconnectMinutes = 1
        $idle.Invoke($form, @($null,[EventArgs]::Empty))
    } finally { $settings.BackgroundDisconnectMinutes = $savedIdle }
    foreach ($tab in $background) {
        if (!$tab.IdleDisconnected -or $tab.State -ne 'Disconnected') { throw 'Both background tabs must disconnect in one tick' }
    }
    do {
        [Windows.Forms.Application]::DoEvents()
        $nowMs = $pulse.ElapsedMilliseconds
        $maxGap = [Math]::Max([long]$maxGap, [long]($nowMs - $lastPulse)); $lastPulse = $nowMs
        if ($tabs.SelectedTab.Tag -ne $front -or $control.GetValue($front) -ne $original -or
            $front.State -ne 'Connected' -or $original.Connected -ne 1) { throw 'Foreground RDP session changed during cleanup' }
        Start-Sleep -Milliseconds 20
        if ($nowMs -gt 20000) { throw 'Background controls did not finish disconnecting' }
    } until ($release.GetValue($background[0]).IsCompleted -and $release.GetValue($background[1]).IsCompleted)
    for ($i=0; $i -lt 2; $i++) {
        $release.GetValue($background[$i]).GetAwaiter().GetResult()
        if ($oldControls[$i].IsDisposed -or $oldControls[$i].Connected -ne 0 -or $null -ne $transport.GetValue($background[$i])) {
            throw 'Idle disconnect must stop the transport and keep the disconnected control'
        }
    }
    if ($maxGap -gt 2000) { throw "UI message pump stalled for ${maxGap}ms" }
    Write-Host "PASS two idle disconnects; original foreground RDP connected; longest sampled UI gap ${maxGap}ms"
    for ($i=0; $i -lt 2; $i++) {
        $tabs.SelectedTab = $tabs.PageAt($i+1)
        Wait-UI 'idle tab reconnect' { $background[$i].State -eq 'Connected' }
        if ($control.GetValue($background[$i]) -ne $oldControls[$i]) { throw 'Reconnect replaced the control' }
    }
    $tabs.SelectedTab = $tabs.PageAt(3)
    $disconnect = $type.GetMethod('DisconnectServer',$private)
    foreach ($tab in $background) { $disconnect.Invoke($form,@($tab.Server.Id)) }
    Wait-UI 'both manual disconnects' {
        $release.GetValue($background[0]).IsCompleted -and $release.GetValue($background[1]).IsCompleted
    } 20
    for ($i=0; $i -lt 2; $i++) {
        $tab = $background[$i]
        $release.GetValue($tab).GetAwaiter().GetResult()
        if ($oldControls[$i].IsDisposed -or $oldControls[$i].Connected -ne 0 -or $null -ne $transport.GetValue($tab)) {
            throw 'Manual disconnect must stop the transport and keep the disconnected control'
        }
        $tabs.SelectedTab = $tabs.PageAt($i+1)
        if ($tab.IdleDisconnected -or $tab.State -ne 'Disconnected') { throw 'Manual disconnect reconnected on selection' }
    }
    $tabs.SelectedTab = $tabs.PageAt(3)
    if ($front.State -ne 'Connected' -or $control.GetValue($front) -ne $original -or $original.Connected -ne 1) {
        throw 'Foreground session was replaced or disconnected'
    }
    Write-Host 'PASS two manual disconnects and control reuse; verify remote keyboard/mouse in the third desktop, then close this test form.'
    Wait-UI 'operator to close the test window' { $form.IsDisposed } 600
} finally {
    foreach ($tab in $opened) { if (!$tab.IsDisposed) { $tab.Disconnect($false) } }
    if (!$form.IsDisposed) { $form.Close() }
    $api.Dispose()
}
