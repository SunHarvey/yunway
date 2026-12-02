# 环境准备（M0）

上线前需要准备好的东西，以及第一个要做的验证：确认 RDP 客户端发送令牌的格式。

## 1. 开发环境

| 用途 | 需要 | 说明 |
|---|---|---|
| 服务端（云栈·关） | Go 1.24 或更高 | Mac 上就能开发和编译，只用 Go 标准库，不需要下载任何依赖 |
| 客户端（云栈） | Windows 10/11 + Visual Studio 2022 | 安装时勾选".NET 桌面开发"。客户端依赖 Windows 的远程桌面控件，只能在 Windows 上编译和运行。可以用 Parallels 等虚拟机，或者一台云上 Windows |

在 Mac 上交叉编译 Linux 版服务端：

```bash
cd gate
GOOS=linux GOARCH=amd64 go build -o yunway-gate ./cmd/yunway-gate
```

## 2. 阿里云环境

1. **Gate 服务器**：2 核 4G 足够，系统用 Linux（Alibaba Cloud Linux、Ubuntu、Rocky 都可以）。Windows 服务器能和 Gate 放在同一个专有网络（VPC）的尽量放在一起，Gate 走内网连接；不在同一个 VPC 的（其他地域、其他账号或其他云上的服务器），Gate 走公网连接，见第 3 条。
2. **Gate 的安全组**（入方向）：

   | 端口 | 来源 | 用途 |
   |---|---|---|
   | 443 | 使用者的 IP（位置不固定时为 0.0.0.0/0） | 客户端接口、管理控制台 |
   | 13389 | 同上 | RDP 代理 |
   | 22 | 仅管理员 IP | 运维 |

3. **Windows 服务器的安全组**（入方向）：3389 **只放行 Gate**。建议先保留一个临时的管理员入口，等 M1 验证通过后再删掉。

   | Windows 在哪 | 控制台里填的地址 | 3389 放行 |
   |---|---|---|
   | 和 Gate 同一个 VPC | Windows 的内网 IP | Gate 的内网 IP |
   | 不在同一个 VPC | Windows 的公网 IP | Gate 的公网出口 IP（Gate 的公网 IP 或弹性公网 IP；经 NAT 网关出网时填 SNAT 的 IP） |

   走公网时，Gate 到 Windows 这一段由两道保护兜底：Gate 每次发连接令牌前核对 Windows 证书的公钥指纹；Gate 要求 NLA，NLA 把登录过程和 Windows 的证书绑定，中间人拿不到 Windows 密码。所以走公网的服务器**必须开启 NLA**，3389 也一定要只放行 Gate，不能对所有 IP 开放。远程画面从 Windows 经 Gate 发给使用者，走公网的 Windows 自己的公网出方向带宽也要按第 5 条估算。
4. **域名和证书**：准备一个域名（例如 `gate.example.com`）解析到 Gate 的公网 IP，申请 HTTPS 证书（阿里云免费证书或 Let's Encrypt 都可以）。
5. **公网带宽**：按同时在线人数估算，1～2 人 3～5 Mbps，3～5 人约 10 Mbps，10 人约 20 Mbps。

## 3. Windows 服务器

1. 确认已开启远程桌面，并勾选"仅允许运行使用网络级别身份验证的远程桌面的计算机连接"（NLA）。
2. 为云栈准备专用的 Windows 账号，推荐每个使用者一个，不要共用 Administrator。
3. 如果要用自动改密（M6），每台 Windows 还需要安装改密代理脚本，见 `docs/rotation.md`。

## 4. 关键验证：令牌格式

整个方案依靠 RDP 连接请求里的 `loadbalanceinfo` 字段携带令牌。上线前先确认 mstsc 发出的格式。

**第一步**：把编译好的 `yunway-gate` 上传到 Gate，运行：

```bash
./yunway-gate sniff -listen :13389
```

**第二步**：在一台 Windows 电脑上新建 `test.rdp`（用记事本），内容如下，把域名换成你的：

```
full address:s:gate.example.com:13389
loadbalanceinfo:s:yw1.TESTTOKEN_abc-123
```

双击打开。mstsc 会提示连接失败，这是正常的。

**第三步**：看 Gate 上的输出，应该类似：

```
路由行（到 \r\n 为止）: "yw1.TESTTOKEN_abc-123"
识别到云栈令牌: yw1.TESTTOKEN_abc-123
RDP_NEG_REQ: requestedProtocols=0x3（1=TLS, 2=CredSSP/NLA, 8=RDSTLS）
```

只要出现"识别到云栈令牌"，就说明格式没问题。如果没有识别到，把完整输出（包括"原始字节"那几行）保存下来，代理的解析逻辑需要按实际格式调整。

> 云栈客户端（M3 之后）发出的令牌也可以用同样的方法检查：客户端设置里把 Gate 地址指向运行 sniff 的机器即可。
