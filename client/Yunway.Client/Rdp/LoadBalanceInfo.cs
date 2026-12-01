using System.Security.Cryptography;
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

    internal static class PublicKeyFingerprint
    {
        /// <summary>计算服务器公钥的 SHA-256 指纹（64 位小写十六进制）。所有客户端用同样的方法计算，结果一致。</summary>
        public static string Compute(string publicKey)
        {
            var raw = Encoding.Unicode.GetBytes(publicKey ?? "");
            using (var sha = SHA256.Create())
            {
                var hash = sha.ComputeHash(raw);
                var sb = new StringBuilder(64);
                foreach (var b in hash) sb.Append(b.ToString("x2"));
                return sb.ToString();
            }
        }
    }
}
