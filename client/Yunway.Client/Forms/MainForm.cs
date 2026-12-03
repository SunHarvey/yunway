using System;
using System.Diagnostics;
using System.Drawing;
using System.Linq;
using System.Net.NetworkInformation;
using Microsoft.Win32;
using System.Threading.Tasks;
using System.Windows.Forms;
using Yunway.Client.Models;
using Yunway.Client.Rdp;
using Yunway.Client.Services;

namespace Yunway.Client.Forms
{
    /// <summary>主窗口：左侧导航，右侧工作区和已打开的远程桌面。</summary>
    public sealed class MainForm : Form
    {
        private static readonly TimeSpan SyncInterval = TimeSpan.FromMinutes(5);
        private static readonly TimeSpan ListSyncInterval = TimeSpan.FromSeconds(30);

        private readonly ApiClient _api;
        private readonly AppSettings _settings;
        private readonly CredentialStore _creds;
        private readonly SyncService _sync;

        private readonly Panel _shell;
        private readonly Panel _content;
        private readonly NavigationRail _rail;
        private readonly ServerWorkspace _workspace;
        private readonly TabPage _home;
        private Control _secondary;
        private readonly string _recentOwner;
        private readonly SessionTabs _tabs;
        private readonly ContextMenuStrip _tabMenu;
        private readonly ToolStripStatusLabel _userLabel;
        private readonly ToolStripStatusLabel _syncLabel;
        private readonly ToolStripStatusLabel _updateLabel;
        private readonly Timer _syncTimer;
        private bool _refreshingServers;
        private readonly Timer _idleTimer;
        private readonly Timer _sessionTimer;
        private LoginForm _authForm;
        private bool _checkingSession, _repeatSessionCheck, _sessionReplaced, _closing;
        internal string LoginNotice { get; private set; }
        internal const string ReplacedNotice = "此账号已在其他客户端登录，当前连接已断开";

        private bool _removingTab;
        private bool _locked;
        private bool _reloginShowing;
        private bool _forceClose;
        private DateTime _minimizedAt = DateTime.MaxValue;
        private string _updateUrl;

        protected override CreateParams CreateParams
        {
            get
            {
                var parameters = base.CreateParams;
                // 只移除标题外观，保留系统的可调边框、最大化/最小化样式和窗口菜单。
                const int caption = 0x00C00000;
                parameters.Style &= ~caption;
                return parameters;
            }
        }

