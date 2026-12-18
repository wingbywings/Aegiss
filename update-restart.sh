#!/usr/bin/env bash
# 从本地源码构建并重启 Aegiss ReAct 工作台。只提示远端进度，不自动合并。
# 可用 AEGISS_HOME、AEGISS_SERVICE_ADDR、AEGISS_PG_DSN、AEGISS_DATA_DIR
# 和 AEGISS_PUBLIC_DNS_FALLBACK 覆盖部署参数。
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
cd "$REPO_DIR"

step() { printf '\n\033[36m[*]\033[0m %s\n' "$*"; }
ok()   { printf '\033[32m[+]\033[0m %s\n' "$*"; }
die()  { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
用法: ./update-restart.sh [--force | --check]
  默认       本地构建输入有变化或服务未运行时，测试、构建并重启
  --force    即使源码未变也重新构建并重启（例如调整了启动环境变量）
  --check    只测试和构建，不部署、不停止或启动服务
  -h, --help 显示帮助
EOF
}

[ "$#" -le 1 ] || die "参数过多，请查看 --help"
case "${1:-}" in
  "") mode=auto ;;
  --force) mode=force ;;
  --check) mode=check ;;
  -h|--help) usage; exit 0 ;;
  *) die "未知参数 ${1}，请查看 --help" ;;
esac

