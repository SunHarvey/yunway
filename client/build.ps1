# 云栈客户端打包脚本：编译 Release 版本并打成 zip。
# 用法（普通 PowerShell 即可，会自动找 Visual Studio 2022 或 Build Tools 2022 里的 MSBuild）：
#   powershell -ExecutionPolicy Bypass -File .\build.ps1 -GateUrl https://gate.example.com
# 输出：dist\Yunway-<版本号>-<源码标识>-<压缩包摘要>.zip
# 注意：本文件必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取，中文提示会乱码。

param(
    [Parameter(Mandatory = $true)][Uri]$GateUrl,
    [ValidatePattern('^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{64})$')][string]$SourceCommit,
    [ValidateNotNullOrEmpty()][string]$SigningDirectory,
    [Security.SecureString]$SigningPassword
)

$ErrorActionPreference = "Stop"
$signed = $PSBoundParameters.ContainsKey('SigningDirectory')
if (!$signed -and $PSBoundParameters.ContainsKey('SigningPassword')) { throw "请指定 SigningDirectory。" }
if ($signed) {
    $keys = (Get-Item -LiteralPath $SigningDirectory).FullName
    $repo = Split-Path -Parent $PSScriptRoot
    $separator = [IO.Path]::DirectorySeparatorChar
    if (($keys + $separator).StartsWith(($repo + $separator), [StringComparison]::OrdinalIgnoreCase)) {
        throw "请将签名密钥保存在仓库外。"
    }
    $p12 = Join-Path $keys 'yunway.p12'
    $privateKey = Join-Path $keys 'cosign.key'
    $publicKey = Join-Path $keys 'cosign.pub'
    foreach ($file in @($p12, $privateKey, $publicKey, $env:JSIGN_JAR)) {
        if (!$file -or !(Test-Path -LiteralPath $file -PathType Leaf)) { throw "缺少签名文件，请检查 SigningDirectory 和 JSIGN_JAR。" }
    }
    $jar = (Get-Item -LiteralPath $env:JSIGN_JAR).FullName
    $java = (Get-Command java -CommandType Application | Select-Object -First 1).Source
    $cosign = (Get-Command cosign -CommandType Application | Select-Object -First 1).Source
}
Set-Location $PSScriptRoot
if (-not $GateUrl.IsAbsoluteUri -or $GateUrl.Scheme -notin @('https', 'http') -or
    -not $GateUrl.Host -or $GateUrl.UserInfo -or $GateUrl.AbsolutePath -ne '/' -or
    $GateUrl.Query -or $GateUrl.Fragment) {
    throw "请提供完整的 HTTP(S) 网关地址，仅包含主机和可选端口。"
}
if ($signed -and $GateUrl.Scheme -ne 'https') { throw "签名发布必须使用 HTTPS 网关地址。" }
$origin = $GateUrl.GetLeftPart([UriPartial]::Authority)

$dirty = $null
if ((Test-Path (Join-Path $PSScriptRoot '..\.git')) -and (Get-Command git -ErrorAction SilentlyContinue)) {
    $head = & git rev-parse --verify HEAD
    if ($LASTEXITCODE -ne 0) { throw "无法读取 Git 提交号。" }
    if ($SourceCommit -and $SourceCommit -ne $head) { throw "指定的提交号与当前 HEAD 不匹配。" }
    $SourceCommit = $head
    $changes = & git status --porcelain --untracked-files=normal -- .
    if ($LASTEXITCODE -ne 0) { throw "无法读取客户端源码状态。" }
    $dirty = [bool]$changes
}
$source = if ($SourceCommit) { $SourceCommit.Substring(0,12).ToLowerInvariant() } else { 'archive' }
if ($dirty) { $source += '-dirty' }
# $dirty 为空表示不在 Git 检出里，无法确认源码。
if ($signed -and $dirty -ne $false) { throw "只能对没有未提交改动的 Git 检出签名。" }

# 找到 Visual Studio 自带的 MSBuild（COM 控件引用需要完整版 MSBuild，dotnet build 不支持）
$msbuild = (Get-Command msbuild.exe -ErrorAction SilentlyContinue).Source
if (-not $msbuild) {
    $vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
    if (Test-Path $vswhere) {
        # -products * 才会包含只装了 Build Tools 的情况（默认只查 Community/Professional/Enterprise）
        $msbuild = & $vswhere -latest -products * -requires Microsoft.Component.MSBuild -find "MSBuild\**\Bin\MSBuild.exe" | Select-Object -First 1
    }
}
if (-not $msbuild) { throw "找不到 MSBuild.exe，请安装 Visual Studio 2022 或 Build Tools 2022（勾选 .NET 桌面开发 / .NET 桌面生成工具）" }

$buildArgs = @('Yunway.Client.sln', '/t:Rebuild', '/p:Configuration=Release', "/p:YunwayGateUrl=$origin", '/v:minimal')
# 签名构建不复用、也不留下编译器后台进程。编译期间先取下 Cosign 密码，编译过程里的程序都读不到。
if ($signed) { $buildArgs += '/p:UseSharedCompilation=false', '/nodeReuse:false' }
$cosignPassword = $env:COSIGN_PASSWORD
try {
    $env:COSIGN_PASSWORD = $null
    & $msbuild @buildArgs
} finally {
    $env:COSIGN_PASSWORD = $cosignPassword
}
if ($LASTEXITCODE -ne 0) { throw "编译失败" }