        public MainForm(ApiClient api, AppSettings settings)
        {
            SuspendLayout();
            _api = api;
            _settings = settings;
            _creds = new CredentialStore(api.BaseUrl, api.User.Id);
            _sync = new SyncService(api, _creds);
            _api.Unauthorized += OnApiUnauthorized;

            Text = "云栈";
            Icon = Ui.WindowIcon;
            Font = Ui.Font;
            AutoScaleDimensions = new SizeF(96F, 96F);
            AutoScaleMode = AutoScaleMode.Dpi;
            Size = new Size(1360, 860);
            MinimumSize = new Size(900, 600);
            StartPosition = FormStartPosition.CenterScreen;
            KeyPreview = true;

            BackColor = Color.White;
            ForeColor = Ui.Ink;
            _recentOwner = api.BaseUrl + "/" + api.User.Id;
            _shell = new Panel { Dock = DockStyle.Fill };
            _content = new Panel { Dock = DockStyle.Fill, BackColor = Color.White };
            _rail = new NavigationRail(Destination.Home, api.User.DisplayName ?? api.User.Username, true);
            _rail.IsCollapsed = settings.SidebarCollapsed;
            _rail.CollapseChanged += collapsed =>
            {
                _settings.SidebarCollapsed = collapsed;
                _settings.Save();
                UpdateGroupVisibility();
                if (_secondary == null && !_rail.ContainsFocus) CurrentTab()?.FocusSession();
            };
            _rail.Navigate += Navigate;
            _workspace = new ServerWorkspace(_rail.Groups) {
                CurrentUserName = string.IsNullOrWhiteSpace(api.User.DisplayName) ? api.User.Username : api.User.DisplayName
            };
            _workspace.Connect += async server => await OpenServerAsync(server);
            _workspace.Disconnect += DisconnectServer;
            _workspace.ShowSession += ShowServerSession;
            _workspace.RefreshRequested += async () => await RefreshServersAsync(true);
            _home = new TabPage("我的服务器");
            _content.Controls.Add(_workspace);
            _tabs = new SessionTabs { AccessibleName = "会话标签" };
            _tabs.CloseRequested += CloseTab;
            _tabs.TabPages.Add(_home);
            _tabs.SelectedIndexChanged += OnTabChanged;
            _tabs.MouseUp += OnTabsMouseUp;
            _tabMenu = new ContextMenuStrip();
            _tabMenu.Items.Add("重新连接", null, async (s, e) => { var t = TabFromMenu(); if (t != null) await t.ConnectAsync(); });
            _tabMenu.Items.Add("断开", null, (s, e) => { var t = TabFromMenu(); if (t != null) t.Disconnect(false); });
            _tabMenu.Items.Add("全屏", null, (s, e) => { var t = TabFromMenu(); if (t != null) t.ToggleFullScreen(); });
            _tabMenu.Items.Add(new ToolStripSeparator());
            _tabMenu.Items.Add("关闭", null, (s, e) => CloseTab(_tabMenu.Tag as TabPage));
            var workspaceColumn = new Panel { Dock = DockStyle.Fill };
            workspaceColumn.Controls.Add(_content);
            workspaceColumn.Controls.Add(new WindowHeader(this, _tabs));
            _shell.Controls.Add(workspaceColumn);
            _shell.Controls.Add(_rail);

            // 状态栏
            var status = new StatusStrip();
            _userLabel = new ToolStripStatusLabel(_api.User.DisplayName + "（" + _api.User.Username + "）");
            _syncLabel = new ToolStripStatusLabel("") { Spring = true, TextAlign = ContentAlignment.MiddleLeft };
            _updateLabel = new ToolStripStatusLabel("") { IsLink = true, Visible = false };
            _updateLabel.Click += (s, e) => { if (!string.IsNullOrEmpty(_updateUrl)) OpenUrl(_updateUrl); };
            status.Items.Add(_userLabel);
            status.Items.Add(_syncLabel);
            status.Items.Add(_updateLabel);

            Controls.Add(_shell);
            Controls.Add(status);

            _syncTimer = new Timer { Interval = (int)SyncInterval.TotalMilliseconds };
            _syncTimer.Tick += async (s, e) => await RefreshServersAsync(false);
            _workspace.VisibleChanged += (s, e) => UpdateSyncInterval();
            _idleTimer = new Timer { Interval = 15000 };
            _idleTimer.Tick += OnIdleTick;
            _sessionTimer = new Timer { Interval = 30000 };
            _sessionTimer.Tick += (s, e) => { var _ = CheckSessionAsync(false); };
            ResumeLayout(true);
        }

        protected override void OnLoad(EventArgs e)
        {
            base.OnLoad(e);
            var screen = Screen.FromControl(this);
            var work = screen.WorkingArea;
            MinimumSize = new Size(Math.Min(MinimumSize.Width, work.Width), Math.Min(MinimumSize.Height, work.Height));
            int width = Math.Min(Width, work.Width), height = Math.Min(Height, work.Height);
            SetBounds(Math.Max(work.Left, Math.Min(Left, work.Right - width)),
                Math.Max(work.Top, Math.Min(Top, work.Bottom - height)), width, height);
            Log.Write("客户端显示 " + screen.Bounds.Width + "×" + screen.Bounds.Height + "，DPI " + DeviceDpi +
                "，主窗口 " + Width + "×" + Height);
        }

        protected override async void OnShown(EventArgs e)
        {
            base.OnShown(e);
            _syncTimer.Interval = DesiredSyncInterval();
            _syncTimer.Start();
            _idleTimer.Start();
            _sessionTimer.Start();
            SystemEvents.PowerModeChanged += OnPowerModeChanged;
            NetworkChange.NetworkAvailabilityChanged += OnNetworkAvailabilityChanged;
            NetworkChange.NetworkAddressChanged += OnNetworkAddressChanged;
            _ = CheckSessionAsync(false);
            await RefreshServersAsync(true);
            if (!IsDisposed && _tabs.SelectedTab == _home) _workspace.FocusSearch();
        }

        // ---------------- 服务器列表 ----------------

