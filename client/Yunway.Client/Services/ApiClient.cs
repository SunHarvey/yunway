using System;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Yunway.Client.Models;

namespace Yunway.Client.Services
{
    /// <summary>调用 Gate 接口失败时抛出的异常。</summary>
    public sealed class ApiException : Exception
    {
        public int StatusCode { get; private set; }
        public string Code { get; private set; }

        public ApiException(int statusCode, string code, string message) : base(message)
        {
            StatusCode = statusCode;
            Code = code;
        }

        /// <summary>登录已失效（需要重新登录）。</summary>
        public bool IsSessionReplaced => StatusCode == 401 && Code == "session_replaced";
        public bool RequiresFreshLogin => IsSessionReplaced || StatusCode == 401 && (Code == "session_revoked" || Code == "unauthorized");
        public bool IsUnauthorized => RequiresFreshLogin || StatusCode == 401 && Code == "session_expired";
    }

    /// <summary>云栈·关接口的客户端。访问令牌只保存在内存里。</summary>
    public sealed class ApiClient : IDisposable
    {
        private readonly HttpClient _http;

        public string BaseUrl { get; private set; }
        public string AccessToken { get; private set; }
        public UserInfo User { get; private set; }

        /// <summary>任何接口返回"登录已失效"时触发。</summary>
        public event Action<ApiException, string> Unauthorized;

        static ApiClient()
        {
            // 在系统默认协议的基础上确保启用 TLS 1.2（Gate 最低要求 TLS 1.2）。
            ServicePointManager.SecurityProtocol |= SecurityProtocolType.Tls12;
        }

        public ApiClient(string baseUrl)
        {
            BaseUrl = NormalizeBaseUrl(baseUrl);
            var handler = new HttpClientHandler { UseCookies = false, AllowAutoRedirect = false };
            _http = new HttpClient(handler)
            {
                BaseAddress = new Uri(BaseUrl + "/"),
                Timeout = TimeSpan.FromSeconds(20),
            };
            _http.DefaultRequestHeaders.UserAgent.ParseAdd("Yunway-Client/" + AppInfo.Version);
        }

        /// <summary>规范化 Gate 地址：没写协议时补 https://，去掉结尾的斜杠。</summary>
        public static string NormalizeBaseUrl(string url)
        {
            url = (url ?? "").Trim();
            if (url.Length == 0) throw new ArgumentException("请填写服务器地址");
            if (!url.StartsWith("http://", StringComparison.OrdinalIgnoreCase) &&
                !url.StartsWith("https://", StringComparison.OrdinalIgnoreCase))
            {
                url = "https://" + url;
            }
            Uri u;
            if (!Uri.TryCreate(url, UriKind.Absolute, out u)) throw new ArgumentException("服务器地址格式不正确");
            return u.GetLeftPart(UriPartial.Authority).TrimEnd('/');
        }

        public bool IsHttps { get { return BaseUrl.StartsWith("https://", StringComparison.OrdinalIgnoreCase); } }

        public Task<LoginResponse> LoginAsync(string username, string password, string totpCode)
            => AuthenticateAsync(username, password, totpCode, false);

        public Task<LoginResponse> ReauthenticateAsync(string username, string password, string totpCode)
            => AuthenticateAsync(username, password, totpCode, true);

        public Task CheckSessionAsync()
            => SendAsync<object>(HttpMethod.Get, "api/v1/session", null, true);

        private async Task<LoginResponse> AuthenticateAsync(string username, string password, string totpCode, bool existing)
        {
            var resp = await SendAsync<LoginResponse>(HttpMethod.Post, existing ? "api/v1/session/reauth" : "api/v1/login",
                new LoginRequest { Username = username, Password = password, TotpCode = totpCode ?? "" }, existing)
                .ConfigureAwait(false);
            AccessToken = resp.AccessToken;
            User = resp.User;
            return resp;
        }

        public Task<ServerListResponse> GetServersAsync()
        {
            return SendAsync<ServerListResponse>(HttpMethod.Get, "api/v1/servers", null, true);
        }

        public Task<CredentialResponse> GetCredentialAsync(string serverId)
            => GetCredentialAsync(serverId, CancellationToken.None);

