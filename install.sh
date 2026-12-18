#!/usr/bin/env bash
# Aegiss Installation Script
# Supports:
#   1) Docker Compose deployment
#   2) Local Go build & run
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

# shellcheck source=scripts/deploy-lib.sh
. ./scripts/deploy-lib.sh

ensure_docker() {
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    ok_l "已检测到 docker 与 docker compose" "Detected docker and docker compose"
    return 0
  fi
  die_l "请先安装 Docker 与 Docker Compose 插件" "Please install Docker and Docker Compose first"
}

install_docker() {
  local tag="${1:-}" skip_pull="${2:-0}" with_sandbox="${3:-0}"
  ensure_docker
  prepare_env_for_docker "$tag" .env
  [ -f "$COMPOSE_FILE" ] || die_l "未找到编排文件：${COMPOSE_FILE}" "Compose file not found: ${COMPOSE_FILE}"

  if [ "$with_sandbox" = "1" ]; then
    env_set AEGISS_SANDBOX_MODE "docker" .env
    ensure_sandbox_prereqs .env
  elif [ "$with_sandbox" = "0" ] && [ "$(env_get AEGISS_SANDBOX_MODE .env)" = "local" ]; then
    warn_l "检测到 .env 中 AEGISS_SANDBOX_MODE=local：Docker 容器内无 bubblewrap，Agent 的 Bash 与本地 stdio MCP 将不可用；如需启用请传 --with-sandbox 或设为 docker 并配置绝对路径 AEGISS_HOST_DATA_DIR" \
           "AEGISS_SANDBOX_MODE=local in .env: Agent Bash and local stdio MCP will fail inside Docker (no bubblewrap); pass --with-sandbox or set docker with an absolute AEGISS_HOST_DATA_DIR"
  elif [ "$with_sandbox" = "local" ]; then
    env_set AEGISS_SANDBOX_MODE "local" .env
    warn_l "已禁用 Docker 沙箱（AEGISS_SANDBOX_MODE=local）：Docker 容器内无 bubblewrap，Agent 的 Bash 与本地 stdio MCP 将不可用" \
           "Docker sandbox disabled (AEGISS_SANDBOX_MODE=local): Agent Bash and local stdio MCP will be unavailable inside Docker"
  else
    ensure_sandbox_prereqs .env
  fi
  if [ "$skip_pull" != "1" ]; then
    info_l "拉取镜像（如使用本地构建镜像可加 --skip-pull）…" "Pulling images (use --skip-pull for local builds)..."
    docker compose -f "$COMPOSE_FILE" pull || true
  fi
  info_l "启动容器栈…" "Starting Aegiss containers..."
  docker compose -f "$COMPOSE_FILE" up -d
  wait_healthy "$HEALTH_CHECK_URL" "$HEALTH_CHECK_TIMEOUT" "$COMPOSE_FILE"
  ok_l "Aegiss 安装并启动完成 → http://127.0.0.1:8585" "Aegiss installed and running -> http://127.0.0.1:8585"
}

install_local() {
  command -v go >/dev/null 2>&1 || die_l "未检测到 Go（>=1.26）" "Go (>=1.26) not found"
  info_l "使用 ./build.sh 编译本地产物…" "Building local Aegiss release via ./build.sh..."
  ./build.sh
  ok_l "本地编译完成，请配置 AEGISS_PG_DSN 与 AEGISS_DATA_DIR 后启动 ./aegiss" \
       "Local build complete; set AEGISS_PG_DSN and AEGISS_DATA_DIR then run ./aegiss"
}

usage() {
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    cat <<'USAGE'
用法: ./install.sh [选项]

选项:
  --docker            使用 Docker Compose 部署（默认）
  --local             本地源码编译部署
  --tag <TAG>         指定镜像标签（如 latest / v1.0.0）
  --with-sandbox      启用 docker-socket-proxy 与隔离沙箱（Docker 部署默认开启）
  --no-sandbox        禁用隔离沙箱，回退为 AEGISS_SANDBOX_MODE=local（容器内 Bash 与本地 stdio MCP 将不可用）
  --skip-pull         跳过 docker compose pull
  -y, --yes           非交互模式
  -h, --help          显示帮助信息
USAGE
  else
    cat <<'USAGE'
Usage: ./install.sh [OPTIONS]

Options:
  --docker            Deploy with Docker Compose (default)
  --local             Build and run locally from source
  --tag <TAG>         Specify image tag (e.g. latest / v1.0.0)
  --with-sandbox      Enable docker-socket-proxy & isolated sandbox (default for Docker)
  --no-sandbox        Disable isolated sandbox and fall back to AEGISS_SANDBOX_MODE=local (Bash and local stdio MCP unavailable in Docker)
  --skip-pull         Skip docker compose pull
  -y, --yes           Non-interactive mode
  -h, --help          Show this help message
USAGE
  fi
}

MODE="docker"
TAG=""
SKIP_PULL=0
WITH_SANDBOX=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --docker) MODE="docker"; shift ;;
    --local) MODE="local"; shift ;;
    --tag) TAG="${2:-}"; shift 2 ;;
    --with-sandbox) WITH_SANDBOX=1; shift ;;
    --no-sandbox) WITH_SANDBOX="local"; shift ;;
    --skip-pull) SKIP_PULL=1; shift ;;
    -y|--yes) export AEGISS_NONINTERACTIVE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die_l "未知参数: $1" "Unknown argument: $1" ;;
  esac
done

case "$MODE" in
  docker) install_docker "$TAG" "$SKIP_PULL" "$WITH_SANDBOX" ;;
  local) install_local ;;
esac
