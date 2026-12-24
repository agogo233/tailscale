Tailscale Windows amd64 便携版说明

版本: @VERSION@
系统要求: Windows 10 x64 / Windows Server 2016 x64 及以上

同一份压缩包提供三种使用方式，三选一，不能同时运行:

  方案 A: 服务模式 (长期使用; 开机自动启动)
  方案 B: 便携模式 (随开随用; 关窗即停; 停止后可整体移动目录)
  方案 C: 便携图形模式 (托盘图标 + 浏览器界面; 后台运行无窗口)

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
    （可用 migrate-official.bat 复用官方客户端登录状态，见下文）
  - 退出前先运行 ".\tailscale.exe down" 再关闭窗口，避免残留网络设置
  - 清理: 先 down 并关窗，再删除本目录 state\ 文件夹
    （删除后将丢失节点身份，下次需重新登录）
  - 若本机已安装 Tailscale 服务且正在运行、或启动类型未禁用，portable.bat
    会拒绝启动；先停止并禁用服务自启（保留官方安装，见下文），或运行 uninstall.bat
  - 若服务模式因 wintun 无法启动，可先停止并禁用服务自启，再用
    portable.bat userspace（需重新登录）

模式切换:
  - 服务模式 -> 便携模式: 先以管理员身份运行 uninstall.bat，再运行 portable.bat
    （也可保留安装: 停止并禁用服务自启后直接运行便携版，见下文迁移说明）
  - 便携模式 -> 服务模式: 先 ".\tailscale.exe down" 并关闭窗口，再运行 install.bat

方案 C: 便携图形模式 (托盘 + 浏览器)
  1. 解压到可写目录（不要放在 Program Files、只读介质或公共可写目录）
  2. 以管理员身份运行 portable-gui.bat
     - 默认使用 wintun 虚拟网卡（需要同目录的 wintun.dll）
     - 或运行 portable-gui.bat userspace 改用用户态网络
     - 可选第二个参数指定 Web 端口: portable-gui.bat userspace 9089
  3. 启动后:
     - 无任何控制台窗口常驻; tailscaled 在后台运行
     - 系统托盘出现 Tailscale 图标（连接/断开/出口节点/复制 IP）
     - 浏览器自动打开 http://localhost:9088 登录页
  4. 首次使用: 在 Web 页面填写 Headscale 控制服务器 URL 并完成登录
  5. 完全退出: 托盘图标右键 -> Quit
     - 自动断开连接并停止 tailscaled
  - 节点身份与配置保存在本目录 state\ 下，与方案 B 共享同一份身份
  - 与方案 B 不可同时运行
  - 日志: state\portable-tray.log（助手）、state\tailscaled.log（守护进程）
  - 若 portable-tray 被强制终止，tailscaled 可能残留; 下次运行
    portable-gui.bat 会自动检测并清理本目录的残留进程
  - 若本机已安装 Tailscale 服务且正在运行、或启动类型未禁用，
    portable-gui.bat 会拒绝启动；先停止并禁用服务自启（保留官方安装，见下文），
    或运行 uninstall.bat
  - Web 界面仅支持登录和状态查看; 连接/断开/出口节点管理请用托盘菜单

复用官方 Windows 客户端登录状态 (保留官方安装):
  1. 确认官方客户端已登录至少一次
     （状态文件: %ProgramData%\Tailscale\server-state.conf）
  2. 退出官方托盘程序（tailscale-ipn.exe），以管理员身份运行 migrate-official.bat
     - 停止官方 "Tailscale" 服务并禁用其开机自启（不卸载官方客户端）
     - 若便携 state\tailscaled.state 已存在且无 tailscaled.state.bak，
       先备份为 tailscaled.state.bak
     - 复制官方状态到本目录 state\tailscaled.state
  3. 运行 portable-gui.bat 或 portable.bat，直接沿用官方登录身份
  注意:
  - 官方服务与便携模式不能同时运行（会争用本地管道，且同一节点身份不能同时在线）
  - 请先退出官方托盘程序（tailscale-ipn.exe），避免它重新拉起服务；
    migrate-official.bat 检测到该进程会中止
  - 若官方状态经 TPM 封装，便携 tailscaled 首次启动会在本机自动解封为明文
    状态（state\tailscaled.state 与 tailscaled.state.bak 含机器/节点密钥，
    请妥善保管目录）
  - 便携状态是独立副本: 便携模式下的变更不会自动同步回官方状态
  - 切回官方客户端: 先退出便携模式（托盘 Quit 或 down 并关窗），确认官方
    服务处于停止状态，备份原 server-state.conf 后将 state\tailscaled.state
    复制回 %ProgramData%\Tailscale\server-state.conf，再以管理员运行:
      sc config Tailscale start= auto
      net start Tailscale
  - 官方客户端或系统更新可能把服务启动类型改回自动；重启后确认服务未运行

其他说明:
  - tailscale 命令无需管理员提权，任何本地用户均可运行
    （多用户场景: 各用户以自己的 Tailscale 账号登录）
  - 二进制未做代码签名，SmartScreen 可能提示未知发布者，属预期现象
    （wintun.dll 为官方签名构建）
  - 使用 wintun 方式后，wintun 驱动(wintun.sys)保留在系统中: 按需加载、不会自启，无害
  - 若系统策略启用了状态加密或硬件证明，便携 state\ 目录换到其他电脑可能无法读取
  - 服务名: Tailscale
