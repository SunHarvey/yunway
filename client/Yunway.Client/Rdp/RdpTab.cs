using System;
using System.ComponentModel;
using System.Drawing;
using System.Threading.Tasks;
using CancellationToken = System.Threading.CancellationToken;
using CancellationTokenSource = System.Threading.CancellationTokenSource;
using System.Windows.Forms;
using AxMSTSCLib;
using MSTSCLib;
using Yunway.Client.Forms;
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
    /// 负责领令牌、经本机 TLS 转发连接 Gate、自动填密码、密码错误时重新同步、网络中断后自动重连、跟随窗口调整分辨率。
    /// Windows 的身份由 Gate 核对（领令牌前 Gate 自己连一次 Windows 比对证书公钥，并要求网络级身份验证）。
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
        private readonly TimeSpan _initialConnectBudget = TimeSpan.FromSeconds(90);
        private const int ForwarderTimeoutMs = 15000;

        private readonly ServerItem _server;
        private readonly ApiClient _api;
        private readonly SyncService _sync;
        private readonly AppSettings _settings;

        private AxMsRdpClient9NotSafeForScripting _rdp;
        private AxMsRdpClient9NotSafeForScripting _disconnectedControl;
        private readonly Panel _overlay;
        private readonly Label _statusLabel;
        private readonly Button _connectButton;
        private readonly Timer _resizeTimer;
        private TlsForwarder _forwarder;
        private Task _release = Task.CompletedTask;
        // 断开后等控件确认的最长时间，见 FinishDisconnectAsync。
        private static readonly TimeSpan DisconnectWaitLimit = TimeSpan.FromSeconds(30);
        private bool _nativeConnectStarted;

        private bool _userDisconnect;     // 本地主动断开（关闭标签、闲置断开），不自动重连
        private bool _loginComplete;      // 本次连接已经登录成功
        private bool _credRetried;        // 本次连接已因密码错误重新同步过一次
        private bool _connectInFlight;
        private long _attempt;
        private int _reconnectAttempts;
        private CancellationTokenSource _initialConnectCancellation;
        private bool _autoReconnecting;   // 正处在网络中断后的自动重连过程中（直到重新登录成功或放弃）
        private bool _disposed;
        private Size _reportedDesktopSize;
        private DateTime _nextNetworkLog;
        private bool _verifyingDisplayUpdate;

        public event EventHandler StateChanged;
        public event Action UnexpectedDisconnect;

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

            CreateRdpControl();

            // 没有连上时显示在远程桌面上方的状态面板
            _overlay = new Panel { Dock = DockStyle.Fill, BackColor = Ui.Ice, Padding = new Padding(22) };
            _statusLabel = new Label
            {
                AutoSize = false,
                ForeColor = Ui.Ink,
                Font = Ui.TitleFont,
                TextAlign = ContentAlignment.MiddleCenter,
                Dock = DockStyle.Fill,
            };
            _connectButton = Ui.Button("连接", true);
            _connectButton.MinimumSize = new Size(130, 36);
            _connectButton.Click += async (s, e) =>
            {
                if (State == RdpState.Connecting) Disconnect(false);
                else await ConnectAsync();
            };
            var buttonRow = new Panel { Dock = DockStyle.Bottom, Height = 120 };
            buttonRow.Controls.Add(_connectButton);
            buttonRow.Resize += (s, e) => _connectButton.Location = new Point((buttonRow.Width - _connectButton.Width) / 2, 10);
            _overlay.Controls.Add(_statusLabel);
            _overlay.Controls.Add(buttonRow);
            Controls.Add(_overlay);
            _overlay.BringToFront();

            _resizeTimer = new Timer();
            _resizeTimer.Tick += (s, e) => { _resizeTimer.Stop(); ApplySessionSize(); };
            DpiChangedAfterParent += (s, e) => ScheduleDisplayUpdate();
            VisibleChanged += (s, e) => ScheduleDisplayUpdate();

            SetState(RdpState.Idle, _server.Name);
        }

        private void CreateRdpControl()
        {
            if (_disconnectedControl != null)
            {
                _rdp = _disconnectedControl;
                _disconnectedControl = null;
            }
            else
            {
                _rdp = new AxMsRdpClient9NotSafeForScripting();
                ((ISupportInitialize)_rdp).BeginInit();
                _rdp.Dock = DockStyle.Fill;
                _rdp.Enabled = true;
                Controls.Add(_rdp);
                ((ISupportInitialize)_rdp).EndInit();
            }

            _rdp.OnConnected += Rdp_OnConnected;
            _rdp.OnLoginComplete += Rdp_OnLoginComplete;
            _rdp.OnDisconnected += Rdp_OnDisconnected;
            _rdp.OnLogonError += Rdp_OnLogonError;
            _rdp.OnFatalError += Rdp_OnFatalError;
            _rdp.OnEnterFullScreenMode += Rdp_OnFullScreenChanged;
            _rdp.OnLeaveFullScreenMode += Rdp_OnFullScreenChanged;
            _rdp.OnNetworkStatusChanged += Rdp_OnNetworkStatusChanged;
            _rdp.OnRemoteDesktopSizeChange += Rdp_OnDesktopSizeChanged;
        }

        private bool IsCurrentAttempt(long attempt) => !_disposed && !_userDisconnect && _attempt == attempt;

        private bool IsCurrentControl(object sender) => !_disposed && !_userDisconnect && ReferenceEquals(sender, _rdp);

        private void ReleaseRdpControl(bool reuseAfterDisconnect)
        {
            var control = _rdp;
            _rdp = null;
            var forwarder = _forwarder;
            _forwarder = null;
            if (control == null)
            {
                forwarder?.Dispose();
                return;
            }
            bool started = _nativeConnectStarted;
            _nativeConnectStarted = false;
            control.OnConnected -= Rdp_OnConnected;
            control.OnLoginComplete -= Rdp_OnLoginComplete;
            control.OnDisconnected -= Rdp_OnDisconnected;
            control.OnLogonError -= Rdp_OnLogonError;
            control.OnFatalError -= Rdp_OnFatalError;
            control.OnEnterFullScreenMode -= Rdp_OnFullScreenChanged;
            control.OnLeaveFullScreenMode -= Rdp_OnFullScreenChanged;
            control.OnNetworkStatusChanged -= Rdp_OnNetworkStatusChanged;
            control.OnRemoteDesktopSizeChange -= Rdp_OnDesktopSizeChanged;
            if (!started)
            {
                forwarder?.Dispose();
                DisposeControl(control);
                return;
            }

            _release = FinishDisconnectAsync(control, forwarder, reuseAfterDisconnect);
        }

        private async Task FinishDisconnectAsync(AxMsRdpClient9NotSafeForScripting control,
            TlsForwarder forwarder, bool reuseAfterDisconnect)
        {
            var notice = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
            bool confirmed = true;
            AxMSTSCLib.IMsTscAxEvents_OnDisconnectedEventHandler disconnected = (s, e) => notice.TrySetResult(true);
            control.OnDisconnected += disconnected;
            try
            {
                // 先把清理任务交还给调用方。即使原生断开请求重入消息循环，
                // 关闭标签或重连也能看到同一份尚未完成的任务。
                await Task.Yield();
                try { if (!notice.Task.IsCompleted) control.Disconnect(); }
                catch (Exception ex) { Log.Write(_server.Name + " 请求断开控件：" + ex.Message); }
                finally { forwarder?.Dispose(); }

                // 即使控件在 Disconnect 内同步发出通知，也要先退出 COM 回调和当前消息。
                // 个别取消建连的路径缺少通知；等待控件自己确认已断开。
                // 控件既不发通知、读状态又一直出错时不能无限等：超过上限就直接释放，
                // 否则这个标签再点"连接"没有反应，关闭标签后控件也一直不释放。
                bool reportedWait = false;
                var waited = System.Diagnostics.Stopwatch.StartNew();
                while (!notice.Task.IsCompleted)
                {
                    await Task.WhenAny(notice.Task, Task.Delay(3000));
                    if (notice.Task.IsCompleted) break;
                    try { if (control.Connected == 0) break; }
                    catch (System.Runtime.InteropServices.COMException) { }
                    catch (AxHost.InvalidActiveXStateException) { }
                    if (waited.Elapsed >= DisconnectWaitLimit)
                    {
                        Log.Write(_server.Name + " 远程桌面控件 " + (int)DisconnectWaitLimit.TotalSeconds + " 秒内没有确认断开，直接释放");
                        confirmed = false;
                        break;
                    }
                    if (!reportedWait)
                    {
                        Log.Write(_server.Name + " 正在等待远程桌面控件完成断开");
                        reportedWait = true;
                    }
                }
                await Task.Yield();
            }
            finally { control.OnDisconnected -= disconnected; }

            // 已登录标签反复断开时保留自己的控件。即使 OnDisconnected 已返回，
            // AxHost.Dispose 仍可能阻塞 UI 线程，使其他标签无法处理键鼠输入。
            // 没确认断开的控件状态不明，不再复用。
            if (reuseAfterDisconnect && !_disposed && confirmed)
            {
                try { ((IMsTscNonScriptable)control.GetOcx()).ResetPassword(); }
                catch (Exception ex) { Log.Write(_server.Name + " 清除控件密码失败：" + ex.Message); }
                _disconnectedControl = control;
                Log.Write(_server.Name + " 远程桌面已断开，控件保留至标签关闭");
            }
            else DisposeControl(control);
        }

        private void DisposeControl(AxMsRdpClient9NotSafeForScripting control)
        {
            try
            {
                control.Dispose();
                Log.Write(_server.Name + " 远程桌面控件已释放");
            }
            catch (Exception ex) { Log.Write(_server.Name + " 释放控件失败：" + ex.Message); }
        }

        private bool RdpConnected
        {
            get
            {
                try { return _rdp != null && _rdp.Created && _rdp.Connected != 0; }
                catch (Exception) { return false; }
            }
        }

        // ---------------- 连接 ----------------

        /// <summary>发起连接，或恢复因后台闲置而断开的标签。</summary>
        public async Task ConnectAsync()
        {
            if (!_release.IsCompleted)
            {
                long requestedAt = _attempt;
                await _release;
                if (_attempt != requestedAt || (IdleDisconnected && !Visible)) return;
            }
            if (_disposed || _connectInFlight || RdpConnected || State == RdpState.Connecting) return;
            _attempt++;
            _userDisconnect = false;
            _reconnectAttempts = 0;
            _autoReconnecting = false;
            _credRetried = false;
            _initialConnectCancellation = new CancellationTokenSource();
            _ = WatchInitialBudgetAsync(_initialConnectCancellation, _attempt);
            _initialConnectCancellation.CancelAfter(_initialConnectBudget);
            await DoConnectAsync(false);
        }

        private async Task DoConnectAsync(bool forceCredRefresh)
        {
            if (_disposed || _userDisconnect || _connectInFlight || RdpConnected) return;
            var attempt = _attempt;
            _connectInFlight = true;
            IdleDisconnected = false;
            var cancellationToken = _initialConnectCancellation?.Token ?? CancellationToken.None;
            if (cancellationToken.IsCancellationRequested) { _connectInFlight = false; return; }
            var phase = "https_credential";
            SetState(RdpState.Connecting, "正在获取连接授权…");
            try
            {
                var cred = await _sync.GetCredentialAsync(_server.Id, forceCredRefresh, cancellationToken);
                if (!IsCurrentAttempt(attempt) || cancellationToken.IsCancellationRequested) return;
                phase = "https_connect";
                var conn = await _api.ConnectAsync(_server.Id, cancellationToken);
                if (!IsCurrentAttempt(attempt) || cancellationToken.IsCancellationRequested) return;
                CloseForwarder();
                SetState(RdpState.Connecting, "正在和 Gate 建立加密连接…");
                phase = "gate_transport";
                var fwd = await TlsForwarder.StartAsync(conn.Host, conn.Port, conn.TlsSha256, ForwarderTimeoutMs, cancellationToken);
                if (!IsCurrentAttempt(attempt) || cancellationToken.IsCancellationRequested)
                {
                    fwd.Dispose();
                    return;
                }
                _forwarder = fwd;
                phase = "rdp_control";
                Configure(cred, conn, fwd.LocalPort);
                SetState(RdpState.Connecting, "正在连接 " + _server.Name + "…");
                Log.Write("RDP 开始 server=" + _server.Name + " phase=" + phase + " attempt=" + (_reconnectAttempts + 1));
                _nativeConnectStarted = true;
                _rdp.Connect();
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                // 到期提示或主动取消由预算监视器、Disconnect 负责。
            }
            catch (TlsForwarderException ex)
            {
                if (!IsCurrentAttempt(attempt) || cancellationToken.IsCancellationRequested) return;
                LogConnectFailure(ex.Phase, ex.CertificateRejected ? "certificate_rejected" : ex.NetworkError ? "network" : "transport_rejected");
                if (ex.NetworkError && !ex.CertificateRejected && ScheduleReconnect(ex.Phase))
                    return;
                _autoReconnecting = false;
                SetState(RdpState.Error, ex.Message);
            }
            catch (ApiException ex)
            {
                if (!IsCurrentAttempt(attempt) || cancellationToken.IsCancellationRequested) return;
                LogConnectFailure(phase, "http_" + ex.StatusCode + ":" + ex.Code);
                if (((ex.StatusCode == 0 && (ex.Code == "timeout" || ex.Code == "network")) || ex.StatusCode == 502 || ex.StatusCode == 503 || ex.StatusCode == 504
                    || (_autoReconnecting && ex.StatusCode >= 500)) && ScheduleReconnect(phase))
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
                if (!IsCurrentAttempt(attempt) || cancellationToken.IsCancellationRequested) return;
                LogConnectFailure(phase, ex.GetType().Name);
                SetState(RdpState.Error, "连接失败：" + ex.Message);
            }
            finally
            {
                if (_attempt == attempt) _connectInFlight = false;
            }
        }

        private void Configure(StoredCredential cred, ConnectResponse conn, int localPort)
        {
            if (_rdp == null) CreateRdpControl();
            if (!_rdp.Created) _rdp.CreateControl();

            // 控件连本机转发端口，转发程序用 TLS 连 Gate（conn.Host:conn.Port）。
            _rdp.Server = "127.0.0.1";
            string domain, user;
            WindowsAccount.Split(cred.Username, out domain, out user);
            _rdp.UserName = user;
            _rdp.Domain = domain;

            var size = DesktopSize(false);
            _rdp.DesktopWidth = size.Width;
            _rdp.DesktopHeight = size.Height;
            _reportedDesktopSize = Size.Empty;
            _nextNetworkLog = DateTime.MinValue;
            _rdp.ColorDepth = 32;
            _rdp.ConnectingText = "正在连接 " + _server.Name + "…";
            _rdp.DisconnectedText = "已断开";
            _rdp.FullScreenTitle = "云栈 - " + _server.Name;

            var adv = _rdp.AdvancedSettings9;
            adv.RDPPort = localPort;
            // 云栈令牌放在 loadbalanceinfo 里，Gate 据此把连接转到对应的 Windows。
            adv.LoadBalanceInfo = LoadBalanceInfo.Encode(conn.Token);
            // 令牌只能用一次，控件自带的自动重连会重复使用旧令牌，所以关闭，由云栈自己领新令牌重连。
            adv.EnableAutoReconnect = false;
            adv.RedirectClipboard = true;
            adv.SmartSizing = true; // 动态分辨率协商期间或目标不支持时，仍显示完整桌面。
            adv.Compress = 1;
            adv.EnableWindowsKey = 1;
            adv.GrabFocusOnConnect = false;
            adv.PerformanceFlags = _settings.ReduceVisualEffects
                ? PerfDisableWallpaper | PerfDisableFullWindowDrag | PerfDisableMenuAnimations | PerfEnableFontSmoothing
                : PerfEnableFontSmoothing | PerfEnableDesktopComposition;
            // 自动检测网络状况（RDP 8 及以上）
            adv.BandwidthDetection = true;
            adv.NetworkConnectionType = 7;
            // Windows 一般用自签名证书，控件自己的证书检查只会弹出使用者无法判断的警告，所以不弹；
            // Gate 的指纹预检使用独立连接；实际 RDP 连接只检查 NLA 协商，尚未与预检指纹绑定。
            adv.AuthenticationLevel = 0;

            var ocx = _rdp.GetOcx();
            uint scale = DesktopScale;
            var extended = ocx as IMsRdpExtendedSettings;
            if (extended != null)
            {
                try
                {
                    object desktopScale = scale, deviceScale = DeviceScale(scale);
                    extended.set_Property("DesktopScaleFactor", ref desktopScale);
                    extended.set_Property("DeviceScaleFactor", ref deviceScale);
                }
                catch (System.Runtime.InteropServices.COMException ex)
                {
                    Log.Write("控件未接受初始缩放 " + scale + "%：" + ex.Message);
                }
            }
            Log.Write("RDP 请求显示 " + size.Width + "×" + size.Height + "，缩放 " + scale + "%");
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
        }

        private void CloseForwarder()
        {
            var f = _forwarder;
            _forwarder = null;
            if (f != null) f.Dispose();
        }

        private uint DesktopScale => (uint)Math.Max(100, Math.Min(500, (DeviceDpi * 100 + 48) / 96));

        // RDP 的设备比例只接受 100、140、180，桌面比例则可精确表示 125%、150% 等。
        private static uint DeviceScale(uint scale) => scale >= 180 ? 180u : scale >= 140 ? 140u : 100u;

        private Size DesktopSize(bool fullScreen)
        {
            var area = fullScreen ? Screen.FromControl(this).Bounds.Size : ClientSize;
            // 授权返回时用户可能已切换标签，隐藏的填充控件可能尚未参与最近一次布局。
            if (!fullScreen && !Visible && Parent != null) area = Parent.ClientSize;
            return new Size(Math.Max(200, Math.Min(8192, area.Width)) & ~3,
                Math.Max(200, Math.Min(8192, area.Height)));
        }

        // ---------------- 断开 ----------------

        /// <summary>主动断开。idle 为 true 表示后台闲置自动断开，切回来时会自动重连。</summary>
        public void Disconnect(bool idle)
        {
            if (_disposed) return;
            _attempt++;
            StopInitialBudget();
            _userDisconnect = true;
            _connectInFlight = false;
            _autoReconnecting = false;
            bool reuseAfterDisconnect = _loginComplete;
            _loginComplete = false;
            IdleDisconnected = idle;
            _resizeTimer.Stop();
            ReleaseRdpControl(reuseAfterDisconnect);
            SetState(RdpState.Disconnected, idle ? "闲置时已自动断开，点击\"连接\"即可回到原来的桌面。" : "已断开。");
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
            if (!IsCurrentControl(sender)) return;
            if (!_loginComplete) SetState(RdpState.Connecting, "正在登录 " + _server.Name + "…");
        }

        private void Rdp_OnFullScreenChanged(object sender, EventArgs e)
        {
            if (IsCurrentControl(sender)) ScheduleDisplayUpdate();
        }

        private void Rdp_OnNetworkStatusChanged(object sender, IMsTscAxEvents_OnNetworkStatusChangedEvent e)
        {
            if (!IsCurrentControl(sender) || e.rtt <= 0 || DateTime.UtcNow < _nextNetworkLog) return;
            _nextNetworkLog = DateTime.UtcNow.AddSeconds(30);
            Log.Write("RDP 网络 " + _server.Name + "，往返 " + e.rtt + " ms，质量等级 " + e.qualityLevel);
        }

        private void Rdp_OnDesktopSizeChanged(object sender, IMsTscAxEvents_OnRemoteDesktopSizeChangeEvent e)
        {
            if (!IsCurrentControl(sender)) return;
            _reportedDesktopSize = new Size(e.width, e.height);
            Log.Write("RDP 远端报告桌面 " + _server.Name + " " + e.width + "×" + e.height);
        }

        private void Rdp_OnLoginComplete(object sender, EventArgs e)
        {
            if (!IsCurrentControl(sender) || _initialConnectCancellation?.IsCancellationRequested == true) return;
            _loginComplete = true;
            _reconnectAttempts = 0;
            _autoReconnecting = false;
            _credRetried = false;
            Log.Write("已登录 " + _server.Name);
            SetState(RdpState.Connected, _server.Name);
            // 连接时窗口大小可能已经变了，补一次分辨率调整。
            ScheduleDisplayUpdate();
        }

        private void Rdp_OnLogonError(object sender, IMsTscAxEvents_OnLogonErrorEvent e)
        {
            if (!IsCurrentControl(sender)) return;
            Log.Write(_server.Name + " 登录错误 " + e.lError);
        }

        private void Rdp_OnFatalError(object sender, IMsTscAxEvents_OnFatalErrorEvent e)
        {
            if (!IsCurrentControl(sender)) return;
            Log.Write(_server.Name + " 控件严重错误 " + e.errorCode);
            SetState(RdpState.Error, "远程桌面控件发生错误（代码 " + e.errorCode + "），请关闭标签后重试。");
        }

        private void Rdp_OnDisconnected(object sender, IMsTscAxEvents_OnDisconnectedEvent e)
        {
            if (!IsCurrentControl(sender)) return;
            _nativeConnectStarted = false;
            int reason = e.discReason;
            bool wasLoggedIn = _loginComplete;
            _loginComplete = false;
            string gateError = _forwarder == null ? null : _forwarder.GateError;
            CloseForwarder();
            Log.Write(_server.Name + " 断开，原因 " + reason + (wasLoggedIn ? "（已登录）" : "（未登录）") +
                (gateError == null ? "" : "，加密通道：" + gateError));
            UnexpectedDisconnect?.Invoke();
            if (reason == DisconnectReasons.LogonFailure && !_credRetried)
            {
                // 密码可能已在控制台修改（或自动改密），重新同步一次再试。
                _credRetried = true;
                _sync.ForgetCredential(_server.Id);
                SetState(RdpState.Connecting, "Windows 密码可能已更新，正在重新同步账号…");
                RetryLater(TimeSpan.FromMilliseconds(500), true, _attempt);
                return;
            }
            // 已登录的会话因网络中断断开，或者自动重连的这一次又因网络失败，领新令牌再试。
            if ((wasLoggedIn || _autoReconnecting) && DisconnectReasons.IsNetworkError(reason))
            {
                _autoReconnecting = true;
                if (ScheduleReconnect("rdp_control")) return;
            }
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
                    msg = null;
                }
                if (string.IsNullOrWhiteSpace(msg)) msg = "连接已断开。"; // 有些原因码控件自己也没有说明
            }
            SetState(RdpState.Error, msg + "\n（错误代码 " + reason + "）");
        }

        private void LogConnectFailure(string phase, string result)
        {
            Log.Write("RDP 连接失败 server=" + _server.Name + " phase=" + phase + " attempt=" + (_reconnectAttempts + 1) + " result=" + result);
        }

        private async Task WatchInitialBudgetAsync(CancellationTokenSource budget, long attempt)
        {
            try { await Task.Delay(System.Threading.Timeout.Infinite, budget.Token); }
            catch (OperationCanceledException) { }
            if (!ReferenceEquals(_initialConnectCancellation, budget) || !IsCurrentAttempt(attempt)) return;
            LogConnectFailure("initial_budget", "deadline_exceeded");
            Disconnect(false);
            SetState(RdpState.Error, "连接已达到本轮总时限，请检查网络后重新连接。");
        }

        private void StopInitialBudget()
        {
            var budget = _initialConnectCancellation;
            _initialConnectCancellation = null;
            if (budget == null) return;
            budget.Cancel();
            budget.Dispose();
        }

        /// <summary>首次建连和已登录后的网络断开均最多重试五次。</summary>
        private bool ScheduleReconnect(string phase)
        {
            const int limit = MaxAutoReconnect;
            if (!_settings.AutoReconnect || _reconnectAttempts >= limit || _initialConnectCancellation?.IsCancellationRequested == true) return false;
            _reconnectAttempts++;
            int seconds = Math.Min(30, 1 << _reconnectAttempts);
            Log.Write("RDP 安排重试 server=" + _server.Name + " phase=" + phase + " retry=" + _reconnectAttempts + "/" + limit + " delay_seconds=" + seconds);
            var attempt = _attempt;
            SetState(RdpState.Connecting, string.Format("{0}，{1} 秒后自动{2}（{3}/{4}）…",
                _autoReconnecting ? "网络中断" : "连接暂时失败", seconds,
                _autoReconnecting ? "重连" : "重试", _reconnectAttempts, limit));
            RetryLater(TimeSpan.FromSeconds(seconds), false, attempt);
            return true;
        }

        private async void RetryLater(TimeSpan delay, bool forceCredRefresh, long attempt)
        {
            var cancellationToken = _initialConnectCancellation?.Token ?? CancellationToken.None;
            try { await Task.Delay(delay, cancellationToken); }
            catch (OperationCanceledException) { return; }
            if (!IsCurrentAttempt(attempt) || RdpConnected || cancellationToken.IsCancellationRequested) return;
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
            if (state != RdpState.Connecting) StopInitialBudget();
            State = state;
            StatusText = text;
            bool showOverlay = state != RdpState.Connected;
            _statusLabel.Text = text;
            _statusLabel.ForeColor = state == RdpState.Error ? Ui.ErrorColor : Ui.Ink;
            _connectButton.Visible = state != RdpState.Connected;
            _connectButton.Text = state == RdpState.Connecting ? "取消连接" : state == RdpState.Idle ? "连接" : "重新连接";
            _overlay.Visible = showOverlay;
            if (showOverlay) _overlay.BringToFront();
            else _rdp?.BringToFront();
            var h = StateChanged;
            if (h != null) h(this, EventArgs.Empty);
        }

        protected override void OnResize(EventArgs e)
        {
            base.OnResize(e);
            ScheduleDisplayUpdate();
        }

        private bool CanUpdateDisplay => !_disposed && _loginComplete && Visible &&
            ClientSize.Width > 0 && ClientSize.Height > 0 && FindForm()?.WindowState != FormWindowState.Minimized;

        internal void ScheduleDisplayUpdate()
        {
            if (_resizeTimer == null || _disposed) return;
            _resizeTimer.Stop();
            if (!CanUpdateDisplay) return;
            _verifyingDisplayUpdate = false;
            _resizeTimer.Interval = 300;
            _resizeTimer.Start();
        }

        private void ApplySessionSize()
        {
            if (!CanUpdateDisplay || !RdpConnected) return;
            try
            {
                bool fullScreen = _rdp.FullScreen;
                var size = DesktopSize(fullScreen);
                if (_verifyingDisplayUpdate && _reportedDesktopSize == size) return;
                uint scale = DesktopScale;
                if (fullScreen) _rdp.SyncSessionDisplaySettings();
                else
                    // 窗口视口没有独立的物理尺寸（毫米），只传像素尺寸和 DPI 比例。
                    _rdp.UpdateSessionDisplaySettings((uint)size.Width, (uint)size.Height, 0, 0, 0, scale, DeviceScale(scale));
                Log.Write("RDP 请求调整 " + _server.Name + " " + size.Width + "×" + size.Height + "，缩放 " + scale + "%");
                if (_reportedDesktopSize == size) return;
            }
            catch (Exception ex)
            {
                _reportedDesktopSize = Size.Empty;
                Log.Write("调整分辨率失败 " + _server.Name + "：" + ex.Message);
            }

            // 显示通道可能晚于登录就绪。每次布局稳定后最多补发一次。
            if (!_verifyingDisplayUpdate && CanUpdateDisplay)
            {
                _verifyingDisplayUpdate = true;
                _resizeTimer.Interval = 1500;
                _resizeTimer.Start();
            }
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing && !_disposed)
            {
                _disposed = true;
                StopInitialBudget();
                _resizeTimer.Dispose();
                if (_disconnectedControl != null)
                {
                    DisposeControl(_disconnectedControl);
                    _disconnectedControl = null;
                }
                ReleaseRdpControl(false);
                if (!_release.IsCompleted)
                {
                    // 从窗体移除整个标签容器，保持 ActiveX 的父窗口直到断开完成。
                    // 这样关闭标签/退出登录时，父窗体也不会提前递归 Dispose 控件。
                    Visible = false;
                    Parent?.Controls.Remove(this);
                    _ = DisposeAfterDisconnectAsync();
                    return;
                }
            }
            if (!disposing || _release.IsCompleted) base.Dispose(disposing);
        }

        private async Task DisposeAfterDisconnectAsync()
        {
            await _release;
            Dispose();
        }
    }
}
