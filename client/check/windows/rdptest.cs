// 在 Windows 上用客户端真实的 RdpTab（真实远程桌面控件）经 Gate 发起一次连接，不需要真正的 Windows 目标：
// Gate 后面接的是 yunway-gate sniff，它打印收到的第一个包然后断开。
// 由 rdp-token-test.ps1 编译和调用。用法: rdptest.exe <gate_url> <用户名> <密码>
using System;
using System.Windows.Forms;
using Yunway.Client.Rdp;
using Yunway.Client.Services;

internal static class RdpTest
{
    [STAThread]
    private static int Main(string[] args)
    {
        var api = new ApiClient(args[0]);
        api.LoginAsync(args[1], args[2], "").GetAwaiter().GetResult();
        Console.WriteLine("登录成功: " + api.User.Username);
        var store = new CredentialStore(api.BaseUrl, api.User.Id);
        var sync = new SyncService(api, store);
        var list = sync.RefreshAsync().GetAwaiter().GetResult();
        var srv = list[0];
        Console.WriteLine("服务器: " + srv.Name + "，公钥策略 " + sync.PubkeyPolicy);

        int exit = 1;
        var form = new Form { Width = 1280, Height = 800, ShowInTaskbar = false, Text = "rdptest" };
        var tab = new RdpTab(srv, api, sync, AppSettings.Defaults());
        form.Controls.Add(tab);
        tab.StateChanged += (s, e) =>
        {
            Console.WriteLine("状态: " + tab.State + " | " + (tab.StatusText ?? "").Replace("\n", " "));
            if (tab.State == RdpState.Error || tab.State == RdpState.Disconnected || tab.State == RdpState.Connected)
            {
                exit = 0;
                var t = new Timer { Interval = 500 };
                t.Tick += (s2, e2) => { t.Stop(); form.Close(); };
                t.Start();
            }
        };
        form.Shown += async (s, e) =>
        {
            try { await tab.ConnectAsync(); }
            catch (Exception ex) { Console.WriteLine("ConnectAsync 异常: " + ex); form.Close(); }
        };
        var timeout = new Timer { Interval = 45000 };
        timeout.Tick += (s, e) => { timeout.Stop(); Console.WriteLine("超时（45 秒没有结果）"); form.Close(); };
        timeout.Start();
        Application.ThreadException += (s, e) => Console.WriteLine("界面线程异常: " + e.Exception);
        Application.Run(form);
        store.Clear();
        return exit;
    }
}
