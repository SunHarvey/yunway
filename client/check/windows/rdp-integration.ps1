# 后台联调：用客户端真实的 RdpTab（真实的远程桌面控件）经本机 Gate 连接一台真实的 Windows，自动验证：
#   1. 首次连接：Gate 自己连 Windows 取证书、记录公钥指纹（和本机证书核对），客户端经本机 TLS 转发、不输入密码直接登录
#   2. 再次连接：Gate 比对指纹一致，回到原来的 Windows 会话
#   3. 本机保存的密码过期：自动重新同步后登录
#   4. 证书指纹和记录的不一致：Gate 拒绝发令牌并告警，客户端不连接
#   5. 网络中断（Gate 意外退出几秒）：自动领新令牌重连，回到原来的会话
#   6. 管理员强制断开：客户端提示"管理员已断开"，10 分钟内不能重连
# 目标 Windows 可以就是运行测试的这台电脑（经 SSH 在后台运行，不占用桌面），也可以是另一台。
#
# 用法（三步，前两步只需一次）：
#   1. 准备：  powershell -ExecutionPolicy Bypass -File rdp-integration.ps1 -Setup [-Target 127.0.0.1:3389] [-WinUser 账号]
#      在 -Dir（默认 %LOCALAPPDATA%\YunwayIT）建一个只监听 127.0.0.1 的测试 Gate，测试账号的密码随机生成。
#   2. 录入目标 Windows 账号的密码（必须本人在终端里输入，不回显）：
#              powershell -ExecutionPolicy Bypass -File rdp-integration.ps1 -SetPassword
#   3. 运行：  powershell -ExecutionPolicy Bypass -File rdp-integration.ps1
#   用完删除：powershell -ExecutionPolicy Bypass -File rdp-integration.ps1 -Clean
#      （删除测试 Gate 的全部数据，包括加密保存的 Windows 密码和主密钥）
#
# 需要先编译客户端 Release 版，并准备 Windows 版 Gate（见 rdp-token-test.ps1 开头）。
# 第 3 个场景会让目标 Windows 记一次登录失败（默认 10 次才锁定账号）。
# 目标是本机时要在 SSH 会话里运行：在本机桌面里用同一个账号连自己，Windows 会拒绝。
# 注意：本文件必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取。
param(
    [switch]$Setup,
    [switch]$SetPassword,
    [switch]$Clean,
    [string]$Dir = (Join-Path $env:LOCALAPPDATA 'YunwayIT'),
    [string]$Gate = (Join-Path $PSScriptRoot 'yunway-gate.exe'),
    [string]$ClientBin = (Join-Path $PSScriptRoot '..\..\Yunway.Client\bin\Release'),
    [string]$Target = '',
    [string]$WinUser = $env:USERNAME,
    [int]$ApiPort = 18443,
    [int]$ProxyPort = 23389
)
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$ErrorActionPreference = 'Stop'

$cfg = Join-Path $Dir 'config.json'
$gateExe = Join-Path $Dir 'yunway-gate.exe'
$accountsFile = Join-Path $Dir 'accounts.json'
$env:YUNWAY_CONFIG = $cfg

function Invoke-Gate([string]$what) {
    $ErrorActionPreference = 'Continue'   # Gate 往 stderr 写的提示不算失败，只看退出码
    $out = & $gateExe @args 2>&1 | ForEach-Object { "$_" }
    if ($LASTEXITCODE -ne 0) { $out | ForEach-Object { Write-Host "  $_" }; throw "Gate 命令失败：$what" }
    $out
}

function New-TestPassword { [guid]::NewGuid().ToString('N').Substring(0, 16) + 'Aa1!' }

if ($Clean) {
    Get-Process yunway-gate -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $gateExe } | Stop-Process -Force
    if (Test-Path $Dir) { Remove-Item -Recurse -Force $Dir; "已删除 $Dir" } else { "$Dir 不存在" }
    exit 0
}