AEGISS_HOME="${AEGISS_HOME:-$HOME/.aegiss}"
[[ "$AEGISS_HOME" = /* ]] || AEGISS_HOME="$REPO_DIR/$AEGISS_HOME"
if [ -d "$AEGISS_HOME" ]; then AEGISS_HOME="$(cd "$AEGISS_HOME" && pwd -P)"; fi
LISTEN_ADDR="${AEGISS_SERVICE_ADDR:-127.0.0.1:8585}"
export AEGISS_PG_DSN="${AEGISS_PG_DSN:-dbname=aegiss}"
export AEGISS_DATA_DIR="${AEGISS_DATA_DIR:-$AEGISS_HOME/data}"
[[ "$AEGISS_DATA_DIR" = /* ]] || AEGISS_DATA_DIR="$REPO_DIR/$AEGISS_DATA_DIR"
export AEGISS_PUBLIC_DNS_FALLBACK="${AEGISS_PUBLIC_DNS_FALLBACK:-google}"

for tool in go node npm rsync; do
  command -v "$tool" >/dev/null || die "缺少构建工具 $tool"
done
target="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"
VERSION="${AEGISS_BUILD_VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
VERSION="${VERSION#v}"

# 指纹包含路径和内容，能识别删除、重命名及保留原时间戳的文件。
# Git 排除 node_modules、Next.js 导出目录和上次同步的嵌入资源。
source_digest() {
  if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then return 0; fi
  git ls-files -z --cached --others --exclude-standard -- \
    '*.go' go.mod go.sum cmd db/runstore/migrations skills workers/browser web \
    Dockerfile.browser-worker scripts/ensure-browser-worker.sh scripts/build-output.sh build.sh update-restart.sh |
    node -e '
      const fs = require("node:fs");
      const crypto = require("node:crypto");
      const hash = crypto.createHash("sha256").update(JSON.stringify(process.argv.slice(1)));
      const paths = fs.readFileSync(0, "utf8").split("\0").filter(Boolean).sort();
      for (const path of paths) {
        if (!fs.statSync(path, { throwIfNoEntry: false })?.isFile()) continue;
        hash.update(path).update("\0").update(crypto.createHash("sha256").update(fs.readFileSync(path)).digest());
      }
      console.log(hash.digest("hex"));
    ' "$target" "$VERSION"
}

# lsof 的 -Fn 保留带空格的路径。只管理本部署目录下的主服务。
service_binary() {
  if [ -L "/proc/$1/exe" ]; then
    readlink "/proc/$1/exe"
  else
    lsof -nP -a -p "$1" -d txt -Fn 2>/dev/null |
      awk '/^n.*\/aegiss$/ && !seen++ {print substr($0, 2)}'
  fi
}

find_service() {
  local pid bin
  for pid in $(pgrep -x aegiss 2>/dev/null || true); do
    bin="$(service_binary "$pid" || true)"
    case "$bin" in
      "$AEGISS_HOME"/native-*/aegiss|"$REPO_DIR"/dist/*/aegiss)
        [ -z "$old_pid" ] || die "发现多个本地 Aegiss 实例，无法确定要重启的进程。"
        old_pid="$pid"
        old_bin="$bin"
        ;;
    esac
  done
}

old_pid=""
old_bin=""
if [ "$mode" != check ]; then
  for tool in curl pgrep; do
    command -v "$tool" >/dev/null || die "缺少部署工具 $tool"
  done
  [ -d /proc/self ] || command -v lsof >/dev/null || die "缺少进程检查工具 lsof"
  step "检查远端更新"
  if upstream="$(git rev-parse --abbrev-ref '@{upstream}' 2>/dev/null)"; then
    if GIT_TERMINAL_PROMPT=0 git fetch --quiet 2>/dev/null; then
      behind="$(git rev-list --count "HEAD..$upstream")"
      echo "上游 $upstream 有 $behind 个未合入的提交，本次仅构建本地代码。"
    else
      echo "无法访问上游，继续使用本地代码。"
    fi
  else
    echo "未设置上游，使用本地代码。"
  fi
  find_service
fi

digest="$(source_digest)"
if [ "$mode" = auto ] && [ -n "$old_bin" ] && [ -n "$digest" ] &&
   [ -f "$old_bin.sources" ] && [ "$(cat "$old_bin.sources")" = "$digest" ]; then
  ok "当前版本已运行（PID ${old_pid}），源码无变化。需要重建时使用 --force。"
  exit 0
fi

work="$(mktemp -d "${TMPDIR:-/tmp}/aegiss-build.XXXXXXXX")"
trap 'rm -rf "$work"' EXIT
BIN="$work/aegiss"
RECOVERY="$work/aegiss-recovery"

if [ "$mode" != check ]; then
  step "准备 Playwright 浏览器沙箱"
  ./scripts/ensure-browser-worker.sh
fi

step "构建 ReAct 工作台和本机程序（${target}）"
skip_ci="${AEGISS_SKIP_NPM_CI:-1}"
if [ ! -x web/node_modules/.bin/next ] || [ web/package-lock.json -nt web/node_modules/.package-lock.json ]; then
  skip_ci=0
fi
AEGISS_RELEASE=0 AEGISS_PACKAGE=0 AEGISS_SKIP_FRONTEND=0 AEGISS_SKIP_NPM_CI="$skip_ci" \
  AEGISS_BUILD_VERSION="$VERSION" AEGISS_OUTPUT="$BIN" \
  ./build.sh --target "$target" --no-compress >"$work/build.log" 2>&1 || {
    tail -30 "$work/build.log" >&2
    die "构建失败，已中止更新。"
  }
tail -3 "$work/build.log"
[ -x "$BIN" ] && [ -x "$RECOVERY" ] || die "构建产物不完整。"
ui=server/runtime/webui/dist
for route in tasks chat materials artifacts knowledge skills approvals settings; do
  [ -s "$ui/$route/index.html" ] || die "嵌入资源缺少 /$route/ 页面。"
done
[ ! -e "$ui/workbench" ] || die "嵌入资源仍包含旧工作台。"
[ -s "$ui/aegiss-sw.js" ] && [ -s "$ui/aegiss.webmanifest" ] || die "缺少 PWA 资源。"

step "运行 ReAct 前端测试"
(cd web && npm run test:i18n && npm run test:utils) || die "前端测试失败，已中止更新。"
step "运行带嵌入界面的 Go 测试"
go test -tags embedui -count=1 ./... || die "Go 测试失败，已中止更新。"
SCHEMA="$("$BIN" -schema-version 2>/dev/null)" || die "无法执行新版本。"
[[ "$SCHEMA" =~ ^[0-9]+$ ]] || die "无法读取新版本的数据库结构版本。"
[ "$("$BIN" -version 2>/dev/null)" = "Aegiss $VERSION" ] || die "构建版本不匹配。"
[ "$digest" = "$(source_digest)" ] || die "构建期间源码有变化，请重新运行。"
if [ "$mode" = check ]; then
  ok "ReAct 构建及测试通过，版本 ${VERSION}，schema ${SCHEMA}。未部署或重启。"
  exit 0
fi

step "部署本机程序"
mkdir -p "$AEGISS_HOME/logs" "$AEGISS_DATA_DIR"
NEWDIR="$(mktemp -d "$AEGISS_HOME/native-$SCHEMA.${VERSION//\//-}-$(date +%m%d-%H%M%S).XXXXXX")"
cp "$BIN" "$RECOVERY" "$NEWDIR/"
chmod +x "$NEWDIR/aegiss" "$NEWDIR/aegiss-recovery"
LOG_FILE="$AEGISS_HOME/logs/native-$SCHEMA.log"
touch "$LOG_FILE"
ok "已部署到 $NEWDIR"

if [ -n "$old_pid" ]; then
  step "等待旧进程退出（PID ${old_pid}）"
  [ "$(service_binary "$old_pid" || true)" = "$old_bin" ] || die "原进程已变化，请重新运行。"
  kill -TERM "$old_pid"
  for _ in {1..60}; do
    kill -0 "$old_pid" 2>/dev/null || break
    sleep 0.5
  done
  if kill -0 "$old_pid" 2>/dev/null; then
    die "旧进程尚未退出，已中止启动以避免重复运行。"
  fi
fi

step "启动新版本（监听 ${LISTEN_ADDR}）"
# nohup/disown 仍会继承部署终端的进程组。用已有的 Node 创建独立会话，
# 让服务只持有 /dev/null 和日志文件，启动器退出后再检查实际服务 PID。
NEW_PID="$(
  cd "$NEWDIR" || exit 1
  node - "$LISTEN_ADDR" "$LOG_FILE" <<'NODE'
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const [address, logPath] = process.argv.slice(2);
const log = fs.openSync(logPath, "a");
const service = spawn("./aegiss", ["-addr", address], {
  detached: true,
  stdio: ["ignore", log, log],
});
fs.closeSync(log);
service.once("error", err => {
  console.error(err.message);
  process.exitCode = 1;
});
service.once("spawn", () => {
  service.unref();
  console.log(service.pid);
});
NODE
)" || die "无法启动后台服务，请查看日志 $LOG_FILE"
[[ "$NEW_PID" =~ ^[1-9][0-9]*$ ]] || die "无法获取后台服务 PID。"

probe_addr="${LISTEN_ADDR%%,*}"
case "$probe_addr" in
  :*|0.0.0.0:*) probe_addr="127.0.0.1:${probe_addr##*:}" ;;
  '[::]:'*) probe_addr="[::1]:${probe_addr##*:}" ;;
esac
base="http://$probe_addr"
probe() {
  curl --noproxy '*' -fs --max-time 3 "$@"
}

check_ready() {
  probe "$base/api/health" | node -e '
    const h = JSON.parse(require("node:fs").readFileSync(0, "utf8"));
    if (h.status !== "ready" || String(h.schema_version) !== process.argv[1] || h.version !== process.argv[2]) process.exit(1);
  ' "$SCHEMA" "$VERSION" 2>/dev/null || return 1
  [ "$(probe -o /dev/null -w '%{redirect_url}' "$base/")" = "$base/tasks/" ] || return 1
  local route
  for route in tasks settings; do
    [ "$(probe -o "$work/$route.html" -w '%{http_code}' "$base/$route/")" = 200 ] || return 1
    cmp -s "$work/$route.html" "$ui/$route/index.html" || return 1
  done
}

step "检查数据库、服务版本和 ReAct 页面"
for _ in {1..35}; do
  kill -0 "$NEW_PID" 2>/dev/null || break
  if check_ready && [ "$(service_binary "$NEW_PID" || true)" = "$NEWDIR/aegiss" ]; then
    printf '%s\n' "$digest" >"$NEWDIR/aegiss.sources"
    ok "更新完成，版本 ${VERSION}，schema ${SCHEMA}，PID $NEW_PID"
    echo "  工作台 $base/tasks/"
    echo "  设置   $base/settings/"
    echo "  日志   $LOG_FILE"
    exit 0
  fi
  sleep 1
done
tail -20 "$LOG_FILE" >&2
die "启动或健康检查失败，请查看日志 $LOG_FILE"
