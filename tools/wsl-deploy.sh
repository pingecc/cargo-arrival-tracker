#!/usr/bin/env bash
# 航司落地时间查询（arrival-tracker）—— 一键构建 + 部署到内网 Linux 服务器（在 WSL 里跑）
#
# 用法（Windows 的仓库根目录下）：
#   wsl -e bash tools/wsl-deploy.sh                 构建 + 部署（会确认）
#   wsl -e bash tools/wsl-deploy.sh --yes           不确认（脚本/定时用）
#   wsl -e bash tools/wsl-deploy.sh --skip-build    只上传已构建好的 dist/linux 产物
#   wsl -e bash tools/wsl-deploy.sh --dry-run       只打印计划，不动服务器
#   wsl -e bash tools/wsl-deploy.sh --setup-ssh     一次性配置免密登录（输一次服务器密码）
#   wsl -e bash tools/wsl-deploy.sh --rollback      回滚到最近一次备份并重启
#   wsl -e bash tools/wsl-deploy.sh --list-backups  看服务器上有哪些备份
#
# 可选参数：
#   --server user@host                  默认 root@192.168.5.27
#   --port 8771                         服务端口（默认 8771，用于健康检查）
#   --remote-dir /opt/arrival-tracker   服务器安装目录
#   --service arrival-tracker           systemd 服务名
#   --arch amd64|arm64                  目标 CPU 架构（默认 amd64）
#   --artifact <路径>                   指定要上传的二进制
#   --keep-config                       不覆盖服务器上的 config/airlines.json
#   --skip-db-backup                    不备份 history.db
#   --keep-backups <n>                  部署成功后只保留最近 n 份备份（默认 2，0 = 不清理）
#   --clean-stray                       清理误传进 config/、data/ 的旧二进制与 -run* 目录
#   --test                              部署前跑 go test ./...
#
# 说明：
#   - 构建在 Windows 侧完成（服务器和 WSL 里都没有 Go）。WSL 的 Windows 互操作
#     可用时会自动调用 tools/build-linux.ps1；不可用时请用 deploy.bat 这个一键入口。
#   - data/ 目录（history.db、浏览器 profile）不会被覆盖，只备份 history.db。
#   - 升级流程：停服务 → 备份二进制/规则/历史库 → 原子替换 → 启动 → 健康检查，
#     任何一步失败自动回滚并重新拉起旧版本。
#   - 备份在 /var/backups/arrival-tracker，每次部署一批（二进制 + 规则 + 历史库，
#     同一时间戳）；健康检查通过后自动清理，只留最近 2 批（--keep-backups 可改）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SERVER="root@192.168.5.27"
PORT="8771"
REMOTE_DIR="/opt/arrival-tracker"
SERVICE="arrival-tracker"
ARCH="amd64"
ARTIFACT=""
COMMIT=""
BACKUP_DIR="/var/backups/arrival-tracker"
ASSUME_YES=0
SKIP_BUILD=0
DRY_RUN=0
SETUP_SSH=0
KEEP_CONFIG=0
SKIP_DB_BACKUP=0
# 部署成功后只保留最近几份备份（按时间戳成组：二进制 + 规则 + 历史库）。
# 0 = 不清理，保留全部。
KEEP_BACKUPS=2
CLEAN_STRAY=0
RUN_TESTS=0
DO_ROLLBACK=0
LIST_BACKUPS=0
TMP_FILES=()

cleanup() {
  local f
  for f in "${TMP_FILES[@]:-}"; do
    [[ -n "$f" ]] && rm -f "$f" 2>/dev/null || true
  done
}
trap cleanup EXIT

mktemp_tracked() {
  local f
  f="$(mktemp)"
  TMP_FILES+=("$f")
  printf '%s' "$f"
}

usage() {
  cat <<'EOF'
用法：wsl -e bash tools/wsl-deploy.sh [选项]

  --yes                  不再询问确认
  --skip-build           跳过构建，直接部署 dist/linux 里的现有产物
  --dry-run              只打印将要执行的操作，不改服务器
  --setup-ssh            一次性配置 SSH 免密登录（会提示输入服务器密码）
  --rollback             回滚到最近一次备份并重启服务
  --list-backups         列出服务器上的备份
  --server user@host     默认 root@192.168.5.27
  --port 8771            服务端口，默认 8771
  --remote-dir <路径>    服务器安装目录，默认 /opt/arrival-tracker
  --service <名称>       systemd 服务名，默认 arrival-tracker
  --arch amd64|arm64     目标架构，默认 amd64
  --artifact <路径>      手工指定二进制（默认 dist/linux/arrival-tracker-linux-<arch>）
  --keep-config          不覆盖服务器上的 config/airlines.json
  --skip-db-backup       不备份 history.db
  --keep-backups <n>     部署成功后只保留最近 n 份备份（默认 2）；0 = 不清理，保留全部
  --clean-stray          清理误传进 config/、data/ 的旧二进制与 -run* 目录
  --test                 部署前跑 go test ./...
  -h, --help             显示本帮助
EOF
}

