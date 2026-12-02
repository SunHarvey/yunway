# 剩余工作

代码已全部完成（见 [开发计划](ROADMAP.md)），剩下的是验证和上线准备。按下面的顺序做，每一项写了谁来做、前提、做法和做完的标志。做完一项就在 [联调测试清单](testing.md) 里勾选（写上日期和环境），并同步更新开发计划的"当前状态"和对应阶段的勾选。

## 约定

- **仓库是公开的**：不要把服务器 IP、域名、账号、密码、密钥写进仓库里的任何文件和提交说明。测试环境的具体信息记在开发机本地的 `local/test-env.md`（已加入 `.gitignore`，不会提交）。
- **密码由人来输入**：Windows 密码、云栈账号密码、二次验证码都由人自己输入（`yunway-gate cred set` 等命令会提示输入），不要写进命令行参数、脚本或文件。
- **在 Gate 上执行命令**：Rocky Linux 的 sudo 找不到 `/usr/local/bin` 下的程序，要写完整路径：

  ```bash
  sudo -u yunway /usr/local/bin/yunway-gate server list -config /etc/yunway/config.json
  ```

- **Gate 进程**：测试环境按 a/b 两个实例交替运行（`yunway-gate@a`、`yunway-gate@b`），先用 `systemctl is-active` 看当前是哪个。改了配置要换进程时按 [运维手册](operations.md)"平滑升级"的方式切换，不要直接 restart（会等所有远程桌面会话结束才退出）。
- **Windows 上的 PowerShell 脚本**要存成 UTF-8 带 BOM，否则 Windows PowerShell 5.1 按系统编码读，中文会乱码甚至解析失败。
- **改代码**：服务端改完跑 `cd gate && go test ./...`；客户端改完先在 Mac 上跑 `client/check/check.sh`，再到 Windows 上编译并跑 `client/check/windows/rdp-token-test.ps1`（见 [客户端](client.md)）。提交说明用中文，写清改了什么、为什么。

## 1. 测试环境的网络和安全收尾

**谁来做**：安全组和 VPC 要在阿里云控制台操作；二次验证要用手机验证器扫码，主密钥要由人保管。Gate 上的命令可以由开发者或 agent 执行。

Windows 服务器有的和 Gate 在同一个 VPC（走内网），有的只能走公网，两种都支持，规则见 [环境准备](setup.md) 第 2 节。

1. **确认每台 Windows 走内网还是公网**：在阿里云控制台看 Windows 和 Gate 是不是同一个 VPC。
   - 同一个 VPC：把服务器地址改成 Windows 的内网 IP（`server edit -name 服务器名 -address 内网IP`），再运行 `server probe -name 服务器名`，指纹应和原来记录的一致（换的是地址，不是机器）。Windows 安全组的 3389 改成只放行 Gate 的内网 IP。
   - 不在同一个 VPC：地址保持公网 IP，3389 只放行 Gate 的公网出口 IP。
   - **做完的标志**：从 Gate 以外的地方（例如自己的电脑上 `Test-NetConnection Windows公网IP -Port 3389`）连不上 3389；客户端照常能连。勾选开发计划 M0 的 Windows 安全组和 M1 的"从 Gate 以外的地方直接连 3389 不通"。
2. **Gate 安全组**：22 只放行管理员 IP。证书用的是 certbot standalone 方式续期，80 端口要保持放行，否则续期会失败。做完勾选 M0 的 Gate 安全组。
3. **二次验证**：管理员和测试使用者都开启。管理员在控制台点自己的名字开启；使用者由管理员在控制台的用户页面点"开启二次验证"，把显示的密钥交给使用者加到手机验证器里。确认能登录后，删掉 Gate 上保存初始密码的文件（位置见 `local/test-env.md`）。
4. **主密钥离线备份**：按 [运维手册](operations.md)"备份与恢复"一节，把 `/etc/yunway/master.key` 拷到离线介质，由人保管。
5. **测试清单第 7 步剩下的两项**：
   - 从非办公网络访问 `/admin/` 返回 404。可以在 Gate 上请求本机（来源是 127.0.0.1，不在 `admin.allowed_cidrs` 里）：

     ```bash
     curl -sk -o /dev/null -w '%{http_code}\n' --resolve 域名:443:127.0.0.1 https://域名/admin/
     ```

     应返回 404。有条件的话再从一台外部机器访问一次。
   - 连续输错 5 次密码后锁定 15 分钟：新建一个临时使用者（不要用测试使用者，免得被锁住耽误联调），用客户端或接口（`POST /api/v1/login`，见 [接口说明](api.md)）连续输错 5 次，第 6 次应返回 `locked`，响应头 `Retry-After` 约 900 秒。测完删掉临时使用者。
