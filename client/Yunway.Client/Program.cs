using System;
using System.Threading;
using System.Windows.Forms;
using Yunway.Client.Forms;
using Yunway.Client.Services;

namespace Yunway.Client
{
    internal static class Program
    {
        [STAThread]
        private static void Main()
        {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            Application.ThreadException += OnThreadException;
            AppDomain.CurrentDomain.UnhandledException += (s, e) => Log.Write("未处理的异常: " + e.ExceptionObject);
            Log.Prune();
            Log.Write("云栈启动，版本 " + AppInfo.Version);

            var settings = AppSettings.Load();
            string notice = null;
            while (true)
            {
                ApiClient api;
                using (var login = new LoginForm(settings))
                {
                    login.ShowNotice(notice);
                    if (login.ShowDialog() != DialogResult.OK) return;
                    api = login.Api;
                }
                using (api)
                using (var main = new MainForm(api, settings))
                {
                    Application.Run(main);
                    notice = main.LoginNotice;
                    if (notice == null) return;
                }
            }
        }

        private static void OnThreadException(object sender, ThreadExceptionEventArgs e)
        {
            Log.Write("界面线程异常: " + e.Exception);
            MessageBox.Show("发生了意外错误：" + e.Exception.Message + "\n\n详细信息已写入日志（关于 → 打开日志目录）。",
                "云栈", MessageBoxButtons.OK, MessageBoxIcon.Error);
        }
    }
}
