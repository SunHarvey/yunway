param(
    [Parameter(Mandatory)][string]$SourceRoot,
    [Parameter(Mandatory)][string]$TestParent,
    [string]$Script = (Join-Path $PSScriptRoot '..\..\sign-local.ps1')
)
$ErrorActionPreference = 'Stop'
$dir = Join-Path $TestParent ('sign-test-' + [guid]::NewGuid().ToString('N'))
if (!(Test-Path -LiteralPath $Script)) { throw '缺少本地签名入口' }
try {
    & $Script -Initialize -SigningDirectory $dir -SourceRoot $SourceRoot
    foreach ($name in 'cosign.key','cosign.pub','yunway.p12','cosign.dpapi','p12.dpapi') {
        $item = Get-Item -LiteralPath (Join-Path $dir $name)
        if (!$item.Length) { throw "缺少 $name" }
    }
    $acl = Get-Acl -LiteralPath $dir
    if (!$acl.AreAccessRulesProtected -or @($acl.Access).Count -ne 1) { throw '目录权限不符合要求' }
    Write-Host 'PASS init'
    $pub = (Get-FileHash (Join-Path $dir 'cosign.pub')).Hash
    $argsBuild = @{
        SigningDirectory = $dir; SourceRoot = $SourceRoot
        SourceCommit = (git -C $SourceRoot rev-parse HEAD)
        GateUrl = 'https://localhost'; PublicKeySha256 = $pub
    }
    function Expect-Rejection($action, $pattern) {
        try { & $action } catch {
            if ($_.Exception.Message -match $pattern) { return }
            throw
        }
        throw "未拒绝：$pattern"
    }
    Expect-Rejection { & $Script -Initialize -SigningDirectory $dir -SourceRoot $SourceRoot } '目录已存在'
    Expect-Rejection { & $Script -Initialize -SigningDirectory $SourceRoot -SourceRoot $SourceRoot } '仓库外'
    $argsBuild.PublicKeySha256 = '0' * 64
    Expect-Rejection { & $Script @argsBuild } '公钥摘要'
    $argsBuild.PublicKeySha256 = $pub
    $head = $argsBuild.SourceCommit
    $argsBuild.SourceCommit = '0' * 40
    Expect-Rejection { & $Script @argsBuild } '提交不匹配'
    $argsBuild.SourceCommit = $head
    $marker = Join-Path $SourceRoot ('sign-dirty-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType File -Path $marker | Out-Null
    try { Expect-Rejection { & $Script @argsBuild } '干净检出' }
    finally { Remove-Item -LiteralPath $marker }
    Write-Host 'PASS existing directory, in-tree path, wrong pin, wrong revision, dirty checkout rejected'
    & $Script @argsBuild
    $zip = @(Get-ChildItem (Join-Path $SourceRoot 'client\dist\*.zip'))
    if ($zip.Count -ne 1) { throw '必须在专用空白检出测试' }
    $path = $zip[0].FullName
    & cosign.exe verify-blob --key (Join-Path $dir 'cosign.pub') --bundle "$path.sigstore.json" --rekor-threshold=0 --timestamp-threshold=0 $path
    if ($LASTEXITCODE -or $env:COSIGN_PASSWORD -or $env:YUNWAY_JSIGN_STOREPASS) { throw '验签或清理失败' }
    $unpack = Join-Path $dir 'verify'
    Expand-Archive -LiteralPath $path -DestinationPath $unpack
    $info = Get-Content -LiteralPath (Join-Path $unpack 'build-info.json') -Raw | ConvertFrom-Json
    $exe = Join-Path $unpack 'Yunway.exe'
    if ($info.source_commit -ne $head -or $info.source_dirty -isnot [bool] -or $info.source_dirty -or
        $info.exe_sha256 -ne (Get-FileHash $exe).Hash -or !(Get-AuthenticodeSignature $exe).SignerCertificate) {
        throw '签名或构建元数据不符合要求'
    }
    Write-Host 'PASS signed build and verify'
} finally {
    if (Test-Path -LiteralPath $dir) { Remove-Item -LiteralPath $dir -Recurse -Force }
}
