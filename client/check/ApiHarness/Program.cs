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
    /// 登录 → 同步列表 → 取账号 → 领令牌 → 经代理连接 → 公钥指纹 → 改密后同步 → 登录失效。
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
            Check(sync.PubkeyPolicy == "tofu", "公钥比对策略：" + sync.PubkeyPolicy);
            // check.sh 的配置没有写 client.latest_version，Gate 返回空字符串，客户端不应提示更新。
            Check(sync.ClientVersion != null && !AppInfo.IsNewer(sync.ClientVersion.LatestVersion, "0.1.0"), "没有配置新版本时不提示更新");
            var srv = list[0];

            var cred = await sync.GetCredentialAsync(srv.Id, false);
            Check(cred != null && !string.IsNullOrEmpty(cred.Username) && !string.IsNullOrEmpty(cred.Password) && cred.Version == srv.CredentialVersion,
                "取到 Windows 账号 " + cred.Username + "，版本 " + cred.Version);
            Check(store.Get(srv.Id) != null, "账号已缓存（非 Windows 上没有 DPAPI，只缓存在内存里）");

            Console.WriteLine("[连接]");
            var listener = new TcpListener(IPAddress.Loopback, winPort);
            listener.Start();
            try
            {
                var conn = await api.ConnectAsync(srv.Id);
                Check(conn.Token.StartsWith("yw1.") && conn.Port > 0 && conn.ExpiresIn > 0,
                    "领到令牌：代理 " + conn.Host + ":" + conn.Port + "，" + conn.ExpiresIn + " 秒有效");
                // 远程桌面控件把 LoadBalanceInfo 字符串的原始字节写进 X.224 连接请求，这里按同样的字节构造。
                var pkt = BuildConnectionRequest(Encoding.Unicode.GetBytes(LoadBalanceInfo.Encode(conn.Token)));
                using (var c = new TcpClient())
                {
                    await c.ConnectAsync(conn.Host, conn.Port);
                    await c.GetStream().WriteAsync(pkt, 0, pkt.Length);
                    var accept = listener.AcceptTcpClientAsync();
                    var done = await Task.WhenAny(accept, Task.Delay(3000));
                    Check(done == accept, "Gate 认出客户端编码的令牌，转发到 Windows");
                    if (done == accept)
                    {
                        using (var w = accept.Result)
                        {
                            var buf = new byte[pkt.Length];
                            var ws = w.GetStream();
                            ws.ReadTimeout = 3000;
                            int n = 0;
                            while (n < buf.Length)
                            {
                                int r = ws.Read(buf, n, buf.Length - n);
                                if (r <= 0) break;
                                n += r;
                            }
                            Check(n == buf.Length && buf.SequenceEqual(pkt), "Windows 收到的第一个包与客户端发出的一致（" + pkt.Length + " 字节）");
                        }
                    }
                }
            }
            finally
            {
                listener.Stop();
            }

            Console.WriteLine("[公钥指纹]");
            var fp1 = PublicKeyFingerprint.Compute("server-public-key-1");
            var fp2 = PublicKeyFingerprint.Compute("server-public-key-2");
            Check(fp1.Length == 64 && fp1 == fp1.ToLowerInvariant() && fp1 != fp2, "指纹是 64 位小写十六进制");
            var r1 = await api.ReportPubkeyAsync(srv.Id, fp1);
            Check(r1.Status == "pinned", "首次上报：" + r1.Status);
            var r2 = await api.ReportPubkeyAsync(srv.Id, fp1);
            Check(r2.Status == "match", "再次上报相同指纹：" + r2.Status);
            var r3 = await api.ReportPubkeyAsync(srv.Id, fp2);
            Check(r3.Status == "mismatch" && r3.Expected == fp1, "上报不同指纹：" + r3.Status);
            await sync.RefreshAsync();
            Check(sync.Find(srv.Id) != null && sync.Find(srv.Id).PubkeyFingerprint == fp1, "服务器列表带上了记录的指纹");

            Console.WriteLine("[改密后同步]");
            var newPass = "Np-" + Guid.NewGuid().ToString("N").Substring(0, 16) + "a1";
            Exec(gateBin, "cred", "set", "-server", srv.Id, "-win-user", cred.Username, "-win-password", newPass);
            list = await sync.RefreshAsync();
            Check(store.Get(srv.Id) == null, "密码版本变了（" + cred.Version + " → " + list[0].CredentialVersion + "），本机旧密码被删除");
            var cred2 = await sync.GetCredentialAsync(srv.Id, false);
            Check(cred2.Version == list[0].CredentialVersion && cred2.Password == newPass, "下次连接取到新密码");

            Console.WriteLine("[登录失效]");
            int fired = 0;
            api.Unauthorized += (s, e) => fired++;
            Exec(gateBin, "user", "logout", "-username", user);
            ex = await Throws(() => api.GetServersAsync());
            Check(ex != null && ex.IsUnauthorized && fired == 1,
                "强制下线后接口返回 unauthorized，并触发重新登录（" + (ex == null ? "没有报错" : ex.Message) + "）");

            Console.WriteLine(_fail == 0 ? "接口联调全部通过" : "接口联调有 " + _fail + " 项失败");
            return _fail == 0 ? 0 : 1;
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
