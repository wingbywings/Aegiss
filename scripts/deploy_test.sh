#!/usr/bin/env bash
# Automated verification for Aegiss deployment scripts: shell syntax checks,
# tag/env helpers, zh/en TZ language detection, snapshot creation, and rollback.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP_DIR="$(mktemp -d)"
trap 'chmod -R u+w "$TMP_DIR" 2>/dev/null || true; rm -rf "$TMP_DIR"' EXIT

pass() { printf 'PASS: %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
assert_eq() {
  local got="$1" want="$2" msg="$3"
  [ "$got" = "$want" ] || fail "${msg}: got='${got}' want='${want}'"
}
assert_contains() {
  local file="$1" needle="$2" msg="$3"
  grep -Fq -- "$needle" "$file" || fail "${msg}: '${needle}' not found in ${file}"
}

# 1. Shell syntax checks
bash -n "$REPO_ROOT/scripts/deploy-lib.sh"
bash -n "$REPO_ROOT/install.sh"
bash -n "$REPO_ROOT/update.sh"
bash -n "$REPO_ROOT/update-restart.sh"
bash -n "$REPO_ROOT/build.sh"
bash -n "$REPO_ROOT/dev.sh"
pass "shell syntax checks"

# 2. Tag normalization & .env helpers
(
  cd "$TMP_DIR"
  # shellcheck source=scripts/deploy-lib.sh
  . "$REPO_ROOT/scripts/deploy-lib.sh"
  assert_eq "$(normalize_tag "")" "latest" "empty tag -> latest"
  assert_eq "$(normalize_tag "standalone")" "latest" "legacy standalone -> latest"
  assert_eq "$(normalize_tag "v1.0.0-standalone")" "v1.0.0" "strip -standalone"
  assert_eq "$(normalize_tag "v1.0.0")" "v1.0.0" "keep semver tag"

  env_set FOO "/a/b|c&d" "$TMP_DIR/t.env"
  assert_eq "$(env_get FOO "$TMP_DIR/t.env")" "/a/b|c&d" "env_set/get special chars"
  env_set FOO "second" "$TMP_DIR/t.env"
  assert_eq "$(env_get FOO "$TMP_DIR/t.env")" "second" "env_set idempotent overwrite"
  assert_eq "$(grep -c '^FOO=' "$TMP_DIR/t.env")" "1" "single key entry"
)
pass "tag normalization and env helpers"

# 3. Timezone language detection & --help i18n
(
  # shellcheck source=scripts/deploy-lib.sh
  . "$REPO_ROOT/scripts/deploy-lib.sh"
  assert_eq "$(AEGISS_LANG= TZ=Asia/Shanghai detect_script_lang)" "zh" "Asia/Shanghai -> zh"
  assert_eq "$(AEGISS_LANG= TZ=UTC detect_script_lang)" "en" "UTC -> en"
  assert_eq "$(AEGISS_LANG=en TZ=Asia/Shanghai detect_script_lang)" "en" "AEGISS_LANG=en override"

  AEGISS_LANG= TZ=Asia/Shanghai "$REPO_ROOT/update.sh" --help > "$TMP_DIR/update-zh.out"
  AEGISS_LANG= TZ=America/New_York "$REPO_ROOT/update.sh" --help > "$TMP_DIR/update-en.out"
  assert_contains "$TMP_DIR/update-zh.out" "用法: ./update.sh" "update.sh zh help"
  assert_contains "$TMP_DIR/update-en.out" "Usage: ./update.sh" "update.sh en help"

  AEGISS_LANG= TZ=Asia/Shanghai "$REPO_ROOT/install.sh" --help > "$TMP_DIR/install-zh.out"
  AEGISS_LANG= TZ=UTC "$REPO_ROOT/install.sh" --help > "$TMP_DIR/install-en.out"
  assert_contains "$TMP_DIR/install-zh.out" "用法: ./install.sh" "install.sh zh help"
  assert_contains "$TMP_DIR/install-en.out" "Usage: ./install.sh" "install.sh en help"
)
pass "timezone zh/en language switching"

# 4. Upgrade snapshot + automatic rollback on failed health check with stub docker & curl
WORK="$TMP_DIR/work"
BIN_STUB="$TMP_DIR/bin"
STATE_STUB="$TMP_DIR/stub-state"
mkdir -p "$WORK/scripts" "$BIN_STUB" "$STATE_STUB"
cp "$REPO_ROOT/install.sh" "$REPO_ROOT/update.sh" "$REPO_ROOT/.env.example" "$REPO_ROOT/docker-compose.yml" "$WORK/"
cp "$REPO_ROOT/scripts/deploy-lib.sh" "$WORK/scripts/"
chmod +x "$WORK/install.sh" "$WORK/update.sh" "$WORK/scripts/deploy-lib.sh"

printf 'ok\n' > "$STATE_STUB/health_mode"
printf 'sha256:old_aegiss\n' > "$STATE_STUB/cur_img_id"
printf 'aegiss:v1\n' > "$STATE_STUB/cur_img_ref"

cat > "$BIN_STUB/docker" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
STATE="$AEGISS_TEST_STUB_STATE"
printf '%s\n' "$*" >> "$STATE/docker.log"
case "${1:-}" in
  compose)
    shift
    if [ "${1:-}" = "-f" ]; then shift 2; fi
    sub="${1:-}"; shift || true
    case "$sub" in
      version) echo "Docker Compose version v2.29.0" ;;
      ps)
        svc="${!#}"
        echo "cid-${svc}"
        ;;
      pull|up|stop)
        exit 0
        ;;
    esac
    ;;
  inspect)
    fmt="${2:-}"
    if [ "$fmt" = "--format" ] || [ "$fmt" = "-f" ]; then fmt="${3:-}"; fi
    case "$fmt" in
      '{{.State.Status}}') echo "running" ;;
      '{{.Config.Image}}') cat "$STATE/cur_img_ref" ;;
      '{{.Image}}') cat "$STATE/cur_img_id" ;;
      *) exit 0 ;;
    esac
    ;;
  image|network|build)
    exit 0
    ;;
  tag|rmi)
    exit 0
    ;;
  exec)
    printf '%s\n' '-- stub pg dump'
    ;;
