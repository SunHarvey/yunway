# 云栈客户端打包脚本：编译 Release 版本并打成 zip。
# 用法（普通 PowerShell 即可，会自动找 Visual Studio 2022 或 Build Tools 2022 里的 MSBuild）：
#   powershell -ExecutionPolicy Bypass -File .\build.ps1 -GateUrl https://gate.example.com
# 输出：dist\Yunway-<版本号>-<源码标识>-<压缩包摘要>.zip
# 注意：本文件必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取，中文提示会乱码。

param(
    [Parameter(Mandatory = $true)][Uri]$GateUrl,
    [ValidatePattern('^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{64})$')][string]$SourceCommit
)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
if (-not $GateUrl.IsAbsoluteUri -or $GateUrl.Scheme -notin @('https', 'http') -or
    -not $GateUrl.Host -or $GateUrl.UserInfo -or $GateUrl.AbsolutePath -ne '/' -or
    $GateUrl.Query -or $GateUrl.Fragment) {
    throw "请提供完整的 HTTP(S) 网关地址，仅包含主机和可选端口。"
}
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

& $msbuild Yunway.Client.sln /t:Rebuild /p:Configuration=Release "/p:YunwayGateUrl=$origin" /v:minimal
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
    try {
        [IO.File]::Move($tempZip, $zip)
    } catch {
        if (!(Test-Path -LiteralPath $zip -PathType Leaf) -or (Get-FileHash $zip -Algorithm SHA256).Hash -ne $hash) { throw }
    }
    Write-Host "已生成 $zip"
    Write-Host "SHA-256 $hash"
} finally {
    Remove-Item -LiteralPath $stage -Recurse -Force
    if (Test-Path -LiteralPath "$stage.zip") { Remove-Item -LiteralPath "$stage.zip" -Force }
}
