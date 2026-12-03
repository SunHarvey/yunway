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
$gate='https://remember-test.invalid'
$account='remember-'+[guid]::NewGuid().ToString('N')
$secret='测试-'+[guid]::NewGuid().ToString('N')
$storeType=$a.GetType('Yunway.Client.Services.LoginPasswordStore',$true)
$apiType=$a.GetType('Yunway.Client.Services.ApiClient',$true)
$store=[Activator]::CreateInstance($storeType,@($gate,$account))
$alias=[Activator]::CreateInstance($storeType,@(($gate+'/'),$account.ToUpperInvariant()))
$otherGate=[Activator]::CreateInstance($storeType,@('https://other-test.invalid',$account))
$otherUser=[Activator]::CreateInstance($storeType,@($gate,($account+'-other')))
try {
    Assert (!$store.HasPassword) '新账号不应有已保存密码'
    $store.Save($secret)
    Assert ($alias.ReadPassword() -ceq $secret) '凭据往返或账号、网关规范化失败'
    Assert (!$otherGate.HasPassword -and !$otherUser.HasPassword) '不同网关或账号之间的密码应隔离'
    $settings.LastUsername=$account
    foreach($mode in 'Unlock','Relogin','Login') {
        $api=[Activator]::CreateInstance($apiType,@($gate))
        $form=[Activator]::CreateInstance($t,@($settings,[Enum]::Parse($m,$mode),$api))
        try {
            $form.Show(); [Windows.Forms.Application]::DoEvents()
            $controls=@(Walk $form)
            $box=$controls | Where-Object {$_ -is [Windows.Forms.TextBox] -and $_.UseSystemPasswordChar} | Select-Object -First 1
            $eye=$controls | Where-Object AccessibleName -eq '显示密码' | Select-Object -First 1
            $remember=$controls | Where-Object AccessibleName -eq '记住密码' | Select-Object -First 1
            $eye.PerformClick()
            Assert ($box -and $box.Text.Length -eq 0) "$mode：密码框不应显示保存的密码"
            if($mode -ne 'Login') {
                Assert (!$remember) "$mode：需要手动验证"
                $form.AcceptButton.PerformClick()
                Assert ($form.Visible -and ($controls | Where-Object Text -eq '请输入用户名和密码')) "$mode：空密码应停留在验证页"
                continue
            }
            Assert ($remember.Checked) '已保存账号应能直接登录'
            $user=$controls | Where-Object {$_ -is [Windows.Forms.TextBox] -and $_ -ne $box -and $_.MaxLength -ne 6} | Select-Object -First 1
            $box.Text='typed-fixture'
            $user.Focus(); $user.Text=$account+'-other'; $box.Focus()
            Assert (!$remember.Checked -and $box.Text.Length -eq 0) '更换账号应清空密码和保存选择'
            $user.Focus(); $user.Text=$account; $box.Focus()
            Assert ($remember.Checked) '返回已保存账号应重新识别密码'
            $click=$remember.GetType().GetMethod('OnClick',[Reflection.BindingFlags]'Instance,NonPublic')
            [void]$click.Invoke($remember,@([EventArgs]::Empty))
            Assert (!$remember.Checked -and !$store.HasPassword) '取消记住应立即删除当前账号保存的密码'
            $box.Text='unverified-fixture'
            [void]$click.Invoke($remember,@([EventArgs]::Empty))
            $form.CancelButton.PerformClick()
            Assert (!$store.HasPassword) '勾选后取消登录不应保存未经验证的密码'
        } finally { $form.Dispose(); $api.Dispose() }
    }
} finally { $store.Forget() }
Write-Host '云栈密码保存、隔离、取消记住以及手动解锁验证通过。'
$rail=[Activator]::CreateInstance($a.GetType('Yunway.Client.Forms.NavigationRail'),@([Enum]::Parse($a.GetType('Yunway.Client.Forms.Destination'),'Home'),'验收用户',$true))
try {
    $controls=@(Walk $rail)
    Assert (!($controls | Where-Object Text -match '切换|重新登录|登录过期')) '已登录侧栏有不应存在的账号操作'
    Assert (($controls | Where-Object { $_ -is [Windows.Forms.Label] -and $_.Text -eq '验收用户' })) '当前用户未以只读方式显示'
} finally {$rail.Dispose()}
Write-Host '登录、解锁、重新登录的密码显隐、光标与重新遮盖；标题栏关闭只退出、不通过验证；侧栏仅显示当前用户：通过。'
