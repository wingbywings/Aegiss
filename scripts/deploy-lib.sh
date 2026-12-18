#!/usr/bin/env bash
# Aegiss Docker deployment, upgrade, and rollback library.
# Sourced by install.sh and update.sh; compatible with macOS Bash 3.2 and Linux Bash 4/5.

DEPLOY_STATE_DIR="${AEGISS_DEPLOY_STATE_DIR:-.aegiss-deploy}"
DEPLOY_SNAP_DIR="${DEPLOY_STATE_DIR}/snapshots"
DEPLOY_MAX_SNAPSHOTS="${AEGISS_DEPLOY_MAX_SNAPSHOTS:-10}"
COMPOSE_FILE="${AEGISS_COMPOSE_FILE:-docker-compose.yml}"
HEALTH_CHECK_URL="${AEGISS_HEALTH_URL:-http://127.0.0.1:8585/api/health}"
HEALTH_CHECK_TIMEOUT="${AEGISS_HEALTH_TIMEOUT:-60}"

detect_system_timezone() {
  local tz=""
  if [ -n "${TZ:-}" ]; then
    tz="${TZ#:}"
  elif [ -r /etc/timezone ]; then
    tz="$(tr -d ' \t\r\n' < /etc/timezone 2>/dev/null || true)"
  fi
  if [ -z "$tz" ] && [ -L /etc/localtime ]; then
    tz="$(readlink /etc/localtime 2>/dev/null || true)"
  fi
  if [ -z "$tz" ] && command -v timedatectl >/dev/null 2>&1; then
    tz="$(timedatectl show -p Timezone --value 2>/dev/null || true)"
  fi
  case "$tz" in
    *zoneinfo/*) tz="${tz#*zoneinfo/}" ;;
  esac
  printf '%s\n' "$tz"
}

detect_script_lang() {
  local override
  override="$(printf '%s' "${AEGISS_LANG:-}" | tr '[:upper:]' '[:lower:]')"
  case "$override" in
    zh|zh_*|zh-*) printf 'zh\n'; return 0 ;;
    en|en_*|en-*) printf 'en\n'; return 0 ;;
  esac

  local tz tz_lc
  tz="$(detect_system_timezone)"
  tz_lc="$(printf '%s' "$tz" | tr '[:upper:]' '[:lower:]')"
  case "$tz_lc" in
    asia/shanghai|asia/chongqing|asia/chungking|asia/harbin|asia/kashgar|asia/urumqi|\
    asia/hong_kong|asia/macau|asia/macao|asia/taipei|\
    prc|roc|hongkong|etc/gmt-8|cst-8|cst-8:*|hkt|hkt-8*)
      printf 'zh\n'
      return 0
      ;;
    "")
      local abbr offset
      abbr="$(date +%Z 2>/dev/null || true)"
      offset="$(date +%z 2>/dev/null || true)"
      if { [ "$abbr" = "CST" ] && [ "$offset" = "+0800" ]; } || [ "$abbr" = "HKT" ]; then
        printf 'zh\n'
        return 0
      fi
      ;;
  esac
  printf 'en\n'
}

AEGISS_SCRIPT_LANG="$(detect_script_lang)"

msg() {
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    printf '%s' "$1"
  else
    printf '%s' "$2"
  fi
}

info() { printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok()   { printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
info_l() { info "$(msg "$1" "$2")"; }
ok_l()   { ok   "$(msg "$1" "$2")"; }
warn_l() { warn "$(msg "$1" "$2")"; }
die_l()  { die  "$(msg "$1" "$2")"; }

ask() {
  local p="$1" d="${2:-}" a=""
  if [ "${AEGISS_NONINTERACTIVE:-0}" = "1" ]; then
    echo "$d"
    return 0
  fi
  read -rp "$p${d:+ [$d]}: " a
  echo "${a:-$d}"
}

ask_l() {
  ask "$(msg "$1" "$2")" "${3:-}"
}

is_yes() {
  case "${1:-}" in
    y|Y|yes|YES) return 0 ;;
    *) return 1 ;;
  esac
}

rand() {
  local n="${1:-24}"
  LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c "$n"
}

env_get() {
  local key="$1" file="${2:-.env}"
  [ -f "$file" ] || return 0
  awk -v k="$key" '
    index($0, k "=") == 1 {
      val = substr($0, length(k) + 2)
      sub(/\r$/, "", val)
      found = val
    }
    END {
      if (length(found) >= 2) {
        c1 = substr(found, 1, 1)
        c2 = substr(found, length(found), 1)
        if ((c1 == "\"" && c2 == "\"") || (c1 == "\x27" && c2 == "\x27")) {
          found = substr(found, 2, length(found) - 2)
        }
      }
      print found
    }
  ' "$file"
}

env_set() {
  local key="$1" val="$2" file="${3:-.env}" tmp
  umask 077
  [ -f "$file" ] || : > "$file"
  tmp="${file}.tmp.$$"
  awk -v k="$key" -v v="$val" '
    BEGIN { done = 0 }
    index($0, k "=") == 1 {
      if (!done) {
        print k "=" v
        done = 1
      }
      next
    }
    { print }
    END {
      if (!done) {
        print k "=" v
      }
    }
  ' "$file" > "$tmp"
  mv "$tmp" "$file"
}

env_ensure() {
  local key="$1" def="$2" file="${3:-.env}" cur
  cur="$(env_get "$key" "$file")"
  if [ -z "$cur" ]; then
    env_set "$key" "$def" "$file"
  fi
}

normalize_tag() {
  local tag="${1:-}"
  if [ -z "$tag" ] || [ "$tag" = "standalone" ]; then
    echo "latest"
    return 0
  fi
  case "$tag" in
    *-standalone) echo "${tag%-standalone}" ;;
    *) echo "$tag" ;;
  esac
}

find_service_cid() {
  local svc="$1" file="${2:-$COMPOSE_FILE}" cid=""
  if [ -n "$file" ] && [ -f "$file" ]; then
    cid="$(docker compose -f "$file" ps -a -q "$svc" 2>/dev/null | head -n 1 || true)"
    [ -n "$cid" ] && { echo "$cid"; return 0; }
  fi
  return 0
}

init_base_env() {
  local file="${1:-.env}"
  umask 077
  if [ ! -f "$file" ]; then
    if [ -f .env.example ]; then
      cp .env.example "$file"
    else
      : > "$file"
    fi
  fi
  local cur_pw legacy_pw
  cur_pw="$(env_get AEGISS_POSTGRES_PASSWORD "$file")"
  legacy_pw="$(env_get POSTGRES_PASSWORD "$file")"
  if [ -z "$cur_pw" ] || [ "$cur_pw" = "replace_with_a_unique_password" ]; then
    if [ -n "$legacy_pw" ] && [ "$legacy_pw" != "replace_with_a_unique_password" ]; then
      env_set AEGISS_POSTGRES_PASSWORD "$legacy_pw" "$file"
      env_set AEGISS_PG_DSN "postgresql://aegiss:${legacy_pw}@postgres:5432/aegiss?sslmode=disable" "$file"
    else
      local pw
      pw="$(ask_l 'Postgres 密码（回车随机生成）' 'Postgres password (Enter to auto-generate)' "$(rand 24)")"
      env_set AEGISS_POSTGRES_PASSWORD "$pw" "$file"
      env_set AEGISS_PG_DSN "postgresql://aegiss:${pw}@postgres:5432/aegiss?sslmode=disable" "$file"
    fi
  fi
  mkdir -p ./data
}

apply_image_tag() {
  local cur_image="${1:-}" tag="$2" base dir name
  if [ -z "$cur_image" ] || [ "$cur_image" = "aegiss:local" ]; then
    printf '%s:%s\n' "${AEGISS_IMAGE_REPO:-ghcr.io/wingbywings/aegiss}" "$tag"
    return 0
  fi
  base="${cur_image%%@*}"
  case "$base" in
    */*)
      dir="${base%/*}"
      name="${base##*/}"
      printf '%s/%s:%s\n' "$dir" "${name%%:*}" "$tag"
      ;;
    *)
      printf '%s:%s\n' "${base%%:*}" "$tag"
      ;;
  esac
}

