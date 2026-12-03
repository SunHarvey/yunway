param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference='Stop'
$a=[Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
$t=$a.GetType('Yunway.Client.Services.ApiException')
foreach($case in @(@(401,'session_replaced',$true,$true,$true),@(401,'session_expired',$true,$false,$false),@(401,'session_revoked',$true,$false,$true),@(0,'network',$false,$false,$false),@(401,'totp_invalid',$false,$false,$false))) {
    $e=$t.GetConstructors()[0].Invoke([object[]]@([int]$case[0],[string]$case[1],'test'))
    if ($e.IsUnauthorized -ne $case[2] -or $e.IsSessionReplaced -ne $case[3] -or $e.RequiresFreshLogin -ne $case[4]) { throw ('会话错误分类不符：'+$case[1]) }
}
Write-Host '客户端区分接管、过期、网络故障及验证码错误：通过。'
$storeType=$a.GetType('Yunway.Client.Services.CredentialStore')
$store=[Activator]::CreateInstance($storeType,@('https://fixture.invalid',[Guid]::NewGuid().ToString()))
$c=[Activator]::CreateInstance($a.GetType('Yunway.Client.Services.StoredCredential'))
try {
 $store.Put('fixture',$c)
 if (!$store.Get('fixture')) {throw '凭据缓存测试未初始化'}
 $store.Revoke()
 $store.Put('fixture',$c)
 if ($store.Get('fixture')) {throw '凭据缓存撤销后被晚到的请求写回'}
 Write-Host '撤销后的凭据缓存拒绝晚到写入：通过。'
} finally { $store.Clear() }
