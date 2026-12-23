#!/bin/bash

# PT Nexus Proxy 安装脚本
# 用法:
#   wget -O - https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash
# 或者:
#   curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash

set -e

# 配置变量
REPO_OWNER="weishouxian"
REPO_NAME="PTNexus"
REPO_REF="${REPO_REF:-go}"
INSTALL_DIR="/opt/pt-nexus-proxy"
SERVICE_NAME="pt-nexus-proxy"

# 颜色代码
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# 日志函数
log() {
    echo -e "${GREEN}[INFO]${NC} $1"
}

warn() {
    echo -e "${YELLOW}[WARN]${NC} $1"
}

error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# 检查是否以root权限运行
check_root() {
    if [ "$EUID" -ne 0 ]; then
        error "请以root权限运行此脚本 (sudo curl ... | sudo bash)"
        exit 1
    fi
}

# 检测系统架构
detect_architecture() {
    ARCH=$(uname -m)
    case $ARCH in
        x86_64)
            ARCH="amd64"
            ;;
        aarch64|arm64)
            ARCH="arm64"
            ;;
        armv7l)
            ARCH="armv7"
            ;;
        *)
            error "不支持的架构: $ARCH"
            exit 1
            ;;
    esac
    log "检测到系统架构: $ARCH"
}

# 检测操作系统
detect_os() {
    if [[ "$OSTYPE" == "linux-gnu"* ]]; then
        OS="linux"
    else
        error "仅支持Linux系统"
        exit 1
    fi
    log "检测到操作系统: $OS"
}

# 创建安装目录
create_install_dir() {
    log "创建安装目录: $INSTALL_DIR"
    mkdir -p "$INSTALL_DIR"
    cd "$INSTALL_DIR"
}

# 下载代理程序
download_proxy() {
    log "正在下载 PT Nexus Proxy ($OS/$ARCH)..."

    # 优先从 GitHub Release 拉预编译二进制，失败再回退到仓库分支的原始文件
    local proxy_candidates=(
        "https://github.com/$REPO_OWNER/$REPO_NAME/releases/latest/download/pt-nexus-box-proxy-$ARCH"
        "https://raw.githubusercontent.com/$REPO_OWNER/$REPO_NAME/$REPO_REF/proxy/pt-nexus-box-proxy-$ARCH"
    )

    local downloaded=false

    # 依次尝试候选地址（优先使用按架构区分的二进制）
    for PROXY_URL in "${proxy_candidates[@]}"; do
        log "尝试下载: $PROXY_URL"

        # 尝试使用curl下载
        if command -v curl >/dev/null 2>&1; then
            if curl -L -f -o "pt-nexus-box-proxy" "$PROXY_URL"; then
                downloaded=true
                break
            fi
        # 如果curl不可用，尝试使用wget
        elif command -v wget >/dev/null 2>&1; then
            if wget -O "pt-nexus-box-proxy" "$PROXY_URL"; then
                downloaded=true
                break
            fi
        else
            error "未找到curl或wget，请先安装其中一个"
            return 1
        fi
    done

    if [ "$downloaded" != "true" ]; then
        error "下载代理程序失败，未找到可用的仓库二进制文件"
        return 1
    fi

    # 检查下载是否成功
    if [ ! -f "pt-nexus-box-proxy" ]; then
        error "下载代理程序失败"
        return 1
    fi

    # 检查文件大小，确保不是空文件
    if [ ! -s "pt-nexus-box-proxy" ]; then
        error "下载的文件为空"
        rm -f "pt-nexus-box-proxy"
        return 1
    fi

    log "代理程序下载成功"
    return 0
}

