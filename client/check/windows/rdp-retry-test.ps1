param([Parameter(Mandatory=$true)][string]$Exe,[string[]]$Cases=@('network','recover','cancel','terminal','takeover','forbidden','pin','disabled','api_cert','budget_wait','budget_https'))
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing,System.Net.Http
Add-Type -ReferencedAssemblies System.Net.Http -TypeDefinition @'
using System;
using System.Net;
using System.Net.Http;
using System.Net.Security;
using System.Net.Sockets;
using System.Security.Authentication;
using System.Security.Cryptography.X509Certificates;
using System.Threading;
using System.Threading.Tasks;
public class RetryHttpFixture : HttpMessageHandler {
    public int Attempts, Port, TlsPort;
    public volatile bool RequestCancelled;
    async Task<HttpResponseMessage> Stall(CancellationToken ct) {
        try { await Task.Delay(12000, ct).ConfigureAwait(false); }
        catch (OperationCanceledException) { RequestCancelled = true; throw; }
        return await Reply(503, "{}").ConfigureAwait(false);
    }
    public string Pin;
    public volatile bool TlsSucceeded;
    public async Task ServeTls(TcpListener listener, X509Certificate2 cert, CancellationToken ct) {
        using (var tcp = await listener.AcceptTcpClientAsync().ConfigureAwait(false))
        using (var tls = new SslStream(tcp.GetStream())) {
            await tls.AuthenticateAsServerAsync(cert, false, SslProtocols.Tls12, false).ConfigureAwait(false);
            TlsSucceeded = true;
            await Task.Delay(Timeout.Infinite, ct).ConfigureAwait(false);
        }
    }
    public string Mode;
    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage req, CancellationToken ct) {
        if (req.RequestUri.AbsolutePath.EndsWith("/credential"))
            return Reply(200, "{\"credential_id\":\"fixture\",\"username\":\"fixture\",\"version\":1}");
        if (!req.RequestUri.AbsolutePath.EndsWith("/connect")) throw new System.InvalidOperationException("Unexpected request");
        ++Attempts;
        if (Mode == "budget_https") return Stall(ct);
        if (Mode == "budget_wait") return Reply(503, "{}");
        if (Mode == "api_cert") throw new HttpRequestException("fixture trust failure", new WebException("fixture", WebExceptionStatus.TrustFailure));
        if (Mode == "takeover" || (Mode == "terminal" && Attempts > 1))
            return Reply(401, "{\"error\":\"session_replaced\",\"message\":\"fixture takeover\"}");
        if (Mode == "forbidden") return Reply(404, "{\"error\":\"not_found\"}");
        if (Mode == "pin" || (Mode == "recover" && Attempts > 1))
            return Reply(200, "{\"host\":\"127.0.0.1\",\"tls_sha256\":\"" + (Mode == "pin" ? new string('a',64) : Pin) + "\",\"port\":" + TlsPort + "}");
        return Reply(200, "{\"host\":\"127.0.0.1\",\"tls_sha256\":\"" + new string('a',64) + "\",\"port\":" + Port + "}");
    }
    static Task<HttpResponseMessage> Reply(int status, string body) {
        return Task.FromResult(new HttpResponseMessage((HttpStatusCode)status) { Content = new StringContent(body) });
    }
}
'@
[Windows.Forms.Application]::EnableVisualStyles()
$assembly=[Reflection.Assembly]::LoadFrom((Resolve-Path -LiteralPath $Exe).Path)
$private=[Reflection.BindingFlags]'NonPublic,Instance'
function Assert($ok,$message) { if(!$ok){throw $message} }
function Pump([int]$ms) {
    $clock=[Diagnostics.Stopwatch]::StartNew()
    while($clock.ElapsedMilliseconds -lt $ms){ [Windows.Forms.Application]::DoEvents(); Start-Sleep -Milliseconds 20 }
}
foreach($mode in $Cases) {
    $port=New-Object Net.Sockets.Socket([Net.Sockets.AddressFamily]::InterNetwork,[Net.Sockets.SocketType]::Stream,[Net.Sockets.ProtocolType]::Tcp)
    $port.Bind((New-Object Net.IPEndPoint([Net.IPAddress]::Loopback,0))) # bound but not listening: deterministic TCP refusal
    $handler=New-Object RetryHttpFixture
    $handler.Port=$port.LocalEndPoint.Port; $handler.Mode=$mode
    $http=New-Object Net.Http.HttpClient($handler)
    $url='http://127.0.0.1'; $http.BaseAddress=$url
    $api=[Activator]::CreateInstance($assembly.GetType('Yunway.Client.Services.ApiClient'),@($url))
    $field=$api.GetType().GetField('_http',$private); $field.GetValue($api).Dispose(); $field.SetValue($api,$http)
    $api.GetType().GetProperty('AccessToken').GetSetMethod($true).Invoke($api,@('fixture'))
    $store=[Activator]::CreateInstance($assembly.GetType('Yunway.Client.Services.CredentialStore'),@($url,[Guid]::NewGuid().ToString()))
    $sync=[Activator]::CreateInstance($assembly.GetType('Yunway.Client.Services.SyncService'),@($api,$store))
    $settings=$assembly.GetType('Yunway.Client.Services.AppSettings').GetMethod('Defaults').Invoke($null,@())
    if($mode -eq 'disabled'){$settings.AutoReconnect=$false}
    $server=[Activator]::CreateInstance($assembly.GetType('Yunway.Client.Models.ServerItem'))
    $server.Id='fixture'; $server.Name='retry-fixture'
    $tab=$assembly.GetType('Yunway.Client.Rdp.RdpTab').GetConstructors()[0].Invoke([object[]]@($server,$api,$sync,$settings))
    $listener=$null; $cert=$null; $rsa=$null; $cts=$null; $tlsTask=$null
    try {
        if($mode -in 'pin','recover') {
            $rsa=[Security.Cryptography.RSA]::Create(2048)
            $request=[Security.Cryptography.X509Certificates.CertificateRequest]::new('CN=localhost',$rsa,[Security.Cryptography.HashAlgorithmName]::SHA256,[Security.Cryptography.RSASignaturePadding]::Pkcs1)
            $ephemeral=$request.CreateSelfSigned([DateTimeOffset]::Now.AddDays(-1),[DateTimeOffset]::Now.AddDays(1))
            try {
                # Schannel in .NET Framework can require a key imported into the Windows key store.
                $blob=$ephemeral.Export([Security.Cryptography.X509Certificates.X509ContentType]::Pfx)
                try { $cert=[Security.Cryptography.X509Certificates.X509Certificate2]::new($blob,'',[Security.Cryptography.X509Certificates.X509KeyStorageFlags]::DefaultKeySet) }
                finally { [Array]::Clear($blob,0,$blob.Length) }
            } finally { $ephemeral.Dispose() }
            $digest=[Security.Cryptography.SHA256]::Create()
            try { $handler.Pin=[BitConverter]::ToString($digest.ComputeHash($cert.RawData)).Replace('-','') } finally { $digest.Dispose() }
            $listener=[Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0); $listener.Start()
            $handler.TlsPort=$listener.LocalEndpoint.Port
            $cts=[Threading.CancellationTokenSource]::new()
            $tlsTask=$handler.ServeTls($listener,$cert,$cts.Token)
        }
        if($mode -like 'budget_*'){
            $budget=$tab.GetType().GetField('_initialConnectBudget',$private)
            if($budget){$budget.SetValue($tab,[TimeSpan]::FromMilliseconds(450))}
        }
        $task=$tab.ConnectAsync()
        if($mode -like 'budget_*'){
            Pump 2400
            Assert ($tab.State -eq 'Error' -and $tab.StatusText -match '总时限' -and $handler.Attempts -eq 1) "${mode}: total deadline must terminate the chain without new requests"
            if($mode -eq 'budget_https'){Assert ($task.IsCompleted -and $handler.RequestCancelled) 'In-flight HTTPS request was not cancelled by total deadline'}
            Write-Host "PASS ${mode}: deadline enforced"
            continue
        }
        $timer=[Diagnostics.Stopwatch]::StartNew()
        while(!$task.IsCompleted -and $timer.ElapsedMilliseconds -lt 4000){Pump 30}
        Assert $task.IsCompleted "${mode}: initial attempt did not finish"
        $task.GetAwaiter().GetResult()
        if($mode -in 'network','recover','cancel','terminal') {
            Assert ($tab.State -eq 'Connecting' -and $handler.Attempts -eq 1 -and $tab.StatusText -match '1/5') "${mode}: first transient connect failure should schedule retry 1/5 (state=$($tab.State), attempts=$($handler.Attempts), text=$($tab.StatusText))"
            if($mode -eq 'cancel'){
                $button=$tab.GetType().GetField('_connectButton',$private).GetValue($tab)
                Assert ($button.Visible -and $button.Text -eq '取消连接') 'Cancel button unavailable while waiting'
                $button.PerformClick(); Pump 2400
                Assert ($tab.State -eq 'Disconnected' -and $handler.Attempts -eq 1) 'Cancelled retry requested a new connection'
            } elseif($mode -eq 'terminal') {
                Pump 4400
                Assert ($tab.State -eq 'Error' -and $handler.Attempts -eq 2) 'Takeover on retry must not schedule another attempt'
            } elseif($mode -eq 'recover') {
                $clock=[Diagnostics.Stopwatch]::StartNew()
                while(!$handler.TlsSucceeded -and $clock.ElapsedMilliseconds -lt 6500){Pump 30}
                if($tlsTask.IsFaulted){throw $tlsTask.Exception.GetBaseException()}
                Assert ($handler.TlsSucceeded -and $handler.Attempts -eq 2) 'Retry did not establish TLS with renewed authorization'
            } else {
                $clock=[Diagnostics.Stopwatch]::StartNew()
                while($tab.State -ne 'Error' -and $clock.ElapsedMilliseconds -lt 90000){Pump 30}
                Assert ($tab.State -eq 'Error' -and $handler.Attempts -eq 6) 'Retry budget should request exactly five fresh connect authorizations'
            }
        } else {
            Pump 2300
            Assert ($tab.State -eq 'Error' -and $handler.Attempts -eq 1) "${mode}: permanent error or disabled reconnect should never retry"
        }
        if($mode -eq 'pin'){Assert ($tab.StatusText -match '证书指纹|证书.*不一致') 'Expected certificate pin rejection'}
        Write-Host "PASS ${mode}: connect requests=$($handler.Attempts), final state=$($tab.State)"
    } finally {
        $tab.Dispose(); $api.Dispose(); $port.Dispose()
        if($cts){$cts.Cancel()}; if($listener){$listener.Stop()}
        if($tlsTask){try{[void]$tlsTask.Wait(1500)}catch{}}
        if($cts){$cts.Dispose()}; if($cert){$cert.Dispose()}; if($rsa){$rsa.Dispose()}
        $store.Clear()
    }
}
