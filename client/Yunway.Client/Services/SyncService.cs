using System;
using System.Collections.Generic;
using System.Threading.Tasks;
using Yunway.Client.Models;

namespace Yunway.Client.Services
{
    /// <summary>
    /// 同步服务器列表和 Windows 账号：
    ///  - 列表里的密码版本号或凭据 ID 变了，删除本机旧密码，下次连接时重新获取；
    ///  - 权限被收回的服务器，删除本机保存的密码；
    ///  - 连接时优先使用本机保存的密码，没有时向 Gate 获取并保存。
    /// </summary>
    public sealed class SyncService
    {
        private readonly ApiClient _api;
        private readonly CredentialStore _store;
        private readonly object _lock = new object();
        private Dictionary<string, ServerItem> _servers = new Dictionary<string, ServerItem>();

        public SyncService(ApiClient api, CredentialStore store)
        {
            _api = api;
            _store = store;
        }

        public string PubkeyPolicy { get; private set; }
        public VersionInfo ClientVersion { get; private set; }
        public DateTime LastSync { get; private set; }

        public async Task<List<ServerItem>> RefreshAsync()
        {
            var resp = await _api.GetServersAsync().ConfigureAwait(false);
            var list = resp.Servers ?? new List<ServerItem>();
            var map = new Dictionary<string, ServerItem>();
            var keep = new HashSet<string>();
            foreach (var s in list)
            {
                map[s.Id] = s;
                if (!s.HasCredential) continue;
                var local = _store.Get(s.Id);
                if (local != null && (local.Version != s.CredentialVersion || local.CredentialId != s.CredentialId))
                    continue; // 版本变了，不保留
                keep.Add(s.Id);
            }
            _store.RetainOnly(keep);
            lock (_lock)
            {
                _servers = map;
            }
            PubkeyPolicy = resp.PubkeyPolicy;
            ClientVersion = resp.Client;
            LastSync = DateTime.Now;
            return list;
        }

        /// <summary>取服务器的最新信息（例如刚记录的公钥指纹）。</summary>
        public ServerItem Find(string serverId)
        {
            lock (_lock)
            {
                ServerItem s;
                return _servers.TryGetValue(serverId, out s) ? s : null;
            }
        }

        /// <summary>更新本地记录的服务器公钥指纹（首次连接记录后调用）。</summary>
        public void SetFingerprint(string serverId, string fingerprint)
        {
            lock (_lock)
            {
                ServerItem s;
                if (_servers.TryGetValue(serverId, out s)) s.PubkeyFingerprint = fingerprint;
            }
        }

        /// <summary>取连接用的 Windows 账号。forceRefresh 为 true 时忽略本机缓存（例如密码错误后重试）。</summary>
        public async Task<StoredCredential> GetCredentialAsync(string serverId, bool forceRefresh)
        {
            if (!forceRefresh)
            {
                var local = _store.Get(serverId);
                if (local != null) return local;
            }
            var r = await _api.GetCredentialAsync(serverId).ConfigureAwait(false);
            var c = new StoredCredential
            {
                CredentialId = r.CredentialId,
                Username = r.Username,
                Password = r.Password,
                Version = r.Version,
            };
            _store.Put(serverId, c);
            return c;
        }

        public void ForgetCredential(string serverId)
        {
            _store.Remove(serverId);
        }
    }
}
