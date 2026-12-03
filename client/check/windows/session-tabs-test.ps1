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
    $tabs.TabPages.AddRange([Windows.Forms.TabPage[]]@($homePage, $front, $back))
    $form.Show()
    $tabs.SelectedTab = $front
    [Windows.Forms.Application]::DoEvents()
    Assert ($tabs.CloseBounds(0).IsEmpty) '服务器首页不应该有关闭区。'
    $close = $tabs.CloseBounds(2)
    Assert ((-not $close.IsEmpty) -and $tabs.GetTabRect(2).Contains($close)) '长名称的关闭区超出标签。'
    Assert ($close.Width -ge 28) '关闭点击区域太小。'
    foreach ($dpi in 96,120,144) {
        $width = [int](176 * $dpi / 96)
        $height = [int](38 * $dpi / 96)
        $tabBounds = New-Object Drawing.Rectangle(0,0,$width,$height)
        $hit = $type.GetMethod('CloseBoundsFor').Invoke($null,@($tabBounds,$dpi))
        Assert (($hit.Width -ge (30*$dpi/96)) -and $tabBounds.Contains($hit)) "缩放 DPI $dpi 的关闭区不足。"
    }
    $state = @{ Clicked = $null; Selected = $null; Count = 0; Remove = $false }
    $tabs.add_CloseRequested([Action[Windows.Forms.TabPage]]{
        param($page)
        $state.Clicked = $page
        $state.Selected = $tabs.SelectedTab
        $state.Count++
        if ($state.Remove) { $tabs.TabPages.Remove($page) }
    })
    $point = New-Object Drawing.Point(($close.X + 2),($close.Y + 2))
    Click $tabs $point
    Assert (($state.Count -eq 1) -and ($state.Clicked -eq $back)) '后台关闭按钮未请求关闭目标标签。'
    Assert (($state.Selected -eq $front) -and ($tabs.SelectedTab -eq $front)) '点击后台关闭按钮改变了当前远程会话。'
    Assert ($tabs.TabCount -eq 3) '取消关闭后标签没有保留。'
    $state.Remove = $true
    Click $tabs $point
    Assert (($tabs.TabCount -eq 2) -and ($tabs.SelectedTab -eq $front)) '关闭后台标签改变了前台会话。'
    $minimize = $header.Controls | Where-Object AccessibleName -eq '最小化'
    $maximize = $header.Controls | Where-Object AccessibleName -eq '最大化'
    $quit = $header.Controls | Where-Object AccessibleName -eq '关闭云栈'
    foreach ($button in $minimize,$maximize,$quit) {
        Assert ($null -ne $button -and $button.Top -eq $tabs.Top -and $button.Left -ge $tabs.Right) '窗口按钮与标签必须同行且互不覆盖。'
    }
    for ($i=0; $i -lt 18; $i++) { $tabs.TabPages.Add("测试服务器 $i") | Out-Null }
    $form.Width = 700
    $tabs.SelectedIndex = $tabs.TabCount - 1
    [Windows.Forms.Application]::DoEvents()
    Assert ($minimize.Left - $tabs.Right -ge (60 * $header.DeviceDpi / 96)) '很多标签时应保留可拖动的空白区。'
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
    $minimize.PerformClick()
    Assert ($form.WindowState -eq 'Minimized') '窗口最小化失败。'
    $form.WindowState = 'Normal'
    $quit.PerformClick()
    Assert ($form.IsDisposed) '窗口关闭按钮应关闭整个窗口。'
    Write-Host '会话标签、单行窗口按钮、多标签拖动区与窗口状态检查通过。'
} finally { $form.Dispose() }
