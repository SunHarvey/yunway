using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Windows.Forms;
using Yunway.Client.Services;

namespace Yunway.Client.Forms
{
    internal sealed class SettingsView : UserControl
    {
        private const int MaxContentWidth = 590;
        private static readonly Color Divider = Color.FromArgb(219, 230, 241);
        private static readonly Font SectionFont = new Font(Ui.Font, FontStyle.Bold);
        private bool _centering;

        public SettingsView(AppSettings settings, Action close)
        {
            SuspendLayout();
            AutoScaleDimensions = new SizeF(96F, 96F);
            AutoScaleMode = AutoScaleMode.Dpi;
            Dock = DockStyle.Fill;
            AutoScroll = true;
            BackColor = Color.White;
            ForeColor = Ui.Ink;
            var grid = new TableLayoutPanel { Dock = DockStyle.Top, ColumnCount = 2, AutoSize = true,
                AutoSizeMode = AutoSizeMode.GrowAndShrink, Margin = Padding.Empty };
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));

            const string idleTitle = "闲置后锁定云栈";
            const string backgroundTitle = "断开闲置的后台标签";
            const string reconnectTitle = "网络中断后自动重连";
            const string effectsTitle = "减少桌面视觉效果";
            const string idleDescription = "锁定时保留已打开的远程会话；0 表示关闭";
            const string backgroundDescription = "切回时自动重新连接；0 表示关闭";
            const string effectsDescription = "关闭远端壁纸和动画，下次连接生效";
            var idle = Minutes(settings.IdleLockMinutes, idleTitle, idleDescription);
            var background = Minutes(settings.BackgroundDisconnectMinutes, backgroundTitle, backgroundDescription);
            var reconnect = new ToggleSwitch { Checked = settings.AutoReconnect, AccessibleName = reconnectTitle };
            var effects = new ToggleSwitch { Checked = settings.ReduceVisualEffects, AccessibleName = effectsTitle,
                AccessibleDescription = effectsDescription };

            Wide(grid, new Label { Text = "客户端设置", Font = Ui.TitleFont, AutoSize = true, Margin = new Padding(0, 0, 0, 8) });
            Wide(grid, Section("闲置管理"));
            Setting(grid, idleTitle, idleDescription, WithMinutes(idle));
            Setting(grid, backgroundTitle, backgroundDescription, WithMinutes(background));
            Wide(grid, Section("远程桌面"));
            Setting(grid, reconnectTitle, null, reconnect);
            Setting(grid, effectsTitle, effectsDescription, effects);

