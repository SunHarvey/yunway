using System;
using System.ComponentModel;
using System.Drawing;
using System.Threading.Tasks;
using System.Windows.Forms;
using AxMSTSCLib;
using MSTSCLib;
using Yunway.Client.Models;
using Yunway.Client.Services;

namespace Yunway.Client.Rdp
{
    public enum RdpState
    {
        Idle,
        Connecting,
        Connected,
        Disconnected,
        Error,
    }

    /// <summary>
    /// 一个标签页里的远程桌面：封装微软远程桌面控件（mstscax.dll），
    /// 负责领令牌、自动填密码、密码错误时重新同步、网络中断后自动重连、公钥指纹比对、跟随窗口调整分辨率。
    /// </summary>
    public sealed class RdpTab : UserControl
    {
        // PerformanceFlags（TS_PERF_*）
        private const int PerfDisableWallpaper = 0x1;
        private const int PerfDisableFullWindowDrag = 0x2;
        private const int PerfDisableMenuAnimations = 0x4;
        private const int PerfEnableFontSmoothing = 0x80;
        private const int PerfEnableDesktopComposition = 0x100;

        private const int MaxAutoReconnect = 5;

        private readonly ServerItem _server;
        private readonly ApiClient _api;
        private readonly SyncService _sync;
        private readonly AppSettings _settings;

        private readonly AxMsRdpClient9NotSafeForScripting _rdp;
        private readonly Panel _overlay;
        private readonly Label _statusLabel;
        private readonly Button _connectButton;
        private readonly Timer _resizeTimer;

        private bool _userDisconnect;     // 本地主动断开（关闭标签、闲置断开），不自动重连
        private bool _loginComplete;      // 本次连接已经登录成功
        private bool _credRetried;        // 本次连接已因密码错误重新同步过一次
        private bool _connectInFlight;
        private int _reconnectAttempts;
        private bool _autoReconnecting;   // 正处在网络中断后的自动重连过程中（直到重新登录成功或放弃）
        private bool _pubkeyRejected;
        private bool _disposed;
        private Size _lastSessionSize;

        public event EventHandler StateChanged;

        public RdpState State { get; private set; }
        public string StatusText { get; private set; }
        public ServerItem Server { get { return _server; } }

        /// <summary>因为在后台闲置而被自动断开（切回来时自动重连）。</summary>
        public bool IdleDisconnected { get; private set; }

        /// <summary>最后一次在前台的时间（由主窗口维护）。</summary>
        public DateTime LastActive { get; set; }

        public RdpTab(ServerItem server, ApiClient api, SyncService sync, AppSettings settings)
        {
            _server = server;
            _api = api;
            _sync = sync;
            _settings = settings;
            LastActive = DateTime.Now;
            Dock = DockStyle.Fill;
            BackColor = Color.FromArgb(32, 33, 36);

            _rdp = new AxMsRdpClient9NotSafeForScripting();
            ((ISupportInitialize)_rdp).BeginInit();
            _rdp.Dock = DockStyle.Fill;
            _rdp.Enabled = true;
            Controls.Add(_rdp);
            ((ISupportInitialize)_rdp).EndInit();

            _rdp.OnConnected += Rdp_OnConnected;
            _rdp.OnLoginComplete += Rdp_OnLoginComplete;
            _rdp.OnDisconnected += Rdp_OnDisconnected;
            _rdp.OnLogonError += Rdp_OnLogonError;
            _rdp.OnFatalError += Rdp_OnFatalError;
            _rdp.OnReceivedTSPublicKey += Rdp_OnReceivedTSPublicKey;

            // 没有连上时显示在远程桌面上方的状态面板
            _overlay = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(32, 33, 36) };
            _statusLabel = new Label
            {
                AutoSize = false,
                ForeColor = Color.Gainsboro,
                Font = new Font("Microsoft YaHei UI", 11F),
                TextAlign = ContentAlignment.MiddleCenter,
                Dock = DockStyle.Fill,
            };
            _connectButton = new Button
            {
                Text = "连接",
                Width = 140,
                Height = 36,
                FlatStyle = FlatStyle.System,
                Font = new Font("Microsoft YaHei UI", 10F),
            };
            _connectButton.Click += async (s, e) => await ConnectAsync();
            var buttonRow = new Panel { Dock = DockStyle.Bottom, Height = 120 };
            buttonRow.Controls.Add(_connectButton);
            buttonRow.Resize += (s, e) => _connectButton.Location = new Point((buttonRow.Width - _connectButton.Width) / 2, 10);
            _overlay.Controls.Add(_statusLabel);
            _overlay.Controls.Add(buttonRow);
            Controls.Add(_overlay);
            _overlay.BringToFront();

