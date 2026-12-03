// 后台联调：用客户端真实的 RdpTab（真实的远程桌面控件）经本机 Gate 连接一台真实的 Windows，自动跑一遍主要场景。
// 由 rdp-integration.ps1 编译和调用，不要直接运行。
// 参数: <gate_url> <用户名> <密码> <管理员> <管理员密码> <gate.exe> <config.json> <gate 进程 ID> <Windows 账号>
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Windows.Automation;
using System.Windows.Forms;
using AxMSTSCLib;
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

        // 和 Yunway.exe 一样：启用视觉样式，程序清单（编译时用客户端的 app.manifest）声明通用控件 6.0。
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        DialogWatcher.Start();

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
        Info("登录 Gate 成功，服务器 " + _srv.Name + "，Windows 账号 " + _winUser);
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
        Section("1. 首次连接：Gate 先核对 Windows 证书并记录指纹，客户端经本机 TLS 转发连接、不输入密码直接登录");
        using (var admin = await Admin.Login(_gateUrl, _adminUser, _adminPass))
        {
            await admin.Get("/admin/sessions");
            int code = await admin.Post("/admin/servers/" + _srv.Id + "/pubkey/reset");
            Info("控制台重置证书指纹（模拟首次连接）: HTTP " + code);
        }
        Check(await AdminFingerprint() == null, "连接前 Gate 上没有这台服务器的证书指纹");

        if (!await ConnectAndWait("登录 Windows 成功（密码由客户端自动填写）")) return false;
        _sessionId = WinSessionId();
        Info("Windows 会话: " + WinSession());
        await VerifyRestoredViewport();

        _fingerprint = await AdminFingerprint();
        Check(_fingerprint != null, "Gate 记录了 Windows 远程桌面证书的公钥指纹 " + Short(_fingerprint));
        var local = LocalRdpCertFingerprints();
        Info("本机证书: " + (local.Count == 0 ? "（没有读到）" : string.Join("；", local.Values)));
        Check(_fingerprint != null && local.ContainsKey(_fingerprint),
            "和本机远程桌面证书按运维手册的 PowerShell 方法算出的指纹一致");
        var probe = RunGate("server", "probe", "-config", _gateConfig, "-name", _srv.Id);
        Check(probe.Item1 == 0 && _fingerprint != null && probe.Item2.Contains(_fingerprint) && probe.Item2.Contains("NLA") &&
              probe.Item2.Contains("一致"), "命令行 server probe 显示同样的指纹、NLA、和记录一致");
        if (probe.Item1 != 0) Info(probe.Item2);
        return await DisconnectAndWait();
    }

    private static async Task VerifyRestoredViewport()
    {
        var form = _tab.FindForm();
        var original = form.ClientSize;
        var rdp = _tab.Controls.OfType<AxMsRdpClient9NotSafeForScripting>().Single();
        Size reported = Size.Empty;
        IMsTscAxEvents_OnRemoteDesktopSizeChangeEventHandler changed =
            (sender, e) => reported = new Size(e.width, e.height);
        rdp.OnRemoteDesktopSizeChange += changed;
        try
        {
            _tab.Visible = false;
            form.ClientSize = new Size(original.Width - 96, original.Height - 72);
            _tab.Visible = true;
            var expected = new Size(_tab.ClientSize.Width & ~3, _tab.ClientSize.Height);
            Check(await WaitFor(() => Task.FromResult(reported == expected), 10),
                "恢复后台桌面后，Windows 实际报告 " + reported + "，期望 " + expected);
            Check(LoggedIn && WinSessionId() == _sessionId, "调整显示后仍使用原 Windows 会话");
        }
        finally
        {
            rdp.OnRemoteDesktopSizeChange -= changed;
            form.ClientSize = original;
        }
    }

    private static async Task<bool> SecondConnect()
    {
        Section("2. 再次连接：Gate 核对证书一致，回到原来的 Windows 会话");
        if (!await ConnectAndWait("登录成功，没有因为证书比对被拦下")) return false;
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
        Section("4. Windows 证书和记录的不一致（模拟服务器被冒充）：Gate 拒绝发令牌并告警，客户端不连接");
        if (string.IsNullOrEmpty(_fingerprint)) { Fail("没有记录到指纹，跳过"); return; }
        var fake = _fingerprint.Substring(0, _fingerprint.Length - 1) + (_fingerprint.EndsWith("0") ? "1" : "0");
        var set = RunGate("server", "edit", "-config", _gateConfig, "-name", _srv.Id, "-pubkey", fake);
        Check(set.Item1 == 0, "用命令行把 Gate 记录的指纹改成只差最后一位的假值（…" + fake.Substring(fake.Length - 8) + "，正确的是 …" +
            _fingerprint.Substring(_fingerprint.Length - 8) + "）");
        History.Clear();
        await _tab.ConnectAsync();
        await WaitFor(() => Task.FromResult(Ended), 60);
        Check(_tab.State == RdpState.Error && (_tab.StatusText ?? "").Contains("证书和以前记录的不一致"), "提示服务器证书不一致，拒绝连接");
        Check(!History.Exists(h => h.Contains("正在连接 ") || h.Contains("加密连接")), "客户端没有发起远程桌面连接");
        Check(await AdminFingerprint() == fake, "Gate 上记录的指纹没有被改动");
        var restore = RunGate("server", "edit", "-config", _gateConfig, "-name", _srv.Id, "-pubkey", _fingerprint);
        Check(restore.Item1 == 0, "把指纹改回正确的值");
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
        StartGate();
        Info("已重新启动 Gate");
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

    /// <summary>
    /// 重新启动 Gate。经 cmd 启动、由 cmd 把输出写进日志文件：如果直接用 Process.Start 并重定向输出，
    /// Gate 会继承本程序的标准输出管道，本程序退出后调用它的 PowerShell 一直等不到管道关闭。
    /// </summary>
    private static void StartGate()
    {
        var logPath = Path.Combine(Path.GetDirectoryName(_gateConfig), "gate-restart.log");
        var psi = new ProcessStartInfo(Environment.GetEnvironmentVariable("ComSpec") ?? "cmd.exe",
            "/c \"\"" + _gateExe + "\" serve -config \"" + _gateConfig + "\" >> \"" + logPath + "\" 2>&1\"")
        {
            UseShellExecute = true, // 不继承本程序的句柄
            WindowStyle = ProcessWindowStyle.Hidden,
        };
        Process.Start(psi);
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
                // 没有控制台窗口时 query.exe 按系统的 OEM 代码页（中文系统是 GBK）输出
                StandardOutputEncoding = Encoding.GetEncoding(System.Globalization.CultureInfo.CurrentCulture.TextInfo.OEMCodePage),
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

    /// <summary>控制台服务器页面上显示的证书指纹；没有记录时返回 null。</summary>
    private static async Task<string> AdminFingerprint()
    {
        using (var admin = await Admin.Login(_gateUrl, _adminUser, _adminPass))
        {
            var html = await admin.Get("/admin/servers/" + _srv.Id);
            var m = Regex.Match(html, "<code class=\"wrap\">([0-9a-f]{64})</code>");
            return m.Success ? m.Groups[1].Value : null;
        }
    }

    /// <summary>
    /// 本机远程桌面证书的公钥指纹：SHA-256(证书.PublicKey.EncodedKeyValue.RawData)，和 docs/operations.md 里
    /// 让管理员在 Windows 上核对指纹的 PowerShell 写法一样。返回 指纹 → 说明。
    /// </summary>
    private static Dictionary<string, string> LocalRdpCertFingerprints()
    {
        var result = new Dictionary<string, string>();
        foreach (var name in new[] { "Remote Desktop", "My" })
        {
            try
            {
                var st = new System.Security.Cryptography.X509Certificates.X509Store(name,
                    System.Security.Cryptography.X509Certificates.StoreLocation.LocalMachine);
                st.Open(System.Security.Cryptography.X509Certificates.OpenFlags.ReadOnly);
                foreach (var c in st.Certificates)
                {
                    using (var sha = SHA256.Create())
                    {
                        var h = sha.ComputeHash(c.PublicKey.EncodedKeyValue.RawData);
                        var sb = new StringBuilder();
                        foreach (var b in h) sb.Append(b.ToString("x2"));
                        result[sb.ToString()] = name + "\\" + c.Subject + " " + Short(sb.ToString());
                    }
                }
                st.Close();
            }
            catch (Exception ex) { Info("读取证书库 " + name + " 失败: " + ex.Message); }
        }
        return result;
    }

    /// <summary>运行 Gate 命令行（输出是 UTF-8），返回 (退出码, 输出)。</summary>
    private static Tuple<int, string> RunGate(params string[] args)
    {
        var sb = new StringBuilder();
        foreach (var a in args) sb.Append(sb.Length == 0 ? "" : " ").Append('"').Append(a).Append('"');
        var psi = new ProcessStartInfo(_gateExe, sb.ToString())
        {
            UseShellExecute = false,
            CreateNoWindow = true,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            StandardOutputEncoding = Encoding.UTF8,
            StandardErrorEncoding = Encoding.UTF8,
        };
        using (var p = Process.Start(psi))
        {
            var err = p.StandardError.ReadToEndAsync();
            var output = p.StandardOutput.ReadToEnd();
            p.WaitForExit();
            return Tuple.Create(p.ExitCode, output + err.Result);
        }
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

    /// <summary>
    /// 远程桌面控件遇到身份验证错误等情况会自己弹出提示框（模态），后台运行时没人点，测试会卡住。
    /// 这里在后台线程里找本进程的对话框，记下标题和内容后点"确定"关掉。
    /// </summary>
    private static class DialogWatcher
    {
        public static readonly List<string> Seen = new List<string>();
        /// <summary>设置环境变量 YW_DEBUG_WINDOWS=1 时打印本进程新出现的每个顶层窗口。</summary>
        private static readonly bool Debug = Environment.GetEnvironmentVariable("YW_DEBUG_WINDOWS") == "1";

        private delegate bool EnumProc(IntPtr hwnd, IntPtr lParam);
        [DllImport("user32.dll")] private static extern bool EnumWindows(EnumProc cb, IntPtr lParam);
        [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint pid);
        [DllImport("user32.dll")] private static extern bool IsWindowVisible(IntPtr hwnd);
        [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetClassName(IntPtr hwnd, StringBuilder sb, int max);
        [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetWindowText(IntPtr hwnd, StringBuilder sb, int max);
        [DllImport("user32.dll")] private static extern bool PostMessage(IntPtr hwnd, uint msg, IntPtr w, IntPtr l);

        public static void Start()
        {
            var t = new System.Threading.Thread(Loop) { IsBackground = true, Name = "DialogWatcher" };
            t.SetApartmentState(System.Threading.ApartmentState.MTA);
            t.Start();
        }

        private static void Loop()
        {
            uint me = (uint)Process.GetCurrentProcess().Id;
            var reported = new HashSet<IntPtr>();
            var known = new HashSet<IntPtr>();
            while (true)
            {
                System.Threading.Thread.Sleep(500);
                var found = new List<IntPtr>();
                EnumWindows((h, l) =>
                {
                    uint pid;
                    GetWindowThreadProcessId(h, out pid);
                    if (pid != me) return true;
                    var cls = new StringBuilder(64);
                    GetClassName(h, cls, cls.Capacity);
                    bool visible = IsWindowVisible(h);
                    if (Debug && known.Add(h))
                    {
                        var t = new StringBuilder(256);
                        GetWindowText(h, t, t.Capacity);
                        Console.WriteLine(string.Format("    [{0,6:0.0}s] [窗口] {1} 「{2}」{3}", Clock.Elapsed.TotalSeconds, cls, t, visible ? "" : "（隐藏）"));
                    }
                    // 后台会话里窗口都报告为"不可见"，所以不看可见性：本进程的 #32770 窗口都是控件弹出的对话框
                    if (cls.ToString() == "#32770") found.Add(h);
                    return true;
                }, IntPtr.Zero);
                foreach (var h in found)
                {
                    bool first = reported.Add(h);
                    // UI 自动化在没有交互桌面的会话里可能卡住，放到单独线程里限时执行
                    var worker = new System.Threading.Thread(() =>
                    {
                        try { Handle(h, first); }
                        catch (Exception ex) { Console.WriteLine("    [对话框] 处理失败: " + ex.Message); }
                    }) { IsBackground = true };
                    worker.SetApartmentState(System.Threading.ApartmentState.MTA);
                    worker.Start();
                    if (!worker.Join(8000))
                    {
                        var title = new StringBuilder(256);
                        GetWindowText(h, title, title.Capacity);
                        Console.WriteLine("    [对话框] 「" + title + "」读取内容超时，直接关闭");
                        Close(h);
                    }
                }
            }
        }

        /// <summary>关闭对话框：控件用的是 TaskDialog，不响应 WM_CLOSE，要用 TDM_CLICK_BUTTON 模拟点"确定"。</summary>
        private static void Close(IntPtr h)
        {
            const uint TDM_CLICK_BUTTON = 0x0400 + 102;
            PostMessage(h, TDM_CLICK_BUTTON, (IntPtr)1 /* IDOK */, IntPtr.Zero);
            PostMessage(h, TDM_CLICK_BUTTON, (IntPtr)2 /* IDCANCEL */, IntPtr.Zero);
            PostMessage(h, 0x0010 /* WM_CLOSE */, IntPtr.Zero, IntPtr.Zero);
        }

        private static void Handle(IntPtr h, bool first)
        {
            var title = new StringBuilder(256);
            GetWindowText(h, title, title.Capacity);
            var el = AutomationElement.FromHandle(h);
            var texts = new List<string>();
            AutomationElement ok = null, anyButton = null;
            foreach (AutomationElement c in el.FindAll(TreeScope.Descendants, Condition.TrueCondition))
            {
                var name = (c.Current.Name ?? "").Trim();
                if (c.Current.ControlType == ControlType.Button)
                {
                    if (anyButton == null) anyButton = c;
                    if (name == "确定" || name == "OK" || name == "关闭" || name == "Close") ok = c;
                }
                else if (name.Length > 0 && !texts.Contains(name))
                {
                    texts.Add(name);
                }
            }
            if (first)
            {
                var line = "控件弹出对话框「" + title + "」: " + string.Join(" / ", texts);
                lock (Seen) Seen.Add(line);
                Console.WriteLine(string.Format("    [{0,6:0.0}s] {1}", Clock.Elapsed.TotalSeconds, line));
            }
            object p;
            var btn = ok ?? anyButton;
            if (btn != null && btn.TryGetCurrentPattern(InvokePattern.Pattern, out p)) ((InvokePattern)p).Invoke();
            else Close(h);
        }
    }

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
