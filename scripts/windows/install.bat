@echo off
setlocal
cd /d "%~dp0"

echo === Tailscale Windows amd64 installer ===

rem Require Administrator privileges.
net session >nul 2>&1
if %errorlevel% neq 0 (
    echo ERROR: Please run this script as Administrator.
    pause
    exit /b 1
)

rem Register tailscaled as the "Tailscale" Windows service.
tailscaled.exe install-system-daemon
if %errorlevel% neq 0 (
    echo ERROR: Failed to install the Tailscale service.
    pause
    exit /b 1
)

net start Tailscale
if %errorlevel% neq 0 (
    echo NOTE: Service may already be running. Please verify manually.
)

echo.
echo Install complete.
echo Run: tailscale up   to sign in to Tailscale
pause
