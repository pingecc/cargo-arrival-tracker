<#
.SYNOPSIS
    arrival-tracker 一键部署：Windows 侧构建 → 自动 git 提交 → WSL 里上传安装。

.DESCRIPTION
    WSL 里没有 Go，而本机的 WSL 又关闭了 Windows 互操作（powershell.exe 不能从
    WSL 调用），所以构建必须放在 Windows 侧做。这个脚本就是那个「一键」入口：
      1) 用 tools\build-linux.ps1 交叉编译 Linux 二进制（编译不过就不提交、不部署）
      2) 把工作区改动 git 提交（只提交，不 push）
      3) 调用 wsl -e bash tools/wsl-deploy.sh --skip-build 完成上传、替换、重启、校验

.EXAMPLE
    .\tools\deploy.ps1                 构建 + 自动提交 + 部署（会确认）
    .\tools\deploy.ps1 -Yes            不确认
    .\tools\deploy.ps1 -Message "修 235 中转落地"   指定提交说明
    .\tools\deploy.ps1 -NoCommit       这次不提交
    .\tools\deploy.ps1 -DryRun         只打印计划（不构建、不提交）
    .\tools\deploy.ps1 -Rollback       回滚服务器到最近一次备份
    .\tools\deploy.ps1 -ListBackups    看备份列表
    .\tools\deploy.ps1 -Test           部署前先跑 go test ./...
    .\tools\deploy.ps1 -KeepBackups 5  部署成功后只留最近 5 份备份（默认 2，0 = 不清理）
#>
param(
    [switch]$Yes,
    [switch]$DryRun,
    [switch]$SkipBuild,
    [switch]$Rollback,
    [switch]$ListBackups,
    [switch]$KeepConfig,
    [switch]$SkipDbBackup,
    [switch]$CleanStray,
    [switch]$Test,
    [switch]$SetupSsh,
    [switch]$NoCommit,
    [ValidateRange(0, 1000)]
    [int]$KeepBackups = 2,
    [string]$Message = "",
    [string]$Server = "root@192.168.5.27",
    [int]$Port = 8771,
    [ValidateSet("amd64", "arm64")]
    [string]$Arch = "amd64",
    [string]$RemoteDir = "/opt/arrival-tracker"
)

$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot

# Windows 路径 → WSL 路径（E:\关务系统\arrivaltracker → /mnt/e/关务系统/arrivaltracker）
function ConvertTo-WslPath([string]$WindowsPath) {
    $full = [System.IO.Path]::GetFullPath($WindowsPath)
    $drive = $full.Substring(0, 1).ToLowerInvariant()
    $rest = $full.Substring(2).Replace('\', '/')
    return "/mnt/$drive$rest"
}

<#
    跑一条 git 命令，把 stdout+stderr 全收走，不让它进 PowerShell 的错误流。
    原因：脚本里 $ErrorActionPreference = 'Stop'，而 git 会把「LF 将被替换成 CRLF」
    这类正常提示写到 stderr；不隔离的话会被当成终止错误、把退出码带成 1。
    返回 @{ Code = 退出码; Output = 文本数组 }。
#>
function Invoke-Git {
    param([string[]]$GitArgs)

    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $output = @(& git -c core.autocrlf=false -c core.safecrlf=false @GitArgs 2>&1)
        return [pscustomobject]@{ Code = $LASTEXITCODE; Output = $output }
    }
    finally {
        $ErrorActionPreference = $previous
    }
}

<#
    把工作区改动提交（不含构建产物，.gitignore 已排除）。
    只做本地 commit，绝不 push。失败只告警、不拦部署，返回空串。
