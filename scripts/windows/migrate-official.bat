@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale portable: migrate official login state ===
echo.

fltmc >nul 2>&1
if not errorlevel 1 goto admin_ok
net session >nul 2>&1
if not errorlevel 1 goto admin_ok
goto no_admin
:admin_ok

set "MODE=migrate"
if /i "%~1"=="" goto mode_ok
if /i "%~1"=="fix-owner" goto mode_fix
goto bad_args
:mode_fix
set "MODE=fix-owner"
:mode_ok

set "OFFICIAL_STATE=%ProgramData%\Tailscale\server-state.conf"
set "PORTABLE_STATE=%~dp0state\tailscaled.state"
set "PS1=%~dp0fix-profile-owner.ps1"

if not exist "%PS1%" goto missing_ps1

if /i "%MODE%"=="fix-owner" goto fix_owner

if not exist "%OFFICIAL_STATE%" goto no_official_state

tasklist /FI "IMAGENAME eq tailscale-ipn.exe" /NH 2>nul | findstr /I "tailscale-ipn.exe" >nul 2>&1
if not errorlevel 1 goto official_tray_running
tasklist /FI "IMAGENAME eq portable-tray.exe" /NH 2>nul | findstr /I "portable-tray.exe" >nul 2>&1
if not errorlevel 1 goto portable_running

sc query Tailscale >nul 2>&1
if "%errorlevel%"=="1060" goto service_done
if errorlevel 1 goto query_failed

sc query Tailscale 2>nul | findstr /C:"STOPPED" >nul 2>&1
if not errorlevel 1 goto service_stopped

echo Stopping the Tailscale service...
sc stop Tailscale >nul 2>&1
set _tries=0
:wait_stop
sc query Tailscale 2>nul | findstr /C:"STOPPED" >nul 2>&1
if not errorlevel 1 goto service_stopped
set /a _tries+=1
if %_tries% geq 20 goto stop_failed
timeout /t 1 /nobreak >nul
goto wait_stop

:service_stopped
echo Disabling Tailscale service auto-start...
sc config Tailscale start= disabled >nul 2>&1
if errorlevel 1 goto disable_failed
:service_done

tasklist /FI "IMAGENAME eq tailscaled.exe" /NH 2>nul | findstr /I "tailscaled.exe" >nul 2>&1
if not errorlevel 1 goto portable_running

sc query Tailscale >nul 2>&1
if "%errorlevel%"=="1060" goto service_recheck_done
if errorlevel 1 goto query_failed
sc query Tailscale 2>nul | findstr /C:"STOPPED" >nul 2>&1
if errorlevel 1 goto service_restarted
:service_recheck_done

if not exist "state\" mkdir "state"
if not exist "state\" goto state_failed

if not exist "%PORTABLE_STATE%" goto copy_state
if exist "%PORTABLE_STATE%.bak" goto keep_bak
echo Backing up existing portable state to tailscaled.state.bak...
copy /y "%PORTABLE_STATE%" "%PORTABLE_STATE%.bak" >nul
if errorlevel 1 goto copy_failed
goto copy_state
:keep_bak
echo Keeping existing backup "tailscaled.state.bak".
:copy_state

echo Copying official state to the portable state directory...
copy /y "%OFFICIAL_STATE%" "%PORTABLE_STATE%.tmp" >nul
if errorlevel 1 goto copy_failed

echo Normalizing profile ownership for the current Windows user...
powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" "%PORTABLE_STATE%.tmp"
set "_ps_rc=%errorlevel%"
if "%_ps_rc%"=="2" goto migrate_sealed
if not "%_ps_rc%"=="0" goto ps_failed
goto service_check_before_move

:migrate_sealed
echo NOTE: The state file is TPM-sealed; profile owner normalization was skipped.
echo Start portable mode once on this machine so tailscaled unseals it, quit portable
echo mode, then run "migrate-official.bat fix-owner" if profiles are missing.
echo.

:service_check_before_move
sc query Tailscale >nul 2>&1
if "%errorlevel%"=="1060" goto move_state
if errorlevel 1 goto query_failed
sc query Tailscale 2>nul | findstr /C:"STOPPED" >nul 2>&1
if errorlevel 1 goto service_restarted

:move_state
move /y "%PORTABLE_STATE%.tmp" "%PORTABLE_STATE%" >nul
if errorlevel 1 goto copy_failed

echo.
echo Done. The official service (if installed) remains installed but stopped and disabled.
echo Review the profile summary above. Run portable-gui.bat (or portable.bat) to use the migrated login state.
echo If only 1 profile was listed but the official client has more identities, quit the official
echo tray app and re-run this script after updating the official state.
echo Do not start the official service or tray app while portable mode is running.
echo.
pause
exit /b 0

