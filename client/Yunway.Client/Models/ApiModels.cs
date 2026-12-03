using System.Collections.Generic;
using System.Runtime.Serialization;

// 与云栈·关（Gate）接口对应的数据结构。字段名与 Gate 返回的 JSON 一致。
// 时间字段一律用字符串接收，避免 .NET Framework 解析 Go 的纳秒精度时间出错。
namespace Yunway.Client.Models
{
    [DataContract]
    public sealed class LoginRequest
    {
        [DataMember(Name = "username")] public string Username { get; set; }
        [DataMember(Name = "password")] public string Password { get; set; }
        [DataMember(Name = "totp_code")] public string TotpCode { get; set; }
    }

    [DataContract]
    public sealed class UserInfo
    {
        [DataMember(Name = "id")] public string Id { get; set; }
        [DataMember(Name = "username")] public string Username { get; set; }
        [DataMember(Name = "display_name")] public string DisplayName { get; set; }
        [DataMember(Name = "totp_enabled")] public bool TotpEnabled { get; set; }
    }

    [DataContract]
    public sealed class LoginResponse
    {
        [DataMember(Name = "access_token")] public string AccessToken { get; set; }
        [DataMember(Name = "expires_at")] public string ExpiresAt { get; set; }
        [DataMember(Name = "user")] public UserInfo User { get; set; }
    }

    [DataContract]
    public sealed class ApiErrorBody
    {
        [DataMember(Name = "error")] public string Error { get; set; }
        [DataMember(Name = "message")] public string Message { get; set; }
    }

    [DataContract]
    public sealed class VersionInfo
    {
        [DataMember(Name = "latest_version")] public string LatestVersion { get; set; }
        [DataMember(Name = "download_url")] public string DownloadUrl { get; set; }
    }

    [DataContract]
    public sealed class ServerItem
    {
        [DataMember(Name = "id")] public string Id { get; set; }
        [DataMember(Name = "name")] public string Name { get; set; }
        [DataMember(Name = "host")] public string Host { get; set; }
        [DataMember(Name = "group")] public string Group { get; set; }
        [DataMember(Name = "other_connected_users")] public string[] OtherConnectedUsers { get; set; }
        [DataMember(Name = "description")] public string Description { get; set; }
        [DataMember(Name = "has_credential")] public bool HasCredential { get; set; }
        [DataMember(Name = "credential_version")] public int CredentialVersion { get; set; }
        [DataMember(Name = "credential_id")] public string CredentialId { get; set; }

        public override string ToString() { return Name; }
    }

    [DataContract]
    public sealed class ServerListResponse
    {
        [DataMember(Name = "servers")] public List<ServerItem> Servers { get; set; }
        [DataMember(Name = "client")] public VersionInfo Client { get; set; }
    }

    [DataContract]
    public sealed class CredentialResponse
    {
        [DataMember(Name = "credential_id")] public string CredentialId { get; set; }
        [DataMember(Name = "username")] public string Username { get; set; }
        [DataMember(Name = "password")] public string Password { get; set; }
        [DataMember(Name = "version")] public int Version { get; set; }
    }

    [DataContract]
    public sealed class ConnectResponse
    {
        [DataMember(Name = "host")] public string Host { get; set; }
        [DataMember(Name = "port")] public int Port { get; set; }
        [DataMember(Name = "token")] public string Token { get; set; }
        [DataMember(Name = "expires_in")] public int ExpiresIn { get; set; }
        // 代理端口外层 TLS 证书的 SHA-256 指纹，本机转发只接受这张证书（见 Rdp/TlsForwarder.cs）。
        [DataMember(Name = "tls_sha256")] public string TlsSha256 { get; set; }
    }
}
