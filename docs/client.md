# 云栈客户端

Windows 客户端，C# WinForms（.NET Framework 4.8），远程桌面部分使用 Windows 自带的远程桌面控件（mstscax.dll），显示效果和 mstsc 一致。

当前 WinForms 客户端的界面实现和验收以[五张界面设计稿与交互说明](design/windows-client/README.md)为准。[早期交互预览](design/client.html)包含七个窗口和模拟会话，可下载后在浏览器中打开。

## 运行要求

- Windows 10（1903 及以上）或 Windows 11，自带 .NET Framework 4.8，不需要另外安装运行环境。
- 能访问 Gate 的 443 和 13389 端口。

## 编译

需要 Windows，以及 Visual Studio 2022（勾选".NET 桌面开发"）或 Build Tools 2022（勾选".NET 桌面生成工具"，并包含 .NET Framework 4.8 目标包和 SDK）。远程桌面控件的引用需要完整版 MSBuild 和 SDK 里的 `AxImp.exe`，`dotnet build` 不支持。

- 用 Visual Studio 打开 `client/Yunway.Client.sln`，按 F5 运行。Debug 默认连接本机调试网关 `http://127.0.0.1:18443`。
- 内部签名发布见[客户端签名指南](client-signing.md)。以下为未签名开发构建。
- 打包：在 PowerShell 中运行 `powershell -ExecutionPolicy Bypass -File client\build.ps1 -GateUrl https://gate.example.com`，会自动找到 Visual Studio 或 Build Tools 里的 MSBuild，生成 `client\dist\Yunway-版本号-源码标识-压缩包摘要.zip`。

将示例地址换成部署的 Gate 地址，可包含端口。发布时网关会编译进 EXE。直接编译 Release 时，用 MSBuild 参数 `/p:YunwayGateUrl=https://gate.example.com` 指定地址。从 mstscax.dll 生成互操作程序集时 MSBuild 会对 `get_UIParentWindowHandle` 报几十条 MSB3305，属正常情况，项目里已用 `ResolveComReferenceSilent` 关掉。

## 连接方式

远程桌面控件不直接连 Gate，而是连本机 `127.0.0.1` 上的一个随机端口；客户端（`Rdp/TlsForwarder.cs`）再用 TLS 把数据转到 Gate 的代理端口：

```
远程桌面控件 ──RDP──▶ 127.0.0.1:随机端口 ══TLS══▶ Gate 代理端口 ──RDP──▶ Windows
```

- 代理证书不按证书链校验，而是必须和领令牌时 HTTPS 接口返回的 `tls_sha256` 一致，不一致就停止连接、不自动重试（提示"可能有人在网络中间拦截"）。
- 每次连接（包括自动重连）都新建一个转发，只转发一条连接，断开后本机端口随即关闭。
- 默认配置下，Gate 在签发令牌前通过独立连接核对 Windows 证书公钥，并在实际代理连接上检查 NLA 协商。ActiveX 在实际 RDP 连接上的 `AuthenticationLevel` 为 0。预检与实际连接可能收到不同证书，目前只有预检连接做了指纹比对。

最初的设计是在控件的 `OnReceivedTSPublicKey` 事件里比对公钥，但在 TLS/NLA 连接中控件从不触发这个事件（调试器确认过），已经去掉，详见 [开发计划](ROADMAP.md) 的"已解决的问题"。

仓库里的 `.ps1` 脚本必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取，中文会乱码甚至无法运行。

## 在 Windows 上验证控件发出的令牌

`client/check/windows/rdp-token-test.ps1` 用客户端真实的 `RdpTab`（真实的远程桌面控件）经本机临时 Gate 发起一次连接，不需要真正的目标服务器：Gate 后面接的是 `yunway-gate sniff`，打印收到的第一个包后断开。准备步骤见脚本开头（需要先编译客户端 Release 版，并把 Windows 版 Gate 放到脚本旁边）。

```powershell
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-token-test.ps1
```

