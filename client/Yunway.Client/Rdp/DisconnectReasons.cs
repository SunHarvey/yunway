namespace Yunway.Client.Rdp
{
    /// <summary>远程桌面控件 OnDisconnected 事件的断开原因码（见微软文档 IMsTscAxEvents::OnDisconnected）。</summary>
    internal static class DisconnectReasons
    {
        public const int NoInfo = 0;
        public const int LocalNotError = 1;   // 本地主动断开
        public const int RemoteByUser = 2;    // 用户在远程注销或断开
        public const int ByServer = 3;        // 服务器（管理员）断开

        public const int SocketConnectFailed = 516;  // 0x204
        public const int ConnectionTimedOut = 264;   // 0x108
        public const int SocketClosed = 2308;        // 0x904 网络连接被关闭
        public const int SocketRecvFailed = 1028;    // 0x404
        public const int SendFailed = 772;           // 0x304
        public const int TimeoutOccurred = 1796;     // 0x704

        public const int CredentialsNotRecognized = 519; // 0x207 NLA 不接受这个账号（例如只有用户名、没有域）
        public const int LogonFailure = 2055;        // 0x807 用户名或密码错误
        public const int NoSuchUser = 2567;          // 0xA07
        public const int AccountDisabled = 2823;     // 0xB07
        public const int AccountRestriction = 3079;  // 0xC07
        public const int AccountLockedOut = 3335;    // 0xD07 账户被锁定
        public const int AccountExpired = 3591;      // 0xE07
        public const int PasswordExpired = 3847;     // 0xF07
        public const int PasswordMustChange = 4615;  // 0x1207

        public const int DelegationPolicy = 5639;    // 0x1607 凭据委派策略不允许
        public const int PolicyNtlmOnly = 5895;      // 0x1707 只有 NTLM 时不允许委派凭据
        public const int FreshCredRequired = 8455;   // 0x2107 服务器要求重新输入凭据

        /// <summary>是不是网络类的意外断开（会话建立后才发生时可以自动重连）。</summary>
        public static bool IsNetworkError(int reason)
        {
            switch (reason)
            {
                case SocketClosed:
                case SocketRecvFailed:
                case SendFailed:
                case ConnectionTimedOut:
                case TimeoutOccurred:
                case SocketConnectFailed:
                    return true;
                default:
                    return false;
            }
        }

        /// <summary>给常见原因一个更容易理解的中文说明；返回 null 时使用控件自带的描述。</summary>
        public static string Friendly(int reason)
        {
            switch (reason)
            {
                case LogonFailure: return "Windows 用户名或密码错误。已经重新同步过一次账号仍然失败，请联系管理员检查控制台里保存的账号。";
                case NoSuchUser: return "Windows 上不存在这个用户，请联系管理员检查账号设置。";
                case AccountDisabled: return "Windows 账号已被禁用，请联系管理员。";
                case AccountLockedOut: return "Windows 账号已被锁定（密码错误次数过多），请稍后再试或联系管理员解锁。";
                case AccountExpired: return "Windows 账号已过期，请联系管理员。";
                case PasswordExpired:
                case PasswordMustChange: return "Windows 账号的密码已过期或需要修改，请联系管理员在控制台更新密码。";
                case DelegationPolicy:
                case PolicyNtlmOnly:
                case FreshCredRequired:
                    return "本机的凭据委派策略不允许自动填写密码。请让管理员在这台电脑上导入 tools\\allow-credential-delegation.reg（只放行云栈的本机转发端口 127.0.0.1）。";
                case CredentialsNotRecognized:
                    return "Windows 不接受这个账号的格式（身份验证错误）。请联系管理员在控制台把账号写成\"计算机名\\用户名\"（本地账号）或\"域名\\用户名\"（域账号）。";
                case SocketConnectFailed: return "无法连接云栈代理，请检查网络，或联系管理员确认代理端口已开放。";
                default: return null;
            }
        }
    }
}