:fix_owner
powershell -NoProfile -Command "$p = Get-Process tailscaled -ErrorAction SilentlyContinue | Where-Object { $_.Path -and $_.Path.StartsWith('%~dp0', 'OrdinalIgnoreCase') }; if ($p) { exit 1 } else { exit 0 }"
if errorlevel 1 goto portable_running
tasklist /FI "IMAGENAME eq portable-tray.exe" /NH 2>nul | findstr /I "portable-tray.exe" >nul 2>&1
if not errorlevel 1 goto portable_running

if not exist "%PORTABLE_STATE%" goto no_portable_state
if exist "%PORTABLE_STATE%.owner.bak" goto keep_owner_bak
echo Backing up existing portable state to tailscaled.state.owner.bak...
copy /y "%PORTABLE_STATE%" "%PORTABLE_STATE%.owner.bak" >nul
if errorlevel 1 goto backup_failed
goto run_owner_fix
:keep_owner_bak
echo Keeping existing backup "tailscaled.state.owner.bak".
:run_owner_fix

echo Normalizing profile ownership in the portable state...
powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" "%PORTABLE_STATE%"
set "_ps_rc=%errorlevel%"
if "%_ps_rc%"=="2" goto owner_sealed
if not "%_ps_rc%"=="0" goto ps_failed

echo.
echo Done. The portable state file was updated for the current Windows user.
echo Run portable-gui.bat (or portable.bat) and check the available profiles.
echo.
pause
exit /b 0

:no_admin
echo ERROR: Please run this script as Administrator.
pause
exit /b 1

:bad_args
echo Usage: migrate-official.bat [fix-owner]
pause
exit /b 2

:missing_ps1
echo ERROR: fix-profile-owner.ps1 not found next to this script.
echo Re-extract the complete package.
pause
exit /b 1

:no_official_state
echo ERROR: Official Tailscale state not found:
echo     %OFFICIAL_STATE%
echo Log in with the official Tailscale client first.
pause
exit /b 1

:no_portable_state
echo ERROR: Portable Tailscale state not found:
echo     %PORTABLE_STATE%
echo Run migrate-official.bat first, or start portable mode once and log in.
pause
exit /b 1

:query_failed
echo ERROR: Failed to query the Tailscale service state.
echo Check "sc query Tailscale" manually, then re-run this script.
pause
exit /b 1

:stop_failed
echo ERROR: Timed out waiting for the Tailscale service to stop.
echo Stop it manually with "sc stop Tailscale" and re-run this script.
pause
exit /b 1

:disable_failed
echo ERROR: Failed to disable the Tailscale service auto-start.
echo Run "sc config Tailscale start= disabled" manually and re-run this script.
pause
exit /b 1

:official_tray_running
echo ERROR: The official Tailscale tray app (tailscale-ipn.exe) is running.
echo Quit it from the tray icon menu, then re-run this script.
pause
exit /b 1

:service_restarted
echo ERROR: The Tailscale service started again while copying state.
echo Stop it and disable auto-start, then re-run this script.
pause
exit /b 1

:portable_running
echo ERROR: A tailscaled.exe or portable-tray.exe process is still running.
echo Exit portable mode first (tray icon right-click -^> Quit, or "tailscale down"
echo and close the portable.bat window), then re-run this script.
pause
exit /b 1

:state_failed
echo ERROR: Failed to create the state directory "%~dp0state".
echo Extract this folder to a writable location and try again.
pause
exit /b 1

:backup_failed
echo ERROR: Failed to back up the portable state file.
echo Make sure you have write access to "%~dp0state".
pause
exit /b 1

:owner_sealed
echo ERROR: The portable state file is TPM-sealed and cannot be normalized yet.
echo Start portable mode once on this machine to unseal it, quit portable mode
echo (tray icon right-click -^> Quit), then re-run: migrate-official.bat fix-owner
pause
exit /b 1

:ps_failed
del /f /q "%PORTABLE_STATE%.tmp" >nul 2>&1
del /f /q "%PORTABLE_STATE%.tmp.owner.tmp" >nul 2>&1
del /f /q "%PORTABLE_STATE%.owner.tmp" >nul 2>&1
echo ERROR: Failed to normalize profile ownership in the state file.
echo See the PowerShell error above. The existing state was not replaced.
if exist "%PORTABLE_STATE%.bak" echo If needed, restore the previous portable state from state\tailscaled.state.bak.
if exist "%PORTABLE_STATE%.owner.bak" echo If needed, restore the previous portable state from state\tailscaled.state.owner.bak.
pause
exit /b 1

:copy_failed
del /f /q "%PORTABLE_STATE%.tmp" >nul 2>&1
echo ERROR: Failed to copy the state file.
echo Make sure the Tailscale service is stopped and you have Administrator rights.
if exist "%PORTABLE_STATE%.bak" echo If needed, restore the previous portable state from state\tailscaled.state.bak.
pause
exit /b 1