die() { echo "错误：$*" >&2; exit 1; }
note() { echo "    $*"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --yes|-y) ASSUME_YES=1; shift ;;
    --skip-build) SKIP_BUILD=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    --setup-ssh) SETUP_SSH=1; shift ;;
    --rollback) DO_ROLLBACK=1; shift ;;
    --list-backups) LIST_BACKUPS=1; shift ;;
    --keep-config) KEEP_CONFIG=1; shift ;;
    --skip-db-backup) SKIP_DB_BACKUP=1; shift ;;
    --keep-backups) [[ -n "${2:-}" ]] || die "--keep-backups 需要参数"; KEEP_BACKUPS="$2"; shift 2 ;;
    --clean-stray) CLEAN_STRAY=1; shift ;;
    --test) RUN_TESTS=1; shift ;;
    --server) [[ -n "${2:-}" ]] || die "--server 需要参数"; SERVER="$2"; shift 2 ;;
    --port) [[ -n "${2:-}" ]] || die "--port 需要参数"; PORT="$2"; shift 2 ;;
    --remote-dir) [[ -n "${2:-}" ]] || die "--remote-dir 需要参数"; REMOTE_DIR="$2"; shift 2 ;;
    --service) [[ -n "${2:-}" ]] || die "--service 需要参数"; SERVICE="$2"; shift 2 ;;
    --arch) [[ -n "${2:-}" ]] || die "--arch 需要参数"; ARCH="$2"; shift 2 ;;
    --artifact) [[ -n "${2:-}" ]] || die "--artifact 需要参数"; ARTIFACT="$2"; shift 2 ;;
    --commit) [[ -n "${2:-}" ]] || die "--commit 需要参数"; COMMIT="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "未知参数：$1" ;;
  esac
done

HOST="${SERVER#*@}"
SSH_USER="${SERVER%@*}"
[[ -n "$HOST" && "$HOST" != "$SERVER" ]] || die "--server 的格式应为 user@host"
[[ "$PORT" =~ ^[0-9]+$ ]] || die "--port 不是数字：$PORT"
[[ "$KEEP_BACKUPS" =~ ^[0-9]+$ ]] || die "--keep-backups 不是数字：$KEEP_BACKUPS"
[[ "$ARCH" == "amd64" || "$ARCH" == "arm64" ]] || die "--arch 只能是 amd64 或 arm64"
[[ -n "$BACKUP_DIR" ]] || BACKUP_DIR="/var/backups/$SERVICE"

ARTIFACT="${ARTIFACT:-$ROOT/dist/linux/arrival-tracker-linux-$ARCH}"
REMOTE_BIN="$REMOTE_DIR/arrival-tracker"
REMOTE_CFG="$REMOTE_DIR/config/airlines.json"
health_url="http://$HOST:$PORT/api/health"

SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10)

# 远端环境变量前缀：值都是脚本控制的安全串（路径/端口/哈希）
remote_env() {
  printf "REMOTE_DIR='%s' SERVICE='%s' PORT='%s' BACKUP_DIR='%s'" \
    "$REMOTE_DIR" "$SERVICE" "$PORT" "$BACKUP_DIR"
}

# ---------------------------------------------------------------------------
# 免密登录
# ---------------------------------------------------------------------------
if [[ $SETUP_SSH -eq 1 ]]; then
  echo "==> 配置 SSH 免密登录：$SERVER"
  mkdir -p "$HOME/.ssh"
  chmod 700 "$HOME/.ssh"
  if [[ -f "$HOME/.ssh/id_ed25519" ]]; then
    echo "    已有密钥：$HOME/.ssh/id_ed25519，直接安装到服务器"
  else
    echo "    生成密钥：$HOME/.ssh/id_ed25519（不加密，供自动部署用）"
    ssh-keygen -t ed25519 -N "" -f "$HOME/.ssh/id_ed25519"
  fi
  ssh-copy-id -i "$HOME/.ssh/id_ed25519.pub" "$SERVER"
  if ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=8 "$SERVER" 'echo OK' >/dev/null 2>&1; then
    echo "免密登录已配置：$SERVER"
    exit 0
  fi
  die "免密验证失败，请检查服务器 ~/.ssh/authorized_keys 权限"
