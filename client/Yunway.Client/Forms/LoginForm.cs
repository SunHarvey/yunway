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
        private readonly TextBox _gate;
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
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false;
            MinimizeBox = mode == LoginMode.Login;
            StartPosition = FormStartPosition.CenterScreen;
            ClientSize = new Size(420, 330);
            ShowInTaskbar = mode == LoginMode.Login;
            TopMost = mode == LoginMode.Unlock;

            var title = new Label
            {
                Text = mode == LoginMode.Login ? "云栈" : mode == LoginMode.Unlock ? "云栈已锁定" : "登录已过期",
                Font = Ui.TitleFont,
                AutoSize = true,
                Location = new Point(28, 20),
            };
            var sub = new Label
            {
                Text = mode == LoginMode.Login ? "登录后即可连接你有权限的 Windows 服务器"
                     : mode == LoginMode.Unlock ? "电脑长时间无操作，请输入密码解锁（远程桌面仍保持连接）"
                     : "请重新输入密码（远程桌面仍保持连接）",
                ForeColor = Color.DimGray,
                AutoSize = true,
                Location = new Point(30, 52),
            };
            Controls.Add(title);
            Controls.Add(sub);

            var grid = new TableLayoutPanel
            {
                Location = new Point(28, 84),
                Size = new Size(364, 150),
                ColumnCount = 2,
                RowCount = 4,
            };
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 90));
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            _gate = Ui.TextBox();
            _user = Ui.TextBox();
            _pass = Ui.TextBox(true);
            _totp = Ui.TextBox();
            _totp.MaxLength = 6;
            _totpLabel = Ui.Label("二次验证码");
            grid.Controls.Add(Ui.Label("服务器地址"), 0, 0);
            grid.Controls.Add(_gate, 1, 0);
            grid.Controls.Add(Ui.Label("用户名"), 0, 1);
            grid.Controls.Add(_user, 1, 1);
            grid.Controls.Add(Ui.Label("密码"), 0, 2);
            grid.Controls.Add(_pass, 1, 2);
            grid.Controls.Add(_totpLabel, 0, 3);
            grid.Controls.Add(_totp, 1, 3);
            Controls.Add(grid);

            _status = new Label
            {
                AutoSize = false,
                Location = new Point(30, 238),
                Size = new Size(362, 36),
                ForeColor = Color.FromArgb(200, 60, 50),
            };
            Controls.Add(_status);

            _ok = new Button { Text = mode == LoginMode.Unlock ? "解锁" : "登录", Size = new Size(100, 32), Location = new Point(186, 280) };
            _cancel = new Button { Text = mode == LoginMode.Login ? "取消" : "退出云栈", Size = new Size(100, 32), Location = new Point(292, 280) };
            _ok.Click += OnOk;
            _cancel.Click += (s, e) => { DialogResult = DialogResult.Cancel; Close(); };
            Controls.Add(_ok);
            Controls.Add(_cancel);
            AcceptButton = _ok;
            CancelButton = mode == LoginMode.Login ? _cancel : null;

            _gate.Text = existing != null ? existing.BaseUrl : settings.GateUrl;
            _user.Text = existing != null && existing.User != null ? existing.User.Username : settings.LastUsername;
            bool showTotp = existing != null && existing.User != null && existing.User.TotpEnabled;
            _totp.Visible = _totpLabel.Visible = showTotp;
            if (mode != LoginMode.Login)
            {
                _gate.ReadOnly = true;
                _user.ReadOnly = true;
            }
        }

        protected override void OnShown(EventArgs e)
        {
            base.OnShown(e);
            if (string.IsNullOrEmpty(_gate.Text)) _gate.Focus();
            else if (string.IsNullOrEmpty(_user.Text)) _user.Focus();
            else _pass.Focus();
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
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
                gateUrl = ApiClient.NormalizeBaseUrl(_gate.Text);
            }
            catch (ArgumentException ex)
            {
                _status.Text = ex.Message;
                return;
            }
            if (string.IsNullOrWhiteSpace(_user.Text) || _pass.Text.Length == 0)
            {
                _status.Text = "请输入用户名和密码";
                return;
            }
            if (!gateUrl.StartsWith("https://", StringComparison.OrdinalIgnoreCase) && _mode == LoginMode.Login)
            {
                if (!Ui.Confirm(this, "服务器地址不是 HTTPS，登录信息和 Windows 密码会以明文传输，只应在测试环境使用。\n\n仍要继续吗？"))
                    return;
            }

            SetBusy(true);
            try
            {
                if (_api == null || _api.BaseUrl != gateUrl)
                {
                    if (_api != null && _mode == LoginMode.Login) _api.Dispose();
                    _api = new ApiClient(gateUrl);
                }
                Result = await _api.LoginAsync(_user.Text.Trim(), _pass.Text, _totp.Visible ? _totp.Text.Trim() : "");
                _settings.GateUrl = gateUrl;
                _settings.LastUsername = _user.Text.Trim();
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

        private void SetBusy(bool busy)
        {
            _ok.Enabled = !busy;
            _ok.Text = busy ? "请稍候…" : (_mode == LoginMode.Unlock ? "解锁" : "登录");
            UseWaitCursor = busy;
        }
    }
}