esac
STUB

cat > "$BIN_STUB/curl" <<'STUB'
#!/usr/bin/env bash
STATE="$AEGISS_TEST_STUB_STATE"
mode="$(cat "$STATE/health_mode")"
if [ "$mode" = "fail_once" ]; then
  printf 'ok\n' > "$STATE/health_mode"
  printf '503'
else
  printf '200'
fi
STUB
chmod +x "$BIN_STUB/docker" "$BIN_STUB/curl"

(
  cd "$WORK"
  PATH="$BIN_STUB:$PATH" \
  AEGISS_TEST_STUB_STATE="$STATE_STUB" \
  AEGISS_NONINTERACTIVE=1 \
  AEGISS_HEALTH_TIMEOUT=6 \
  ./install.sh --docker --skip-pull --yes >/dev/null

  test -f .env
  assert_contains .env "AEGISS_DOCKER_PROXY_TOKEN=" "prepare_env_for_docker generates proxy token"
  assert_contains .env "AEGISS_HOST_DATA_DIR=" "prepare_env_for_docker sets host data dir"
  assert_eq "$(sed -n 's/^AEGISS_SANDBOX_MODE=//p' .env | tail -n 1)" "docker" "default docker sandbox mode"
  assert_eq "$(sed -n 's/^AEGISS_SANDBOX_TRANSPARENT=//p' .env | tail -n 1)" "false" "default transparent gateway disabled"
  host_data_val="$(sed -n 's/^AEGISS_HOST_DATA_DIR=//p' .env | tail -n 1)"
  case "$host_data_val" in
    /*) ;;
    *) fail "AEGISS_HOST_DATA_DIR must be absolute, got '${host_data_val}'" ;;
  esac
  assert_contains docker-compose.yml '${AEGISS_HOST_DATA_DIR:?Set AEGISS_HOST_DATA_DIR to an absolute host path}:/data' "docker-compose shares host data dir with aegiss"
  pg_pw="$(sed -n 's/^AEGISS_POSTGRES_PASSWORD=//p' .env | tail -n 1)"
  pg_dsn="$(sed -n 's/^AEGISS_PG_DSN=//p' .env | tail -n 1)"
  [ -n "$pg_pw" ] && [ "$pg_pw" != "replace_with_a_unique_password" ] || fail "AEGISS_POSTGRES_PASSWORD not generated"
  assert_eq "$pg_dsn" "postgresql://aegiss:${pg_pw}@postgres:5432/aegiss?sslmode=disable" "AEGISS_PG_DSN matches AEGISS_POSTGRES_PASSWORD"
  test -f "${REPO_ROOT}/Dockerfile.sandbox"
  assert_contains "${REPO_ROOT}/Dockerfile.sandbox" "USER 1000:1000" "Dockerfile.sandbox runs non-root"
  assert_contains docker-compose.yml "docker-proxy:" "docker-compose defines docker-proxy"
  assert_contains docker-compose.yml "AEGISS_DOCKER_PROXY_USER:-0:0" "docker-compose sets docker-proxy user default"
  assert_contains docker-compose.yml "host.docker.internal:host-gateway" "docker-compose maps host.docker.internal"
  pass "install.sh created .env and ran compose up"

  # Verify warning when .env keeps AEGISS_SANDBOX_MODE=local and recovery with --with-sandbox
  sed 's|^AEGISS_SANDBOX_MODE=.*|AEGISS_SANDBOX_MODE=local|' .env > .env.tmp && mv .env.tmp .env
  PATH="$BIN_STUB:$PATH" AEGISS_TEST_STUB_STATE="$STATE_STUB" AEGISS_NONINTERACTIVE=1 AEGISS_HEALTH_TIMEOUT=6 \
    ./install.sh --docker --skip-pull --yes >/dev/null 2>"$TMP_DIR/local-warn.err"
  assert_contains "$TMP_DIR/local-warn.err" "AEGISS_SANDBOX_MODE=local" "install.sh warns when .env keeps local mode"
  PATH="$BIN_STUB:$PATH" AEGISS_TEST_STUB_STATE="$STATE_STUB" AEGISS_NONINTERACTIVE=1 AEGISS_HEALTH_TIMEOUT=6 \
    ./install.sh --docker --with-sandbox --skip-pull --yes >/dev/null 2>&1
  assert_eq "$(sed -n 's/^AEGISS_SANDBOX_MODE=//p' .env | tail -n 1)" "docker" "--with-sandbox restores docker mode"

  # Verify --tag updates AEGISS_IMAGE for default and custom registry:port/repo images
  TAG_WORK="$TMP_DIR/tag-work"
  mkdir -p "$TAG_WORK/scripts"
  cp "$REPO_ROOT/install.sh" "$REPO_ROOT/.env.example" "$REPO_ROOT/docker-compose.yml" "$TAG_WORK/"
  cp "$REPO_ROOT/scripts/deploy-lib.sh" "$TAG_WORK/scripts/"
  chmod +x "$TAG_WORK/install.sh" "$TAG_WORK/scripts/deploy-lib.sh"
  (
    cd "$TAG_WORK"
    PATH="$BIN_STUB:$PATH" AEGISS_TEST_STUB_STATE="$STATE_STUB" AEGISS_NONINTERACTIVE=1 AEGISS_HEALTH_TIMEOUT=6 \
      ./install.sh --docker --tag v1.0.0 --skip-pull --yes >/dev/null
    assert_eq "$(sed -n 's/^AEGISS_IMAGE=//p' .env | tail -n 1)" "ghcr.io/wingbywings/aegiss:v1.0.0" "--tag updates default AEGISS_IMAGE"

    sed 's|^AEGISS_IMAGE=.*|AEGISS_IMAGE=registry.example:5000/team/aegiss:v0.9.0|' .env > .env.tmp && mv .env.tmp .env
    PATH="$BIN_STUB:$PATH" AEGISS_TEST_STUB_STATE="$STATE_STUB" AEGISS_NONINTERACTIVE=1 AEGISS_HEALTH_TIMEOUT=6 \
      ./install.sh --docker --tag v1.0.1 --skip-pull --yes >/dev/null
    assert_eq "$(sed -n 's/^AEGISS_IMAGE=//p' .env | tail -n 1)" "registry.example:5000/team/aegiss:v1.0.1" "--tag preserves custom registry port and path"
  )
  pass "install.sh --tag updates AEGISS_IMAGE cleanly"

  PATH="$BIN_STUB:$PATH" \
  AEGISS_TEST_STUB_STATE="$STATE_STUB" \
  AEGISS_NONINTERACTIVE=1 \
  AEGISS_HEALTH_TIMEOUT=6 \
  ./update.sh --upgrade --skip-pull --yes >/dev/null

  test -f .aegiss-deploy/latest
  SNAP_ID="$(cat .aegiss-deploy/latest)"
  test -f ".aegiss-deploy/snapshots/${SNAP_ID}/postgres.sql.gz"
  pass "update.sh created snapshot ${SNAP_ID} with pg dump"

  # Simulate unhealthy upgrade -> automatic rollback
  printf 'fail_once\n' > "$STATE_STUB/health_mode"
  if PATH="$BIN_STUB:$PATH" AEGISS_TEST_STUB_STATE="$STATE_STUB" AEGISS_NONINTERACTIVE=1 AEGISS_HEALTH_TIMEOUT=1 ./update.sh --upgrade --skip-pull --yes >/dev/null 2>&1; then
    fail "expected unhealthy upgrade to return non-zero after auto-rollback"
  fi
  assert_contains "$STATE_STUB/docker.log" "aegiss-rollback/aegiss:" "snapshot tagged rollback image"
  pass "unhealthy upgrade triggers automatic rollback"
)
pass "all deployment verification tests passed"
