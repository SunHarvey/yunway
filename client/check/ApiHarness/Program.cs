using System;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Sockets;
using System.Text;
using System.Threading.Tasks;
using Yunway.Client.Rdp;
using Yunway.Client.Services;

namespace Yunway.Check
{
    /// <summary>
    /// 用客户端自己的代码（ApiClient、SyncService、CredentialStore、LoadBalanceInfo）连本机 Gate 走一遍：
    /// 登录 → 同步列表 → 取账号 → 领令牌 → 经本机 TLS 转发连代理 → 改密后同步 → 登录失效。
    /// 用法: ApiHarness &lt;gate_url&gt; &lt;用户名&gt; &lt;密码&gt; &lt;假 Windows 端口&gt; &lt;yunway-gate 路径&gt;
    /// （Gate 里需要已有这个用户、一台授权给他且配置了账号的服务器，地址指向假 Windows 端口；check.sh 会准备好。）
    /// </summary>
    internal static class Program
    {
        private static int _fail;

        private static void Check(bool ok, string msg)
        {
            Console.WriteLine((ok ? "  通过  " : "  失败  ") + msg);
            if (!ok) _fail++;
        }

        private static async Task<ApiException> Throws(Func<Task> f)
        {
            try { await f(); return null; }
            catch (ApiException ex) { return ex; }
        }

        private static int Main(string[] args)
        {
            if (args.Length != 5)
            {
                Console.Error.WriteLine("用法: ApiHarness <gate_url> <用户名> <密码> <假 Windows 端口> <yunway-gate 路径>");
                return 2;
            }
            try
            {
                return Run(args[0], args[1], args[2], int.Parse(args[3]), args[4]).GetAwaiter().GetResult();
            }
            catch (Exception ex)
            {
                Console.Error.WriteLine("  异常  " + ex);
                return 1;
            }
        }

