@echo off
chcp 65001 >nul
setlocal enabledelayedexpansion

rem 加航（014）人工辅助查询：弹出正常浏览器窗口，在窗口里手动查一次运单，
rem 程序自动截获加航网关返回并入库（含分批）。要求本服务（8771）已在运行。

set "PORT=8771"
if not defined APP_PORT set APP_PORT=8771
set "PORT=%APP_PORT%"

set "AWB=%1"
if "%AWB%"=="" (
    set /p AWB=请输入加航运单号（如 014-24865153 或 24865153）：
)

echo.
echo 正在打开人工辅助窗口（最长等待 600 秒）...
echo 请在弹出的 Chrome 窗口里：输入运单序号 → 点 Track shipment
echo 完成后本窗口会自动显示查询结果。
echo.

curl -s -X POST "http://127.0.0.1:%PORT%/api/workbench/shipments/%AWB%/manual-check" ^
    -H "Content-Type: application/json" ^
    -d "{\"window_seconds\":600}" ^
    -m 720

echo.
echo.
echo ---- 上面是查询结果（JSON）----
echo 若看到 batches 与 is_split:true，说明分批已入库，企微分批通知也已发出。
echo 若提示超时，请重新运行本脚本再点一次。
pause
