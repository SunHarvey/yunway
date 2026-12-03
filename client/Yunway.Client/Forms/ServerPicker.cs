using System;
using System.Collections.Generic;
using System.Drawing;
using System.Linq;
using System.Windows.Forms;
using Yunway.Client.Models;

namespace Yunway.Client.Forms
{
    internal enum PickerSessionState { New, Connecting, Connected, Disconnected }

    /// <summary>从当前用户已授权的服务器中选择连接目标，不在此窗口发起连接。</summary>
    internal sealed class ServerPicker : Form
    {
        private readonly IList<ServerItem> _servers;
        private readonly Func<string, PickerSessionState> _sessionState;
        private readonly Timer _stateTimer;
        private readonly TextBox _search;
        private readonly ComboBox _group;
        private readonly ListView _rows;
        private readonly Label _empty;
        private readonly Button _confirm;

        public ServerItem SelectedServer { get; private set; }

        public ServerPicker(IList<ServerItem> servers, Func<string, PickerSessionState> sessionState)
        {
            _servers = servers ?? throw new ArgumentNullException(nameof(servers));
            _sessionState = sessionState ?? throw new ArgumentNullException(nameof(sessionState));
            SuspendLayout();
            AutoScaleDimensions = new SizeF(96F, 96F);
            AutoScaleMode = AutoScaleMode.Dpi;
            Font = Ui.Font;
            ForeColor = Ui.Ink;
            BackColor = Color.White;
            Icon = Ui.WindowIcon;
            Text = "连接服务器";
            StartPosition = FormStartPosition.CenterParent;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            ShowInTaskbar = false;
            MaximizeBox = false;
            MinimizeBox = false;
            ClientSize = new Size(640, 400);
            Padding = new Padding(18, 12, 18, 14);

            _search = Ui.TextBox();
            _search.AccessibleName = "搜索服务器";
            _search.Anchor = AnchorStyles.Left | AnchorStyles.Right;
            _search.TabIndex = 0;
            _group = new ComboBox { AccessibleName = "服务器分组", DropDownStyle = ComboBoxStyle.DropDownList,
                Anchor = AnchorStyles.Left | AnchorStyles.Right, TabIndex = 1, IntegralHeight = true };
            _group.Items.Add("全部服务器");
            foreach (var name in servers.Select(GroupName).Distinct().OrderBy(name => name))
                _group.Items.Add(name);
            _group.SelectedIndex = 0;
            var filters = new TableLayoutPanel { Dock = DockStyle.Top, Height = 44, ColumnCount = 4, RowCount = 1, TabIndex = 0 };
            filters.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            filters.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 64));
            filters.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            filters.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 36));
            filters.Controls.Add(new Label { Text = "搜索", AutoSize = true, Anchor = AnchorStyles.Left, ForeColor = Ui.Muted }, 0, 0);
            filters.Controls.Add(_search, 1, 0);
            filters.Controls.Add(new Label { Text = "分组", AutoSize = true, Anchor = AnchorStyles.Left,
                ForeColor = Ui.Muted, Margin = new Padding(12, 0, 3, 0) }, 2, 0);
            filters.Controls.Add(_group, 3, 0);

            _rows = new ListView { Dock = DockStyle.Fill, View = View.Details, MultiSelect = false, FullRowSelect = true,
                HeaderStyle = ColumnHeaderStyle.Nonclickable, HideSelection = false, AccessibleName = "已授权的服务器" };
            _rows.Columns.Add("服务器");
            _rows.Columns.Add("分组");
            _rows.Columns.Add("会话状态");
            _rows.Columns.Add("说明");
            _rows.SizeChanged += (s, e) => ResizeColumns();

            _rows.MouseDoubleClick += (s, e) =>
            {
                if (e.Button == MouseButtons.Left && _rows.GetItemAt(e.X, e.Y)?.Selected == true)
                    ConfirmSelection();
            };
            _empty = new Label { Dock = DockStyle.Fill, ForeColor = Ui.Muted, TextAlign = ContentAlignment.MiddleCenter };
            var content = new Panel { Dock = DockStyle.Fill, TabIndex = 1 };
            content.Controls.Add(_empty);
            content.Controls.Add(_rows);

            _confirm = Ui.Button("连接", true);
            _confirm.Click += (s, e) => ConfirmSelection();
            var cancel = Ui.Button("取消");
            cancel.DialogResult = DialogResult.Cancel;
            cancel.TabIndex = 1;
            var actions = new FlowLayoutPanel { Dock = DockStyle.Bottom, FlowDirection = FlowDirection.RightToLeft,
                Height = 48, WrapContents = false, Padding = new Padding(0, 8, 0, 0), TabIndex = 2 };
            actions.Controls.Add(cancel);
            actions.Controls.Add(_confirm);
            AcceptButton = _confirm;
            CancelButton = cancel;

            Controls.Add(content);
            Controls.Add(actions);
            Controls.Add(filters);
            _rows.SelectedIndexChanged += (s, e) => UpdateConfirm();
            _search.TextChanged += (s, e) => Filter();
            _group.SelectedIndexChanged += (s, e) => Filter();
            _search.KeyDown += (s, e) =>
            {
                if (e.KeyCode != Keys.Down || _rows.Items.Count == 0) return;
                _rows.Focus();
                var first = _rows.Items[0];
                first.Focused = true;
                first.Selected = true;
                first.EnsureVisible();
                e.SuppressKeyPress = true;
            };
            _stateTimer = new Timer { Interval = 500 };
            _stateTimer.Tick += (s, e) => RefreshStates();
            Filter();
            ResumeLayout(true);
        }

        protected override void OnShown(EventArgs e)
        {
            _search.Focus();
            RefreshStates();
            _stateTimer.Start();
            base.OnShown(e);
        }

        protected override void OnFormClosed(FormClosedEventArgs e)
        {
            _stateTimer.Stop();
            base.OnFormClosed(e);
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing) _stateTimer?.Dispose();
            base.Dispose(disposing);
        }

        private static string GroupName(ServerItem server) => string.IsNullOrEmpty(server.Group) ? "未分组" : server.Group;

        private void Filter()
        {
            string query = _search.Text.Trim();
            string group = _group.SelectedIndex > 0 ? (string)_group.SelectedItem : null;
            _rows.BeginUpdate();
            try
            {
                _rows.Items.Clear();
                foreach (var server in _servers)
                {
                    string name = GroupName(server);
                    if (group != null && name != group) continue;
                    if (query.Length != 0 && !Matches(server.Name, query) && !Matches(name, query) && !Matches(server.Description, query)) continue;
                    var row = new ListViewItem(server.Name ?? "") { Tag = server };
                    row.SubItems.Add(name);
                    row.SubItems.Add(StateText(_sessionState(server.Id)));
                    row.SubItems.Add(server.HasCredential ? server.Description ?? "" : "未配置 Windows 账号");
                    _rows.Items.Add(row);
                }
            }
            finally { _rows.EndUpdate(); }
            _rows.Visible = _rows.Items.Count != 0;
            _empty.Visible = _rows.Items.Count == 0;
            _empty.Text = _servers.Count == 0 ? "暂无已授权的服务器" : "没有匹配的服务器";
            UpdateConfirm();
        }

        private static bool Matches(string value, string query) => value != null && value.IndexOf(query, StringComparison.OrdinalIgnoreCase) >= 0;

        private void ResizeColumns()
        {
            // Leave enough room for the vertical scrollbar without a horizontal scrollbar.
            int width = Math.Max(0, _rows.ClientSize.Width - SystemInformation.VerticalScrollBarWidth);
            _rows.Columns[0].Width = width * 30 / 100;
            _rows.Columns[1].Width = width * 18 / 100;
            _rows.Columns[2].Width = width * 19 / 100;
            _rows.Columns[3].Width = width - _rows.Columns[0].Width - _rows.Columns[1].Width - _rows.Columns[2].Width;
        }

        private static string StateText(PickerSessionState state)
        {
            switch (state)
            {
                case PickerSessionState.Connecting: return "正在连接";
                case PickerSessionState.Connected: return "已连接";
                case PickerSessionState.Disconnected: return "已断开";
                default: return "尚未连接";
            }
        }

        private void RefreshStates()
        {
            foreach (ListViewItem row in _rows.Items)
            {
                string state = StateText(_sessionState(((ServerItem)row.Tag).Id));
                if (row.SubItems[2].Text != state) row.SubItems[2].Text = state;
            }
            UpdateConfirm();
        }

        private ServerItem Selection => _rows.SelectedItems.Count == 1 ? (ServerItem)_rows.SelectedItems[0].Tag : null;

        private void UpdateConfirm()
        {
            var selected = Selection;
            _confirm.Enabled = selected != null;
            switch (selected == null ? PickerSessionState.New : _sessionState(selected.Id))
            {
                case PickerSessionState.Connecting:
                case PickerSessionState.Connected: _confirm.Text = "切换到会话"; break;
                case PickerSessionState.Disconnected: _confirm.Text = "重新连接"; break;
                default: _confirm.Text = "连接"; break;
            }
        }

        private void ConfirmSelection()
        {
            var selected = Selection;
            if (selected == null) return;
            SelectedServer = selected;
            DialogResult = DialogResult.OK;
        }
    }
}
