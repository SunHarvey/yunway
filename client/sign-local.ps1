# 仅用于受控的 Windows PowerShell 5.1 签名机；初始化与签名必须使用同一身份。
[CmdletBinding(DefaultParameterSetName='Build')]
param(
    [Parameter(Mandatory,ParameterSetName='Init')][switch]$Initialize,
    [Parameter(Mandatory)][string]$SigningDirectory,
    [string]$SourceRoot,
    [Parameter(Mandatory,ParameterSetName='Build')][Uri]$GateUrl,
    [Parameter(Mandatory,ParameterSetName='Build')][ValidatePattern('^[a-fA-F0-9]{40}$')][string]$SourceCommit,
    [Parameter(Mandatory,ParameterSetName='Build')][ValidatePattern('^[a-fA-F0-9]{64}$')][string]$PublicKeySha256
)
$ErrorActionPreference = 'Stop'
# PowerShell 5.1 用 -File 启动时，参数默认值里的 $PSScriptRoot 是空的，所以在这里取默认路径。
if (!$SourceRoot) { $SourceRoot = Split-Path -Parent $PSScriptRoot }
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User
$source = (Get-Item -LiteralPath $SourceRoot).FullName.TrimEnd('\')
$top = & git.exe -C $source rev-parse --show-toplevel
if ($LASTEXITCODE) { throw 'Git 无法读取源码目录：请确认它是 Git 检出，并且属于当前签名身份' }
if ((Get-Item -LiteralPath $top).FullName -ne $source) { throw 'SourceRoot 必须是仓库根目录' }
$keys = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($SigningDirectory).TrimEnd('\')
if (!$keys -or $keys.StartsWith('\\') -or ($keys + '\').StartsWith(($source + '\'), [StringComparison]::OrdinalIgnoreCase)) {
    throw '密钥目录必须在本地仓库外'
}
foreach ($path in $source, $keys) {
    for ($p = $path; $p; $p = Split-Path -Parent $p) {
        if ((Test-Path -LiteralPath $p) -and ((Get-Item -Force -LiteralPath $p).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw '签名路径不能经过链接或联接点'
        }
    }
}
if ($env:COSIGN_PASSWORD -or $env:YUNWAY_JSIGN_STOREPASS) { throw '请使用无预设签名密码的进程' }
# PATH 里可能有多个同名程序（例如装了几个 JDK），取排在最前面的一个。
$cosign = (Get-Command cosign.exe -CommandType Application | Select-Object -First 1).Source

function New-PasswordFile($name) {
    $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
    $bytes = New-Object byte[] 36
    try {
        $rng.GetBytes($bytes)
        $secret = ConvertTo-SecureString ([Convert]::ToBase64String($bytes)) -AsPlainText -Force
        [IO.File]::WriteAllText((Join-Path $keys $name), (ConvertFrom-SecureString $secret))
    } finally {
        if ($secret) { $secret.Dispose() }
        [Array]::Clear($bytes, 0, $bytes.Length)
        $rng.Dispose()
    }
}

function Read-PasswordFile($name) {
    $value = ConvertTo-SecureString ([IO.File]::ReadAllText((Join-Path $keys $name)))
    if (!$value.Length) { throw '签名密码为空' }
    return $value
}

if ($PSCmdlet.ParameterSetName -eq 'Init') {
    $keytool = (Get-Command keytool.exe -CommandType Application | Select-Object -First 1).Source
    if (Test-Path -LiteralPath $keys) { throw '目录已存在，禁止重复初始化' }
    $acl = New-Object Security.AccessControl.DirectorySecurity
    $acl.SetAccessRuleProtection($true, $false)
    $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
        $sid, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow'))
    [IO.Directory]::CreateDirectory($keys, $acl) | Out-Null
    if (Get-ChildItem -LiteralPath $keys -Force) { throw '目录非空' }
}
$acl = Get-Acl -LiteralPath $keys
$rules = $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])
if (!$acl.AreAccessRulesProtected -or $rules.Count -ne 1 -or $rules[0].IdentityReference -ne $sid -or
    $rules[0].AccessControlType -ne 'Allow' -or $rules[0].InheritanceFlags -ne 'ContainerInherit,ObjectInherit') {
    throw '密钥目录必须仅授权当前签名身份并由子项继承'
}
if ($PSCmdlet.ParameterSetName -eq 'Init') {
    Push-Location -LiteralPath $keys
    try {
        New-PasswordFile 'p12.dpapi'
        New-PasswordFile 'cosign.dpapi'
        $store = Read-PasswordFile 'p12.dpapi'
        try {
            $env:YUNWAY_JSIGN_STOREPASS = [Net.NetworkCredential]::new('', $store).Password
            & $keytool -genkeypair -alias yunway -keyalg RSA -keysize 3072 -sigalg SHA256withRSA `
                -dname 'CN=Yunway Internal' -validity 1095 -ext KU=digitalSignature -ext EKU=codeSigning `
                -storetype PKCS12 -keystore yunway.p12 -storepass:env YUNWAY_JSIGN_STOREPASS
            if ($LASTEXITCODE) { throw '证书生成失败' }
        } finally {
            Remove-Item Env:YUNWAY_JSIGN_STOREPASS -ErrorAction SilentlyContinue
            $store.Dispose()
        }
        $password = Read-PasswordFile 'cosign.dpapi'
        try {
            $env:COSIGN_PASSWORD = [Net.NetworkCredential]::new('', $password).Password
            & $cosign generate-key-pair
            if ($LASTEXITCODE) { throw 'Cosign 密钥生成失败' }
        } finally {
            Remove-Item Env:COSIGN_PASSWORD -ErrorAction SilentlyContinue
            $password.Dispose()
        }
        Get-FileHash -LiteralPath 'cosign.pub' -Algorithm SHA256
    } finally { Pop-Location }
    return
}

if ($GateUrl.Scheme -ne 'https') { throw '必须使用 HTTPS' }
foreach ($name in 'cosign.key','cosign.pub','yunway.p12','p12.dpapi','cosign.dpapi') {
    $item = Get-Item -LiteralPath (Join-Path $keys $name)
    $access = (Get-Acl -LiteralPath $item.FullName).GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])
    if (!$item.Length -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
        $access.Count -ne 1 -or $access[0].IdentityReference -ne $sid -or !$access[0].IsInherited) {
        throw "签名文件或权限异常：$name"
    }
}
if ((Get-FileHash -LiteralPath (Join-Path $keys 'cosign.pub')).Hash -ne $PublicKeySha256) {
    throw '公钥摘要不匹配'
}
$store = $password = $null
Push-Location -LiteralPath $source
try {
    $head = & git.exe rev-parse --verify HEAD
    if ($LASTEXITCODE -or $head -ne $SourceCommit) { throw '源码提交不匹配' }
    $changes = & git.exe status --porcelain --ignored --untracked-files=normal
    if ($LASTEXITCODE -or $changes) { throw '请使用全新干净检出' }
    $store = Read-PasswordFile 'p12.dpapi'
    $password = Read-PasswordFile 'cosign.dpapi'
    $env:COSIGN_PASSWORD = [Net.NetworkCredential]::new('', $password).Password
    & .\client\build.ps1 -GateUrl $GateUrl -SourceCommit $head -SigningDirectory $keys -SigningPassword $store
    if ($LASTEXITCODE) { throw '签名构建失败' }
} finally {
    Remove-Item Env:COSIGN_PASSWORD -ErrorAction SilentlyContinue
    if ($password) { $password.Dispose() }
    if ($store) { $store.Dispose() }
    Pop-Location
}
