param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class AuthWindowTest {
    [DllImport("user32.dll")]
    public static extern IntPtr SendMessage(IntPtr hWnd, int msg, IntPtr wParam, IntPtr lParam);
}
'@
$a=[Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
function Assert($Condition,$Message) { if(!$Condition){throw $Message} }
function Walk($Element) { $Element; foreach($child in $Element.Controls){ Walk $child } }
$settings=[Activator]::CreateInstance($a.GetType('Yunway.Client.Services.AppSettings'))
$t=$a.GetType('Yunway.Client.Forms.LoginForm')
$m=$a.GetType('Yunway.Client.Forms.LoginMode')
foreach($mode in 'Login','Unlock','Relogin') {
    $form=[Activator]::CreateInstance($t,@($settings,[Enum]::Parse($m,$mode),$null))
    try {
        $controls=@(Walk $form)
        $box=$controls | Where-Object {$_ -is [Windows.Forms.TextBox] -and $_.UseSystemPasswordChar} | Select-Object -First 1
        $eye=$controls | Where-Object AccessibleName -eq '显示密码' | Select-Object -First 1
        Assert ($box -and $eye) "$mode：缺少默认遮盖的密码及显示按钮"
        $form.Show(); [Windows.Forms.Application]::DoEvents()
        $box.Text='local-control-fixture'; $box.Select(2,4)
        $eye.PerformClick()
        Assert (!$box.UseSystemPasswordChar -and $eye.AccessibleName -eq '隐藏密码') "$mode：按钮未显示密码"
        Assert ($box.Text -eq 'local-control-fixture' -and $box.SelectionStart -eq 2 -and $box.SelectionLength -eq 4) "$mode：显示后输入或光标丢失"
        $eye.PerformClick()
        Assert ($box.UseSystemPasswordChar -and $eye.AccessibleName -eq '显示密码') "$mode：按钮未恢复遮盖"
        $eye.PerformClick()
        $user=$controls | Where-Object {$_ -is [Windows.Forms.TextBox] -and $_ -ne $box -and $_.MaxLength -ne 6} | Select-Object -First 1
        $user.Text=''; $form.AcceptButton.PerformClick()
        Assert ($box.UseSystemPasswordChar) "$mode：提交后未恢复遮盖"
        if($mode -ne 'Login') { ($controls | Where-Object Text -eq '退出云栈' | Select-Object -First 1).PerformClick(); Assert ($form.IsDisposed -or !$form.Visible) "$mode：退出按钮未退出验证" }
    } finally { $form.Dispose() }

    $form=[Activator]::CreateInstance($t,@($settings,[Enum]::Parse($m,$mode),$null))
    $deadline=New-Object Windows.Forms.Timer
    $deadline.Interval=500
    $state=@{Blocked=$false}
    try {
        $deadline.add_Tick({
            $deadline.Stop(); $state.Blocked=$true
            $cancel=Walk $form | Where-Object Text -in '取消','退出云栈' | Select-Object -First 1
            $cancel.PerformClick()
        })
        $form.add_Shown({
            param($sender,$e)
            $deadline.Start()
            [void][AuthWindowTest]::SendMessage($sender.Handle,0x0112,[IntPtr]0xF060,[IntPtr]::Zero)
        })
        $result=$form.ShowDialog()
        Assert (!$state.Blocked) "$mode：标题栏关闭没有退出窗口"
        Assert ($result -eq 'Cancel') "$mode：标题栏关闭不能当作验证成功"
    } finally { $deadline.Dispose(); $form.Dispose() }
}
$rail=[Activator]::CreateInstance($a.GetType('Yunway.Client.Forms.NavigationRail'),@([Enum]::Parse($a.GetType('Yunway.Client.Forms.Destination'),'Home'),'验收用户',$true))
try {
    $controls=@(Walk $rail)
    Assert (!($controls | Where-Object Text -match '切换|重新登录|登录过期')) '已登录侧栏有不应存在的账号操作'
    Assert (($controls | Where-Object { $_ -is [Windows.Forms.Label] -and $_.Text -eq '验收用户' })) '当前用户未以只读方式显示'
} finally {$rail.Dispose()}
Write-Host '登录、解锁、重新登录的密码显隐、光标与重新遮盖；标题栏关闭只退出、不通过验证；侧栏仅显示当前用户：通过。'
