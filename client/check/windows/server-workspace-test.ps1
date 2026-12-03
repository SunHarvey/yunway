param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
Add-Type -ReferencedAssemblies System.Windows.Forms,System.Drawing,Accessibility -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Windows.Forms;

public static class WorkspaceFixture {
    public static readonly List<string> Connects = new List<string>();
    public static readonly List<string> Disconnects = new List<string>();
    public static readonly List<string> Shows = new List<string>();
    public static void Connect<T>(T server) {
        Connects.Add((string)typeof(T).GetProperty("Id").GetValue(server, null));
    }
    public static void SubscribeConnect(object workspace) {
        var evt = workspace.GetType().GetEvent("Connect");
        var method = typeof(WorkspaceFixture).GetMethod("Connect").MakeGenericMethod(evt.EventHandlerType.GetGenericArguments());
        evt.AddEventHandler(workspace, Delegate.CreateDelegate(evt.EventHandlerType, method));
    }
    public static void SubscribeSessions(object workspace) {
        workspace.GetType().GetEvent("Disconnect").AddEventHandler(workspace, new Action<string>(Disconnects.Add));
        workspace.GetType().GetEvent("ShowSession").AddEventHandler(workspace, new Action<string>(Shows.Add));
    }
    public static string AccessibleDescription(Control c) { return c.AccessibilityObject.Description; }
    [DllImport("user32.dll")]
    private static extern IntPtr SendMessage(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam);
    public static void Key(Control c, Keys key) {
        c.Focus();
        var msg = Message.Create(c.Handle, 0x100, (IntPtr)key, IntPtr.Zero);
        if (!c.PreProcessMessage(ref msg)) SendMessage(c.Handle, msg.Msg, msg.WParam, msg.LParam);
        SendMessage(c.Handle, 0x101, (IntPtr)key, IntPtr.Zero);
    }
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
function Set-State([string]$id, $state) {
    $argsForState = New-Object 'object[]' 2
    $argsForState[0] = $id
    if ($null -ne $state) { $argsForState[1] = [Enum]::Parse($stateType, $state) }
    $w.GetType().GetMethod('SetSessionState').Invoke($w, $argsForState)
}
$t = $a.GetType('Yunway.Client.Models.ServerItem')
$stateType = $a.GetType('Yunway.Client.Rdp.RdpState')
$listType = [Collections.Generic.List``1].MakeGenericType($t)
$list = [Activator]::CreateInstance($listType)
foreach ($spec in @(@('a','Alpha','QA',$true), @('b','Beta','QA',$false), @('c','Gamma','Ops',$true))) {
    $s = [Activator]::CreateInstance($t)
    $s.Id = $spec[0]; $s.Name = $spec[1]; $s.Group = $spec[2]; $s.HasCredential = $spec[3]
    $s.OtherConnectedUsers = [string[]]@()
    $list.Add($s)
}
$form = New-Object Windows.Forms.Form
$list[0].Host = '10.24.0.18'
$list[1].Host = 'Win-01.example'
$form.ClientSize = New-Object Drawing.Size(900, 560)
$sidebar = New-Object Windows.Forms.Panel
$sidebar.Dock = 'Left'; $sidebar.Width = 165
$w = [Activator]::CreateInstance($a.GetType('Yunway.Client.Forms.ServerWorkspace'), @($sidebar.PSObject.BaseObject))
$w.CurrentUserName = '小王'
try {
    $form.Controls.Add($w); $form.Controls.Add($sidebar); $form.Show()
    $w.SetServers($list, 'a')
    [WorkspaceFixture]::SubscribeConnect($w)
    $search = Find-Control $w '搜索服务器'
    $search.Text = '24.0.18'
    $row = (Find-Control $w 'Alpha').Parent
    Assert (($row.Controls | Where-Object Text -like '地址 10.24.0.18*QA*') -and !(Find-Control $w 'Beta')) 'Configured private IP must be visible and searchable'
    $search.Text = 'win-01.EXAMPLE'
    Assert ((Find-Control $w 'Beta') -and !(Find-Control $w 'Alpha')) 'Configured hostname must be searchable'
    $search.Text = 'Gamma'
    Assert (((Find-Control $w 'Gamma').Parent.Controls | Where-Object Text -eq 'Ops')) 'An older Gate with no host should still show the group'
    $search.Text = 'Alpha'
    [WorkspaceFixture]::Key($search, [Windows.Forms.Keys]::Enter)
    # Also deliver KeyDown directly: the fixture's off-screen host may swallow Enter as a dialog key.
    $search.GetType().GetMethod('OnKeyDown', [Reflection.BindingFlags]'Instance,NonPublic').Invoke(
        $search, @((New-Object Windows.Forms.KeyEventArgs('Enter')).PSObject.BaseObject))
    Assert ([WorkspaceFixture]::Connects.Count -eq 0) 'Enter in a single search result connected to a server'
    [WorkspaceFixture]::SubscribeSessions($w)
    $alpha = Find-Control $w 'Alpha'
    $alpha.PerformClick()
    Assert ([WorkspaceFixture]::Connects.Count -eq 0) 'Ordinary server name click connected to a server'
    $search.Text = ''
    $alpha = Find-Control $w 'Alpha'
    $connect = Find-Control $w '连接 Alpha'
    $disconnect = Find-Control $w '断开 Alpha'
    $noCredential = Find-Control $w '连接 Beta'
    $betaDisconnect = Find-Control $w '断开 Beta'
    $status = Find-Control $w 'Alpha 状态'
    $detail = $alpha.Parent.Controls | Where-Object { $_ -is [Windows.Forms.Label] -and $_ -ne $status }
    Assert ($alpha.Height -ge $alpha.GetPreferredSize([Drawing.Size]::Empty).Height -and $alpha.Top -ge 0) 'Server name is clipped'
    Assert ($detail.Height -ge $detail.GetPreferredSize([Drawing.Size]::Empty).Height -and $detail.Top -ge $alpha.Bottom -and $detail.Bottom -le $alpha.Parent.Height) 'Group text overlaps the name or extends below the server row'
    Assert ($connect -is [Windows.Forms.Button] -and $connect.CanFocus -and $connect.TabStop -and $connect.Enabled) 'Connect is not a real enabled keyboard-focusable button'
    Assert ($disconnect -is [Windows.Forms.Button] -and !$disconnect.Enabled -and $disconnect.Left -gt $connect.Left) 'Missing a distinct, aligned Disconnect button'
    Assert ($betaDisconnect -is [Windows.Forms.Button] -and !$betaDisconnect.Enabled -and $betaDisconnect.Left -eq $disconnect.Left) 'Disconnect columns differ across rows'
    Assert ($noCredential -is [Windows.Forms.Button] -and !$noCredential.Enabled) 'A server without a Windows account can be connected'
    Assert ($connect.Left -eq $noCredential.Left -and $connect.Width -eq $noCredential.Width) 'Row actions do not share a fixed column'
    Assert ((Find-Control $w 'Beta 状态').Text -eq '未配置凭据') 'Missing account status is not visible'
    Assert ($status.Text -eq '未连接') 'New server is not shown as disconnected'
    $connect.Focus() | Out-Null
    $list[0].OtherConnectedUsers = [string[]]@('李明','小林')
    $w.SetServers($list, 'a')
    Assert ([object]::ReferenceEquals($status, (Find-Control $w 'Alpha 状态'))) 'Presence refresh replaced the row'
    Assert ($connect.Focused) 'Presence refresh lost keyboard focus'
    Assert ($status.Text -eq '李明、小林 已连接' -and $connect.Enabled -and !$disconnect.Enabled) 'Colleague presence is missing or enabled remote disconnect'
    Set-State 'a' 'Connected'
    Assert ($status.Text -eq '小王（我）已连接 · 李明、小林 已连接') 'Local and colleague connections must both be visible'
    Set-State 'a' $null
    $w.ClearPresence()
    Assert ($status.Text -eq '同事连接状态未知') 'Failed sync retained stale names'
    $list[0].OtherConnectedUsers = [string[]]@()
    $w.SetServers($list, 'a')
    Assert (!(Find-Control $w '连接桌面')) 'Recent summary still includes a connection action'
    [WorkspaceFixture]::Key($alpha, [Windows.Forms.Keys]::Tab)
    Assert ($connect.Focused) 'Tab did not move from the server name to its inline action'
    [WorkspaceFixture]::Key($connect, [Windows.Forms.Keys]::Enter)
    Assert ([WorkspaceFixture]::Connects.Count -eq 1 -and [WorkspaceFixture]::Connects[0] -eq 'a') 'Enter did not invoke the focused Connect button'
    Set-State 'a' 'Connecting'
    Assert ($status.Text -eq '连接中' -and !$connect.Enabled -and $disconnect.Enabled) 'In-flight state must allow cancellation only'
    [WorkspaceFixture]::Key($disconnect, [Windows.Forms.Keys]::Space)
    Assert ([WorkspaceFixture]::Disconnects.Count -eq 1 -and [WorkspaceFixture]::Disconnects[0] -eq 'a') 'In-flight disconnect did not cancel the selected server'
    Set-State 'a' 'Connected'
    Assert ($status.Text -eq '小王（我）已连接' -and !$connect.Enabled -and $disconnect.Enabled) 'Live state did not change the inline action to Disconnect'
    Assert ([WorkspaceFixture]::AccessibleDescription($status) -eq $status.Text) 'The live status is missing from its accessibility object'
    (Find-Control $w '切换到会话 Alpha').PerformClick()
    Assert ([WorkspaceFixture]::Shows.Count -eq 1 -and [WorkspaceFixture]::Shows[0] -eq 'a' -and [WorkspaceFixture]::Connects.Count -eq 1) 'Connected name did not switch to the existing session'
    [WorkspaceFixture]::Key($disconnect, [Windows.Forms.Keys]::Space)
    Assert ([WorkspaceFixture]::Disconnects.Count -eq 2 -and [WorkspaceFixture]::Disconnects[1] -eq 'a') 'Space did not invoke the focused Disconnect button'
    Set-State 'a' 'Disconnected'
    Assert ($status.Text -eq '已断开' -and $connect.Enabled -and !$disconnect.Enabled) 'Disconnected state did not restore Connect'
    Set-State 'a' 'Error'
    Assert ($status.Text -eq '连接失败' -and $connect.Enabled) 'Error state did not allow a retry'
    $search.Text = 'QA'
    Assert ((Find-Control $w 'Alpha 状态').Text -eq '连接失败' -and (Find-Control $w 'Beta') -and !(Find-Control $w 'Gamma')) 'Multi-result search lost the state or showed rows from outside the filter'
    $status = Find-Control $w 'Alpha 状态'
    Set-State 'a' $null
    Assert ($status.Text -eq '未连接') 'Closing a session did not reset the homepage row'
    $search.Text = 'missing'
    [WorkspaceFixture]::Key($search, [Windows.Forms.Keys]::Enter)
    Assert ((Find-Control $w '服务器列表空状态').Visible -and [WorkspaceFixture]::Connects.Count -eq 1) 'Empty search results are not safe and visible'
    $search.Text = ''
    $groups = Find-Control $sidebar '服务器分组'
    $groups.SelectedItem = $groups.Items | Where-Object Name -eq 'QA'
    $sidebar.Hide()
    Assert ((Find-Control $w '当前筛选').Text -like '*QA*' -and !(Find-Control $w 'Gamma')) 'Collapsed rail left the active group hidden or unfiltered'
    (Find-Control $w '清除筛选').PerformClick()
    Assert ($null -ne (Find-Control $w 'Gamma') -and $groups.SelectedIndex -eq 0) 'Clear did not recover the all-server list while the rail was hidden'
    foreach ($i in 1..15) {
        $s = [Activator]::CreateInstance($t)
        $s.Id = "extra-$i"; $s.Name = "Extra $i"; $s.HasCredential = $true
        $list.Add($s)
    }
    $w.SetServers($list, 'a')
    $last = Find-Control $w '连接 Extra 15'
    Assert ($last.Focus()) 'An off-screen button is unreachable by keyboard focus'
    $viewport = Find-Control $w '已授权设备'
    Assert ($viewport.VerticalScroll.Visible -and $viewport.AutoScrollPosition.Y -lt 0) 'Keyboard focus did not scroll the off-screen row into view'
    $empty = [Activator]::CreateInstance($listType)
    $w.SetServers($empty, '')
    Assert ((Find-Control $w '服务器列表空状态').Text -eq '暂无已授权的服务器') 'No authorized servers is not distinguished from no matching results'
    $single = [Activator]::CreateInstance($listType)
    $single.Add($list[0])
    $w.SetServers($single, '')
    [WorkspaceFixture]::Key($search, [Windows.Forms.Keys]::Enter)
    Assert ((Find-Control $w '连接 Alpha').Enabled -and [WorkspaceFixture]::Connects.Count -eq 1) 'A one-server account attempted connection without the row action'
    Write-Host 'Workspace rows, keyboard actions, session states, search and collapsed-group recovery: passed.'
} finally { $form.Dispose() }
