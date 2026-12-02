using System;
using System.Diagnostics;
using System.Drawing;
using System.Linq;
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
        private readonly TabControl _tabs;
        private readonly ContextMenuStrip _tabMenu;
        private readonly ToolStripStatusLabel _userLabel;
        private readonly ToolStripStatusLabel _syncLabel;
        private readonly ToolStripStatusLabel _updateLabel;
        private readonly Timer _syncTimer;
        private readonly Timer _idleTimer;

        private bool _locked;
        private bool _reloginShowing;
        private bool _forceClose;
        private DateTime _minimizedAt = DateTime.MaxValue;
        private string _updateUrl;

        /// <summary>用户选择了"退出登录"（回到登录窗口）。</summary>
        public bool LogoutRequested { get; private set; }

        public MainForm(ApiClient api, AppSettings settings)
        {
            _api = api;
            _settings = settings;
            _creds = new CredentialStore(api.BaseUrl, api.User.Id);
            _sync = new SyncService(api, _creds);
            _api.Unauthorized += OnApiUnauthorized;

            Text = "云栈";
            Font = Ui.Font;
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
            _rail.Navigate += Navigate;
            _workspace = new ServerWorkspace(_rail.Groups);
            _workspace.Connect += async server => await OpenServerAsync(server);
            _workspace.RefreshRequested += async () => await RefreshServersAsync(true);
            _home = new TabPage("服务器");
            _home.Controls.Add(_workspace);
            _tabs = new TabControl { Dock = DockStyle.Fill, Padding = new Point(14, 5), ShowToolTips = true };
            _tabs.TabPages.Add(_home);
            _tabs.SelectedIndexChanged += OnTabChanged;
            _tabs.MouseUp += OnTabsMouseUp;
            _tabMenu = new ContextMenuStrip();
            _tabMenu.Items.Add("重新连接", null, async (s, e) => { var t = TabFromMenu(); if (t != null) await t.ConnectAsync(); });
            _tabMenu.Items.Add("断开", null, (s, e) => { var t = TabFromMenu(); if (t != null) t.Disconnect(false); });
            _tabMenu.Items.Add("全屏", null, (s, e) => { var t = TabFromMenu(); if (t != null) t.ToggleFullScreen(); });
            _tabMenu.Items.Add(new ToolStripSeparator());
            _tabMenu.Items.Add("关闭", null, (s, e) => CloseTab(_tabMenu.Tag as TabPage));
            _content.Controls.Add(_tabs);
            _shell.Controls.Add(_content);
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
            _idleTimer = new Timer { Interval = 15000 };
            _idleTimer.Tick += OnIdleTick;
        }

        protected override async void OnShown(EventArgs e)
        {
            base.OnShown(e);
            _syncTimer.Start();
            _idleTimer.Start();
            await RefreshServersAsync(true);
            if (!IsDisposed && _tabs.SelectedTab == _home) _workspace.FocusSearch();
        }

        // ---------------- 服务器列表 ----------------

        private async Task RefreshServersAsync(bool showErrors)
        {
            try
            {
                _syncLabel.Text = "正在同步…";
                var servers = await _sync.RefreshAsync();
                if (IsDisposed || Disposing) return;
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
                _syncLabel.Text = "同步失败：" + ex.Message;
                if (showErrors && !ex.IsUnauthorized) Ui.Error(this, "获取服务器列表失败：" + ex.Message);
            }
            catch (Exception ex)
            {
                Log.Write("同步异常: " + ex);
                _syncLabel.Text = "同步失败：" + ex.Message;
            }
        }

        private async void Navigate(Destination page)
        {
            if (_locked || _reloginShowing) return;
            switch (page)
            {
                case Destination.Home: ShowWorkspace(); break;
                case Destination.Login: await LogoutAsync(); break;
                case Destination.Connect:
                    if (CurrentTab() != null) { CurrentTab().FocusSession(); break; }
                    ShowWorkspace();
                    _workspace.ConnectSelection();
                    break;
                case Destination.Settings: ShowSecondary(new SettingsView(_settings, ReturnToTabs), page); break;
                case Destination.Lock: await LockAsync(); break;
                case Destination.Relogin: await ReloginAsync(); break;
                case Destination.About:
                    var about = new SkyPanel { Dock = DockStyle.Fill, Padding = new Padding(32) };
                    var info = new FlowLayoutPanel { AutoSize = true, Dock = DockStyle.Top, FlowDirection = FlowDirection.TopDown,
                        BackColor = Color.Transparent, WrapContents = false };
                    info.Controls.Add(new Label { Text = "云栈", AutoSize = true, Font = Ui.TitleFont, BackColor = Color.Transparent });
                    info.Controls.Add(new Label { Text = "Windows 远程桌面客户端  ·  " + AppInfo.Version, AutoSize = true, BackColor = Color.Transparent });
                    info.Controls.Add(new Label { Text = "当前网关  " + _api.BaseUrl, AutoSize = true, BackColor = Color.Transparent });
                    var logs = Ui.Button("打开日志目录");
                    logs.Click += (s,e) => OpenFolder(System.IO.Path.Combine(AppInfo.DataDir, "logs"));
                    info.Controls.Add(logs);
                    about.Controls.Add(info);
                    ShowSecondary(about, page);
                    break;
            }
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
            return page != null && page.Controls.Count > 0 ? page.Controls[0] as RdpTab : null;
        }

        private RdpTab TabFromMenu()
        {
            return TabOf(_tabMenu.Tag as TabPage);
        }

        private async Task OpenServerAsync(ServerItem srv)
        {
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                if (t != null && t.Server.Id == srv.Id)
                {
                    _tabs.SelectedTab = p;
                    if (t.State != RdpState.Connected && t.State != RdpState.Connecting) await t.ConnectAsync();
                    return;
                }
            }
            if (!srv.HasCredential)
            {
                Ui.Error(this, "服务器 " + srv.Name + " 还没有配置 Windows 账号，请联系管理员。");
                return;
            }
            var page = new TabPage(srv.Name) { ToolTipText = srv.Description ?? "" };
            var tab = new RdpTab(srv, _api, _sync, _settings);
            tab.StateChanged += (s, e) => UpdateTabTitle(page, tab);
            page.Controls.Add(tab);
            _tabs.TabPages.Add(page);
            _tabs.SelectedTab = page;
            await Task.Yield(); // 让标签页先完成布局，远程桌面控件才能按实际大小创建
            await tab.ConnectAsync();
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
            if (_secondary == null)
            {
                _rail.Groups.Visible = _tabs.SelectedTab == _home;
                _rail.SelectPage(_tabs.SelectedTab == _home ? Destination.Home : Destination.Connect);
            }
            var cur = CurrentTab();
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                if (t != null && t != cur && t.LastActive == DateTime.MaxValue) t.LastActive = DateTime.Now;
            }
            if (cur == null) return;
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
            if (page == null || page == _home) return;
            var t = TabOf(page);
            if (t != null && t.State == RdpState.Connected &&
                !Ui.Confirm(this, "关闭 " + t.Server.Name + " 的连接吗？\nWindows 上的程序会保留（断开而不是注销）。"))
                return;
            _tabs.TabPages.Remove(page);
            page.Dispose();
        }

        // ---------------- 闲置：锁定和后台断开 ----------------

        protected override void OnResize(EventArgs e)
        {
            base.OnResize(e);
            if (WindowState == FormWindowState.Minimized)
            {
                if (_minimizedAt == DateTime.MaxValue) _minimizedAt = DateTime.Now;
            }
            else if (_minimizedAt != DateTime.MaxValue)
            {
                _minimizedAt = DateTime.MaxValue;
                var cur = CurrentTab();
                if (cur != null && cur.IdleDisconnected) { var _ = cur.ConnectAsync(); }
            }
        }

        private void OnIdleTick(object sender, EventArgs e)
        {
            if (_locked || _reloginShowing) return;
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

        private async Task LockAsync()
        {
            if (_locked || _reloginShowing) return;
            _locked = true;
            Log.Write("闲置锁定");
            HideWorkspaceForAuthentication();
            await Task.Yield();
            using (var f = new LoginForm(_settings, LoginMode.Unlock, _api))
            {
                var r = f.ShowDialog(this);
                if (r != DialogResult.OK)
                {
                    _locked = false;
                    _forceClose = true;
                    Close();
                    return;
                }
            }
            _locked = false;
            _shell.Visible = true;
            var cur = CurrentTab();
            if (cur != null) cur.FocusSession();
        }

        private void HideWorkspaceForAuthentication()
        {
            _shell.Visible = false;
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                // 全屏状态下先退出全屏，锁定窗口才能显示在最前面
                if (t != null) try { t.ExitFullScreen(); } catch (Exception) { }
            }
        }

        private async Task ReloginAsync()
        {
            if (_reloginShowing || _locked) return;
            _reloginShowing = true;
            HideWorkspaceForAuthentication();
            try
            {
                await Task.Yield();
                using (var f = new LoginForm(_settings, LoginMode.Relogin, _api))
                {
                    if (f.ShowDialog(this) != DialogResult.OK)
                    {
                        _forceClose = true;
                        Close();
                        return;
                    }
                }
                _shell.Visible = true;
                await RefreshServersAsync(false);
            }
            finally
            {
                _reloginShowing = false;
            }
        }

        private void OnApiUnauthorized(object sender, EventArgs e)
        {
            if (!IsHandleCreated || IsDisposed) return;
            try { BeginInvoke(new Action(() => { var _ = ReloginAsync(); })); }
            catch (InvalidOperationException) { }
        }

        // ---------------- 其他 ----------------

        private async Task LogoutAsync()
        {
            if (!Ui.Confirm(this, "退出登录会断开所有远程桌面，并删除本机保存的 Windows 账号。确定吗？")) return;
            CloseAllTabs();
            _creds.Clear();
            await _api.LogoutAsync();
            LogoutRequested = true;
            Close();
        }

        private void CloseAllTabs()
        {
            foreach (var p in _tabs.TabPages.Cast<TabPage>().ToList())
            {
                if (p == _home) continue;
                _tabs.TabPages.Remove(p);
                p.Dispose();
            }
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            int connected = _tabs.TabPages.Cast<TabPage>().Select(TabOf).Count(t => t != null && t.State == RdpState.Connected);
            if (!LogoutRequested && !_forceClose && connected > 0 && e.CloseReason == CloseReason.UserClosing &&
                !Ui.Confirm(this, string.Format("还有 {0} 个远程桌面连接，退出云栈会全部断开（Windows 上的程序会保留）。确定退出吗？", connected)))
            {
                e.Cancel = true;
                return;
            }
            _syncTimer.Stop();
            _idleTimer.Stop();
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
