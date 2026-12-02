using System;
using System.Drawing;
using System.Windows.Forms;
using Yunway.Client.Services;

namespace Yunway.Client.Forms
{
    internal sealed class SettingsView : UserControl
    {
        public SettingsView(AppSettings settings, Action close)
        {
            Dock = DockStyle.Fill;
            BackColor = Color.White;
            ForeColor = Ui.Ink;
            Padding = new Padding(28);
            var grid = new TableLayoutPanel { Dock = DockStyle.Top, ColumnCount = 2, AutoSize = true };
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 70));
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 30));
            var idle = Minutes(settings.IdleLockMinutes);
            var background = Minutes(settings.BackgroundDisconnectMinutes);
            var reconnect = new CheckBox { AutoSize = true, Checked = settings.AutoReconnect, Text = "网络中断后自动重连" };
            var effects = new CheckBox { AutoSize = true, Checked = settings.ReduceVisualEffects, Text = "减少桌面视觉效果（下次连接生效）" };
            Wide(grid, new Label { Text = "客户端设置", Font = Ui.TitleFont, AutoSize = true }, 0);
            Wide(grid, Section("闲置管理"), 1);
            grid.Controls.Add(Ui.Label("闲置后锁定云栈（分钟）"), 0, 2);
            grid.Controls.Add(idle, 1, 2);
            grid.Controls.Add(Ui.Label("断开闲置的后台标签（分钟）"), 0, 3);
            grid.Controls.Add(background, 1, 3);
            Wide(grid, new Label { Text = "设为 0 可关闭对应的闲置操作。", AutoSize = true, ForeColor = Ui.Muted }, 4);
            Wide(grid, Section("远程桌面"), 5);
            Wide(grid, reconnect, 6);
            Wide(grid, effects, 7);
            var actions = new FlowLayoutPanel { AutoSize = true, Dock = DockStyle.Fill, FlowDirection = FlowDirection.RightToLeft, Padding = new Padding(0,16,0,0) };
            var save = Ui.Button("保存", true);
            save.Click += (s,e) =>
            {
                settings.IdleLockMinutes = (int)idle.Value;
                settings.BackgroundDisconnectMinutes = (int)background.Value;
                settings.AutoReconnect = reconnect.Checked;
                settings.ReduceVisualEffects = effects.Checked;
                settings.Save();
                close();
            };
            var cancel = Ui.Button("取消");
            cancel.Click += (s,e) => close();
            actions.Controls.Add(save);
            actions.Controls.Add(cancel);
            Wide(grid, actions, 8);
            Controls.Add(grid);
        }

        private static NumericUpDown Minutes(int value)
        {
            return new NumericUpDown { Maximum = 480, Minimum = 0, Width = 80, Value = Math.Max(0, Math.Min(480,value)) };
        }
        private static Label Section(string text)
        {
            return new Label { Text = text, ForeColor = Ui.Accent, AutoSize = true, Margin = new Padding(0,20,0,6) };
        }
        private static void Wide(TableLayoutPanel grid, Control control, int row)
        {
            grid.Controls.Add(control, 0, row);
            grid.SetColumnSpan(control, 2);
        }
    }
}
