# 自动改密

云栈可以定期自动修改 Windows 服务器上的账号密码。使用者从来不知道密码，即使密码泄露，过一段时间也会失效。

## 工作方式

每台 Windows 上安装一个"改密代理"（PowerShell 脚本 + 计划任务，以 SYSTEM 身份每 5 分钟运行一次）：

1. 到期（或管理员点"立即改密"）时，Gate 生成新的随机密码，进入"进行中"状态。此时客户端仍然使用旧密码。
2. 改密代理拉取任务，修改本机账号的密码，顺便解除账号锁定。
3. 改密代理回报成功后，Gate 才启用新密码、版本号加一。客户端下次连接时自动获取新密码。

如果改密代理改完密码但回报失败，下次运行会拿到同一个任务，重复设置同一个密码再回报，所以两边的密码不会对不上。连续失败达到 `rotation.max_attempts` 次会发送告警，任务保留、继续重试。

只支持本机账号，不支持域账号。

## 安装

1. 控制台 → 服务器 → 自动改密 → **生成改密代理密钥**。密钥只显示一次。
2. 把 `gate/deploy/agent/` 目录下的两个脚本复制到 Windows 服务器上（同一个文件夹）。
3. 以管理员身份打开 PowerShell：

   ```powershell
   Set-ExecutionPolicy -Scope Process Bypass
   .\install-agent.ps1 -GateUrl https://gate.example.com -AgentKey <刚才的密钥>
   ```

   如果 Windows 只能通过内网 IP 访问 Gate，`-GateUrl` 填 `https://Gate内网IP`，并加上 `-SkipCertCheck`（证书名称对不上时跳过校验，只应在内网使用）。

4. 控制台的服务器页面会显示改密代理的"最近联系"时间，说明安装成功。

安装后的文件都在 `C:\ProgramData\Yunway\`（只有 SYSTEM 和管理员可以访问），日志是 `agent.log`。

卸载：`.\install-agent.ps1 -Uninstall`，然后在控制台点"移除"。

## 开启定期改密

在 Gate 配置里设置周期，例如每 30 天：

```json
"rotation": { "interval": "720h", "password_length": 20, "max_attempts": 5 }
```

重启服务生效。Gate 每 10 分钟检查一次，到期的账号自动改密。没有设置周期时，只能在控制台手动点"立即改密"。

## 注意

- Gate 的 443 端口要允许 Windows 服务器访问（同一个 VPC 内一般没问题）。
- 改密期间正在进行的远程桌面会话不受影响，只影响之后的新连接。
- 修改的是本机账号密码，如果有其他程序（计划任务、服务）以这个账号的密码运行，需要另行处理。建议给云栈单独建账号，不要用运行业务程序的账号。
