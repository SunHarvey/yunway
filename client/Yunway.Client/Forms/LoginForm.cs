using System;
using System.ComponentModel;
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
        private readonly PasswordField _password;
        private readonly Label _passwordLabel;
        private readonly CheckBox _remember;
        private LoginPasswordStore _loginPasswords;
        private bool _hasSavedPassword;
        private bool _exitRequested;
        internal void CloseForSessionReplacement()
        {
            _exitRequested = true;
            _password.Mask();
            DialogResult = DialogResult.Abort;
            Close();
        }

        internal void ShowNotice(string message) { _status.Text = message ?? ""; }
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
            FormBorderStyle = mode == LoginMode.Login ? FormBorderStyle.FixedDialog : FormBorderStyle.Sizable;
            MaximizeBox = false;
            MinimizeBox = mode == LoginMode.Login;
            StartPosition = FormStartPosition.CenterScreen;
            AutoScaleDimensions = new SizeF(96F, 96F);
            AutoScaleMode = AutoScaleMode.Dpi;
            ClientSize = mode == LoginMode.Login ? new Size(850, 440) : new Size(744, 426);
            ShowInTaskbar = mode == LoginMode.Login;
            TopMost = mode == LoginMode.Unlock;
            BackColor = Color.White;
            ForeColor = Ui.Ink;

            bool initial = mode == LoginMode.Login;
            var dest = initial ? Destination.Login : mode == LoginMode.Unlock ? Destination.Lock : Destination.Relogin;
            var rail = new NavigationRail(dest, null, false) { Width = 142 };
            var content = new Panel { Dock = DockStyle.Fill };
            Panel host;
            if (initial)
            {
                host = new Panel { Dock = DockStyle.Fill };
                var sky = new SkyPanel(SkyScene.Login) { Dock = DockStyle.Left,
                    Width = 226, Padding = new Padding(22, 22, 22, 0) };
                content.Controls.Add(host);
                content.Controls.Add(sky);
            }
            else
            {
                host = new SkyPanel(SkyScene.Quiet) { Dock = DockStyle.Fill };
                content.Controls.Add(host);
            }

            var card = new TableLayoutPanel
            {
                Dock = DockStyle.Fill, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink,
                ColumnCount = 1, RowCount = 12, GrowStyle = TableLayoutPanelGrowStyle.FixedSize,
                BackColor = Color.White, ForeColor = Ui.Ink, Margin = Padding.Empty,
                Padding = initial ? Padding.Empty : new Padding(24, 18, 24, 12)
            };
            card.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            for (int row = 0; row < card.RowCount; row++)
                card.RowStyles.Add(new RowStyle(SizeType.AutoSize));

            var title = initial ? "登录云栈" : mode == LoginMode.Unlock ? "云栈已锁定" : "请重新登录";
            card.Controls.Add(new Label { Text = title, Font = Ui.TitleFont, AutoSize = true,
                Margin = new Padding(0, 0, 0, 6) }, 0, 0);
            card.Controls.Add(new Label { AutoSize = true, ForeColor = Ui.Muted, Margin = new Padding(0, 0, 0, 8),
                Text = initial ? "连接你有权限的 Windows 服务器" :
                    mode == LoginMode.Unlock ? "输入云栈密码解锁，已打开的远程会话会保留。" :
                    "请验证云栈账号，已打开的远程会话会保留。" }, 0, 1);

            _user = Ui.TextBox();
            _user.ReadOnly = !initial;
            _user.Text = existing != null && existing.User != null ? existing.User.Username : settings.LastUsername;
            _password = new PasswordField();
            _pass = _password.Input;
            _totp = Ui.TextBox();
            _totp.MaxLength = 6;
            _totpLabel = Ui.Label("二次验证码");
            bool showTotp = existing != null && existing.User != null && existing.User.TotpEnabled;
            _totp.Visible = _totpLabel.Visible = showTotp;
            if (initial)
            {
                card.Controls.Add(Ui.Label("云栈账号"), 0, 2);
                card.Controls.Add(_user, 0, 3);
            }
            else
            {
                string displayName = existing?.User?.DisplayName;
                string account = string.IsNullOrWhiteSpace(displayName) || displayName == _user.Text
                    ? _user.Text : displayName + "（" + _user.Text + "）";
                card.Controls.Add(new Label { Text = account, AccessibleName = "当前账号：" + account,
                    ForeColor = Ui.Ink, AutoEllipsis = true, Dock = DockStyle.Fill,
                    Height = 27, Margin = new Padding(0, 1, 0, 3) }, 0, 3);
                _user.Visible = false;
                card.Controls.Add(_user, 0, 2);
            }
            _passwordLabel = Ui.Label("云栈密码");
            card.Controls.Add(_passwordLabel, 0, 4);
            card.Controls.Add(_password, 0, 5);
            card.Controls.Add(_totpLabel, 0, 6);
            card.Controls.Add(_totp, 0, 7);
            if (initial)
            {
                _remember = new CheckBox { Text = "记住密码", AccessibleName = "记住密码", AutoSize = true,
                    Margin = new Padding(0, 5, 0, 0) };
                card.Controls.Add(_remember, 0, 8);
                _user.TextChanged += (s, e) =>
                {
                    _loginPasswords = null;
                    _remember.Checked = false;
                    _hasSavedPassword = false;
                    _password.Mask();
                    _pass.Clear();
                    _totp.Clear();
                    _totp.Visible = _totpLabel.Visible = false;
                    UpdatePasswordHint();
                };
                _user.Leave += (s, e) => BindLoginPassword();
                _remember.Click += (s, e) =>
                {
                    if (!_remember.Checked && _loginPasswords != null)
                    {
                        try { _loginPasswords.Forget(); _hasSavedPassword = false; }
                        catch (Win32Exception)
                        {
                            _remember.Checked = true;
                            _status.Text = "无法删除已保存的密码，请在 Windows 凭据管理器中移除对应的云栈登录凭据。";
                        }
                    }
                    UpdatePasswordHint();
                };
            }

            _ok = Ui.Button(mode == LoginMode.Unlock ? "解锁" : "登录", true);
            _ok.Dock = DockStyle.Fill;
            _ok.Margin = new Padding(0, 10, 0, 0);
            card.Controls.Add(_ok, 0, 9);
            _cancel = Ui.Button(initial ? "取消" : "退出云栈");
            _cancel.Anchor = AnchorStyles.None;
            _cancel.ForeColor = Ui.Muted;
            _cancel.FlatAppearance.BorderSize = 0;
            _cancel.Margin = new Padding(0, 8, 0, 0);
            card.Controls.Add(_cancel, 0, 10);
            _status = new Label { Dock = DockStyle.Fill, Height = 36, ForeColor = Ui.ErrorColor,
                AutoEllipsis = true, Margin = new Padding(0, 4, 0, 0) };
            card.Controls.Add(_status, 0, 11);

            CenterCard(host, card, initial ? 430 : 380);
            Controls.Add(content);
            Controls.Add(rail);

            _ok.Click += OnOk;
            _cancel.Click += (s, e) =>
            {
                _exitRequested = true;
                _password.Mask();
                DialogResult = DialogResult.Cancel;
                Close();
            };
            AcceptButton = _ok;
            CancelButton = mode == LoginMode.Login ? _cancel : null;
        }

        private static void CenterCard(Panel host, TableLayoutPanel card, int width)
        {
            var layout = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 3, RowCount = 3,
                BackColor = Color.Transparent };
            layout.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 50));
            layout.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, width));
            layout.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 50));
            layout.RowStyles.Add(new RowStyle(SizeType.Percent, 50));
            layout.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            layout.RowStyles.Add(new RowStyle(SizeType.Percent, 50));
            layout.Controls.Add(card, 1, 1);
            host.Controls.Add(layout);
        }

        private void BindLoginPassword()
        {
            if (_remember == null || _loginPasswords != null || string.IsNullOrWhiteSpace(_user.Text)) return;
            try
            {
                _loginPasswords = new LoginPasswordStore(_api?.BaseUrl ?? AppInfo.BundledGateUrl, _user.Text);
                _hasSavedPassword = _loginPasswords.HasPassword;
                if (_hasSavedPassword) _remember.Checked = true;
            }
            catch (Win32Exception) { _status.Text = "无法读取 Windows 凭据，请输入云栈密码登录。"; }
            catch (Exception ex) when (ex is InvalidOperationException || ex is ArgumentException) { _status.Text = ex.Message; }
            UpdatePasswordHint();
        }

        private void UpdatePasswordHint()
        {
            _passwordLabel.Text = _hasSavedPassword ? "云栈密码（留空使用已保存密码）" : "云栈密码";
            _pass.AccessibleDescription = _hasSavedPassword ? "已记住密码，可直接登录" : null;
        }

        protected override void OnShown(EventArgs e)
        {
            base.OnShown(e);
            BindLoginPassword();
            if (string.IsNullOrEmpty(_user.Text)) _user.Focus();
            else if (_hasSavedPassword) _ok.Focus();
            else _pass.Focus();
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            if (_mode == LoginMode.Login && !_ok.Enabled && !_exitRequested &&
                e.CloseReason == CloseReason.UserClosing && DialogResult != DialogResult.OK)
            {
                e.Cancel = true;
                return;
            }
            // 标题栏关闭与退出按钮等价：非 OK 使主窗口退出，不会返回未验证的工作区。
            if (_mode != LoginMode.Login && e.CloseReason == CloseReason.UserClosing &&
                !_exitRequested && DialogResult != DialogResult.OK)
            {
                _exitRequested = true;
                DialogResult = DialogResult.Cancel;
            }
            _password.Mask();
            base.OnFormClosing(e);
        }

        private async void OnOk(object sender, EventArgs e)
        {
            if (!_ok.Enabled) return;
            _password.Mask();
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
            BindLoginPassword();
            string password = _pass.Text;
            bool useSaved = password.Length == 0 && _hasSavedPassword && _remember?.Checked == true;
            if (useSaved)
            {
                try { password = _loginPasswords.ReadPassword(); }
                catch (Win32Exception) { password = null; }
                if (string.IsNullOrEmpty(password))
                {
                    _hasSavedPassword = false;
                    UpdatePasswordHint();
                    _status.Text = "无法读取已保存的密码，请重新输入。";
                    _pass.Focus();
                    return;
                }
            }
            if (string.IsNullOrWhiteSpace(_user.Text) || string.IsNullOrEmpty(password))
            {
                _status.Text = "请输入用户名和密码";
                return;
            }
            if (_api == null && !gateUrl.StartsWith("https://", StringComparison.OrdinalIgnoreCase) && _mode == LoginMode.Login)
            {
                if (!Ui.Confirm(this, "服务器地址不是 HTTPS，登录信息和 Windows 密码会以明文传输，只应在测试环境使用。\n\n仍要继续吗？"))
                    return;
            }

            TextBox focusAfterError = null;
            SetBusy(true);
            try
            {
                if (_api == null) _api = new ApiClient(gateUrl);
                string username = _user.Text.Trim();
                string code = _totp.Visible ? _totp.Text.Trim() : "";
                var result = await (_mode == LoginMode.Login
                    ? _api.LoginAsync(username, password, code)
                    : _api.ReauthenticateAsync(username, password, code));
                if (IsDisposed || _exitRequested) return;
                Result = result;
                if (_remember?.Checked == true && !useSaved)
                {
                    try { _loginPasswords.Save(password); }
                    catch (Win32Exception)
                    {
                        Ui.Error(this, "登录成功，但 Windows 未能保存本次密码。");
                    }
                }
                _settings.LastUsername = username;
                _settings.Save();
                _pass.Text = "";
                DialogResult = DialogResult.OK;
                Close();
            }
            catch (ApiException ex)
            {
                if (IsDisposed || _exitRequested) return;
                if (ex.Code == "totp_required")
                {
                    _totp.Visible = _totpLabel.Visible = true;
                    _status.Text = "这个账号开启了二次验证，请输入验证器 App 上的 6 位验证码";
                    focusAfterError = _totp;
                }
                else if (ex.Code == "totp_invalid")
                {
                    _status.Text = ex.Message;
                    _totp.SelectAll();
                    focusAfterError = _totp;
                }
                else
                {
                    if (useSaved && ex.Code == "invalid_credentials")
                    {
                        _hasSavedPassword = false;
                        UpdatePasswordHint();
                        _status.Text = "已保存的密码未通过验证，请输入当前密码。";
                    }
                    else _status.Text = ex.Message;
                    _pass.SelectAll();
                    focusAfterError = _pass;
                }
            }
            catch (Exception ex)
            {
                Log.Write("登录异常: " + ex);
                if (!IsDisposed && !_exitRequested) _status.Text = "登录失败：" + ex.Message;
            }
            finally
            {
                if (!IsDisposed && !_exitRequested)
                {
                    SetBusy(false);
                    focusAfterError?.Focus();
                }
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
            _password.Enabled = !busy;
            _user.Enabled = _totp.Enabled = !busy;
            if (_remember != null) _remember.Enabled = !busy;
            _ok.Text = busy ? "请稍候…" : (_mode == LoginMode.Unlock ? "解锁" : "登录");
            UseWaitCursor = busy;
        }
    }
}
