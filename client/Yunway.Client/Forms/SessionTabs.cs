using System;
using System.Collections.Generic;
using System.Drawing;
using System.Linq;
using System.Windows.Forms;

namespace Yunway.Client.Forms
{
    // The strip owns only the headers. Live desktops stay in MainForm's content panel.
    internal sealed class SessionTabs : ToolStrip
    {
        private const TextFormatFlags LabelFlags = TextFormatFlags.SingleLine | TextFormatFlags.NoPrefix;
        private readonly List<Entry> _entries = new List<Entry>();
        private readonly ToolStripDropDownButton _more;

        private sealed class Entry : ToolStripButton
        {
            public TabPage Page;
            public ToolStripButton Close;
            public readonly ToolStripMenuItem Choice = new ToolStripMenuItem();
        }

        public IEnumerable<TabPage> Pages => _entries.Select(entry => entry.Page);
        public int TabCount => _entries.Count;
        public TabPage PageAt(int index) => _entries[index].Page;
        public int IndexOf(TabPage page) => _entries.FindIndex(entry => entry.Page == page);

        private TabPage _selected;
        public TabPage SelectedTab
        {
            get => _selected;
            set
            {
                if (value == _selected || IndexOf(value) < 0) return;
                _selected = value;
                Parent?.PerformLayout();
                SelectedIndexChanged?.Invoke(this, EventArgs.Empty);
            }
        }
        public int SelectedIndex
        {
            get => IndexOf(_selected);
            set => SelectedTab = PageAt(value);
        }

        public event EventHandler SelectedIndexChanged;
        public event Action<TabPage> CloseRequested;
        public event Action<TabPage, Point> MenuRequested;

        public SessionTabs()
        {
            Dock = DockStyle.None;
            AutoSize = false;
            CanOverflow = false;
            GripStyle = ToolStripGripStyle.Hidden;
            LayoutStyle = ToolStripLayoutStyle.HorizontalStackWithOverflow;
            Padding = Padding.Empty;
            BackColor = Ui.Ice;
            ForeColor = Ui.Ink;
            Font = Ui.Font;
            TabStop = true;
            AccessibleRole = AccessibleRole.PageTabList;
            Renderer = new HeaderRenderer();
            _more = new ToolStripDropDownButton { AutoSize = false, Available = false,
                DisplayStyle = ToolStripItemDisplayStyle.Text, Margin = Padding.Empty,
                AccessibleName = "切换会话", ToolTipText = "查看全部标签" };
            Items.Add(_more);
        }

        public void AddPage(TabPage page)
        {
            var entry = new Entry { Page = page, AccessibleRole = AccessibleRole.PageTab };
            ConfigureButton(entry, page);
            int insert = Items.IndexOf(_more);
            Items.Insert(insert, entry);
            if (_entries.Count > 0)
            {
                entry.Close = new ToolStripButton { Text = "×" };
                ConfigureButton(entry.Close, page);
                Items.Insert(insert + 1, entry.Close);
                entry.Close.Click += (s, e) => CloseRequested?.Invoke(page);
            }
            _entries.Add(entry);
            entry.Click += (s, e) => SelectedTab = page;
            entry.Choice.Click += (s, e) =>
            {
                _more.HideDropDown();
                SelectedTab = page;
            };
            _more.DropDownItems.Add(entry.Choice);
            page.TextChanged += OnTitleChanged;
            UpdateTitle(entry);
            if (_selected == null) SelectedTab = page;
            else Parent?.PerformLayout();
        }

        private void ConfigureButton(ToolStripButton button, TabPage page)
        {
            button.AutoSize = false;
            button.Margin = Padding.Empty;
            button.DisplayStyle = ToolStripItemDisplayStyle.Text;
            button.AutoToolTip = false;
            button.MouseUp += (s, e) =>
            {
                if (page == PageAt(0)) return;
                if (e.Button == MouseButtons.Middle) CloseRequested?.Invoke(page);
                else if (e.Button == MouseButtons.Right)
                    MenuRequested?.Invoke(page, PointToScreen(new Point(button.Bounds.X + e.X, button.Bounds.Y + e.Y)));
            };
        }

        private void OnTitleChanged(object sender, EventArgs e)
        {
            var entry = _entries[IndexOf((TabPage)sender)];
            UpdateTitle(entry);
            Parent?.PerformLayout();
        }

        private static void UpdateTitle(Entry entry)
        {
            string title = entry.Page.Text;
            entry.Text = title;
            entry.Choice.Text = title.Replace("&", "&&");
            entry.Choice.AccessibleName = title;
            entry.AccessibleName = entry.ToolTipText = title;
            if (entry.Close != null)
                entry.Close.AccessibleName = entry.Close.ToolTipText = "断开并关闭 " + title;
        }

        public void RemovePage(TabPage page)
        {
            int i = IndexOf(page);
            if (i < 0) return;
            var entry = _entries[i];
            page.TextChanged -= OnTitleChanged;
            _entries.RemoveAt(i);
            entry.Choice.Dispose();
            entry.Close?.Dispose();
            entry.Dispose();
            if (page == _selected)
            {
                _selected = _entries.Count == 0 ? null : PageAt(Math.Min(i, _entries.Count - 1));
                SelectedIndexChanged?.Invoke(this, EventArgs.Empty);
            }
            Parent?.PerformLayout();
        }

