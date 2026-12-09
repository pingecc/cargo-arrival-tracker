@echo off
REM ============================================================
REM  arrival-tracker  one-click deploy (Windows build -> WSL upload)
REM
REM  Usage:
REM    deploy.bat                build + deploy (asks to confirm)
REM    deploy.bat -Yes           no confirmation
REM    deploy.bat -DryRun        print plan only
REM    deploy.bat -Test          run go test ./... before deploy
REM    deploy.bat -Message ".."  custom git commit message (auto-commit is on)
REM    deploy.bat -NoCommit      skip the automatic git commit
REM    deploy.bat -Rollback      roll back to latest backup
REM    deploy.bat -ListBackups   list backups on server
REM    deploy.bat -KeepBackups 5 keep only the latest 5 backups (default 2, 0 = keep all)
REM    deploy.bat -SetupSsh      one-time ssh key setup
REM    deploy.bat -CleanStray    clean stray binaries on server
REM
REM  All args are passed through to tools\deploy.ps1
REM  (Chinese output comes from the PowerShell script).
REM ============================================================

setlocal
chcp 65001 >nul

powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0tools\deploy.ps1" %*
set "RC=%ERRORLEVEL%"

REM keep the window open when double-clicked (no args)
if "%~1"=="" pause

exit /b %RC%