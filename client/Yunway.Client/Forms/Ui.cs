using System.Drawing;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    /// <summary>界面公共样式和小工具。</summary>
    internal static class Ui
    {
        public static readonly Font Font = new Font("Microsoft YaHei UI", 9F);
        public static readonly Font TitleFont = new Font("Microsoft YaHei UI", 14F, FontStyle.Bold);
        public static readonly Color Accent = Color.FromArgb(22, 96, 194);
        public static readonly Color Ink = Color.FromArgb(20, 50, 82);
        public static readonly Color Muted = Color.FromArgb(77, 102, 131);
        public static readonly Color Ice = Color.FromArgb(232, 244, 255);
        public static readonly Color Hover = Color.FromArgb(211, 232, 251);
        public static readonly Color ErrorColor = Color.FromArgb(156, 55, 45);

        public static readonly Icon WindowIcon = new Icon(typeof(Ui), "Yunway.ico");
        private static readonly Bitmap BrandImage = new Bitmap(typeof(Ui), "Yunway.png");

        public static PictureBox BrandLogo(int size)
        {
            return new PictureBox
            {
                Image = BrandImage, Size = new Size(size, size), SizeMode = PictureBoxSizeMode.Zoom,
                Margin = Padding.Empty, TabStop = false, BackColor = Color.Transparent
            };
        }

        public static TableLayoutPanel BrandHeading(Color textColor, int logoSize)
        {
            var heading = new TableLayoutPanel
            {
                ColumnCount = 2, RowCount = 1, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink,
                Margin = Padding.Empty, BackColor = Color.Transparent
            };
            heading.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            heading.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            var logo = BrandLogo(logoSize);
            logo.Anchor = AnchorStyles.Left;
            logo.Margin = new Padding(0, 0, 7, 0);
            heading.Controls.Add(logo, 0, 0);
            heading.Controls.Add(new Label
            {
                Text = "云栈", Font = TitleFont, ForeColor = textColor, AutoSize = true,
                Anchor = AnchorStyles.Left, Margin = Padding.Empty
            }, 1, 0);
            return heading;
        }

        public static Button Button(string text, bool primary = false)
        {
            var button = new Button { Text = text, AutoSize = true, MinimumSize = new Size(82, 32),
                UseVisualStyleBackColor = false, FlatStyle = FlatStyle.Flat, Padding = new Padding(8, 2, 8, 2),
                BackColor = primary ? Accent : Color.White, ForeColor = primary ? Color.White : Ink };
            button.FlatAppearance.BorderColor = primary ? Accent : Hover;
            return button;
        }

        public static Label Label(string text)
        {
            return new Label { Text = text, AutoSize = true, Anchor = AnchorStyles.Left, Margin = new Padding(0, 8, 8, 0) };
        }

        public static TextBox TextBox(bool password = false)
        {
            return new TextBox { Dock = DockStyle.Fill, UseSystemPasswordChar = password, Margin = new Padding(0, 4, 0, 4) };
        }

        public static void Error(IWin32Window owner, string text)
        {
            MessageBox.Show(owner, text, "云栈", MessageBoxButtons.OK, MessageBoxIcon.Warning);
        }

        public static bool Confirm(IWin32Window owner, string text, bool defaultNo = false)
        {
            return MessageBox.Show(owner, text, "云栈", MessageBoxButtons.YesNo, MessageBoxIcon.Question,
                defaultNo ? MessageBoxDefaultButton.Button2 : MessageBoxDefaultButton.Button1) == DialogResult.Yes;
        }
    }
}
