// 后台联调：用客户端真实的 RdpTab（真实的远程桌面控件）经本机 Gate 连接一台真实的 Windows，自动跑一遍主要场景。
// 由 rdp-integration.ps1 编译和调用，不要直接运行。
// 参数: <gate_url> <用户名> <密码> <管理员> <管理员密码> <gate.exe> <config.json> <gate 进程 ID> <Windows 账号>
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Windows.Forms;
using Yunway.Client.Models;
using Yunway.Client.Rdp;
using Yunway.Client.Services;

internal static class RdpIntegration
{
    private static string _gateUrl, _user, _pass, _adminUser, _adminPass, _gateExe, _gateConfig, _winUser;
    private static int _gatePid;
    private static ApiClient _api;
    private static CredentialStore _store;
    private static SyncService _sync;
    private static ServerItem _srv;
    private static RdpTab _tab;
    private static readonly List<string> History = new List<string>();
    private static readonly Stopwatch Clock = Stopwatch.StartNew();
    private static int _passed, _failed;

    [STAThread]
    private static int Main(string[] args)
    {
        if (args.Length < 9)
        {
            Console.WriteLine("参数不对，请用 rdp-integration.ps1 运行");
            return 2;
        }
        _gateUrl = args[0]; _user = args[1]; _pass = args[2]; _adminUser = args[3]; _adminPass = args[4];
        _gateExe = args[5]; _gateConfig = args[6]; _gatePid = int.Parse(args[7]); _winUser = args[8];

        var logFile = Path.Combine(AppInfo.DataDir, "logs", DateTime.Now.ToString("yyyy-MM-dd") + ".log");
        long logStart = File.Exists(logFile) ? new FileInfo(logFile).Length : 0;

        var form = new Form { Width = 1280, Height = 800, ShowInTaskbar = false, Text = "rdp-integration" };
        Application.ThreadException += (s, e) => Fail("界面线程异常: " + e.Exception);
        form.Shown += async (s, e) =>
        {
            try { await RunAll(form); }
            catch (Exception ex) { Fail("测试程序异常: " + ex); }
            finally { form.Close(); }
        };
        var timeout = new Timer { Interval = 8 * 60 * 1000 };
        timeout.Tick += (s, e) => { timeout.Stop(); Fail("超时（8 分钟没有跑完）"); form.Close(); };
        timeout.Start();
        Application.Run(form);

        if (_store != null) _store.Clear();
        Console.WriteLine();
        Console.WriteLine("== 客户端日志（本次运行）");
        try
        {
            using (var fs = new FileStream(logFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite))
            {
                fs.Seek(logStart, SeekOrigin.Begin);
                var text = new StreamReader(fs, Encoding.UTF8).ReadToEnd();
                foreach (var line in text.Split(new[] { '\n' }, StringSplitOptions.RemoveEmptyEntries))
                    Console.WriteLine("  " + line.TrimEnd('\r'));
            }
        }
        catch (Exception ex) { Console.WriteLine("  读取失败: " + ex.Message); }

        Console.WriteLine();
        Console.WriteLine(string.Format("== 结果：{0} 项通过，{1} 项失败", _passed, _failed));
        return _failed == 0 && _passed > 0 ? 0 : 1;
    }

    private static async Task RunAll(Form form)
    {
        Section("准备");
        _api = new ApiClient(_gateUrl);
        await _api.LoginAsync(_user, _pass, "");
        _store = new CredentialStore(_api.BaseUrl, _api.User.Id);
        _store.Clear();
        _sync = new SyncService(_api, _store);
        var list = await _sync.RefreshAsync();
        if (list.Count == 0) { Fail("用户没有任何服务器的权限"); return; }
        _srv = list[0];
        Info("登录 Gate 成功，服务器 " + _srv.Name + "，公钥策略 " + _sync.PubkeyPolicy + "，Windows 账号 " + _winUser);
        Info("本机凭据加密（DPAPI）: " + DpapiStatus());
        Info("Windows 上 " + WinUserName() + " 的会话: " + WinSession());

        _tab = new RdpTab(_srv, _api, _sync, AppSettings.Defaults());
        form.Controls.Add(_tab);
        _tab.StateChanged += (s, e) =>
        {
            var line = _tab.State + " | " + (_tab.StatusText ?? "").Replace("\n", " ");
            History.Add(line);
            Console.WriteLine(string.Format("    [{0,6:0.0}s] {1}", Clock.Elapsed.TotalSeconds, line));
        };

        if (!await FirstConnect()) return;
        if (!await SecondConnect()) return;
        await StaleCredential();
        await PubkeyMismatch();
        if (!await NetworkDrop()) return;
        await AdminKill();
    }

