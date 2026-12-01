using System.Drawing;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    /// <summary>界面公共样式和小工具。</summary>
    internal static class Ui
    {
        public static readonly Font Font = new Font("Microsoft YaHei UI", 9F);
        public static readonly Font TitleFont = new Font("Microsoft YaHei UI", 14F, FontStyle.Bold);
        public static readonly Color Accent = Color.FromArgb(22, 119, 255);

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

        public static bool Confirm(IWin32Window owner, string text)
        {
            return MessageBox.Show(owner, text, "云栈", MessageBoxButtons.YesNo, MessageBoxIcon.Question) == DialogResult.Yes;
        }
    }
}
