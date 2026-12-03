using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Linq;
using System.Windows.Forms;
using Yunway.Client.Models;
using Yunway.Client.Rdp;

namespace Yunway.Client.Forms
{
    internal sealed class ServerWorkspace : UserControl
    {
        private static readonly Color RowLine = Color.FromArgb(219, 230, 241);
        private static readonly Color RowSoft = Color.FromArgb(234, 243, 255);
        private static readonly Font RowNameFont = new Font(Ui.Font, FontStyle.Bold);
        private readonly TextBox _search = Ui.TextBox();
        private readonly ListBox _groups;
        private readonly Panel _list;
        private readonly Panel _rowsHost;
        private readonly List<ServerRow> _rows = new List<ServerRow>();
        private readonly Dictionary<string, RdpState> _sessionStates = new Dictionary<string, RdpState>(StringComparer.Ordinal);
        private readonly Panel _banner;
        private readonly Label _recentName;
        private readonly Label _empty;
        private readonly Label _heading;
        private readonly Label _listLabel;
        private IList<ServerItem> _servers = new List<ServerItem>();
        private readonly Label _filterLabel;
        private readonly Button _clearFilter;
        private ServerRow _selected;
        public IList<ServerItem> Servers => _servers;
        public string CurrentUserName { get; set; }
        public event Action<ServerItem> Connect;
        public event Action<string> Disconnect;
        public event Action<string> ShowSession;
        public event Action RefreshRequested;

        public ServerWorkspace(Panel groupPanel)
        {
            SuspendLayout();
            AutoScaleDimensions = new SizeF(96F, 96F);
            AutoScaleMode = AutoScaleMode.Dpi;
            Dock = DockStyle.Fill;
            BackColor = Color.White;
            ForeColor = Ui.Ink;
            Padding = new Padding(22, 16, 22, 12);
            _groups = new ListBox { Dock = DockStyle.Fill, IntegralHeight = false, BorderStyle = BorderStyle.None,
                BackColor = Ui.Ice, ForeColor = Ui.Ink, AccessibleName = "服务器分组",
                DrawMode = DrawMode.OwnerDrawFixed, Cursor = Cursors.Hand };
            _groups.ItemHeight = GroupPixels(34);
            _groups.HandleCreated += (sender, e) => _groups.ItemHeight = GroupPixels(34);
            _groups.DpiChangedAfterParent += (sender, e) => _groups.ItemHeight = GroupPixels(34);
            _groups.DrawItem += DrawGroupRow;
            groupPanel.Padding = new Padding(0, 9, 0, 4);
            groupPanel.Controls.Add(_groups);
            groupPanel.Controls.Add(new Label { Text = "服务器分组", ForeColor = Ui.Muted, Font = GroupSelectedFont, Dock = DockStyle.Top, Height = 30,
                Padding = new Padding(12, 0, 0, 0), TextAlign = ContentAlignment.MiddleLeft });

            _heading = new Label { Dock = DockStyle.Fill, Text = "我的服务器", Font = Ui.TitleFont,
                TextAlign = ContentAlignment.MiddleLeft, AutoEllipsis = true, UseMnemonic = false, Margin = Padding.Empty };
            var header = new TableLayoutPanel { Dock = DockStyle.Top, ColumnCount = 4, RowCount = 1, Height = 50, TabIndex = 0 };
            header.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            header.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            header.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 140));
            header.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            _search.AccessibleName = "搜索服务器";
            _search.Dock = DockStyle.None;
            _search.Anchor = AnchorStyles.Left | AnchorStyles.Right;
            var refresh = Ui.Button("刷新");
            refresh.Anchor = AnchorStyles.Right;
            refresh.Margin = new Padding(8, 0, 0, 0);
            refresh.TabIndex = 1;
            refresh.Click += (s,e) => { var handler = RefreshRequested; if (handler != null) handler(); };
            header.Controls.Add(_heading, 0, 0);
            header.Controls.Add(new Label { Text = "搜索", AutoSize = true, Anchor = AnchorStyles.Left, ForeColor = Ui.Muted }, 1, 0);
            header.Controls.Add(_search, 2, 0);
            header.Controls.Add(refresh, 3, 0);

