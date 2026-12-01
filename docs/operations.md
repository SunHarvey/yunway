# 运维手册

## 日常查看

- **控制台首页**：在线会话、安全检查结果、进行中的自动改密、最近操作。
- **日志**：`journalctl -u yunway-gate@a -f`。
- **安全检查**：`sudo -u yunway yunway-gate check -config /etc/yunway/config.json`。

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

## 平滑升级

服务停止时会先停止接受新连接，等现有远程桌面会话结束（最长 `shutdown_grace`，默认 30 分钟）再退出。两个进程可以同时监听同一端口（SO_REUSEPORT），所以可以做到升级时不断开任何会话：

```bash
# 当前运行的是 a，新版本放到 b
install -m 755 yunway-gate /opt/yunway/b/yunway-gate
systemctl start yunway-gate@b      # 新进程开始接受新连接
systemctl stop yunway-gate@a       # 旧进程不再接受新连接，等会话结束后退出（命令会等到退出为止）
systemctl disable yunway-gate@a && systemctl enable yunway-gate@b
ln -sf /opt/yunway/b/yunway-gate /usr/local/bin/yunway-gate
```

下次升级把 a 和 b 反过来。如果不在意断开会话，直接替换文件后 `systemctl restart yunway-gate@a` 也可以（客户端会自动重连）。

## 告警

配置 `alert.webhook_url` 后，以下情况会发送到钉钉或企业微信群：

- 登录失败次数在 `alert.window` 内超过 `alert.login_failure_threshold`
- 代理拒绝连接（令牌无效、重复使用等）次数超过 `alert.token_reject_threshold`
- 服务器公钥指纹与记录不一致（可能存在中间人攻击，或服务器重装了系统）
- 自动改密多次失败

## 常见操作

| 场景 | 做法 |
|---|---|
| 员工离职 | 控制台 → 用户 → 勾选"禁用"并保存：立即断开其所有会话，客户端登录失效 |
| 怀疑账号泄露 | 用户页面"强制下线" + 重置密码 + 重新生成二次验证密钥 |
| 断开某个会话 | 控制台 → 会话 → 强制断开（10 分钟内该用户不能重连这台服务器） |
| 修改 Windows 密码 | 服务器页面重新保存账号，或"立即改密"。客户端下次连接自动用新密码 |
| 服务器重装系统 | 服务器页面"重置指纹" |
| 账号被锁定 | 登录失败过多会锁定 15 分钟（`security.login_lockout`），等待即可 |

## 安全检查清单

- [ ] 所有 Windows 服务器的 3389 只允许 Gate 内网 IP 访问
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
| 能登录但连不上服务器 | 安全组是否放行 13389；Gate 日志里有没有"拒绝连接"或"连接 Windows 失败"；Windows 的 3389 是否允许 Gate 内网 IP |
| 日志显示 `no_token` | 客户端没有带令牌，可能是直接用 mstsc 连了代理端口 |
| 日志显示 `令牌与客户端 IP 不匹配` | 使用者的网络出口 IP 会变（多出口 NAT）。可以把 `proxy.skip_client_ip_check` 设为 true |
| 日志显示 `令牌已过期` | 客户端领令牌后超过 60 秒才连接，检查网络延迟或调大 `security.conn_token_ttl` |
