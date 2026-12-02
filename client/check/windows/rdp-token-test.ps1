# 在 Windows 上验证"真实远程桌面控件发出的云栈令牌能被 Gate 识别"，不需要真正的目标 Windows 服务器：
#   rdptest.exe 用客户端自己的 RdpTab（真实的 mstscax 控件）登录本机临时 Gate、领令牌并发起连接；
#   Gate 后面接的"Windows"是 yunway-gate sniff，它打印收到的第一个包后断开。
# 通过的标准：sniff 识别到云栈令牌，Gate 记录了会话开始（令牌校验通过并转发）。
#
# 准备：
#   1. 编译客户端 Release 版：.\client\build.ps1（或 MSBuild Yunway.Client.sln /p:Configuration=Release）
#   2. 准备 Windows 版 Gate。在 Mac 上：cd gate && GOOS=windows GOARCH=amd64 go build -o ../client/check/windows/yunway-gate.exe ./cmd/yunway-gate
#      然后拷到本脚本所在目录（或用 -Gate 指定路径）
# 用法：powershell -ExecutionPolicy Bypass -File .\rdp-token-test.ps1
#
# 测试用的 Gate 数据放在临时目录，结束后删除；只监听 127.0.0.1。客户端日志会写到 %APPDATA%\Yunway\logs。
# 注意：本文件必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取。
param(
    [string]$Gate = (Join-Path $PSScriptRoot 'yunway-gate.exe'),
    [string]$ClientBin = (Join-Path $PSScriptRoot '..\..\Yunway.Client\bin\Release'),
    [int]$ApiPort = 18443,
    [int]$ProxyPort = 23389,
    [int]$WinPort = 33389
)
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$ErrorActionPreference = 'Stop'

if (-not (Test-Path $Gate)) { throw "找不到 Gate：$Gate（见脚本开头的准备步骤）" }
if (-not (Test-Path (Join-Path $ClientBin 'Yunway.exe'))) { throw "找不到客户端 Release 版：$ClientBin\Yunway.exe（先运行 client\build.ps1）" }
$csc = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio\2022\BuildTools\MSBuild\Current\Bin\Roslyn\csc.exe'
if (-not (Test-Path $csc)) {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio\Installer\vswhere.exe'
    $csc = & $vswhere -latest -products * -find 'MSBuild\**\Bin\Roslyn\csc.exe' | Select-Object -First 1
}
if (-not $csc) { throw '找不到 csc.exe，请安装 Visual Studio 2022 或 Build Tools 2022' }

$work = Join-Path $env:TEMP ('yunway-rdptest-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory $work | Out-Null
$sniff = $null; $serve = $null
try {
    Set-Location $work
    # 测试用的随机密码（满足 Gate 的复杂度要求），只用于这个临时 Gate
    $userPass = [guid]::NewGuid().ToString('N').Substring(0, 16) + 'Aa1!'
    $winPass = [guid]::NewGuid().ToString('N').Substring(0, 16) + 'Bb2!'
    # 后面接的"Windows"是 sniff，它不回复协商结果、也没有证书，所以关掉 Gate 的证书比对和 NLA 要求。
    $esc = $work.Replace('\', '\\')
    @"
{
  "data_dir": "$esc\\data",
  "master_key_file": "$esc\\master.key",
  "api": {"listen": "127.0.0.1:$ApiPort"},
  "proxy": {"listen": "127.0.0.1:$ProxyPort", "public_host": "127.0.0.1", "public_port": $ProxyPort},
  "security": {"pubkey_policy": "off", "require_nla": false}
}
"@ | Set-Content -Encoding ASCII config.json
    $env:YUNWAY_CONFIG = Join-Path $work 'config.json'
    & $Gate init | Out-Null
    & $Gate user add -username alice -display 测试用户 -password $userPass | Out-Null
    & $Gate server add -name win1 -group 测试 -address "127.0.0.1:$WinPort" | Out-Null
    & $Gate cred set -server win1 -win-user 'TEST\yunway' -win-password $winPass | Out-Null
    & $Gate grant add -user alice -server win1 | Out-Null

    # 编译测试程序：引用客户端的 Yunway.exe 和控件互操作程序集
    foreach ($f in 'Yunway.exe', 'AxInterop.MSTSCLib.dll', 'Interop.MSTSCLib.dll') { Copy-Item (Join-Path $ClientBin $f) $work }
    & $csc /nologo /target:exe /out:rdptest.exe /r:Yunway.exe /r:AxInterop.MSTSCLib.dll /r:Interop.MSTSCLib.dll `
        /r:System.Windows.Forms.dll /r:System.Drawing.dll /r:System.Net.Http.dll (Join-Path $PSScriptRoot 'rdptest.cs')
    if ($LASTEXITCODE -ne 0) { throw '测试程序编译失败' }

    $sniff = Start-Process $Gate -ArgumentList 'sniff', '-listen', "127.0.0.1:$WinPort", '-count', '0' `
        -RedirectStandardOutput sniff.out -RedirectStandardError sniff.err -PassThru -WindowStyle Hidden
    $serve = Start-Process $Gate -ArgumentList 'serve' -RedirectStandardOutput gate.out -RedirectStandardError gate.err -PassThru -WindowStyle Hidden
    $up = $false
    for ($i = 0; $i -lt 50 -and -not $up; $i++) {
        try { Invoke-WebRequest -UseBasicParsing "http://127.0.0.1:$ApiPort/healthz" | Out-Null; $up = $true } catch { Start-Sleep -Milliseconds 200 }
    }
    if (-not $up) { Get-Content gate.err; throw 'Gate 没有启动（端口可能被占用，可以用 -ApiPort 等参数换端口）' }

    '== rdptest：真实 RdpTab 经 Gate 发起连接'
    $ErrorActionPreference = 'Continue'
    & (Join-Path $work 'rdptest.exe') "http://127.0.0.1:$ApiPort" alice $userPass 2>&1 | ForEach-Object { "  $_" }
    $rc = $LASTEXITCODE
    Start-Sleep -Seconds 1
} finally {
    foreach ($p in $serve, $sniff) { if ($p) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } }
}

$sniffOut = Get-Content (Join-Path $work 'sniff.out') -Encoding UTF8
$gateLog = Get-Content (Join-Path $work 'gate.err'), (Join-Path $work 'gate.out') -Encoding UTF8 -ErrorAction SilentlyContinue
'== 假 Windows（sniff）收到的第一个包'
$sniffOut | Where-Object { $_ -match '路由行|识别到|RDP_NEG_REQ|包长度|失败|没有' } | ForEach-Object { "  $_" }
'== Gate 日志'
$gateLog | Where-Object { $_ -match '会话|拒绝|连接 Windows' } | ForEach-Object { "  $_" }

$fail = 0
function Check($ok, $msg) { if ($ok) { "  通过  $msg" } else { "  失败  $msg"; $script:fail++ } }
'== 结果'
Check ($rc -eq 0) 'rdptest 得到了连接结果（没有超时或异常）'
Check ([bool]($sniffOut -match '识别到云栈令牌: yw1\.')) '控件发出的路由令牌格式正确（yw1. 开头，以 \r\n 结尾）'
Check ([bool]($gateLog -match '会话开始')) 'Gate 校验令牌通过，并把连接转发到了目标'
Check ([bool]($gateLog -match '会话开始.*tls=true')) '控件经客户端的本机 TLS 转发连接 Gate（外层 TLS）'
Set-Location $PSScriptRoot
Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
if ($fail -eq 0) { '全部通过'; exit 0 } else { "$fail 项失败"; exit 1 }