        private static async Task<int> Run(string gate, string user, string pass, int winPort, string gateBin)
        {
            Console.WriteLine("[小工具]");
            Check(ApiClient.NormalizeBaseUrl("gate.example.com/") == "https://gate.example.com", "地址没写协议时补 https://");
            Check(ApiClient.NormalizeBaseUrl("http://127.0.0.1:18443/api/x") == "http://127.0.0.1:18443", "地址去掉路径");
            Check(AppInfo.IsNewer("0.2.0", "0.1.0") && AppInfo.IsNewer("v1", "0.9.9") && !AppInfo.IsNewer("0.1.0", "0.1.0") &&
                  !AppInfo.IsNewer("", "0.1.0"), "版本号比较");
            Check(Encoding.Unicode.GetBytes(LoadBalanceInfo.Encode("yw1.abc")).SequenceEqual(Encoding.ASCII.GetBytes("yw1.abc \r\n")) &&
                  Encoding.Unicode.GetBytes(LoadBalanceInfo.Encode("yw1.ab")).SequenceEqual(Encoding.ASCII.GetBytes("yw1.ab\r\n")),
                "令牌编码：奇数长度补空格，以 \\r\\n 结尾");
            string dom, usr;
            WindowsAccount.Split("Administrator", out dom, out usr);
            bool acc1 = dom == "." && usr == "Administrator";
            WindowsAccount.Split(@"CORP\alice", out dom, out usr);
            bool acc2 = dom == "CORP" && usr == "alice";
            WindowsAccount.Split(@".\admin", out dom, out usr);
            bool acc3 = dom == "." && usr == "admin";
            WindowsAccount.Split("alice@corp.example.com", out dom, out usr);
            bool acc4 = dom == "" && usr == "alice@corp.example.com";
            Check(acc1 && acc2 && acc3 && acc4, "Windows 账号拆分：只写用户名时按本地账号（域为 .），域\\用户、UPN 原样");
            Check(TlsForwarder.Sha256Hex(Encoding.ASCII.GetBytes("abc")) == "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
                "证书指纹按 SHA-256 小写十六进制计算");
            var s0 = Json.Deserialize<AppSettings>("{\"gate_url\":\"https://g\"}");
            Check(!Json.Serialize(s0).Contains("gate_url") && AppInfo.BundledGateUrl != "https://g" && s0.IdleLockMinutes == 15 && s0.BackgroundDisconnectMinutes == 10 &&
                  s0.AutoReconnect && s0.ReduceVisualEffects, "旧设置的网关不能覆盖打包地址，缺少的字段取默认值");

            Console.WriteLine("[登录]");
            var api = new ApiClient(gate);
            var ex = await Throws(() => api.LoginAsync(user, pass + "-wrong", ""));
            Check(ex != null && ex.StatusCode == 401 && !ex.IsUnauthorized && !string.IsNullOrEmpty(ex.Message),
                "错误密码被拒绝：" + (ex == null ? "没有报错" : ex.Code + " / " + ex.Message));
            var login = await api.LoginAsync(user, pass, "");
            Check(api.AccessToken != null && api.User != null && api.User.Username == user && !string.IsNullOrEmpty(api.User.Id),
                "登录成功：" + (api.User == null ? "?" : api.User.DisplayName + "（" + api.User.Id + "）"));
            Check(!string.IsNullOrEmpty(login.ExpiresAt), "访问令牌过期时间 " + login.ExpiresAt);

            Console.WriteLine("[同步]");
            var store = new CredentialStore(api.BaseUrl, api.User.Id);
            var sync = new SyncService(api, store);
            var list = await sync.RefreshAsync();
            Check(list.Count == 1 && list[0].HasCredential && list[0].CredentialVersion >= 1 && !string.IsNullOrEmpty(list[0].CredentialId),
                "服务器列表：" + string.Join("，", list.Select(s => s.Name + "（" + s.Group + "，密码版本 " + s.CredentialVersion + "）")));
            // check.sh 的配置没有写 client.latest_version，Gate 返回空字符串，客户端不应提示更新。
            Check(sync.ClientVersion != null && !AppInfo.IsNewer(sync.ClientVersion.LatestVersion, "0.1.0"), "没有配置新版本时不提示更新");
            var srv = list[0];
            Check(srv.Host == "127.0.0.1", "客户端收到 Gate 录入的 Windows 主机地址");
            Check(srv.OtherConnectedUsers?.Length == 0, "空闲服务器返回空的连接者名单");

            var cred = await sync.GetCredentialAsync(srv.Id, false);
            Check(cred != null && !string.IsNullOrEmpty(cred.Username) && !string.IsNullOrEmpty(cred.Password) && cred.Version == srv.CredentialVersion,
                "取到 Windows 账号 " + cred.Username + "，版本 " + cred.Version);
            Check(store.Get(srv.Id) != null, "账号已缓存（非 Windows 上没有 DPAPI，只缓存在内存里）");

            Console.WriteLine("[连接]");
            var listener = new TcpListener(IPAddress.Loopback, winPort);
            listener.Start();
            var colleague = new ApiClient(gate);
            try
            {
                var conn = await api.ConnectAsync(srv.Id);
                Check(conn.Token.StartsWith("yw1.") && conn.Port > 0 && conn.ExpiresIn > 0 && (conn.TlsSha256 ?? "").Length == 64,
                    "领到令牌：代理 " + conn.Host + ":" + conn.Port + "，" + conn.ExpiresIn + " 秒有效，代理证书指纹 " + Short(conn.TlsSha256));
                // 远程桌面控件把 LoadBalanceInfo 字符串的原始字节写进 X.224 连接请求，这里按同样的字节构造。
                var pkt = BuildConnectionRequest(Encoding.Unicode.GetBytes(LoadBalanceInfo.Encode(conn.Token)));
                int localPort;
                using (var fwd = await TlsForwarder.StartAsync(conn.Host, conn.Port, conn.TlsSha256, 5000))
                using (var c = new TcpClient())
                {
                    localPort = fwd.LocalPort;
                    Check(fwd.LocalPort > 0, "和 Gate 代理端口的 TLS 握手通过（证书指纹一致），本机转发端口 " + fwd.LocalPort);
                    // 下面的 c 相当于远程桌面控件：连本机转发端口，发出带令牌的连接请求。
                    await c.ConnectAsync(IPAddress.Loopback, fwd.LocalPort);
                    var cs = c.GetStream();
                    cs.ReadTimeout = 3000;
                    await cs.WriteAsync(pkt, 0, pkt.Length);
                    var accept = listener.AcceptTcpClientAsync();
                    var done = await Task.WhenAny(accept, Task.Delay(3000));
                    Check(done == accept, "Gate 解开外层 TLS、认出客户端编码的令牌，转发到 Windows");
                    if (done == accept)
                    {
                        using (var w = accept.Result)
                        {
                            var ws = w.GetStream();
                            ws.ReadTimeout = 3000;
                            var first = ReadExactly(ws, pkt.Length);
                            Check(first != null && first.SequenceEqual(pkt), "Windows 收到的第一个包与客户端发出的一致（" + pkt.Length + " 字节）");
                            // 假 Windows 回复"选用网络级身份验证"，Gate 检查后转给客户端
                            var cc = BuildConnectionConfirm(0x2);
                            ws.Write(cc, 0, cc.Length);
                            var gotCc = ReadExactly(cs, cc.Length);
                            Check(gotCc != null && gotCc.SequenceEqual(cc), "客户端经转发收到 Windows 的协商结果（NLA）");
                            var msg = Encoding.ASCII.GetBytes("hello rdp");
                            cs.Write(msg, 0, msg.Length);
                            var up = ReadExactly(ws, msg.Length);
                            if (up != null) ws.Write(up, 0, up.Length);
                            var down = ReadExactly(cs, msg.Length);
                            Check(up != null && down != null && down.SequenceEqual(msg), "之后的数据双向转发正常");
                            await colleague.LoginAsync("colleague", pass, "");
                            var shared = (await colleague.GetServersAsync()).Servers.Single();
                            Check(shared.Id == srv.Id && shared.OtherConnectedUsers.SequenceEqual(new[] { api.User.DisplayName }),
                                "同事登录后首次同步即可通过分组授权看到连接者的显示名");
                            Check((await api.GetServersAsync()).Servers.Single().OtherConnectedUsers.Length == 0, "自己的连接不重复计入同事名单");
                            Exec(gateBin, "grant", "del", "-user", "colleague", "-group", srv.Group);
                            Check((await colleague.GetServersAsync()).Servers.Count == 0, "收回授权后，活跃服务器及连接者都不可见");
                            Exec(gateBin, "grant", "add", "-user", "colleague", "-server", srv.Id);
                            Check((await colleague.GetServersAsync()).Servers.Single().OtherConnectedUsers.Length == 1, "单台授权也能看到连接者");
                        }
                    }
                }
                bool portClosed = false;
                using (var probe = new TcpClient())
                {
                    try { await probe.ConnectAsync(IPAddress.Loopback, localPort); }
                    catch (SocketException) { portClosed = true; }
                }
                Check(portClosed, "转发结束后本机端口已关闭，不能再连");
                if (colleague.User != null)
                {
                    var timeout = Stopwatch.StartNew();
                    while ((await colleague.GetServersAsync()).Servers.Single().OtherConnectedUsers.Length != 0 && timeout.ElapsedMilliseconds < 3000)
                        await Task.Delay(50);
                    Check((await colleague.GetServersAsync()).Servers.Single().OtherConnectedUsers.Length == 0, "断开代理连接后，同事刷新时名字消失");
                }

                var conn2 = await api.ConnectAsync(srv.Id);
                TlsForwarderException fe = null;
                try
                {
                    using (await TlsForwarder.StartAsync(conn2.Host, conn2.Port, new string('0', 64), 5000)) { }
                }
                catch (TlsForwarderException e) { fe = e; }
                Check(fe != null && fe.CertificateRejected && !fe.NetworkError,
                    "Gate 证书指纹和接口给出的不一致时拒绝连接：" + (fe == null ? "没有报错" : fe.Message.Split('\n')[0]));

                // 不加外层 TLS、直接用普通 RDP 连接代理（例如 mstsc），Gate 默认拒绝
                var plain = BuildConnectionRequest(Encoding.Unicode.GetBytes(LoadBalanceInfo.Encode(conn2.Token)));
                bool closed = false;
                using (var c = new TcpClient())
                {
                    await c.ConnectAsync(conn2.Host, conn2.Port);
                    var cs = c.GetStream();
                    cs.ReadTimeout = 3000;
                    await cs.WriteAsync(plain, 0, plain.Length);
                    try { closed = cs.Read(new byte[1], 0, 1) <= 0; }
                    catch (IOException) { closed = true; }
                }
                var stray = listener.AcceptTcpClientAsync();
                bool forwarded = await Task.WhenAny(stray, Task.Delay(500)) == stray;
                Check(closed && !forwarded, "不加外层 TLS 的普通 RDP 连接被 Gate 拒绝（proxy.allow_plain_rdp 默认关闭）");
            }
            finally
            {
                listener.Stop();
                colleague.Dispose();
            }

            Console.WriteLine("[改密后同步]");
            var newPass = "Np-" + Guid.NewGuid().ToString("N").Substring(0, 16) + "a1";
            Exec(gateBin, "cred", "set", "-server", srv.Id, "-win-user", cred.Username, "-win-password", newPass);
            list = await sync.RefreshAsync();
            Check(store.Get(srv.Id) == null, "密码版本变了（" + cred.Version + " → " + list[0].CredentialVersion + "），本机旧密码被删除");
            var cred2 = await sync.GetCredentialAsync(srv.Id, false);
            Check(cred2.Version == list[0].CredentialVersion && cred2.Password == newPass, "下次连接取到新密码");

            Console.WriteLine("[登录失效]");
            int fired = 0;
            api.Unauthorized += (error, bearer) => fired++;
            Exec(gateBin, "user", "logout", "-username", user);
            ex = await Throws(() => api.GetServersAsync());
            Check(ex != null && ex.IsUnauthorized && fired == 1,
                "强制下线后接口返回 unauthorized，并触发重新登录（" + (ex == null ? "没有报错" : ex.Message) + "）");

            Console.WriteLine(_fail == 0 ? "接口联调全部通过" : "接口联调有 " + _fail + " 项失败");
            return _fail == 0 ? 0 : 1;
        }

