#!/usr/bin/env bash
# Aegiss Upgrade and Rollback Script
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

# shellcheck source=scripts/deploy-lib.sh
. ./scripts/deploy-lib.sh

usage() {
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    cat <<'USAGE'
用法: ./update.sh [动作] [选项]

动作:
  --upgrade                  升级 Docker 部署（自动创建回滚快照）
  --rollback [SNAPSHOT_ID]   回滚到指定或最新历史快照
  --list-snapshots           列出所有可用快照
  --local                    本地源码重新编译更新

选项:
  --tag <TAG>                指定目标镜像标签
  --restore-db               配合 --rollback 恢复数据库备份
  --no-db-backup             创建快照时跳过 pg_dump
  --with-sandbox             启用 docker-socket-proxy 与隔离沙箱（Docker 部署默认开启）
  --no-sandbox               禁用隔离沙箱，回退为 AEGISS_SANDBOX_MODE=local（容器内 Bash 与本地 stdio MCP 将不可用）
  --skip-pull                跳过镜像拉取
  -y, --yes                  非交互模式
  -h, --help                 显示帮助信息
USAGE
  else
    cat <<'USAGE'
Usage: ./update.sh [ACTION] [OPTIONS]

Actions:
  --upgrade                  Upgrade Docker deployment with automatic rollback snapshot
  --rollback [SNAPSHOT_ID]   Roll back to the specified or latest snapshot
  --list-snapshots           List available deployment snapshots
  --local                    Rebuild locally from source

Options:
  --tag <TAG>                Specify target image tag
  --restore-db               Restore PostgreSQL dump alongside --rollback
  --no-db-backup             Skip pg_dump when creating snapshot
  --with-sandbox             Enable docker-socket-proxy & isolated sandbox (default for Docker)
  --no-sandbox               Disable isolated sandbox and fall back to AEGISS_SANDBOX_MODE=local (Bash and local stdio MCP unavailable in Docker)
  --skip-pull                Skip docker compose pull
  -y, --yes                  Non-interactive mode
  -h, --help                 Show this help message
USAGE
  fi
}

upgrade_docker() {
  local tag="${1:-}" skip_db="${2:-0}" skip_pull="${3:-0}" with_sandbox="${4:-0}"
  command -v docker >/dev/null 2>&1 || die_l "未检测到 docker" "docker not found"
  [ -f "$COMPOSE_FILE" ] || die_l "未找到编排文件：${COMPOSE_FILE}" "Compose file not found: ${COMPOSE_FILE}"

  local snap_id
  snap_id="$(create_deploy_snapshot "upgrade" "$skip_db")"
  ok_l "已创建回滚快照：${snap_id}" "Created rollback snapshot: ${snap_id}"

  prepare_env_for_docker "$tag" .env
  if [ "$with_sandbox" = "1" ]; then
    env_set AEGISS_SANDBOX_MODE "docker" .env
    ensure_sandbox_prereqs .env
  elif [ "$with_sandbox" = "local" ]; then
    env_set AEGISS_SANDBOX_MODE "local" .env
    warn_l "已禁用 Docker 沙箱（AEGISS_SANDBOX_MODE=local）：Docker 容器内无 bubblewrap，Agent 的 Bash 与本地 stdio MCP 将不可用" \
           "Docker sandbox disabled (AEGISS_SANDBOX_MODE=local): Agent Bash and local stdio MCP will be unavailable inside Docker"
  elif [ "$(env_get AEGISS_SANDBOX_MODE .env)" != "local" ]; then
    ensure_sandbox_prereqs .env
  else
    warn_l "检测到 .env 中 AEGISS_SANDBOX_MODE=local：Docker 容器内无 bubblewrap，Agent 的 Bash 与本地 stdio MCP 将不可用；如需启用请传 --with-sandbox 或设为 docker 并配置绝对路径 AEGISS_HOST_DATA_DIR" \
           "AEGISS_SANDBOX_MODE=local in .env: Agent Bash and local stdio MCP will fail inside Docker (no bubblewrap); pass --with-sandbox or set docker with an absolute AEGISS_HOST_DATA_DIR"
  fi
  if [ "$skip_pull" != "1" ]; then
    docker compose -f "$COMPOSE_FILE" pull || true
  fi
  deploy_with_rollback "$snap_id"
  ok_l "升级完成 → http://127.0.0.1:8585" "Upgrade complete -> http://127.0.0.1:8585"
}

update_local() {
  command -v go >/dev/null 2>&1 || die_l "未检测到 Go" "Go not found"
  if [ -x ./aegiss ]; then
    cp ./aegiss ./aegiss.old
  fi
  ./build.sh
  ok_l "本地编译完成，请重启服务以应用更新" "Local rebuild complete; restart aegiss to apply"
}

ACTION="upgrade"
TARGET_SNAP=""
TAG=""
RESTORE_DB=0
NO_DB_BACKUP=0
SKIP_PULL=0
WITH_SANDBOX=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --upgrade) ACTION="upgrade"; shift ;;
    --rollback)
      ACTION="rollback"
      if [ "${2:-}" != "" ] && [ "${2#-}" = "${2}" ]; then
        TARGET_SNAP="$2"
        shift 2
      else
        shift
      fi
      ;;
    --list-snapshots) ACTION="list"; shift ;;
    --local) ACTION="local"; shift ;;
    --tag) TAG="${2:-}"; shift 2 ;;
    --restore-db) RESTORE_DB=1; shift ;;
    --no-db-backup) NO_DB_BACKUP=1; shift ;;
    --with-sandbox) WITH_SANDBOX=1; shift ;;
    --no-sandbox) WITH_SANDBOX="local"; shift ;;
    --skip-pull) SKIP_PULL=1; shift ;;
    -y|--yes) export AEGISS_NONINTERACTIVE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die_l "未知参数: $1" "Unknown argument: $1" ;;
  esac
done

case "$ACTION" in
  upgrade) upgrade_docker "$TAG" "$NO_DB_BACKUP" "$SKIP_PULL" "$WITH_SANDBOX" ;;
  rollback)
    if [ -z "$TARGET_SNAP" ] && [ -f "${DEPLOY_STATE_DIR}/latest" ]; then
      TARGET_SNAP="$(cat "${DEPLOY_STATE_DIR}/latest")"
    fi
    [ -n "$TARGET_SNAP" ] || die_l "没有可用回滚快照" "No rollback snapshot available"
    rollback_to_snapshot "$TARGET_SNAP" "$RESTORE_DB"
    ;;
  list) list_deploy_snapshots ;;
  local) update_local ;;
esac
