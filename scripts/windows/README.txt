Tailscale Windows amd64 便携版说明

版本: @VERSION@
系统要求: Windows 10 x64 / Windows Server 2016 x64 及以上

同一份压缩包提供两种使用方式，二选一，不能同时运行:

  方案 A: 服务模式 (长期使用; 开机自动启动)
  方案 B: 便携模式 (随开随用; 关窗即停; 停止后可整体移动目录)

方案 A: 服务模式
  1. 解压整个目录（保持目录完整，不要只拷贝其中个别文件）
  2. 以管理员身份运行 install.bat
     - 会注册指向本目录 tailscaled.exe 的 "Tailscale" 服务并启动
     - 重复运行 install.bat 是安全的（已安装时跳过注册）
  3. 安装完成后，在本目录打开终端运行:
       .\tailscale.exe up
     登录 Tailscale
  - 服务为开机自动启动
  - 服务注册的是本目录的绝对路径。移动或删除本目录前请先卸载；
    若目录已丢失，用管理员终端执行:
      sc delete Tailscale
  - 卸载: 以管理员身份运行 uninstall.bat
    - 默认保留节点身份与配置: %ProgramData%\Tailscale
      （重装沿用原身份; "uninstall.bat /clean" 可一并删除该目录）
  - 本目录下的 exe/dll 文件请手动删除

方案 B: 便携模式
  1. 解压到可写目录（不要放在 Program Files、只读介质或公共可写目录）
  2. 以管理员身份运行 portable.bat（默认 wintun 与 userspace 两种运行方式均需要管理员权限）
     - 默认使用 wintun 虚拟网卡（需要同目录的 wintun.dll）
     - 或运行 portable.bat userspace 改用用户态网络（不建虚拟网卡）
     - 前台运行；关闭窗口即停止
  3. 在另一个终端运行:
       .\tailscale.exe up
     登录 Tailscale
  - 节点身份与配置保存在本目录 state\ 下，停止后可在同一台电脑上整体移动目录
  - 不注册服务，不会开机自动启动
  - 首次使用需重新登录；与服务模式的身份相互独立
  - 退出前先运行 ".\tailscale.exe down" 再关闭窗口，避免残留网络设置
  - 清理: 先 down 并关窗，再删除本目录 state\ 文件夹
    （删除后将丢失节点身份，下次需重新登录）
  - 若本机已安装 Tailscale 服务，portable.bat 会拒绝启动；先卸载服务
  - 若服务模式因 wintun 无法启动，可先卸载服务，再用 portable.bat userspace
    （需重新登录）

两种模式切换:
  - 服务模式 -> 便携模式: 先以管理员身份运行 uninstall.bat，再运行 portable.bat
  - 便携模式 -> 服务模式: 先 ".\tailscale.exe down" 并关闭窗口，再运行 install.bat

其他说明:
  - tailscale 命令无需管理员提权，任何本地用户均可运行
    （多用户场景: 各用户以自己的 Tailscale 账号登录）
  - 二进制未做代码签名，SmartScreen 可能提示未知发布者，属预期现象
    （wintun.dll 为官方签名构建）
  - 使用 wintun 方式后，wintun 驱动(wintun.sys)保留在系统中: 按需加载、不会自启，无害
  - 若系统策略启用了状态加密或硬件证明，便携 state\ 目录换到其他电脑可能无法读取
  - 服务名: Tailscale
