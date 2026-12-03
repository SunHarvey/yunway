using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    /// <summary>只管理本地输入的云栈密码显示方式。</summary>
    internal sealed class PasswordField : TableLayoutPanel
    {
        private readonly ToolTip _tip = new ToolTip();
        private readonly EyeButton _eye;
        public TextBox Input { get; }

        public PasswordField()
        {
            AutoSize = true;
            Dock = DockStyle.Fill;
            ColumnCount = 2;
            RowCount = 1;
            Margin = new Padding(0, 4, 0, 4);
            Padding = new Padding(1);
            BackColor = Ui.Hover;
            ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 32));
            RowStyles.Add(new RowStyle(SizeType.AutoSize));
            Input = Ui.TextBox(true);
            Input.AccessibleName = "云栈密码";
            Input.BorderStyle = BorderStyle.None;
            Input.Anchor = AnchorStyles.Left | AnchorStyles.Right;
            Input.Margin = new Padding(8, 5, 0, 5);
            _eye = new EyeButton { Dock = DockStyle.Fill, Margin = Padding.Empty, MinimumSize = new Size(0, 28) };
            _eye.Click += (s, e) => SetMasked(!Input.UseSystemPasswordChar, true);
            var surface = new TableLayoutPanel { Dock = DockStyle.Fill, AutoSize = true, BackColor = Color.White,
                Margin = Padding.Empty, ColumnCount = 1, RowCount = 1 };
            surface.Controls.Add(Input, 0, 0);
            Controls.Add(surface, 0, 0);
            Controls.Add(_eye, 1, 0);
            Mask();
        }

        public void Mask() { SetMasked(true, false); }

        private void SetMasked(bool masked, bool refocus)
        {
            int start = Input.SelectionStart, length = Input.SelectionLength;
            Input.UseSystemPasswordChar = masked;
            _eye.Revealed = !masked;
            _eye.AccessibleName = masked ? "显示密码" : "隐藏密码";
            _tip.SetToolTip(_eye, _eye.AccessibleName);
            if (refocus) Input.Focus();
            Input.Select(start, length);
            _eye.Invalidate();
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing) _tip.Dispose();
            base.Dispose(disposing);
        }

        private sealed class EyeButton : Button
        {
            public bool Revealed { get; set; }

            public EyeButton()
            {
                FlatStyle = FlatStyle.Flat;
                FlatAppearance.BorderSize = 0;
                FlatAppearance.MouseOverBackColor = Ui.Ice;
                BackColor = Color.White;
                UseVisualStyleBackColor = false;
                Cursor = Cursors.Hand;
            }

            protected override void OnPaint(PaintEventArgs e)
            {
                base.OnPaint(e);
                var g = e.Graphics;
                var saved = g.Save();
                g.TranslateTransform(ClientSize.Width / 2f, ClientSize.Height / 2f);
                g.ScaleTransform(DeviceDpi / 96f, DeviceDpi / 96f);
                g.SmoothingMode = SmoothingMode.AntiAlias;
                using (var pen = new Pen(Enabled ? Ui.Muted : SystemColors.GrayText, 1.3f))
                using (var path = new GraphicsPath())
                {
                    path.AddBezier(-8, 0, -4, -6, 4, -6, 8, 0);
                    path.AddBezier(8, 0, 4, 6, -4, 6, -8, 0);
                    g.DrawPath(pen, path);
                    g.DrawEllipse(pen, -2, -2, 4, 4);
                    if (Revealed) g.DrawLine(pen, -7, -6, 7, 6);
                }
                g.Restore(saved);
            }
        }
    }
}
