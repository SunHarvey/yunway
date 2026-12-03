using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Linq;
using System.Windows.Forms;
using Yunway.Client.Models;

namespace Yunway.Client.Forms
{
    internal sealed class ServerWorkspace : UserControl
    {
        private static readonly Color RowLine = Color.FromArgb(219, 230, 241);
        private static readonly Color RowSoft = Color.FromArgb(234, 243, 255);
        private static readonly Font RowNameFont = new Font(Ui.Font, FontStyle.Bold);
        private readonly TextBox _search = Ui.TextBox();
        private readonly ListBox _groups;
        private readonly ListBox _list;
        private readonly Panel _banner;
        private readonly Label _recentName;
        private readonly Button _recentButton;
        private readonly Label _empty;
        private readonly Label _heading;
        private readonly Label _listLabel;
        private IList<ServerItem> _servers = new List<ServerItem>();
        private ServerItem _recent;
        private int _hoveredRow = -1;
        public IList<ServerItem> Servers => _servers;
        public event Action<ServerItem> Connect;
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

            _banner = new SkyPanel(SkyScene.Banner) { Dock = DockStyle.Top, Height = 170, Padding = new Padding(25, 0, 25, 0), TabIndex = 1 };
            _banner.SizeChanged += (s,e) => UpdateBannerRegion();
            _banner.DpiChangedAfterParent += (s,e) => UpdateBannerRegion();
            var recentLabel = new Label { Text = "最近连接", AutoSize = true, ForeColor = Color.FromArgb(233, 245, 255),
                BackColor = Color.Transparent, Margin = Padding.Empty };
            _recentName = new Label { AutoEllipsis = true, Height = 34, Dock = DockStyle.Fill, Font = Ui.TitleFont,
                ForeColor = Color.White, BackColor = Color.Transparent, UseMnemonic = false,
                TextAlign = ContentAlignment.MiddleLeft, Margin = new Padding(0, 3, 0, 9) };
            _recentButton = Ui.Button("连接桌面  ↗");
            _recentButton.AccessibleName = "连接桌面";
            _recentButton.ForeColor = Ui.Accent;
            _recentButton.FlatAppearance.BorderSize = 0;
            _recentButton.FlatAppearance.MouseOverBackColor = Ui.Ice;
            _recentButton.Anchor = AnchorStyles.Left;
            _recentButton.Margin = Padding.Empty;
            _recentButton.Click += (s,e) => RequestConnect(_recent);
            var recentContent = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 5, BackColor = Color.Transparent };
            recentContent.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            recentContent.RowStyles.Add(new RowStyle(SizeType.Percent, 50));
            for (int i = 0; i < 3; i++) recentContent.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            recentContent.RowStyles.Add(new RowStyle(SizeType.Percent, 50));
            recentContent.Controls.Add(recentLabel, 0, 1);
            recentContent.Controls.Add(_recentName, 0, 2);
            recentContent.Controls.Add(_recentButton, 0, 3);
            _banner.Controls.Add(recentContent);