# 下载BDInfo相关文件
download_bdinfo_tools() {
    log "正在下载 BDInfo 工具..."

    # 创建bdinfo目录
    mkdir -p "bdinfo"
    cd "bdinfo"

    # 仓库中 BDInfo 按目标架构分目录存放：server/bdinfo/linux-amd64/、server/bdinfo/linux-arm64/
    # ⚠️ 2026-10 多架构拆分后目录名从 `linux` 变成了 `linux-<arch>`；取错路径会全部 404，
    #    而本函数失败只 warn 不中断，表现为“代理能跑但 BDInfo 永远提不出东西”，
    #    日志里是 `BDInfo executable not found; configure PTNEXUS_BDINFO_PATH or PTNEXUS_BDINFO_DIR`。
    local bdinfo_platform_dirs=()
    case "$ARCH" in
        amd64|arm64)
            bdinfo_platform_dirs=("linux-$ARCH" "linux")
            ;;
        *)
            warn "当前架构 $ARCH 没有预编译的 BDInfo，跳过下载（BDInfo 功能不可用）"
            cd ..
            return 1
            ;;
    esac

    # BDInfo文件列表
    local files=(
        "BDInfo"
        "BDInfoDataSubstractor"
        "liblzfse.so"
    )

    local downloader=""
    if command -v curl >/dev/null 2>&1; then
        downloader="curl"
    elif command -v wget >/dev/null 2>&1; then
        downloader="wget"
    else
        error "未找到curl或wget，请先安装其中一个"
        cd ..
        return 1
    fi

    # 下载每个文件：优先 Release 附件（与代理二进制同一 CDN，最稳），
    # 再回退仓库 raw（按 arch 目录）以及 raw 的 gh-proxy 镜像（国内直连 raw 常不通）。
    for file in "${files[@]}"; do
        local downloaded=false

        # 附件名带架构后缀，避免 amd64 / arm64 互相覆盖
        local asset_name="$file-$ARCH"
        if [ "$file" = "liblzfse.so" ]; then
            asset_name="liblzfse-$ARCH.so"
        fi

        local urls=("https://github.com/$REPO_OWNER/$REPO_NAME/releases/latest/download/$asset_name")
        for bdinfo_platform_dir in "${bdinfo_platform_dirs[@]}"; do
            local raw_url="https://raw.githubusercontent.com/$REPO_OWNER/$REPO_NAME/$REPO_REF/server/bdinfo/$bdinfo_platform_dir/$file"
            urls+=("$raw_url")
            urls+=("https://gh-proxy.com/$raw_url")
        done

        for url in "${urls[@]}"; do
            log "正在下载 $file: $url"
            rm -f "$file"

            if [ "$downloader" = "curl" ]; then
                if curl -L -f --connect-timeout 15 --retry 2 -o "$file" "$url"; then
                    downloaded=true
                    break
                fi
            else
                if wget -q -T 15 -t 2 -O "$file" "$url"; then
                    downloaded=true
                    break
                fi
            fi
        done

        if [ "$downloaded" != "true" ]; then
            error "下载 $file 失败，已尝试以下地址："
            for url in "${urls[@]}"; do
                error "  - $url"
            done
            rm -f "$file"
            cd ..
            return 1
        fi

        # 检查下载是否成功
        if [ ! -f "$file" ]; then
            error "下载 $file 失败"
            cd ..
            return 1
        fi

        # 检查文件大小，确保不是空文件
        if [ ! -s "$file" ]; then
            error "下载的 $file 为空"
            rm -f "$file"
            cd ..
            return 1
        fi

        # 设置可执行权限（仅对可执行文件）
        if [[ "$file" == "BDInfo" || "$file" == "BDInfoDataSubstractor" ]]; then
            chmod +x "$file"
        fi

        log "$file 下载成功"
    done

    cd ..
    log "所有 BDInfo 工具下载完成"
    return 0
}

