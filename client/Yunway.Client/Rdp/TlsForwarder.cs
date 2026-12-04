using System;
using System.IO;
using System.Diagnostics;
using System.Net;
using System.Net.Security;
using System.Net.Sockets;
using System.Security.Authentication;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Yunway.Client.Services;

namespace Yunway.Client.Rdp
{
    /// <summary>
    /// 本机 TLS 转发：远程桌面控件连本机 127.0.0.1 上的一个随机端口，这里再用 TLS 把数据转到 Gate 的代理端口。
    ///
    /// Gate 的证书不按证书链校验，而是必须和 HTTPS 接口（领连接令牌时）给出的 SHA-256 指纹完全一致，
    /// 所以 Gate 用自签名证书也可以；令牌和远程桌面的握手在公网上都在这层验证过的加密里面。
    /// 每次连接新建一个，只转发一条连接，转发结束后自动关闭。
    /// </summary>
    public sealed class TlsForwarder : IDisposable
    {
        /// <summary>控件迟迟不来连接本机端口时，最多等这么久。</summary>
        private const int AcceptTimeoutMs = 30000;

        private readonly TcpClient _gate;
        private readonly SslStream _tls;
        private readonly TcpListener _listener;
        private TcpClient _local;
        private int _disposed;

        /// <summary>控件应该连接的本机端口（地址是 127.0.0.1）。</summary>
        public int LocalPort { get; private set; }

        /// <summary>转发时 Gate 一侧断开或出错的原因；为 null 表示是本机一侧（控件）先断开的。</summary>
        public string GateError { get; private set; }

        private TlsForwarder(TcpClient gate, SslStream tls, TcpListener listener)
        {
            _gate = gate;
            _tls = tls;
            _listener = listener;
            LocalPort = ((IPEndPoint)listener.LocalEndpoint).Port;
        }

        /// <summary>
        /// 连接 Gate 的代理端口并完成 TLS 握手（证书指纹必须等于 expectedSha256），然后在本机开一个端口等控件来连。
        /// 失败时抛出 TlsForwarderException。
        /// </summary>
        public static Task<TlsForwarder> StartAsync(string host, int port, string expectedSha256, int timeoutMs)
            => StartAsync(host, port, expectedSha256, timeoutMs, CancellationToken.None);

        internal static async Task<TlsForwarder> StartAsync(string host, int port, string expectedSha256, int timeoutMs,
            CancellationToken cancellationToken)
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (string.IsNullOrWhiteSpace(expectedSha256))
                throw new TlsForwarderException("Gate 没有提供代理端口的证书指纹，可能是 Gate 版本太旧，请联系管理员升级。", false, false, null, "gate_tls");

            var gate = new TcpClient { NoDelay = true };
            SslStream tls = null;
            string actual = null;
            string phase = "gate_tcp";
            // 旧版 .NET Framework 的 TCP/TLS API 没有取消参数，用关闭套接字结束连接。
            using (cancellationToken.Register(gate.Close))
            {
                try
                {
                    var timer = Stopwatch.StartNew();
                    var connect = gate.ConnectAsync(host, port);
                    if (await Task.WhenAny(connect, Task.Delay(timeoutMs, cancellationToken)).ConfigureAwait(false) != connect)
                        throw new TlsForwarderException("连接 Gate 代理端口 " + host + ":" + port + " 超时。", true, false, null, phase);
                    await connect.ConfigureAwait(false);
                    cancellationToken.ThrowIfCancellationRequested();
                    long connectMs = timer.ElapsedMilliseconds;
                    timer.Restart();

                    phase = "gate_tls";
                    tls = new SslStream(gate.GetStream(), false, (sender, cert, chain, errors) =>
                    {
                        actual = cert == null ? "" : Sha256Hex(cert.GetRawCertData());
                        return string.Equals(actual, expectedSha256.Trim(), StringComparison.OrdinalIgnoreCase);
                    });
                    var auth = AuthenticateAsync(tls, host);
                    if (await Task.WhenAny(auth, Task.Delay(timeoutMs, cancellationToken)).ConfigureAwait(false) != auth)
                        throw new TlsForwarderException("和 Gate 建立加密连接超时。", true, false, null, phase);
                    await auth.ConfigureAwait(false);
                    cancellationToken.ThrowIfCancellationRequested();
                    Log.Write("Gate 建连 TCP（含地址解析）" + connectMs + " ms，TLS 握手 " + timer.ElapsedMilliseconds + " ms");

                    var listener = new TcpListener(IPAddress.Loopback, 0);
                    listener.Start(1);
                    var f = new TlsForwarder(gate, tls, listener);
                    _ = Task.Run(() => f.RunAsync());
                    return f;
                }
                catch (Exception ex)
                {
                    if (tls != null) tls.Dispose();
                    gate.Close();
                    cancellationToken.ThrowIfCancellationRequested();
                    if (actual != null && !string.Equals(actual, expectedSha256.Trim(), StringComparison.OrdinalIgnoreCase))
                        throw new TlsForwarderException(
                            "Gate 代理端口出示的证书和 Gate 接口给出的不一致，可能有人在网络中间拦截，已停止连接。\n" +
                            "请换一个网络再试；如果一直这样，请联系管理员。", false, true, ex, phase);
                    if (ex is TlsForwarderException) throw;
                    for (Exception cause = ex; cause != null; cause = cause.InnerException)
                        if (cause is AuthenticationException)
                            throw new TlsForwarderException("和 Gate 建立加密连接失败：" + ex.Message, false, false, ex, phase);
                    if (ex is SocketException || ex is IOException || ex is ObjectDisposedException)
                        throw new TlsForwarderException((phase == "gate_tcp" ? "连不上 Gate 的代理端口 " + host + ":" + port : "和 Gate 建立加密连接时网络中断") + "（" + ex.Message + "）", true, false, ex, phase);
                    throw;
                }
            }
        }