            var listArea = new Panel { Dock = DockStyle.Fill, Padding = new Padding(0, 15, 0, 0), TabIndex = 2 };
            var listBody = new Panel { Dock = DockStyle.Fill };
            _listLabel = new Label { Dock = DockStyle.Top, Height = 26, Font = RowNameFont, ForeColor = Ui.Muted };
            _list = new ListBox { Dock = DockStyle.Fill, DrawMode = DrawMode.OwnerDrawFixed, IntegralHeight = false,
                BorderStyle = BorderStyle.None, BackColor = Color.White, ForeColor = Ui.Ink, AccessibleName = "已授权设备" };
            _list.HandleCreated += (s,e) => UpdateRowHeight();
            _list.DpiChangedAfterParent += (s,e) => UpdateRowHeight();
            _list.DrawItem += DrawServerRow;
            _list.GotFocus += (s,e) => _list.Invalidate();
            _list.LostFocus += (s,e) => _list.Invalidate();
            _list.MouseMove += (s,e) => SetHoveredRow(RowAt(e.Location));
            _list.MouseLeave += (s,e) => SetHoveredRow(-1);
            _list.MouseClick += (s,e) =>
            {
                if (e.Button != MouseButtons.Left) return;
                int index = RowAt(e.Location);
                if (index >= 0) RequestConnect(((ServerRow)_list.Items[index]).Server);
            };
            _list.KeyDown += (s,e) =>
            {
                if (e.KeyCode != Keys.Enter) return;
                RequestConnect(Selected);
                e.SuppressKeyPress = true;
            };
            _empty = new Label { Dock = DockStyle.Fill, TextAlign = ContentAlignment.MiddleCenter, ForeColor = Ui.Muted };
            listBody.Controls.Add(_empty);
            listBody.Controls.Add(_list);
            listArea.Controls.Add(listBody);
            listArea.Controls.Add(_listLabel);
            Controls.Add(listArea);
            Controls.Add(_banner);
            Controls.Add(header);
            UpdateBannerRegion();
            _groups.SelectedIndexChanged += OnGroupChanged;
            _search.TextChanged += (s,e) => Filter();
            _search.KeyDown += (s,e) =>
            {
                if (e.KeyCode == Keys.Enter && _list.Items.Count > 0)
                {
                    RequestConnect(Selected ?? ((ServerRow)_list.Items[0]).Server);
                    e.SuppressKeyPress = true;
                }
                if (e.KeyCode == Keys.Down) { FocusList(); e.SuppressKeyPress = true; }
            };
            SetRecent(null);
            ResumeLayout(true);
        }

        private void UpdateBannerRegion()
        {
            if (_banner.Width <= 0 || _banner.Height <= 0) return;
            using (var path = RoundedRect(_banner.ClientRectangle, ScaleLogical(11)))
                _banner.Region = new Region(path);
        }

        private void UpdateRowHeight() { _list.ItemHeight = ScaleLogical(53); }
        private int ScaleLogical(int value) { return (value * DeviceDpi + 48) / 96; }
        private ServerItem Selected { get { return (_list.SelectedItem as ServerRow)?.Server; } }
        private static string Group(ServerItem server) { return string.IsNullOrEmpty(server.Group) ? "未分组" : server.Group; }

        private int RowAt(Point location)
        {
            int index = _list.IndexFromPoint(location);
            return index >= 0 && _list.GetItemRectangle(index).Contains(location) ? index : -1;
        }

        private void SetHoveredRow(int index)
        {
            if (_hoveredRow == index) return;
            _hoveredRow = index;
            _list.Cursor = index < 0 ? Cursors.Default : Cursors.Hand;
            _list.Invalidate();
        }

        private void DrawServerRow(object sender, DrawItemEventArgs e)
        {
            if (e.Index < 0 || e.Index >= _list.Items.Count) return;
            var server = ((ServerRow)_list.Items[e.Index]).Server;
            var bounds = e.Bounds;
            bool selected = (e.State & DrawItemState.Selected) != 0;
            using (var background = new SolidBrush(selected ? Ui.Hover : e.Index == _hoveredRow ? RowSoft : Color.White))
                e.Graphics.FillRectangle(background, bounds);
            if (e.Index < _list.Items.Count - 1)
            {
                using (var line = new Pen(RowLine))
                    e.Graphics.DrawLine(line, bounds.Left, bounds.Bottom - 1, bounds.Right, bounds.Bottom - 1);
            }

            int centerY = bounds.Top + bounds.Height / 2;
            int iconSize = ScaleLogical(32);
            var icon = new Rectangle(bounds.Left + ScaleLogical(4), centerY - iconSize / 2, iconSize, iconSize);
            DrawDeviceIcon(e.Graphics, icon, server.HasCredential ? Ui.Ink : Ui.Muted);
            int arrowCenter = bounds.Right - ScaleLogical(16);
            DrawArrow(e.Graphics, arrowCenter, centerY);

            const TextFormatFlags flags = TextFormatFlags.VerticalCenter | TextFormatFlags.SingleLine |
                TextFormatFlags.EndEllipsis | TextFormatFlags.NoPadding | TextFormatFlags.NoPrefix;
            int textLeft = icon.Right + ScaleLogical(10);
            int textRight = arrowCenter - ScaleLogical(12);
            int textWidth = textRight - textLeft;
            if (textWidth > 0)
            {
                string description = server.HasCredential ? server.Description : "未配置 Windows 账号";
                int lineHeight = ScaleLogical(18);
                TextRenderer.DrawText(e.Graphics, server.Name ?? "", RowNameFont,
                    new Rectangle(textLeft, centerY - lineHeight, textWidth, lineHeight), server.HasCredential ? Ui.Ink : Ui.Muted, flags);
                string group = Group(server);
                var detail = new Rectangle(textLeft, centerY, textWidth, lineHeight);
                TextRenderer.DrawText(e.Graphics, group, Ui.Font, detail, Ui.Muted, flags);
                if (!string.IsNullOrWhiteSpace(description))
                {
                    int afterGroup = TextRenderer.MeasureText(e.Graphics, group + "  ·  ", Ui.Font, Size.Empty, flags).Width;
                    if (afterGroup < textWidth)
                    {
                        detail.X += afterGroup;
                        detail.Width -= afterGroup;
                        TextRenderer.DrawText(e.Graphics, description, Ui.Font, detail, Ui.Muted, flags);
                    }
                }
            }
            if (_list.Focused && (e.State & DrawItemState.Focus) != 0)
                ControlPaint.DrawFocusRectangle(e.Graphics, Rectangle.Inflate(bounds, -1, -1), Ui.Ink, Ui.Hover);
        }

        private void DrawDeviceIcon(Graphics graphics, Rectangle bounds, Color color)
        {
            var state = graphics.Save();
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using (var path = RoundedRect(bounds, ScaleLogical(7)))
            using (var fill = new SolidBrush(RowSoft))
            using (var pen = new Pen(color, ScaleLogical(1)))
            {
                graphics.FillPath(fill, path);
                int x = bounds.Left + bounds.Width / 2;
                int y = bounds.Top + bounds.Height / 2;
                int side = ScaleLogical(7);
                graphics.DrawRectangle(pen, x - side, y - ScaleLogical(6), side * 2, ScaleLogical(10));
                graphics.DrawLine(pen, x, y + ScaleLogical(4), x, y + ScaleLogical(7));
                graphics.DrawLine(pen, x - ScaleLogical(4), y + ScaleLogical(7), x + ScaleLogical(4), y + ScaleLogical(7));
            }
            graphics.Restore(state);
        }

        private void DrawArrow(Graphics graphics, int x, int y)
        {
            var state = graphics.Save();
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using (var pen = new Pen(Ui.Muted, ScaleLogical(1)) { StartCap = LineCap.Round, EndCap = LineCap.Round, LineJoin = LineJoin.Round })
            {
                int radius = ScaleLogical(4);
                graphics.DrawLine(pen, x - ScaleLogical(7), y, x + radius, y);
                graphics.DrawLines(pen, new[] { new Point(x, y - radius), new Point(x + radius, y), new Point(x, y + radius) });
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
            _servers = servers;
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
        }

        public void SetRecent(string id)
        {
            _recent = _servers.FirstOrDefault(server => server.Id == id && server.HasCredential);
            _recentName.Text = _recent == null ? "尚无连接记录" : _recent.Name;
            _recentButton.Visible = _recent != null;
            Filter();
        }

        private void Filter()
        {
            string group = (_groups.SelectedItem as GroupRow)?.Name;
            string query = _search.Text.Trim();
            var selected = Selected;
            _heading.Text = group ?? "我的服务器";
            _listLabel.Text = query.Length == 0 ? "已授权设备" : "搜索结果";
            _banner.Visible = group == null && query.Length == 0;
            _list.BeginUpdate();
            SetHoveredRow(-1);
            _list.Items.Clear();
            foreach (var server in _servers)
            {
                if (group != null && Group(server) != group) continue;
                if (query.Length > 0 && !new[] { server.Name, Group(server), server.Description }.Any(
                    value => value != null && value.IndexOf(query, StringComparison.OrdinalIgnoreCase) >= 0)) continue;
                int index = _list.Items.Add(new ServerRow(server));
                if (selected != null && server.Id == selected.Id) _list.SelectedIndex = index;
            }
            _list.EndUpdate();
            _empty.Text = _servers.Count == 0 ? "暂无已授权的服务器" : "没有匹配的服务器";
            _empty.Visible = _list.Items.Count == 0;
            _list.Visible = _list.Items.Count > 0;
        }

        public void FocusSearch() { _search.Focus(); }
        public void ConnectSelection()
        {
            var server = Selected ?? (_list.Items.Count == 1 ? ((ServerRow)_list.Items[0]).Server : null);
            if (server == null) { FocusList(); return; }
            RequestConnect(server);
        }

        private void FocusList()
        {
            if (_list.Items.Count == 0) return;
            if (_list.SelectedIndex < 0) _list.SelectedIndex = 0;
            _list.Focus();
        }

        private void RequestConnect(ServerItem server)
        {
            var handler = Connect;
            if (server != null && handler != null) handler(server);
        }

        private sealed class ServerRow
        {
            public ServerRow(ServerItem server) { Server = server; }
            public ServerItem Server { get; }
            public override string ToString() { return Server.Name ?? ""; }
        }
    }
}