    // ---------------- 场景 ----------------

    private static string _fingerprint;
    private static string _sessionId;

    private static async Task<bool> FirstConnect()
    {
        Section("1. 首次连接：不输入密码直接登录，Gate 记录公钥指纹");
        using (var admin = await Admin.Login(_gateUrl, _adminUser, _adminPass))
        {
            await admin.Get("/admin/sessions");
            int code = await admin.Post("/admin/servers/" + _srv.Id + "/pubkey/reset");
            Info("控制台重置公钥指纹（模拟首次连接）: HTTP " + code);
        }
        await _sync.RefreshAsync();
        Check(string.IsNullOrEmpty(Current().PubkeyFingerprint), "连接前 Gate 上没有这台服务器的公钥指纹");

        if (!await ConnectAndWait("登录 Windows 成功（密码由客户端自动填写）")) return false;
        _sessionId = WinSessionId();
        Info("Windows 会话: " + WinSession());

        bool pinned = await WaitFor(async () =>
        {
            await _sync.RefreshAsync();
            return !string.IsNullOrEmpty(Current().PubkeyFingerprint);
        }, 10);
        _fingerprint = Current().PubkeyFingerprint;
        Check(pinned, "Gate 记录了公钥指纹 " + Short(_fingerprint));
        return await DisconnectAndWait();
    }

    private static async Task<bool> SecondConnect()
    {
        Section("2. 再次连接：公钥指纹一致，回到原来的 Windows 会话");
        await _sync.RefreshAsync();
        if (!await ConnectAndWait("登录成功，没有因为指纹比对被拦下")) return false;
        var sid = WinSessionId();
        Check(sid != null && sid == _sessionId, "回到原来的 Windows 会话（ID " + sid + "）");
        return await DisconnectAndWait();
    }

    private static async Task StaleCredential()
    {
        Section("3. 本机保存的密码已过期：提示密码错误后自动重新同步，再登录");
        var good = await _sync.GetCredentialAsync(_srv.Id, false);
        _store.Put(_srv.Id, new StoredCredential
        {
            CredentialId = good.CredentialId,
            Username = good.Username,
            Password = "wrong-" + Guid.NewGuid().ToString("N").Substring(0, 8),
            Version = good.Version,
        });
        Info("已把本机保存的密码换成错误的（Windows 会记一次登录失败）");
        History.Clear();
        await _tab.ConnectAsync();
        await WaitFor(() => Task.FromResult(LoggedIn || Ended), 90);
        Check(History.Exists(h => h.Contains("重新同步")), "提示\"Windows 密码可能已更新，正在重新同步账号\"");
        Check(LoggedIn, "重新同步后登录成功");
        var now = _store.Get(_srv.Id);
        Check(now != null && now.Password == good.Password, "本机保存的密码已换回 Gate 上的正确密码");
        await DisconnectAndWait();
    }

    private static async Task PubkeyMismatch()
    {
        Section("4. 公钥指纹不一致：中断连接，不登录");
        if (string.IsNullOrEmpty(_fingerprint)) { Fail("没有记录到指纹，跳过"); return; }
        var fake = _fingerprint.Substring(0, _fingerprint.Length - 1) + (_fingerprint.EndsWith("0") ? "1" : "0");
        _sync.SetFingerprint(_srv.Id, fake);
        Info("把客户端记录的指纹改成 " + Short(fake) + "（模拟服务器被替换 / 中间人）");
        History.Clear();
        await _tab.ConnectAsync();
        await WaitFor(() => Task.FromResult(Ended), 60);
        Check(_tab.State == RdpState.Error && (_tab.StatusText ?? "").Contains("身份"), "提示服务器身份不一致并中断连接");
        Check(!History.Exists(h => h == RdpState.Connected + " | " + _srv.Name), "没有登录进 Windows");
        await _sync.RefreshAsync();
        Check(Current().PubkeyFingerprint == _fingerprint, "Gate 上记录的指纹没有被改动");
    }