        /// <summary>
        /// 协议版本交给系统选择（SslProtocols.None）。入口程序没有声明面向 .NET Framework 4.7 及以上时（例如用 csc 直接编译的测试程序）
        /// 框架按旧行为不接受 None，这时明确指定 TLS 1.2。参数检查发生在任何网络读写之前，所以可以在同一个流上重试。
        /// </summary>
        private static async Task AuthenticateAsync(SslStream tls, string host)
        {
            bool fallback = false;
            try
            {
                await tls.AuthenticateAsClientAsync(host, null, SslProtocols.None, false).ConfigureAwait(false);
            }
            catch (ArgumentException)
            {
                fallback = true;
            }
            if (fallback)
                await tls.AuthenticateAsClientAsync(host, null, SslProtocols.Tls12, false).ConfigureAwait(false);
        }

        private async Task RunAsync()
        {
            try
            {
                var accept = _listener.AcceptTcpClientAsync();
                if (await Task.WhenAny(accept, Task.Delay(AcceptTimeoutMs)).ConfigureAwait(false) != accept)
                {
                    GateError = "远程桌面控件没有连接本机转发端口";
                    return;
                }
                _local = await accept.ConfigureAwait(false);
                _local.NoDelay = true;
                _listener.Stop(); // 只转发这一条连接
                var local = _local.GetStream();
                var up = PumpAsync(local, _tls, false);
                var down = PumpAsync(_tls, local, true);
                await Task.WhenAny(up, down).ConfigureAwait(false);
            }
            catch (Exception ex)
            {
                if (Volatile.Read(ref _disposed) == 0 && GateError == null) GateError = ex.Message;
            }
            finally
            {
                Dispose();
            }
        }

        private async Task PumpAsync(Stream from, Stream to, bool fromGate)
        {
            var buf = new byte[64 * 1024];
            try
            {
                while (true)
                {
                    int n = await from.ReadAsync(buf, 0, buf.Length).ConfigureAwait(false);
                    if (n <= 0)
                    {
                        if (fromGate && GateError == null) GateError = "Gate 断开了连接";
                        return;
                    }
                    await to.WriteAsync(buf, 0, n).ConfigureAwait(false);
                }
            }
            catch (Exception ex)
            {
                if (Volatile.Read(ref _disposed) == 0 && GateError == null)
                    GateError = (fromGate ? "读取 Gate 数据失败：" : "发送到 Gate 失败：") + ex.Message;
            }
        }

        /// <summary>证书 DER 的 SHA-256（64 位小写十六进制），和 Gate 计算代理证书指纹的方法一致。</summary>
        public static string Sha256Hex(byte[] data)
        {
            using (var sha = SHA256.Create())
            {
                var hash = sha.ComputeHash(data);
                var sb = new StringBuilder(64);
                foreach (var b in hash) sb.Append(b.ToString("x2"));
                return sb.ToString();
            }
        }

        public void Dispose()
        {
            if (Interlocked.Exchange(ref _disposed, 1) != 0) return;
            try { _listener.Stop(); } catch (Exception) { }
            try { if (_local != null) _local.Close(); } catch (Exception) { }
            try { _tls.Dispose(); } catch (Exception) { }
            try { _gate.Close(); } catch (Exception) { }
        }
    }

    /// <summary>本机 TLS 转发建立失败。</summary>
    public sealed class TlsForwarderException : Exception
    {
        public TlsForwarderException(string message, bool networkError, bool certificateRejected, Exception inner, string phase)
            : base(message, inner)
        {
            NetworkError = networkError;
            CertificateRejected = certificateRejected;
            Phase = phase;
        }

        /// <summary>网络问题（连不上、超时），可以稍后重试。</summary>
        public bool NetworkError { get; private set; }

        /// <summary>Gate 的证书指纹不对：可能被人拦截，不应自动重试。</summary>
        public bool CertificateRejected { get; private set; }
        public string Phase { get; private set; }
    }
}