通过的标准：sniff 识别到云栈令牌，Gate 校验令牌通过并转发，并且这条连接经过了本机 TLS 转发（Gate 日志里 `tls=true`）。2026-12-01 在 Windows 11 上的结果：控件把令牌放在 X.224 连接请求固定头之后，原样为 `yw1.<令牌>`，奇数长度时补一个空格，再以 `\r\n` 结尾，没有任何前缀；后面紧跟 RDP_NEG_REQ（请求 TLS、CredSSP/NLA、RDSTLS）。

## 后台联调（连接真实的 Windows）

`client/check/windows/rdp-integration.ps1` 用客户端真实的 `RdpTab` 经本机的测试 Gate 连接一台真实的 Windows，自动跑六个场景：首次连接时 Gate 记录 Windows 证书指纹并自动填密码登录、再次连接回到原来的会话、本机密码过期后重新同步、证书指纹和记录的不一致时 Gate 拒绝连接、Gate 意外退出后自动重连、管理员强制断开。目标可以就是运行测试的这台电脑：经 SSH 在后台运行，不占用桌面（Windows 11 专业版只允许一个交互会话，在本机桌面里用同一个账号连自己会被拒绝）。

```powershell
# 1. 准备（只需一次）：建一个只监听 127.0.0.1 的测试 Gate，目标默认是本机 127.0.0.1:3389、当前账号
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-integration.ps1 -Setup
# 2. 录入目标账号的 Windows 密码（必须本人输入，不回显，经标准输入交给 Gate）
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-integration.ps1 -SetPassword
# 3. 运行（可以反复运行）
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-integration.ps1
# 用完删除测试 Gate 的全部数据（包括加密保存的 Windows 密码和主密钥）
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-integration.ps1 -Clean
```

控件自己弹出的提示框在后台没人点，测试程序会记下标题后自动关掉。

2026-12-01 在 Windows 11 虚拟机上连它自己。第一轮 19 项检查 17 项通过，失败的 2 项是公钥指纹：控件在 TLS/NLA 连接中不触发公钥事件，客户端实际上接受任何证书。改成"本机 TLS 转发 + Gate 核对 Windows 证书"之后重跑，25 项检查全部通过，Gate 记录的 6 个会话都经过外层 TLS；Gate 记录的指纹和在 Windows 上按 [运维手册](operations.md) 的 PowerShell 方法算出来的一致。联调中发现并已修正的其他问题：

- **只写用户名的 Windows 账号登录失败**（断开原因 519，"没有识别提供给安全包的凭证"）：网络级别身份验证（NLA）不接受"有用户名、没有域"的账号。现在只写用户名时按目标服务器的本地账号（域为 `.`）登录。
- **控件弹出错误提示框时程序崩溃**：控件的提示框（TaskDialog）需要通用控件 6.0，程序清单里没有声明时会因为找不到函数而崩溃。已在 `app.manifest` 里声明。
- **断线重连时 Gate 暂时连不上就放弃**：第一次自动重连时如果 Gate 还没恢复（网络没通、Gate 重启中），之前会直接报错；现在按 2、4、8、16、30 秒继续重试。
- 控件对有些断开原因没有说明文字，状态栏只剩错误代码，现在会显示"连接已断开"。

- 用 csc 直接编译的测试程序没有声明目标框架，.NET Framework 按旧行为不接受"由系统选择 TLS 版本"，转发会报参数错误。现在这种情况下改为明确使用 TLS 1.2（正式的 Yunway.exe 不受影响）。

## 在 Mac / Linux 上检查

日常改客户端代码时，不用每次都去 Windows，可以先在 Mac 上跑一遍检查：

```bash
brew install go dotnet   # 只需一次
client/check/check.sh
```

脚本做两件事，最后输出"全部检查通过"：

1. **编译检查**：按 .NET Framework 4.8 编译客户端全部源码，警告也算失败。.NET Framework 的引用程序集由 .NET SDK 自动从 NuGet 下载；远程桌面控件的类型用 `check/CompileCheck/MstscStubs.cs` 代替（真实的互操作程序集只能在 Windows 上生成）。替身已按 Windows 上实际生成的互操作程序集逐项核对过；客户端用到控件的新成员时，要在替身里照实际签名补上。
2. **接口联调**：临时启动一个 Gate（数据放在临时目录，结束后删除），把客户端的接口、同步、本机凭据、令牌编码代码原样编进一个能在本机运行的程序（`check/ApiHarness`），走一遍登录 → 同步列表 → 取账号 → 领令牌 → 经本机 TLS 转发连代理（指纹一致时通过、不一致时拒绝，不加 TLS 的普通 RDP 被 Gate 拒绝）→ 改密后同步 → 强制下线，最后确认 Gate 的数据和日志里没有明文密码。这里的假 Windows 不做 TLS，所以 Gate 的证书比对是关掉的（比对由 Gate 自己的 `go test` 覆盖）。