#>
function Invoke-AutoCommit {
    param(
        [string]$RepoRoot,
        [string]$Message,
        [string]$TargetServer,
        [string]$TargetDir
    )

    if (-not (Get-Command git -ErrorAction SilentlyContinue)) {
        Write-Warning "找不到 git，跳过自动提交"
        return ""
    }

    Push-Location $RepoRoot
    try {
        $inside = Invoke-Git @("rev-parse", "--is-inside-work-tree")
        if ($inside.Code -ne 0) {
            Write-Warning "$RepoRoot 不是 git 仓库，跳过自动提交"
            return ""
        }

        $status = Invoke-Git @("status", "--porcelain")
        $changes = @($status.Output | Where-Object { "$_" -ne "" })
        if ($changes.Count -eq 0) {
            $head = (Invoke-Git @("rev-parse", "--short", "HEAD")).Output
            Write-Host "==> [2/3] 自动提交：工作区没有改动，跳过（当前提交 $(($head | Select-Object -First 1))）"
            return "$($head | Select-Object -First 1)".Trim()
        }

        $files = $changes | ForEach-Object { "$_".Substring(3).Trim() } | Where-Object { $_ }
        if ([string]::IsNullOrWhiteSpace($Message)) {
            $subject = "deploy: " + (Get-Date -Format "yyyy-MM-dd HH:mm") + " 自动提交"
        }
        else {
            $subject = "deploy: " + $Message.Trim()
        }

        $bodyLines = @(
            "",
            "部署到：$TargetServer`:$TargetDir",
            "改动 $($files.Count) 个文件："
        )
        $bodyLines += ($files | Select-Object -First 15 | ForEach-Object { "  $_" })
        if ($files.Count -gt 15) {
            $bodyLines += "  …（共 $($files.Count) 个）"
        }
        $body = $bodyLines -join "`n"

        Write-Host "==> [2/3] 自动提交：$($files.Count) 个文件"

        $add = Invoke-Git @("add", "-A")
        if ($add.Code -ne 0) {
            Write-Warning ("git add 失败，跳过自动提交（部署继续）：" + (($add.Output | ForEach-Object { "$_" }) -join " / "))
            return ""
        }

        $commit = Invoke-Git @("commit", "-q", "-m", $subject, "-m", $body)
        if ($commit.Code -ne 0) {
            Write-Warning ("git commit 失败（检查 user.name / user.email），跳过自动提交（部署继续）：" + (($commit.Output | ForEach-Object { "$_" }) -join " / "))
            return ""
        }

        $short = "$((Invoke-Git @("rev-parse", "--short", "HEAD")).Output | Select-Object -First 1)".Trim()
        Write-Host "    提交：$short  $subject"
        Write-Host "    （只提交到本地仓库，未 push）"
        return $short
    }
    finally {
        Pop-Location
    }
}

$wslScript = ConvertTo-WslPath (Join-Path $root "tools\wsl-deploy.sh")

# 只配置免密登录，不做其它事
if ($SetupSsh) {
    & wsl.exe -e bash $wslScript --setup-ssh --server $Server
    exit $LASTEXITCODE
}

$doBuild = (-not $SkipBuild) -and (-not $Rollback) -and (-not $ListBackups) -and (-not $DryRun)
$commitSha = ""

# ---------- 1. 构建（Windows 侧） ----------
if ($doBuild) {
    if ($Test) {
        Write-Host "==> [1/3] 单元测试（go test ./...）"
        Push-Location $root
        try {
            & go test ./...
            if ($LASTEXITCODE -ne 0) {
                throw "单元测试未通过，未提交、未部署"
            }
        }
        finally {
            Pop-Location
        }
    }

    Write-Host "==> [1/3] 构建 Linux 二进制（$Arch）"
    & (Join-Path $PSScriptRoot "build-linux.ps1") -Arch $Arch
    if ($LASTEXITCODE -ne 0) {
        throw "构建失败，未提交、未部署"
    }
}
elseif ($DryRun) {
    Write-Host "==> [1/3] dry-run：跳过构建"
}
else {
    Write-Host "==> [1/3] 跳过构建（-SkipBuild / 回滚 / 只看备份）"
}

# ---------- 2. 自动提交（只提交，不 push） ----------
if ($doBuild -and -not $NoCommit) {
    $commitSha = Invoke-AutoCommit -RepoRoot $root -Message $Message -TargetServer $Server -TargetDir $RemoteDir
}
elseif ($doBuild -and $NoCommit) {
    Write-Host "==> [2/3] 自动提交：已用 -NoCommit 关闭"
}
else {
    Write-Host "==> [2/3] 自动提交：本次不提交"
}

# ---------- 3. 进 WSL 部署 ----------
$wslArgs = @(
    "-e", "bash", $wslScript,
    "--skip-build",
    "--server", $Server,
    "--port", "$Port",
    "--arch", $Arch,
    "--remote-dir", $RemoteDir
)
if ($Yes) { $wslArgs += "--yes" }
if ($DryRun) { $wslArgs += "--dry-run" }
if ($Rollback) { $wslArgs += "--rollback" }
if ($ListBackups) { $wslArgs += "--list-backups" }
if ($KeepConfig) { $wslArgs += "--keep-config" }
if ($SkipDbBackup) { $wslArgs += "--skip-db-backup" }
if ($CleanStray) { $wslArgs += "--clean-stray" }
$wslArgs += @("--keep-backups", "$KeepBackups")
if (-not [string]::IsNullOrWhiteSpace($commitSha)) { $wslArgs += @("--commit", $commitSha) }

Write-Host "==> [3/3] 进入 WSL 部署（$Server）"
& wsl.exe @wslArgs
$code = $LASTEXITCODE

if ($code -eq 2) {
    Write-Host ""
    Write-Host "提示：SSH 免密登录还没配置。执行一次（会提示输入服务器密码）："
    Write-Host "  wsl -e bash $($wslScript) --setup-ssh"
}
elseif ($code -eq 1) {
    Write-Host ""
    Write-Host "部署失败。可回滚：.\tools\deploy.ps1 -Rollback"
}

exit $code