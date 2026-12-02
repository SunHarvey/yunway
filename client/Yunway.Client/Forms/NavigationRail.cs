using System;
using System.Collections.Generic;
using System.Drawing;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    internal enum Destination { Home, Login, Connect, Settings, Lock, Relogin, About }

    /// <summary>所有窗口共用的侧栏。身份验证期间仅标示当前步骤，切换页面不能跳过验证。</summary>
    internal sealed class NavigationRail : Panel
    {
        private readonly Dictionary<Destination, Button> _buttons = new Dictionary<Destination, Button>();
        public readonly Panel Groups = new Panel { Dock = DockStyle.Fill };
        public event Action<Destination> Navigate;

        public NavigationRail(Destination current, string username, bool signedIn)
        {
            Dock = DockStyle.Left;
            Width = 168;
            Padding = new Padding(10, 14, 10, 12);
            BackColor = Ui.Ice;
            var brand = new Label { Dock = DockStyle.Top, Height = 51, Font = Ui.TitleFont, ForeColor = Ui.Accent,
                Text = "☁  云栈", TextAlign = ContentAlignment.MiddleLeft, Padding = new Padding(5,0,0,0) };
            var menu = new TableLayoutPanel { Dock = DockStyle.Top, AutoSize = true, ColumnCount = 1 };
            menu.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            string[] names = { "主窗口", signedIn ? "切换账号" : "登录", "连接服务器", "设置", "锁定", signedIn ? "重新登录" : "登录过期", "关于" };
            string[] glyphs = { "\uE80F", "\uE77B", "\uE7F4", "\uE713", "\uE72E", "\uE72C", "\uE946" };
            foreach (Destination dest in Enum.GetValues(typeof(Destination)))
            {
                var button = new RailButton(glyphs[(int)dest]) { Text = names[(int)dest], Enabled = signedIn || dest == current,
                    Height = 32, Dock = DockStyle.Fill, Margin = new Padding(0, 1, 0, 1) };
                button.Click += (s, e) => { var handler = Navigate; if (handler != null) handler(dest); };
                _buttons.Add(dest, button);
                menu.Controls.Add(button, 0, (int)dest);
            }
            Controls.Add(Groups);
            if (!string.IsNullOrWhiteSpace(username))
                Controls.Add(new Label { Text = username, AutoEllipsis = true, Height = 32, Dock = DockStyle.Bottom,
                    TextAlign = ContentAlignment.MiddleLeft, ForeColor = Ui.Muted, Padding = new Padding(7, 0, 0, 0) });
            Controls.Add(menu);
            Controls.Add(brand);
            SelectPage(current);
        }

        public void SelectPage(Destination current)
        {
            foreach (var item in _buttons)
            {
                item.Value.BackColor = item.Key == current ? Ui.Accent : Ui.Ice;
                item.Value.ForeColor = item.Key == current ? Color.White : Ui.Ink;
                item.Value.FlatAppearance.MouseOverBackColor = item.Key == current ? Ui.Accent : Ui.Hover;
            }
        }

        private sealed class RailButton : Button
        {
            private readonly string _glyph;
            private static readonly Font Icons = new Font("Segoe MDL2 Assets", 11);
            public RailButton(string glyph)
            {
                _glyph = glyph;
                FlatStyle = FlatStyle.Flat;
                FlatAppearance.BorderSize = 0;
                TextAlign = ContentAlignment.MiddleLeft;
                Padding = new Padding(32, 0, 0, 0);
                UseVisualStyleBackColor = false;
            }
            protected override void OnPaint(PaintEventArgs e)
            {
                base.OnPaint(e);
                var size = Padding.Left;
                TextRenderer.DrawText(e.Graphics, _glyph, Icons, new Rectangle(0, 0, size, Height),
                    Enabled ? ForeColor : SystemColors.GrayText, TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter);
            }
        }
    }
}