fi

# ---------------------------------------------------------------------------
# 备份列表 / 回滚
# ---------------------------------------------------------------------------
if [[ $LIST_BACKUPS -eq 1 ]]; then
  echo "==> $SERVER 上的备份（$BACKUP_DIR）"
  ssh "${SSH_OPTS[@]}" "$SERVER" "ls -lht '$BACKUP_DIR' 2>/dev/null | head -30 || echo '（还没有备份）'"
  exit 0
fi

if [[ $DO_ROLLBACK -eq 1 ]]; then
  echo "==> 回滚 $SERVER 到最近一次备份"
  rollback_script="$(mktemp_tracked)"
  cat >"$rollback_script" <<'REMOTE_ROLLBACK'
set -euo pipefail
: "${REMOTE_DIR:?}" "${SERVICE:?}" "${PORT:?}" "${BACKUP_DIR:?}"
LAST="$(ls -1t "$BACKUP_DIR"/arrival-tracker-* 2>/dev/null | head -n1 || true)"
if [ -z "$LAST" ]; then
  echo "没有可用的二进制备份（$BACKUP_DIR）"
  exit 1
fi
echo "使用备份：$LAST"
BIN="$REMOTE_DIR/arrival-tracker"
OWNER="$(systemctl show -p User --value "$SERVICE" 2>/dev/null || true)"; OWNER="${OWNER:-root}"
GROUP="$(systemctl show -p Group --value "$SERVICE" 2>/dev/null || true)"; GROUP="${GROUP:-$OWNER}"
systemctl stop "$SERVICE" 2>/dev/null || true
cp -a "$LAST" "$BIN.new"
chown "$OWNER:$GROUP" "$BIN.new" 2>/dev/null || true
chmod 755 "$BIN.new"
mv -f "$BIN.new" "$BIN"
systemctl start "$SERVICE"
for _ in $(seq 1 40); do
  sleep 1
  if curl -fsS --max-time 2 "http://127.0.0.1:$PORT/api/health" 2>/dev/null | grep -q '"ok":true'; then
    echo "回滚完成，健康检查通过"
    exit 0
  fi
done
echo "回滚后健康检查未通过，请查看：journalctl -u $SERVICE -n 50 --no-pager" >&2
exit 1
REMOTE_ROLLBACK
  ssh "${SSH_OPTS[@]}" "$SERVER" "$(remote_env) bash -s" <"$rollback_script"
  exit $?
fi

echo "==> 航司落地时间查询 · 自动部署"
echo "    仓库：  $ROOT"
echo "    服务器：$SERVER（$REMOTE_DIR，服务 $SERVICE，端口 $PORT）"
[[ -n "$COMMIT" ]] && echo "    提交：  $COMMIT"

# 同一时间只允许一个部署
mkdir -p "$ROOT/dist"
exec 9>"$ROOT/dist/.deploy.lock"
if command -v flock >/dev/null 2>&1; then
  flock -n 9 || die "另一个部署正在进行（$ROOT/dist/.deploy.lock）"
fi

# ---------------------------------------------------------------------------
# 0. 构建环境探测
# ---------------------------------------------------------------------------
wsl_interop_ok() {
  command -v powershell.exe >/dev/null 2>&1 || return 1
  command -v wslpath >/dev/null 2>&1 || return 1
  powershell.exe -NoProfile -Command 'exit 0' >/dev/null 2>&1 || return 1
  return 0
}

run_windows_powershell() {
  powershell.exe -NoProfile -ExecutionPolicy Bypass -Command \
    "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; $1; exit \$LASTEXITCODE"
}

if [[ $RUN_TESTS -eq 1 ]]; then
  echo "==> [0/6] 单元测试（go test ./...）"
  if wsl_interop_ok; then
    win_root="$(wslpath -w "$ROOT")"
    if ! run_windows_powershell "Set-Location '$win_root'; go test ./..."; then
      die "单元测试未通过，未部署"
    fi
  else
    note "Windows 互操作不可用，跳过测试（可先在 Windows 上执行 go test ./...）"
  fi
