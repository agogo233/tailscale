@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale Windows amd64 portable GUI mode ===
echo.

fltmc >nul 2>&1
if not errorlevel 1 goto admin_ok
net session >nul 2>&1
if not errorlevel 1 goto admin_ok
goto no_admin
:admin_ok

if not exist "tailscaled.exe" goto missing_tailscaled
if not exist "portable-tray.exe" goto missing_tray

set "MODE=wintun"
set "TRAY_FLAG="
if /i "%~1"=="" goto args_ok
if /i "%~1"=="userspace" goto arg_userspace
goto bad_args
:arg_userspace
set "MODE=userspace"
set "TRAY_FLAG=-userspace"
:args_ok

set "PORT=9088"
if not "%~2"=="" set "PORT=%~2"
if not "%~3"=="" goto bad_args

if /i "%MODE%"=="userspace" goto skip_wintun
if not exist "wintun.dll" goto missing_wintun
:skip_wintun

sc query Tailscale >nul 2>&1
if errorlevel 1 goto service_check_done
sc query Tailscale 2>nul | findstr /C:"STOPPED" >nul 2>&1
if errorlevel 1 goto service_running
sc qc Tailscale 2>nul | findstr /C:"DISABLED" >nul 2>&1
if errorlevel 1 goto service_enabled
echo NOTE: The Tailscale service is installed but stopped and disabled.
echo       Close the official Tailscale tray app and do not start the service
echo       while portable mode is running.
echo.
:service_check_done

rem Kill only tailscaled.exe whose executable path is inside this directory.
powershell -NoProfile -Command "$p = Get-Process tailscaled -ErrorAction SilentlyContinue | Where-Object { $_.Path -and $_.Path.StartsWith('%~dp0', 'OrdinalIgnoreCase') }; if ($p) { $p | Stop-Process -Force; Write-Host 'Killed leftover tailscaled.exe from this directory' }"

echo Starting portable tray (port %PORT%)...
start "" "%~dp0portable-tray.exe" -port %PORT% %TRAY_FLAG%
exit /b 0

:no_admin
echo ERROR: Please run this script as Administrator.
pause
exit /b 1

:bad_args
echo Usage: portable-gui.bat [userspace] [port]
echo   port defaults to 9088
pause
exit /b 2

:missing_tailscaled
echo ERROR: tailscaled.exe not found next to this script.
pause
exit /b 1

:missing_tray
echo ERROR: portable-tray.exe not found next to this script.
pause
exit /b 1

:missing_wintun
echo ERROR: wintun.dll not found next to this script (required for default mode).
echo Use "portable-gui.bat userspace" to run without wintun.dll.
pause
exit /b 1

:service_running
echo ERROR: The Tailscale service is installed and not stopped.
echo Stop and disable it first (Administrator terminal):
echo     sc stop Tailscale
echo     sc config Tailscale start= disabled
echo Then re-run this script (the official service may stay installed).
echo Or run migrate-official.bat to copy the official login state first.
pause
exit /b 1

:service_enabled
echo ERROR: The Tailscale service is installed but not disabled.
echo Disable its startup first (Administrator terminal):
echo     sc config Tailscale start= disabled
echo Then re-run this script (the official service may stay installed).
pause
exit /b 1