    private static async Task<bool> NetworkDrop()
    {
        Section("5. 网络中断（Gate 意外退出 6 秒）：自动领新令牌重连，回到原来的会话");
        if (!await ConnectAndWait("登录成功")) return false;
        var before = WinSessionId();
        try { Process.GetProcessById(_gatePid).Kill(); }
        catch (Exception ex) { Fail("结束 Gate 进程失败: " + ex.Message); return false; }
        Info("已结束 Gate 进程（PID " + _gatePid + "）");
        Check(await WaitFor(() => Task.FromResult(_tab.State == RdpState.Connecting && (_tab.StatusText ?? "").Contains("自动重连")), 30),
            "客户端发现断线，开始自动重连");
        await Task.Delay(6000);
        _gatePid = StartGate();
        Info("已重新启动 Gate（PID " + _gatePid + "）");
        await WaitFor(() => Task.FromResult(LoggedIn || Ended), 120);
        Check(History.Exists(h => h.Contains("第 2 次自动重连")), "Gate 还没恢复时没有放弃，继续按间隔重试");
        Check(LoggedIn, "自动重连成功");
        var after = WinSessionId();
        Check(after != null && after == before, "回到原来的 Windows 会话（ID " + after + "）");
        return LoggedIn;
    }

    private static async Task AdminKill()
    {
        Section("6. 管理员在控制台强制断开：客户端不自动重连，提示管理员已断开");
        using (var admin = await Admin.Login(_gateUrl, _adminUser, _adminPass))
        {
            var html = await admin.Get("/admin/sessions");
            var m = Regex.Match(html, "action=\"/admin/sessions/([^\"/]+)/kill\"");
            if (!m.Success) { Fail("控制台的会话页面上没有找到在线会话"); return; }
            History.Clear();
            int code = await admin.Post("/admin/sessions/" + m.Groups[1].Value + "/kill", "back", "/admin/sessions");
            Info("控制台强制断开会话 " + m.Groups[1].Value + ": HTTP " + code);
        }
        await WaitFor(() => Task.FromResult(Ended), 60);
        Check(_tab.State == RdpState.Error && (_tab.StatusText ?? "").Contains("管理员已断开"), "客户端显示管理员已断开");
        History.Clear();
        await _tab.ConnectAsync();
        await WaitFor(() => Task.FromResult(Ended), 20);
        Check(_tab.State == RdpState.Error && (_tab.StatusText ?? "").Contains("管理员已断开"), "10 分钟内手动重连也被拒绝");
    }

    // ---------------- 工具 ----------------

    private static bool LoggedIn { get { return _tab.State == RdpState.Connected && _tab.StatusText == _srv.Name; } }
    private static bool Ended { get { return _tab.State == RdpState.Error || _tab.State == RdpState.Disconnected; } }

    private static ServerItem Current() { return _sync.Find(_srv.Id) ?? _srv; }

    private static async Task<bool> ConnectAndWait(string what)
    {
        History.Clear();
        await _tab.ConnectAsync();
        await WaitFor(() => Task.FromResult(LoggedIn || Ended), 60);
        Check(LoggedIn, what);
        return LoggedIn;
    }

    private static async Task<bool> DisconnectAndWait()
    {
        _tab.Disconnect(false);
        bool ok = await WaitFor(() => Task.FromResult(_tab.State == RdpState.Disconnected), 20);
        Check(ok, "主动断开");
        await Task.Delay(1500); // 让 Windows 把会话切到"已断开"
        return ok;
    }

    private static async Task<bool> WaitFor(Func<Task<bool>> cond, int seconds)
    {
        var until = DateTime.Now.AddSeconds(seconds);
        while (DateTime.Now < until)
        {
            if (await cond()) return true;
            await Task.Delay(300);
        }
        return await cond();
    }

    private static int StartGate()
    {
        var psi = new ProcessStartInfo(_gateExe, "serve")
        {
            UseShellExecute = false,
            CreateNoWindow = true,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
        };
        psi.EnvironmentVariables["YUNWAY_CONFIG"] = _gateConfig;
        var p = Process.Start(psi);
        var logPath = Path.Combine(Path.GetDirectoryName(_gateConfig), "gate-restart.log");
        DataReceivedEventHandler sink = (s, e) =>
        {
            if (e.Data == null) return;
            try { lock (History) File.AppendAllText(logPath, e.Data + Environment.NewLine, Encoding.UTF8); } catch (Exception) { }
        };
        p.OutputDataReceived += sink;
        p.ErrorDataReceived += sink;
        p.BeginOutputReadLine();
        p.BeginErrorReadLine();
        return p.Id;
    }

