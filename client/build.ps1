# 云栈客户端打包脚本：编译 Release 版本并打成 zip。
# 用法（普通 PowerShell 即可，会自动找 Visual Studio 2022 或 Build Tools 2022 里的 MSBuild）：
#   powershell -ExecutionPolicy Bypass -File .\build.ps1 -GateUrl https://gate.example.com
# 输出：dist\Yunway-<版本号>.zip
# 注意：本文件必须保存为"UTF-8 带 BOM"，否则 Windows PowerShell 5.1 会按 GBK 读取，中文提示会乱码。

param([Parameter(Mandatory = $true)][Uri]$GateUrl)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
if (-not $GateUrl.IsAbsoluteUri -or $GateUrl.Scheme -notin @('https', 'http') -or
    -not $GateUrl.Host -or $GateUrl.UserInfo -or $GateUrl.AbsolutePath -ne '/' -or
    $GateUrl.Query -or $GateUrl.Fragment) {
    throw "请提供完整的 HTTP(S) 网关地址，仅包含主机和可选端口。"
}
$origin = $GateUrl.GetLeftPart([UriPartial]::Authority)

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
$stage = Join-Path $dist "Yunway-$version"
if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
New-Item -ItemType Directory -Path $stage | Out-Null

Copy-Item (Join-Path $out "Yunway.exe") $stage
Copy-Item (Join-Path $out "Yunway.exe.config") $stage
Copy-Item (Join-Path $out "Interop.MSTSCLib.dll") $stage
Copy-Item (Join-Path $out "AxInterop.MSTSCLib.dll") $stage
New-Item -ItemType Directory -Path (Join-Path $stage "tools") | Out-Null
Copy-Item "tools\allow-credential-delegation.reg" (Join-Path $stage "tools")

$zip = Join-Path $dist "Yunway-$version.zip"
if (Test-Path $zip) { Remove-Item $zip -Force }
Compress-Archive -Path "$stage\*" -DestinationPath $zip
Write-Host "已生成 $zip"
