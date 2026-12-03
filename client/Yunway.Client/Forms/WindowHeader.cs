using System;
using System.Drawing;
using System.Runtime.InteropServices;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    /// <summary>把会话标签、系统拖动区和窗口按钮放在同一行。</summary>
    internal sealed class WindowHeader : Panel
    {
        private const int HitCaption = 2;
        private readonly Form _window;
        private readonly SessionTabs _tabs;
        private readonly Button _minimize;
        private readonly Button _maximize;
        private readonly ToolTip _tips = new ToolTip();
        private static readonly Font CaptionIcons = new Font("Segoe MDL2 Assets", 10);

        [DllImport("user32.dll")]
        private static extern IntPtr SendMessage(IntPtr hwnd, int message, IntPtr wParam, IntPtr lParam);

        public WindowHeader(Form window, SessionTabs tabs)
        {
            _window = window;
            _tabs = tabs;
            Dock = DockStyle.Top;
            Height = 42;
            BackColor = Ui.Ice;
            AccessibleName = "窗口标题栏";
            SetStyle(ControlStyles.StandardDoubleClick, true);

            _minimize = CaptionButton("最小化", "\uE921");
            _minimize.Click += (s, e) => _window.WindowState = FormWindowState.Minimized;
            _maximize = CaptionButton("最大化", "\uE922");
            _maximize.Click += (s, e) => ToggleMaximize();
            var close = CaptionButton("关闭云栈", "\uE8BB");
            close.FlatAppearance.MouseOverBackColor = Color.MistyRose;
            close.Click += (s, e) => _window.Close();

            Controls.Add(_tabs);
            Controls.Add(_minimize);
            Controls.Add(_maximize);
            Controls.Add(close);
            _tabs.ControlAdded += TabCountChanged;
            _tabs.ControlRemoved += TabCountChanged;
            _window.Resize += WindowResized;
        }

        private Button CaptionButton(string label, string glyph)
        {
            var button = new Button { Text = glyph, Font = CaptionIcons, AccessibleName = label,
                Dock = DockStyle.Right, Width = 46, FlatStyle = FlatStyle.Flat, ForeColor = Ui.Ink,
                BackColor = Ui.Ice, UseVisualStyleBackColor = false };
            button.FlatAppearance.BorderSize = 0;
            button.FlatAppearance.MouseOverBackColor = Ui.Hover;
            _tips.SetToolTip(button, label);
            return button;
        }

        private void ToggleMaximize()
        {
            _window.WindowState = _window.WindowState == FormWindowState.Maximized
                ? FormWindowState.Normal : FormWindowState.Maximized;
        }

        private void WindowResized(object sender, EventArgs e)
        {
            bool maximized = _window.WindowState == FormWindowState.Maximized;
            _maximize.Text = maximized ? "\uE923" : "\uE922";
            _maximize.AccessibleName = maximized ? "还原窗口" : "最大化";
            _tips.SetToolTip(_maximize, _maximize.AccessibleName);
        }

        private void TabCountChanged(object sender, ControlEventArgs e) => PerformLayout();

        protected override void OnLayout(LayoutEventArgs e)
        {
            base.OnLayout(e);
            if (_minimize == null || _tabs == null) return;
            int dragWidth = LogicalToDeviceUnits(72);
            int headerWidth = _tabs.ItemSize.Width * _tabs.Controls.Count + LogicalToDeviceUnits(8);
            _tabs.SetBounds(0, 0, Math.Min(headerWidth, Math.Max(0, _minimize.Left - dragWidth)), ClientSize.Height);
        }

        protected override void WndProc(ref Message m)
        {
            // 只有空白处命中这个 Panel。标签、滚动箭头和窗口按钮有各自的子窗口。
            const int hitTest = 0x0084, captionDown = 0x00A1, captionDoubleClick = 0x00A3,
                captionRightDown = 0x00A4, captionRightUp = 0x00A5;
            if (m.Msg == hitTest)
            {
                m.Result = (IntPtr)HitCaption;
                return;
            }
            if (m.WParam == (IntPtr)HitCaption)
            {
                if (m.Msg == captionDoubleClick) { ToggleMaximize(); return; }
                if (m.Msg == captionDown || m.Msg == captionRightDown || m.Msg == captionRightUp)
                {
                    m.Result = SendMessage(_window.Handle, m.Msg, m.WParam, m.LParam);
                    return;
                }
            }
            base.WndProc(ref m);
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing)
            {
                _tabs.ControlAdded -= TabCountChanged;
                _tabs.ControlRemoved -= TabCountChanged;
                _window.Resize -= WindowResized;
                _tips.Dispose();
            }
            base.Dispose(disposing);
        }
    }
}