# 下载静态 ffmpeg（BtbN 静态构建）
# 系统源 ffmpeg（Debian 12=5.1 / 13=7.1.5）对 HEVC 蓝光原盘(m2ts)快速 seek 有
# `Could not find ref with POC` 固有 bug，命中就灰屏花帧；ffmpeg 9.x 起能
# `Skipping invalid undecodable NALU` 继续解码产出正确画面。故下载静态 ffmpeg 并用
# PTNEXUS_FFMPEG_PATH / PTNEXUS_FFPROBE_PATH 环境变量让 proxy 优先使用它。
#
# ⚠️ 不能硬编码版本号：BtbN 的 latest tag 是滚动的，分支退役后资产会被撤下
# （n9.0 于 2026-12 退役，固定文件名直接 404 ⇒ 静默回退系统 ffmpeg ⇒ HEVC 花帧）。
# 这里运行时从 GitHub API 解析当前最高的 n 分支；解析失败才回退内置兜底版本。
FFMPEG_FALLBACK_VERSION="9.1"
FFMPEG_STATIC_ROOT="/opt/ffmpeg-static"
FFMPEG_CURRENT_LINK="$FFMPEG_STATIC_ROOT/current"   # 稳定软链，升级不用改运行段

# 输出 BtbN latest 里该架构可用的 ffmpeg 资产名（如 ffmpeg-n9.1-latest-linux64-gpl-9.1.tar.xz）
ffmpeg_resolve_asset() {
    local arch_tag="$1"
    local ver=""

    ver=$(curl -fsSL -m 20 --connect-timeout 8 \
        "https://api.github.com/repos/BtbN/FFmpeg-Builds/releases/tags/latest" 2>/dev/null \
        | grep -oE "ffmpeg-n[0-9]+(\.[0-9]+)*-latest-${arch_tag}-gpl-[0-9]+(\.[0-9]+)*\.tar\.xz" \
        | sed -E "s/.*ffmpeg-n([0-9.]+)-latest-.*/\1/" \
        | sort -V | tail -1)

    if [ -z "$ver" ]; then
        log "无法从 GitHub API 解析 ffmpeg 版本，回退内置 ${FFMPEG_FALLBACK_VERSION}" >&2
        ver="$FFMPEG_FALLBACK_VERSION"
    fi

    echo "ffmpeg-n${ver}-latest-${arch_tag}-gpl-${ver}.tar.xz"
}

download_ffmpeg() {
    log "正在准备静态 ffmpeg..."

    local arch_tag="linux64"
    [ "$ARCH" = "arm64" ] && arch_tag="linuxarm64"

    # 已装好（current 软链有效）则跳过，避免每次更新重复下载 150MB+
    if [ -x "$FFMPEG_CURRENT_LINK/bin/ffmpeg" ] && [ -x "$FFMPEG_CURRENT_LINK/bin/ffprobe" ]; then
        log "静态 ffmpeg 已存在（$("$FFMPEG_CURRENT_LINK/bin/ffmpeg" -version 2>/dev/null | head -1)），跳过下载"
        return 0
    fi

    local asset
    asset=$(ffmpeg_resolve_asset "$arch_tag")
    local tarball="$asset"
    local dirname="${asset%.tar.xz}"
    local url="https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/$asset"

    mkdir -p "$FFMPEG_STATIC_ROOT"
    cd "$FFMPEG_STATIC_ROOT" || return 1

    log "下载: $url"
    if ! curl -L -f --connect-timeout 20 --retry 3 -o "$tarball" "$url"; then
        warn "静态 ffmpeg 下载失败（$asset，将回退到系统 ffmpeg，HEVC 原盘截图可能花帧）"
        rm -f "$tarball"
        cd - >/dev/null
        return 1
    fi

    log "解压 $asset ..."
    if ! tar -xJf "$tarball"; then
        warn "ffmpeg 解压失败（将回退到系统 ffmpeg）"
        rm -f "$tarball"
        cd - >/dev/null
        return 1
    fi
    rm -f "$tarball"

    # 稳定软链：运行段只认 current，换版本无需改代码
    ln -sfn "$FFMPEG_STATIC_ROOT/$dirname" "$FFMPEG_CURRENT_LINK"

    if [ ! -x "$FFMPEG_CURRENT_LINK/bin/ffmpeg" ]; then
        warn "解压后未找到 ffmpeg 可执行文件（$dirname）"
        cd - >/dev/null
        return 1
    fi

    log "静态 ffmpeg 就绪: $("$FFMPEG_CURRENT_LINK/bin/ffmpeg" -version 2>/dev/null | head -1)"
    cd - >/dev/null
    return 0
}