    private static string DpapiStatus()
    {
        try
        {
            var data = Encoding.UTF8.GetBytes("yunway");
            var enc = ProtectedData.Protect(data, null, DataProtectionScope.CurrentUser);
            var dec = ProtectedData.Unprotect(enc, null, DataProtectionScope.CurrentUser);
            return Encoding.UTF8.GetString(dec) == "yunway" ? "可用" : "解密结果不一致";
        }
        catch (Exception ex)
        {
            return "不可用（" + ex.Message.Trim() + "）。SSH 公钥登录的会话里常见，本测试只在内存里保存凭据";
        }
    }

    private static string WinUserName()
    {
        int i = _winUser.IndexOf('\\');
        return i >= 0 ? _winUser.Substring(i + 1) : _winUser;
    }

    /// <summary>用 query session 找 Windows 账号的会话，返回"ID 状态"。</summary>
    private static string WinSession()
    {
        try
        {
            var psi = new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "query.exe"), "session")
            {
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardOutput = true,
            };
            using (var p = Process.Start(psi))
            {
                var output = p.StandardOutput.ReadToEnd();
                p.WaitForExit();
                var name = WinUserName();
                foreach (var line in output.Split('\n'))
                {
                    var cols = line.Trim().TrimStart('>').Split(new[] { ' ', '\t' }, StringSplitOptions.RemoveEmptyEntries);
                    int u = Array.FindIndex(cols, c => string.Equals(c, name, StringComparison.OrdinalIgnoreCase));
                    if (u >= 0 && u + 2 < cols.Length) return cols[u + 1] + " " + cols[u + 2];
                }
                return "（没有会话）";
            }
        }
        catch (Exception ex)
        {
            return "（查询失败: " + ex.Message + "）";
        }
    }

    private static string WinSessionId()
    {
        var s = WinSession();
        var m = Regex.Match(s, @"^(\d+) ");
        return m.Success ? m.Groups[1].Value : null;
    }

    private static string Short(string fp)
    {
        return string.IsNullOrEmpty(fp) ? "（空）" : fp.Substring(0, Math.Min(16, fp.Length)) + "…";
    }

    private static void Section(string title)
    {
        Console.WriteLine();
        Console.WriteLine("== " + title);
    }

    private static void Info(string msg) { Console.WriteLine("  " + msg); }

    private static void Check(bool ok, string msg)
    {
        Console.WriteLine((ok ? "  通过  " : "  失败  ") + msg);
        if (ok) _passed++; else _failed++;
    }

    private static void Fail(string msg) { Check(false, msg); }

    /// <summary>登录管理控制台并提交表单（带 CSRF 值），用来模拟管理员操作。</summary>
    private sealed class Admin : IDisposable
    {
        private readonly HttpClient _http;
        private string _csrf;

        private Admin(HttpClient http) { _http = http; }

        public static async Task<Admin> Login(string baseUrl, string user, string pass)
        {
            var handler = new HttpClientHandler { CookieContainer = new CookieContainer(), UseCookies = true, AllowAutoRedirect = false };
            var http = new HttpClient(handler) { BaseAddress = new Uri(baseUrl.TrimEnd('/') + "/") };
            var r = await http.PostAsync("admin/login", new FormUrlEncodedContent(new Dictionary<string, string>
            {
                { "username", user }, { "password", pass }, { "totp", "" },
            }));
            if ((int)r.StatusCode != 303)
            {
                http.Dispose();
                throw new Exception("控制台登录失败: HTTP " + (int)r.StatusCode);
            }
            return new Admin(http);
        }

        public async Task<string> Get(string path)
        {
            var html = await _http.GetStringAsync(path.TrimStart('/'));
            var m = Regex.Match(html, "name=\"csrf\" value=\"([^\"]+)\"");
            if (m.Success) _csrf = WebUtility.HtmlDecode(m.Groups[1].Value);
            return html;
        }

        public async Task<int> Post(string path, params string[] kv)
        {
            var form = new Dictionary<string, string> { { "csrf", _csrf ?? "" } };
            for (int i = 0; i + 1 < kv.Length; i += 2) form[kv[i]] = kv[i + 1];
            var r = await _http.PostAsync(path.TrimStart('/'), new FormUrlEncodedContent(form));
            return (int)r.StatusCode;
        }

        public void Dispose() { _http.Dispose(); }
    }
}