fi

# ---------------------------------------------------------------------------
# 1. 构建
# ---------------------------------------------------------------------------
if [[ $SKIP_BUILD -eq 0 ]]; then
  echo "==> [1/6] 构建 Linux 二进制（GOARCH=$ARCH）"
  if [[ $DRY_RUN -eq 1 ]]; then
    note "[dry-run] tools/build-linux.ps1 -Arch $ARCH"
  elif wsl_interop_ok; then
    build_ps="$(wslpath -w "$ROOT/tools/build-linux.ps1")"
    if ! run_windows_powershell "& '$build_ps' -Arch '$ARCH'"; then
      die "构建失败，未部署"
    fi
  else
    die "构建需要 Windows 上的 Go，但当前 WSL 无法调用 Windows 程序（互操作不可用）。
     请用一键入口（会先在 Windows 构建，再进 WSL 部署）：
       deploy.bat
       powershell -ExecutionPolicy Bypass -File tools\\deploy.ps1
     或者手工两步：
       powershell -ExecutionPolicy Bypass -File tools\\build-linux.ps1 -Arch $ARCH
       wsl -e bash tools/wsl-deploy.sh --skip-build"
  fi
else
  echo "==> [1/6] 跳过构建（--skip-build），使用现有产物"
fi

# ---------------------------------------------------------------------------
# 2. 检查产物
# ---------------------------------------------------------------------------
echo "==> [2/6] 检查发布产物"
SHA256="<dry-run>"
if [[ -f "$ARTIFACT" ]]; then
  [[ -s "$ARTIFACT" ]] || die "$ARTIFACT 是空文件"
  magic="$(head -c 4 "$ARTIFACT" | od -An -tx1 | tr -d ' \n')"
  [[ "$magic" == "7f454c46" ]] || die "$ARTIFACT 不是 Linux ELF 可执行文件（可能混进了 Windows 产物）"
  SHA256="$(sha256sum "$ARTIFACT" | awk '{print $1}')"
  note "产物：$ARTIFACT（$(du -h "$ARTIFACT" | cut -f1)）"
  note "SHA256：$SHA256"
  note "架构：$ARCH"
elif [[ $DRY_RUN -eq 1 ]]; then
  note "（dry-run）产物尚不存在：$ARTIFACT（真正部署时会先构建）"
else
  die "找不到 $ARTIFACT。请先构建：powershell -ExecutionPolicy Bypass -File tools\\build-linux.ps1 -Arch $ARCH"
fi

# ---------------------------------------------------------------------------
# 3. 检查服务器
# ---------------------------------------------------------------------------
echo "==> [3/6] 检查服务器"
SSH_OK=0
if ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=8 "$SERVER" true >/dev/null 2>&1; then
  SSH_OK=1
fi

if [[ $SSH_OK -eq 1 ]]; then
  note "SSH 免密登录：正常"
  probe_script="$(mktemp_tracked)"
  cat >"$probe_script" <<'REMOTE_PROBE'
uname_m="$(uname -m 2>/dev/null || echo unknown)"
unit="$(systemctl list-unit-files --no-legend 2>/dev/null | awk '{print $1}' | grep -xc "${SERVICE}.service" || true)"
active="$(systemctl is-active "$SERVICE" 2>/dev/null || true)"
xvfb="no"; command -v xvfb-run >/dev/null 2>&1 && xvfb="yes"
cur_sha="$(sha256sum "$REMOTE_DIR/arrival-tracker" 2>/dev/null | awk '{print $1}' || true)"
cfg_sha="$(sha256sum "$REMOTE_DIR/config/airlines.json" 2>/dev/null | awk '{print $1}' || true)"
free_kb="$(df -Pk "$REMOTE_DIR" 2>/dev/null | awk 'NR==2{print $4}' || true)"
printf 'arch=%s\nunit=%s\nactive=%s\nxvfb=%s\ncur_sha=%s\ncfg_sha=%s\nfree_kb=%s\n' \
  "$uname_m" "${unit:-0}" "$active" "$xvfb" "${cur_sha:-none}" "${cfg_sha:-none}" "${free_kb:-}"