is_rollback_image_ref() {
  case "${1:-}" in
    aegiss-rollback/*) return 0 ;;
    *) return 1 ;;
  esac
}

is_snapshot_tag() {
  case "${1:-}" in
    [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]-*) return 0 ;;
    *) return 1 ;;
  esac
}

unpin_rollback_env() {
  local file="${1:-.env}" cur up
  cur="$(env_get AEGISS_IMAGE "$file")"
  if is_rollback_image_ref "$cur"; then
    up="$(env_get AEGISS_UPSTREAM_IMAGE "$file")"
    env_set AEGISS_IMAGE "${up:-aegiss:local}" "$file"
  fi
  cur="$(env_get AEGISS_TAG "$file")"
  if is_snapshot_tag "$cur"; then
    up="$(env_get AEGISS_UPSTREAM_TAG "$file")"
    env_set AEGISS_TAG "${up:-latest}" "$file"
  fi
}

prepare_env_for_docker() {
  local tag="${1:-}" file="${2:-.env}"
  init_base_env "$file"
  unpin_rollback_env "$file"
  local cur_docker_tok cur_host_data
  cur_docker_tok="$(env_get AEGISS_DOCKER_PROXY_TOKEN "$file")"
  if [ -z "$cur_docker_tok" ]; then
    env_set AEGISS_DOCKER_PROXY_TOKEN "$(rand 32)" "$file"
  fi
  cur_host_data="$(env_get AEGISS_HOST_DATA_DIR "$file")"
  case "$cur_host_data" in
    ""|"/absolute/path/to/data"|./*|../*|[^/]*)
      env_set AEGISS_HOST_DATA_DIR "$(pwd)/data" "$file"
      ;;
  esac
  env_ensure AEGISS_SANDBOX_MODE "docker" "$file"
  env_ensure AEGISS_SANDBOX_TRANSPARENT "false" "$file"
  env_ensure AEGISS_SANDBOX_IMAGE "aegiss-sandbox:local" "$file"
  env_ensure AEGISS_SANDBOX_NETWORK "aegiss-sandbox" "$file"
  if [ -n "$tag" ]; then
    local nt cur_img
    nt="$(normalize_tag "$tag")"
    cur_img="$(env_get AEGISS_IMAGE "$file")"
    env_set AEGISS_IMAGE "$(apply_image_tag "$cur_img" "$nt")" "$file"
    env_set AEGISS_TAG "$nt" "$file"
  fi
}

ensure_sandbox_prereqs() {
  local file="${1:-.env}" sbx_net sbx_img host_data
  sbx_net="$(env_get AEGISS_SANDBOX_NETWORK "$file")"
  sbx_net="${sbx_net:-aegiss-sandbox}"
  sbx_img="$(env_get AEGISS_SANDBOX_IMAGE "$file")"
  sbx_img="${sbx_img:-aegiss-sandbox:local}"
  host_data="$(env_get AEGISS_HOST_DATA_DIR "$file")"
  host_data="${host_data:-$(pwd)/data}"
  mkdir -p "$host_data"
  if [ "$(id -u)" -eq 0 ]; then
    chown 65532:65532 "$host_data" 2>/dev/null || chmod 0777 "$host_data" 2>/dev/null || true
  elif [ ! -w "$host_data" ] || [ "$(uname -s)" = "Linux" ]; then
    chmod 0777 "$host_data" 2>/dev/null || true
  fi
  env_set AEGISS_SANDBOX_MODE "docker" "$file"
  if ! docker network inspect "$sbx_net" >/dev/null 2>&1; then
    info_l "创建沙箱网络：${sbx_net}" "Creating sandbox network: ${sbx_net}"
    docker network create --driver bridge --opt com.docker.network.bridge.enable_icc=false --label aegiss.managed=true "$sbx_net" >/dev/null 2>&1 || true
  fi
  if [ "$sbx_img" = "aegiss-sandbox:local" ] && ! docker image inspect "$sbx_img" >/dev/null 2>&1 && [ -f Dockerfile.sandbox ]; then
    info_l "构建标准化沙箱镜像：${sbx_img}" "Building standardized sandbox image: ${sbx_img}"
    docker build -f Dockerfile.sandbox -t "$sbx_img" . >/dev/null 2>&1 || true
  fi
}

wait_healthy() {
  local url="${1:-$HEALTH_CHECK_URL}" timeout_s="${2:-$HEALTH_CHECK_TIMEOUT}" compose_file="${3:-$COMPOSE_FILE}"
  local start_ts now_ts elapsed=0 http_code cid state
  start_ts="$(date +%s)"
  while true; do
    if command -v curl >/dev/null 2>&1; then
      http_code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 "$url" 2>/dev/null || true)"
      case "$http_code" in
        2??|401)
          ok_l "健康检查通过：${url}" "Health check passed: ${url}"
          return 0
          ;;
      esac
    fi
    cid="$(find_service_cid aegiss "$compose_file")"
    if [ -n "$cid" ]; then
      state="$(docker inspect --format '{{.State.Status}}' "$cid" 2>/dev/null || true)"
      if [ "$state" = "exited" ] || [ "$state" = "dead" ]; then
        warn_l "aegiss 容器异常退出（state=${state}）" "aegiss container exited unexpectedly (state=${state})"
        return 1
      fi
    fi
    now_ts="$(date +%s)"
    elapsed=$((now_ts - start_ts))
    [ "$elapsed" -lt "$timeout_s" ] || break
    sleep 2
    now_ts="$(date +%s)"
    elapsed=$((now_ts - start_ts))
    [ "$elapsed" -lt "$timeout_s" ] || break
  done
  warn_l "等待 ${url} 就绪超时（${timeout_s}s）" "Timed out waiting for ${url} (${timeout_s}s)"
  return 1
}

snapshot_tag_image() {
  local img_id="$1" rb_tag="$2"
  [ -n "$img_id" ] || return 1
  if docker image inspect "$img_id" >/dev/null 2>&1; then
    docker tag "$img_id" "$rb_tag" >/dev/null 2>&1 && return 0
  fi
  return 1
}

prune_old_snapshots() {
  local max="${1:-$DEPLOY_MAX_SNAPSHOTS}" count=0 dir="" snap_id=""
  [ -d "$DEPLOY_SNAP_DIR" ] || return 0
  for dir in $(ls -1dt "${DEPLOY_SNAP_DIR}"/*/ 2>/dev/null || true); do
    count=$((count + 1))
    if [ "$count" -gt "$max" ]; then
      snap_id="$(basename "$dir")"
      docker rmi "aegiss-rollback/aegiss:${snap_id}" >/dev/null 2>&1 || true
      rm -rf "$dir"
    fi
  done
}

