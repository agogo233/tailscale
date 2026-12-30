Tailscale Windows amd64 便携版说明

版本: @VERSION@
系统要求: Windows 10/11 x64（原生管理界面需要 Direct3D 11；Windows Server 2016/无 GPU/远程桌面环境不作保证）

同一份压缩包提供三种使用方式，三选一，不能同时运行:

  方案 A: 服务模式 (长期使用; 开机自动启动)
  方案 B: 便携模式 (随开随用; 关窗即停; 停止后可整体移动目录)
  方案 C: 便携图形模式 (原生管理窗口 + 托盘图标; 后台运行无控制台)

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

方案 C: 便携图形模式 (原生管理窗口 + 托盘)
  1. 解压到可写目录（不要放在 Program Files、只读介质或公共可写目录）
  2. 以管理员身份运行 portable-gui.bat
     - 默认使用 wintun 虚拟网卡（需要同目录的 wintun.dll）
     - 或运行 portable-gui.bat userspace 改用用户态网络
     - 只接受可选的 userspace 参数；传入其他参数会提示用法错误
  3. 启动后:
     - 无任何控制台窗口常驻; tailscaled 在后台运行
     - 打开原生管理窗口；关闭窗口只是隐藏到系统托盘，后台继续运行
     - 系统托盘出现彩色状态图标（绿=已连接，琥珀=连接中/需登录/出口节点离线，
       红=已停止/错误，灰=未知），悬停可查看状态、本机名与 IP
     - 托盘菜单: 打开管理窗口、连接/断开、账号切换、出口节点、复制 Tailscale IP、退出
     - 双击托盘图标可打开/恢复管理窗口；单击无操作；右键弹出上述菜单
  4. 原生管理窗口功能:
     - 状态: 连接状态/本机名/Tailscale IP/tailnet/控制服务器/版本/健康告警，
       连接/断开/复制 IP；登录授权链接可打开或复制；有节点时显示
       “连接路径”汇总（直连/中继/节点中继/未建立/离线 数量）
     - 节点: tailnet 内其他节点的在线状态与连接路径（每个节点显示名称、
       Tailscale IP、直连端点或中继区域；离线节点显示最后见到时间；
       共享进来的节点默认隐藏）
     - 账号身份: 当前头像/名称、已有身份列表切换；新增身份/登录（可填控制服务器
       URL 与 Auth Key，Auth Key 仅用于本次请求不保存）；重新登录当前身份；
       登录失败/取消可切回原身份
     - 常用设置: Accept routes / Accept DNS / 出口节点选择(+允许局域网) /
       作为出口节点 / 通告子网路由(CIDR) / SSH / Shields up / 主机名
     - 诊断信息: 当前 Windows SID、是否管理员、LocalAPI 可见身份数
     - 控制服务器 URL 留空使用官方默认 (https://controlplane.tailscale.com)；
       使用 Headscale 时填写其 URL；可用浏览器授权或填 Auth Key 登录
  5. 完全退出: 托盘图标右键 -> 退出
     - 自动断开连接并停止 tailscaled；关闭管理窗口不会退出
  - 单实例: 同一 Windows 用户仅运行一个 portable-tray；再次运行 portable-gui.bat
    或 portable-tray.exe 只会激活已有管理窗口；不同目录的便携副本也互斥，
    只会激活已有实例。需要重启时先托盘退出，再运行 portable-gui.bat
  - 节点身份与配置保存在本目录 state\ 下，与方案 B 共享同一份身份
  - 与方案 B 不可同时运行
  - 日志: state\portable-tray.log（助手）、state\tailscaled.log（守护进程）；
    MyGo 窗口状态/缓存/日志分别位于 state\mygo\、state\mygo-cache\、state\mygo-logs\
  - portable-tray 通过 Windows 任务集(Job Object)管理其 tailscaled:
    正常情况下即使 portable-tray.exe 被强制终止, 系统也会随之结束 tailscaled, 不留残留
  - 若本机还有其他 tailscaled 占用本地管道(如官方服务未停), portable-tray
    启动时会检测到并提示先停止它
  - 若本机已安装 Tailscale 服务且正在运行、或启动类型未禁用，
    portable-gui.bat 会拒绝启动；先停止并禁用服务自启（保留官方安装，见下文），
    或运行 uninstall.bat
  - 登录时自动用系统默认浏览器打开授权链接（同一链接不重复打开）；如未打开，
    可在管理窗口点击“打开登录页”或“复制登录链接”
  - 本版本已移除本地 Web 管理页与 HTTP 端口，管理功能全部在原生窗口
  - Tailscale 的 100.100.100.100 是内部服务地址，默认不提供网页管理界面
  - 修改子网路由/出口节点/SSH 等通常需要在 Tailscale 控制台或 Headscale 批准；
    SSH 还需以管理员运行便携版且 tailnet 已启用 Tailscale SSH（Headscale 通常
    不支持）；切换 SSH 可能断开通过 Tailscale SSH 建立的连接
  - 出口节点与“作为出口节点”互斥；主机名留空后如需立即恢复系统主机名，
    可重连或重启便携版

复用官方 Windows 客户端登录状态 (保留官方安装):
  1. 确认官方客户端已登录至少一次
     （状态文件: %ProgramData%\Tailscale\server-state.conf）
  2. 退出官方托盘程序（tailscale-ipn.exe），以管理员身份运行 migrate-official.bat
     - 停止官方 "Tailscale" 服务并禁用其开机自启（不卸载官方客户端）
     - 若便携 state\tailscaled.state 已存在且无 tailscaled.state.bak，
       先备份为 tailscaled.state.bak
     - 将官方状态复制到 state\tailscaled.state.tmp，由内置迁移工具打印身份
       列表（ID/Key/Name/Login/Tailnet/ControlURL/LocalUserID）；若状态经
       TPM 封装，会在本机自动解封后再处理
     - 仅对便携副本把所有身份的 LocalUserID 归一为当前 Windows 用户 SID，
       保留或补齐 _current/<当前SID> 的默认身份映射，然后原子替换为
       state\tailscaled.state（不改动官方 %ProgramData% 下的原文件）
     - 迁移详情和错误原因保存在 state\migrate.log
  3. 运行 portable-gui.bat 或 portable.bat，直接沿用官方登录身份
  注意:
  - 官方服务与便携模式不能同时运行（会争用本地管道，且同一节点身份不能同时在线）
  - 请先退出官方托盘程序（tailscale-ipn.exe），避免它重新拉起服务；
    migrate-official.bat 检测到该进程会中止
  - 迁移与 fix-owner 会把所有身份的归属改写为运行脚本时的 Windows 账号；
    若当前管理员账号与平时使用便携版的账号不同，身份将只对当前账号可见。
    脚本会在改写前显示警告，输入 y 确认才会继续
  - 若迁移输出只列出 1 个身份但官方客户端确实有多个: 确认官方托盘已退出并
    重新运行 migrate-official.bat；官方客户端需通过“添加账号”或
    "tailscale login --login-server ..." 分别创建身份，
    "tailscale up --login-server ... --force-reauth" 只会在当前身份上更换
    控制器，不会新增身份；仍只有 1 个时可在管理窗口新增身份登录
  - 查看便携状态当前身份列表（只读，不修改状态，无需管理员权限，显示 ID/Key/
    ControlURL）:
       migrate-official.bat inspect
  - 若旧版迁移后的便携状态缺少身份或归属不正确，退出便携模式并停止官方
    Tailscale 服务后，以管理员运行:
       migrate-official.bat fix-owner
    会自动解封 TPM 封装状态并重新归一 SID（备份为
    state\tailscaled.state.owner.bak）；迁移与修正日志见 state\migrate.log
    （state\tailscaled.state 与各 .bak 含机器/节点密钥，请妥善保管目录）
  - 迁移、归属修正与状态检查均由 portable-tray.exe 内置完成，不依赖 PowerShell
  - 账号列表会显示每个身份的短 ID；登录名、Tailnet 与控制服务器相同的身份会标注
    “可能重复”。非当前身份可点击“删除”并二次确认后移除本地配置（需重新登录才能
    恢复）；当前身份不能直接删除，请先切换到其他身份
  - 便携状态是独立副本: 便携模式下的变更不会自动同步回官方状态
  - 切回官方客户端: 先退出便携模式（托盘“退出”或 down 并关窗），确认官方
    服务处于停止状态，备份原 server-state.conf 后将 state\tailscaled.state
    复制回 %ProgramData%\Tailscale\server-state.conf，再以管理员运行:
      sc config Tailscale start= auto
      net start Tailscale
    注意: 迁移时归一过的 profile 归属 SID 也会被复制回去；若官方身份原本属于
    其他 Windows 用户，复制回后其归属会发生变化，请先保留原文件备份
  - 官方客户端或系统更新可能把服务启动类型改回自动；重启后确认服务未运行

其他说明:
  - tailscale 命令无需管理员提权，任何本地用户均可运行
    （多用户场景: 各用户以自己的 Tailscale 账号登录）
  - 二进制未做代码签名，SmartScreen 可能提示未知发布者，属预期现象
    （wintun.dll 为官方签名构建）
  - 使用 wintun 方式后，wintun 驱动(wintun.sys)保留在系统中: 按需加载、不会自启，无害
  - 若系统策略启用了状态加密或硬件证明，便携 state\ 目录换到其他电脑可能无法读取
  - 服务名: Tailscale