REMOTE_PROBE
  probe_out="$(ssh "${SSH_OPTS[@]}" "$SERVER" "$(remote_env) bash -s" <"$probe_script" 2>/dev/null || true)"
  p_arch="$(printf '%s\n' "$probe_out" | sed -n 's/^arch=//p')"
  p_unit="$(printf '%s\n' "$probe_out" | sed -n 's/^unit=//p')"
  p_active="$(printf '%s\n' "$probe_out" | sed -n 's/^active=//p')"
  p_xvfb="$(printf '%s\n' "$probe_out" | sed -n 's/^xvfb=//p')"
  p_cur_sha="$(printf '%s\n' "$probe_out" | sed -n 's/^cur_sha=//p')"
  p_cfg_sha="$(printf '%s\n' "$probe_out" | sed -n 's/^cfg_sha=//p')"
  p_free_kb="$(printf '%s\n' "$probe_out" | sed -n 's/^free_kb=//p')"

  case "$p_arch" in
    x86_64) server_arch="amd64" ;;
    aarch64|arm64) server_arch="arm64" ;;
    "") server_arch="" ;;
    *) server_arch="$p_arch" ;;
  esac
  note "服务器架构：${p_arch:-未知}（本次 $ARCH）"
  if [[ -n "$server_arch" && "$server_arch" != "$ARCH" ]]; then
    die "架构不匹配：服务器是 $p_arch，本次产物是 $ARCH（用 --arch $server_arch）"
  fi
  note "服务状态：${p_active:-未知}（unit 数量 ${p_unit:-?}）"
  if [[ "${p_unit:-0}" == "0" ]]; then
    die "服务器上没有 systemd 服务 ${SERVICE}.service（确认 --service）"
  fi
  [[ "$p_xvfb" == "yes" ]] || note "警告：服务器没有 xvfb-run，浏览器类航司与截图会不可用"
  if [[ -f "$ARTIFACT" && -n "$p_free_kb" ]] && [[ "$p_free_kb" =~ ^[0-9]+$ ]]; then
    need_kb=$(( $(stat -c %s "$ARTIFACT") / 1024 * 4 ))
    if [[ "$p_free_kb" -le "$need_kb" ]]; then
      die "服务器磁盘空间不足：剩余 $((p_free_kb / 1024))MB，至少需要 $((need_kb / 1024))MB"
    fi
  fi
  if [[ "$p_cur_sha" == "$SHA256" ]]; then
    note "提示：服务器上的二进制与本次构建完全相同（相当于重新安装）"
  fi
  if [[ $KEEP_CONFIG -eq 0 && -f "$ROOT/config/airlines.json" ]]; then
    local_cfg_sha="$(sha256sum "$ROOT/config/airlines.json" | awk '{print $1}')"
    if [[ -n "$p_cfg_sha" && "$p_cfg_sha" != "none" && "$p_cfg_sha" == "$local_cfg_sha" ]]; then
      note "航司规则：与服务器一致"
    else
      note "航司规则：与服务器不同，将覆盖（旧文件先备份）"
    fi
  else
    note "航司规则：保留服务器上的版本（--keep-config）"
  fi
else
  note "SSH 免密登录：不可用"
  note "第一次用先运行（会提示输入服务器密码，只做一次）："
  note "  wsl -e bash tools/wsl-deploy.sh --setup-ssh"
  if [[ $DRY_RUN -eq 0 ]]; then
    exit 2
  fi
fi

# ---------------------------------------------------------------------------
# 4. 上传
# ---------------------------------------------------------------------------
echo "==> [4/6] 上传产物"
STAGED="/tmp/arrival-tracker-deploy-$$.bin"
STAGED_CONFIG=""
UPLOAD_CONFIG=0
if [[ $KEEP_CONFIG -eq 0 && -f "$ROOT/config/airlines.json" ]]; then
  STAGED_CONFIG="/tmp/arrival-tracker-airlines-$$.json"
  UPLOAD_CONFIG=1
fi

if [[ $DRY_RUN -eq 1 ]]; then
  note "[dry-run] scp ${ARTIFACT##*/} → $SERVER:$STAGED"
  if [[ $UPLOAD_CONFIG -eq 1 ]]; then
    note "[dry-run] scp config/airlines.json → $SERVER:$STAGED_CONFIG"
  fi
  note "[dry-run] 服务器上：备份 → 停服务 → 备份历史库 → 替换规则 → 原子替换二进制 → 启动 → 健康检查 → 清理旧备份"
  if [[ "$KEEP_BACKUPS" == "0" ]]; then
    note "[dry-run] 备份保留：全部（--keep-backups 0）"
  else
    note "[dry-run] 备份保留：最近 $KEEP_BACKUPS 份"
  fi
  echo "==> [5/6] [dry-run] 跳过"
  echo "==> [6/6] [dry-run] 完成后校验 $health_url 的 ok=true"
  exit 0
