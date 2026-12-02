using System;
using System.Drawing;
using System.Windows.Forms;
using Yunway.Client.Models;
using Yunway.Client.Services;

namespace Yunway.Client.Forms
{
    public enum LoginMode
    {
        /// <summary>启动时登录。</summary>
        Login,
        /// <summary>闲置锁定后解锁。</summary>
        Unlock,
        /// <summary>登录过期后重新登录。</summary>
        Relogin,
    }

    /// <summary>登录窗口。解锁和重新登录时复用同一个 ApiClient，只更新访问令牌，已打开的远程桌面不受影响。</summary>
    public sealed class LoginForm : Form
    {
        private readonly AppSettings _settings;
        private readonly LoginMode _mode;
        private readonly TextBox _user;
        private readonly TextBox _pass;
        private readonly TextBox _totp;
        private readonly Label _totpLabel;
        private readonly Label _status;
        private readonly Button _ok;
        private readonly Button _cancel;
        private ApiClient _api;

        public ApiClient Api { get { return _api; } }
        public LoginResponse Result { get; private set; }

        public LoginForm(AppSettings settings, LoginMode mode = LoginMode.Login, ApiClient existing = null)
        {
            _settings = settings;
            _mode = mode;
            _api = existing;

            Text = mode == LoginMode.Login ? "云栈 - 登录" : mode == LoginMode.Unlock ? "云栈 - 已锁定" : "云栈 - 重新登录";
            Font = Ui.Font;
            Icon = Ui.WindowIcon;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false;
            MinimizeBox = mode == LoginMode.Login;
            StartPosition = FormStartPosition.CenterScreen;
            AutoScaleMode = AutoScaleMode.Font;
            ClientSize = mode == LoginMode.Login ? new Size(830, 440) : new Size(744, 426);
            ShowInTaskbar = mode == LoginMode.Login;
            TopMost = mode == LoginMode.Unlock;
            BackColor = Color.White;
            ForeColor = Ui.Ink;

            var dest = mode == LoginMode.Login ? Destination.Login : mode == LoginMode.Unlock ? Destination.Lock : Destination.Relogin;
            var rail = new NavigationRail(dest, null, false) { Width = 142 };
            var body = new Panel { Dock = DockStyle.Fill, Padding = new Padding(24, 16, 24, 16) };
            bool initial = mode == LoginMode.Login;
            var sky = new SkyPanel { Dock = initial ? DockStyle.Left : DockStyle.Top,
                Width = 200, Height = 88, Padding = new Padding(18, 16, 18, 12) };
            var title = mode == LoginMode.Login ? "登录云栈" : mode == LoginMode.Unlock ? "云栈已锁定" : "请重新登录";
            if (initial)
            {
                var brand = Ui.BrandHeading(Color.White, 36);
                brand.Dock = DockStyle.Top;
                sky.Controls.Add(brand);
            }
            else
            {
                sky.Controls.Add(new Label { Dock = DockStyle.Fill, TextAlign = ContentAlignment.MiddleLeft,
                    Font = Ui.TitleFont, BackColor = Color.Transparent, ForeColor = Color.White, Text = title });
            }
            var content = new Panel { Dock = DockStyle.Fill };
            content.Controls.Add(body);
            content.Controls.Add(sky);
            Controls.Add(content);
            Controls.Add(rail);

            var sub = new Label { Dock = DockStyle.Top, Height = 36, ForeColor = Ui.Muted,
                Text = mode == LoginMode.Login ? "连接你有权限的 Windows 服务器" :
                    mode == LoginMode.Unlock ? "输入云栈密码解锁，已打开的远程会话会保留。" :
                    "请验证云栈账号，已打开的远程会话会保留。" };
            var grid = new TableLayoutPanel { Dock = DockStyle.Top, AutoSize = true, ColumnCount = 1 };
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            _user = Ui.TextBox();
            _pass = Ui.TextBox(true);
            _totp = Ui.TextBox();
            _totp.MaxLength = 6;
            _totpLabel = Ui.Label("二次验证码");
            grid.Controls.Add(Ui.Label("云栈账号"), 0, 0);
            grid.Controls.Add(_user, 0, 1);
            grid.Controls.Add(Ui.Label("云栈密码"), 0, 2);
            grid.Controls.Add(_pass, 0, 3);
            grid.Controls.Add(_totpLabel, 0, 4);
            grid.Controls.Add(_totp, 0, 5);
            _status = new Label { Dock = DockStyle.Fill, ForeColor = Ui.ErrorColor, AutoEllipsis = true };
            _ok = Ui.Button(mode == LoginMode.Unlock ? "解锁" : "登录", true);
            _cancel = Ui.Button(mode == LoginMode.Login ? "取消" : "退出云栈");
            var actions = new FlowLayoutPanel { Dock = DockStyle.Bottom, AutoSize = true, FlowDirection = FlowDirection.RightToLeft };
            actions.Controls.Add(_ok);
            actions.Controls.Add(_cancel);
            body.Controls.Add(_status);
            body.Controls.Add(actions);
            body.Controls.Add(grid);
            body.Controls.Add(sub);
            if (initial)
                body.Controls.Add(new Label { Text = title, Font = Ui.TitleFont, Height = 42, Dock = DockStyle.Top });
            _ok.Click += OnOk;
            _cancel.Click += (s, e) => { DialogResult = DialogResult.Cancel; Close(); };
            AcceptButton = _ok;
            CancelButton = mode == LoginMode.Login ? _cancel : null;

            _user.Text = existing != null && existing.User != null ? existing.User.Username : settings.LastUsername;
            bool showTotp = existing != null && existing.User != null && existing.User.TotpEnabled;
            _totp.Visible = _totpLabel.Visible = showTotp;
            if (mode != LoginMode.Login)
            {
                _user.ReadOnly = true;
            }
        }