# 设置权限
set_permissions() {
    log "设置文件权限..."
    chmod +x "pt-nexus-box-proxy"
    chmod +x "start.sh"
    chmod +x "stop.sh"
    
    # 设置BDInfo工具权限
    if [ -d "bdinfo" ]; then
        chmod 755 "bdinfo"

        if [ -f "bdinfo/BDInfo" ]; then
            chmod +x "bdinfo/BDInfo"
        fi

        if [ -f "bdinfo/BDInfoDataSubstractor" ]; then
            chmod +x "bdinfo/BDInfoDataSubstractor"
        fi

        if [ -f "bdinfo/liblzfse.so" ]; then
            chmod 644 "bdinfo/liblzfse.so"
        fi

        log "BDInfo工具权限设置完成"
    fi
}

# 创建启动脚本
create_start_script() {
    log "创建启动脚本..."
    cat > "start.sh" << 'EOF'
#!/bin/bash

# PT Nexus Proxy 启动脚本

INSTALL_DIR="/opt/pt-nexus-proxy"
PROXY_BIN="pt-nexus-box-proxy"
LOG_FILE="/var/run/pt-nexus-box-proxy.log"
PID_FILE="/var/run/pt-nexus-box-proxy.pid"

echo "--- PT Nexus Proxy 启动脚本 ---"

# 检查代理程序文件是否存在
if [ ! -f "$PROXY_BIN" ]; then
    echo "错误: 代理程序 '$PROXY_BIN' 不存在于当前目录。"
    exit 1
fi

# 代理端口：优先级 PROXY_PORT 环境变量 > 交互输入 > 默认 9090
# ⚠️ 不要用 `read < /dev/tty`：`curl ... | sudo bash` 时脚本本身就从 stdin 灌入，
# 再在 stdin/tty 上等用户输入会错配（回车送不到 read 所在的 fd，表现为「按回车没反应」）。
# 管道模式下直接取默认值，需要自定义端口时用 `sudo PROXY_PORT=9091 bash ...`。
PORT_INPUT="${PROXY_PORT:-${PORT_INPUT:-}}"
if [ -z "$PORT_INPUT" ]; then
    if [ -t 0 ]; then
        echo "请输入代理服务端口 (默认: 9090):"
        read -r PORT_INPUT || PORT_INPUT=""
    else
        echo "非交互安装（stdin 不是终端），使用默认端口 9090"
        echo "  自定义端口：curl -sL <安装脚本URL> | sudo PROXY_PORT=9091 bash"
    fi
fi
if [ -z "$PORT_INPUT" ]; then
    PORT_INPUT="9090"
fi
echo "将使用端口: $PORT_INPUT"

# 1. 安装依赖
echo "[1/4] 正在检查并安装依赖 (需要 sudo 权限)..."

# 定义需要的依赖列表
APT_DEPS="ffmpeg mediainfo mpv fonts-noto-cjk libicu-dev"
RPM_DEPS="ffmpeg mediainfo mpv fonts-noto-cjk"
RPM_ICU_CANDIDATES="libicu icu icu-libs"

# 检测包管理器
if command -v apt-get &> /dev/null; then
    echo "检测到 Debian/Ubuntu (apt-get)..."
    apt-get update -y
    for pkg in $APT_DEPS; do
        if ! dpkg -s "$pkg" &> /dev/null; then
            echo "正在安装 $pkg..."
            apt-get install -y "$pkg"
        else
            echo "$pkg 已安装。"
        fi
    done
elif command -v yum &> /dev/null; then
    echo "检测到 CentOS/RHEL (yum)..."
    echo "需要 EPEL 和 RPM Fusion 源来安装 ffmpeg 和 mpv..."

    # 安装 EPEL
    if ! rpm -q epel-release &> /dev/null; then
        yum install -y epel-release
    fi

    # 对于 CentOS 8+ 可能需要启用 PowerTools/CRB
    if grep -q "release 8" /etc/redhat-release || grep -q "release 9" /etc/redhat-release; then
        dnf config-manager --set-enabled crb || dnf config-manager --set-enabled PowerTools
    fi

    # 安装 RPM Fusion
    if ! rpm -q rpmfusion-free-release &> /dev/null; then
        yum localinstall --nogpgcheck https://download1.rpmfusion.org/free/el/rpmfusion-free-release-$(rpm -E %rhel).noarch.rpm https://download1.rpmfusion.org/nonfree/el/rpmfusion-nonfree-release-$(rpm -E %rhel).noarch.rpm -y
    fi

    yum install -y $RPM_DEPS

    ICU_INSTALLED=false
    for pkg in $RPM_ICU_CANDIDATES; do
        if yum install -y "$pkg"; then
            ICU_INSTALLED=true
            break
        fi
    done

    if [ "$ICU_INSTALLED" != "true" ]; then
        echo "警告: 未能自动安装 ICU 依赖，请手动安装 libicu / icu / icu-libs。"
    fi
else
    echo "警告: 无法检测到 apt-get 或 yum。请手动安装 '$APT_DEPS' 或等价 ICU 运行库。"
fi

echo "依赖检查完成。"

# 2. 设置可执行权限
echo "[2/4] 正在为 '$PROXY_BIN' 设置可执行权限..."
chmod +x "$PROXY_BIN"
echo "权限设置完成。"

# 3. 检查程序是否已在运行
if [ -f "$PID_FILE" ]; then
    PID=$(cat "$PID_FILE")
    if ps -p "$PID" > /dev/null; then
        echo "警告: 代理程序似乎已在运行 (PID: $PID)。"
        echo "这可能是更新过程中的正常情况。"
        echo "将继续启动新版本，旧进程将被替换。"
        echo "如需手动停止，请运行 ./stop.sh"
        echo ""
        # 停止旧进程
        kill "$PID" 2>/dev/null || true
        sleep 2
        if ps -p "$PID" > /dev/null; then
            kill -9 "$PID" 2>/dev/null || true
            sleep 1
        fi
        rm -f "$PID_FILE"
        echo "旧进程已停止"
    else
        echo "检测到残留的 PID 文件，正在清理..."
        rm "$PID_FILE"
    fi
fi

# 4. 以后台模式启动程序
echo "[3/4] 正在后台启动 '$PROXY_BIN' (端口: $PORT_INPUT)..."

# 优先使用静态 ffmpeg（HEVC 原盘截图修复花帧），不存在则回退系统 ffmpeg
# 取 current 软链或已解压的最高版本目录，避免版本号硬编码
FFMPEG_STATIC_DIR=$(for _d in /opt/ffmpeg-static/current /opt/ffmpeg-static/ffmpeg-n*-latest-*-gpl-*; do
    [ -x "$_d/bin/ffmpeg" ] && [ -x "$_d/bin/ffprobe" ] && echo "$_d"
done | sort -V | tail -1)
if [ -n "$FFMPEG_STATIC_DIR" ]; then
    export PTNEXUS_FFMPEG_PATH="$FFMPEG_STATIC_DIR/bin/ffmpeg"
    export PTNEXUS_FFPROBE_PATH="$FFMPEG_STATIC_DIR/bin/ffprobe"
    echo "已启用静态 ffmpeg: $PTNEXUS_FFMPEG_PATH ($("$PTNEXUS_FFMPEG_PATH" -version 2>/dev/null | head -1))"
else
    echo "未找到静态 ffmpeg，回退到系统 ffmpeg（HEVC 原盘截图可能花帧）"
fi

# 使用 nohup 将程序放到后台，并将标准输出和错误输出重定向到日志文件
# 将端口作为参数传递给程序
nohup ./$PROXY_BIN "$PORT_INPUT" > "$LOG_FILE" 2>&1 &
APP_PID=$!

# 等待一秒钟，然后检查进程是否真的启动了
sleep 1
if ! ps -p "$APP_PID" > /dev/null; then
    echo "错误: 程序启动后立即退出了！"
    echo "请检查日志文件 '$LOG_FILE' 获取详细的错误信息。"
    exit 1
fi

# 将 PID 写入文件
echo "$APP_PID" > "$PID_FILE"

echo "[4/4] 启动成功！"
echo "----------------------------------------"
echo "  - 进程ID (PID): $APP_PID"
echo "  - 监听端口:     $PORT_INPUT"
echo "  - 日志文件:     $LOG_FILE"
echo "  - PID 文件:     $PID_FILE"
echo ""
echo "你可以使用 'tail -f $LOG_FILE' 命令实时查看日志。"
echo "要停止程序，请运行 ./stop.sh"
echo "----------------------------------------"

exit 0
EOF
}