6. 最后运行 `yunway-gate check`，除"没有配置告警机器人"外不应再有警告。告警机器人上线前配置（见 [运维手册](operations.md)"告警"）。

## 2. 界面联调

对应 [联调测试清单](testing.md) 第 4 步还没勾选的一项和第 5 步。

**谁来做**：要有人在 Windows 电脑上操作客户端、看画面。开发者或 agent 负责在 Gate 上准备服务器和授权、查审计和日志、把结果记到测试清单。

**前提**：

- **客户端安装包**：用 `client\build.ps1 -GateUrl https://测试Gate域名` 打包（见 [客户端](client.md)）。客户端代码有改动就要重新打包。
- **服务器数量**：
  - 客户端每台服务器只开一个标签，再次双击会切到已经打开的那个标签。
  - Windows Server 没装远程桌面授权时，最多同时 2 个会话，而且同一个账号默认只能有一个会话。
  - 所以要同时开 3～5 个标签，需要**至少 2 台 Windows**，并在控制台建 3～5 个服务器条目。同一台 Windows 可以用不同名称、不同 Windows 账号各建一条，账号要先在那台 Windows 上建好。
  - 最好既有走内网的服务器，也有走公网的。
- **授权**：这些服务器放进测试使用者有权限的分组。
- **账号**：改密码相关的测试用专门给云栈建的 Windows 账号，不要用 Administrator。

**逐项测试**（预期结果都写在测试清单里，这里只补充做法）：

1. **多标签**：依次双击 3 个以上服务器，来回切换；开发计划 M4 要求 5 个以上标签稳定运行，可以放 30 分钟再看。
2. **分辨率跟随窗口**：拖动客户端窗口边缘，远程桌面的分辨率跟着变（Windows Server 2012 R2 及以上；全屏时不调整）。
3. **F11 全屏**：按 F11 进入全屏，再按 F11 退出。全屏时远程桌面控件可能截获键盘，F11 退不出来的话用全屏顶部的连接栏还原，并记为问题。
4. **控制台改密码**：
   1. 在远程桌面里把这个 Windows 账号的密码改掉（Ctrl+Alt+End → 更改密码）。
   2. 在控制台服务器页面把账号密码设成同一个新密码，版本号会加一。
   3. 关掉标签重新双击，应直接进入桌面。Gate 审计里 `credential.fetch` 的版本号是新的。
