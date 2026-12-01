using System;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Text;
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
        public bool IsUnauthorized { get { return StatusCode == 401 && Code == "unauthorized"; } }
    }

    /// <summary>云栈·关接口的客户端。访问令牌只保存在内存里。</summary>
    public sealed class ApiClient : IDisposable
    {
        private readonly HttpClient _http;

        public string BaseUrl { get; private set; }
        public string AccessToken { get; private set; }
        public UserInfo User { get; private set; }

        /// <summary>任何接口返回"登录已失效"时触发。</summary>
        public event EventHandler Unauthorized;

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

        public async Task<LoginResponse> LoginAsync(string username, string password, string totpCode)
        {
            var resp = await SendAsync<LoginResponse>(HttpMethod.Post, "api/v1/login",
                new LoginRequest { Username = username, Password = password, TotpCode = totpCode ?? "" }, false)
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
        {
            return SendAsync<CredentialResponse>(HttpMethod.Get, "api/v1/servers/" + Uri.EscapeDataString(serverId) + "/credential", null, true);
        }

        public Task<ConnectResponse> ConnectAsync(string serverId)
        {
            return SendAsync<ConnectResponse>(HttpMethod.Post, "api/v1/servers/" + Uri.EscapeDataString(serverId) + "/connect", null, true);
        }

        public Task<PubkeyResponse> ReportPubkeyAsync(string serverId, string fingerprint)
        {
            return SendAsync<PubkeyResponse>(HttpMethod.Post, "api/v1/servers/" + Uri.EscapeDataString(serverId) + "/pubkey",
                new PubkeyRequest { Fingerprint = fingerprint }, true);
        }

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

        private async Task<T> SendAsync<T>(HttpMethod method, string path, object body, bool auth) where T : class
        {
            using (var req = new HttpRequestMessage(method, path))
            {
                if (auth)
                {
                    if (string.IsNullOrEmpty(AccessToken)) throw new ApiException(401, "unauthorized", "请先登录");
                    req.Headers.Authorization = new AuthenticationHeaderValue("Bearer", AccessToken);
                }
                if (body != null)
                {
                    string json = SerializeBody(body);
                    req.Content = new StringContent(json, Encoding.UTF8, "application/json");
                }
                HttpResponseMessage resp;
                try
                {
                    resp = await _http.SendAsync(req).ConfigureAwait(false);
                }
                catch (TaskCanceledException)
                {
                    throw new ApiException(0, "timeout", "连接服务器超时，请检查网络");
                }
                catch (HttpRequestException ex)
                {
                    var inner = ex.InnerException != null ? ex.InnerException.Message : ex.Message;
                    throw new ApiException(0, "network", "无法连接服务器：" + inner);
                }
                using (resp)
                {
                    var bytes = await resp.Content.ReadAsByteArrayAsync().ConfigureAwait(false);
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
                    if (ex2.IsUnauthorized && auth)
                    {
                        var h = Unauthorized;
                        if (h != null) h(this, EventArgs.Empty);
                    }
                    throw ex2;
                }
            }
        }

        private static string SerializeBody(object body)
        {
            if (body is LoginRequest) return Json.Serialize((LoginRequest)body);
            if (body is PubkeyRequest) return Json.Serialize((PubkeyRequest)body);
            throw new ArgumentException("不支持的请求类型");
        }

        public void Dispose()
        {
            _http.Dispose();
        }
    }
}
