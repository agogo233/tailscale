#!/bin/sh
# Copyright (c) Tailscale Inc & contributors
# SPDX-License-Identifier: BSD-3-Clause
#
# OpenWrt (x86_64) 更新 Tailscale：从 GitHub Release 固定地址重新下载
# tailscale 到 /usr/bin/、tailscaled 到 /usr/sbin/ 并授予可执行权限（仅替换
# 二进制；仅当旧版开机脚本缺少可靠性项时整体重写，其余不修改 init 与开机自启）。
#
# 用法:
#   wget -O- https://raw.githubusercontent.com/agogo233/tailscale/main/scripts/update-openwrt.sh | sh
# 环境变量:
#   REPO: GitHub 仓库（默认 agogo233/tailscale）
# 更新后不会自动重启服务，请手动执行:
#   /etc/init.d/tailscaled restart

set -eu

# 所有逻辑包在 main 函数中、底部调用，防止下载截断时执行半截脚本
# （与 scripts/installer.sh 的防御设计一致）。
main() {
    REPO="${REPO:-agogo233/tailscale}"
    BASE_URL="https://github.com/${REPO}/releases/download/latest"

    die() {
        echo "ERROR: $*" >&2
        exit 1
    }

    cleanup() {
        rm -f /usr/bin/.tailscale.new /usr/sbin/.tailscaled.new
    }
    trap cleanup EXIT

    # --- 预检 ---

    [ "$(id -u)" -eq 0 ] || die "请以 root 运行（当前用户非 root）"

    [ "$(uname -m)" = "x86_64" ] || die "本脚本仅支持 x86_64（当前架构 $(uname -m)）"

    [ -f /etc/openwrt_version ] || die "未检测到 OpenWrt（缺少 /etc/openwrt_version），本脚本仅支持 OpenWrt"

    command -v wget >/dev/null 2>&1 || die "缺少 wget，请先: opkg install wget"

    # 校验下载文件依赖 hexdump，缺失时提前给出明确提示
    command -v hexdump >/dev/null 2>&1 || die "缺少 hexdump（BusyBox 组件），无法校验下载文件"

    CA_FOUND=0
    for f in /etc/ssl/certs/ca-certificates.crt /etc/ssl/cert.pem /etc/pki/tls/certs/ca-bundle.crt; do
        [ -s "$f" ] && CA_FOUND=1 && break
    done
    [ "$CA_FOUND" -eq 1 ] || die "缺少 HTTPS CA 证书，请先: opkg install ca-bundle ca-certificates"

    # --- 时间核对/同步（时钟错误会导致 HTTPS 证书校验失败、下载中断） ---

    if [ "$(date +%Y)" -lt 2020 ]; then
        echo "系统时间不正确（当前 $(date)），尝试同步时间..."
        for s in ntp.aliyun.com pool.ntp.org; do
            if command -v ntpdate >/dev/null 2>&1; then
                ntpdate -u "$s" && break
            fi
            if command -v ntpd >/dev/null 2>&1; then
                ntpd -q -n -p "$s" && break
            fi
        done
    fi
    [ "$(date +%Y)" -ge 2020 ] || echo "警告: 时间同步失败，HTTPS 下载可能失败，请手动校准时间（如 LuCI「系统->时间」或 date -s）后重跑"

    # --- 下载并原子替换二进制 ---

    # 检查文件为合法 ELF 二进制（防止错误页/HTML 被当作二进制安装）
    # 使用 BusyBox 默认自带的 hexdump（默认固件无 od）
    check_elf() {
        magic=$(hexdump -n 4 -e '4/1 "%02x"' "$1" 2>/dev/null | tr -d '\n')
        [ "$magic" = "7f454c46" ] || die "$1 不是有效的 ELF 二进制（下载可能损坏）"
    }

    # install_bin <名称> <目标目录>: 下载到隐藏临时文件，校验后原子替换
    install_bin() {
        name="$1"
        dir="$2"
        tmp="${dir}/.${name}.new"
        url="${BASE_URL}/${name}"
        echo "下载 ${url}"
        wget -O "$tmp" "$url" || die "下载失败: ${url}"
        [ -s "$tmp" ] || die "下载内容为空: ${url}"
        check_elf "$tmp"
        chmod 0755 "$tmp"
        mv -f "$tmp" "${dir}/${name}"
        echo "已更新 ${dir}/${name} (0755)"
    }

    install_bin tailscaled /usr/sbin
    install_bin tailscale /usr/bin

    # 清理旧版遗留在 /usr/sbin 的 CLI，避免 PATH 中 /usr/sbin 优先遮蔽新装的 /usr/bin/tailscale
    rm -f /usr/sbin/tailscale

    # 旧版开机脚本缺少可靠性项（防火墙模式/自动重启/残留清理）时整体重写为新版；
    # 以 TS_DEBUG_FIREWALL_MODE 作标记保证幂等（新版 init 均含该标记）
    if [ -f /etc/init.d/tailscaled ] && ! grep -q 'TS_DEBUG_FIREWALL_MODE' /etc/init.d/tailscaled 2>/dev/null; then
        cat > /etc/init.d/tailscaled <<'INIT'
#!/bin/sh /etc/rc.common
START=95
STOP=01
USE_PROCD=1
start_service() {
    # 清理上次异常退出残留的防火墙规则（官方 OpenWrt 包同款做法）
    /usr/sbin/tailscaled --cleanup

    procd_open_instance
    procd_set_param command /usr/sbin/tailscaled --state /etc/tailscale/tailscaled.state
    # 防火墙模式 auto=按系统现有规则自动检测（兼容 iptables/nftables）
    procd_set_param env TS_DEBUG_FIREWALL_MODE=auto
    # 不上报日志到 tailscale.com（官方 OpenWrt 包同款设置）
    procd_set_param env TS_NO_LOGS_NO_SUPPORT=true
    # 崩溃自动重启
    procd_set_param respawn
    procd_set_param stdout 1
    procd_set_param stderr 1
    procd_close_instance
}
stop_service() {
    /usr/bin/tailscale down
    /usr/sbin/tailscaled --cleanup
}
INIT
        chmod +x /etc/init.d/tailscaled
        echo "开机脚本已升级（新增防火墙模式声明/崩溃自动重启/残留清理）"
    fi

    # --- 提示手动重启（Linux 原子替换不打断运行中的守护进程，需重启生效） ---

    echo ""
    echo "二进制更新完成，但旧进程仍在运行。请手动重启服务:"
    echo "  /etc/init.d/tailscaled restart"
    echo "验证版本:"
    echo "  tailscale version"
    echo "如需回滚可重新执行一键安装:"
    echo "  wget -O- https://raw.githubusercontent.com/${REPO}/main/scripts/install-openwrt.sh | sh"
}

main