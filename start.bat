@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"

if not defined APP_PORT set APP_PORT=8771
rem 默认监听所有网卡，局域网同事可用 http://<本机IP>:8771/ 打开；
rem 只想本机访问时，在启动前执行：set APP_HOST=127.0.0.1
if not defined APP_HOST set APP_HOST=0.0.0.0
rem 海外站点（如加航 014）建议走代理；不需要时删除下一行即可直连
if not defined PROXY_URL set PROXY_URL=http://192.168.5.8:7890
set URL=http://127.0.0.1:%APP_PORT%

rem 取默认路由所在网卡的 IPv4，用于打印局域网地址（取不到就只显示本机地址）
set "LAN_IP="
for /f "usebackq delims=" %%i in (`powershell -NoProfile -Command "$c = Get-NetIPConfiguration | Where-Object { $_.IPv4DefaultGateway -ne $null -and $_.NetAdapter.Status -eq 'Up' } | Select-Object -First 1; if ($c) { $c.IPv4Address.IPAddress }"`) do set "LAN_IP=%%i"
set "LAN_URL="
if defined LAN_IP set "LAN_URL=http://%LAN_IP%:%APP_PORT%/"

if not exist "arrival-tracker.exe" (
  echo 首次运行，正在编译 arrival-tracker.exe ...
  where go >nul 2>nul
  if errorlevel 1 (
    echo [错误] 未找到 go 命令，请先安装 Go 1.24+ 并加入 PATH。
    pause
    exit /b 1
  )
  go build -ldflags "-s -w" -o arrival-tracker.exe ./cmd/arrival-tracker
  if errorlevel 1 (
    echo [错误] 编译失败，请查看上面的输出。
    pause
    exit /b 1
  )
)

rem 工作台页面使用原生 HTML/CSS/JS，已通过 go:embed 打进 exe，无需 Node/npm 或任何构建产物。
echo [提示] 工作台页面已内置，无需构建前端；插件在 extension\ 目录（Chrome/Edge 加载已解压的扩展程序）。

echo ============================================================
echo   清关落地工作台
echo   本机页面：  %URL%/
if defined LAN_URL (
  echo   局域网页面：%LAN_URL%
) else (
  echo   局域网页面：http://本机局域网IP:%APP_PORT%/
)
echo   健康检查：  %URL%/api/health
echo   关闭本窗口即停止服务
echo ============================================================

start "" "%URL%/"
arrival-tracker.exe

endlocal
pause