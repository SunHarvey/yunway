# 运维手册

## 日常查看

- **控制台首页**：在线会话、安全检查结果、进行中的自动改密、最近操作。
- **日志**：`journalctl -u yunway-gate@a -f`。
- **安全检查**：`sudo -u yunway yunway-gate check -config /etc/yunway/config.json`。

### 查看建连与流量

Gate 每 10 秒以 INFO 等级写一条 `gate_performance`。平滑升级时两个实例分别记录各自承载的会话。查看最近 10 分钟的采样：

```bash
journalctl -u 'yunway-gate@*' --since '10 minutes ago' -g gate_performance
```

| 字段 | 含义 |
|---|---|
| `window_ms` | 此次采样的实际时长。进程正常退出时还会记录最后一段。 |
| `online_sessions`、`pending_connections` | 采样时本进程的在线桌面数、已接收且仍在建连的连接数。 |
| `client_to_windows_bps`、`windows_to_client_bps` | 本窗口进入双向转发阶段后成功写出的 RDP 数据速率，单位 bit/s。除以 1,000,000 得到 Mbps。远端画面对应第二项；与云监控公网出带宽对照时，需考虑外层 TLS、TCP/IP 和其他进程流量。 |
| `tokens_issued`、`issue_avg_ms`、`issue_max_ms` | 窗口内成功签发的令牌数，以及从进入连接申请接口到签发成功的平均、最长耗时。签发数为零时两个耗时为零。 |
| `failures.*` | 窗口内各阶段失败次数，只显示非零项。`api_` 表示申请令牌，例如 `api_auth`、`api_windows_identity`；`proxy_` 表示代理入口和转发建连，例如 `proxy_accept`、`proxy_tls_handshake_failed`、`proxy_dial_failed`。 |

客户端报告 TCP 端口超时时，连接请求可能尚未到达 Gate 应用。请将故障时间与系统监听队列、云网络监控对照。Gate 到 Windows 的单次拨号和协商耗时继续记录在会话日志的 `windows_dial_ms` 和 `windows_negotiation_ms`。

## 备份与恢复

需要备份两样东西：

| 内容 | 位置 | 说明 |
|---|---|---|
| 主密钥 | `/etc/yunway/master.key` | 只需备份一次，**离线保存**，不要和数据备份放在一起 |
| 状态文件 | `/var/lib/yunway/state.json` | 服务每天自动备份到 `/var/lib/yunway/backups/`，保留 `backup.keep_days` 天 |

建议把 `/var/lib/yunway/backups/` 定期同步到其他位置（例如 OSS）。手动备份：

```bash
sudo -u yunway yunway-gate backup -config /etc/yunway/config.json -out /tmp/yunway-state.json
```

恢复：停止服务，把备份文件复制为 `/var/lib/yunway/state.json`（属主 yunway，权限 600），确认 `/etc/yunway/master.key` 是原来的主密钥，再启动服务。

## 首次迁移共享 Windows 账号

从状态文件版本 1 升级时，安排一次 Gate 维护窗口，先在旧控制台确认改密任务已结束。停止所有旧 Gate（包括会重新拉起旧程序的服务），并停止使用旧版命令行。用旧版 `yunway-gate backup` 备份 `state.json`，保留原主密钥。随后使用新版二进制执行：

```bash
sudo -u yunway /opt/yunway/b/yunway-gate migrate -config /etc/yunway/config.json
```

迁移将相同服务器、相同 Windows 账号的用户分配合并，保留凭据 ID 和对应密文。重复账号的密码不一致或存在待确认的改密时，命令会指出冲突并保留原文件。用旧版核对 Windows 实际密码，处理冲突后再迁移。成功后启动新版 Gate，并将命令行路径切到新版。若需退回旧版，先停新版，再恢复迁移前的备份；如果 Windows 在此期间改过密码，恢复后需核对实际密码。新安装直接使用版本 2。

## 平滑升级