        private int DesiredSyncInterval()
        {
            bool onList = _workspace.Visible && WindowState != FormWindowState.Minimized && CanUseWorkspace;
            return (int)(onList ? ListSyncInterval : SyncInterval).TotalMilliseconds;
        }

        private void UpdateSyncInterval()
        {
            if (_syncTimer == null || !_syncTimer.Enabled || _closing) return;
            int interval = DesiredSyncInterval();
            if (_syncTimer.Interval == interval) return;
            _syncTimer.Interval = interval;
            if (interval == (int)ListSyncInterval.TotalMilliseconds) _ = RefreshServersAsync(false);
        }

        private async Task RefreshServersAsync(bool showErrors)
        {
            if (_closing || _sessionReplaced || _refreshingServers) return;
            _refreshingServers = true;
            try
            {
                _syncLabel.Text = "正在同步…";
                var servers = await _sync.RefreshAsync();
                if (_closing || _sessionReplaced || IsDisposed || Disposing) return;
                _workspace.SetServers(servers, _settings.RecentOwner == _recentOwner ? _settings.RecentServer : null);
                _syncLabel.Text = string.Format("{0} 台服务器，同步于 {1:HH:mm}", servers.Count, _sync.LastSync);
                var v = _sync.ClientVersion;
                if (v != null && AppInfo.IsNewer(v.LatestVersion, AppInfo.Version))
                {
                    _updateUrl = v.DownloadUrl;
                    _updateLabel.Text = "发现新版本 " + v.LatestVersion + (string.IsNullOrEmpty(v.DownloadUrl) ? "，请联系管理员获取" : "，点击下载");
                    _updateLabel.Visible = true;
                }
            }
            catch (ApiException ex)
            {
                if (_closing || _sessionReplaced || IsDisposed || Disposing) return;
                _workspace.ClearPresence();
                _syncLabel.Text = "同步失败：" + ex.Message;
                if (showErrors && !ex.IsUnauthorized) Ui.Error(this, "获取服务器列表失败：" + ex.Message);
            }
            catch (Exception ex)
            {
                if (_closing || _sessionReplaced || IsDisposed || Disposing) return;
                _workspace.ClearPresence();
                Log.Write("同步异常: " + ex);
                _syncLabel.Text = "同步失败：" + ex.Message;
            }
            finally { _refreshingServers = false; }
        }

        private async void Navigate(Destination page)
        {
            if (_closing || _sessionReplaced || _locked || _reloginShowing) return;
            switch (page)
            {
                case Destination.Home: ShowWorkspace(); break;
                case Destination.Settings: ShowSecondary(new SettingsView(_settings, ReturnToTabs), page); break;
                case Destination.Lock: await LockAsync(); break;
                case Destination.About: ShowSecondary(CreateAboutView(), page); break;
            }
        }

        private void UpdateGroupVisibility()
        {
            _rail.Groups.Visible = !_rail.IsCollapsed && _secondary == null && _tabs.SelectedTab == _home;
        }

        private Control CreateAboutView()
        {
            var sky = new SkyPanel(SkyScene.About) { Dock = DockStyle.Fill, ForeColor = Ui.Ink, AutoScroll = true };
            var center = new TableLayoutPanel
            {
                Dock = DockStyle.Fill, BackColor = Color.Transparent, ColumnCount = 1, RowCount = 3,
                Padding = new Padding(18)
            };
            center.RowStyles.Add(new RowStyle(SizeType.Percent, 50));
            center.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            center.RowStyles.Add(new RowStyle(SizeType.Percent, 50));
            var info = new TableLayoutPanel
            {
                AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, Anchor = AnchorStyles.None,
                BackColor = Color.Transparent, ColumnCount = 1
            };
            var logo = Ui.BrandLogo(88);
            logo.Anchor = AnchorStyles.None;
            info.Controls.Add(logo, 0, 0);
            AddAboutLine(info, "云栈", Ui.Ink, Ui.TitleFont, 1);
            AddAboutLine(info, "Windows 远程桌面客户端", Ui.Ink, Ui.Font, 2);
            AddAboutLine(info, "版本 " + AppInfo.Version, Ui.Muted, Ui.Font, 3);
            AddAboutLine(info, "当前网关  " + _api.BaseUrl, Ui.Ink, Ui.Font, 4);
            var logs = Ui.Button("打开日志目录");
            logs.Anchor = AnchorStyles.None;
            logs.Margin = new Padding(0, 14, 0, 0);
            logs.Click += (s, e) => OpenFolder(System.IO.Path.Combine(AppInfo.DataDir, "logs"));
            info.Controls.Add(logs, 0, 5);
            center.Controls.Add(info, 0, 1);
            sky.Controls.Add(center);
            return sky;
        }

