@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale Windows amd64 portable mode ===
echo.

fltmc >nul 2>&1
if not errorlevel 1 goto admin_ok
net session >nul 2>&1
if not errorlevel 1 goto admin_ok
goto no_admin
:admin_ok

if not exist "tailscaled.exe" goto missing_tailscaled

set "MODE=wintun"
set "TUN_FLAG="
if /i "%~1"=="" goto args_ok
if /i "%~1"=="userspace" goto arg_userspace
goto bad_args
:arg_userspace
set "MODE=userspace"
set "TUN_FLAG=--tun=userspace-networking"
:args_ok
if not "%~2"=="" goto bad_args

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

tasklist /FI "IMAGENAME eq tailscaled.exe" /NH 2>nul | findstr /I "tailscaled.exe" >nul 2>&1
if not errorlevel 1 goto already_running

if not exist "state\" mkdir "state"
if not exist "state\" goto state_failed

echo Starting tailscaled in portable mode (state: "%~dp0state")...
echo In another terminal run:
echo     "%~dp0tailscale.exe" up
echo Before closing this window, run:
echo     "%~dp0tailscale.exe" down
echo.

"%~dp0tailscaled.exe" --statedir "%~dp0state" %TUN_FLAG%
set "EXIT_CODE=%ERRORLEVEL%"

echo.
echo tailscaled exited with code %EXIT_CODE%.
pause
exit /b %EXIT_CODE%

:no_admin
echo ERROR: Please run this script as Administrator.
pause
exit /b 1

:bad_args
echo Usage: portable.bat [userspace]
pause
exit /b 2

:missing_tailscaled
echo ERROR: tailscaled.exe not found next to this script.
pause
exit /b 1

:missing_wintun
echo ERROR: wintun.dll not found next to this script (required for default mode).
echo Use "portable.bat userspace" to run without wintun.dll.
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

:already_running
echo ERROR: A tailscaled.exe process is already running.
echo Stop the existing tailscaled.exe process first (for example, run "tailscale down" and close its window).
pause
exit /b 1

:state_failed
echo ERROR: Failed to create the state directory "%~dp0state".
echo Extract this folder to a writable location and try again.
pause
exit /b 1