if ($Setup) {
    if (Test-Path $cfg) { throw "$Dir 已经准备过。要换目标用 -Target 运行测试；要重来先 -Clean" }
    if (-not (Test-Path $Gate)) { throw "找不到 Gate：$Gate（见 rdp-token-test.ps1 开头的准备步骤）" }
    if (-not $Target) { $Target = '127.0.0.1:3389' }
    New-Item -ItemType Directory -Force $Dir | Out-Null
    Copy-Item $Gate $gateExe
    @"
{
  "data_dir": "data",
  "master_key_file": "master.key",
  "api": {"listen": "127.0.0.1:$ApiPort"},
  "proxy": {"listen": "127.0.0.1:$ProxyPort", "public_host": "127.0.0.1", "public_port": $ProxyPort},
  "admin": {"enabled": true, "allowed_cidrs": ["127.0.0.1/32"]}
}
"@ | Set-Content -Encoding ASCII $cfg
    $acc = [ordered]@{
        user = 'alice'; user_password = (New-TestPassword)
        admin = 'admin'; admin_password = (New-TestPassword)
        win_user = $WinUser; target = $Target
    }
    Invoke-Gate 'init' init | Out-Null
    Invoke-Gate 'user passwd admin' user passwd -username $acc.admin -password $acc.admin_password | Out-Null
    Invoke-Gate 'user add alice' user add -username $acc.user -display 联调用户 -password $acc.user_password | Out-Null
    Invoke-Gate 'server add' server add -name 联调目标 -group 测试 -address $Target | ForEach-Object { "  $_" }
    Invoke-Gate 'grant add' grant add -user $acc.user -server 联调目标 | Out-Null
    $acc | ConvertTo-Json | Set-Content -Encoding UTF8 $accountsFile
    "测试 Gate 已准备好：$Dir"
    "  目标 Windows：$Target，账号：$WinUser"
    "下一步：本人运行 -SetPassword 录入这个账号的 Windows 密码"
    exit 0
}

if (-not (Test-Path $accountsFile)) { throw "还没有准备测试 Gate，先运行 -Setup" }
$acc = Get-Content -Raw -Encoding UTF8 $accountsFile | ConvertFrom-Json

