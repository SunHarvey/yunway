# Windows 联调测试清单

服务端已经有自动化测试（`cd gate && go test ./...`），覆盖令牌、代理转发（外层 TLS、拒绝明文、要求 NLA）、Windows 证书指纹核对、登录、接口、控制台、自动改密、平滑退出等。客户端和真实 Windows 的配合需要在 Windows 上测试，按下面的顺序进行，每一步通过再做下一步。

## 准备

- 一台 Gate（Linux，按 [部署说明](deploy.md) 安装）。
- 目标 Windows Server：至少一台和 Gate 在同一个 VPC（走内网，3389 只放行 Gate 内网 IP），最好再有一台走公网（3389 只放行 Gate 公网出口 IP），两种连接方式都测到。第 5 步要同时开多个标签，需要的服务器数量见第 5 步。
- 一台 Windows 10/11 开发机，装好 Visual Studio 2022。

## 第 1 步：令牌格式（M0）

按 [环境准备](setup.md) 第 4 节，用 `yunway-gate sniff` 和手写的 .rdp 确认能"识别到云栈令牌"。

- [ ] mstsc 发出的令牌能被识别

## 第 2 步：经代理连接（M1）

```bash
yunway-gate token issue -user alice -server 测试服务器 -ttl 5m
```

mstsc 不会加外层 TLS，所以这一步要先在 Gate 配置里把 `proxy.allow_plain_rdp` 设为 `true` 并重启，**测完改回 `false`**。把输出的三行存成 `test.rdp`，在开发机上用 mstsc 打开，手动输入 Windows 密码。

- [ ] 能连上 Windows 桌面
- [ ] 控制台"会话"页面能看到在线会话，强制断开后 mstsc 断开
- [ ] 同一个 .rdp 再打开一次会失败（令牌只能用一次）

## 第 3 步：编译客户端（M3）

用 Visual Studio 打开 `client/Yunway.Client.sln` 编译，或运行 `client\build.ps1 -GateUrl https://gate.example.com` 为测试网关打包。然后运行控件令牌测试（说明见 [客户端](client.md)"在 Windows 上验证控件发出的令牌"）：

```powershell
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-token-test.ps1
```

- [x] 编译通过，没有警告（2026-12-01，Windows 11 + Build Tools 2022；修正了 `OnReceivedTSPublicKey` 的事件签名）
- [x] `build.ps1` 打包通过，生成 `dist\Yunway-0.1.0.zip`（2026-12-02 用 `-GateUrl` 打包，确认网关地址写进了 `Yunway.exe`）
- [x] 控件发出的令牌能被 Gate 识别并转发，并且经过客户端的本机 TLS 转发（`rdp-token-test.ps1` 全部通过，2026-12-02 合入新界面后重新跑过）

## 第 3.5 步：后台联调（不需要界面）

用 `client\check\windows\rdp-integration.ps1` 让客户端的连接代码经测试 Gate 连接真实的 Windows（可以是本机），说明见 [客户端](client.md)"后台联调"。下面第 4、5 步里标了"后台联调"的项已经用它验证过（2026-12-01，Windows 11 连本机）。

## 第 4 步：客户端基本功能（M3）

- [x] 登录时仅需输入云栈账号、密码及按需提示的验证码。主窗口按左侧分组显示已授权服务器（2026-12-03，公网上的 Gate）
- [x] 双击服务器，**不输入密码**直接进入桌面（2026-12-03：Windows 电脑上的客户端经阿里云上的 Gate 连阿里云 Windows Server；Gate 审计依次记录登录、取账号、领令牌、会话开始，会话经过外层 TLS）
- [x] 第一次连接后，控制台服务器页面出现"证书公钥指纹"，和在 Windows 上按 [运维手册](operations.md) 算出来的一致（后台联调）
- [x] 再次连接不弹证书警告，可以正常进入（后台联调）
- [x] 用 `yunway-gate server edit -pubkey` 把记录的指纹改错：客户端提示"证书和以前记录的不一致"，不发起连接；Gate 写审计并告警（后台联调）
- [x] 在 Gate 上运行 `yunway-gate server probe -name 测试服务器`，显示 NLA 和证书指纹（2026-12-02，Linux 上的 Gate；指纹和从外部独立探测的一致）
- [ ] Windows 关掉 NLA（"仅允许运行使用网络级别身份验证…"取消勾选）后连接，客户端提示"没有开启网络级身份验证"；测完恢复
- [x] 使用上面的 `rdp-token-test.ps1` 验证客户端发出的令牌格式；在 Gate 日志里检查是否出现 `no_token`（Windows 11 虚拟机上通过，Gate 识别出令牌并转发）

## 第 5 步：客户端完善功能（M4）

- [ ] 同时打开 3 个以上标签，切换正常
- [ ] 拖动窗口改变大小，远程桌面分辨率跟着变化（Windows Server 2012 R2 及以上）
- [ ] F11 全屏和退出全屏
- [ ] 在控制台修改这台服务器的 Windows 密码（同时在 Windows 上改成同样的密码），客户端再次连接自动使用新密码（后台联调验证了"本机保存的密码过期 → 提示密码错误 → 重新同步后登录"）
- [ ] 在 Windows 上单独改掉密码（控制台不改），客户端提示"密码错误"，而不是无限重试
- [ ] 把设置里"后台闲置断开"改成 1 分钟：切到其他标签 1 分钟后被断开，切回来自动重连到原来的桌面
- [ ] 把设置里"闲置锁定"改成 1 分钟：不动鼠标键盘 1 分钟后弹出锁定窗口，输入密码后恢复
- [x] 断开开发机网络 10 秒再恢复：客户端自动重连（后台联调用 Gate 意外退出 6 秒模拟，期间不放弃重试，回到原来的会话）
- [x] 在控制台强制断开会话：客户端显示被断开，10 分钟内重连会提示"管理员已断开"（后台联调）
- [ ] 在控制台收回授权：客户端 5 分钟内（或按 F5）列表里消失
- [ ] 退出登录后 `%APPDATA%\Yunway\` 下的 `cred-*.dat` 被删除
- [ ] 运行 `build.ps1` 能生成 zip，解压后在另一台电脑上能运行

## 第 6 步：自动改密（M6）

按 [自动改密](rotation.md) 在目标 Windows 上安装改密代理。

- [ ] 控制台显示改密代理"最近联系"时间
- [ ] 点"立即改密"，5 分钟内完成，版本号加一
- [ ] 改密后客户端连接正常（自动获取新密码）
- [ ] 用 mstsc 手动输入旧密码登录失败

## 第 7 步：安全检查

- [x] `yunway-gate check` 没有"失败"项（2026-12-02，测试环境；剩下的警告是没配告警机器人、账号没开二次验证）
- [ ] 从非办公网络访问 `/admin/` 返回 404
- [ ] 连续输错 5 次密码后账号被锁定 15 分钟

测试中遇到的问题，把客户端日志（关于 → 打开日志目录）和 Gate 日志（`journalctl -u yunway-gate@a --since "10 min ago"`）一起记下来，方便定位。