            _resizeTimer = new Timer { Interval = 600 };
            _resizeTimer.Tick += (s, e) => { _resizeTimer.Stop(); ApplySessionSize(); };

            SetState(RdpState.Idle, _server.Name);
        }

        private bool RdpConnected
        {
            get
            {
                try { return _rdp.Created && _rdp.Connected != 0; }
                catch (Exception) { return false; }
            }
        }

        // ---------------- 连接 ----------------

        /// <summary>用户发起的连接（双击服务器、点击"连接"、切回闲置断开的标签）。</summary>
        public Task ConnectAsync()
        {
            _reconnectAttempts = 0;
            _autoReconnecting = false;
            _credRetried = false;
            return DoConnectAsync(false);
        }

        private async Task DoConnectAsync(bool forceCredRefresh)
        {
            if (_disposed || _connectInFlight || RdpConnected) return;
            _connectInFlight = true;
            _userDisconnect = false;
            _pubkeyRejected = false;
            IdleDisconnected = false;
            SetState(RdpState.Connecting, "正在获取连接授权…");
            try
            {
                var cred = await _sync.GetCredentialAsync(_server.Id, forceCredRefresh);
                var conn = await _api.ConnectAsync(_server.Id);
                if (_disposed || _userDisconnect) return;
                Configure(cred, conn);
                SetState(RdpState.Connecting, "正在连接 " + _server.Name + "…");
                Log.Write("连接 " + _server.Name + " 经 " + conn.Host + ":" + conn.Port + "，Windows 账号 " + cred.Username);
                _rdp.Connect();
            }
            catch (ApiException ex)
            {
                Log.Write("连接 " + _server.Name + " 失败: " + ex.Code + " " + ex.Message);
                // 自动重连时 Gate 暂时连不上（网络还没恢复、Gate 正在重启），继续按退避时间重试。
                if (_autoReconnecting && (ex.StatusCode == 0 || ex.StatusCode >= 500) && ScheduleReconnect())
                    return;
                _autoReconnecting = false;
                if (ex.Code == "no_credential")
                    SetState(RdpState.Error, "这台服务器还没有配置 Windows 账号，请联系管理员。");
                else if (ex.Code == "kicked")
                    SetState(RdpState.Error, ex.Message);
                else if (ex.IsUnauthorized)
                    SetState(RdpState.Error, "登录已失效，请重新登录云栈后再连接。");
                else if (ex.StatusCode == 404)
                    SetState(RdpState.Error, "你已经没有这台服务器的权限，请联系管理员。");
                else
                    SetState(RdpState.Error, ex.Message);
            }
            catch (Exception ex)
            {
                Log.Write("连接 " + _server.Name + " 异常: " + ex);
                SetState(RdpState.Error, "连接失败：" + ex.Message);
            }
            finally
            {
                _connectInFlight = false;
            }
        }