        /// <summary>X.224 Connection Confirm，带 RDP_NEG_RSP（selectedProtocol）。</summary>
        private static byte[] BuildConnectionConfirm(int selected)
        {
            return new byte[] { 3, 0, 0, 19, 14, 0xD0, 0, 0, 0x12, 0x34, 0, 0x02, 0x00, 0x08, 0x00, (byte)selected, 0, 0, 0 };
        }

        private static byte[] ReadExactly(Stream s, int n)
        {
            var buf = new byte[n];
            int got = 0;
            try
            {
                while (got < n)
                {
                    int r = s.Read(buf, got, n - got);
                    if (r <= 0) return null;
                    got += r;
                }
            }
            catch (IOException)
            {
                return null;
            }
            return buf;
        }

        private static string Short(string s)
        {
            return string.IsNullOrEmpty(s) ? "（空）" : s.Substring(0, Math.Min(16, s.Length)) + "…";
        }

        /// <summary>构造 TPKT + X.224 连接请求：路由令牌后面跟 RDP_NEG_REQ，与 mstsc 发出的结构一致。</summary>
        private static byte[] BuildConnectionRequest(byte[] routing)
        {
            var neg = new byte[] { 0x01, 0x00, 0x08, 0x00, 0x0B, 0x00, 0x00, 0x00 };
            int li = 6 + routing.Length + neg.Length;
            int total = 4 + 1 + li;
            var ms = new MemoryStream();
            ms.Write(new byte[] { 3, 0, (byte)(total >> 8), (byte)total, (byte)li, 0xE0, 0, 0, 0, 0, 0 }, 0, 11);
            ms.Write(routing, 0, routing.Length);
            ms.Write(neg, 0, neg.Length);
            return ms.ToArray();
        }

        private static void Exec(string bin, params string[] args)
        {
            var psi = new ProcessStartInfo(bin) { RedirectStandardOutput = true, RedirectStandardError = true };
            foreach (var a in args) psi.ArgumentList.Add(a);
            using (var p = Process.Start(psi))
            {
                p.WaitForExit();
                if (p.ExitCode != 0) throw new Exception(bin + " " + args[0] + " " + args[1] + " 失败: " + p.StandardError.ReadToEnd());
            }
        }
    }
}
