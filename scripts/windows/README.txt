Tailscale Windows amd64 安装说明

版本: @VERSION@
系统要求: Windows 10 或 Windows Server 2016 及以上

安装:
  1. 以管理员身份双击运行 install.bat
  2. 运行: tailscale up  登录 Tailscale

卸载:
  以管理员身份运行 uninstall.bat

兜底方案:
  如果 wintun.dll 加载失败，使用用户态网络模式:
  tailscaled.exe --tun=userspace-networking

服务名: Tailscale