        private int MeasureTitle(Graphics graphics, string title)
        {
            return graphics == null ? TextRenderer.MeasureText(title, Font, Size.Empty, LabelFlags).Width
                : TextRenderer.MeasureText(graphics, title, Font, Size.Empty, LabelFlags).Width;
        }

        protected override void OnHandleCreated(EventArgs e)
        {
            base.OnHandleCreated(e);
            Parent?.PerformLayout();
        }

        protected override void OnFontChanged(EventArgs e)
        {
            base.OnFontChanged(e);
            Parent?.PerformLayout();
        }

        protected override void OnDpiChangedAfterParent(EventArgs e)
        {
            base.OnDpiChangedAfterParent(e);
            Parent?.PerformLayout();
        }

        // Called by WindowHeader after reserving the caption buttons and drag area.
        public void FitWithin(int available, int height)
        {
            int gap = LogicalToDeviceUnits(3), padding = LogicalToDeviceUnits(14);
            int closeWidth = LogicalToDeviceUnits(30), maxTitle = LogicalToDeviceUnits(164);
            int itemHeight = Math.Min(height, LogicalToDeviceUnits(34));
            var preferred = new int[_entries.Count];
            int menuWidth;
            using (var g = IsHandleCreated ? CreateGraphics() : null)
            {
                for (int i = 0; i < _entries.Count; i++)
                {
                    int text = MeasureTitle(g, _entries[i].Text);
                    preferred[i] = Math.Min(maxTitle, text + padding) + gap + (i == 0 ? 0 : closeWidth);
                }
                menuWidth = MeasureTitle(g, "+" + _entries.Count)
                    + LogicalToDeviceUnits(22);
            }
            var widths = SessionTabLayout.Fit(preferred, SelectedIndex, available, menuWidth, closeWidth + padding + gap);
            int hidden = widths.Count(width => width == 0);
            SuspendLayout();
            try
            {
                for (int i = 0; i < _entries.Count; i++)
                {
                    var entry = _entries[i];
                    bool selected = entry.Page == _selected;
                    entry.Checked = entry.Choice.Checked = selected;
                    entry.ForeColor = selected ? Ui.Accent : Ui.Ink;
                    entry.Available = widths[i] > 0;
                    entry.Margin = new Padding(0, 0, entry.Close == null ? gap : 0, 0);
                    entry.Size = new Size(Math.Max(0, widths[i] - gap - (entry.Close == null ? 0 : closeWidth)), itemHeight);
                    if (entry.Close == null) continue;
                    entry.Close.Checked = selected;
                    entry.Close.ForeColor = Ui.Muted;
                    entry.Close.Margin = new Padding(0, 0, gap, 0);
                    entry.Close.Size = new Size(closeWidth, itemHeight);
                    entry.Close.Available = entry.Available;
                }
                _more.Available = hidden > 0;
                _more.Text = "+" + hidden;
                _more.Size = new Size(Math.Min(available, menuWidth), itemHeight);
                _more.AccessibleName = "切换会话，另有 " + hidden + " 个标签";
                SetBounds(0, 0, widths.Sum() + (hidden > 0 ? _more.Width : 0), height);
            }
            finally { ResumeLayout(true); }
        }

        private sealed class HeaderRenderer : ToolStripProfessionalRenderer
        {
            public HeaderRenderer() { RoundedEdges = false; }

            protected override void OnRenderToolStripBackground(ToolStripRenderEventArgs e)
            {
                if (e.ToolStrip is SessionTabs) e.Graphics.Clear(Ui.Ice);
                else base.OnRenderToolStripBackground(e);
            }

            protected override void OnRenderToolStripBorder(ToolStripRenderEventArgs e)
            {
                if (!(e.ToolStrip is SessionTabs)) base.OnRenderToolStripBorder(e);
            }

            protected override void OnRenderButtonBackground(ToolStripItemRenderEventArgs e)
            {
                var button = (ToolStripButton)e.Item;
                var bounds = new Rectangle(Point.Empty, button.Size);
                Color fill = button.Selected ? Ui.Hover : button.Checked ? Color.White : Ui.Ice;
                using (var brush = new SolidBrush(fill)) e.Graphics.FillRectangle(brush, bounds);
                if (button.Checked)
                {
                    int line = e.ToolStrip.LogicalToDeviceUnits(2);
                    using (var accent = new SolidBrush(Ui.Accent))
                        e.Graphics.FillRectangle(accent, 0, bounds.Height - line, bounds.Width, line);
                }
            }

            protected override void OnRenderItemText(ToolStripItemTextRenderEventArgs e)
            {
                if (e.Item is Entry)
                    e.TextFormat = LabelFlags | TextFormatFlags.VerticalCenter | TextFormatFlags.HorizontalCenter | TextFormatFlags.EndEllipsis;
                base.OnRenderItemText(e);
            }
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing)
            {
                foreach (var entry in _entries)
                {
                    entry.Page.TextChanged -= OnTitleChanged;
                    entry.Page.Dispose();
                }
            }
            base.Dispose(disposing);
        }
    }
}