        private static void AddAboutLine(TableLayoutPanel grid, string text, Color color, Font font, int row)
        {
            grid.Controls.Add(new Label
            {
                Text = text, ForeColor = color, Font = font, AutoSize = true, Anchor = AnchorStyles.None,
                Margin = new Padding(0, 4, 0, 4), BackColor = Color.Transparent
            }, 0, row);
        }

        private void ShowSecondary(Control view, Destination page)
        {
            if (_secondary != null) _secondary.Dispose();
            _secondary = view;
            _tabs.Visible = false;
            _content.Controls.Add(view);
            view.BringToFront();
            OnTabChanged(this, EventArgs.Empty);
            _rail.Groups.Visible = false;
            _rail.SelectPage(page);
        }

        private void ShowWorkspace()
        {
            _tabs.SelectedTab = _home;
            ReturnToTabs();
            _workspace.FocusSearch();
        }

        private void ReturnToTabs()
        {
            if (_secondary != null) { _secondary.Dispose(); _secondary = null; }
            _tabs.Visible = true;
            OnTabChanged(this, EventArgs.Empty);
        }

        protected override bool ProcessCmdKey(ref Message msg, Keys keyData)
        {
            if (_locked || _reloginShowing) return base.ProcessCmdKey(ref msg, keyData);
            switch (keyData)
            {
                case Keys.Control | Keys.Tab:
                case Keys.Control | Keys.Shift | Keys.Tab:
                    if (_secondary != null || _tabs.TabCount < 2) break;
                    int step = (keyData & Keys.Shift) != 0 ? -1 : 1;
                    _tabs.SelectedIndex = (_tabs.SelectedIndex + step + _tabs.TabCount) % _tabs.TabCount;
                    return true;
                case Keys.F5: _ = RefreshServersAsync(true); return true;
                case Keys.Control | Keys.L: Navigate(Destination.Lock); return true;
                case Keys.F11: var tab = CurrentTab(); if (tab != null) tab.ToggleFullScreen(); return true;
                case Keys.Control | Keys.W: if (_secondary != null) ShowWorkspace(); else CloseTab(_tabs.SelectedTab); return true;
            }
            return base.ProcessCmdKey(ref msg, keyData);
        }

        // ---------------- 标签页 ----------------

        private RdpTab CurrentTab()
        {
            return _secondary == null ? TabOf(_tabs.SelectedTab) : null;
        }

        private static RdpTab TabOf(TabPage page)
        {
            return page?.Tag as RdpTab;
        }

        private RdpTab TabFromMenu()
        {
            return TabOf(_tabMenu.Tag as TabPage);
        }

        private TabPage FindServerTab(string serverId)
        {
            return _tabs.TabPages.Cast<TabPage>().FirstOrDefault(page => TabOf(page)?.Server.Id == serverId);
        }

        private bool CanUseWorkspace => !_closing && !_sessionReplaced && !_locked && !_reloginShowing;

        private void DisconnectServer(string serverId)
        {
            if (!CanUseWorkspace) return;
            TabOf(FindServerTab(serverId))?.Disconnect(false);
        }

        private void ShowServerSession(string serverId)
        {
            if (!CanUseWorkspace) return;
            var page = FindServerTab(serverId);
            if (TabOf(page)?.State != RdpState.Connected) return;
            _tabs.SelectedTab = page;
            CurrentTab()?.FocusSession();
        }

