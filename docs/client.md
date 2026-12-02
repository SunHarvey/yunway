# 云栈客户端

Windows 客户端，C# WinForms（.NET Framework 4.8），远程桌面部分使用 Windows 自带的远程桌面控件（mstscax.dll），显示效果和 mstsc 一致。

[客户端设计预览](design/client.html)包含七个窗口和模拟会话，可下载后在浏览器中打开。

## 运行要求

- Windows 10（1903 及以上）或 Windows 11，自带 .NET Framework 4.8，不需要另外安装运行环境。
- 能访问 Gate 的 443 和 13389 端口。

## 编译

需要 Windows，以及 Visual Studio 2022（勾选".NET 桌面开发"）或 Build Tools 2022（勾选".NET 桌面生成工具"，并包含 .NET Framework 4.8 目标包和 SDK）。远程桌面控件的引用需要完整版 MSBuild 和 SDK 里的 `AxImp.exe`，`dotnet build` 不支持。

- 用 Visual Studio 打开 `client/Yunway.Client.sln`，按 F5 运行。Debug 默认连接本机调试网关 `http://127.0.0.1:18443`。
- 打包发布：在 PowerShell 中运行 `powershell -ExecutionPolicy Bypass -File client\build.ps1 -GateUrl https://gate.example.com`，会自动找到 Visual Studio 或 Build Tools 里的 MSBuild，生成 `client\dist\Yunway-版本号.zip`。

将示例地址换成部署的 Gate 地址，可包含端口。发布时网关会编译进 EXE。直接编译 Release 时，用 MSBuild 参数 `/p:YunwayGateUrl=https://gate.example.com` 指定地址。从 mstscax.dll 生成互操作程序集时 MSBuild 会对 `get_UIParentWindowHandle` 报几十条 MSB3305，属正常情况，项目里已用 `ResolveComReferenceSilent` 关掉。

注意 `OnReceivedTSPublicKey` 事件：接口里的 `pfContinueLogon` 是 `[out, retval]`，生成的互操作程序集把它变成了事件处理函数的**返回值**（返回 true 继续登录），事件参数里只有 `publicKey`。

仓库里的 `.ps1` 脚本必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取，中文会乱码甚至无法运行。

## 在 Windows 上验证控件发出的令牌

`client/check/windows/rdp-token-test.ps1` 用客户端真实的 `RdpTab`（真实的远程桌面控件）经本机临时 Gate 发起一次连接，不需要真正的目标服务器：Gate 后面接的是 `yunway-gate sniff`，打印收到的第一个包后断开。准备步骤见脚本开头（需要先编译客户端 Release 版，并把 Windows 版 Gate 放到脚本旁边）。

```powershell
powershell -ExecutionPolicy Bypass -File client\check\windows\rdp-token-test.ps1
```

通过的标准：sniff 识别到云栈令牌，Gate 校验令牌通过并转发。2026-12-01 在 Windows 11 上的结果：控件把令牌放在 X.224 连接请求固定头之后，原样为 `yw1.<令牌>`，奇数长度时补一个空格，再以 `\r\n` 结尾，没有任何前缀；后面紧跟 RDP_NEG_REQ（请求 TLS、CredSSP/NLA、RDSTLS）。

## 在 Mac / Linux 上检查

日常改客户端代码时，不用每次都去 Windows，可以先在 Mac 上跑一遍检查：

```bash
brew install go dotnet   # 只需一次
client/check/check.sh
```

脚本做两件事，最后输出"全部检查通过"：

1. **编译检查**：按 .NET Framework 4.8 编译客户端全部源码，警告也算失败。.NET Framework 的引用程序集由 .NET SDK 自动从 NuGet 下载；远程桌面控件的类型用 `check/CompileCheck/MstscStubs.cs` 代替（真实的互操作程序集只能在 Windows 上生成）。替身已按 Windows 上实际生成的互操作程序集逐项核对过；客户端用到控件的新成员时，要在替身里照实际签名补上。
2. **接口联调**：临时启动一个 Gate（数据放在临时目录，结束后删除），把客户端的接口、同步、本机凭据、令牌编码代码原样编进一个能在本机运行的程序（`check/ApiHarness`），走一遍登录 → 同步列表 → 取账号 → 领令牌 → 经代理转发 → 公钥指纹 → 改密后同步 → 强制下线，最后确认 Gate 的数据和日志里没有明文密码。

默认使用本机 18443、23389、33389 端口，被占用时可以换：`YW_API_PORT=28443 YW_PROXY_PORT=33390 YW_WIN_PORT=43389 client/check/check.sh`。

检查不覆盖：远程桌面控件的真实行为（连接、自动填密码、证书比对、全屏、分辨率）、界面布局、DPAPI 加密保存。控件发出的令牌可以用上一节的 Windows 脚本验证，其余仍要按 [联调测试清单](testing.md) 在 Windows 上测试。

发布新版本时：修改 `Properties/AssemblyInfo.cs` 里的版本号，再把 Gate 配置里的 `client.latest_version` 和 `client.download_url` 改成新版本，客户端会在状态栏提示更新。

## 使用

1. 打开客户端后输入云栈账号和密码。启用了二次验证的账号按提示输入 6 位验证码。
2. 在左侧「主窗口」选择分组，在右侧搜索已授权的服务器。双击服务器或选中后按回车即可连接；「最近连接」可重新打开上次使用的服务器。
3. 每台服务器一个标签页。右键标签可以重新连接、断开、全屏、关闭；中键点击标签直接关闭。

左侧「设置」「关于」在当前窗口中打开。「锁定」和「重新登录」保留已有远程会话。「切换账号」会先确认退出登录，再回到登录窗口。

快捷键：F5 刷新列表，F11 全屏，Ctrl+W 关闭标签，Ctrl+L 立即锁定。

## 自动行为

| 行为 | 说明 |
|---|---|
| 账号同步 | 登录后和每 5 分钟同步一次服务器列表。管理员改了密码、自动改密完成或收回了权限，本机保存的密码会自动删除，下次连接时重新获取 |
| 密码错误自动重试 | 连接时提示密码错误，会自动重新获取一次密码再试 |
| 断线重连 | 已登录的会话因网络中断断开，自动领新令牌重连（最多 5 次），回到原来的桌面 |
| 后台闲置断开 | 不在前台的标签闲置超过 10 分钟自动断开（Windows 上的桌面保留），切回标签自动重连。可在"设置"里修改 |
| 闲置锁定 | 电脑 15 分钟无操作时锁定云栈，需要输入密码解锁（远程桌面保持连接）。可在"设置"里修改 |
| 服务器身份校验 | 第一次连接某台服务器时记录它的公钥指纹，以后每次连接都比对，不一致时中断连接 |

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

Windows 不允许把密码自动发给"无法验证身份"的服务器。用管理员身份导入 `tools\allow-credential-delegation.reg`（建议先把里面的 `TERMSRV/*` 改成 `TERMSRV/你的Gate域名`），重新打开云栈。

**提示"服务器的身份与之前记录的不一致"**

服务器重装过系统或更换了远程桌面证书时会出现。确认无误后，管理员在控制台的服务器页面点"重置指纹"。如果服务器没有变动，可能存在中间人攻击，请联系管理员排查。

**提示"Windows 账号已被锁定"**

密码错误次数过多被 Windows 锁定。等待锁定时间结束，或由管理员在 Windows 上解锁。配置了改密代理的服务器，改密时会自动解锁。