$out = "Yunway.Client\bin\Release"
$exe = Join-Path $out "Yunway.exe"
$version = (Get-Item $exe).VersionInfo.ProductVersion
$dist = Join-Path $PSScriptRoot "dist"
$stage = Join-Path $dist ([Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $stage | Out-Null
try {
    foreach ($name in @("Yunway.exe", "Yunway.exe.config", "Interop.MSTSCLib.dll", "AxInterop.MSTSCLib.dll")) {
        Copy-Item (Join-Path $out $name) $stage
    }
    New-Item -ItemType Directory -Path (Join-Path $stage "tools") | Out-Null
    Copy-Item "tools\allow-credential-delegation.reg" (Join-Path $stage "tools")
    if ($signed) {
        $password = if ($SigningPassword) { $SigningPassword.Copy() } else { Read-Host "Jsign 证书库密码" -AsSecureString }
        if (!$password.Length) { throw "证书库密码不能为空。" }
        $previousPassword = $env:YUNWAY_JSIGN_STOREPASS
        try {
            $env:YUNWAY_JSIGN_STOREPASS = [Net.NetworkCredential]::new('', $password).Password
            & $java -jar $jar sign --keystore $p12 --storetype PKCS12 --alias yunway --storepass env:YUNWAY_JSIGN_STOREPASS --alg SHA-256 (Join-Path $stage 'Yunway.exe')
            if ($LASTEXITCODE -ne 0) { throw "Jsign 签名失败。" }
        } finally {
            $env:YUNWAY_JSIGN_STOREPASS = $previousPassword
            $password.Dispose()
        }
        # 自签名证书不受 Windows 信任，状态不会是 Valid，这里只确认签名存在、内容没变、证书没过期。
        $signature = Get-AuthenticodeSignature -LiteralPath (Join-Path $stage 'Yunway.exe')
        $certificate = $signature.SignerCertificate
        if (!$certificate -or [string]$signature.Status -in @('NotSigned', 'HashMismatch')) { throw "Yunway.exe 签名无效。" }
        $expires = $certificate.NotAfter.ToString('yyyy-MM-dd')
        if ($certificate.NotAfter -lt (Get-Date)) { throw "签名证书已于 $expires 到期，请先更换。" }
        if ($certificate.NotAfter -lt (Get-Date).AddDays(90)) { Write-Warning "签名证书将于 $expires 到期，请安排更换。" }
    }
    [ordered]@{
        version = $version
        source_commit = $SourceCommit
        source_dirty = $dirty
        gate_url = $origin
        exe_sha256 = (Get-FileHash (Join-Path $stage "Yunway.exe") -Algorithm SHA256).Hash.ToLowerInvariant()
    } | ConvertTo-Json | Set-Content -Encoding UTF8 (Join-Path $stage "build-info.json")

    $tempZip = "$stage.zip"
    Compress-Archive -Path "$stage\*" -DestinationPath $tempZip
    $hash = (Get-FileHash $tempZip -Algorithm SHA256).Hash.ToLowerInvariant()
    $zip = Join-Path $dist "Yunway-$version-$source-$($hash.Substring(0,16)).zip"
    $createdSidecar = $false
    if ($signed) {
        # 内部发布使用本地密钥，不向公共透明日志提交构建信息。
        $config = Join-Path $PSScriptRoot 'cosign-local.json'
        $bundle = Join-Path $stage 'release.sigstore.json'
        & $cosign sign-blob --key $privateKey --signing-config $config --bundle $bundle $tempZip
        if ($LASTEXITCODE -ne 0) { throw "Cosign 签名失败。" }
        & $cosign verify-blob --key $publicKey --bundle $bundle --rekor-threshold=0 --timestamp-threshold=0 $tempZip
        if ($LASTEXITCODE -ne 0) { throw "Cosign 验签失败。" }
        $sidecar = "$zip.sigstore.json"
        if (Test-Path -LiteralPath $sidecar) {
            & $cosign verify-blob --key $publicKey --bundle $sidecar --rekor-threshold=0 --timestamp-threshold=0 $tempZip
            if ($LASTEXITCODE -ne 0) { throw "已有签名与本次发布冲突。" }
        } else {
            [IO.File]::Move($bundle, $sidecar)
            $createdSidecar = $true
        }
    }
    try {
        [IO.File]::Move($tempZip, $zip)
    } catch {
        if (!(Test-Path -LiteralPath $zip -PathType Leaf) -or (Get-FileHash $zip -Algorithm SHA256).Hash -ne $hash) {
            if ($createdSidecar) { Remove-Item -LiteralPath $sidecar -Force }
            throw
        }
    }
    if ($signed) {
        Write-Host "签名文件 $sidecar"
        Write-Host "EXE 签名证书指纹 $($certificate.Thumbprint)，$expires 到期"
    } else { Write-Warning "未指定 SigningDirectory，本次为未签名构建。" }
    Write-Host "已生成 $zip"
    Write-Host "SHA-256 $hash"
} finally {
    Remove-Item -LiteralPath $stage -Recurse -Force
    if (Test-Path -LiteralPath "$stage.zip") { Remove-Item -LiteralPath "$stage.zip" -Force }
}
