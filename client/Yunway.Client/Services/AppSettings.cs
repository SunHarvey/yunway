using System;
using System.IO;
using System.Reflection;
using System.Runtime.Serialization;
using System.Text;

namespace Yunway.Client.Services
{
    /// <summary>程序信息。</summary>
    public static class AppInfo
    {
        public static string BundledGateUrl
        {
            get
            {
                foreach (AssemblyMetadataAttribute item in typeof(AppInfo).Assembly.GetCustomAttributes(typeof(AssemblyMetadataAttribute), false))
                    if (item.Key == "YunwayGateUrl") return ApiClient.NormalizeBaseUrl(item.Value);
                throw new InvalidOperationException("安装包缺少网关地址，请联系管理员重新打包。");
            }
        }

        public static string Version
        {
            get
            {
                var attr = (AssemblyInformationalVersionAttribute)Attribute.GetCustomAttribute(
                    Assembly.GetExecutingAssembly(), typeof(AssemblyInformationalVersionAttribute));
                return attr != null ? attr.InformationalVersion : "0.0.0";
            }
        }

        /// <summary>数据目录：%APPDATA%\Yunway</summary>
        public static string DataDir
        {
            get
            {
                var dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "Yunway");
                Directory.CreateDirectory(dir);
                return dir;
            }
        }

        /// <summary>比较版本号（如 0.1.0 与 0.2.0），a 比 b 新时返回 true。</summary>
        public static bool IsNewer(string a, string b)
        {
            System.Version va, vb;
            if (!System.Version.TryParse(Pad(a), out va) || !System.Version.TryParse(Pad(b), out vb)) return false;
            return va > vb;
        }

        private static string Pad(string v)
        {
            v = (v ?? "").Trim().TrimStart('v', 'V');
            var parts = v.Split('.');
            if (parts.Length == 1) return v + ".0";
            return v;
        }
    }

    /// <summary>客户端设置，保存在 %APPDATA%\Yunway\settings.json（不含任何密码）。</summary>
    [DataContract]
    public sealed class AppSettings
    {
        [DataMember(Name = "sidebar_collapsed", EmitDefaultValue = false)] public bool SidebarCollapsed { get; set; }

        [DataMember(Name = "last_username")] public string LastUsername { get; set; }

        [DataMember(Name = "recent_owner", EmitDefaultValue = false)] public string RecentOwner { get; set; }
        [DataMember(Name = "recent_server", EmitDefaultValue = false)] public string RecentServer { get; set; }

        /// <summary>电脑无操作多少分钟后锁定云栈（0 表示不锁定）。</summary>
        [DataMember(Name = "idle_lock_minutes")] public int IdleLockMinutes { get; set; }

        /// <summary>后台标签页闲置多少分钟后自动断开（0 表示不断开）。Windows 上的桌面会保留，切回来自动重连。</summary>
        [DataMember(Name = "background_disconnect_minutes")] public int BackgroundDisconnectMinutes { get; set; }

        /// <summary>网络断开后是否自动重连。</summary>
        [DataMember(Name = "auto_reconnect")] public bool AutoReconnect { get; set; }

        /// <summary>是否关闭壁纸、动画等视觉效果以节省带宽。</summary>
        [DataMember(Name = "reduce_visual_effects")] public bool ReduceVisualEffects { get; set; }

        private static string FilePath { get { return Path.Combine(AppInfo.DataDir, "settings.json"); } }

        // 反序列化不会调用构造函数，旧版本设置文件里没有的字段在这里给默认值。
        [OnDeserializing]
        private void OnDeserializing(StreamingContext context)
        {
            IdleLockMinutes = 15;
            BackgroundDisconnectMinutes = 10;
            AutoReconnect = true;
            ReduceVisualEffects = true;
        }

        public static AppSettings Load()
        {
            try
            {
                if (File.Exists(FilePath))
                {
                    var s = Json.Deserialize<AppSettings>(File.ReadAllText(FilePath, Encoding.UTF8));
                    if (s != null) return s;
                }
            }
            catch (Exception ex)
            {
                Log.Write("读取设置失败: " + ex.Message);
            }
            return Defaults();
        }

        public static AppSettings Defaults()
        {
            return new AppSettings
            {
                LastUsername = "",
                IdleLockMinutes = 15,
                BackgroundDisconnectMinutes = 10,
                AutoReconnect = true,
                ReduceVisualEffects = true,
            };
        }

        public void Save()
        {
            try
            {
                File.WriteAllText(FilePath, Json.Serialize(this), Encoding.UTF8);
            }
            catch (Exception ex)
            {
                Log.Write("保存设置失败: " + ex.Message);
            }
        }
    }
}