            var actions = new FlowLayoutPanel { AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink,
                Dock = DockStyle.Fill, FlowDirection = FlowDirection.RightToLeft, WrapContents = false,
                Padding = new Padding(0, 16, 0, 0), Margin = Padding.Empty };
            var save = Ui.Button("保存", true);
            save.Margin = new Padding(8, 0, 0, 0);
            save.TabIndex = 1;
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
            cancel.Margin = Padding.Empty;
            cancel.TabIndex = 0;
            cancel.Click += (s,e) => close();
            actions.Controls.Add(save);
            actions.Controls.Add(cancel);
            Wide(grid, actions);
            Controls.Add(grid);
            ResumeLayout(true);
        }

        protected override void OnLayout(LayoutEventArgs e)
        {
            // The 590 logical-pixel column includes its side gutters, as in the design.
            if (_centering) return;
            _centering = true;
            try
            {
                int maxWidth = Logical(MaxContentWidth);
                int gutter = Math.Max(Logical(16), Math.Min(Logical(34), Math.Min(ClientSize.Width, maxWidth) * 6 / 100));
                int side = Math.Max(0, (ClientSize.Width - maxWidth) / 2) + gutter;
                var padding = new Padding(side, Logical(22), side, Logical(22));
                if (Padding != padding) Padding = padding;
                base.OnLayout(e);
            }
            finally { _centering = false; }
        }

        private int Logical(int value) { return (value * DeviceDpi + 48) / 96; }

        private static NumericUpDown Minutes(int value, string title, string description)
        {
            return new NumericUpDown { Maximum = 480, Minimum = 0, Width = 62, Value = Math.Max(0, Math.Min(480, value)),
                TextAlign = HorizontalAlignment.Right, AccessibleName = title + "（分钟）", AccessibleDescription = description,
                Margin = Padding.Empty };
        }

        private static Control WithMinutes(NumericUpDown input)
        {
            var value = new FlowLayoutPanel { AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, WrapContents = false,
                Anchor = AnchorStyles.Right };
            value.Controls.Add(input);
            value.Controls.Add(new Label { Text = "分钟", AutoSize = true, ForeColor = Ui.Muted, Anchor = AnchorStyles.Left,
                Margin = new Padding(5, 0, 0, 0) });
            return value;
        }

        private static void Setting(TableLayoutPanel grid, string title, string description, Control value)
        {
            int row = AddRow(grid);
            var copy = new TableLayoutPanel { ColumnCount = 1, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink,
                Anchor = AnchorStyles.Left | AnchorStyles.Right, Margin = new Padding(0, 9, 12, 9) };
            copy.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            var name = new Label { Text = title, AutoSize = true, Margin = Padding.Empty };
            copy.Controls.Add(name);
            var toggle = value as ToggleSwitch;
            EventHandler toggleFromLabel = (s,e) => { toggle.Focus(); toggle.Checked = !toggle.Checked; };
            if (toggle != null) name.Click += toggleFromLabel;
            if (description != null)
            {
                var note = new Label { Text = description, AutoSize = true, ForeColor = Ui.Muted, Margin = new Padding(0, 2, 0, 0) };
                if (toggle != null) note.Click += toggleFromLabel;
                copy.Controls.Add(note);
            }
            value.Anchor = AnchorStyles.Right;
            value.Margin = Padding.Empty;
            grid.Controls.Add(copy, 0, row);
            grid.Controls.Add(value, 1, row);
            Wide(grid, new Panel { Dock = DockStyle.Top, Height = 1, BackColor = Divider, Margin = Padding.Empty });
        }

        private static Label Section(string text)
        {
            return new Label { Text = text, Font = SectionFont, ForeColor = Ui.Muted, AutoSize = true, Margin = new Padding(0, 12, 0, 0) };
        }

        private static int AddRow(TableLayoutPanel grid)
        {
            int row = grid.RowCount++;
            grid.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            return row;
        }

        private static void Wide(TableLayoutPanel grid, Control control)
        {
            grid.Controls.Add(control, 0, AddRow(grid));
            grid.SetColumnSpan(control, 2);
        }

        private sealed class ToggleSwitch : CheckBox
        {
            public ToggleSwitch()
            {
                AutoSize = false;
                Size = new Size(34, 20);
                Cursor = Cursors.Hand;
                FlatStyle = FlatStyle.Flat;
                DoubleBuffered = true;
            }

            protected override void OnPaint(PaintEventArgs e)
            {
                float height = ClientSize.Height - 2;
                float width = ClientSize.Width - 2;
                if (height < 2 || width < height) return;
                Color outline = Checked ? Ui.Accent : Ui.Muted;
                e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
                using (var track = new GraphicsPath())
                using (var fill = new SolidBrush(Checked ? Ui.Accent : Ui.Ice))
                using (var border = new Pen(outline))
                using (var knob = new SolidBrush(Checked ? Color.White : Ui.Muted))
                {
                    track.AddArc(1, 1, height, height, 90, 180);
                    track.AddArc(1 + width - height, 1, height, height, 270, 180);
                    track.CloseFigure();
                    e.Graphics.FillPath(fill, track);
                    e.Graphics.DrawPath(border, track);
                    float inset = height / 6;
                    float diameter = height - 2 * inset;
                    e.Graphics.FillEllipse(knob, Checked ? 1 + width - inset - diameter : 1 + inset, 1 + inset, diameter, diameter);
                }
                if (Focused && ShowFocusCues)
                    ControlPaint.DrawFocusRectangle(e.Graphics, ClientRectangle);
            }
        }
    }
}
