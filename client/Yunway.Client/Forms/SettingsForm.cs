using System;
using System.Drawing;
using System.Windows.Forms;
using Yunway.Client.Services;

namespace Yunway.Client.Forms
{
    /// <summary>客户端设置。</summary>
    public sealed class SettingsForm : Form
    {
        private readonly AppSettings _settings;
        private readonly NumericUpDown _idleLock;
        private readonly NumericUpDown _bgDisconnect;
        private readonly CheckBox _autoReconnect;
        private readonly CheckBox _reduceEffects;

        public SettingsForm(AppSettings settings)
        {
            _settings = settings;
            Text = "云栈 - 设置";
            Font = Ui.Font;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = MinimizeBox = false;
            ShowInTaskbar = false;
            StartPosition = FormStartPosition.CenterParent;
            ClientSize = new Size(460, 260);

            var grid = new TableLayoutPanel { Location = new Point(20, 20), Size = new Size(420, 170), ColumnCount = 2, RowCount = 4 };
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 260));
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));

            _idleLock = new NumericUpDown { Minimum = 0, Maximum = 480, Width = 80, Value = Clamp(settings.IdleLockMinutes) };
            _bgDisconnect = new NumericUpDown { Minimum = 0, Maximum = 480, Width = 80, Value = Clamp(settings.BackgroundDisconnectMinutes) };
            _autoReconnect = new CheckBox { Text = "网络中断后自动重连", AutoSize = true, Checked = settings.AutoReconnect };
            _reduceEffects = new CheckBox { Text = "关闭壁纸和动画效果（节省带宽，下次连接生效）", AutoSize = true, Checked = settings.ReduceVisualEffects };

            grid.Controls.Add(Ui.Label("电脑无操作多少分钟后锁定（0 不锁定）"), 0, 0);
            grid.Controls.Add(_idleLock, 1, 0);
            grid.Controls.Add(Ui.Label("后台标签闲置多少分钟后断开（0 不断开）"), 0, 1);
            grid.Controls.Add(_bgDisconnect, 1, 1);
            grid.Controls.Add(_autoReconnect, 0, 2);
            grid.SetColumnSpan(_autoReconnect, 2);
            grid.Controls.Add(_reduceEffects, 0, 3);
            grid.SetColumnSpan(_reduceEffects, 2);
            Controls.Add(grid);

            var tip = new Label
            {
                Text = "后台断开后，Windows 上的桌面和程序会保留，切回标签时自动重连回原来的桌面。",
                ForeColor = Color.DimGray,
                Location = new Point(22, 190),
                Size = new Size(420, 20),
            };
            Controls.Add(tip);

            var ok = new Button { Text = "保存", Size = new Size(90, 30), Location = new Point(250, 218), DialogResult = DialogResult.OK };
            var cancel = new Button { Text = "取消", Size = new Size(90, 30), Location = new Point(350, 218), DialogResult = DialogResult.Cancel };
            ok.Click += OnSave;
            Controls.Add(ok);
            Controls.Add(cancel);
            AcceptButton = ok;
            CancelButton = cancel;
        }

        private static decimal Clamp(int v)
        {
            return Math.Max(0, Math.Min(480, v));
        }

        private void OnSave(object sender, EventArgs e)
        {
            _settings.IdleLockMinutes = (int)_idleLock.Value;
            _settings.BackgroundDisconnectMinutes = (int)_bgDisconnect.Value;
            _settings.AutoReconnect = _autoReconnect.Checked;
            _settings.ReduceVisualEffects = _reduceEffects.Checked;
            _settings.Save();
        }
    }
}
