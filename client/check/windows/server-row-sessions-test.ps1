param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
$a=[Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
function Assert($ok,$why){if(!$ok){throw $why}}
$api=[Activator]::CreateInstance($a.GetType('Yunway.Client.Services.ApiClient'),@('https://fixture.invalid'))
$user=[Activator]::CreateInstance($a.GetType('Yunway.Client.Models.UserInfo'))
$user.Id=[Guid]::NewGuid().ToString(); $user.Username='fixture'; $user.DisplayName='测试'
$api.GetType().GetProperty('User').GetSetMethod($true).Invoke($api,@($user))
$settings=$a.GetType('Yunway.Client.Services.AppSettings').GetMethod('Defaults').Invoke($null,@())
$mainType=$a.GetType('Yunway.Client.Forms.MainForm')
$form=$mainType.GetConstructors()[0].Invoke(@($api,$settings))
$private=[Reflection.BindingFlags]'Instance,NonPublic,DeclaredOnly'
$tabs=$mainType.GetField('_tabs',$private).GetValue($form)
$open=$mainType.GetMethod('OpenServerAsync',$private)
$state=$a.GetType('Yunway.Client.Rdp.RdpState')
$displayHost=New-Object Windows.Forms.Form
try {
    $style=$mainType.GetProperty('CreateParams',$private).GetValue($form,$null).Style
    Assert (($style -band 0x00C00000) -eq 0 -and ($style -band 0x00040000) -ne 0) '主窗口应去掉独立标题栏并保留系统可调边框'
    $servers=@(foreach($id in 'a','b') {
        $s=[Activator]::CreateInstance($a.GetType('Yunway.Client.Models.ServerItem'))
        $s.Id=$id; $s.Name=$id; $s.HasCredential=$true
        $s
    })
    foreach($s in $servers) {
        # 没有 Bearer：真实 MainForm/RdpTab 走失败路径，不访问网络或真实账号。
        $open.Invoke($form,@($s.PSObject.BaseObject)).GetAwaiter().GetResult()
    }
    Assert ($tabs.TabCount -eq 3) '两台目标没有各自的标签'
    $pageA=$tabs.TabPages[1]; $pageB=$tabs.TabPages[2]
    $tabA=$pageA.Tag; $tabB=$pageB.Tag
    $body=$mainType.GetField('_content',$private).GetValue($form)
    Assert ($tabA.Parent -eq $body -and $tabB.Parent -eq $body) '桌面内容应在共享标题行下面显示'
    $setState=$tabA.GetType().GetMethod('SetState',$private)
    $setState.Invoke($tabA,@([Enum]::Parse($state,'Connecting'),'A fixture'))
    $setState.Invoke($tabB,@([Enum]::Parse($state,'Connected'),'B fixture'))
    $mainType.GetMethod('ShowWorkspace',$private).Invoke($form,@())
    $mainType.GetMethod('DisconnectServer',$private).Invoke($form,@('a'))
    Assert ($tabs.SelectedIndex -eq 0 -and $tabs.TabCount -eq 3) '首页断开切走了首页或移除了标签'
    Assert ($tabA.State -eq 'Disconnected' -and !$tabA.IdleDisconnected -and $tabB.State -eq 'Connected') '断开 A 改变了 B 或排入闲置重连'
    $tabs.SelectedTab=$pageA
    Assert ($tabA.State -eq 'Disconnected') '切换到手动断开的标签触发重连'
    $open.Invoke($form,@($servers[0].PSObject.BaseObject)).GetAwaiter().GetResult()
    Assert ($tabs.TabCount -eq 3 -and $tabs.SelectedTab -eq $pageA -and $pageA.Tag -eq $tabA -and $tabA.State -eq 'Error') '显式重连没有复用原标签或未发起尝试'
    $mainType.GetMethod('ShowWorkspace',$private).Invoke($form,@())
    $mainType.GetMethod('ShowServerSession',$private).Invoke($form,@('b'))
    Assert ($tabs.SelectedTab -eq $pageB -and $tabs.TabCount -eq 3 -and $tabB.State -eq 'Connected') '跳转已连接会话误新建了标签'
    # 单独显示工作区，可测真实的可见性和布局，同时避免 MainForm.OnShown 启动 Gate 同步。
    $displayHost.Controls.Add($mainType.GetField('_shell',$private).GetValue($form))
    $displayHost.Show()
    $rdpType=$tabB.GetType()
    $rdpType.GetField('_loginComplete',$private).SetValue($tabB,$true)
    $timerB=$rdpType.GetField('_resizeTimer',$private).GetValue($tabB)
    $close=$mainType.GetMethod('CloseTab',$private)
    $timerB.Stop()
    $close.Invoke($form,@($pageA))
    Assert ($tabA.IsDisposed -and !$tabB.IsDisposed -and $tabs.SelectedTab -eq $pageB) '关闭后台标签应只释放对应桌面'
    Assert $timerB.Enabled '关闭后台 A 后，前台 B 应重新同步显示'
    $open.Invoke($form,@($servers[0].PSObject.BaseObject)).GetAwaiter().GetResult()
    Assert (!$timerB.Enabled) '隐藏的 B 应停止尺寸调整'
    $close.Invoke($form,@($tabs.SelectedTab))
    Assert ($tabs.SelectedTab -eq $pageB -and $timerB.Enabled) '关闭前台 A 后，应同步重新显示的 B'
    Write-Host 'MainForm：断开 A 留在首页且不影响 B，手动断开不自动重连，重新连接复用原标签。'
} finally { $form.Dispose(); $displayHost.Dispose(); $api.Dispose() }