        private async Task OpenServerAsync(ServerItem srv)
        {
            if (!CanUseWorkspace || !srv.HasCredential) return;
            var page = FindServerTab(srv.Id);
            var tab = TabOf(page);
            if (tab == null)
            {
                page = new TabPage(srv.Name) { ToolTipText = srv.Description ?? "" };
                tab = new RdpTab(srv, _api, _sync, _settings);
                tab.StateChanged += (s, e) => UpdateTabTitle(page, tab);
                tab.UnexpectedDisconnect += () => QueueSessionCheck();
                // 标签只负责选择。ActiveX 始终属于同一个正文容器，切换标签不重建窗口。
                tab.Visible = false;
                page.Tag = tab;
                _content.Controls.Add(tab);
                _tabs.TabPages.Add(page);
            }
            _tabs.SelectedTab = page;
            if (tab.State != RdpState.Connected && tab.State != RdpState.Connecting) await tab.ConnectAsync();
        }

        private void UpdateTabTitle(TabPage page, RdpTab tab)
        {
            string prefix;
            switch (tab.State)
            {
                case RdpState.Connected: prefix = "● "; break;
                case RdpState.Connecting: prefix = "… "; break;
                case RdpState.Error: prefix = "⚠ "; break;
                default: prefix = "○ "; break;
            }
            page.Text = prefix + tab.Server.Name;
            _workspace.SetSessionState(tab.Server.Id, tab.State);
            if (tab.State == RdpState.Connected && tab == CurrentTab() && CanUseWorkspace && WindowState != FormWindowState.Minimized)
                tab.FocusSession();
            if (tab.State == RdpState.Connected && (_settings.RecentOwner != _recentOwner || _settings.RecentServer != tab.Server.Id))
            {
                _settings.RecentOwner = _recentOwner;
                _settings.RecentServer = tab.Server.Id;
                _settings.Save();
                _workspace.SetRecent(tab.Server.Id);
            }
        }

        private void OnTabChanged(object sender, EventArgs e)
        {
            if (_removingTab || _closing) return;
            var selected = _secondary == null ? _tabs.SelectedTab : null;
            _workspace.Visible = selected == _home;
            if (_secondary == null)
            {
                UpdateGroupVisibility();
                _rail.SelectPage(_tabs.SelectedTab == _home ? Destination.Home : (Destination?)null);
            }
            var cur = CurrentTab();
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                if (t == null) continue;
                t.Visible = p == selected;
                if (t != cur && t.LastActive == DateTime.MaxValue) t.LastActive = DateTime.Now;
            }
            if (cur == null) return;
            cur.ScheduleDisplayUpdate();
            cur.LastActive = DateTime.MaxValue; // 前台标签不算闲置
            if (cur.IdleDisconnected)
            {
                var _ = cur.ConnectAsync();
            }
            else
            {
                cur.FocusSession();
            }
        }

        private void OnTabsMouseUp(object sender, MouseEventArgs e)
        {
            for (int i = 0; i < _tabs.TabCount; i++)
            {
                if (!_tabs.GetTabRect(i).Contains(e.Location)) continue;
                var page = _tabs.TabPages[i];
                if (page == _home) return;
                if (e.Button == MouseButtons.Middle)
                {
                    CloseTab(page);
                }
                else if (e.Button == MouseButtons.Right)
                {
                    _tabMenu.Tag = page;
                    _tabMenu.Show(_tabs, e.Location);
                }
                return;
            }
        }

        private void CloseTab(TabPage page)
        {
            if (page == null || page == _home || !_tabs.TabPages.Contains(page)) return;
            var t = TabOf(page);
            if (t != null && t.State == RdpState.Connected &&
                !Ui.Confirm(this, "断开并关闭「" + t.Server.Name + "」吗？\nWindows 会话和正在运行的程序将保留。", true))
                return;

            // 移除后台页时保留同一个前台页，不让原生控件的过渡选中触发重连或改变 RDP 焦点。
            var before = _tabs.SelectedTab;
            int index = _tabs.TabPages.IndexOf(page);
            var next = before != page ? before : _tabs.TabCount == 2 ? _home :
                _tabs.TabPages[index == _tabs.TabCount - 1 ? index - 1 : index + 1];
            _removingTab = true;
            try
            {
                RemoveSessionPage(page);
                if (t != null) _workspace.SetSessionState(t.Server.Id, null);
                if (next != null && _tabs.SelectedTab != next) _tabs.SelectedTab = next;
            }
            finally { _removingTab = false; }
            if (_tabs.SelectedTab != before)
            {
                OnTabChanged(this, EventArgs.Empty);
                if (_tabs.SelectedTab == _home) _workspace.FocusSearch();
            }
            else CurrentTab()?.ScheduleDisplayUpdate();
        }

