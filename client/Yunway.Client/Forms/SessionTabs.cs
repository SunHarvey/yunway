using System;
using System.Drawing;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    /// <summary>保留原生标签页和焦点切换，只接管标签标题及关闭区。</summary>
    internal sealed class SessionTabs : TabControl
    {
        private const string CloseHint = "断开并关闭此标签";
        private readonly ToolTip _hint = new ToolTip();
        private TabPage _pressedClose;
        private int _hoverIndex = -1;

        public event Action<TabPage> CloseRequested;

        public SessionTabs()
        {
            DrawMode = TabDrawMode.OwnerDrawFixed;
            SizeMode = TabSizeMode.Fixed;
            SetHeaderSize();
        }

        protected override void OnHandleCreated(EventArgs e)
        {
            base.OnHandleCreated(e);
            SetHeaderSize();
        }

        private void SetHeaderSize()
        {
            ItemSize = new Size(Pixels(176, DeviceDpi), Pixels(38, DeviceDpi));
        }

        protected override void OnDpiChangedAfterParent(EventArgs e)
        {
            base.OnDpiChangedAfterParent(e);
            SetHeaderSize();
            Parent?.PerformLayout();
        }

        private static int Pixels(int value, int dpi) { return (value * dpi + 48) / 96; }

        public static Rectangle CloseBoundsFor(Rectangle bounds, int dpi)
        {
            int size = Pixels(30, dpi);
            if (bounds.Width < size || bounds.Height < size) return Rectangle.Empty;
            return new Rectangle(bounds.Right - size - Pixels(4, dpi), bounds.Top + (bounds.Height - size) / 2, size, size);
        }

        public Rectangle CloseBounds(int index)
        {
            // 首页固定在第一位，不提供关闭操作。
            return index > 0 && index < TabCount ? CloseBoundsFor(GetTabRect(index), DeviceDpi) : Rectangle.Empty;
        }

        private int HitClose(Point point)
        {
            for (int i = 1; i < TabCount; i++)
                if (CloseBounds(i).Contains(point)) return i;
            return -1;
        }

        protected override void WndProc(ref Message m)
        {
            const int leftDown = 0x0201, leftUp = 0x0202, leftDouble = 0x0203, captureChanged = 0x0215, cancelMode = 0x001f;
            if (m.Msg == leftDown || m.Msg == leftDouble || m.Msg == leftUp)
            {
                int raw = m.LParam.ToInt32();
                int hit = HitClose(new Point((short)raw, (short)(raw >> 16)));
                if (m.Msg != leftUp && hit >= 0)
                {
                    // 在原生标签收到按下消息前拦截：点后台 × 不应先选中后台页。
                    _pressedClose = TabPages[hit];
                    Capture = true;
                    return;
                }
                if (m.Msg == leftUp && _pressedClose != null)
                {
                    TabPage page = _pressedClose;
                    _pressedClose = null;
                    Capture = false;
                    if (hit >= 0 && TabPages[hit] == page) CloseRequested?.Invoke(page);
                    return;
                }
            }
            if (m.Msg == captureChanged || m.Msg == cancelMode) _pressedClose = null;
            base.WndProc(ref m);
        }

        protected override void OnMouseMove(MouseEventArgs e)
        {
            SetHoveredClose(HitClose(e.Location));
            base.OnMouseMove(e);
        }

        protected override void OnMouseLeave(EventArgs e)
        {
            SetHoveredClose(-1);
            base.OnMouseLeave(e);
        }

        private void SetHoveredClose(int index)
        {
            if (_hoverIndex == index) return;
            _hoverIndex = index;
            _hint.SetToolTip(this, index >= 0 ? CloseHint : string.Empty);
            Invalidate();
        }

        protected override void OnDrawItem(DrawItemEventArgs e)
        {
            if (e.Index < 0 || e.Index >= TabCount) return;
            var bounds = GetTabRect(e.Index);
            var close = CloseBounds(e.Index);
            var g = e.Graphics;
            int dpi = DeviceDpi;
            int pad = Pixels(12, dpi);
            bool selected = e.Index == SelectedIndex;
            g.FillRectangle(Brushes.White, e.Bounds);
            if (selected)
            {
                using (var brush = new SolidBrush(Ui.Accent))
                    g.FillRectangle(brush, bounds.X + 2, bounds.Bottom - Pixels(3, dpi), bounds.Width - 4, Pixels(3, dpi));
            }
            var title = Rectangle.FromLTRB(bounds.Left + pad, bounds.Top,
                close.IsEmpty ? bounds.Right - pad : close.Left - Pixels(3, dpi), bounds.Bottom - Pixels(2, dpi));
            TextRenderer.DrawText(g, TabPages[e.Index].Text, Font, title, selected ? Ui.Accent : Ui.Ink,
                TextFormatFlags.VerticalCenter | TextFormatFlags.SingleLine | TextFormatFlags.EndEllipsis |
                TextFormatFlags.NoPrefix | TextFormatFlags.PreserveGraphicsClipping);
            if (!close.IsEmpty)
            {
                if (_hoverIndex == e.Index)
                    using (var brush = new SolidBrush(Ui.Ice)) g.FillRectangle(brush, close);
                using (var pen = new Pen(_hoverIndex == e.Index ? Ui.Accent : Ui.Muted, Math.Max(1f, dpi / 96f)))
                {
                    int x = close.Left + close.Width / 2, y = close.Top + close.Height / 2, r = Pixels(4, dpi);
                    g.DrawLine(pen, x - r, y - r, x + r, y + r);
                    g.DrawLine(pen, x + r, y - r, x - r, y + r);
                }
            }
            if (selected && Focused)
            {
                title.Inflate(-2, -Pixels(5, dpi));
                ControlPaint.DrawFocusRectangle(g, title, Ui.Ink, Color.White);
            }
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing) _hint.Dispose();
            base.Dispose(disposing);
        }
    }
}
