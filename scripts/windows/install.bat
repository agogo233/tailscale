@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale Windows amd64 installer ===
echo.

rem Require Administrator privileges.
fltmc >nul 2>&1
if not errorlevel 1 goto admin_ok
net session >nul 2>&1
if not errorlevel 1 goto admin_ok
goto no_admin
:admin_ok

if not exist "tailscaled.exe" goto missing_tailscaled
if not exist "wintun.dll" goto missing_wintun

rem Registering is not idempotent, so skip it when the service exists.
sc query Tailscale >nul 2>&1
if errorlevel 1 goto do_install
echo The Tailscale service is already installed; skipping registration.
goto ensure_started

:do_install
echo Registering the Tailscale service...
tailscaled.exe install-system-daemon
if errorlevel 1 goto install_failed

:ensure_started
rem The Tailscale service is known to exist here (guarded above), so a failed
rem "sc query" can only mean "not running"; its stderr is discarded above.
sc query Tailscale 2>nul | findstr /C:"RUNNING" >nul 2>&1
if not errorlevel 1 goto already_running

rem Re-enable the autostart type if the service was disabled, for example
rem by migrate-official.bat; "net start" refuses to start a disabled service.
sc qc Tailscale 2>nul | findstr /C:"DISABLED" >nul 2>&1
if not errorlevel 1 goto reenable
goto start_service

:reenable
echo Re-enabling the Tailscale service autostart...
sc config Tailscale start= auto
if errorlevel 1 goto reenable_failed

:start_service
echo Starting the Tailscale service...
net start Tailscale
set _tries=0
:wait_start
sc query Tailscale 2>nul | findstr /C:"RUNNING" >nul 2>&1
if not errorlevel 1 goto started
set /a _tries+=1
if %_tries% geq 10 goto start_failed
timeout /t 1 /nobreak >nul
goto wait_start

:started
echo The Tailscale service is running.
goto done

:already_running
rem Re-enable the autostart type even when the service is running if it was
rem disabled (for example by migrate-official.bat), so it starts again after
rem a reboot. Changing the start type does not affect the running service.
sc qc Tailscale 2>nul | findstr /C:"DISABLED" >nul 2>&1
if not errorlevel 1 goto reenable
echo The Tailscale service is already running.

:done
echo.
echo Install complete.
echo To sign in, open a terminal and run:
echo     "%~dp0tailscale.exe" up
echo No administrator privileges are needed for tailscale commands.
echo.
pause
exit /b 0

:no_admin
echo ERROR: Please run this script as Administrator.
pause
exit /b 1

:missing_tailscaled
echo ERROR: tailscaled.exe not found next to this script.
echo Keep the whole extracted folder together, then run install.bat from it.
pause
exit /b 1

:missing_wintun
echo ERROR: wintun.dll not found next to this script (required).
echo Keep the whole extracted folder together; re-extract if needed.
pause
exit /b 1

:install_failed
echo ERROR: Failed to register the Tailscale service.
pause
exit /b 1

:start_failed
echo ERROR: The Tailscale service did not start.
echo Current service state:
sc query Tailscale 2>nul
echo If the service was registered from an older folder, run "sc delete Tailscale"
echo and re-run this script. Otherwise, check Event Viewer, Windows Logs, System.
pause
exit /b 1

:reenable_failed
echo ERROR: Could not re-enable the Tailscale service (sc config start= auto failed).
echo Check the service state in Event Viewer, Windows Logs, System.
pause
exit /b 1
