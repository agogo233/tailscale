Tailscale Windows amd64 便携版说明

版本: @VERSION@
系统要求: Windows 10 x64 / Windows Server 2016 x64 及以上

安装:
  1. 解压整个目录（保持目录完整，不要只拷贝其中个别文件）
  2. 以管理员身份运行 install.bat
     - 会注册指向本目录 tailscaled.exe 的 "Tailscale" 服务并启动
     - 重复运行 install.bat 是安全的（已安装时跳过注册）
  3. 安装完成后，在本目录打开终端运行:
       .\tailscale.exe up
     登录 Tailscale

使用说明:
  - tailscale 命令无需管理员提权，任何本地用户均可运行
    （多用户场景: 各用户以自己的 Tailscale 账号登录）
  - 二进制未做代码签名，SmartScreen 可能提示未知发布者，属预期现象
    （wintun.dll 为官方签名构建）
  - 服务注册的是本目录的绝对路径。移动或删除本目录前请先卸载；
    若目录已丢失，用管理员终端执行:
      sc delete Tailscale

卸载:
  以管理员身份运行 uninstall.bat
  - 默认保留节点身份与配置: %ProgramData%\Tailscale
    （重装沿用原身份; 运行 "uninstall.bat /clean" 可一并删除）
  - 本目录下的 exe/dll 文件请手动删除
  - wintun 驱动(wintun.sys)保留在系统中: 按需加载、不会自启，无害

兜底方案:
  若服务因 wintun.dll 加载失败无法启动，可改用用户态网络模式:
  1. 停止服务并禁用其自动启动（否则服务随开机反复启动并抢占管道）:
       sc stop Tailscale
       sc config Tailscale start= disabled
  2. 以管理员身份运行:
       .\tailscaled.exe --tun=userspace-networking

服务名: Tailscale
