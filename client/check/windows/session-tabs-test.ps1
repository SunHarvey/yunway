param([Parameter(Mandatory = $true)][string]$Exe)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class TabClick {
    [DllImport("user32.dll")]
    public static extern IntPtr SendMessage(IntPtr window, int message, IntPtr wParam, IntPtr lParam);
}
'@
function Assert($Condition, $Message) { if (-not $Condition) { throw $Message } }
function Click($Control, $Point) {
    $lParam = [IntPtr]($Point.X -bor ($Point.Y -shl 16))
    [void][TabClick]::SendMessage($Control.Handle, 0x200, [IntPtr]0, $lParam)
    [void][TabClick]::SendMessage($Control.Handle, 0x201, [IntPtr]1, $lParam)
    [void][TabClick]::SendMessage($Control.Handle, 0x202, [IntPtr]0, $lParam)
}

[Windows.Forms.Application]::EnableVisualStyles()
$assembly = [Reflection.Assembly]::LoadFrom((Resolve-Path -LiteralPath $Exe).Path)
$type = $assembly.GetType('Yunway.Client.Forms.SessionTabs')
Assert ($null -ne $type) '远程会话没有常驻关闭按钮。'
$form = New-Object Windows.Forms.Form
try {
    $form.Width = 1000
    $tabs = [Activator]::CreateInstance($type, $true)
    $headerType = $assembly.GetType('Yunway.Client.Forms.WindowHeader', $true)
    $header = [Activator]::CreateInstance($headerType, @($form, $tabs))
    $form.Controls.Add($header)
    $homePage = New-Object Windows.Forms.TabPage '服务器'
    $front = New-Object Windows.Forms.TabPage '前台'
    $back = New-Object Windows.Forms.TabPage ('超长服务器名称' * 15)
    foreach ($page in $homePage,$front,$back) { $tabs.AddPage($page) }
    $form.Show()
    $form.Width = $header.LogicalToDeviceUnits(1000)
    $tabs.SelectedTab = $front
    [Windows.Forms.Application]::DoEvents()
    function Title($page) { $tabs.Items | Where-Object { $_.Text -ceq $page.Text } }
    function CloseItem($page) { $tabs.Items | Where-Object { $_.AccessibleName -ceq ("断开并关闭 " + $page.Text) } }
    $more = $tabs.Items | Where-Object { $_ -is [Windows.Forms.ToolStripDropDownButton] }
    Assert (!$more.Available -and !$tabs.CanOverflow) '少量标签不应显示溢出入口或系统滚动箭头。'
    Assert ($null -eq (CloseItem $homePage)) '首页不应有关闭按钮。'
    Assert ((Title $front).Width -lt (Title $back).Width) '短名称应比长名称占用更少空间。'
    Assert ((Title $back).ToolTipText -ceq $back.Text) '长标签应提供完整名称。'
    $close = (CloseItem $back).Bounds
    Assert ($close.Width -ge $tabs.LogicalToDeviceUnits(30) -and $tabs.ClientRectangle.Contains($close)) '长名称的关闭按钮不可见或过窄。'
    $state = @{ Clicked = $null; Selected = $null; Count = 0; Remove = $false }
    $tabs.add_CloseRequested([Action[Windows.Forms.TabPage]]{
        param($page)
        $state.Clicked = $page
        $state.Selected = $tabs.SelectedTab
        $state.Count++
        if ($state.Remove) { $tabs.RemovePage($page) }
    })
    $point = New-Object Drawing.Point(($close.X + $close.Width/2),($close.Y + $close.Height/2))
    Click $tabs $point
    Assert (($state.Count -eq 1) -and ($state.Clicked -eq $back)) '后台关闭按钮未请求关闭目标标签。'
    Assert (($state.Selected -eq $front) -and ($tabs.SelectedTab -eq $front)) '点击后台关闭按钮改变了当前远程会话。'
    Assert ($tabs.TabCount -eq 3) '取消关闭后标签没有保留。'
    $state.Remove = $true
    Click $tabs $point
    Assert (($tabs.TabCount -eq 2) -and ($tabs.SelectedTab -eq $front)) '关闭后台标签改变了前台会话。'
    $back.Dispose()
    $minimize = $header.Controls | Where-Object AccessibleName -eq '最小化'
    $maximize = $header.Controls | Where-Object AccessibleName -eq '最大化'
    $quit = $header.Controls | Where-Object AccessibleName -eq '关闭云栈'
    foreach ($button in $minimize,$maximize,$quit) {
        Assert ($null -ne $button -and $button.Top -eq $tabs.Top -and $button.Left -ge $tabs.Right) '窗口按钮与标签必须同行且互不覆盖。'
    }
    $added = @(foreach ($i in 1..18) {
        $page = New-Object Windows.Forms.TabPage "测试服务器 $i"
        $tabs.AddPage($page)
        $page
    })
    $form.Width = $header.LogicalToDeviceUnits(700)
    $tabs.SelectedIndex = $tabs.TabCount - 1
    [Windows.Forms.Application]::DoEvents()
    Assert ($minimize.Left - $tabs.Right -ge (60 * $header.DeviceDpi / 96)) '很多标签时应保留可拖动的空白区。'
    $hidden = @($tabs.Pages | Where-Object { !(Title $_).Available })
    Assert ($hidden.Count -gt 0 -and $more.Visible -and $more.Text -eq ("+" + $hidden.Count)) '溢出入口数量与隐藏标签不符。'
    Assert ((Title $homePage).Available -and (Title $tabs.SelectedTab).Available) '正常可用宽度下应展示首页和当前会话。'
    $target = $hidden[0]
    Assert ($more.HasDropDownItems) '菜单应允许键盘首次打开。'
    $more.ShowDropDown()
    Assert ($more.DropDownItems.Count -eq $tabs.TabCount) '切换菜单应列出所有已打开标签。'
    $currentItem = $more.DropDownItems | Where-Object Checked
    Assert ($currentItem.Text -ceq $tabs.SelectedTab.Text) '菜单应标出当前会话。'
    ($more.DropDownItems | Where-Object Text -ceq $target.Text).PerformClick()
    $more.HideDropDown()
    Assert ($tabs.SelectedTab -eq $target -and (Title $target).Available) '从菜单选择隐藏会话后应在顶栏可见。'
    foreach ($item in $tabs.Items) {
        if ($item.Available) { Assert ($tabs.ClientRectangle.Contains($item.Bounds)) '可见标签不能被窗口裁切。' }
    }
    $drag = $header.PointToScreen((New-Object Drawing.Point(($tabs.Right+10),($header.Height/2))))
    $coords = [IntPtr](($drag.X -band 0xffff) -bor ($drag.Y -shl 16))
    $hit = [TabClick]::SendMessage($header.Handle, 0x84, [IntPtr]::Zero, $coords)
    Assert ($hit.ToInt32() -eq 2) '空白区应命中窗口标题。'
    [void][TabClick]::SendMessage($header.Handle, 0xA3, $hit, $coords)
    [Windows.Forms.Application]::DoEvents()
    Assert ($form.WindowState -eq 'Maximized' -and $maximize.AccessibleName -eq '还原窗口') '双击拖动区应最大化窗口。'
    $maximize.PerformClick()
    [Windows.Forms.Application]::DoEvents()
    Assert ($form.WindowState -eq 'Normal') '窗口还原失败。'
    foreach ($page in $added) { $tabs.RemovePage($page); $page.Dispose() }
    Assert (!$more.Available -and $tabs.TabCount -eq 2) '空间足够后应自动收起溢出菜单。'
    $minimize.PerformClick()
    Assert ($form.WindowState -eq 'Minimized') '窗口最小化失败。'
    $form.WindowState = 'Normal'
    $quit.PerformClick()
    Assert ($form.IsDisposed) '窗口关闭按钮应关闭整个窗口。'
    Write-Host '会话标签、单行窗口按钮、多标签拖动区与窗口状态检查通过。'
} finally { $form.Dispose() }