create_deploy_snapshot() {
  local reason="${1:-upgrade}" skip_db="${2:-0}"
  local ts snap_id snap_dir aegiss_cid pg_cid aegiss_ref="" aegiss_id="" aegiss_rb="" has_pg_dump="0"

  umask 077
  mkdir -p "$DEPLOY_SNAP_DIR"
  ts="$(date +%Y%m%d-%H%M%S)"
  snap_id="${ts}-${reason}"
  snap_dir="${DEPLOY_SNAP_DIR}/${snap_id}"
  mkdir -p "$snap_dir"

  [ -f .env ] && cp .env "${snap_dir}/dot.env"
  [ -f "$COMPOSE_FILE" ] && cp "$COMPOSE_FILE" "${snap_dir}/docker-compose.yml"

  if command -v docker >/dev/null 2>&1; then
    aegiss_cid="$(find_service_cid aegiss)"
    if [ -n "$aegiss_cid" ]; then
      aegiss_ref="$(docker inspect --format '{{.Config.Image}}' "$aegiss_cid" 2>/dev/null || true)"
      aegiss_id="$(docker inspect --format '{{.Image}}' "$aegiss_cid" 2>/dev/null || true)"
      if snapshot_tag_image "$aegiss_id" "aegiss-rollback/aegiss:${snap_id}"; then
        aegiss_rb="aegiss-rollback/aegiss:${snap_id}"
      fi
    fi

    if [ "$skip_db" != "1" ]; then
      pg_cid="$(find_service_cid postgres)"
      if [ -n "$pg_cid" ]; then
        if docker exec "$pg_cid" sh -c 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' 2>/dev/null | gzip > "${snap_dir}/postgres.sql.gz"; then
          has_pg_dump="1"
        else
          rm -f "${snap_dir}/postgres.sql.gz"
        fi
      fi
    fi
  fi

  cat > "${snap_dir}/meta.env" <<META
SNAPSHOT_ID=${snap_id}
CREATED_AT=${ts}
REASON=${reason}
AEGISS_IMAGE_REF=${aegiss_ref}
AEGISS_IMAGE_ID=${aegiss_id}
AEGISS_ROLLBACK_REF=${aegiss_rb}
HAS_PG_DUMP=${has_pg_dump}
META
  printf '%s\n' "$snap_id" > "${DEPLOY_STATE_DIR}/latest"
  prune_old_snapshots "$DEPLOY_MAX_SNAPSHOTS"
  printf '%s\n' "$snap_id"
}

