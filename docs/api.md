# 接口说明

所有接口都是 JSON。出错时返回 `{"error": "代码", "message": "说明"}`。

## 客户端接口

需要登录的接口在请求头带 `Authorization: Bearer <access_token>`。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/login` | 新登录，无需 Bearer；成功后取代该账号之前的客户端会话 |
| GET | `/api/v1/session` | 用当前 Bearer 查状态；`200 {}`，或 `401 session_replaced` / `401 session_expired` |
| POST | `/api/v1/session/reauth` | 使用已有 Bearer（允许自然过期）和与登录相同的 JSON 复验当前会话；不会接管其他会话 |
| POST | `/api/v1/logout` | 退出（只记审计，客户端丢弃令牌即可） |
| GET | `/api/v1/me` | 当前用户 |
| GET | `/api/v1/servers` | 有权限的服务器：`{"servers":[{"id","name","host","group","description","has_credential","credential_version","credential_id","other_connected_users"}],"client":{"latest_version","download_url"}}`。此处的 `host` 是后台录入的 Windows 服务器 IP 或主机名，不含 RDP 端口。 |
| GET | `/api/v1/servers/{id}/credential` | Windows 账号：`{"credential_id","username","password","version"}`（每次调用写审计） |
| POST | `/api/v1/servers/{id}/connect` | 领连接令牌：`{"host","port","token","expires_in","tls_sha256"}`。签发前 Gate 先核对 Windows 的身份（见下面"服务器身份"） |
| GET | `/api/v1/version` | 客户端最新版本（不需要登录） |
| GET | `/healthz` | 健康检查，返回 ok |

`other_connected_users` 列出当前通过 Gate 连接这台服务器的其他云栈用户的显示名，无显示名时使用用户名。同一账号的多条连接只列一次。Gate 按请求者当前的单台或分组授权返回服务器。空数组表示没有其他连接者，`null` 表示 Gate 暂时无法取得完整名单。

登录和复验请求为 `{"username":"…","password":"…","totp_code":"…"}`；仅在已启用 TOTP 时需要 `totp_code`。成功均为 `200`，返回 `{"access_token":"…","expires_at":"…","user":{"id":"…","username":"…","display_name":"…","totp_enabled":false}}`，`expires_at` 是 RFC 3339 时间。复验用户名必须与 Bearer 所属账号相同。错误包括 `400 bad_request`、`401 invalid_credentials`、`401 totp_required`、`401 totp_invalid`（也包括同一账号跨 Gate 或跨客户端/管理控制台重用同一个验证码时间窗）、`403 disabled`、`429 locked`（`Retry-After` 为等待秒数）。

客户端 Bearer 接口还使用 `401 session_replaced`（被更新的客户端登录取代，即使旧 Bearer 此时也已过期）、`401 session_expired`（当前 Bearer 自然过期）和 `401 session_revoked`（Bearer 缺失、无效或已撤销，需主动重新登录）。复验时自然过期本身不会导致失败；成功后续签 Bearer、保留同一客户端会话及其 RDP 连接。同一会话中此前签发的 Bearer 仍遵循其各自的有效期。遇到 `session_replaced` 不要自动改用 `/login`，因为 `/login` 是主动接管。无法核对共享状态时返回 `500 internal`，不使用过时快照放行。

这三个代码只返回给在请求头里带 `X-Yunway-Session-Errors: 1` 的客户端（0.3.1 起）。不带这个请求头的旧客户端只认 `unauthorized`，收到别的代码不会回到登录界面，所以 Gate 对它们统一返回 `401 unauthorized`。

新登录仅在密码和所需的 TOTP 校验成功后提交。会话按账号区分（同一 NAT 也生效）；所有 Gate 实例共享会话状态。旧客户端 Bearer 和尚未使用的 API 连接令牌立即失效，正常通信的旧 Gate（包括正在排空的进程）同步关闭被替换会话的代理连接。不调用 Windows 注销，也不影响其他账号、管理员 Web 登录或运维 CLI 独立签发的测试令牌。若 IPC 通知失败，本次登录不返回成功或签发给客户端新的 Bearer，已提交的会话代次不回滚，客户端应稍后重新登录。进程在提交后崩溃或通知失败时，仍可运行的旧 Gate 在约一秒一次的共享状态核对中补断；完全卡死的进程不能保证立即关断。客户端 `/logout` 仍只记录审计。

其他错误代码：`not_found`（服务器不存在或没有权限）、`no_credential`（没有配置 Windows 账号）、`kicked`（被管理员断开，暂时不能重连）。

领连接令牌时还可能返回：`pubkey_mismatch`（409，Windows 证书和记录的不一致）、`nla_required`（409，Windows 没有开启网络级身份验证）、`server_unreachable`（502，Gate 连不上这台 Windows，客户端自动重连时会继续重试）。

## 连接令牌

格式为 `yw1.` + base64url；客户端须把它当作不透明字符串。API 签发的令牌包含客户端会话和账号令牌代次（总长 87 个字符），运维 CLI 的独立令牌总长 71 个字符。两者都使用截断到 16 字节的 HMAC-SHA256。

客户端把令牌放进 RDP 的 `loadbalanceinfo`，代理从 X.224 连接请求的路由令牌里读出，校验签名、有效期、客户端 IP、会话（API 令牌）和一次性使用后，再连接对应的 Windows。

### 升级与回退

不要混跑旧版和新版 Gate（包括旧版服务的排空进程及可能写入同一数据目录的旧版运维 CLI）。旧版不检查客户端会话，不会响应接管通知；旧版写入状态文件还可能丢掉新版会话字段。在开放新版 HTTP/RDP 流量前停止或完全排空旧进程；仍由旧进程持有的 RDP 连接需随旧进程关闭，不会自动迁移。升级前的客户端 Bearer 不可复验，需重新登录；升级前签发的连接令牌需重新领取。已有管理员 Web 会话的格式不变。不要把旧状态备份直接覆盖到运行中的 Gate；回滚状态可能恢复历史的认证状态，恢复上线前应撤销受影响账号会话并关闭旧代理连接。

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

请求头带 `Authorization: Agent <改密代理密钥>`。密钥无效时返回 401；同一来源 IP 的审计（`agent.auth`）立即记第一次，5 分钟内的其余次数汇总成一条。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/agent/v1/tasks` | 待执行的任务：`{"tasks":[{"credential_id","username","password","version"}]}` |
| POST | `/agent/v1/tasks/{credential_id}/result` | 回报结果：`{"version","ok","error"}` |