if ($SetPassword) {
    $sec = Read-Host -AsSecureString "请输入 Windows 账号 $($acc.win_user) 的密码（输入时不显示）"
    $bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
    try { $plain = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr) }
    finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }
    if (-not $plain) { throw '没有输入密码' }
    # 经标准输入交给 Gate，密码不出现在命令行参数里
    $psi = New-Object Diagnostics.ProcessStartInfo $gateExe
    $psi.Arguments = "cred set -server 联调目标 -win-user `"$($acc.win_user)`" -win-password -"
    $psi.UseShellExecute = $false
    $psi.RedirectStandardInput = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = [Text.Encoding]::UTF8
    $psi.StandardErrorEncoding = [Text.Encoding]::UTF8
    $p = [Diagnostics.Process]::Start($psi)
    $bytes = (New-Object Text.UTF8Encoding $false).GetBytes($plain)
    $plain = $null
    $p.StandardInput.BaseStream.Write($bytes, 0, $bytes.Length)
    [Array]::Clear($bytes, 0, $bytes.Length)
    $p.StandardInput.Close()
    $out = $p.StandardOutput.ReadToEnd() + $p.StandardError.ReadToEnd()
    $p.WaitForExit()
    if ($p.ExitCode -ne 0) { $out; throw '录入失败' }
    "已录入（Gate 用主密钥加密保存）。现在可以运行测试了（不带参数）。"
    exit 0
}

# ---------------- 运行 ----------------
if (-not (Test-Path (Join-Path $ClientBin 'Yunway.exe'))) { throw "找不到客户端 Release 版：$ClientBin\Yunway.exe（先运行 client\build.ps1）" }
if ((Test-Path $Gate) -and ((Get-FileHash $Gate).Hash -ne (Get-FileHash $gateExe).Hash)) {
    Copy-Item -Force $Gate $gateExe
    '已更新测试 Gate 程序'
}
$credList = Invoke-Gate 'cred list' cred list -server 联调目标
if (-not ($credList -match [regex]::Escape($acc.win_user))) { throw "还没有录入 Windows 密码，先由本人运行 -SetPassword" }
if ($Target -and $Target -ne $acc.target) {
    Invoke-Gate 'server edit' server edit -name 联调目标 -address $Target | Out-Null
    $acc.target = $Target
    $acc | ConvertTo-Json | Set-Content -Encoding UTF8 $accountsFile
}
"目标 Windows：$($acc.target)，账号：$($acc.win_user)"

$csc = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio\2022\BuildTools\MSBuild\Current\Bin\Roslyn\csc.exe'
if (-not (Test-Path $csc)) {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio\Installer\vswhere.exe'
    $csc = & $vswhere -latest -products * -find 'MSBuild\**\Bin\Roslyn\csc.exe' | Select-Object -First 1
}
if (-not $csc) { throw '找不到 csc.exe，请安装 Visual Studio 2022 或 Build Tools 2022' }
$bin = Join-Path $Dir 'bin'
New-Item -ItemType Directory -Force $bin | Out-Null
foreach ($f in 'Yunway.exe', 'AxInterop.MSTSCLib.dll', 'Interop.MSTSCLib.dll') { Copy-Item -Force (Join-Path $ClientBin $f) $bin }
$testExe = Join-Path $bin 'rdp-integration.exe'
Copy-Item -Force (Join-Path $ClientBin 'Yunway.exe.config') ($testExe + '.config')
# 用客户端的程序清单（通用控件 6.0 等），和 Yunway.exe 的运行环境一致；UI 自动化用来关掉控件弹出的提示框
$manifest = Join-Path $PSScriptRoot '..\..\Yunway.Client\app.manifest'
$wpf = Join-Path ([Runtime.InteropServices.RuntimeEnvironment]::GetRuntimeDirectory()) 'WPF'
& $csc /nologo /target:exe "/out:$testExe" "/win32manifest:$manifest" "/r:$bin\Yunway.exe" "/r:$bin\AxInterop.MSTSCLib.dll" "/r:$bin\Interop.MSTSCLib.dll" `
    /r:System.Windows.Forms.dll /r:System.Drawing.dll /r:System.Net.Http.dll /r:System.Security.dll `
    "/r:$wpf\UIAutomationClient.dll" "/r:$wpf\UIAutomationTypes.dll" "/r:$wpf\WindowsBase.dll" (Join-Path $PSScriptRoot 'rdp-integration.cs')
if ($LASTEXITCODE -ne 0) { throw '测试程序编译失败' }

$gateOut = Join-Path $Dir 'gate.out'
$gateErr = Join-Path $Dir 'gate.err'
Remove-Item -Force (Join-Path $Dir 'gate-restart.log') -ErrorAction SilentlyContinue
$serve = Start-Process $gateExe -ArgumentList 'serve' -RedirectStandardOutput $gateOut -RedirectStandardError $gateErr -PassThru -WindowStyle Hidden
try {
    $up = $false
    for ($i = 0; $i -lt 50 -and -not $up; $i++) {
        try { Invoke-WebRequest -UseBasicParsing "http://127.0.0.1:$ApiPort/healthz" | Out-Null; $up = $true } catch { Start-Sleep -Milliseconds 200 }
    }
    if (-not $up) { Get-Content $gateErr; throw 'Gate 没有启动（端口可能被占用，可以用 -ApiPort 等参数换端口）' }
    $ErrorActionPreference = 'Continue'
    & $testExe "http://127.0.0.1:$ApiPort" $acc.user $acc.user_password $acc.admin $acc.admin_password `
        $gateExe $cfg $serve.Id $acc.win_user 2>&1 | ForEach-Object { "$_" }
    $rc = $LASTEXITCODE
} finally {
    Get-Process yunway-gate -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $gateExe } | Stop-Process -Force
}

$gateLog = Get-Content $gateErr, $gateOut, (Join-Path $Dir 'gate-restart.log') -Encoding UTF8 -ErrorAction SilentlyContinue
'== Gate 日志（会话、拒绝、证书、告警、错误）'
$gateLog | Where-Object { $_ -match '会话|拒绝|失败|错误|证书|指纹|告警|level=(WARN|ERROR)' } | ForEach-Object { "  $_" }
'== Gate 日志检查'
$starts = @($gateLog | Where-Object { $_ -match '会话开始' })
$plain = @($starts | Where-Object { $_ -notmatch 'tls=true' })
if ($starts.Count -gt 0 -and $plain.Count -eq 0) {
    "  通过  Gate 记录的 $($starts.Count) 个会话都经过外层 TLS（tls=true）"
} else {
    "  失败  会话 $($starts.Count) 个，其中没有外层 TLS 的 $($plain.Count) 个"
    $rc = 1
}
'== Windows 会话'
cmd /c 'query session 2>&1' | ForEach-Object { "  $_" }
if ($rc -eq 0) { '全部通过'; exit 0 } else { '有失败项，见上面的输出'; exit 1 }
