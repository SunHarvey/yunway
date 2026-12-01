using System;
using System.IO;
using System.Text;

namespace Yunway.Client.Services
{
    /// <summary>简单的本地日志：%APPDATA%\Yunway\logs\yyyy-MM-dd.log。不记录任何密码。</summary>
    public static class Log
    {
        private static readonly object Lock = new object();

        public static void Write(string message)
        {
            try
            {
                var dir = Path.Combine(AppInfo.DataDir, "logs");
                Directory.CreateDirectory(dir);
                var line = DateTime.Now.ToString("HH:mm:ss.fff") + "  " + message + Environment.NewLine;
                lock (Lock)
                {
                    File.AppendAllText(Path.Combine(dir, DateTime.Now.ToString("yyyy-MM-dd") + ".log"), line, Encoding.UTF8);
                }
            }
            catch (Exception)
            {
                // 写日志失败不影响使用
            }
        }

        /// <summary>删除 30 天前的日志。</summary>
        public static void Prune()
        {
            try
            {
                var dir = Path.Combine(AppInfo.DataDir, "logs");
                if (!Directory.Exists(dir)) return;
                foreach (var f in Directory.GetFiles(dir, "*.log"))
                {
                    if (File.GetLastWriteTime(f) < DateTime.Now.AddDays(-30)) File.Delete(f);
                }
            }
            catch (Exception) { }
        }
    }
}
