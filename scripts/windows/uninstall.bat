@echo off
setlocal
cd /d "%~dp0"

net stop Tailscale 2>nul
tailscaled.exe uninstall-system-daemon

echo Uninstall complete.
pause
