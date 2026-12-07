@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale Windows amd64 uninstaller ===

rem Require Administrator privileges.
fltmc >nul 2>&1
if not errorlevel 1 goto admin_ok
net session >nul 2>&1
if not errorlevel 1 goto admin_ok
goto no_admin
:admin_ok

set "CLEAN=0"
if /i "%~1"=="/clean" set "CLEAN=1"
if /i "%~1"=="clean" set "CLEAN=1"

if not exist "tailscaled.exe" goto no_exe

net stop Tailscale >nul 2>&1
rem stderr is only useful when the service exists; the sc checks below
rem decide the outcome, and it would clash with the "not installed" message.
tailscaled.exe uninstall-system-daemon 2>nul

rem Verify the outcome; fall back to sc if the service survived.
sc query Tailscale >nul 2>&1
if errorlevel 1 goto removed
echo The Tailscale service still exists; trying the sc fallback...
sc stop Tailscale >nul 2>&1
sc delete Tailscale >nul 2>&1
sc query Tailscale >nul 2>&1
if errorlevel 1 goto removed
goto stuck

:no_exe
echo WARN: tailscaled.exe not found; removing the service via sc only.
sc stop Tailscale >nul 2>&1
sc delete Tailscale >nul 2>&1
sc query Tailscale >nul 2>&1
if errorlevel 1 goto removed
goto stuck

:removed
echo The Tailscale service was removed, or was not installed.
if "%CLEAN%"=="1" goto do_clean
echo Node identity and config kept in: "%ProgramData%\Tailscale"
echo Run "uninstall.bat /clean" to delete them too.
goto done

:do_clean
if not exist "%ProgramData%\Tailscale" goto clean_nothing
echo Removing state in: "%ProgramData%\Tailscale"
if exist "%ProgramData%\Tailscale" rd /s /q "%ProgramData%\Tailscale"
if exist "%ProgramData%\Tailscale" (
    echo WARN: some state files could not be removed, possibly locked. Reboot and retry.
) else (
    echo State removed.
)
goto done

:clean_nothing
echo No state directory found, nothing to remove.
goto done

:done
echo.
echo Uninstall complete.
pause
exit /b 0

:stuck
echo ERROR: Could not remove the Tailscale service.
sc query Tailscale 2>nul
echo Try again after a reboot.
pause
exit /b 1

:no_admin
echo ERROR: Please run this script as Administrator.
pause
exit /b 1
