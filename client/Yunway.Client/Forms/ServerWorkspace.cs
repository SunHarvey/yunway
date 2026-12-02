using System;
using System.Collections.Generic;
using System.Drawing;
using System.Linq;
using System.Windows.Forms;
using Yunway.Client.Models;

namespace Yunway.Client.Forms
{
    internal sealed class ServerWorkspace : UserControl
    {
        private readonly TextBox _search = Ui.TextBox();
        private readonly ListBox _groups;
        private readonly ListView _list;
        private readonly Panel _banner;
        private readonly Label _recentName;
        private readonly Button _recentButton;
        private readonly Label _empty;
        private readonly Label _heading;
        private IList<ServerItem> _servers = new List<ServerItem>();
        private ServerItem _recent;
        public event Action<ServerItem> Connect;
        public event Action RefreshRequested;

        public ServerWorkspace(Panel groupPanel)
        {
            Dock = DockStyle.Fill;
            BackColor = Color.White;
            ForeColor = Ui.Ink;
            Padding = new Padding(22, 16, 22, 12);
            _groups = new ListBox { Dock = DockStyle.Fill, IntegralHeight = false, BorderStyle = BorderStyle.None,
                BackColor = Ui.Ice, ForeColor = Ui.Ink, AccessibleName = "服务器分组" };
            groupPanel.Padding = new Padding(4, 12, 4, 4);
            groupPanel.Controls.Add(_groups);
            groupPanel.Controls.Add(new Label { Text = "服务器分组", ForeColor = Ui.Muted, Dock = DockStyle.Top, Height = 24 });

            _heading = new Label { Dock = DockStyle.Fill, Text = "我的服务器", Font = Ui.TitleFont, TextAlign = ContentAlignment.MiddleLeft };
            var header = new TableLayoutPanel { Dock = DockStyle.Top, ColumnCount = 4, Height = 46 };
            header.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            header.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            header.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 140));
            header.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            _search.AccessibleName = "搜索服务器";
            _search.Anchor = AnchorStyles.Left | AnchorStyles.Right;
            _search.Dock = DockStyle.None;
            var refresh = Ui.Button("刷新");
            refresh.Anchor = AnchorStyles.Right;
            refresh.Click += (s,e) => { var handler = RefreshRequested; if (handler != null) handler(); };
            header.Controls.Add(_heading, 0, 0);
            header.Controls.Add(new Label { Text = "搜索", AutoSize = true, Anchor = AnchorStyles.Left, ForeColor = Ui.Muted }, 1, 0);
            header.Controls.Add(_search, 2, 0);
            header.Controls.Add(refresh, 3, 0);