            _banner = new SkyPanel(SkyScene.Banner) { Dock = DockStyle.Top, Height = 80, Padding = new Padding(18, 8, 18, 8), TabIndex = 1 };
            _banner.SizeChanged += (s,e) => UpdateBannerRegion();
            _banner.DpiChangedAfterParent += (s,e) => UpdateBannerRegion();
            var recentLabel = new Label { Text = "最近连接", Height = 23, Dock = DockStyle.Top,
                ForeColor = Color.FromArgb(233, 245, 255), BackColor = Color.Transparent,
                TextAlign = ContentAlignment.BottomLeft, Margin = Padding.Empty };
            _recentName = new Label { AutoEllipsis = true, Dock = DockStyle.Fill, Font = Ui.TitleFont,
                ForeColor = Color.White, BackColor = Color.Transparent, UseMnemonic = false,
                TextAlign = ContentAlignment.MiddleLeft, Margin = Padding.Empty };
            _banner.Controls.Add(_recentName);
            _banner.Controls.Add(recentLabel);

            var listArea = new Panel { Dock = DockStyle.Fill, Padding = new Padding(0, 8, 0, 0), TabIndex = 2 };
            var filterBar = new Panel { Dock = DockStyle.Top, Height = 36, TabIndex = 0 };
            _filterLabel = new Label { Dock = DockStyle.Fill, ForeColor = Ui.Muted, AutoEllipsis = true,
                TextAlign = ContentAlignment.MiddleLeft, UseMnemonic = false, AccessibleName = "当前筛选" };
            _clearFilter = Ui.Button("清除筛选");
            _clearFilter.AccessibleName = "清除筛选";
            _clearFilter.Dock = DockStyle.Right;
            _clearFilter.Click += (s,e) =>
            {
                FocusSearch();
                _search.Clear();
                if (_groups.Items.Count > 0) _groups.SelectedIndex = 0;
            };
            filterBar.Controls.Add(_filterLabel);
            filterBar.Controls.Add(_clearFilter);
            var listBody = new Panel { Dock = DockStyle.Fill, TabIndex = 2 };
            _listLabel = new Label { Dock = DockStyle.Top, Height = 26, Font = RowNameFont, ForeColor = Ui.Muted,
                TextAlign = ContentAlignment.MiddleLeft };
            _list = new Panel { Dock = DockStyle.Fill, AutoScroll = true, AccessibleName = "已授权设备" };
            _rowsHost = new Panel { Dock = DockStyle.Top, Height = 0 };
            _list.Controls.Add(_rowsHost);
            _list.VisibleChanged += (s,e) => { if (_list.Visible) ResizeRows(); };
            _list.DpiChangedAfterParent += (s,e) =>
            {
                // 等动态创建的行和文字控件都切换到新显示器的 DPI 后再量行高。
                if (_list.IsHandleCreated) _list.BeginInvoke(new Action(() => { if (!IsDisposed) ResizeRows(); }));
            };
            _empty = new Label { Dock = DockStyle.Fill, TextAlign = ContentAlignment.MiddleCenter, ForeColor = Ui.Muted,
                AccessibleName = "服务器列表空状态" };
            listBody.Controls.Add(_empty);
            listBody.Controls.Add(_list);
            listArea.Controls.Add(listBody);
            listArea.Controls.Add(_listLabel);
            listArea.Controls.Add(filterBar);
            Controls.Add(listArea);
            Controls.Add(_banner);
            Controls.Add(header);
            UpdateBannerRegion();
            _groups.SelectedIndexChanged += OnGroupChanged;
            _search.TextChanged += (s,e) => Filter();
            _search.PreviewKeyDown += (s,e) =>
            {
                if (e.KeyCode == Keys.Enter || e.KeyCode == Keys.Down) e.IsInputKey = true;
            };
            _search.KeyDown += (s,e) =>
            {
                if (e.KeyCode != Keys.Enter && e.KeyCode != Keys.Down) return;
                if (_rows.Count > 0)
                {
                    SelectRow(_selected ?? _rows[0]);
                    if (e.KeyCode == Keys.Down) _selected.FocusName();
                }
                e.SuppressKeyPress = true;
            };
            SetRecent(null);
            Filter();
            ResumeLayout(true);
        }

        private void UpdateBannerRegion()
        {
            if (_banner.Width <= 0 || _banner.Height <= 0) return;
            using (var path = RoundedRect(_banner.ClientRectangle, ScaleLogical(11)))
                _banner.Region = new Region(path);
        }

        private static int Pixels(Control control, int value) { return (value * control.DeviceDpi + 48) / 96; }
        private int ScaleLogical(int value) { return Pixels(this, value); }
        private static string Group(ServerItem server) { return string.IsNullOrEmpty(server.Group) ? "未分组" : server.Group; }

        private static void DrawDeviceIcon(Graphics graphics, Control control, Rectangle bounds, Color color)
        {
            var state = graphics.Save();
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using (var path = RoundedRect(bounds, Pixels(control, 7)))
            using (var fill = new SolidBrush(RowSoft))
            using (var pen = new Pen(color, Pixels(control, 1)))
            {
                graphics.FillPath(fill, path);
                int x = bounds.Left + bounds.Width / 2;
                int y = bounds.Top + bounds.Height / 2;
                int side = Pixels(control, 7);
                graphics.DrawRectangle(pen, x - side, y - Pixels(control, 6), side * 2, Pixels(control, 10));
                graphics.DrawLine(pen, x, y + Pixels(control, 4), x, y + Pixels(control, 7));
                graphics.DrawLine(pen, x - Pixels(control, 4), y + Pixels(control, 7), x + Pixels(control, 4), y + Pixels(control, 7));
            }
            graphics.Restore(state);
        }

        private static GraphicsPath RoundedRect(Rectangle bounds, int radius)
        {
            int diameter = Math.Max(1, Math.Min(radius * 2, Math.Min(bounds.Width, bounds.Height)));
            var path = new GraphicsPath();
            path.AddArc(bounds.Left, bounds.Top, diameter, diameter, 180, 90);
            path.AddArc(bounds.Right - diameter, bounds.Top, diameter, diameter, 270, 90);
            path.AddArc(bounds.Right - diameter, bounds.Bottom - diameter, diameter, diameter, 0, 90);
            path.AddArc(bounds.Left, bounds.Bottom - diameter, diameter, diameter, 90, 90);
            path.CloseFigure();
            return path;
        }

        private static readonly Color GroupSelection = ColorTranslator.FromHtml("#EAF1F8");
        private static readonly Font GroupSelectedFont = new Font("Segoe UI Semibold", 9F);
        private int GroupPixels(int value) { return (value * _groups.DeviceDpi + 48) / 96; }

        private void DrawGroupRow(object sender, DrawItemEventArgs e)
        {
            if (e.Index < 0 || e.Index >= _groups.Items.Count) return;
            var item = (GroupRow)_groups.Items[e.Index];
            var bounds = e.Bounds;
            var graphics = e.Graphics;
            using (var background = new SolidBrush(_groups.BackColor)) graphics.FillRectangle(background, bounds);
            bool selected = (e.State & DrawItemState.Selected) != 0;
            var state = graphics.Save();
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            if (selected)
            {
                var selection = Rectangle.Inflate(bounds, 0, -GroupPixels(1));
                using (var path = RoundedRect(selection, GroupPixels(6)))
                using (var fill = new SolidBrush(GroupSelection)) graphics.FillPath(fill, path);
            }
            int pad = GroupPixels(12), icon = GroupPixels(14);
            DrawGroupIcon(graphics, new Point(bounds.Left + pad, bounds.Top + (bounds.Height - icon) / 2), item.Name == null);
            graphics.Restore(state);
            const TextFormatFlags flags = TextFormatFlags.SingleLine | TextFormatFlags.VerticalCenter | TextFormatFlags.NoPrefix | TextFormatFlags.NoPadding;
            var count = item.Count.ToString();
            int countWidth = TextRenderer.MeasureText(graphics, count, Ui.Font, Size.Empty, flags).Width;
            int countLeft = bounds.Right - pad - countWidth;
            TextRenderer.DrawText(graphics, count, Ui.Font, new Rectangle(countLeft, bounds.Top, countWidth, bounds.Height), Ui.Muted, flags);
            int left = bounds.Left + pad + icon + GroupPixels(9);
            if (countLeft - left > GroupPixels(6))
                TextRenderer.DrawText(graphics, item.Label, selected ? GroupSelectedFont : Ui.Font,
                    new Rectangle(left, bounds.Top, countLeft - left - GroupPixels(6), bounds.Height),
                    selected ? Ui.Ink : Ui.Muted, flags | TextFormatFlags.EndEllipsis);
            if (_groups.Focused && (e.State & DrawItemState.Focus) != 0)
                ControlPaint.DrawFocusRectangle(graphics, Rectangle.Inflate(bounds, -GroupPixels(3), -GroupPixels(3)), Ui.Ink, selected ? GroupSelection : _groups.BackColor);
        }

        private void DrawGroupIcon(Graphics graphics, Point origin, bool all)
        {
            var state = graphics.Save();
            graphics.TranslateTransform(origin.X, origin.Y);
            graphics.ScaleTransform(_groups.DeviceDpi / 96F, _groups.DeviceDpi / 96F);
            using (var pen = new Pen(Ui.Ink, 1.25F) { LineJoin = LineJoin.Round })
            {
                if (all)
                {
                    graphics.DrawPolygon(pen, new[] { new Point(1, 4), new Point(7, 1), new Point(13, 4), new Point(7, 7) });
                    graphics.DrawLines(pen, new[] { new Point(1, 7), new Point(7, 10), new Point(13, 7) });
                    graphics.DrawLines(pen, new[] { new Point(1, 10), new Point(7, 13), new Point(13, 10) });
                }
                else
                    graphics.DrawPolygon(pen, new[] { new Point(1, 3), new Point(5, 3), new Point(7, 5),
                        new Point(13, 5), new Point(13, 12), new Point(1, 12) });
            }
            graphics.Restore(state);
        }

        private sealed class GroupRow
        {
            public GroupRow(string name, int count) { Name = name; Count = count; }
            public string Name { get; }
            public int Count { get; }
            public string Label => Name ?? "全部服务器";
            public override string ToString() => Label + "  " + Count;
        }

        private void OnGroupChanged(object sender, EventArgs e) { Filter(); }
        public void SetServers(IList<ServerItem> servers, string recentId)
        {
            // 只更新在线名单时沿用当前行，保留焦点、筛选和滚动位置。
            if (_groups.Items.Count > 0 && _servers.Count == servers.Count && _servers.Zip(servers, SameServer).All(same => same))
            {
                for (int i = 0; i < servers.Count; i++)
                    _servers[i].OtherConnectedUsers = servers[i].OtherConnectedUsers;
                foreach (var row in _rows) row.UpdateStatus();
                SetRecent(recentId);
                return;
            }
            _servers = servers.ToList();
            var previousGroup = (_groups.SelectedItem as GroupRow)?.Name;
            _groups.SelectedIndexChanged -= OnGroupChanged;
            _groups.BeginUpdate();
            _groups.Items.Clear();
            _groups.Items.Add(new GroupRow(null, servers.Count));
            int index = 0;
            foreach (var group in servers.GroupBy(Group).OrderBy(group => group.Key))
            {
                int row = _groups.Items.Add(new GroupRow(group.Key, group.Count()));
                if (group.Key == previousGroup) index = row;
            }
            _groups.SelectedIndex = index;
            _groups.EndUpdate();
            _groups.SelectedIndexChanged += OnGroupChanged;
            SetRecent(recentId);
            Filter();
        }

        private static bool SameServer(ServerItem a, ServerItem b)
        {
            return a.Id == b.Id && a.Name == b.Name && a.Host == b.Host && a.Group == b.Group &&
                a.Description == b.Description && a.HasCredential == b.HasCredential &&
                a.CredentialId == b.CredentialId && a.CredentialVersion == b.CredentialVersion;
        }

        public void ClearPresence()
        {
            foreach (var server in _servers) server.OtherConnectedUsers = null;
            foreach (var row in _rows) row.UpdateStatus();
        }

        public void SetRecent(string id)
        {
            var recent = _servers.FirstOrDefault(server => server.Id == id);
            _recentName.Text = recent == null ? "尚无连接记录" : recent.Name;
        }

        public void SetSessionState(string serverId, RdpState? state)
        {
            if (string.IsNullOrEmpty(serverId)) return;
            if (state.HasValue) _sessionStates[serverId] = state.Value;
            else _sessionStates.Remove(serverId);
            foreach (var row in _rows)
                if (row.Server.Id == serverId) row.SetState(state);
        }

        private void Filter()
        {
            var group = (_groups.SelectedItem as GroupRow)?.Name;
            string query = _search.Text.Trim();
            string previousId = _selected?.Server.Id;
            _filterLabel.Text = "分组：" + (group ?? "全部服务器") + (query.Length == 0 ? "" : "   ·   搜索：" + query);
            _filterLabel.AccessibleDescription = _filterLabel.Text;
            _clearFilter.Visible = group != null || _search.Text.Length != 0;
            _listLabel.Text = query.Length == 0 ? "已授权设备" : "搜索结果";
            _banner.Visible = group == null && query.Length == 0;
            _list.SuspendLayout();
            _rowsHost.SuspendLayout();
            _list.AutoScrollPosition = Point.Empty;
            foreach (var row in _rows) row.Dispose();
            _rows.Clear();
            _selected = null;
            foreach (var server in _servers)
            {
                if (group != null && Group(server) != group) continue;
                if (query.Length > 0 && !new[] { server.Name, server.Host, Group(server), server.Description }.Any(
                    value => value != null && value.IndexOf(query, StringComparison.OrdinalIgnoreCase) >= 0)) continue;
                var row = new ServerRow(this, server) { TabIndex = _rows.Count };
                _rowsHost.Controls.Add(row);
                _rows.Add(row);
                if (!string.IsNullOrEmpty(server.Id) && _sessionStates.TryGetValue(server.Id, out var state)) row.SetState(state);
                if (server.Id != null && server.Id == previousId) SelectRow(row);
            }
            ResizeRows();
            _rowsHost.ResumeLayout(true);
            _list.ResumeLayout(true);
            _empty.Text = _servers.Count == 0 ? "暂无已授权的服务器" : "没有匹配的服务器";
            _empty.Visible = _rows.Count == 0;
            _list.Visible = _rows.Count > 0;
        }

        private void ResizeRows()
        {
            int top = 0;
            foreach (var row in _rows)
            {
                int height = row.RequiredHeight;
                row.SetBounds(0, top, _rowsHost.ClientSize.Width, height);
                top += height;
            }
            _rowsHost.Height = top;
        }

        public void FocusSearch() { _search.Focus(); }

        private void SelectRow(ServerRow row)
        {
            if (_selected == row) return;
            _selected?.SetSelected(false);
            _selected = row;
            row.SetSelected(true);
        }

        private sealed class ServerRow : Panel
        {
            private readonly Button _name;
            private readonly Label _detail;
            private readonly Label _status;
            private readonly Button _connect;
            private readonly Button _disconnect;
            private RdpState? _state;
            private readonly string _currentUserName;

            public ServerItem Server { get; }

            public ServerRow(ServerWorkspace workspace, ServerItem server)
            {
                Server = server;
                _currentUserName = workspace.CurrentUserName;
                SuspendLayout();
                DoubleBuffered = true;
                Anchor = AnchorStyles.Left | AnchorStyles.Top | AnchorStyles.Right;
                BackColor = Color.White;
                _name = new Button { Text = server.Name ?? "", AutoEllipsis = true, Font = RowNameFont,
                    FlatStyle = FlatStyle.Flat, TextAlign = ContentAlignment.MiddleLeft, UseMnemonic = false,
                    UseVisualStyleBackColor = false, TabIndex = 0 };
                _name.FlatAppearance.BorderSize = 0;
                _name.FlatAppearance.MouseOverBackColor = RowSoft;
                _name.FlatAppearance.MouseDownBackColor = Ui.Hover;
                var details = new[] { string.IsNullOrWhiteSpace(server.Host) ? null : "地址 " + server.Host,
                    Group(server), server.Description };
                _detail = new Label { Text = string.Join("  ·  ", details.Where(value => !string.IsNullOrWhiteSpace(value))),
                    Font = Ui.Font, ForeColor = Ui.Muted, AutoEllipsis = true, UseMnemonic = false, BackColor = Color.Transparent,
                    TextAlign = ContentAlignment.MiddleLeft };
                _status = new Label { AccessibleName = (server.Name ?? "") + " 状态", Font = Ui.Font, AutoEllipsis = true, UseMnemonic = false,
                    TextAlign = ContentAlignment.MiddleLeft, BackColor = Color.Transparent };
                _connect = CreateAction("连接", 1);
                _disconnect = CreateAction("断开", 2);
                Controls.AddRange(new Control[] { _name, _detail, _status, _connect, _disconnect });
                Click += (s,e) => { workspace.SelectRow(this); FocusName(); };
                _detail.Click += (s,e) => { workspace.SelectRow(this); FocusName(); };
                _status.Click += (s,e) => { workspace.SelectRow(this); FocusName(); };
                _name.Enter += (s,e) => workspace.SelectRow(this);
                _connect.Enter += (s,e) => workspace.SelectRow(this);
                _disconnect.Enter += (s,e) => workspace.SelectRow(this);
                _name.Click += (s,e) =>
                {
                    workspace.SelectRow(this);
                    if (_state == RdpState.Connected) workspace.ShowSession?.Invoke(server.Id);
                };
                _connect.Click += (s,e) =>
                {
                    workspace.SelectRow(this);
                    if (_connect.Enabled) workspace.Connect?.Invoke(server);
                };
                _disconnect.Click += (s,e) =>
                {
                    workspace.SelectRow(this);
                    if (_disconnect.Enabled) workspace.Disconnect?.Invoke(server.Id);
                };
                SetState(null);
                SetSelected(false);
                ResumeLayout(true);
            }

            private Button CreateAction(string text, int tabIndex)
            {
                var button = Ui.Button(text);
                button.AutoSize = false;
                button.MinimumSize = Size.Empty;
                button.Font = Ui.Font;
                button.TabIndex = tabIndex;
                button.AccessibleName = text + " " + _name.Text;
                return button;
            }

            public void SetState(RdpState? state)
            {
                _state = state;
                bool connected = state == RdpState.Connected;
                bool connecting = state == RdpState.Connecting;
                _name.AccessibleName = (connected ? "切换到会话 " : "") + _name.Text;
                _name.Cursor = connected ? Cursors.Hand : Cursors.Default;
                _name.ForeColor = connected ? Ui.Accent : Server.HasCredential ? Ui.Ink : Ui.Muted;
                _connect.Enabled = !connected && !connecting && Server.HasCredential;
                _disconnect.Enabled = connected || connecting;
                _connect.Cursor = _connect.Enabled ? Cursors.Hand : Cursors.Default;
                _disconnect.Cursor = _disconnect.Enabled ? Cursors.Hand : Cursors.Default;
                UpdateStatus();
                Invalidate();
            }

            public void UpdateStatus()
            {
                string local;
                switch (_state)
                {
                    case RdpState.Connected: local = string.IsNullOrEmpty(_currentUserName) ? "已连接" : _currentUserName + "（我）已连接"; break;
                    case RdpState.Connecting: local = "连接中"; break;
                    case RdpState.Disconnected: local = "已断开"; break;
                    case RdpState.Error: local = "连接失败"; break;
                    default: local = ""; break;
                }
                if (!Server.HasCredential && _state != RdpState.Connected && _state != RdpState.Connecting) local = "未配置凭据";
                var others = Server.OtherConnectedUsers;
                string peers = "";
                if (others == null) peers = "同事连接状态未知";
                else if (others.Length > 0) peers = string.Join("、", others) + " 已连接";
                if (peers.Length > 0) local = local.Length == 0 ? peers : local + " · " + peers;
                _status.Text = local.Length == 0 ? "未连接" : local;
                _status.ForeColor = _state == RdpState.Error ? Ui.ErrorColor :
                    _state == RdpState.Connected || others?.Length > 0 ? Color.FromArgb(19, 111, 69) : Ui.Muted;
                _connect.AccessibleDescription = _disconnect.AccessibleDescription = _status.AccessibleDescription = _status.Text;
            }

            public void SetSelected(bool selected)
            {
                BackColor = selected ? RowSoft : Color.White;
                _name.BackColor = BackColor;
            }

            public void FocusName() { _name.Focus(); }

            private int NameHeight => _name.GetPreferredSize(Size.Empty).Height;
            private int DetailHeight => _detail.GetPreferredSize(Size.Empty).Height;
            private int ActionHeight => Math.Max(Pixels(this, 32), _disconnect.GetPreferredSize(Size.Empty).Height);
            public int RequiredHeight => Math.Max(Pixels(this, 54),
                Math.Max(NameHeight + Pixels(this, 2) + DetailHeight, ActionHeight) + Pixels(this, 8));

            protected override void OnLayout(LayoutEventArgs e)
            {
                base.OnLayout(e);
                if (_disconnect == null) return;
                int left = Pixels(this, 47);
                int right = Math.Max(left, Width - Pixels(this, 6));
                int actionWidth = Pixels(this, 82), actionHeight = ActionHeight;
                int connectLeft = Math.Max(left, right - 2 * actionWidth - Pixels(this, 8));
                int statusWidth = Math.Max(Pixels(this, 125), Math.Min(Pixels(this, 360), (connectLeft - left) / 2));
                int statusLeft = Math.Max(left, connectLeft - statusWidth);
                int nameWidth = Math.Max(0, statusLeft - left - Pixels(this, 8));
                int middle = Height / 2;
                int nameHeight = NameHeight, detailHeight = DetailHeight, gap = Pixels(this, 2);
                int top = (Height - nameHeight - gap - detailHeight) / 2;
                _name.SetBounds(left - Pixels(this, 2), top, nameWidth, nameHeight);
                _detail.SetBounds(left, top + nameHeight + gap, nameWidth, detailHeight);
                _status.SetBounds(statusLeft, 0, Math.Max(0, connectLeft - statusLeft - Pixels(this, 8)), Height);
                _connect.SetBounds(connectLeft, middle - actionHeight / 2, actionWidth, actionHeight);
                _disconnect.SetBounds(Math.Max(left, right - actionWidth), middle - actionHeight / 2, actionWidth, actionHeight);
            }

            protected override void OnPaint(PaintEventArgs e)
            {
                base.OnPaint(e);
                int icon = Pixels(this, 32);
                DrawDeviceIcon(e.Graphics, this, new Rectangle(Pixels(this, 4), (Height - icon) / 2, icon, icon),
                    Server.HasCredential || _state == RdpState.Connected ? Ui.Ink : Ui.Muted);
                using (var line = new Pen(RowLine)) e.Graphics.DrawLine(line, 0, Height - 1, Width, Height - 1);
            }
        }
    }
}