# 创建停止脚本
create_stop_script() {
    log "创建停止脚本..."
    cat > "stop.sh" << 'EOF'
#!/bin/bash

# PT Nexus Proxy 停止脚本

PID_FILE="/var/run/pt-nexus-box-proxy.pid"

echo "--- 正在停止 PT Nexus Proxy ---"

# 检查 PID 文件是否存在
if [ ! -f "$PID_FILE" ]; then
    echo "未找到 PID 文件 ($PID_FILE)。程序可能没有在运行。"
    exit 1
fi

# 读取 PID
PID=$(cat "$PID_FILE")

# 检查进程是否存在
if ! ps -p $PID > /dev/null; then
    echo "进程 (PID: $PID) 不存在。可能已被手动停止。"
    echo "正在清理无效的 PID 文件..."
    rm "$PID_FILE"
    exit 1
fi

# 尝试停止进程
echo "正在停止进程 (PID: $PID)..."
kill "$PID"

# 等待几秒钟并检查进程是否已停止
sleep 2

if ps -p $PID > /dev/null; then
    echo "警告: 无法通过 kill 正常停止进程，将尝试强制停止 (kill -9)..."
    kill -9 "$PID"
    sleep 1
fi

# 最终检查
if ps -p $PID > /dev/null; then
    echo "错误: 无法停止进程 (PID: $PID)。请手动检查。"
    exit 1
else
    echo "进程已成功停止。"
    echo "正在清理 PID 文件..."
    rm "$PID_FILE"
    echo "清理完成。"
fi

echo "----------------------------------------"
echo "PT Nexus Box 代理程序已停止。"
echo "----------------------------------------"

exit 0
EOF
}

