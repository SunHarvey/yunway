# 云栈改密代理（运行在每台 Windows 服务器上）
#
# 由计划任务以 SYSTEM 身份每 5 分钟运行一次：
#   1. 向云栈·关拉取这台服务器待执行的改密任务；
#   2. 修改本机 Windows 账号的密码；
#   3. 把结果回报给云栈·关，成功后新密码才会生效。
#
# 配置文件：C:\ProgramData\Yunway\agent.json
#   {
#     "gate_url": "https://gate.example.com",
#     "agent_key": "<控制台生成的改密代理密钥>",
#     "skip_cert_check": false
#   }
# 日志：C:\ProgramData\Yunway\agent.log
#
# 只支持本机账号（不支持域账号）。兼容 Windows PowerShell 5.1。

$ErrorActionPreference = "Stop"
$BaseDir = "C:\ProgramData\Yunway"
$ConfigPath = Join-Path $BaseDir "agent.json"
$LogPath = Join-Path $BaseDir "agent.log"

function Write-Log([string]$msg) {
    try {
        if ((Test-Path $LogPath) -and ((Get-Item $LogPath).Length -gt 1MB)) {
            Move-Item $LogPath "$LogPath.1" -Force
        }
        $line = (Get-Date -Format "yyyy-MM-dd HH:mm:ss") + "  " + $msg
        Add-Content -Path $LogPath -Value $line -Encoding UTF8
    } catch { }
}

function Set-LocalPassword([string]$username, [string]$password) {
    $name = $username
    if ($name.Contains("\")) {
        $parts = $name.Split("\", 2)
        if ($parts[0] -ne "." -and $parts[0] -ne $env:COMPUTERNAME) {
            throw "只支持本机账号，不支持域账号 $username"
        }
        $name = $parts[1]
    }
    $user = [ADSI]"WinNT://$env:COMPUTERNAME/$name,user"
    if (-not $user.Path -or -not $user.Name) { throw "本机不存在账号 $name" }
    $user.SetPassword($password)
    # 顺便解除锁定（比如之前被暴力破解锁住），新密码马上可以使用
    try {
        if ($user.psbase.InvokeGet("IsAccountLocked")) {
            $user.psbase.InvokeSet("IsAccountLocked", $false)
            $user.SetInfo()
        }
    } catch { }
}

try {
    if (-not (Test-Path $ConfigPath)) { throw "找不到配置文件 $ConfigPath" }
    $config = Get-Content $ConfigPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $gate = ([string]$config.gate_url).TrimEnd("/")
    $key = [string]$config.agent_key
    if (-not $gate -or -not $key) { throw "配置文件缺少 gate_url 或 agent_key" }

    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    if ($config.skip_cert_check -eq $true) {
        # 只在用内网 IP 访问 Gate、证书名称对不上时才使用
        [Net.ServicePointManager]::ServerCertificateValidationCallback = { $true }
    }
    $headers = @{ Authorization = "Agent $key"; "X-Yunway-Computer" = $env:COMPUTERNAME }

    $resp = Invoke-RestMethod -Method Get -Uri "$gate/agent/v1/tasks" -Headers $headers -TimeoutSec 30
    $tasks = @($resp.tasks)
    if ($tasks.Count -eq 0) { exit 0 }

    foreach ($t in $tasks) {
        $ok = $true
        $err = ""
        try {
            Set-LocalPassword -username $t.username -password $t.password
            Write-Log "已修改账号 $($t.username) 的密码（版本 $($t.version)）"
        } catch {
            $ok = $false
            $err = $_.Exception.Message
            Write-Log "修改账号 $($t.username) 的密码失败: $err"
        }
        $body = @{ version = [int]$t.version; ok = $ok; error = $err } | ConvertTo-Json -Compress
        # 回报失败时不要紧：下次运行会再次拿到同一个任务，重复设置同一个密码后再回报。
        Invoke-RestMethod -Method Post -Uri "$gate/agent/v1/tasks/$($t.credential_id)/result" -Headers $headers `
            -ContentType "application/json; charset=utf-8" -Body ([Text.Encoding]::UTF8.GetBytes($body)) -TimeoutSec 30 | Out-Null
    }
} catch {
    Write-Log "运行失败: $($_.Exception.Message)"
    exit 1
}