        // ---------------- 闲置：锁定和后台断开 ----------------

        protected override void OnResize(EventArgs e)
        {
            base.OnResize(e);
            UpdateSyncInterval();
            if (WindowState == FormWindowState.Minimized)
            {
                if (_minimizedAt == DateTime.MaxValue) _minimizedAt = DateTime.Now;
            }
            else if (_minimizedAt != DateTime.MaxValue)
            {
                _minimizedAt = DateTime.MaxValue;
                QueueSessionCheck();
                var cur = CurrentTab();
                if (cur != null && cur.IdleDisconnected) { var _ = cur.ConnectAsync(); }
                else cur?.ScheduleDisplayUpdate();
            }
        }

        private void OnIdleTick(object sender, EventArgs e)
        {
            if (_closing || _sessionReplaced || _locked || _reloginShowing) return;
            if (_settings.IdleLockMinutes > 0 && IdleMonitor.IdleTime >= TimeSpan.FromMinutes(_settings.IdleLockMinutes))
            {
                var _ = LockAsync();
                return;
            }
            if (_settings.BackgroundDisconnectMinutes <= 0) return;
            var limit = TimeSpan.FromMinutes(_settings.BackgroundDisconnectMinutes);
            var now = DateTime.Now;
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                if (t == null || t.State != RdpState.Connected) continue;
                // 前台标签：窗口最小化后开始计时
                DateTime since = t == CurrentTab() ? _minimizedAt : t.LastActive;
                if (since != DateTime.MaxValue && now - since >= limit)
                {
                    Log.Write("后台闲置，自动断开 " + t.Server.Name);
                    t.Disconnect(true);
                }
            }
        }

        private Task LockAsync() { return AuthenticateWorkspaceAsync(LoginMode.Unlock); }

        private Task ReloginAsync() { return AuthenticateWorkspaceAsync(LoginMode.Relogin); }

        private async Task AuthenticateWorkspaceAsync(LoginMode mode)
        {
            if (_closing || _sessionReplaced || _locked || _reloginShowing || Disposing || IsDisposed) return;
            _locked = mode == LoginMode.Unlock;
            _reloginShowing = mode == LoginMode.Relogin;
            _shell.Visible = false;
            try
            {
                foreach (TabPage page in _tabs.TabPages)
                {
                    var tab = TabOf(page);
                    // 任一 ActiveX 可能有独立全屏窗口；先把它收回到隐藏的工作区。
                    if (tab != null) tab.ExitFullScreen();
                }
                using (var form = new LoginForm(_settings, mode, _api))
                {
                    _authForm = form;
                    form.StartPosition = FormStartPosition.Manual;
                    var bounds = WindowState == FormWindowState.Minimized ? RestoreBounds : Bounds;
                    form.Bounds = Rectangle.Intersect(bounds, Screen.FromRectangle(bounds).WorkingArea);
                    if (form.ShowDialog(this) != DialogResult.OK)
                    {
                        if (!_sessionReplaced) await ExitFromAuthenticationAsync();
                        return;
                    }
                }
                if (_sessionReplaced || _closing) return;
                _locked = _reloginShowing = false;
                _shell.Visible = true;
                CurrentTab()?.FocusSession();
                if (mode == LoginMode.Relogin) await RefreshServersAsync(false);
            }
            catch (Exception ex)
            {
                // 全屏无法收起或验证窗口无法打开时，不恢复未验证的工作区。
                Log.Write("验证窗口异常: " + ex.Message);
                if (!_sessionReplaced) await ExitFromAuthenticationAsync();
            }
            finally { _authForm = null; _locked = _reloginShowing = false; }
        }

        private async Task ExitFromAuthenticationAsync()
        {
            if (_closing) return;
            _closing = true;
            _forceClose = true;
            _sessionTimer.Stop();
            _syncTimer.Stop();
            CloseAllTabs();
            _creds.Revoke();
            // 退出不依赖 Gate 可达；给注销审计一个短暂机会，不阻塞关窗。
            await Task.WhenAny(_api.LogoutAsync(), Task.Delay(1000));
            Close();
        }

        private async Task CheckSessionAsync(bool repeatIfBusy)
        {
            if (_closing || _sessionReplaced || IsDisposed) return;
            if (_checkingSession) { _repeatSessionCheck |= repeatIfBusy; return; }
            _checkingSession = true;
            try
            {
                do
                {
                    _repeatSessionCheck = false;
                    try { await _api.CheckSessionAsync(); }
                    catch (ApiException ex) when (ex.IsUnauthorized || ex.StatusCode == 0 || ex.StatusCode >= 500) { }
                    catch (Exception ex) { if (!_closing) Log.Write("检查登录状态失败: " + ex.Message); }
                } while (_repeatSessionCheck && !_closing && !_sessionReplaced);
            }
            finally { _checkingSession = false; }
        }

        private void OnPowerModeChanged(object sender, PowerModeChangedEventArgs e)
        {
            if (e.Mode == PowerModes.Resume) QueueSessionCheck();
        }

        private void OnNetworkAvailabilityChanged(object sender, NetworkAvailabilityEventArgs e)
        {
            if (e.IsAvailable) QueueSessionCheck();
        }

        private void OnNetworkAddressChanged(object sender, EventArgs e) => QueueSessionCheck();

        private void QueueSessionCheck() => RunOnUi(() => { var _ = CheckSessionAsync(true); });

        private void RunOnUi(Action action)
        {
            if (!IsHandleCreated || IsDisposed || Disposing) return;
            try { BeginInvoke(action); } catch (InvalidOperationException) { }
        }

        private void OnApiUnauthorized(ApiException error, string bearer)
        {
            RunOnUi(() =>
            {
                if (_closing || _sessionReplaced) return;
                if (!error.RequiresFreshLogin)
                {
                    if (bearer == _api.AccessToken) _ = ReloginAsync();
                    return;
                }
                _sessionReplaced = true;
                LoginNotice = error.IsSessionReplaced ? ReplacedNotice : "登录凭证已失效，请重新登录";
                _forceClose = true;
                _shell.Visible = false;
                _authForm?.CloseForSessionReplacement();
                _creds.Revoke();
                // 销毁 RDP 控件及重连计时，不能用旧凭证发注销请求影响接管者。
                Close();
            });
        }

        // ---------------- 其他 ----------------

        private void RemoveSessionPage(TabPage page)
        {
            _tabs.TabPages.Remove(page);
            TabOf(page)?.Dispose();
            page.Dispose();
        }

        private void CloseAllTabs()
        {
            foreach (var p in _tabs.TabPages.Cast<TabPage>().ToList())
            {
                if (p == _home) continue;
                RemoveSessionPage(p);
            }
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            int connected = _tabs.TabPages.Cast<TabPage>().Select(TabOf).Count(t => t != null && t.State == RdpState.Connected);
            if (!_forceClose && connected > 0 && e.CloseReason == CloseReason.UserClosing &&
                !Ui.Confirm(this, string.Format("还有 {0} 个远程桌面连接，退出云栈会全部断开（Windows 上的程序会保留）。确定退出吗？", connected)))
            {
                e.Cancel = true;
                return;
            }
            _closing = true;
            _syncTimer.Stop();
            _idleTimer.Stop();
            _sessionTimer.Stop();
            SystemEvents.PowerModeChanged -= OnPowerModeChanged;
            NetworkChange.NetworkAvailabilityChanged -= OnNetworkAvailabilityChanged;
            NetworkChange.NetworkAddressChanged -= OnNetworkAddressChanged;
            _api.Unauthorized -= OnApiUnauthorized;
            _tabs.SelectedIndexChanged -= OnTabChanged;
            _tabMenu.Dispose();
            CloseAllTabs();
            base.OnFormClosing(e);
        }

        private static void OpenUrl(string url)
        {
            try { Process.Start(new ProcessStartInfo(url) { UseShellExecute = true }); }
            catch (Exception ex) { Log.Write("打开链接失败: " + ex.Message); }
        }

        private static void OpenFolder(string dir)
        {
            try
            {
                System.IO.Directory.CreateDirectory(dir);
                Process.Start("explorer.exe", "\"" + dir + "\"");
            }
            catch (Exception ex) { Log.Write("打开目录失败: " + ex.Message); }
        }

    }
}