# 检查并停止正在运行的代理
stop_running_proxy() {
    local PID_FILE="/var/run/pt-nexus-box-proxy.pid"

    if [ -f "$PID_FILE" ]; then
        local PID=$(cat "$PID_FILE")
        if ps -p "$PID" > /dev/null 2>&1; then
            log "检测到代理程序正在运行 (PID: $PID)，正在停止..."
            # 优雅停止
            kill "$PID" 2>/dev/null || true
            sleep 2

            # 检查是否已停止
            if ps -p "$PID" > /dev/null 2>&1; then
                warn "优雅停止失败，强制停止进程..."
                kill -9 "$PID" 2>/dev/null || true
                sleep 1
            fi

            # 清理PID文件
            rm -f "$PID_FILE"
            log "代理程序已停止"
        else
            log "检测到残留的PID文件，正在清理..."
            rm -f "$PID_FILE"
        fi
    else
        log "未检测到 PID 文件，按进程名兜底检查..."
    fi

    # 兜底：PID 文件缺失（如手动 start-wrapper.sh 启动）或 kill 失败时，
    # 用 pkill 按二进制名停掉残留进程——否则运行中的二进制会占用文件，
    # 导致下一步 curl 覆盖下载报 `Text file busy` / `curl: (23)`。
    if pgrep -f "pt-nexus-box-proxy" > /dev/null 2>&1; then
        warn "仍检测到 pt-nexus-box-proxy 进程，强制按进程名清理..."
        pkill -9 -f "pt-nexus-box-proxy" 2>/dev/null || true
        sleep 1
    fi

    # 若二进制文件仍被占用（旧进程未及时释放），先移除旧文件再下载，
    # 避免 curl 以覆盖写方式打开运行中文件时报 ETXTBSY。
    if [ -f "$INSTALL_DIR/pt-nexus-box-proxy" ]; then
        rm -f "$INSTALL_DIR/pt-nexus-box-proxy" 2>/dev/null || true
    fi
}

