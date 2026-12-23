# Windows 客户端内部签名发布

普通开发构建仍可省略 `-SigningDirectory`。内部发布必须指定该目录，同时交付 ZIP 和同名的 `.zip.sigstore.json`。只在已核验的源码和受控构建机上签名。签名可以核实来源和完整性，不能证明程序安全，也不能消除 Defender 检测。已被隔离的版本应继续暂停分发。

## 首次准备

在原有 Windows 构建环境中安装 JDK 21 和 [Cosign](https://github.com/sigstore/cosign/releases) 3.1.7，把 java、keytool、cosign 加入 PATH。下载并核对 [Jsign](https://github.com/ebourg/jsign/releases) 7.7 独立 JAR，放在受控工具目录。下面使用 PowerShell，先在仓库外、仅签名人员可访问的新目录生成两套密钥。已有密钥时请跳过本步，避免覆盖。

```powershell
$keys = Join-Path $HOME 'YunwaySigning'
New-Item -ItemType Directory -Path $keys -ErrorAction Stop
Push-Location $keys
try {
    keytool -genkeypair -alias yunway -keyalg RSA -keysize 3072 -sigalg SHA256withRSA -dname "CN=Yunway Internal" -validity 1095 -ext KU=digitalSignature -ext EKU=codeSigning -storetype PKCS12 -keystore yunway.p12
    if ($LASTEXITCODE -ne 0) { throw "证书生成失败" }
    cosign generate-key-pair
    if ($LASTEXITCODE -ne 0) { throw "密钥生成失败" }
    Get-FileHash .\cosign.pub -Algorithm SHA256
} finally {
    Pop-Location
}
```

分别设置强密码。安全备份 yunway.p12、cosign.key 和密码，不要上传、提交或发给员工。通过独立可信渠道向验包人员提供 cosign.pub 并核对其 SHA-256。证书为自签名，Windows 不会自动信任它。本流程不安装根证书，不使用时间戳服务，需在证书到期前安排轮换。

## 打包

从仓库根目录运行，替换 JAR 路径和网关地址。依次输入证书库和 Cosign 密码。

```powershell
$env:JSIGN_JAR = 'C:\Tools\jsign-7.7.jar'
.\client\build.ps1 -GateUrl https://gate.example.com -SigningDirectory (Join-Path $HOME 'YunwaySigning')
```

自动构建可从受控凭据库传入 SecureString 类型的 `-SigningPassword`，由临时构建进程提供 `COSIGN_PASSWORD`。不要把密码写入命令行或构建日志。

脚本只签暂存目录中的 Yunway.exe，随后写入 build-info.json，压缩并签署整个 ZIP（含 DLL 和配置）。验签通过后才发布到 client\dist。遇到失败应停止发布，不要改用未签名模式重试。

## 可选：同机自动签名（Windows PowerShell 5.1）

`client/sign-local.ps1` 是手动流程的替代入口，不是额外的初始化步骤。只在受控构建机的专用签名身份下运行，使用独立的短生命周期进程。预先核验工具、源码与脚本；保持 Defender 实时防护开启。不要对外来分支、未审核构建任务或共享可写目录开放签名。构建子进程可继承 Cosign 密码，禁止转储环境、开启详细诊断日志或并行执行无关任务。

在仓库根目录执行。以下变量由操作者从仓库外提供：`$keys` 是受限本地父目录下的绝对路径，`$jar` 是核验过的 Jsign 文件路径。不要使用联接或链接路径。

**首次且仅首次**，目标目录必须不存在。已有密钥（包括手动生成的密钥）不要重复初始化：

```powershell
.\client\sign-local.ps1 -Initialize -SigningDirectory $keys
```

脚本只授权执行身份，生成与手动流程规格相同的两套密钥，独立随机密码以当前用户 DPAPI 保护。将输出的公钥 SHA-256 另存到可信发布记录。若初始化中断，保留现场核实，脚本不会覆盖现有目录。已有同格式密钥及 `p12.dpapi`、`cosign.dpapi` 可直接使用；手动密钥继续走原流程。

**后续构建**：沿用同机、同一身份和原目录。从可信渠道取得已审核的完整提交号 `$commit`、正式 HTTPS 地址 `$gateUrl` 和已登记的公钥摘要 `$pin`，不要临时从待验证目录提取摘要来充当信任依据。

```powershell
$env:JSIGN_JAR = $jar
.\client\sign-local.ps1 -SigningDirectory $keys -GateUrl $gateUrl `
    -SourceCommit $commit -PublicKeySha256 $pin
```

必须使用全新检出，包括被忽略的旧产物也会被拒绝。脚本调用原 `build.ps1` 的签名模式；任一步失败即停，不回退。成功后仍须按下节独立验包，检查 EXE 签名及证书身份，扫描并做隔离验收。DPAPI 文件不是跨机备份，迁移或重装前须完成独立加密备份和恢复演练；不要将密钥、密码、凭据文件放入仓库或发布包。

回归测试：设置好工具环境，在受控的临时目录 `$testParent` 和专用全新检出 `$testSource` 上运行 `client\check\windows\sign-local-test.ps1 -SourceRoot $testSource -TestParent $testParent`。测试生成并清理一次性密钥，不读取正式签名目录。测试检出中留下的本机测试包严禁分发。

## 分发前验包

将路径替换为实际 ZIP 和预先核对过的公钥。无需私钥或安装证书。

```powershell
$zip = 'C:\Downloads\Yunway-实际文件名.zip'
cosign verify-blob --key 'C:\TrustedKeys\cosign.pub' --bundle "$zip.sigstore.json" --rekor-threshold=0 --timestamp-threshold=0 $zip
if ($LASTEXITCODE -ne 0) { throw "验签失败，停止分发" }
```

内部配置不向公共透明日志上传信息。两个阈值为零表示没有公共日志和可信时间证明，Cosign 会提示透明日志警告，仍须通过本地公钥签名验证。本次改动只涉及打包，客户端不会自动验包。