5. **只在 Windows 上改密码**：在远程桌面里把密码改掉，控制台不改。重新连接时客户端会重新同步一次账号，然后提示"Windows 用户名或密码错误"，不会一直重试。测完把控制台的密码改成一致。
6. **后台闲置断开**：设置 → "断开闲置的后台标签"改成 1 分钟。开两个标签，停在其中一个，另一个约 1～1.5 分钟后断开（客户端每 15 秒检查一次）。切回去应自动重连，原来打开的窗口还在。
7. **闲置锁定**：设置 → "闲置后锁定云栈"改成 1 分钟。不动鼠标键盘约 1～1.5 分钟后弹出锁定窗口，输入云栈密码后恢复。Ctrl+L 可以立即锁定。
8. **收回授权**：在控制台收回测试使用者对某台服务器的授权，客户端 5 分钟内（或按 F5）列表里不再显示它。
9. **退出登录**：退出后 `%APPDATA%\Yunway\` 下没有 `cred-*.dat`。
10. **换一台电脑**：把打包出的 zip 拷到另一台 Windows 10/11 上解压运行，能登录、能连接。
11. **关闭 NLA 的提示**（测试清单第 4 步）：
    - **先准备别的入口**：Gate 要求 NLA，关掉以后就不能再经 Gate 连进去把它打开了。所以要用阿里云控制台的"远程连接"（VNC），或临时开一个直连 3389 的管理员入口，去关闭、再恢复。
    - **预期**：客户端提示"没有开启网络级身份验证"，Gate 日志里有 `nla_required`。
    - **测完恢复**：把 NLA 打开，临时入口也关掉。

测试清单第 5 步里的"断网自动重连"和"强制断开"已经用后台联调验证过，界面上顺手再看一次即可。

**出问题时**：把客户端日志（关于 → 打开日志目录）和 Gate 日志（`journalctl -u yunway-gate@b --since "10 min ago"`，a/b 换成当前运行的实例）一起记下来，在测试清单对应项后面注明。

## 3. 自动改密

对应测试清单第 6 步、开发计划 M6.1。改密代理还没在真实 Windows 上跑过。

**谁来做**：在 Windows 上要用管理员身份运行 PowerShell，由人经客户端连进去操作。Gate 上的检查可以由开发者或 agent 做。

1. **先选好要改密的账号**：按 [自动改密](rotation.md) 安装改密代理，用给云栈专门建的账号测试。
   - 如果要改 Administrator 的密码，先确认阿里云控制台能重置实例密码。改完以后只有 Gate 知道新密码。
   - 只要改过一次，原来在别处出现过的 Windows 密码就失效了。
2. **安装**：把 `gate/deploy/agent/` 的两个脚本拷到 Windows（远程桌面里粘贴文件，或从 GitHub 仓库下载），按 rotation.md 安装。走公网的服务器，`-GateUrl` 直接用 Gate 域名。
3. **逐项检查**：
   - 控制台显示"最近联系"时间。
   - 点"立即改密"，5 分钟内完成，版本号加一。
   - 客户端重新连接，直接进入桌面。
   - 旧密码失效：可以和第 4 节一起用 mstsc 输入旧密码验证，也可以在 Windows 上用 `runas /user:账号 cmd` 输入旧密码验证。
4. **定期改密**：配置 `rotation.interval` 后，观察一次到期自动改密。

## 4. 用 mstsc 对照（优先级低）

对应测试清单第 1、2 步、开发计划 M0"关键验证：路由令牌的格式"和 M1 的 mstsc 两项。客户端控件发出的令牌已经验证过，这一步只是用 mstsc 再确认一次。

- **`sniff`**：要单独占一个端口。测试 Gate 的代理已经占了 13389，可以换个端口（例如 `-listen :13390`，安全组临时放行），或者在别的机器上运行。
- **第 2 步要临时打开 `proxy.allow_plain_rdp`**，换进程生效，测完改回 `false` 再换一次进程，然后用 `yunway-gate check` 确认。

## 5. 补充部署文档

这次在阿里云 Rocky Linux 9.5 上部署时踩到的坑，要写进 [部署服务端](deploy.md) 和 [运维手册](operations.md)：

1. **命令写完整路径**：Rocky/RHEL 的 sudo `secure_path` 不含 `/usr/local/bin`，文档里的 `sudo -u yunway yunway-gate ...` 要改成 `sudo -u yunway /usr/local/bin/yunway-gate ...`，或者说明这个差异。
2. **证书续期后换进程**：Gate 只在启动时读 HTTPS 证书，续期后要换一个进程。
   - 测试 Gate 上的续期钩子是 `/etc/letsencrypt/renewal-hooks/deploy/yunway-gate.sh`。它把新证书拷到 `/etc/yunway/tls`，再按 a/b 交替启动另一个实例、让旧实例排空后退出。
   - 把它收进 `gate/deploy/`，域名改成从 `RENEWED_LINEAGE` 推出或作为变量，然后写进部署文档。
   - standalone 方式续期需要 80 端口放行。
3. **小内存机器**：不到 1 GB 内存的机器上，dnf 处理 EPEL 元数据会把机器卡死，要先加 swap。阿里云镜像在 `/etc/sysctl.conf` 里把 `vm.swappiness` 设成了 0，`/etc/sysctl.d/` 里的设置会被它覆盖，要直接改 `/etc/sysctl.conf`。
4. **EPEL 走阿里云内网镜像**：阿里云上 EPEL 默认的 metalink 只解析出 IPv6 地址，没有 IPv6 的服务器连不上。改用 `http://mirrors.cloud.aliyuncs.com/epel/`。

## 6. 上线前准备

- 每个使用者一个专用 Windows 账号（开发计划 M0），在服务器页面按用户分配。
- Gate 至少 2 核 4G。测试环境只有约 900 MB 内存加 2 GB swap，只适合测试。
- 按同时在线人数购买 Gate 的公网带宽；走公网的 Windows 自己的出方向带宽也要够（见 [环境准备](setup.md)）。
- 按 [部署服务端](deploy.md) 部署正式 Gate，用正式域名打包客户端。
- `yunway-gate check` 没有警告：告警机器人已配置，所有管理员开启二次验证。
- 过一遍 [运维手册](operations.md) 的安全检查清单。

## 7. 已知问题（不影响线上）

- **Gate 的测试在 Windows 上有 3 处失败**。Gate 只部署在 Linux 上，所以不影响线上；以后要在 Windows 上开发 Gate 时再处理。
  1. 控制套接字的路径太长时，会退回到 `/tmp` 下建目录（`internal/proxy/peers.go`），Windows 上没有 `/tmp`。
  2. 主密钥权限的检查是按 Unix 权限位写的（`internal/core/check.go`）。
  3. 文件锁在 Windows 上是空实现（`internal/store/flock_other.go`）。
- **域账号会退回 NTLM**：控件连的是 `127.0.0.1`，域账号的 Kerberos 因为服务名不符退回 NTLM。域里禁用了 NTLM 的环境需要另外考虑（见开发计划"已解决的问题"）。
