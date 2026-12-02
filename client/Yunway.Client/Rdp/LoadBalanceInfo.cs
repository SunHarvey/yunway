using System.Text;

namespace Yunway.Client.Rdp
{
    internal static class LoadBalanceInfo
    {
        /// <summary>
        /// 把云栈连接令牌编码成远程桌面控件 LoadBalanceInfo 属性需要的格式。
        ///
        /// 控件会把 BSTR 的原始字节直接写进 X.224 连接请求，所以要先把字符串按 UTF-8 编成字节，
        /// 再把这些字节"当作" UTF-16 重新解释成字符串传进去；长度为奇数时补一个空格，并以 \r\n 结尾。
        /// Gate 解析时会去掉补的空格。
        /// </summary>
        public static string Encode(string token)
        {
            var s = token;
            if (s.Length % 2 == 1) s += " ";
            s += "\r\n";
            var bytes = Encoding.UTF8.GetBytes(s);
            return Encoding.Unicode.GetString(bytes);
        }
    }

    /// <summary>拆分控制台里保存的 Windows 账号。</summary>
    internal static class WindowsAccount
    {
        /// <summary>
        /// "域\用户" 拆成域和用户名；"用户@域"（UPN）整个作为用户名、域留空；
        /// 只写了用户名（或写成 ".\用户"）时域为 "."，表示目标服务器上的本地账号。
        /// 网络级别身份验证（NLA）不接受"有用户名、没有域"的账号，会报"没有识别提供给安全包的凭证"（断开原因 519）。
        /// </summary>
        public static void Split(string full, out string domain, out string user)
        {
            full = (full ?? "").Trim();
            int i = full.IndexOf('\\');
            if (i >= 0)
            {
                domain = i == 0 ? "." : full.Substring(0, i);
                user = full.Substring(i + 1);
                return;
            }
            domain = full.IndexOf('@') > 0 ? "" : ".";
            user = full;
        }
    }
}