        private void Configure(StoredCredential cred, ConnectResponse conn)
        {
            if (!_rdp.Created) _rdp.CreateControl();

            var current = _sync.Find(_server.Id) ?? _server;
            bool pinning = _sync.PubkeyPolicy == "tofu";

            _rdp.Server = conn.Host;
            string domain, user;
            SplitUser(cred.Username, out domain, out user);
            _rdp.UserName = user;
            _rdp.Domain = domain;

            var size = DesktopSize();
            _rdp.DesktopWidth = size.Width;
            _rdp.DesktopHeight = size.Height;
            _lastSessionSize = size;
            _rdp.ColorDepth = 32;
            _rdp.ConnectingText = "正在连接 " + _server.Name + "…";
            _rdp.DisconnectedText = "已断开";
            _rdp.FullScreenTitle = "云栈 - " + _server.Name;

            var adv = _rdp.AdvancedSettings9;
            adv.RDPPort = conn.Port;
            // 云栈令牌放在 loadbalanceinfo 里，Gate 据此把连接转到对应的 Windows。
            adv.LoadBalanceInfo = LoadBalanceInfo.Encode(conn.Token);
            // 令牌只能用一次，控件自带的自动重连会重复使用旧令牌，所以关闭，由云栈自己领新令牌重连。
            adv.EnableAutoReconnect = false;
            adv.RedirectClipboard = true;
            adv.SmartSizing = false;
            adv.Compress = 1;
            adv.EnableWindowsKey = 1;
            adv.GrabFocusOnConnect = true;
            adv.PerformanceFlags = _settings.ReduceVisualEffects
                ? PerfDisableWallpaper | PerfDisableFullWindowDrag | PerfDisableMenuAnimations | PerfEnableFontSmoothing
                : PerfEnableFontSmoothing | PerfEnableDesktopComposition;
            // 自动检测网络状况（RDP 8 及以上）
            adv.BandwidthDetection = true;
            adv.NetworkConnectionType = 7;
            // 开启公钥比对时由云栈校验服务器身份（OnReceivedTSPublicKey），不再弹出证书警告；
            // 否则使用 Windows 默认行为：证书无法验证时提示用户。
            adv.NotifyTSPublicKey = pinning;
            adv.AuthenticationLevel = pinning ? 0u : 2u;

            var ocx = _rdp.GetOcx();
            ((IMsTscNonScriptable)ocx).ClearTextPassword = cred.Password;
            var ns = ocx as IMsRdpClientNonScriptable5;
            if (ns != null)
            {
                ns.EnableCredSspSupport = true;        // 网络级别身份验证（NLA）
                ns.NegotiateSecurityLayer = true;
                ns.PromptForCredentials = false;       // 密码由云栈填写，不弹出输入框
                ns.AllowPromptingForCredentials = false;
                ns.AllowCredentialSaving = false;
            }
            if (!pinning && string.IsNullOrEmpty(current.PubkeyFingerprint))
                Log.Write("服务器 " + _server.Name + " 未开启公钥比对");
        }

        private static void SplitUser(string full, out string domain, out string user)
        {
            domain = "";
            user = full ?? "";
            int i = user.IndexOf('\\');
            if (i > 0)
            {
                domain = user.Substring(0, i);
                user = user.Substring(i + 1);
            }
        }

        private Size DesktopSize()
        {
            int w = ClientSize.Width, h = ClientSize.Height;
            if (w < 640 || h < 480)
            {
                var scr = Screen.FromControl(this).WorkingArea;
                w = scr.Width;
                h = scr.Height - 80;
            }
            w = Math.Max(640, Math.Min(8192, w)) & ~3; // 宽度取 4 的倍数，兼容旧版本服务器
            h = Math.Max(480, Math.Min(8192, h));
            return new Size(w, h);
        }

        // ---------------- 断开 ----------------

        /// <summary>主动断开。idle 为 true 表示后台闲置自动断开，切回来时会自动重连。</summary>
        public void Disconnect(bool idle)
        {
            _userDisconnect = true;
            IdleDisconnected = idle;
            if (RdpConnected)
            {
                try { _rdp.Disconnect(); }
                catch (Exception ex) { Log.Write("断开失败: " + ex.Message); }
            }
            else
            {
                SetState(RdpState.Disconnected, idle ? "闲置时已自动断开，点击\"连接\"即可回到原来的桌面。" : "已断开。");
            }
        }

        public void ToggleFullScreen()
        {
            if (RdpConnected) _rdp.FullScreen = !_rdp.FullScreen;
        }

        public void ExitFullScreen()
        {
            if (RdpConnected && _rdp.FullScreen) _rdp.FullScreen = false;
        }

        public void FocusSession()
        {
            if (RdpConnected) _rdp.Focus();
        }

        // ---------------- 控件事件 ----------------

        private void Rdp_OnConnected(object sender, EventArgs e)
        {
            SetState(RdpState.Connected, "正在登录 " + _server.Name + "…");
        }