            _banner = new SkyPanel { Dock = DockStyle.Top, Height = 136, Padding = new Padding(18, 12, 16, 12) };
            var recentLabel = new Label { Text = "最近连接", AutoSize = true, BackColor = Color.Transparent };
            _recentName = new Label { AutoEllipsis = true, Width = 320, Height = 32, Font = Ui.TitleFont, BackColor = Color.Transparent };
            _recentButton = Ui.Button("连接桌面");
            _recentButton.Click += (s,e) => RequestConnect(_recent);
            var recentContent = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.TopDown,
                WrapContents = false, BackColor = Color.Transparent };
            recentContent.Controls.Add(recentLabel);
            recentContent.Controls.Add(_recentName);
            recentContent.Controls.Add(_recentButton);
            _banner.Controls.Add(recentContent);

            var listArea = new Panel { Dock = DockStyle.Fill, Padding = new Padding(0, 10, 0, 0) };
            _list = new ListView { Dock = DockStyle.Fill, View = View.Details, FullRowSelect = true, HideSelection = false,
                MultiSelect = false, BorderStyle = BorderStyle.None, ShowItemToolTips = true, AccessibleName = "已授权服务器", ForeColor = Ui.Ink };
            _list.Columns.Add("已授权服务器", 220);
            _list.Columns.Add("分组", 115);
            _list.Columns.Add("说明", 140);
            _list.Resize += (s,e) =>
            {
                int width = Math.Max(200, _list.ClientSize.Width - SystemInformation.VerticalScrollBarWidth - 6);
                _list.Columns[0].Width = width * 46 / 100;
                _list.Columns[1].Width = width * 22 / 100;
                _list.Columns[2].Width = width - _list.Columns[0].Width - _list.Columns[1].Width;
            };
            _list.ItemActivate += (s,e) => RequestConnect(Selected);
            _empty = new Label { Dock = DockStyle.Fill, TextAlign = ContentAlignment.MiddleCenter, ForeColor = Ui.Muted };
            listArea.Controls.Add(_empty);
            listArea.Controls.Add(_list);
            Controls.Add(listArea);
            Controls.Add(_banner);
            Controls.Add(header);
            _groups.SelectedIndexChanged += OnGroupChanged;
            _search.TextChanged += (s,e) => Filter();
            _search.KeyDown += (s,e) =>
            {
                if (e.KeyCode == Keys.Enter && _list.Items.Count > 0)
                {
                    RequestConnect(Selected ?? (ServerItem)_list.Items[0].Tag);
                    e.SuppressKeyPress = true;
                }
                if (e.KeyCode == Keys.Down) { _list.Focus(); e.SuppressKeyPress = true; }
            };
            SetRecent(null);
        }

        private ServerItem Selected { get { return _list.SelectedItems.Count == 0 ? null : (ServerItem)_list.SelectedItems[0].Tag; } }
        private static string Group(ServerItem server) { return string.IsNullOrEmpty(server.Group) ? "未分组" : server.Group; }

        private void OnGroupChanged(object sender, EventArgs e) { Filter(); }

        public void SetServers(IList<ServerItem> servers, string recentId)
        {
            _servers = servers;
            var previousGroup = _groups.SelectedIndex > 0 ? (string)_groups.SelectedItem : null;
            _groups.SelectedIndexChanged -= OnGroupChanged;
            _groups.BeginUpdate();
            _groups.Items.Clear();
            _groups.Items.Add("全部服务器");
            foreach (var name in servers.Select(Group).Distinct().OrderBy(name => name))
                _groups.Items.Add(name);
            int index = previousGroup == null ? -1 : _groups.FindStringExact(previousGroup, 0);
            _groups.SelectedIndex = Math.Max(0, index);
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
            string group = _groups.SelectedIndex > 0 ? (string)_groups.SelectedItem : null;
            string query = _search.Text.Trim();
            var selected = Selected;
            _heading.Text = group ?? "我的服务器";
            _banner.Visible = group == null && query.Length == 0;
            _list.BeginUpdate();
            _list.Items.Clear();
            foreach (var server in _servers)
            {
                if (group != null && Group(server) != group) continue;
                if (query.Length > 0 && !new[] { server.Name, Group(server), server.Description }.Any(
                    value => value != null && value.IndexOf(query, StringComparison.OrdinalIgnoreCase) >= 0)) continue;
                var row = new ListViewItem(new[] { server.Name, Group(server), server.HasCredential ? server.Description ?? "" : "未配置 Windows 账号" })
                    { Tag = server, ToolTipText = server.Description ?? "" };
                if (!server.HasCredential) row.ForeColor = Ui.Muted;
                _list.Items.Add(row);
                if (selected != null && server.Id == selected.Id) row.Selected = true;
            }
            _list.EndUpdate();
            _empty.Text = _servers.Count == 0 ? "暂无已授权的服务器" : "没有匹配的服务器";
            _empty.Visible = _list.Items.Count == 0;
            if (_empty.Visible) _empty.BringToFront();
        }

        public void FocusSearch() { _search.Focus(); }
        public void ConnectSelection()
        {
            var server = Selected ?? (_list.Items.Count == 1 ? (ServerItem)_list.Items[0].Tag : null);
            if (server == null) { _list.Focus(); return; }
            RequestConnect(server);
        }
        private void RequestConnect(ServerItem server)
        {
            var handler = Connect;
            if (server != null && handler != null) handler(server);
        }
    }
}
