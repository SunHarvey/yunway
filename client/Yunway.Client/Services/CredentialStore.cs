using System;
using System.Collections.Generic;
using System.IO;
using System.Runtime.Serialization;
using System.Security.Cryptography;
using System.Text;

namespace Yunway.Client.Services
{
    /// <summary>本机保存的一条 Windows 账号。</summary>
    [DataContract]
    public sealed class StoredCredential
    {
        [DataMember(Name = "credential_id")] public string CredentialId { get; set; }
        [DataMember(Name = "username")] public string Username { get; set; }
        [DataMember(Name = "password")] public string Password { get; set; }
        [DataMember(Name = "version")] public int Version { get; set; }
    }

    [DataContract]
    internal sealed class CredentialFile
    {
        [DataMember(Name = "items")] public Dictionary<string, StoredCredential> Items { get; set; }
    }

    /// <summary>
    /// 用 Windows DPAPI（当前 Windows 用户）加密保存控制台下发的 Windows 账号。
    /// 文件拷到其他电脑或换一个 Windows 用户都无法解密。
    /// 每个"Gate 地址 + 云栈用户"一个文件，切换账号不会串用。
    /// </summary>
    public sealed class CredentialStore
    {
        private readonly string _path;
        private readonly byte[] _entropy;
        private readonly object _lock = new object();
        private bool _revoked;
        private Dictionary<string, StoredCredential> _items = new Dictionary<string, StoredCredential>();

        public CredentialStore(string gateUrl, string userId)
        {
            string key = Hash(gateUrl.ToLowerInvariant() + "|" + userId);
            _path = Path.Combine(AppInfo.DataDir, "cred-" + key.Substring(0, 16) + ".dat");
            _entropy = Encoding.UTF8.GetBytes("Yunway-Client-v1|" + userId);
            Load();
        }

        private static string Hash(string s)
        {
            using (var sha = SHA256.Create())
            {
                var b = sha.ComputeHash(Encoding.UTF8.GetBytes(s));
                var sb = new StringBuilder();
                foreach (var x in b) sb.Append(x.ToString("x2"));
                return sb.ToString();
            }
        }

        private void Load()
        {
            lock (_lock)
            {
                _items = new Dictionary<string, StoredCredential>();
                if (!File.Exists(_path)) return;
                try
                {
                    var enc = File.ReadAllBytes(_path);
                    var plain = ProtectedData.Unprotect(enc, _entropy, DataProtectionScope.CurrentUser);
                    var f = Json.Deserialize<CredentialFile>(plain);
                    Array.Clear(plain, 0, plain.Length);
                    if (f != null && f.Items != null) _items = f.Items;
                }
                catch (Exception ex)
                {
                    // 解不开（比如换了 Windows 用户）就当作没有缓存，连接时会重新向 Gate 获取。
                    Log.Write("读取本机凭据失败，已忽略: " + ex.Message);
                    _items = new Dictionary<string, StoredCredential>();
                }
            }
        }

        private void SaveLocked()
        {
            var plain = Encoding.UTF8.GetBytes(Json.Serialize(new CredentialFile { Items = _items }));
            try
            {
                var enc = ProtectedData.Protect(plain, _entropy, DataProtectionScope.CurrentUser);
                var tmp = _path + ".tmp";
                File.WriteAllBytes(tmp, enc);
                if (File.Exists(_path)) File.Replace(tmp, _path, null);
                else File.Move(tmp, _path);
            }
            catch (Exception ex)
            {
                Log.Write("保存本机凭据失败: " + ex.Message);
            }
            finally
            {
                Array.Clear(plain, 0, plain.Length);
            }
        }

        public StoredCredential Get(string serverId)
        {
            lock (_lock)
            {
                StoredCredential c;
                return _items.TryGetValue(serverId, out c) ? c : null;
            }
        }

        public void Put(string serverId, StoredCredential cred)
        {
            lock (_lock)
            {
                if (_revoked) return;
                _items[serverId] = cred;
                SaveLocked();
            }
        }

        public void Remove(string serverId)
        {
            lock (_lock)
            {
                if (_items.Remove(serverId)) SaveLocked();
            }
        }

        /// <summary>只保留指定服务器的凭据（权限被收回的服务器，本机凭据一并删除）。</summary>
        public void RetainOnly(ICollection<string> serverIds)
        {
            lock (_lock)
            {
                var remove = new List<string>();
                foreach (var k in _items.Keys)
                    if (!serverIds.Contains(k)) remove.Add(k);
                if (remove.Count == 0) return;
                foreach (var k in remove) _items.Remove(k);
                SaveLocked();
            }
        }

        /// <summary>删除这个账号在本机保存的全部凭据（退出登录时调用）。</summary>
        public void Revoke()
        {
            lock (_lock)
            {
                _revoked = true;
                Clear();
            }
        }

        public void Clear()
        {
            lock (_lock)
            {
                _items.Clear();
                try { if (File.Exists(_path)) File.Delete(_path); } catch (Exception) { }
            }
        }
    }
}