使用共享账号格式和会话控制协议的 Gate 版本之间支持平滑升级。两个进程使用同一台主机、运行用户、主密钥和本地数据目录，同时监听同一端口。旧 Gate 收到停止信号后排空会话，超过 `shutdown_grace`（默认 30 分钟）会强制结束剩余连接。控制台可查看并断开两个进程的会话。

```bash
# 当前运行的是 a，新版本放到 b
install -m 755 yunway-gate /opt/yunway/b/yunway-gate
systemctl start yunway-gate@b      # 新进程开始接受新连接
systemctl stop yunway-gate@a       # 旧进程不再接受新连接，等会话结束后退出（命令会等到退出为止）
systemctl disable yunway-gate@a && systemctl enable yunway-gate@b
ln -sf /opt/yunway/b/yunway-gate /usr/local/bin/yunway-gate
```

数据目录里的 `connections.json` 保存尚未过期的令牌消费记录及禁连期限，`control/` 保存各 Gate 的本地控制套接字。进程启动、排空和重启期间应保留这些运行数据。

下次升级把 a 和 b 反过来。如果不在意断开会话，直接替换文件后 `systemctl restart yunway-gate@a` 也可以（客户端会自动重连）。

## 告警

配置 `alert.webhook_url` 后，以下情况会发送到钉钉或企业微信群：

- 登录失败次数在 `alert.window` 内超过 `alert.login_failure_threshold`
- 代理拒绝连接（令牌无效、重复使用等）次数超过 `alert.token_reject_threshold`
- 服务器远程桌面证书公钥与记录不一致（可能有人冒充这台服务器，或服务器重装了系统）。同一台服务器在 `alert.window` 内只发一次
- 自动改密多次失败

## 常见操作

| 场景 | 做法 |
|---|---|
| 员工离职 | 控制台 → 用户 → 勾选"禁用"并保存：立即断开其所有会话，客户端登录失效。取消禁用后可以马上重新登录和连接 |
| 怀疑账号泄露 | 用户页面"强制下线" + 重置密码 + 重新生成二次验证密钥 |
| 断开某个会话 | 控制台 → 会话 → 强制断开（10 分钟内该用户不能重连这台服务器） |
| 修改 Windows 密码 | 服务器页面重新保存账号，或"立即改密"。客户端下次连接自动用新密码 |
| 服务器重装系统、换了远程桌面证书 | 先按下面"核对服务器证书指纹"确认新指纹，再在服务器页面"重置指纹"（或 `server edit -pubkey 新指纹`） |
| 账号被锁定 | 同一账号连续输错 5 次（`security.login_max_failures`），或同一来源 IP 各账号合计输错 30 次（`security.login_max_failures_per_ip`），锁定 15 分钟（`security.login_lockout`）。IP 的上限更宽松，因为办公室里多人共用一个出口 IP。账号和来源 IP 的计数保存在 `data_dir/login-limits.json`；新版本 Gate 之间共享锁定，重启后继续计时。首次升级时旧进程已有的内存计数无法迁移 |

## 核对服务器证书指纹

每次有人连接前，Gate 都会自己连一次 Windows，取远程桌面证书的公钥指纹，和第一次记录的比对；不一致时拒绝连接、写审计（`pubkey.mismatch`）并告警。第一次是自动记录的（TOFU），如果担心第一次就连到了冒充的服务器，或者收到不一致的告警后要确认新指纹，可以两边各算一次对照：

在 Gate 上：

```bash
sudo -u yunway yunway-gate server probe -config /etc/yunway/config.json -name 生产-Web01
```

在那台 Windows 上（管理员 PowerShell）：

```powershell
$hash = (Get-CimInstance -Namespace root\cimv2\TerminalServices -ClassName Win32_TSGeneralSetting -Filter "TerminalName='RDP-tcp'").SSLCertificateSHA1Hash
$cert = Get-ChildItem 'Cert:\LocalMachine\Remote Desktop', 'Cert:\LocalMachine\My' | Where-Object Thumbprint -eq $hash | Select-Object -First 1
-join ([Security.Cryptography.SHA256]::Create().ComputeHash($cert.PublicKey.EncodedKeyValue.RawData) | ForEach-Object { $_.ToString('x2') })
```

