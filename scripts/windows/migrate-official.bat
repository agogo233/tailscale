@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale portable: migrate official login state ===
echo.

set "MODE=migrate"
if /i "%~1"=="" goto mode_ok
if /i "%~1"=="fix-owner" goto mode_fix
if /i "%~1"=="inspect" goto mode_inspect
goto bad_args
:mode_fix
set "MODE=fix-owner"
goto mode_ok
:mode_inspect
set "MODE=inspect"
:mode_ok
if not "%~2"=="" goto bad_args
if /i "%MODE%"=="inspect" goto admin_ok

fltmc >nul 2>&1
if not errorlevel 1 goto admin_ok
net session >nul 2>&1
if not errorlevel 1 goto admin_ok
goto no_admin
:admin_ok

set "HELPER=%~dp0portable-tray.exe"
set "OFFICIAL_STATE=%ProgramData%\Tailscale\server-state.conf"
set "PORTABLE_STATE=%~dp0state\tailscaled.state"
set "MIGRATE_LOG=%~dp0state\migrate.log"

if not exist "%HELPER%" goto missing_helper

if /i "%MODE%"=="fix-owner" goto fix_owner
if /i "%MODE%"=="inspect" goto inspect_state

if not exist "%OFFICIAL_STATE%" goto no_official_state

tasklist /FI "IMAGENAME eq tailscale-ipn.exe" /NH 2>nul | findstr /I "tailscale-ipn.exe" >nul 2>&1
if not errorlevel 1 goto official_tray_running
tasklist /FI "IMAGENAME eq portable-tray.exe" /NH 2>nul | findstr /I "portable-tray.exe" >nul 2>&1
if not errorlevel 1 goto portable_running
set "SERVICE_RUNNING=0"
set "TS_COUNT=0"
sc query Tailscale >nul 2>&1
if "%errorlevel%"=="1060" goto service_check_initial
if errorlevel 1 goto query_failed
sc query Tailscale 2>nul | findstr /C:"RUNNING" >nul 2>&1
if not errorlevel 1 set "SERVICE_RUNNING=1"
:service_check_initial
for /f %%C in ('tasklist /FI "IMAGENAME eq tailscaled.exe" /NH 2^>nul ^| find /C /I "tailscaled.exe"') do set "TS_COUNT=%%C"
if "%SERVICE_RUNNING%"=="0" if not "%TS_COUNT%"=="0" goto portable_running
if "%SERVICE_RUNNING%"=="1" if not "%TS_COUNT%"=="0" if not "%TS_COUNT%"=="1" goto portable_running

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

if not exist "%PORTABLE_STATE%" goto run_migration
if exist "%PORTABLE_STATE%.bak" goto keep_bak
echo Backing up existing portable state to tailscaled.state.bak...
copy /y "%PORTABLE_STATE%" "%PORTABLE_STATE%.bak" >nul
if errorlevel 1 goto backup_failed
goto run_migration
:keep_bak
echo Keeping existing backup "tailscaled.state.bak".
:run_migration

echo WARNING: This migration rewrites profile ownership in the portable
echo          state to the CURRENT Windows account. If you are running this
echo          script as a different Administrator account than the one you
echo          normally use, the migrated identities will be owned by (and
echo          only visible to) the current account.
set "CONFIRM="
set /p CONFIRM="Continue with the migration? [y/N]: "
if /i not "%CONFIRM%"=="y" goto aborted_by_user
echo.

del /f /q "%PORTABLE_STATE%.tmp" >nul 2>&1
del /f /q "%MIGRATE_LOG%" >nul 2>&1
echo Migrating official state and normalizing profile ownership for the current Windows user...
"%HELPER%" -migrate-state "%OFFICIAL_STATE%" "%PORTABLE_STATE%.tmp"
set "_tool_rc=%errorlevel%"
if exist "%MIGRATE_LOG%" type "%MIGRATE_LOG%"
if not "%_tool_rc%"=="0" goto migrate_failed