        internal Task<CredentialResponse> GetCredentialAsync(string serverId, CancellationToken cancellationToken)
            => SendAsync<CredentialResponse>(HttpMethod.Get, "api/v1/servers/" + Uri.EscapeDataString(serverId) + "/credential", null, true, cancellationToken);

        public Task<ConnectResponse> ConnectAsync(string serverId)
            => ConnectAsync(serverId, CancellationToken.None);

        internal Task<ConnectResponse> ConnectAsync(string serverId, CancellationToken cancellationToken)
            => SendAsync<ConnectResponse>(HttpMethod.Post, "api/v1/servers/" + Uri.EscapeDataString(serverId) + "/connect", null, true, cancellationToken);

        public async Task LogoutAsync()
        {
            try
            {
                if (AccessToken != null)
                    await SendAsync<object>(HttpMethod.Post, "api/v1/logout", null, true).ConfigureAwait(false);
            }
            catch (Exception)
            {
                // 退出时网络错误可以忽略
            }
            AccessToken = null;
        }

        private async Task<T> SendAsync<T>(HttpMethod method, string path, object body, bool auth,
            CancellationToken cancellationToken = default(CancellationToken)) where T : class
        {
            cancellationToken.ThrowIfCancellationRequested();
            using (var req = new HttpRequestMessage(method, path))
            {
                string bearer = auth ? AccessToken : null;
                if (auth)
                {
                    if (string.IsNullOrEmpty(bearer)) throw new ApiException(401, "unauthorized", "请先登录");
                    req.Headers.Authorization = new AuthenticationHeaderValue("Bearer", bearer);
                }
                if (body != null)
                {
                    string json = SerializeBody(body);
                    req.Content = new StringContent(json, Encoding.UTF8, "application/json");
                }
                HttpResponseMessage resp;
                try
                {
                    resp = await _http.SendAsync(req, cancellationToken).ConfigureAwait(false);
                }
                catch (TaskCanceledException)
                {
                    cancellationToken.ThrowIfCancellationRequested();
                    throw new ApiException(0, "timeout", "连接服务器超时，请检查网络");
                }
                catch (HttpRequestException ex)
                {
                    cancellationToken.ThrowIfCancellationRequested();
                    // HttpClient wraps HTTPS certificate and protocol failures as request errors too.
                    for (Exception cause = ex; cause != null; cause = cause.InnerException)
                    {
                        var web = cause as WebException;
                        if (cause is System.Security.Authentication.AuthenticationException ||
                            (web != null && (web.Status == WebExceptionStatus.TrustFailure || web.Status == WebExceptionStatus.SecureChannelFailure)))
                            throw new ApiException(0, "https_tls_rejected", "Gate 的 HTTPS 证书或 TLS 验证失败，请联系管理员。");
                    }
                    var inner = ex.InnerException != null ? ex.InnerException.Message : ex.Message;
                    throw new ApiException(0, "network", "无法连接服务器：" + inner);
                }
                using (resp)
                {
                    var bytes = await resp.Content.ReadAsByteArrayAsync().ConfigureAwait(false);
                    cancellationToken.ThrowIfCancellationRequested();
                    int status = (int)resp.StatusCode;
                    if (status >= 200 && status < 300)
                    {
                        if (typeof(T) == typeof(object) || bytes.Length == 0) return null;
                        return Json.Deserialize<T>(bytes);
                    }
                    ApiErrorBody err = null;
                    try { err = Json.Deserialize<ApiErrorBody>(bytes); } catch (Exception) { }
                    var ex2 = new ApiException(status,
                        err != null && !string.IsNullOrEmpty(err.Error) ? err.Error : "http_" + status,
                        err != null && !string.IsNullOrEmpty(err.Message) ? err.Message : "服务器返回错误 " + status);
                    // 忽略用旧令牌发出、在本机重新验证成功后才返回的过期响应。
                    if (ex2.IsUnauthorized && auth && bearer == AccessToken) Unauthorized?.Invoke(ex2, bearer);
                    throw ex2;
                }
            }
        }

        private static string SerializeBody(object body)
        {
            if (body is LoginRequest) return Json.Serialize((LoginRequest)body);
            throw new ArgumentException("不支持的请求类型");
        }

        public void Dispose()
        {
            _http.Dispose();
        }
    }
}
