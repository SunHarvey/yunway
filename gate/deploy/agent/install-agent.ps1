# 安装云栈改密代理（以管理员身份在 Windows 服务器上运行）
#
# 用法：
#   .\install-agent.ps1 -GateUrl https://gate.example.com -AgentKey <控制台生成的密钥>
# 卸载：
#   .\install-agent.ps1 -Uninstall

param(
    [string]$GateUrl,
    [string]$AgentKey,
    [switch]$SkipCertCheck,
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"
$BaseDir = "C:\ProgramData\Yunway"
$TaskName = "YunwayAgent"

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "请以管理员身份运行"
}

if ($Uninstall) {
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
    Remove-Item (Join-Path $BaseDir "agent.json") -Force -ErrorAction SilentlyContinue
    Remove-Item (Join-Path $BaseDir "yunway-agent.ps1") -Force -ErrorAction SilentlyContinue
    Write-Host "已卸载云栈改密代理。"
    exit 0
}

if (-not $GateUrl -or -not $AgentKey) { throw "请提供 -GateUrl 和 -AgentKey" }

# 1. 创建目录，只允许 SYSTEM 和管理员访问（配置文件里有改密代理密钥）
New-Item -ItemType Directory -Path $BaseDir -Force | Out-Null
$acl = New-Object Security.AccessControl.DirectorySecurity
$acl.SetAccessRuleProtection($true, $false)
foreach ($id in @("NT AUTHORITY\SYSTEM", "BUILTIN\Administrators")) {
    $rule = New-Object Security.AccessControl.FileSystemAccessRule($id, "FullControl", "ContainerInherit,ObjectInherit", "None", "Allow")
    $acl.AddAccessRule($rule)
}
Set-Acl -Path $BaseDir -AclObject $acl

# 2. 复制脚本、写配置
Copy-Item (Join-Path $PSScriptRoot "yunway-agent.ps1") (Join-Path $BaseDir "yunway-agent.ps1") -Force
$config = @{ gate_url = $GateUrl.TrimEnd("/"); agent_key = $AgentKey; skip_cert_check = [bool]$SkipCertCheck } | ConvertTo-Json
[IO.File]::WriteAllText((Join-Path $BaseDir "agent.json"), $config, (New-Object Text.UTF8Encoding($false)))

# 3. 注册计划任务：以 SYSTEM 身份每 5 分钟运行一次
$action = New-ScheduledTaskAction -Execute "powershell.exe" `
    -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File `"$BaseDir\yunway-agent.ps1`""
$trigger = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) `
    -RepetitionInterval (New-TimeSpan -Minutes 5) -RepetitionDuration (New-TimeSpan -Days 3650)
$taskPrincipal = New-ScheduledTaskPrincipal -UserId "SYSTEM" -LogonType ServiceAccount -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Minutes 3) -MultipleInstances IgnoreNew `
    -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $taskPrincipal `
    -Settings $settings -Description "云栈改密代理：定期从云栈·关拉取改密任务" -Force | Out-Null

# 4. 立即运行一次，检查能否连上 Gate
Start-ScheduledTask -TaskName $TaskName
Start-Sleep -Seconds 8
$info = Get-ScheduledTaskInfo -TaskName $TaskName
Write-Host "已安装云栈改密代理。最近一次运行结果代码: $($info.LastTaskResult)（0 表示成功）"
Write-Host "日志: $BaseDir\agent.log；控制台的服务器页面会显示改密代理最近联系时间。"