fi

if [[ $ASSUME_YES -eq 0 ]]; then
  read -r -p "确认部署到 $SERVER？[y/N] " answer
  [[ "$answer" =~ ^[Yy]$ ]] || { echo "已取消"; exit 0; }
fi

scp -q -o BatchMode=yes -o StrictHostKeyChecking=accept-new "$ARTIFACT" "$SERVER:$STAGED" || die "上传二进制失败"
if [[ $UPLOAD_CONFIG -eq 1 ]]; then
  scp -q -o BatchMode=yes -o StrictHostKeyChecking=accept-new "$ROOT/config/airlines.json" "$SERVER:$STAGED_CONFIG" || die "上传航司规则失败"
fi

# ---------------------------------------------------------------------------
# 5. 服务器上升级
# ---------------------------------------------------------------------------
echo "==> [5/6] 服务器上升级"
install_script="$(mktemp_tracked)"
cat >"$install_script" <<'REMOTE_INSTALL'
set -euo pipefail
: "${REMOTE_DIR:?}" "${SERVICE:?}" "${PORT:?}" "${STAGED:?}" "${SHA256:?}" "${BACKUP_DIR:?}"

UPLOAD_CONFIG="${UPLOAD_CONFIG:-0}"
STAGED_CONFIG="${STAGED_CONFIG:-}"
SKIP_DB_BACKUP="${SKIP_DB_BACKUP:-0}"
KEEP_BACKUPS="${KEEP_BACKUPS:-2}"
CLEAN_STRAY="${CLEAN_STRAY:-0}"
COMMIT="${COMMIT:-}"

BIN="$REMOTE_DIR/arrival-tracker"
CFG="$REMOTE_DIR/config/airlines.json"
TS="$(date +%Y%m%d-%H%M%S)"
BACKUP_BIN="$BACKUP_DIR/arrival-tracker-$TS"
BACKUP_CFG="$BACKUP_DIR/airlines-$TS.json"
BACKUP_DB="$BACKUP_DIR/history-$TS.tar.gz"

OWNER="$(systemctl show -p User --value "$SERVICE" 2>/dev/null || true)"; OWNER="${OWNER:-root}"
GROUP="$(systemctl show -p Group --value "$SERVICE" 2>/dev/null || true)"; GROUP="${GROUP:-$OWNER}"

log() { printf '%s\n' "$*"; }

# prune_backups 部署成功后清理旧备份，只保留最近 $KEEP_BACKUPS 份。
#
# 一次部署会在 BACKUP_DIR 里留下同一时间戳的 2~3 个文件（二进制 / 规则 / 历史库），
# 所以按时间戳成组保留，不能逐个文件数——否则同一批会被算成好几份。
# KEEP_BACKUPS=0 表示不清理（保留全部）。只在健康检查通过后调用，失败绝不删旧备份。
prune_backups() {
  if [ "$KEEP_BACKUPS" = "0" ]; then
    log "[清理] 保留全部备份（--keep-backups 0）"
    return 0
  fi
  local stamps ts index=0 file
  stamps="$(
    {
      ls -1 "$BACKUP_DIR"/arrival-tracker-* "$BACKUP_DIR"/airlines-*.json "$BACKUP_DIR"/history-*.tar.gz 2>/dev/null || true
    } | sed -e 's#.*/##' \
        -e 's/^arrival-tracker-//' \
        -e 's/^airlines-//' -e 's/\.json$//' \
        -e 's/^history-//' -e 's/\.tar\.gz$//' \
      | sort -ru
  )" || true
  while IFS= read -r ts; do
    [ -n "$ts" ] || continue
    index=$((index + 1))
    if [ "$index" -le "$KEEP_BACKUPS" ]; then
      continue
    fi
    for file in "$BACKUP_DIR/arrival-tracker-$ts" "$BACKUP_DIR/airlines-$ts.json" "$BACKUP_DIR/history-$ts.tar.gz"; do
      [ -f "$file" ] || continue
      if rm -f -- "$file" 2>/dev/null; then
        log "[清理] 删除旧备份 $(basename "$file")"
      else
        log "[清理] 删除失败（保留）$file"
      fi
    done
  done <<EOF
$stamps
EOF
  return 0
}

