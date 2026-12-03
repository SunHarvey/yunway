# 云栈 Yunway

云栈是一个轻量的 Windows 远程桌面访问系统。使用者登录云栈客户端后，能看到自己有权限的 Windows 服务器，双击即可连接，不需要输入 Windows 账号密码。所有连接都经过云栈·关（Gate）转发，Windows 服务器的 3389 端口只对 Gate 开放。

```
云栈客户端 ──HTTPS 443──▶ 云栈·关 ◀─┐  登录、服务器列表、领一次性令牌、取 Windows 账号
     │                                 │
     └──RDP + 令牌 13389──▶ 云栈·关 ──3389（同一 VPC 走内网，否则走公网）──▶ Windows 服务器
```

## 组成

| 目录 | 名称 | 说明 |
|---|---|---|
| `gate/` | 云栈·关 | 服务端，Go 编写（只用标准库）：RDP 代理 + 客户端接口 + 管理控制台 + 自动改密 |
| `client/` | 云栈 | Windows 客户端，C# WinForms + Windows 远程桌面控件，多标签 |
| `gate/deploy/agent/` | 改密代理 | 安装在 Windows 服务器上的 PowerShell 脚本，用于自动改密 |

## 主要功能

- 客户端登录（支持二次验证），只显示有权限的服务器，双击连接，自动填写 Windows 密码
- Windows 密码由控制台下发，客户端用 DPAPI 加密保存在本机，改密后自动同步
- 客户端到 Gate 有一层验证过的 TLS（按 Gate 接口给出的指纹校验）；代理不解密里面的远程桌面内容，资源消耗低；令牌一次性、60 秒有效、绑定客户端 IP
- 多标签、断线自动重连、后台标签闲置自动断开、电脑闲置自动锁定
- 每次连接前 Gate 核对 Windows 远程桌面证书的公钥指纹（首次自动记录，变了拒绝并告警），并要求网络级身份验证（NLA），防止服务器被冒充
- 管理控制台：用户、服务器、账号、授权、在线会话（可强制断开）、审计日志、安全检查
- 自动改密（两阶段确认）、每日备份、钉钉/企业微信告警、不断开会话的平滑升级

## 文档

| 文档 | 内容 |
|---|---|
| [开发计划](docs/ROADMAP.md) | 各阶段任务和当前状态 |
| [环境准备](docs/setup.md) | 阿里云、Windows 的准备工作，令牌格式验证 |
| [部署服务端](docs/deploy.md) | 安装、配置、启动云栈·关 |
| [客户端](docs/client.md) | 编译、使用、常见问题 |
| [管理后台设计稿](docs/design/admin-console/README.md) | 左侧导航、用户管理、Windows 服务器和访问授权的交互与验收 |
| [自动改密](docs/rotation.md) | 安装 Windows 改密代理 |
| [运维手册](docs/operations.md) | 备份恢复、平滑升级、告警、安全检查清单、故障排查 |
| [联调测试清单](docs/testing.md) | 在 Windows 上逐项验证 |
| [剩余工作](docs/todo.md) | 还没做完的验证和上线准备，以及做法 |
| [接口说明](docs/api.md) | 客户端和改密代理使用的接口 |

## 快速开始（本地试用服务端）

```bash
cd gate
go test ./...
go build -o yunway-gate ./cmd/yunway-gate

mkdir -p /tmp/yw && cat > /tmp/yw/config.json <<'JSON'
{
  "data_dir": "data",
  "master_key_file": "master.key",
  "api": {"listen": "127.0.0.1:8443"},
  "proxy": {"listen": "127.0.0.1:13389", "public_host": "127.0.0.1", "public_port": 13389}
}
JSON
export YUNWAY_CONFIG=/tmp/yw/config.json
./yunway-gate init          # 生成主密钥，创建管理员并输出初始密码
./yunway-gate serve         # 浏览器打开 http://127.0.0.1:8443/admin/
```

## 在 Mac 上检查客户端

客户端只能在 Windows 上正式编译，但可以先在 Mac 上做编译检查和接口联调（需要 Go 和 .NET SDK：`brew install go dotnet`），说明见 [客户端](docs/client.md)：

```bash
client/check/check.sh
```
