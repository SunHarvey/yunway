# 部署云栈·关（服务端）

云栈·关是一个 Go 程序（`yunway-gate`），只用 Go 标准库，编译后是单个文件。它同时提供：

| 功能 | 默认端口 | 说明 |
|---|---|---|
| RDP 代理 | 13389 | 云栈客户端经这里连接 Windows |
| HTTPS | 443 | 客户端接口、管理控制台（`/admin/`）、改密代理接口 |

部署前请先完成 [环境准备](setup.md)。

## 1. 编译

在 Mac 或 Linux 上：

```bash
cd gate
go test ./...
GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o yunway-gate ./cmd/yunway-gate
```

## 2. 安装

以下命令在 Gate 服务器上以 root 执行。

```bash
# 运行用户和目录
useradd --system --home /var/lib/yunway --shell /usr/sbin/nologin yunway
mkdir -p /opt/yunway/a /etc/yunway/tls /var/lib/yunway
install -m 755 yunway-gate /opt/yunway/a/yunway-gate
ln -sf /opt/yunway/a/yunway-gate /usr/local/bin/yunway-gate

# 证书（换成你的证书文件）
cp fullchain.pem privkey.pem /etc/yunway/tls/

# 生成配置、主密钥和第一个管理员
yunway-gate init -config /etc/yunway/config.json -public-host gate.example.com
```

`init` 会输出管理员的初始密码，**以及主密钥的位置。请立即把主密钥 `/etc/yunway/master.key` 离线备份**：所有 Windows 密码都用它加密，丢失后无法解密。

设置权限（服务以 yunway 用户运行，需要能读配置、证书和主密钥）：

```bash
chown -R root:yunway /etc/yunway && chmod 750 /etc/yunway /etc/yunway/tls
chmod 640 /etc/yunway/config.json /etc/yunway/tls/*
chown yunway:yunway /etc/yunway/master.key && chmod 600 /etc/yunway/master.key
chown -R yunway:yunway /var/lib/yunway && chmod 700 /var/lib/yunway
```

## 3. 修改配置

编辑 `/etc/yunway/config.json`，至少确认以下几项：

| 配置项 | 说明 |
|---|---|
| `proxy.public_host` | 返回给客户端的代理地址，填 Gate 的域名 |
| `proxy.public_port` | 代理端口，与 `proxy.listen` 一致 |
| `api.tls_cert` / `api.tls_key` | 证书路径 |
| `admin.allowed_cidrs` | 允许访问控制台的来源网段，例如 `["203.0.113.10/32"]`。**强烈建议只填办公网络** |
| `alert.webhook_url` | 钉钉或企业微信群机器人地址（可选）。钉钉机器人安全设置选"自定义关键词"，关键词填"云栈" |
| `rotation.interval` | 自动改密周期，例如 `"720h"`（30 天），`"0s"` 表示不自动改密 |

完整配置项和默认值见 `gate/deploy/config.example.json`，说明见 `gate/internal/config/config.go`。时长写成 `"60s"`、`"12h"` 这样的格式。

改完运行检查：

```bash
sudo -u yunway yunway-gate check -config /etc/yunway/config.json
```

## 4. 启动

```bash
cp gate/deploy/yunway-gate@.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now yunway-gate@a
journalctl -u yunway-gate@a -f
```

看到 `云栈·关已启动` 即成功。浏览器打开 `https://gate.example.com/admin/`，用 `init` 输出的管理员账号登录。

## 5. 第一次使用

1. 在控制台点自己的名字，**修改密码并开启二次验证**。
2. **服务器** → 添加服务器（名称、分组、内网地址），然后在服务器页面设置 Windows 账号。
3. **用户** → 新建使用者，在用户页面勾选可以访问的分组或服务器。
4. 把 Windows 服务器安全组里的 3389 改成只允许 Gate 的内网 IP。
5. 把云栈客户端（见 [客户端说明](client.md)）发给使用者，服务器地址填 `https://gate.example.com`。

## 命令行管理

所有管理操作也可以用命令行完成（直接修改状态文件，服务运行时也可以用）：

```bash
yunway-gate user add -username alice -display 张三          # 不写 -password 会自动生成
yunway-gate server add -name 生产-Web01 -group 生产 -address 172.16.0.10
yunway-gate cred set -server 生产-Web01 -win-user administrator -win-password -   # - 表示从标准输入读取
yunway-gate grant add -user alice -group 生产
yunway-gate user totp -username alice                       # 开启二次验证，输出密钥
yunway-gate token issue -user alice -server 生产-Web01      # 签发测试令牌，输出可直接用 mstsc 打开的 .rdp 内容
yunway-gate help
```

命令行工具需要能读写状态文件，请用 `sudo -u yunway yunway-gate ...` 运行，或者设置环境变量 `YUNWAY_CONFIG=/etc/yunway/config.json`。

## 数据文件

| 路径 | 内容 |
|---|---|
| `/var/lib/yunway/state.json` | 用户、服务器、加密后的 Windows 密码、授权 |
| `/var/lib/yunway/audit/日期.jsonl` | 审计日志（每行一条） |
| `/var/lib/yunway/sessions/日期.jsonl` | 会话记录 |
| `/var/lib/yunway/backups/` | 每日自动备份的状态文件 |
| `/etc/yunway/master.key` | 主密钥 |