rollback() {
  log "[回滚] 用 $BACKUP_BIN 恢复旧版本"
  if [ -f "$BACKUP_BIN" ]; then
    cp -a "$BACKUP_BIN" "$BIN.restore"
    chown "$OWNER:$GROUP" "$BIN.restore" 2>/dev/null || true
    chmod 755 "$BIN.restore"
    mv -f "$BIN.restore" "$BIN"
    log "[回滚] 二进制已恢复"
  else
    log "[回滚] 没有备份文件，无法恢复二进制"
  fi
  if [ "$UPLOAD_CONFIG" = "1" ] && [ -f "$BACKUP_CFG" ]; then
    cp -a "$BACKUP_CFG" "$CFG.restore"
    chown "$OWNER:$GROUP" "$CFG.restore" 2>/dev/null || true
    chmod 644 "$CFG.restore"
    mv -f "$CFG.restore" "$CFG"
    log "[回滚] 航司规则已恢复"
  fi
  systemctl start "$SERVICE" >/dev/null 2>&1 || true
  log "[回滚] 已尝试启动，核对：systemctl status $SERVICE"
}

on_exit() {
  rc=$?
  if [ "$rc" -ne 0 ]; then
    log "[失败] 退出码 $rc"
    rollback
  fi
  exit "$rc"
}
trap on_exit EXIT

mkdir -p "$BACKUP_DIR"

if [ -n "$COMMIT" ]; then
  log "[0/7] 本次部署的提交：$COMMIT"
fi

log "[1/7] 备份当前二进制 → $BACKUP_BIN"
if [ -f "$BIN" ]; then
  cp -a "$BIN" "$BACKUP_BIN"
else
  log "      当前没有 $BIN，跳过备份"
fi

log "[2/7] 停止服务 $SERVICE"
systemctl stop "$SERVICE" 2>/dev/null || true

if [ "$SKIP_DB_BACKUP" = "0" ] && [ -f "$REMOTE_DIR/data/history.db" ]; then
  log "[3/7] 备份历史库 → $BACKUP_DB"
  dbfiles="history.db"
  [ -f "$REMOTE_DIR/data/history.db-wal" ] && dbfiles="$dbfiles history.db-wal"
  [ -f "$REMOTE_DIR/data/history.db-shm" ] && dbfiles="$dbfiles history.db-shm"
  if ! ( cd "$REMOTE_DIR/data" && tar czf "$BACKUP_DB" $dbfiles ); then
    log "      历史库备份失败（继续部署，databases 未受影响）"
  fi
else
  log "[3/7] 跳过历史库备份"
fi

if [ "$UPLOAD_CONFIG" = "1" ] && [ -n "$STAGED_CONFIG" ] && [ -f "$STAGED_CONFIG" ]; then
  log "[4/7] 更新航司规则"
  if [ -f "$CFG" ]; then
    cp -a "$CFG" "$BACKUP_CFG"
    log "      旧规则已备份 → $BACKUP_CFG"
  fi
  cp -f "$STAGED_CONFIG" "$CFG.new"
  chown "$OWNER:$GROUP" "$CFG.new" 2>/dev/null || true
  chmod 644 "$CFG.new"
  mv -f "$CFG.new" "$CFG"
else
  log "[4/7] 保留服务器上的航司规则"
fi

log "[5/7] 原子替换二进制"
want="$(sha256sum "$STAGED" | awk '{print $1}')"
if [ "$want" != "$SHA256" ]; then
  log "上传文件校验失败：期望 $SHA256，实际 $want"
  exit 1
fi
cp -f "$STAGED" "$BIN.new"
chown "$OWNER:$GROUP" "$BIN.new" 2>/dev/null || true
chmod 755 "$BIN.new"
mv -f "$BIN.new" "$BIN"
got="$(sha256sum "$BIN" | awk '{print $1}')"
if [ "$got" != "$SHA256" ]; then
  log "安装后校验失败：期望 $SHA256，实际 $got"
  exit 1
fi
log "      SHA256 校验通过"

if [ "$CLEAN_STRAY" = "1" ]; then
  log "[5/7] 清理误传文件"
  for f in "$REMOTE_DIR/config"/arrival-tracker-linux-* "$REMOTE_DIR/data"/arrival-tracker-linux-* "$REMOTE_DIR"/arrival-tracker-linux-*; do
    if [ -f "$f" ]; then
      log "      删除 $f"
      rm -f "$f"
    fi
  done
  for d in "$REMOTE_DIR"/-run*; do
    if [ -d "$d" ]; then
      log "      删除目录 $d"
      rm -rf "$d"
    fi
  done