list_deploy_snapshots() {
  [ -d "$DEPLOY_SNAP_DIR" ] || return 0
  local dir
  for dir in $(ls -1dt "${DEPLOY_SNAP_DIR}"/*/ 2>/dev/null || true); do
    local sid created reason ref
    sid="$(basename "$dir")"
    created="$(env_get CREATED_AT "${dir}/meta.env")"
    reason="$(env_get REASON "${dir}/meta.env")"
    ref="$(env_get AEGISS_IMAGE_REF "${dir}/meta.env")"
    printf '%s\t%s\t%s\t%s\n' "$sid" "$created" "$reason" "$ref"
  done
}

rollback_to_snapshot() {
  local snap_id="$1" restore_db="${2:-0}"
  local snap_dir="${DEPLOY_SNAP_DIR}/${snap_id}"
  [ -f "${snap_dir}/meta.env" ] || die_l "快照不存在：${snap_id}" "Snapshot not found: ${snap_id}"
  [ -f "${snap_dir}/dot.env" ] && cp "${snap_dir}/dot.env" .env
  [ -f "${snap_dir}/docker-compose.yml" ] && cp "${snap_dir}/docker-compose.yml" "$COMPOSE_FILE"

  local rb_ref up_ref
  rb_ref="$(env_get AEGISS_ROLLBACK_REF "${snap_dir}/meta.env")"
  up_ref="$(env_get AEGISS_IMAGE_REF "${snap_dir}/meta.env")"
  if [ -n "$rb_ref" ]; then
    [ -n "$up_ref" ] && env_set AEGISS_UPSTREAM_IMAGE "$up_ref" .env
    env_set AEGISS_IMAGE "$rb_ref" .env
  fi

  if [ "$restore_db" = "1" ] && [ -f "${snap_dir}/postgres.sql.gz" ]; then
    local pg_cid
    pg_cid="$(find_service_cid postgres "$COMPOSE_FILE")"
    if [ -n "$pg_cid" ]; then
      gzip -dc "${snap_dir}/postgres.sql.gz" | docker exec -i "$pg_cid" sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"' >/dev/null 2>&1 || true
    fi
  fi

  docker compose -f "$COMPOSE_FILE" up -d
  wait_healthy "$HEALTH_CHECK_URL" "$HEALTH_CHECK_TIMEOUT" "$COMPOSE_FILE"
  ok_l "已回滚到快照 ${snap_id}" "Rolled back to snapshot ${snap_id}"
}

deploy_with_rollback() {
  local snap_id="$1"
  if ! docker compose -f "$COMPOSE_FILE" up -d; then
    warn_l "容器启动失败，自动回滚到 ${snap_id}…" "Container startup failed; rolling back to ${snap_id}..."
    rollback_to_snapshot "$snap_id" 0
    return 1
  fi
  if ! wait_healthy "$HEALTH_CHECK_URL" "$HEALTH_CHECK_TIMEOUT" "$COMPOSE_FILE"; then
    warn_l "健康检查失败，自动回滚到 ${snap_id}…" "Health check failed; rolling back to ${snap_id}..."
    rollback_to_snapshot "$snap_id" 0
    return 1
  fi
}
