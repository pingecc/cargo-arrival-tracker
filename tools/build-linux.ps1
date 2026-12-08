<#
.SYNOPSIS
    交叉编译 Linux 版二进制（在 Windows 上执行）。

.DESCRIPTION
    arrival-tracker 是纯 Go 项目（Web 页面用 go:embed 打进二进制），
    构建 Linux 版只需要设置 GOOS/GOARCH，不需要 Docker、Node 或 CGO。

    输出默认放在 dist\linux\arrival-tracker-linux-<arch>，
    与 tools\wsl-deploy.sh 约定的路径一致：WSL 里的部署脚本直接读这个文件。

.EXAMPLE
    powershell -NoProfile -ExecutionPolicy Bypass -File tools\build-linux.ps1
    powershell -NoProfile -ExecutionPolicy Bypass -File tools\build-linux.ps1 -Arch arm64
#>
param(
    [ValidateSet("amd64", "arm64")]
    [string]$Arch = "amd64",

    # 输出文件（可选）；默认 dist\linux\arrival-tracker-linux-<arch>
    [string]$Out = "",

    # 保留符号表（需要排查 core dump 时用，产物体积会大一些）
    [switch]$KeepSymbols
)

$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($Out)) {
    $Out = Join-Path $root "dist\linux\arrival-tracker-linux-$Arch"
}
$Out = [System.IO.Path]::GetFullPath($Out)

$goCommand = Get-Command go -ErrorAction SilentlyContinue
if (-not $goCommand) {
    throw "找不到 go 命令：请确认 Go 已安装，并且已加入 PATH（cmd 里执行 go version 能看到版本）"
}

New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Out) | Out-Null

# 只在这一个进程里改构建环境，不影响本机其它 Go 工作
$env:GOOS = "linux"
$env:GOARCH = $Arch
$env:CGO_ENABLED = "0"

$buildArgs = @("build", "-trimpath")
if (-not $KeepSymbols) {
    # -buildid= ：去掉 Go 随机 build id，同样的源码两次构建出同一个 SHA256，
    # 这样部署脚本"服务器上已经是这个二进制"的判断才有意义。
    $buildArgs += @("-ldflags", "-s -w -buildid=")
}
$buildArgs += @("-o", $Out, "./cmd/arrival-tracker")

Push-Location $root
try {
    Write-Output "构建：GOOS=linux GOARCH=$Arch CGO_ENABLED=0"
    & go @buildArgs
    if ($LASTEXITCODE -ne 0) {
        throw "go build 失败（退出码 $LASTEXITCODE）"
    }
}
finally {
    Pop-Location
}

$item = Get-Item $Out
if ($item.Length -lt 1MB) {
    throw "构建产物只有 $($item.Length) 字节，明显不对：$Out"
}
$hash = (Get-FileHash $Out -Algorithm SHA256).Hash.ToLower()

Write-Output "输出  ：$Out"
Write-Output ("大小  ：{0:N0} 字节" -f $item.Length)
Write-Output "SHA256：$hash"