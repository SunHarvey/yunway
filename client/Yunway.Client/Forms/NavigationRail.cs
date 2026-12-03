using System;
using System.Collections.Generic;
using System.Drawing;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    internal enum Destination { Home, Login, Settings, Lock, Relogin, About }

    /// <summary>所有窗口共用的侧栏。身份验证期间仅标示当前步骤，切换页面不能跳过验证。</summary>
    internal sealed class NavigationRail : Panel
    {
        private readonly Dictionary<Destination, RailButton> _buttons = new Dictionary<Destination, RailButton>();
        private readonly ToolTip _tips = new ToolTip();
        private readonly Panel _groupHost = new Panel { Dock = DockStyle.Fill };
        private readonly Panel _groupDivider;
        private readonly RailToggleButton _logo;
        private readonly RailToggleButton _toggle;
        private readonly Label _brandName;
        private readonly Label _profileName;
        private bool _isCollapsed;
        private int _expandedWidth;
        public readonly Panel Groups = new Panel { Dock = DockStyle.Fill };
        public event Action<Destination> Navigate;
        public event Action<bool> CollapseChanged;

        public bool IsCollapsed
        {
            get => _isCollapsed;
            set
            {
                if (value == _isCollapsed) return;
                if (value) _expandedWidth = Width;
                _isCollapsed = value;
                SuspendLayout();
                try
                {
                    // Keep the same controls and their state. The parent still owns Groups.Visible.
                    if (value && _groupHost.ContainsFocus) _toggle.Focus();
                    _groupHost.Visible = !value;
                    if (_groupDivider != null) _groupDivider.Visible = !value;
                    _brandName.Visible = !value;
                    if (_profileName != null) _profileName.Visible = !value;
                    foreach (var button in _buttons.Values)
                    {
                        button.IconOnly = value;
                        _tips.SetToolTip(button, value ? button.Text : null);
                        button.Invalidate();
                    }
                    UpdateToggleAction();
                    Width = value ? _logo.Width + _logo.Left * 2 + Padding.Horizontal : _expandedWidth;
                }
                finally { ResumeLayout(true); }
                CollapseChanged?.Invoke(value);
            }
        }

        public NavigationRail(Destination current, string username, bool signedIn)
        {
            Dock = DockStyle.Left;
            Width = 168;
            Padding = new Padding(10, 14, 10, 12);
            BackColor = Ui.Ice;
            var brand = new Panel { Dock = DockStyle.Top, Height = signedIn ? 78 : 51, TabIndex = 0 };
            using (var image = Ui.BrandLogo(34))
                _logo = new RailToggleButton { Location = new Point(5, 4), Size = image.Size, BackgroundImage = image.Image };
            _toggle = _logo;
            if (signedIn)
            {
                brand.Padding = new Padding(0, 0, 0, 6);
                _toggle = new RailToggleButton { Dock = DockStyle.Bottom, Height = 28,
                    BackColor = Color.FromArgb(246, 251, 255), ForeColor = Ui.Accent };
                _toggle.FlatAppearance.BorderSize = 1;
                _toggle.FlatAppearance.BorderColor = Ui.Hover;
                brand.Controls.Add(_toggle);
                _logo.TabStop = false;
                _logo.AccessibleName = "云栈";
                _logo.Click += (s, e) => _toggle.PerformClick();
            }
            _toggle.Click += (s, e) => IsCollapsed = !IsCollapsed;
            UpdateToggleAction();
            _brandName = new Label { Location = new Point(46, 4), Size = new Size(70, 34), Text = "云栈",
                Font = Ui.TitleFont, ForeColor = Ui.Accent, TextAlign = ContentAlignment.MiddleLeft };
            brand.Controls.Add(_logo);
            brand.Controls.Add(_brandName);
            var menu = new TableLayoutPanel { Dock = DockStyle.Top, AutoSize = true, ColumnCount = 1, TabIndex = 1 };
            menu.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            var utilities = new TableLayoutPanel { Dock = DockStyle.Bottom, AutoSize = true, ColumnCount = 1, TabIndex = 3 };
            utilities.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            AddButton(menu, Destination.Home, "我的服务器", "\uE80F", signedIn || current == Destination.Home);
            if (current == Destination.Login) AddButton(menu, Destination.Login, "登录", "\uE77B", true);
            AddButton(utilities, Destination.Settings, "设置", "\uE713", signedIn || current == Destination.Settings);
            if (current == Destination.Relogin) AddButton(utilities, Destination.Relogin, "登录过期", "\uE72C", true);
            else AddButton(utilities, Destination.Lock, "锁定", "\uE72E", signedIn || current == Destination.Lock);
            AddButton(utilities, Destination.About, "关于", "\uE946", signedIn || current == Destination.About);
            _groupHost.TabIndex = 2;
            _groupHost.Controls.Add(Groups);
            Controls.Add(_groupHost);
            if (signedIn)
            {
                _groupDivider = new Panel { Dock = DockStyle.Top, Height = 15 };
                _groupDivider.Paint += (sender, e) =>
                {
                    using (var pen = new Pen(Color.FromArgb(210, 225, 237)))
                        e.Graphics.DrawLine(pen, 0, _groupDivider.Height - 1, _groupDivider.Width - 1, _groupDivider.Height - 1);
                };
                Controls.Add(_groupDivider);
            }
            Controls.Add(utilities);
            if (signedIn && !string.IsNullOrWhiteSpace(username))
            {
                var profile = new Panel { Height = 36, Dock = DockStyle.Bottom, TabStop = false, Padding = new Padding(7, 0, 0, 0) };
                _profileName = new Label { Text = username, AutoEllipsis = true, Dock = DockStyle.Fill,
                    TextAlign = ContentAlignment.MiddleLeft, ForeColor = Ui.Ink, Padding = new Padding(4, 0, 0, 0), UseMnemonic = false };
                var avatar = new Label { Text = "\uE77B", Font = AvatarFont, Dock = DockStyle.Left, Width = 29,
                    BackColor = Ui.Hover, ForeColor = Ui.Accent, TextAlign = ContentAlignment.MiddleCenter, AccessibleName = username };
                _tips.SetToolTip(avatar, username);
                profile.Controls.Add(_profileName);
                profile.Controls.Add(avatar);
                Controls.Add(profile);
            }
            Controls.Add(menu);
            Controls.Add(brand);
            SelectPage(current);
        }

        private static readonly Font AvatarFont = new Font("Segoe MDL2 Assets", 11);

        private void UpdateToggleAction()
        {
            string action = IsCollapsed ? "展开侧栏" : "收起侧栏";
            _toggle.AccessibleName = action;
            _tips.SetToolTip(_toggle, action);
            if (_toggle != _logo)
            {
                _toggle.Text = IsCollapsed ? "展开" : "收起侧栏";
                _tips.SetToolTip(_logo, action);
            }
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing) _tips.Dispose();
            base.Dispose(disposing);
        }

        protected override void ScaleControl(SizeF factor, BoundsSpecified specified)
        {
            if (IsCollapsed && (specified & BoundsSpecified.Width) != 0)
                _expandedWidth = (int)Math.Round(_expandedWidth * factor.Width);
            base.ScaleControl(factor, specified);
        }

        private void AddButton(TableLayoutPanel host, Destination destination, string text, string glyph, bool enabled)
        {
            var button = new RailButton(glyph) { Text = text, AccessibleName = text, Enabled = enabled, Height = 32,
                Dock = DockStyle.Fill, Margin = new Padding(0, 1, 0, 1) };
            button.Click += (s, e) => Navigate?.Invoke(destination);
            _buttons.Add(destination, button);
            host.Controls.Add(button, 0, host.RowCount++);
        }

        public void SelectPage(Destination? current)
        {
            foreach (var item in _buttons)
            {
                item.Value.Active = item.Key == current;
                item.Value.ForeColor = item.Value.Active ? Color.FromArgb(25, 81, 145) : Ui.Ink;
                item.Value.Invalidate();
            }
        }

        private sealed class RailToggleButton : Button
        {
            public RailToggleButton()
            {
                FlatStyle = FlatStyle.Flat;
                FlatAppearance.BorderSize = 0;
                FlatAppearance.MouseOverBackColor = Ui.Hover;
                BackgroundImageLayout = ImageLayout.Zoom;
                UseVisualStyleBackColor = false;
                Cursor = Cursors.Hand;
            }

            protected override void WndProc(ref Message m)
            {
                const int LeftButtonDown = 0x0201, LeftButtonUp = 0x0202, LeftButtonDoubleClick = 0x0203;
                // Keyboard activation uses normal Button behavior. Mouse activation must
                // not move focus out of the workspace (which can contain a native RDP control).
                if (m.Msg == LeftButtonDown || m.Msg == LeftButtonDoubleClick)
                {
                    Capture = true;
                    return;
                }
                if (m.Msg == LeftButtonUp && Capture)
                {
                    Capture = false;
                    var position = unchecked((int)m.LParam.ToInt64());
                    if (ClientRectangle.Contains(new Point((short)position, (short)(position >> 16)))) OnClick(EventArgs.Empty);
                    return;
                }
                base.WndProc(ref m);
            }
        }

        private sealed class RailButton : Button
        {
            private readonly string _glyph;
            public bool Active { get; set; }
            public bool IconOnly { get; set; }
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
                int dpi = DeviceDpi;
                e.Graphics.Clear(Parent?.BackColor ?? Ui.Ice);
                if (Active || (Enabled && ClientRectangle.Contains(PointToClient(Cursor.Position))))
                {
                    int radius = (6 * dpi + 48) / 96, diameter = radius * 2;
                    var bounds = ClientRectangle;
                    bounds.Width--; bounds.Height--;
                    if (bounds.Width >= diameter && bounds.Height >= diameter)
                    {
                        e.Graphics.SmoothingMode = System.Drawing.Drawing2D.SmoothingMode.AntiAlias;
                        using (var path = new System.Drawing.Drawing2D.GraphicsPath())
                        using (var brush = new SolidBrush(Active ? Color.FromArgb(220, 235, 252) : Ui.Hover))
                        {
                            path.AddArc(0, 0, diameter, diameter, 180, 90);
                            path.AddArc(bounds.Right - diameter, 0, diameter, diameter, 270, 90);
                            path.AddArc(bounds.Right - diameter, bounds.Bottom - diameter, diameter, diameter, 0, 90);
                            path.AddArc(0, bounds.Bottom - diameter, diameter, diameter, 90, 90);
                            path.CloseFigure(); e.Graphics.FillPath(brush, path);
                        }
                    }
                    if (Active)
                    {
                        int width = (3 * dpi + 48) / 96, h = (18 * dpi + 48) / 96;
                        using (var brush = new SolidBrush(Ui.Accent))
                            e.Graphics.FillRectangle(brush, 0, (Height - h) / 2, width, h);
                    }
                }
                int size = IconOnly ? Width : Padding.Left;
                var color = Enabled ? ForeColor : SystemColors.GrayText;
                TextRenderer.DrawText(e.Graphics, _glyph, Icons, new Rectangle(0, 0, size, Height), color,
                    TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter);
                if (!IconOnly)
                    TextRenderer.DrawText(e.Graphics, Text, Font, new Rectangle(size, 0, Math.Max(0, Width - size), Height), color,
                        TextFormatFlags.SingleLine | TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis);
                if (Focused && ShowFocusCues) ControlPaint.DrawFocusRectangle(e.Graphics, Rectangle.Inflate(ClientRectangle, -3, -3));
            }
        }
    }
}
