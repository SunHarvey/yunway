param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class PickerUiTest {
    [DllImport("user32.dll")]
    public static extern IntPtr SendMessage(IntPtr window, int message, IntPtr wParam, IntPtr lParam);
    public static T ParseState<T>(string id) where T : struct { return (T)Enum.Parse(typeof(T), id, true); }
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
    $logo = Find-Control $rail '收起侧栏'
    $connect = Find-Control $rail '连接服务器…'
    Assert (!$rail.IsCollapsed -and $rail.Groups.Visible) 'Rail must start expanded'
    Assert ($null -ne $logo -and $null -ne $connect) 'Missing toggle or picker action'
    $logo.Focus() | Out-Null
    $logo.PerformClick()
    Assert ($rail.IsCollapsed -and $rail.Width -lt $width -and !$rail.Groups.Visible) 'Collapse did not hide the groups'
    Assert ($logo.Focused -and $logo.AccessibleName -eq '展开侧栏') 'Keyboard toggle lost focus or its accessible action'
    Assert ([Object]::ReferenceEquals($connect, (Find-Control $rail '连接服务器…'))) 'Collapse recreated the navigation button'
    $rail.IsCollapsed = $true
    $logo.PerformClick()
    Assert ($rail.Groups.Visible -and $rail.Width -eq $width) 'Expansion did not restore the groups and width'
    Assert ($changes.Count -eq 2 -and $changes[0] -and !$changes[1]) 'CollapseChanged must fire only for actual changes'
    $rail.Groups.Visible = $false
    $logo.PerformClick()
    $logo.PerformClick()
    Assert (!$rail.Groups.Visible) 'Expansion overrode the page-specific groups visibility'
    $workspaceInput.Focus() | Out-Null
    $eventPoint = [IntPtr]0x00060006
    [PickerUiTest]::SendMessage($logo.Handle, 0x201, [IntPtr]1, $eventPoint) | Out-Null
    [PickerUiTest]::SendMessage($logo.Handle, 0x202, [IntPtr]::Zero, $eventPoint) | Out-Null
    Assert ($rail.IsCollapsed -and $workspaceInput.Focused) 'Mouse toggle stole focus from the workspace'
} finally { $hostForm.Dispose() }

$itemType = $a.GetType('Yunway.Client.Models.ServerItem')
$items = [Activator]::CreateInstance([Collections.Generic.List``1].MakeGenericType($itemType))
foreach ($spec in @(@('new', 'Alpha', 'QA', 'Night shift'), @('connecting', 'Beta', 'QA', ''), @('connected', 'Gamma', 'Ops', ''), @('disconnected', 'Delta', '', ''))) {
    $server = [Activator]::CreateInstance($itemType)
    $server.Id = $spec[0]; $server.Name = $spec[1]; $server.Group = $spec[2]; $server.Description = $spec[3]
    $items.Add($server)
}
$panel = New-Object Windows.Forms.Panel
$workspaceType = $a.GetType('Yunway.Client.Forms.ServerWorkspace')
$workspace = [Activator]::CreateInstance($workspaceType, @($panel.PSObject.BaseObject))
try {
    $workspace.SetServers($items, '')
    Assert ([Object]::ReferenceEquals($items, $workspace.Servers)) 'Workspace must expose the entire authorized list'
} finally { $workspace.Dispose(); $panel.Dispose() }

$pickerType = $a.GetType('Yunway.Client.Forms.ServerPicker')
$stateType = $a.GetType('Yunway.Client.Forms.PickerSessionState')
Assert ($null -ne $pickerType -and $null -ne $stateType) 'Missing modal picker contract'
$callbackType = [Func``2].MakeGenericType([string], $stateType)
$stateMethod = [PickerUiTest].GetMethod('ParseState').MakeGenericMethod($stateType)
$resolver = [Delegate]::CreateDelegate($callbackType, $stateMethod)
$pickerArgs = New-Object 'object[]' 2
$pickerArgs[0] = $items.PSObject.BaseObject
$pickerArgs[1] = $resolver
$dialog = $pickerType.GetConstructors()[0].Invoke($pickerArgs)
try {
    $dialog.Show()
    $search = Find-Control $dialog '搜索服务器'
    $group = Find-Control $dialog '服务器分组'
    $rows = Find-Control $dialog '已授权的服务器'
    Assert ($rows.Items.Count -eq 4 -and $rows.SelectedItems.Count -eq 0) 'Picker should show all authorized rows without selecting one'
    Assert (($rows.Items | ForEach-Object { $_.SubItems[2].Text } | Select-Object -Unique).Count -eq 4) 'Session states not distinguished'
    $dialog.AcceptButton.PerformClick()
    Assert ($dialog.DialogResult -eq 'None' -and !$dialog.SelectedServer) 'Acceptance without selection must not connect'
    $search.Text = ' NIGHT SHIFT '
    Assert ($rows.Items.Count -eq 1 -and $rows.SelectedItems.Count -eq 0) 'Description filter or no-auto-selection failed'
    $search.Text = ''
    $group.SelectedItem = 'Ops'
    Assert ($rows.Items.Count -eq 1 -and $rows.Items[0].Text -eq 'Gamma') 'Group filter failed'
    $rows.Items[0].Selected = $true
    $dialog.AcceptButton.PerformClick()
    Assert ($dialog.DialogResult -eq 'OK' -and [Object]::ReferenceEquals($dialog.SelectedServer, $items[2])) 'Confirmed picker selection not returned'
} finally { $dialog.Dispose() }

$dialog = $pickerType.GetConstructors()[0].Invoke($pickerArgs)
try {
    $dialog.add_Shown({
        param($sender, $eventArgs)
        $rows = Find-Control $sender '已授权的服务器'
        $rows.Items[0].Selected = $true
        $method = $sender.GetType().GetMethod('ProcessDialogKey', [Reflection.BindingFlags]'Instance,NonPublic')
        $method.Invoke($sender, @([Windows.Forms.Keys]::Escape)) | Out-Null
    })
    Assert ($dialog.ShowDialog() -eq 'Cancel' -and !$dialog.SelectedServer) 'Esc must cancel a pending selection'
} finally { $dialog.Dispose() }
Write-Host 'Rail collapse and server picker behavior: passed.'