        protected override void OnShown(EventArgs e)
        {
            base.OnShown(e);
            if (string.IsNullOrEmpty(_user.Text)) _user.Focus();
            else _pass.Focus();
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            if (!_ok.Enabled && e.CloseReason == CloseReason.UserClosing && DialogResult != DialogResult.OK)
            {
                e.Cancel = true;
                return;
            }
            // 锁定窗口不能直接关掉绕过（只能解锁或退出云栈）
            if (_mode == LoginMode.Unlock && e.CloseReason == CloseReason.UserClosing && DialogResult == DialogResult.None)
            {
                e.Cancel = true;
                return;
            }
            base.OnFormClosing(e);
        }

        private async void OnOk(object sender, EventArgs e)
        {
            _status.Text = "";
            string gateUrl;
            try
            {
                gateUrl = _api != null ? _api.BaseUrl : AppInfo.BundledGateUrl;
            }
            catch (Exception ex) when (ex is InvalidOperationException || ex is ArgumentException)
            {
                _status.Text = ex.Message;
                return;
            }
            if (string.IsNullOrWhiteSpace(_user.Text) || _pass.Text.Length == 0)
            {
                _status.Text = "请输入用户名和密码";
                return;
            }
            if (_api == null && !gateUrl.StartsWith("https://", StringComparison.OrdinalIgnoreCase) && _mode == LoginMode.Login)
            {
                if (!Ui.Confirm(this, "服务器地址不是 HTTPS，登录信息和 Windows 密码会以明文传输，只应在测试环境使用。\n\n仍要继续吗？"))
                    return;
            }

            SetBusy(true);
            try
            {
                if (_api == null) _api = new ApiClient(gateUrl);
                string username = _user.Text.Trim();
                Result = await _api.LoginAsync(username, _pass.Text, _totp.Visible ? _totp.Text.Trim() : "");
                _settings.LastUsername = username;
                _settings.Save();
                _pass.Text = "";
                DialogResult = DialogResult.OK;
                Close();
            }
            catch (ApiException ex)
            {
                if (ex.Code == "totp_required")
                {
                    _totp.Visible = _totpLabel.Visible = true;
                    _status.Text = "这个账号开启了二次验证，请输入验证器 App 上的 6 位验证码";
                    _totp.Focus();
                }
                else if (ex.Code == "totp_invalid")
                {
                    _status.Text = ex.Message;
                    _totp.SelectAll();
                    _totp.Focus();
                }
                else
                {
                    _status.Text = ex.Message;
                    _pass.SelectAll();
                    _pass.Focus();
                }
            }
            catch (Exception ex)
            {
                Log.Write("登录异常: " + ex);
                _status.Text = "登录失败：" + ex.Message;
            }
            finally
            {
                SetBusy(false);
            }
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing && _mode == LoginMode.Login && Result == null && _api != null)
            {
                _api.Dispose();
                _api = null;
            }
            base.Dispose(disposing);
        }

        private void SetBusy(bool busy)
        {
            _ok.Enabled = _cancel.Enabled = !busy;
            _ok.Text = busy ? "请稍候…" : (_mode == LoginMode.Unlock ? "解锁" : "登录");
            UseWaitCursor = busy;
        }
    }
}
