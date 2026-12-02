# 接口说明

所有接口都是 JSON。出错时返回 `{"error": "代码", "message": "说明"}`。

## 客户端接口

需要登录的接口在请求头带 `Authorization: Bearer <access_token>`。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/login` | 登录。请求 `{"username","password","totp_code"}`；返回 `{"access_token","expires_at","user"}` |
| POST | `/api/v1/logout` | 退出（只记审计，客户端丢弃令牌即可） |
| GET | `/api/v1/me` | 当前用户 |
| GET | `/api/v1/servers` | 有权限的服务器：`{"servers":[{"id","name","group","description","has_credential","credential_version","credential_id"}],"client":{"latest_version","download_url"}}` |
| GET | `/api/v1/servers/{id}/credential` | Windows 账号：`{"credential_id","username","password","version"}`（每次调用写审计） |
| POST | `/api/v1/servers/{id}/connect` | 领连接令牌：`{"host","port","token","expires_in","tls_sha256"}`。签发前 Gate 先核对 Windows 的身份（见下面"服务器身份"） |
| GET | `/api/v1/version` | 客户端最新版本（不需要登录） |
| GET | `/healthz` | 健康检查，返回 ok |

登录错误代码：`invalid_credentials`、`totp_required`（需要填二次验证码）、`totp_invalid`、`locked`（失败次数过多，响应头 `Retry-After` 为等待秒数）、`disabled`。

其他错误代码：`unauthorized`（登录失效）、`not_found`（服务器不存在或没有权限）、`no_credential`（没有配置 Windows 账号）、`kicked`（被管理员断开，暂时不能重连）。

领连接令牌时还可能返回：`pubkey_mismatch`（409，Windows 证书和记录的不一致）、`nla_required`（409，Windows 没有开启网络级身份验证）、`server_unreachable`（502，Gate 连不上这台 Windows，客户端自动重连时会继续重试）。

## 连接令牌

格式为 `yw1.` + base64url（50 字节：版本、标志、过期时间、用户 ID、服务器 ID、客户端 IP 标签、随机数、HMAC-SHA256 截断 16 字节），总长 71 个字符。

客户端把令牌放进 RDP 的 `loadbalanceinfo`，代理从 X.224 连接请求的路由令牌里读出，校验签名、有效期、客户端 IP 和一次性使用后，再连接对应的 Windows。

## 代理端口的外层 TLS

云栈客户端不直接用 RDP 连代理端口，而是先和代理端口做一次 TLS 握手，远程桌面的全部数据（包括带令牌的连接请求）都在这层 TLS 里：

```
远程桌面控件 ──RDP──▶ 客户端本机 127.0.0.1:随机端口 ══TLS══▶ Gate 代理端口 ──RDP──▶ Windows
```

- 客户端**不按证书链**校验代理证书，而是要求证书 DER 的 SHA-256 等于领令牌时返回的 `tls_sha256`。这个值经 HTTPS 接口拿到，所以代理证书可以是自签名的。
- 代理按第一个字节区分：`0x16` 是 TLS 握手，`0x03` 是普通 RDP。普通 RDP（例如 mstsc）默认拒绝，测试时可以打开 `proxy.allow_plain_rdp`。
- 证书默认由 Gate 首次启动时自动生成（`data_dir/proxy-tls.pem`），也可以用 `proxy.tls_cert` / `proxy.tls_key` 指定；文件被替换后自动重新加载。

## 服务器身份

`security.pubkey_policy` 为 `"tofu"`（默认）时，每次领连接令牌前 Gate 自己连一次 Windows：发送连接请求，读协商结果，做 TLS 握手取远程桌面证书，然后断开（不登录，不会在 Windows 上留下会话）。

- 指纹是证书公钥（SubjectPublicKeyInfo 里的 subjectPublicKey，也就是 CredSSP 绑定的那段）的 SHA-256。Windows 自签名证书到期续期时通常沿用原来的密钥，指纹不变。
- 第一次自动记录（审计 `pubkey.pin`），之后不一致就拒绝发令牌（审计 `pubkey.mismatch`，告警）。记录过证书的服务器突然不用 TLS 了，也按不一致处理。
- `security.require_nla` 为 `true`（默认）时，Windows 没有选用网络级身份验证（NLA）就拒绝：领令牌时返回 `nla_required`，代理转发时也会检查 Windows 回复的协商结果，没有 NLA 就断开。NLA（CredSSP）会把登录过程和 Windows 的证书公钥绑定，Gate 到 Windows 这一段即使有人冒充，也拿不到 Windows 密码。

## 改密代理接口

请求头带 `Authorization: Agent <改密代理密钥>`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/agent/v1/tasks` | 待执行的任务：`{"tasks":[{"credential_id","username","password","version"}]}` |
| POST | `/agent/v1/tasks/{credential_id}/result` | 回报结果：`{"version","ok","error"}` |
