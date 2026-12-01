# 接口说明

所有接口都是 JSON。出错时返回 `{"error": "代码", "message": "说明"}`。

## 客户端接口

需要登录的接口在请求头带 `Authorization: Bearer <access_token>`。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/login` | 登录。请求 `{"username","password","totp_code"}`；返回 `{"access_token","expires_at","user"}` |
| POST | `/api/v1/logout` | 退出（只记审计，客户端丢弃令牌即可） |
| GET | `/api/v1/me` | 当前用户 |
| GET | `/api/v1/servers` | 有权限的服务器：`{"servers":[{"id","name","group","description","has_credential","credential_version","credential_id","pubkey_fingerprint"}],"pubkey_policy","client":{"latest_version","download_url"}}` |
| GET | `/api/v1/servers/{id}/credential` | Windows 账号：`{"credential_id","username","password","version"}`（每次调用写审计） |
| POST | `/api/v1/servers/{id}/connect` | 领连接令牌：`{"host","port","token","expires_in"}` |
| POST | `/api/v1/servers/{id}/pubkey` | 上报服务器公钥指纹 `{"fingerprint":"64位十六进制"}`；返回 `{"status":"pinned/match/mismatch/disabled"}` |
| GET | `/api/v1/version` | 客户端最新版本（不需要登录） |
| GET | `/healthz` | 健康检查，返回 ok |

登录错误代码：`invalid_credentials`、`totp_required`（需要填二次验证码）、`totp_invalid`、`locked`（失败次数过多，响应头 `Retry-After` 为等待秒数）、`disabled`。

其他错误代码：`unauthorized`（登录失效）、`not_found`（服务器不存在或没有权限）、`no_credential`（没有配置 Windows 账号）、`kicked`（被管理员断开，暂时不能重连）。

## 连接令牌

格式为 `yw1.` + base64url（50 字节：版本、标志、过期时间、用户 ID、服务器 ID、客户端 IP 标签、随机数、HMAC-SHA256 截断 16 字节），总长 71 个字符。

客户端把令牌放进 RDP 的 `loadbalanceinfo`，代理从 X.224 连接请求的路由令牌里读出，校验签名、有效期、客户端 IP 和一次性使用后，再连接对应的 Windows。

## 改密代理接口

请求头带 `Authorization: Agent <改密代理密钥>`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/agent/v1/tasks` | 待执行的任务：`{"tasks":[{"credential_id","username","password","version"}]}` |
| POST | `/agent/v1/tasks/{credential_id}/result` | 回报结果：`{"version","ok","error"}` |