        private void Rdp_OnLoginComplete(object sender, EventArgs e)
        {
            _loginComplete = true;
            _reconnectAttempts = 0;
            _autoReconnecting = false;
            _credRetried = false;
            Log.Write("已登录 " + _server.Name);
            SetState(RdpState.Connected, _server.Name);
            // 连接时窗口大小可能已经变了，补一次分辨率调整。
            _resizeTimer.Stop();
            _resizeTimer.Start();
        }

        private void Rdp_OnLogonError(object sender, IMsTscAxEvents_OnLogonErrorEvent e)
        {
            Log.Write(_server.Name + " 登录错误 " + e.lError);
        }

        private void Rdp_OnFatalError(object sender, IMsTscAxEvents_OnFatalErrorEvent e)
        {
            Log.Write(_server.Name + " 控件严重错误 " + e.errorCode);
            SetState(RdpState.Error, "远程桌面控件发生错误（代码 " + e.errorCode + "），请关闭标签后重试。");
        }

        /// <summary>收到服务器公钥时触发（NotifyTSPublicKey 开启时）。返回 true 继续登录，false 中断连接。</summary>
        private bool Rdp_OnReceivedTSPublicKey(object sender, IMsTscAxEvents_OnReceivedTSPublicKeyEvent e)
        {
            var fp = PublicKeyFingerprint.Compute(e.publicKey);
            var current = _sync.Find(_server.Id) ?? _server;
            var expected = current.PubkeyFingerprint;
            if (!string.IsNullOrEmpty(expected))
            {
                bool ok = string.Equals(fp, expected, StringComparison.OrdinalIgnoreCase);
                if (!ok)
                {
                    _pubkeyRejected = true;
                    Log.Write(_server.Name + " 公钥指纹不一致: 收到 " + fp + "，应为 " + expected);
                    ReportFingerprint(fp); // 让 Gate 记审计并告警
                }
                return ok;
            }
            // 还没有记录：首次信任，本次继续连接，同时上报 Gate 记录下来。
            ReportFingerprint(fp);
            return true;
        }

        private async void ReportFingerprint(string fp)
        {
            try
            {
                var r = await _api.ReportPubkeyAsync(_server.Id, fp);
                if (r.Status == "pinned" || r.Status == "match")
                {
                    _sync.SetFingerprint(_server.Id, fp);
                }
                else if (r.Status == "mismatch" && !_pubkeyRejected)
                {
                    // 另一台电脑已经记录了不同的指纹：中断本次连接。
                    _pubkeyRejected = true;
                    if (RdpConnected) _rdp.Disconnect();
                }
            }
            catch (Exception ex)
            {
                Log.Write("上报公钥指纹失败: " + ex.Message);
            }
        }

        private void Rdp_OnDisconnected(object sender, IMsTscAxEvents_OnDisconnectedEvent e)
        {
            int reason = e.discReason;
            bool wasLoggedIn = _loginComplete;
            _loginComplete = false;
            Log.Write(_server.Name + " 断开，原因 " + reason + (wasLoggedIn ? "（已登录）" : "（未登录）"));
            if (_disposed) return;

            if (_userDisconnect)
            {
                SetState(RdpState.Disconnected, IdleDisconnected
                    ? "闲置时已自动断开，点击\"连接\"即可回到原来的桌面。"
                    : "已断开。");
                return;
            }
            if (_pubkeyRejected)
            {
                SetState(RdpState.Error, "服务器的身份与之前记录的不一致，已中断连接。\n" +
                    "如果这台服务器重装过系统或更换过证书，请联系管理员在控制台重置公钥指纹；否则可能存在安全风险。");
                return;
            }
            if (reason == DisconnectReasons.LogonFailure && !_credRetried)
            {
                // 密码可能已在控制台修改（或自动改密），重新同步一次再试。
                _credRetried = true;
                _sync.ForgetCredential(_server.Id);
                SetState(RdpState.Connecting, "Windows 密码可能已更新，正在重新同步账号…");
                RetryLater(TimeSpan.FromMilliseconds(500), true);
                return;
            }
            // 已登录的会话因网络中断断开，或者自动重连的这一次又因网络失败，领新令牌再试。
            if ((wasLoggedIn || _autoReconnecting) && DisconnectReasons.IsNetworkError(reason) && ScheduleReconnect())
                return;
            _autoReconnecting = false;
            switch (reason)
            {
                case DisconnectReasons.LocalNotError:
                    SetState(RdpState.Disconnected, "已断开。");
                    return;
                case DisconnectReasons.RemoteByUser:
                    SetState(RdpState.Disconnected, "已在远程桌面里注销或断开。");
                    return;
                case DisconnectReasons.ByServer:
                    SetState(RdpState.Disconnected, "被服务器断开（可能是管理员操作或会话超时）。");
                    return;
            }
            string msg = DisconnectReasons.Friendly(reason);
            if (msg == null)
            {
                try
                {
                    msg = _rdp.GetErrorDescription((uint)reason, (uint)_rdp.ExtendedDisconnectReason);
                }
                catch (Exception)
                {
                    msg = "连接已断开。";
                }
            }
            SetState(RdpState.Error, msg + "\n（错误代码 " + reason + "）");
        }

