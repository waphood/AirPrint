@echo off
powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0Uninstall.ps1"
set "uninstallResult=%ERRORLEVEL%"
pause
exit /b %uninstallResult%
