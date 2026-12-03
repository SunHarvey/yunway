param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
$a=[Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
$t=$a.GetType('Yunway.Client.Rdp.RdpTab')
$server=[Activator]::CreateInstance($a.GetType('Yunway.Client.Models.ServerItem'))
$server.Id='fixture'; $server.Name='测试会话'; $server.HasCredential=$true
$settings=$a.GetType('Yunway.Client.Services.AppSettings').GetMethod('Defaults').Invoke($null,@())
$tab=$t.GetConstructors()[0].Invoke([object[]]@($server,$null,$null,$settings))
$binding=[Reflection.BindingFlags]'Instance,NonPublic,DeclaredOnly'
try {
    $control=$t.GetField('_rdp',$binding).GetValue($tab)
    $state=$a.GetType('Yunway.Client.Rdp.RdpState')
    $t.GetMethod('SetState',$binding).Invoke($tab,@([Enum]::Parse($state,'Connecting'),'fixture'))
    $tab.Disconnect($false)
    foreach($callback in 'Rdp_OnConnected','Rdp_OnLoginComplete') {
        $t.GetMethod($callback,$binding).Invoke($tab,@($control,[EventArgs]::Empty))
        if($tab.State -ne 'Disconnected' -or $tab.IdleDisconnected) { throw "手动取消后，迟到的 $callback 恢复了连接" }
    }
    # 模拟同一标签上又开始一次连接：上一个控件的回调也不能越过本次连接。
    $t.GetMethod('CreateRdpControl',$binding).Invoke($tab,@())
    $newControl=$t.GetField('_rdp',$binding).GetValue($tab)
    $t.GetField('_userDisconnect',$binding).SetValue($tab,$false)
    $t.GetMethod('SetState',$binding).Invoke($tab,@([Enum]::Parse($state,'Connecting'),'next fixture'))
    $loginCallback=$t.GetMethod('Rdp_OnLoginComplete',$binding)
    $loginCallback.Invoke($tab,@($control,[EventArgs]::Empty))
    if($tab.State -ne 'Connecting') { throw '上一次连接的成功回调影响了新连接' }
    $loginCallback.Invoke($tab,@($newControl,[EventArgs]::Empty))
    if($tab.State -ne 'Connected') { throw '新连接的成功回调未正常生效' }
    Write-Host '停止连接后忽略旧控件的成功回调；复用标签时仅接受新控件的回调。'
} finally { $tab.Dispose() }