默认使用本机 18443、23389、33389 端口，被占用时可以换：`YW_API_PORT=28443 YW_PROXY_PORT=33390 YW_WIN_PORT=43389 client/check/check.sh`。

检查不覆盖：远程桌面控件的真实行为（连接、自动填密码、证书比对、全屏、分辨率）、界面布局、DPAPI 加密保存。控件发出的令牌可以用上一节的 Windows 脚本验证，其余仍要按 [联调测试清单](testing.md) 在 Windows 上测试。

发布新版本时递增 `Properties/AssemblyInfo.cs` 里的版本号。打包脚本会输出 ZIP 的 SHA-256，包内的 `build-info.json` 记录版本、源码提交、网关和程序 SHA-256。使用源码归档打包时可通过 `-SourceCommit` 指定完整提交号，未提供时文件名标记为 `archive`。上传 ZIP 并确认下载成功后，再将 Gate 配置的 `client.latest_version` 和 `client.download_url` 指向这次发布。

## 使用

1. 打开客户端后输入云栈账号和密码。启用了二次验证的账号按提示输入 6 位验证码。
   在自己的电脑上可以勾选「记住密码」。登录验证成功后，云栈将登录密码存入当前 Windows 用户的凭据管理器，按网关和账号区分。下次打开时，看到「留空使用已保存密码」即可直接点「登录」。取消勾选会立即删除这个账号保存的密码。在密码框输入新密码并成功登录后，可以更新已记住的密码。解锁和登录过期后的重新验证仍需手动输入密码，二次验证码每次按提示填写。
2. 登录后直接进入「我的服务器」。每台服务器的名称下方显示后台录入的 IP 或主机名。可以按地址搜索，也可以在侧栏按分组筛选。登录、刷新、单击服务器行或在搜索框按 Enter 都不会发起连接；要连接请点击该行的「连接」，或用 Tab 聚焦该按钮后按键盘操作。「最近连接」只显示上一次连接的记录。
3. 每台服务器一个标签页，再连同一台服务器时复用原标签。服务器已连接时，点击其名称回到桌面。点左侧或顶部的「我的服务器」可返回列表。
4. 在首页点「断开」只断开这台服务器，保留原标签和远端 Windows 会话；还在连接时也可点它取消。手动断开后，切换标签不会自动重连。标签上的 `×` 则断开并移除标签；右键菜单还可手动重连或全屏。

登录后，点击左上角云栈标志下方的「收起侧栏」可切换为图标栏，点击同一位置的「展开」即可还原。客户端会记住上次选择。收起后仍可点击菜单图标，也能在首页查看和清除当前分组筛选。左下角用户信息仅作展示。左侧「设置」「关于」在当前窗口中打开。锁定或登录过期后，用当前账号重新验证可保留已有远程会话。

主窗口的会话标签与右上角的窗口按钮共用一行。拖动标签右侧的空白处可以移动窗口或贴靠屏幕边缘，双击空白处可以最大化或还原。最右侧的 `×` 用于退出整个客户端。

快捷键：F5 刷新列表，F11 全屏，Ctrl+Tab 和 Ctrl+Shift+Tab 切换标签，Ctrl+W 关闭标签，Ctrl+L 立即锁定。

## 自动行为