# 备份当前版本
backup_current_version() {
    if [ -f "$INSTALL_DIR/pt-nexus-box-proxy" ]; then
        local BACKUP_DIR="$INSTALL_DIR/backup"
        local TIMESTAMP=$(date +"%Y%m%d_%H%M%S")

        log "备份当前版本到 $BACKUP_DIR..."
        mkdir -p "$BACKUP_DIR"
        cp "$INSTALL_DIR/pt-nexus-box-proxy" "$BACKUP_DIR/pt-nexus-box-proxy_$TIMESTAMP"

        if [ $? -eq 0 ]; then
            log "备份成功: pt-nexus-box-proxy_$TIMESTAMP"
        else
            warn "备份失败，继续更新..."
        fi
    fi
}

# 恢复备份版本
restore_backup() {
    local BACKUP_DIR="$INSTALL_DIR/backup"

    if [ -d "$BACKUP_DIR" ]; then
        local LATEST_BACKUP=$(ls -t "$BACKUP_DIR"/pt-nexus-box-proxy_* 2>/dev/null | head -1)

        if [ -n "$LATEST_BACKUP" ]; then
            error "更新失败，正在恢复备份版本..."
            cp "$LATEST_BACKUP" "$INSTALL_DIR/pt-nexus-box-proxy"
            chmod +x "$INSTALL_DIR/pt-nexus-box-proxy"

            log "已恢复备份版本，请检查日志后手动启动服务"
            exit 1
        fi
    fi
}

# 启动代理程序
start_proxy() {
    log "启动代理程序..."
    ./start.sh
}

# 主函数
main() {
    log "开始安装/更新 PT Nexus Proxy..."

    check_root
    detect_os
    detect_architecture

    # 检查是否为更新安装
    if [ -f "$INSTALL_DIR/pt-nexus-box-proxy" ]; then
        log "检测到已存在的安装，正在更新..."
        backup_current_version
        stop_running_proxy
    fi

    create_install_dir
    create_start_script
    create_stop_script

    # 下载新版本，如果失败则恢复备份
    if ! download_proxy; then
        restore_backup
        exit 1
    fi

    # 下载BDInfo工具
    if ! download_bdinfo_tools; then
        warn "BDInfo工具下载失败，代理程序仍可正常使用但BDInfo功能将不可用"
    fi

    # 下载静态 ffmpeg（HEVC 原盘截图修复花帧，失败不中断）
    if ! download_ffmpeg; then
        warn "静态 ffmpeg 下载失败，将回退到系统 ffmpeg"
    fi

    set_permissions

    # 验证新版本
    if [ ! -x "$INSTALL_DIR/pt-nexus-box-proxy" ]; then
        error "下载的二进制文件不可执行，正在恢复备份..."
        restore_backup
        exit 1
    fi

    start_proxy

    log "PT Nexus Proxy 安装/更新完成！"
    echo ""
    echo "安装目录: $INSTALL_DIR"
    if [ -d "$INSTALL_DIR/backup" ]; then
        echo "备份目录: $INSTALL_DIR/backup"
    fi
    echo "要查看日志，请运行: tail -f /var/run/pt-nexus-box-proxy.log"
    echo "要停止代理，请运行: $INSTALL_DIR/stop.sh"
    echo "要重启代理，请运行: $INSTALL_DIR/stop.sh && $INSTALL_DIR/start.sh"
}

# 执行主函数
main
