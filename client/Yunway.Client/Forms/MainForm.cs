using System;
using System.Collections.Generic;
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
    /// <summary>主窗口：左边是服务器列表，右边是远程桌面标签页。</summary>
    public sealed class MainForm : Form
    {
        private static readonly TimeSpan SyncInterval = TimeSpan.FromMinutes(5);

        private readonly ApiClient _api;
        private readonly AppSettings _settings;
        private readonly CredentialStore _creds;
        private readonly SyncService _sync;

        private readonly SplitContainer _split;
        private readonly TextBox _search;
        private readonly TreeView _tree;
        private readonly TabControl _tabs;
        private readonly ContextMenuStrip _tabMenu;
        private readonly ToolStripStatusLabel _userLabel;
        private readonly ToolStripStatusLabel _syncLabel;
        private readonly ToolStripStatusLabel _updateLabel;
        private readonly Timer _syncTimer;
        private readonly Timer _idleTimer;

        private List<ServerItem> _servers = new List<ServerItem>();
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

            // 菜单
            var menu = new MenuStrip();
            var mApp = new ToolStripMenuItem("云栈(&Y)");
            mApp.DropDownItems.Add(new ToolStripMenuItem("刷新服务器列表", null, async (s, e) => await RefreshServersAsync(true)) { ShortcutKeys = Keys.F5 });
            mApp.DropDownItems.Add(new ToolStripMenuItem("设置…", null, (s, e) => ShowSettings()));
            mApp.DropDownItems.Add(new ToolStripMenuItem("立即锁定", null, (s, e) => { var _ = LockAsync(); }) { ShortcutKeys = Keys.Control | Keys.L });
            mApp.DropDownItems.Add(new ToolStripSeparator());
            mApp.DropDownItems.Add(new ToolStripMenuItem("退出登录", null, async (s, e) => await LogoutAsync()));
            mApp.DropDownItems.Add(new ToolStripMenuItem("退出", null, (s, e) => Close()));
            var mSession = new ToolStripMenuItem("会话(&S)");
            mSession.DropDownItems.Add(new ToolStripMenuItem("全屏", null, (s, e) => { var t = CurrentTab(); if (t != null) t.ToggleFullScreen(); }) { ShortcutKeys = Keys.F11 });
            mSession.DropDownItems.Add(new ToolStripMenuItem("重新连接", null, async (s, e) => { var t = CurrentTab(); if (t != null) await t.ConnectAsync(); }));
            mSession.DropDownItems.Add(new ToolStripMenuItem("断开", null, (s, e) => { var t = CurrentTab(); if (t != null) t.Disconnect(false); }));
            mSession.DropDownItems.Add(new ToolStripMenuItem("关闭标签", null, (s, e) => CloseTab(_tabs.SelectedTab)) { ShortcutKeys = Keys.Control | Keys.W });
            var mHelp = new ToolStripMenuItem("帮助(&H)");
            mHelp.DropDownItems.Add(new ToolStripMenuItem("打开日志目录", null, (s, e) => OpenFolder(System.IO.Path.Combine(AppInfo.DataDir, "logs"))));
            mHelp.DropDownItems.Add(new ToolStripMenuItem("关于云栈", null, (s, e) => MessageBox.Show(this,
                "云栈 " + AppInfo.Version + "\n服务器：" + _api.BaseUrl, "关于", MessageBoxButtons.OK, MessageBoxIcon.Information)));
            menu.Items.Add(mApp);
            menu.Items.Add(mSession);
            menu.Items.Add(mHelp);
            MainMenuStrip = menu;

            // 左侧：搜索 + 服务器树
            _search = new TextBox { Dock = DockStyle.Top };
            SetCue(_search, "搜索服务器");
            _search.TextChanged += (s, e) => BuildTree();
            _search.KeyDown += (s, e) =>
            {
                if (e.KeyCode == Keys.Enter) { OpenSelectedOrFirst(); e.SuppressKeyPress = true; }
                else if (e.KeyCode == Keys.Down) { _tree.Focus(); }
            };
            _tree = new TreeView
            {
                Dock = DockStyle.Fill,
                HideSelection = false,
                ShowLines = false,
                FullRowSelect = true,
                ItemHeight = 26,
                BorderStyle = BorderStyle.None,
            };
            _tree.NodeMouseDoubleClick += (s, e) => { var srv = e.Node.Tag as ServerItem; if (srv != null) { var _ = OpenServerAsync(srv); } };
            _tree.KeyDown += (s, e) => { if (e.KeyCode == Keys.Enter) { OpenSelectedOrFirst(); e.SuppressKeyPress = true; } };
            var tip = new ToolTip();
            _tree.NodeMouseHover += (s, e) =>
            {
                var srv = e.Node.Tag as ServerItem;
                tip.SetToolTip(_tree, srv != null && !string.IsNullOrEmpty(srv.Description) ? srv.Description : "");
            };
            _tree.ShowNodeToolTips = false;

            // 右侧：标签页
            _tabs = new TabControl { Dock = DockStyle.Fill, Padding = new Point(14, 5) };
            _tabs.SelectedIndexChanged += OnTabChanged;
            _tabs.MouseUp += OnTabsMouseUp;
            _tabMenu = new ContextMenuStrip();
            _tabMenu.Items.Add("重新连接", null, async (s, e) => { var t = TabFromMenu(); if (t != null) await t.ConnectAsync(); });
            _tabMenu.Items.Add("断开", null, (s, e) => { var t = TabFromMenu(); if (t != null) t.Disconnect(false); });
            _tabMenu.Items.Add("全屏", null, (s, e) => { var t = TabFromMenu(); if (t != null) t.ToggleFullScreen(); });
            _tabMenu.Items.Add(new ToolStripSeparator());
            _tabMenu.Items.Add("关闭", null, (s, e) => CloseTab(_tabMenu.Tag as TabPage));

            var welcome = new Label
            {
                Dock = DockStyle.Fill,
                TextAlign = ContentAlignment.MiddleCenter,
                ForeColor = Color.DimGray,
                Font = new Font("Microsoft YaHei UI", 12F),
                Text = "双击左侧的服务器开始连接\n\n快捷键：F5 刷新列表　F11 全屏　Ctrl+W 关闭标签　Ctrl+L 锁定",
            };

            _split = new SplitContainer { Dock = DockStyle.Fill, FixedPanel = FixedPanel.Panel1 };
            _split.Panel1.Controls.Add(_tree);
            _split.Panel1.Controls.Add(_search);
            _split.Panel2.Controls.Add(_tabs);
            _split.Panel2.Controls.Add(welcome);
            _tabs.ControlAdded += (s, e) => { welcome.Visible = _tabs.TabCount == 0; _tabs.Visible = _tabs.TabCount > 0; };
            _tabs.ControlRemoved += (s, e) => BeginInvoke(new Action(() => { welcome.Visible = _tabs.TabCount == 0; _tabs.Visible = _tabs.TabCount > 0; }));
            _tabs.Visible = false;

            // 状态栏
            var status = new StatusStrip();
            _userLabel = new ToolStripStatusLabel(_api.User.DisplayName + "（" + _api.User.Username + "）");
            _syncLabel = new ToolStripStatusLabel("") { Spring = true, TextAlign = ContentAlignment.MiddleLeft };
            _updateLabel = new ToolStripStatusLabel("") { IsLink = true, Visible = false };
            _updateLabel.Click += (s, e) => { if (!string.IsNullOrEmpty(_updateUrl)) OpenUrl(_updateUrl); };
            status.Items.Add(_userLabel);
            status.Items.Add(_syncLabel);
            status.Items.Add(_updateLabel);

            Controls.Add(_split);
            Controls.Add(menu);
            Controls.Add(status);

            _syncTimer = new Timer { Interval = (int)SyncInterval.TotalMilliseconds };
            _syncTimer.Tick += async (s, e) => await RefreshServersAsync(false);
            _idleTimer = new Timer { Interval = 15000 };
            _idleTimer.Tick += OnIdleTick;
        }

        protected override async void OnShown(EventArgs e)
        {
            base.OnShown(e);
            try { _split.SplitterDistance = 260; } catch (InvalidOperationException) { }
            _syncTimer.Start();
            _idleTimer.Start();
            await RefreshServersAsync(true);
            _search.Focus();
        }

        // ---------------- 服务器列表 ----------------

        private async Task RefreshServersAsync(bool showErrors)
        {
            try
            {
                _syncLabel.Text = "正在同步…";
                _servers = await _sync.RefreshAsync();
                BuildTree();
                _syncLabel.Text = string.Format("{0} 台服务器，同步于 {1:HH:mm}", _servers.Count, _sync.LastSync);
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

        private void BuildTree()
        {
            string q = _search.Text.Trim();
            var selected = _tree.SelectedNode != null ? _tree.SelectedNode.Tag as ServerItem : null;
            _tree.BeginUpdate();
            _tree.Nodes.Clear();
            var groups = new Dictionary<string, TreeNode>();
            TreeNode toSelect = null;
            foreach (var s in _servers)
            {
                if (q.Length > 0 &&
                    s.Name.IndexOf(q, StringComparison.OrdinalIgnoreCase) < 0 &&
                    (s.Group ?? "").IndexOf(q, StringComparison.OrdinalIgnoreCase) < 0 &&
                    (s.Description ?? "").IndexOf(q, StringComparison.OrdinalIgnoreCase) < 0)
                    continue;
                string g = string.IsNullOrEmpty(s.Group) ? "未分组" : s.Group;
                TreeNode gn;
                if (!groups.TryGetValue(g, out gn))
                {
                    gn = new TreeNode(g) { ForeColor = Color.DimGray };
                    groups[g] = gn;
                    _tree.Nodes.Add(gn);
                }
                var label = s.HasCredential ? s.Name : s.Name + "（未配置账号）";
                var n = new TreeNode(label) { Tag = s };
                if (!s.HasCredential) n.ForeColor = Color.Gray;
                gn.Nodes.Add(n);
                if (selected != null && selected.Id == s.Id) toSelect = n;
            }
            _tree.ExpandAll();
            if (toSelect != null) _tree.SelectedNode = toSelect;
            _tree.EndUpdate();
        }

        private void OpenSelectedOrFirst()
        {
            var srv = _tree.SelectedNode != null ? _tree.SelectedNode.Tag as ServerItem : null;
            if (srv == null)
            {
                foreach (TreeNode g in _tree.Nodes)
                {
                    if (g.Nodes.Count > 0) { srv = g.Nodes[0].Tag as ServerItem; break; }
                }
            }
            if (srv != null) { var _ = OpenServerAsync(srv); }
        }

        // ---------------- 标签页 ----------------

        private RdpTab CurrentTab()
        {
            return _tabs.SelectedTab != null && _tabs.SelectedTab.Controls.Count > 0 ? _tabs.SelectedTab.Controls[0] as RdpTab : null;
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
        }

        private void OnTabChanged(object sender, EventArgs e)
        {
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                if (t != null && p != _tabs.SelectedTab && t.LastActive == DateTime.MaxValue) t.LastActive = DateTime.Now;
            }
            var cur = CurrentTab();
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
            if (page == null) return;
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
            if (_locked) return;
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
                DateTime since = p == _tabs.SelectedTab ? _minimizedAt : t.LastActive;
                if (since != DateTime.MaxValue && now - since >= limit)
                {
                    Log.Write("后台闲置，自动断开 " + t.Server.Name);
                    t.Disconnect(true);
                }
            }
        }

        private async Task LockAsync()
        {
            if (_locked) return;
            _locked = true;
            Log.Write("闲置锁定");
            _split.Visible = false;
            foreach (TabPage p in _tabs.TabPages)
            {
                var t = TabOf(p);
                // 全屏状态下先退出全屏，锁定窗口才能显示在最前面
                if (t != null) try { t.ExitFullScreen(); } catch (Exception) { }
            }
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
            _split.Visible = true;
            var cur = CurrentTab();
            if (cur != null) cur.FocusSession();
        }

        private async Task ReloginAsync()
        {
            if (_reloginShowing || _locked) return;
            _reloginShowing = true;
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

        private void ShowSettings()
        {
            using (var f = new SettingsForm(_settings)) f.ShowDialog(this);
        }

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

        [System.Runtime.InteropServices.DllImport("user32.dll", CharSet = System.Runtime.InteropServices.CharSet.Unicode)]
        private static extern IntPtr SendMessage(IntPtr hWnd, int msg, IntPtr wParam, string lParam);

        /// <summary>给文本框设置灰色提示文字。</summary>
        private static void SetCue(TextBox box, string text)
        {
            box.HandleCreated += (s, e) => SendMessage(box.Handle, 0x1501 /* EM_SETCUEBANNER */, (IntPtr)1, text);
        }
    }
}
