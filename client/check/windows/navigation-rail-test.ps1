param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class RailUiTest {
    [DllImport("user32.dll")]
    public static extern IntPtr SendMessage(IntPtr window, int message, IntPtr wParam, IntPtr lParam);
}
'@
$a = [Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
function Assert($test, $why) { if (!$test) { throw $why } }
function Find-Control($parent, [string]$name) {
    foreach ($control in $parent.Controls) {
        if ($control.AccessibleName -eq $name) { return $control }
        $child = Find-Control $control $name
        if ($null -ne $child) { return $child }
    }
}

$railType = $a.GetType('Yunway.Client.Forms.NavigationRail')
Assert ($null -ne $railType.GetProperty('IsCollapsed') -and $null -ne $railType.GetEvent('CollapseChanged')) 'Missing rail collapse contract'
$destination = $a.GetType('Yunway.Client.Forms.Destination')
$rail = [Activator]::CreateInstance($railType, @([Enum]::Parse($destination, 'Home'), 'Test user', $true))
$hostForm = New-Object Windows.Forms.Form
$changes = New-Object 'Collections.Generic.List[bool]'
$rail.add_CollapseChanged([Action[bool]] { param($collapsed) $changes.Add($collapsed) })
try {
    $workspaceInput = New-Object Windows.Forms.TextBox
    $workspaceInput.Dock = 'Fill'
    $hostForm.Controls.Add($workspaceInput)
    $hostForm.Controls.Add($rail)
    $hostForm.Show()
    $width = $rail.Width
    $toggle = Find-Control $rail '收起侧栏'
    $homeEntry = Find-Control $rail '我的服务器'
    Assert ($null -eq (Find-Control $rail '连接服务器…')) 'Sidebar still exposes standalone picker'
    Assert (!$rail.IsCollapsed -and $rail.Groups.Visible) 'Rail must start expanded'
    Assert ($null -ne $toggle -and $null -ne $homeEntry) 'Missing toggle or home action'
    Assert ($toggle.Visible -and $toggle.TabStop -and $toggle.Text -eq '收起侧栏') 'Expanded rail needs a visible, keyboard-accessible collapse button'
    $toggle.Focus() | Out-Null
    $toggle.PerformClick()
    Assert ($rail.IsCollapsed -and $rail.Width -lt $width -and !$rail.Groups.Visible) 'Collapse did not hide the groups'
    Assert ($toggle.Focused -and $toggle.AccessibleName -eq '展开侧栏') 'Keyboard toggle lost focus or its accessible action'
    Assert ($toggle.Visible -and $toggle.Text -eq '展开' -and $toggle.Parent.ClientRectangle.Contains($toggle.Bounds)) 'Expand action must remain visible inside the compact rail'
    Assert ([Object]::ReferenceEquals($homeEntry, (Find-Control $rail '我的服务器'))) 'Collapse recreated the navigation button'
    $rail.IsCollapsed = $true
    $toggle.PerformClick()
    Assert ($toggle.Text -eq '收起侧栏') 'Restored rail must show the collapse action again'
    Assert ($rail.Groups.Visible -and $rail.Width -eq $width) 'Expansion did not restore the groups and width'
    Assert ($changes.Count -eq 2 -and $changes[0] -and !$changes[1]) 'CollapseChanged must fire only for actual changes'
    $rail.Groups.Visible = $false
    $toggle.PerformClick()
    $toggle.PerformClick()
    Assert (!$rail.Groups.Visible) 'Expansion overrode the page-specific groups visibility'
    $workspaceInput.Focus() | Out-Null
    $eventPoint = [IntPtr]0x00060006
    [RailUiTest]::SendMessage($toggle.Handle, 0x201, [IntPtr]1, $eventPoint) | Out-Null
    [RailUiTest]::SendMessage($toggle.Handle, 0x202, [IntPtr]::Zero, $eventPoint) | Out-Null
    Assert ($rail.IsCollapsed -and $workspaceInput.Focused) 'Mouse toggle stole focus from the workspace'
} finally { $hostForm.Dispose() }

Write-Host '侧栏展开收起、焦点和我的服务器入口：通过。'