        /// <summary>安排下一次自动重连（等待时间 2、4、8、16、30 秒）。次数用完或关闭了自动重连时返回 false。</summary>
        private bool ScheduleReconnect()
        {
            if (!_settings.AutoReconnect || _reconnectAttempts >= MaxAutoReconnect)
            {
                _autoReconnecting = false;
                return false;
            }
            _autoReconnecting = true;
            _reconnectAttempts++;
            int seconds = Math.Min(30, 1 << _reconnectAttempts);
            SetState(RdpState.Connecting, string.Format("网络中断，{0} 秒后第 {1} 次自动重连…", seconds, _reconnectAttempts));
            RetryLater(TimeSpan.FromSeconds(seconds), false);
            return true;
        }

        private async void RetryLater(TimeSpan delay, bool forceCredRefresh)
        {
            await Task.Delay(delay);
            if (_disposed || _userDisconnect || RdpConnected) return;
            await DoConnectAsync(forceCredRefresh);
        }

        // ---------------- 界面 ----------------

        private void SetState(RdpState state, string text)
        {
            if (_disposed) return;
            if (InvokeRequired)
            {
                BeginInvoke(new Action(() => SetState(state, text)));
                return;
            }
            State = state;
            StatusText = text;
            bool showOverlay = state != RdpState.Connected;
            _statusLabel.Text = text;
            _statusLabel.ForeColor = state == RdpState.Error ? Color.FromArgb(255, 138, 128) : Color.Gainsboro;
            _connectButton.Visible = state == RdpState.Idle || state == RdpState.Disconnected || state == RdpState.Error;
            _connectButton.Text = state == RdpState.Idle ? "连接" : "重新连接";
            _overlay.Visible = showOverlay;
            if (showOverlay) _overlay.BringToFront();
            else _rdp.BringToFront();
            var h = StateChanged;
            if (h != null) h(this, EventArgs.Empty);
        }

        protected override void OnResize(EventArgs e)
        {
            base.OnResize(e);
            if (_resizeTimer != null && State == RdpState.Connected)
            {
                _resizeTimer.Stop();
                _resizeTimer.Start();
            }
        }

        /// <summary>窗口大小变化后，让远程会话调整到新的分辨率（需要 Windows Server 2012 R2 / Windows 8.1 及以上）。</summary>
        private void ApplySessionSize()
        {
            if (!_loginComplete || !RdpConnected) return;
            try
            {
                if (_rdp.FullScreen) return;
                var size = DesktopSize();
                if (size == _lastSessionSize) return;
                _rdp.UpdateSessionDisplaySettings((uint)size.Width, (uint)size.Height,
                    (uint)size.Width, (uint)size.Height, 0, 100, 100);
                _lastSessionSize = size;
            }
            catch (Exception ex)
            {
                Log.Write("调整分辨率失败（服务器可能不支持）: " + ex.Message);
            }
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing && !_disposed)
            {
                _disposed = true;
                _resizeTimer.Dispose();
                try
                {
                    if (RdpConnected) _rdp.Disconnect();
                }
                catch (Exception) { }
                try { _rdp.Dispose(); } catch (Exception) { }
            }
            base.Dispose(disposing);
        }
    }
}