fi

log "[6/7] 启动服务"
systemctl start "$SERVICE"

log "[7/7] 健康检查 http://127.0.0.1:$PORT/api/health"
ok=0
body=""
for _ in $(seq 1 40); do
  sleep 1
  body="$(curl -fsS --max-time 2 "http://127.0.0.1:$PORT/api/health" 2>/dev/null || true)"
  case "$body" in
    *'"ok":true'*) ok=1; break ;;
  esac
  if ! systemctl is-active --quiet "$SERVICE"; then
    log "      服务已退出，最近日志："
    journalctl -u "$SERVICE" -n 25 --no-pager 2>/dev/null || true
    break
  fi
done

if [ "$ok" != "1" ]; then
  log "健康检查未通过：${body:-无响应}"
  exit 1
fi

rm -f "$STAGED" 2>/dev/null || true
if [ -n "$STAGED_CONFIG" ]; then
  rm -f "$STAGED_CONFIG" 2>/dev/null || true
fi

# 健康检查已通过，才清理旧备份（失败路径不能删，回滚还要用）；
# 清理本身出问题也不能把一次成功的部署变成失败（否则 trap 会回滚到旧版本）。
prune_backups || log "[清理] 清理旧备份失败（不影响本次部署）"

log "健康检查通过：$body"
log "二进制备份：$BACKUP_BIN"
if [ "$KEEP_BACKUPS" = "0" ]; then
  log "备份保留：全部（--keep-backups 0）"
else
  log "备份保留：最近 $KEEP_BACKUPS 份（--keep-backups N 可改）"
fi
REMOTE_INSTALL

if ! ssh "${SSH_OPTS[@]}" "$SERVER" \
  "$(remote_env) STAGED='$STAGED' SHA256='$SHA256' UPLOAD_CONFIG='$UPLOAD_CONFIG' STAGED_CONFIG='$STAGED_CONFIG' SKIP_DB_BACKUP='$SKIP_DB_BACKUP' KEEP_BACKUPS='$KEEP_BACKUPS' CLEAN_STRAY='$CLEAN_STRAY' COMMIT='$COMMIT' bash -s" \
  <"$install_script"; then
  echo ""
  echo "部署失败。服务若没能自动恢复，先回滚："
  echo "  wsl -e bash tools/wsl-deploy.sh --rollback"
  exit 1
fi

# ---------------------------------------------------------------------------
# 6. 本机侧复核
# ---------------------------------------------------------------------------
echo "==> [6/6] 复核"
final_sha="$(ssh "${SSH_OPTS[@]}" "$SERVER" "sha256sum '$REMOTE_BIN' 2>/dev/null | awk '{print \$1}'" 2>/dev/null || true)"
if [[ "$final_sha" != "$SHA256" ]]; then
  echo "复核失败：服务器二进制 SHA256='${final_sha:-读取失败}'，期望 $SHA256"
  echo "回滚：wsl -e bash tools/wsl-deploy.sh --rollback"
  exit 1
fi
note "二进制校验一致"

health_body=""
for _ in $(seq 1 10); do
  health_body="$(curl -fsS --max-time 3 "$health_url" 2>/dev/null || true)"
  case "$health_body" in *'"ok":true'*) break ;; esac
  sleep 1
done
case "$health_body" in
  *'"ok":true'*) note "健康检查（$health_url）：$health_body" ;;
  *)
    note "从本机访问 $health_url 未拿到 ok=true（服务器本机已通过，可能是网络/防火墙）"
    health_body=""
    ;;
esac

echo ""
echo "部署成功"
[[ -n "$COMMIT" ]] && echo "  提交：$COMMIT（已写入本地 git，未 push）"
echo "  访问：http://$HOST:$PORT/"
echo "  备份：$BACKUP_DIR/arrival-tracker-<时间戳>"
if [[ "$KEEP_BACKUPS" == "0" ]]; then
  echo "  保留：全部备份（--keep-backups 0）"
else
  echo "  保留：最近 $KEEP_BACKUPS 份（--keep-backups N 可改，0 = 不清理）"
fi
echo "  回滚：wsl -e bash tools/wsl-deploy.sh --rollback"
echo "  日志：ssh $SERVER 'journalctl -u $SERVICE -f'"