两边一致说明 Gate 连到的就是这台 Windows。确认后用 `yunway-gate server edit -name 生产-Web01 -pubkey 指纹` 记录，或在控制台"重置指纹"让下一次连接自动记录。

指纹算的是证书里的公钥，不是整张证书：Windows 自签名的远程桌面证书大约半年自动续期一次，续期通常沿用原来的密钥，指纹不变。如果续期后真的变了（会收到告警），按上面核对后更新即可。

这个核对发生在发连接令牌之前，和真正的远程桌面连接不是同一条 TCP 连接，所以挡不住"只放过 Gate 的核对、专门拦截真实会话"的中间人。这一段还有第二道保护：Gate 要求 Windows 使用网络级身份验证（`security.require_nla`），NLA 会把登录过程和 Windows 的证书公钥绑定，冒充者拿不到 Windows 密码。Gate 到 Windows 之间能走内网就走内网；只能走公网的服务器，3389 一定要只放行 Gate 的公网出口 IP，并且不能关闭 NLA。

## 安全检查清单

- [ ] 所有 Windows 服务器的 3389 只允许 Gate 访问（同一个 VPC 的放行 Gate 内网 IP，走公网的放行 Gate 公网出口 IP），并开启了网络级身份验证（NLA）
- [ ] `proxy.allow_plain_rdp` 为 false（只在测试时临时打开）
- [ ] `admin.allowed_cidrs` 只包含办公网络
- [ ] 所有管理员已开启二次验证，建议使用者也开启
- [ ] 主密钥已离线备份，`master.key` 权限为 600
- [ ] HTTPS 证书有效，且会自动续期
- [ ] 配置了告警 webhook
- [ ] 状态文件备份同步到了其他位置
- [ ] `yunway-gate check` 没有"失败"项

## 故障排查

| 现象 | 排查 |
|---|---|
| 客户端连不上 Gate | 安全组是否放行 443；证书是否有效；`curl https://gate.example.com/healthz` 应返回 ok |
| 能登录但连不上服务器 | 安全组是否放行 13389；Gate 日志里有没有"拒绝连接"或"连接 Windows 失败"；Windows 的 3389 是否放行了 Gate（走内网的看 Gate 内网 IP，走公网的看 Gate 公网出口 IP） |
| 日志显示 `no_token` | 客户端没有带令牌，可能是直接用 mstsc 连了代理端口 |
| 日志显示 `plain_rdp_disabled` | 有人不加外层 TLS 直接用 RDP 连代理端口（mstsc 或扫描）。云栈客户端不会这样连，旧版客户端需要升级 |
| 日志显示 `nla_required` / 客户端提示"没有开启网络级身份验证" | 在 Windows 的"系统属性 → 远程"里勾选"仅允许运行使用网络级别身份验证的远程桌面的计算机连接"。确实不能开启时可以把 `security.require_nla` 设为 false（不推荐） |
| 客户端提示"证书和以前记录的不一致" | 见上面"核对服务器证书指纹" |
| 客户端提示"Gate 连不上服务器" | Gate 领令牌前要先连一次 Windows：检查 Windows 是否开机、3389 是否放行了 Gate 的内网或公网出口 IP、远程桌面服务是否开启；`server probe` 可以直接看到错误 |
| 客户端提示"Gate 代理端口出示的证书和 Gate 接口给出的不一致" | 使用者和 Gate 之间有设备在拦截 TLS（例如公司或酒店的上网行为管理）。换个网络试试；如果只是刚替换了代理证书，重试一次即可 |
| 日志显示 `令牌与客户端 IP 不匹配` | 使用者的网络出口 IP 会变（多出口 NAT）。可以把 `proxy.skip_client_ip_check` 设为 true |
| 日志显示 `令牌已过期` | 客户端领令牌后超过 60 秒才连接，检查网络延迟或调大 `security.conn_token_ttl` |
