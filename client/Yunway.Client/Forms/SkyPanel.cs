using System.Drawing;
using System.Drawing.Drawing2D;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    /// <summary>按面板实际尺寸绘制天空和两层云，缩放窗口时无需拉伸位图。</summary>
    internal sealed class SkyPanel : Panel
    {
        public SkyPanel()
        {
            DoubleBuffered = true;
            ResizeRedraw = true;
            BackColor = Ui.Accent;
            ForeColor = Color.White;
        }

        protected override void OnPaintBackground(PaintEventArgs e)
        {
            if (Width == 0 || Height == 0) return;
            using (var gradient = new LinearGradientBrush(ClientRectangle, Color.FromArgb(22, 83, 159), Color.FromArgb(114, 189, 244), 18f))
                e.Graphics.FillRectangle(gradient, ClientRectangle);
            var state = e.Graphics.Save();
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            e.Graphics.ScaleTransform(Width / 1000f, Height / 250f);
            PaintCloud(e.Graphics, 390, 77, 1.7f, Color.FromArgb(100, 226, 245, 255));
            PaintCloud(e.Graphics, 530, 56, 1.35f, Color.FromArgb(235, 248, 255));
            e.Graphics.Restore(state);
        }

        private static void PaintCloud(Graphics g, int x, int y, float scale, Color color)
        {
            var state = g.Save();
            g.TranslateTransform(x, y);
            g.ScaleTransform(scale, scale);
            using (var cloud = new GraphicsPath())
            using (var brush = new SolidBrush(color))
            {
                cloud.AddBezier(0, 170, 18, 140, 42, 135, 68, 140);
                cloud.AddBezier(68, 140, 76, 102, 109, 92, 139, 101);
                cloud.AddBezier(139, 101, 160, 44, 218, 28, 262, 54);
                cloud.AddBezier(262, 54, 289, 30, 322, 31, 347, 44);
                cloud.AddBezier(347, 44, 375, 6, 411, -6, 480, 0);
                cloud.AddLine(480, 0, 580, 270);
                cloud.AddLine(580, 270, 0, 270);
                cloud.CloseFigure();
                g.FillPath(brush, cloud);
            }
            g.Restore(state);
        }
    }
}
