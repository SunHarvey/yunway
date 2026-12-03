using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    internal enum SkyScene
    {
        Banner,
        Login,
        About,
        Quiet
    }

    /// <summary>共用的等比矢量天空；裁切和文字布局由各个场景决定。</summary>
    internal sealed class SkyPanel : Panel
    {
        private readonly SkyScene _scene;

        public SkyPanel(SkyScene scene = SkyScene.Banner)
        {
            _scene = scene;
            DoubleBuffered = true;
            ResizeRedraw = true;
            BackColor = IsPale ? Color.FromArgb(213, 235, 255) : Ui.Accent;
            ForeColor = IsPale ? Ui.Ink : Color.White;
        }

        private bool IsPale => _scene == SkyScene.About || _scene == SkyScene.Quiet;

        protected override void OnPaintBackground(PaintEventArgs e)
        {
            var bounds = ClientRectangle;
            float width = bounds.Width, height = bounds.Height;
            if (width <= 0 || height <= 0) return;

            bool portrait = _scene == SkyScene.Login;
            bool pale = IsPale;
            var g = e.Graphics;
            var state = g.Save();
            g.SetClip(ClientRectangle, CombineMode.Intersect);
            g.SmoothingMode = SmoothingMode.AntiAlias;
            FillGradient(g, bounds, LinearGradientMode.ForwardDiagonal,
                new[] { 0f, .52f, 1f }, pale
                    ? new[] { Color.FromArgb(158, 203, 246), Color.FromArgb(211, 234, 250), Color.FromArgb(239, 247, 254) }
                    : new[] { Color.FromArgb(33, 102, 185), Color.FromArgb(88, 166, 224), Color.FromArgb(181, 228, 245) });

            using (var trail = new Pen(Color.FromArgb(pale ? 65 : 125, 242, 251, 255), Math.Max(1f, height / 360f)))
            {
                trail.StartCap = trail.EndCap = LineCap.Round;
                g.DrawBezier(trail, width * .35f, height * .33f, width * .51f, height * .25f,
                    width * .64f, height * .18f, width * .77f, height * .08f);
            }

            // Cover-scale both axes together. Anchor the cloud banks to their edges and let the panel crop them.
            float sceneWidth = portrait ? 465f : 1020f, sceneHeight = portrait ? 435f : 310f;
            float cover = Math.Max(width / sceneWidth, height / sceneHeight);
            PaintCloud(g, -cover * 72, height * .77f, cover * .61f, Color.FromArgb(220, 239, 251));
            PaintCloud(g, width - cover * 715, height * (portrait ? .60f : .69f), cover * .82f, Color.FromArgb(225, 239, 251));
            PaintCloud(g, width - cover * (portrait ? 355 : 493), height * (portrait ? .51f : .34f), cover * 1.02f, Color.FromArgb(244, 249, 255));
            PaintCloud(g, width - cover * 223, height * .81f, cover * .69f, Color.FromArgb(233, 243, 252));

            if (_scene == SkyScene.Banner)
            {
                // Keep white banner copy legible even if a cloud crosses the left edge.
                FillGradient(g, bounds, LinearGradientMode.Horizontal, new[] { 0f, .25f, .5f, .76f, 1f },
                    new[] { Color.FromArgb(250, 16, 69, 138), Color.FromArgb(248, 18, 78, 149),
                        Color.FromArgb(200, 25, 87, 160), Color.FromArgb(0, 30, 99, 169), Color.FromArgb(0, 30, 99, 169) });
            }
            else if (pale)
            {
                FillGradient(g, bounds, LinearGradientMode.Horizontal, new[] { 0f, .47f, 1f },
                    new[] { Color.FromArgb(72, 244, 250, 255), Color.FromArgb(_scene == SkyScene.About ? 226 : 85, 244, 250, 255),
                        Color.FromArgb(32, 244, 250, 255) });
            }
            g.Restore(state);
        }

        private static void FillGradient(Graphics g, Rectangle bounds, LinearGradientMode direction, float[] stops, Color[] colors)
        {
            using (var brush = new LinearGradientBrush(bounds, colors[0], colors[colors.Length - 1], direction))
            {
                brush.InterpolationColors = new ColorBlend { Positions = stops, Colors = colors };
                g.FillRectangle(brush, bounds);
            }
        }

        private static void PaintCloud(Graphics g, float x, float y, float scale, Color middle)
        {
            var state = g.Save();
            g.TranslateTransform(x, y);
            g.ScaleTransform(scale, scale);
            using (var cloud = new GraphicsPath())
            {
                cloud.AddBezier(-360, 295, -235, 232, -145, 155, -65, 147);
                cloud.AddBezier(-65, 147, -17, 139, -7, 116, 25, 122);
                cloud.AddBezier(25, 122, 36, 99, 63, 96, 84, 108);
                cloud.AddBezier(84, 108, 92, 86, 108, 77, 123, 78);
                cloud.AddBezier(123, 78, 122, 61, 136, 46, 153, 47);
                cloud.AddBezier(153, 47, 161, 25, 185, 15, 205, 24);
                cloud.AddBezier(205, 24, 214, 4, 240, -3, 256, 7);
                cloud.AddBezier(256, 7, 266, -8, 295, -10, 311, 4);
                cloud.AddBezier(311, 4, 334, -1, 352, 18, 351, 34);
                cloud.AddBezier(351, 34, 368, 27, 387, 39, 388, 54);
                cloud.AddBezier(388, 54, 402, 48, 430, 59, 429, 76);
                cloud.AddBezier(429, 76, 453, 71, 471, 81, 478, 99);
                cloud.AddBezier(478, 99, 503, 92, 523, 101, 531, 114);
                cloud.AddBezier(531, 114, 570, 110, 583, 127, 598, 143);
                cloud.AddBezier(598, 143, 697, 160, 785, 201, 873, 237);
                cloud.AddLine(873, 237, 950, 990);
                cloud.AddLine(950, 990, -390, 990);
                cloud.CloseFigure();
                var bottom = Color.FromArgb(202, 224, 242);
                using (var brush = new LinearGradientBrush(new Rectangle(-390, -12, 1340, 1004), Color.White, bottom, LinearGradientMode.Vertical))
                {
                    brush.InterpolationColors = new ColorBlend
                    {
                        Positions = new[] { 0f, .10f, .28f, 1f },
                        Colors = new[] { Color.White, middle, bottom, bottom }
                    };
                    g.FillPath(brush, cloud);
                }
            }
            g.Restore(state);
        }
    }
}