:service_check_before_move
sc query Tailscale >nul 2>&1
if "%errorlevel%"=="1060" goto move_state
if errorlevel 1 goto query_failed
sc query Tailscale 2>nul | findstr /C:"STOPPED" >nul 2>&1
if errorlevel 1 goto service_restarted

:move_state
move /y "%PORTABLE_STATE%.tmp" "%PORTABLE_STATE%" >nul
if errorlevel 1 goto migrate_failed

echo.
echo Done. The official service (if installed) remains installed but stopped and disabled.
echo Review the profile summary above. Run portable-gui.bat (or portable.bat) to use the migrated login state.
echo If only 1 profile was listed but the official client has more identities, make sure the official
echo client created separate accounts (Add account / "tailscale login --login-server ..."), not only
echo changed the current server, then quit its tray app and re-run this script.
echo Do not start the official service or tray app while portable mode is running.
echo.
pause
exit /b 0

:fix_owner
tasklist /FI "IMAGENAME eq tailscaled.exe" /NH 2>nul | findstr /I "tailscaled.exe" >nul 2>&1
if not errorlevel 1 goto portable_running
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

echo WARNING: The ownership fix rewrites profile ownership in the portable
echo          state to the CURRENT Windows account. If you are running this
echo          script as a different Administrator account than the one you
echo          normally use, the fixed identities will be owned by (and only
echo          visible to) the current account.
set "CONFIRM="
set /p CONFIRM="Continue with the ownership fix? [y/N]: "
if /i not "%CONFIRM%"=="y" goto aborted_by_user
echo.

del /f /q "%MIGRATE_LOG%" >nul 2>&1
echo Normalizing profile ownership in the portable state...
"%HELPER%" -fix-state "%PORTABLE_STATE%"
set "_tool_rc=%errorlevel%"
if exist "%MIGRATE_LOG%" type "%MIGRATE_LOG%"
if not "%_tool_rc%"=="0" goto fix_failed

echo.
echo Done. The portable state file was updated for the current Windows user.
echo Run portable-gui.bat (or portable.bat) and check the available profiles.
echo.
pause
exit /b 0

:inspect_state
if not exist "%PORTABLE_STATE%" goto no_portable_state
del /f /q "%MIGRATE_LOG%" >nul 2>&1
echo Inspecting portable state (read-only)...
"%HELPER%" -inspect-state "%PORTABLE_STATE%"
set "_tool_rc=%errorlevel%"
if exist "%MIGRATE_LOG%" type "%MIGRATE_LOG%"
if not "%_tool_rc%"=="0" goto inspect_failed
echo.
pause
exit /b 0

:no_admin
echo ERROR: Please run this script as Administrator (right-click -^> Run as administrator).
pause
exit /b 1

:bad_args
echo Usage: migrate-official.bat [fix-owner ^| inspect]
pause
exit /b 2

:missing_helper
echo ERROR: portable-tray.exe not found next to this script.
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
echo Run "sc config Tailscale start= disabled" manually, then re-run this script.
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
echo If the official Tailscale service is running, stop it with "sc stop Tailscale" first.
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

:migrate_failed
del /f /q "%PORTABLE_STATE%.tmp" >nul 2>&1
echo ERROR: Failed to migrate or normalize the state file. The existing portable state was not replaced.
echo See the migration output above for details.
if exist "%PORTABLE_STATE%.bak" echo If needed, restore the previous portable state from state\tailscaled.state.bak.
pause
exit /b 1

:fix_failed
echo ERROR: Failed to normalize the portable state file.
echo See the output above for details; the backup was left untouched.
if exist "%PORTABLE_STATE%.owner.bak" echo If needed, restore the previous portable state from state\tailscaled.state.owner.bak.
pause
exit /b 1

:inspect_failed
echo ERROR: Failed to inspect the portable state file.
echo See the output above for details.
pause
exit /b 1

:aborted_by_user
echo.
echo Aborted. Nothing was changed.
pause
exit /b 1