| 行为 | 说明 |
|---|---|
| 服务器列表同步 | 登录或返回「我的服务器」时立即同步，列表可见时每 30 秒刷新，也可点「刷新」。每行的连接状态显示通过 Gate 连接该服务器的同事姓名，只有获授权的人可以查看。「断开」只操作自己的连接。 |
| 账号同步 | 离开服务器列表后每 5 分钟同步。每次同步都会检查授权和凭据版本，清理已失效的本机密码。 |
| 登录状态 | 每 30 秒轻量检查一次；休眠恢复、网络恢复或远程桌面意外断开后补查。检查不拉取服务器或凭据。其他客户端成功登录同一账号时，Gate 立即断开旧连接，旧客户端回到登录页；连接断开不会注销远端 Windows 用户 |
| 密码错误自动重试 | 连接时提示密码错误，会自动重新获取一次密码再试 |
| 首次建连重试 | 开启「自动重连」时，初次连接或手动重连遇到 Gate 的临时网络错误，最多重试 5 次，分别等待 2、4、8、16、30 秒，每次重新申请连接令牌。从本轮首次点击开始，含每次建连和等待时间，最多 90 秒；到时结束本轮，即使还没用完 5 次。可在标签内点「取消连接」；账号接管、权限拒绝或证书验证失败不重试 |
| 断线重连 | 已登录的会话因网络中断断开，自动领新令牌重连（最多 5 次），回到原来的桌面 |
| 后台闲置断开 | 不在前台的标签闲置超过 10 分钟自动断开（Windows 上的桌面保留），切回标签自动重连。可在"设置"里修改 |
| 闲置锁定 | 电脑 15 分钟无操作时锁定云栈，需要输入密码解锁（远程桌面保持连接）。可在"设置"里修改 |
| 服务器身份校验 | 由 Gate 负责：每次连接前 Gate 自己连一次 Windows 比对证书公钥指纹（第一次自动记录），并要求网络级身份验证；客户端到 Gate 这一段用 TLS，只接受 Gate 接口给出指纹的证书 |

## 本机文件

`%APPDATA%\Yunway\` 下：

| 文件 | 内容 |
|---|---|
| `settings.json` | 上次的用户名、最近连接的服务器标识和偏好设置（不含密码）。旧版本的 `gate_url` 会被忽略 |
| `cred-*.dat` | 控制台下发的 Windows 账号，用 Windows DPAPI 加密，只有当前 Windows 用户能解密 |
| `logs\日期.log` | 客户端日志（不含密码），保留 30 天 |

"退出登录"会删除本机保存的 Windows 账号。

## 常见问题

**提示"本机的凭据委派策略不允许自动填写密码"（错误代码 5639、5895、8455）**

Windows 不允许把密码自动发给"无法验证身份"的服务器。用管理员身份导入 `tools\allow-credential-delegation.reg`，重新打开云栈。它只放行 `TERMSRV/127.0.0.1`（控件总是连本机的转发端口），不影响这台电脑用 mstsc 连其他服务器。

**提示"Windows 不接受这个账号的格式"（错误代码 519）**

网络级别身份验证（NLA）不接受这种写法的账号。管理员在控制台把账号改成 `计算机名\用户名`（本地账号）或 `域名\用户名`（域账号）。只写用户名时客户端已经按本地账号处理，一般不会再出现。

**提示"服务器 xxx 的证书和以前记录的不一致"**

Gate 连这台 Windows 时拿到的证书公钥和第一次记录的不一样，已拒绝连接并通知管理员。服务器重装过系统或更换了远程桌面证书时会出现；管理员按 [运维手册](operations.md) 的"核对服务器证书指纹"确认后重置。如果服务器没有变动，可能有人冒充这台服务器。

**提示"Gate 代理端口出示的证书和 Gate 接口给出的不一致"**

你和 Gate 之间有设备在拦截加密连接（例如公司或酒店的上网行为管理），客户端已停止连接，不会把任何数据发给它。换个网络试试；一直这样请联系管理员。

**提示"服务器 xxx 没有开启网络级身份验证（NLA）"**

管理员需要在那台 Windows 的"系统属性 → 远程"里勾选"仅允许运行使用网络级别身份验证的远程桌面的计算机连接"。

**提示"Gate 连不上服务器 xxx"**

Gate 在发连接令牌前要先连一次这台 Windows。可能是服务器关机、网络不通或远程桌面没有开启；自动重连时客户端会继续重试。

**提示"Windows 账号已被锁定"**

密码错误次数过多被 Windows 锁定。等待锁定时间结束，或由管理员在 Windows 上解锁。配置了改密代理的服务器，改密时会自动解锁。
