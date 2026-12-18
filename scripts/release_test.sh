#!/usr/bin/env bash
# Automated verification for Aegiss manual GitHub release tooling:
#   - shell syntax checks (release.sh, scripts/release-notes.sh, build.sh)
#   - scripts/release-notes.sh CHANGELOG extraction and Markdown rendering
#   - build.sh --version and SHA256SUMS version isolation
#   - release.sh preflight guards, --local atomic publish, --draft, prerelease,
#     --overwrite, and --ci workflow_dispatch integration (using stubbed gh/build).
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
assert_not_contains() {
  local file="$1" needle="$2" msg="$3"
  if grep -Fq -- "$needle" "$file"; then
    fail "${msg}: unexpected '${needle}' found in ${file}"
  fi
}

# 1. Shell syntax checks
bash -n "$REPO_ROOT/release.sh"
bash -n "$REPO_ROOT/scripts/release-notes.sh"
bash -n "$REPO_ROOT/build.sh"
pass "release shell syntax checks"

# 2. release-notes.sh extraction & formatting tests
NOTES_CL="$TMP_DIR/CHANGELOG.md"
cat > "$NOTES_CL" <<'EOF'
# Changelog

## [未发布] · Next

- unreleased note

## [0.1.0] - 2026-12-18

First public release body.
- Item A
- Item B

## [0.0.9] - 2026-12-01

Old release body.
EOF

"$REPO_ROOT/scripts/release-notes.sh" --tag v0.1.0 --changelog "$NOTES_CL" --image-owner TestOrg --output "$TMP_DIR/notes-stable.md"
assert_contains "$TMP_DIR/notes-stable.md" "First public release body." "extracts 0.1.0 changelog section"
assert_not_contains "$TMP_DIR/notes-stable.md" "Old release body." "stops before next changelog heading"
assert_not_contains "$TMP_DIR/notes-stable.md" "unreleased note" "ignores unreleased section"
assert_contains "$TMP_DIR/notes-stable.md" "aegiss-0.1.0-linux-amd64.zip" "lists stable linux-amd64 zip"
assert_contains "$TMP_DIR/notes-stable.md" "ghcr.io/testorg/aegiss:v0.1.0" "lowercases image owner"
assert_contains "$TMP_DIR/notes-stable.md" "latest" "stable release mentions latest docker tag"

"$REPO_ROOT/scripts/release-notes.sh" --tag v0.2.0-rc.1 --changelog "$NOTES_CL" --no-docker --prerelease --output "$TMP_DIR/notes-rc.md"
assert_contains "$TMP_DIR/notes-rc.md" "aegiss-0.2.0-rc.1-darwin-arm64.zip" "lists prerelease archive"
assert_not_contains "$TMP_DIR/notes-rc.md" "ghcr.io/" "--no-docker omits container section"
assert_not_contains "$TMP_DIR/notes-rc.md" "First public release body." "missing version section falls back cleanly"

cat > "$TMP_DIR/CHANGELOG-v.md" <<'EOF'
## [v1.2.3] · Tagged

Matched with v-prefix.

## 1.2.2 - 2026-11-01

Older plain heading.
EOF
"$REPO_ROOT/scripts/release-notes.sh" --tag v1.2.3 --changelog "$TMP_DIR/CHANGELOG-v.md" --draft --output "$TMP_DIR/notes-v.md"
assert_contains "$TMP_DIR/notes-v.md" "Matched with v-prefix." "supports ## [vX.Y.Z] heading"
assert_not_contains "$TMP_DIR/notes-v.md" "Older plain heading." "stops at next ## heading"
assert_not_contains "$TMP_DIR/notes-v.md" "also \`latest\`" "draft omits :latest tag note"
pass "release-notes.sh extraction and rendering"

# 3. build.sh write_checksums isolation test
BUILD_PKG_DIR="$TMP_DIR/pkg-isolation"
mkdir -p "$BUILD_PKG_DIR"
printf 'old' > "$BUILD_PKG_DIR/aegiss-0.0.1-linux-amd64.zip"
printf 'new-linux' > "$BUILD_PKG_DIR/aegiss-0.2.0-linux-amd64.zip"
printf 'new-darwin' > "$BUILD_PKG_DIR/aegiss-0.2.0-darwin-arm64.zip"
(
  # Test write_checksums function isolated by sourcing helpers + defining write_checksums behavior via env
  cd "$REPO_ROOT"
  . ./scripts/build-output.sh
  AEGISS_PACKAGE=1
  AEGISS_BUILD_VERSION="0.2.0"
  AEGISS_PACKAGE_DIR="$BUILD_PKG_DIR"
  eval "$(sed -n '/^write_checksums()/,/^}/p' "$REPO_ROOT/build.sh")"
  write_checksums >/dev/null
)
assert_contains "$BUILD_PKG_DIR/SHA256SUMS" "aegiss-0.2.0-linux-amd64.zip" "SHA256SUMS includes target version archive"
assert_contains "$BUILD_PKG_DIR/SHA256SUMS" "aegiss-0.2.0-darwin-arm64.zip" "SHA256SUMS includes second target archive"
assert_not_contains "$BUILD_PKG_DIR/SHA256SUMS" "aegiss-0.0.1-linux-amd64.zip" "SHA256SUMS excludes unrelated older version archive"
pass "build.sh SHA256SUMS version isolation"

# 4. End-to-end release.sh tests in isolated git repo with bare origin & stubbed gh/build
REMOTE_REPO="$TMP_DIR/origin.git"
WORK_REPO="$TMP_DIR/work"
STUB_BIN="$TMP_DIR/stub-bin"
GH_STATE="$TMP_DIR/gh-state"
mkdir -p "$STUB_BIN" "$GH_STATE"

git init --bare "$REMOTE_REPO" >/dev/null 2>&1
git clone "$REMOTE_REPO" "$WORK_REPO" >/dev/null 2>&1
(
  cd "$WORK_REPO"
  git config user.name "Test Maintainer"
  git config user.email "maintainer@example.com"
  git checkout -b main >/dev/null 2>&1
  mkdir -p scripts
  cp "$REPO_ROOT/.gitignore" "$WORK_REPO/"
  cp "$REPO_ROOT/release.sh" "$WORK_REPO/"
  cp "$REPO_ROOT/scripts/build-output.sh" "$REPO_ROOT/scripts/release-notes.sh" "$WORK_REPO/scripts/"
  chmod +x "$WORK_REPO/release.sh" "$WORK_REPO/scripts/release-notes.sh"
  cat > "$WORK_REPO/CHANGELOG.md" <<'EOF'
# Changelog

## [0.1.0] - 2026-12-18

Initial test release.
EOF
  cat > "$WORK_REPO/stub-build.sh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
ver=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --version) ver="${2#v}"; shift 2 ;;
    *) shift ;;
  esac
done
pkg_dir="${AEGISS_PACKAGE_DIR:-dist}"
bin_dir="${AEGISS_OUTPUT_DIR:-dist}"
mkdir -p "$pkg_dir" "$bin_dir"
old_ifs="$IFS"; IFS=','; read -r -a targets <<< "${AEGISS_TARGETS}"; IFS="$old_ifs"
for t in "${targets[@]}"; do
  goos="${t%%/*}"
  goarch="${t##*/}"
  printf 'zip-%s-%s-%s\n' "$ver" "$goos" "$goarch" > "${pkg_dir}/aegiss-${ver}-${goos}-${goarch}.zip"
done
if command -v sha256sum >/dev/null 2>&1; then
  (cd "$pkg_dir" && LC_ALL=C sha256sum "aegiss-${ver}-"*.zip > SHA256SUMS)
else
  (cd "$pkg_dir" && LC_ALL=C shasum -a 256 "aegiss-${ver}-"*.zip > SHA256SUMS)
fi
host_os="$(go env GOOS)"
host_arch="$(go env GOARCH)"
mkdir -p "${bin_dir}/aegiss-${host_os}-${host_arch}"
cat > "${bin_dir}/aegiss-${host_os}-${host_arch}/aegiss" <<BIN
#!/usr/bin/env bash
if [ "\${1:-}" = "-version" ]; then
  printf 'Aegiss %s\n' "${ver}"
fi
BIN
chmod +x "${bin_dir}/aegiss-${host_os}-${host_arch}/aegiss"
STUB
  chmod +x "$WORK_REPO/stub-build.sh"
  git add .
  git commit -m "init release fixture" >/dev/null 2>&1
  git push -u origin main >/dev/null 2>&1
  git remote set-head origin main >/dev/null 2>&1
)

cat > "$STUB_BIN/gh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
STATE="$AEGISS_TEST_GH_STATE"
printf '%s\n' "$*" >> "$STATE/gh.log"

# Strip optional -R <repo>
if [ "${1:-}" = "-R" ]; then
  shift 2
fi

cmd="${1:-}"
sub="${2:-}"
shift 2 || true

case "$cmd:$sub" in
  auth:*)
    exit 0
    ;;
  api:*)
    exit 1
    ;;
  release:view)
    tag="${1:-}"
    if [ -f "$STATE/rel-${tag}.state" ]; then
      is_draft="$(cat "$STATE/rel-${tag}.state")"
      printf '{"isDraft":%s,"url":"https://github.com/wingbywings/Aegiss/releases/tag/%s"}\n' "$is_draft" "$tag"
      exit 0
    fi
    echo "release not found" >&2
    exit 1
    ;;
  release:create)
    tag="${1:-}"
    shift || true
    draft="false"
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --draft) draft="true"; shift ;;
        --target|--title|--notes-file|--notes) shift 2 ;;
        --prerelease|--prerelease=*) shift ;;
        *) shift ;;
      esac
    done
    printf '%s\n' "$draft" > "$STATE/rel-${tag}.state"
    exit 0
    ;;
  release:upload)
    exit 0
    ;;
  release:edit)
    tag="${1:-}"
    shift || true
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --draft=false) printf 'false\n' > "$STATE/rel-${tag}.state"; shift ;;
        --draft=true|--draft) printf 'true\n' > "$STATE/rel-${tag}.state"; shift ;;
        *) shift ;;
      esac
    done
    exit 0
    ;;
  workflow:run)
    exit 0
    ;;
  run:list)
    printf '987654\n'
    ;;
  run:watch)
    exit 0
    ;;
esac
STUB
chmod +x "$STUB_BIN/gh"

(
  cd "$WORK_REPO"

  # 4a. Help zh/en switching
  AEGISS_LANG= TZ=Asia/Shanghai ./release.sh --help > "$TMP_DIR/rel-help-zh.out"
  AEGISS_LANG= TZ=UTC ./release.sh --help > "$TMP_DIR/rel-help-en.out"
  assert_contains "$TMP_DIR/rel-help-zh.out" "用法：" "release.sh zh help"
  assert_contains "$TMP_DIR/rel-help-en.out" "Usage:" "release.sh en help"

  # 4b. Reject invalid semver
  if PATH="$STUB_BIN:$PATH" AEGISS_TEST_GH_STATE="$GH_STATE" ./release.sh invalid-ver --dry-run >/dev/null 2>&1; then
    fail "expected invalid semver to fail"
  fi

  # 4c. Dry-run normalizes 0.1.0 -> v0.1.0 without creating release
  PATH="$STUB_BIN:$PATH" AEGISS_TEST_GH_STATE="$GH_STATE" AEGISS_GH_REPO="wingbywings/Aegiss" \
    ./release.sh 0.1.0 --dry-run > "$TMP_DIR/dry-run.out"
  assert_contains "$TMP_DIR/dry-run.out" "tag:        v0.1.0" "dry-run normalizes version tag"
  [ ! -f "$GH_STATE/rel-v0.1.0.state" ] || fail "dry-run must not create release"

  # 4d. Dirty tree rejected unless --allow-dirty
  echo "dirty" > "$WORK_REPO/dirty.txt"
  if PATH="$STUB_BIN:$PATH" AEGISS_TEST_GH_STATE="$GH_STATE" AEGISS_GH_REPO="wingbywings/Aegiss" \
    ./release.sh v0.1.0 --dry-run >/dev/null 2>&1; then
    fail "expected dirty working tree to be rejected in --local mode"
  fi
  rm -f "$WORK_REPO/dirty.txt"

  # 4e. Local atomic publish (--local --skip-tests --yes)
  : > "$GH_STATE/gh.log"
  PATH="$STUB_BIN:$PATH" \
  AEGISS_TEST_GH_STATE="$GH_STATE" \
  AEGISS_GH_REPO="wingbywings/Aegiss" \
  AEGISS_BUILD_SCRIPT="./stub-build.sh" \
    ./release.sh v0.1.0 --local --skip-tests --yes >/dev/null

  assert_eq "$(cat "$GH_STATE/rel-v0.1.0.state")" "false" "v0.1.0 transitioned from draft to published"
  assert_contains "$GH_STATE/gh.log" "release create v0.1.0 --draft" "creates draft first with assets"
  assert_contains "$GH_STATE/gh.log" "aegiss-0.1.0-linux-amd64.zip" "uploads linux-amd64 zip"
  assert_contains "$GH_STATE/gh.log" "SHA256SUMS" "uploads SHA256SUMS"
  assert_contains "$GH_STATE/gh.log" "release edit v0.1.0 --draft=false --prerelease=false --latest=true" "finalizes stable release as latest"

  # 4f. Reject re-releasing published tag without --overwrite
  if PATH="$STUB_BIN:$PATH" AEGISS_TEST_GH_STATE="$GH_STATE" AEGISS_GH_REPO="wingbywings/Aegiss" \
    ./release.sh v0.1.0 --local --skip-build --yes >/dev/null 2>&1; then
    fail "expected duplicate release without --overwrite to fail"
  fi

  # 4g. Allow updating published release with --overwrite --skip-build
  : > "$GH_STATE/gh.log"
  PATH="$STUB_BIN:$PATH" \
  AEGISS_TEST_GH_STATE="$GH_STATE" \
  AEGISS_GH_REPO="wingbywings/Aegiss" \
    ./release.sh v0.1.0 --local --skip-build --overwrite --yes >/dev/null
  assert_contains "$GH_STATE/gh.log" "release upload v0.1.0" "overwrite uploads assets with --clobber"
  assert_contains "$GH_STATE/gh.log" "--clobber" "overwrite passes --clobber"

  # 4h. Draft + prerelease behavior
  : > "$GH_STATE/gh.log"
  PATH="$STUB_BIN:$PATH" \
  AEGISS_TEST_GH_STATE="$GH_STATE" \
  AEGISS_GH_REPO="wingbywings/Aegiss" \
  AEGISS_BUILD_SCRIPT="./stub-build.sh" \
    ./release.sh v0.2.0-rc.1 --local --skip-tests --draft --yes >/dev/null
  assert_eq "$(cat "$GH_STATE/rel-v0.2.0-rc.1.state")" "true" "--draft keeps release as draft"
  assert_contains "$GH_STATE/gh.log" "--prerelease" "auto-detects prerelease from -rc.1"
  assert_not_contains "$GH_STATE/gh.log" "--draft=false" "--draft does not finalize release"

  : > "$GH_STATE/gh.log"
  PATH="$STUB_BIN:$PATH" \
  AEGISS_TEST_GH_STATE="$GH_STATE" \
  AEGISS_GH_REPO="wingbywings/Aegiss" \
  AEGISS_BUILD_SCRIPT="./stub-build.sh" \
    ./release.sh v0.2.0-rc.2 --local --skip-tests --yes >/dev/null
  assert_contains "$GH_STATE/gh.log" "release edit v0.2.0-rc.2 --draft=false --prerelease=true --latest=false" "prerelease sets --latest=false"

  # 4i. Reject --local when --target != HEAD
  echo "second" > "$WORK_REPO/second.txt"
  git add second.txt
  git commit -m "second commit" >/dev/null 2>&1
  git push origin main >/dev/null 2>&1
  if PATH="$STUB_BIN:$PATH" AEGISS_TEST_GH_STATE="$GH_STATE" AEGISS_GH_REPO="wingbywings/Aegiss" \
    ./release.sh v0.3.0 --local --target HEAD~1 --dry-run >/dev/null 2>&1; then
    fail "expected --local with target != HEAD to fail"
  fi

  # 4j. CI workflow_dispatch mode
  : > "$GH_STATE/gh.log"
  TARGET_SHA="$(git rev-parse HEAD~1)"
  PATH="$STUB_BIN:$PATH" \
  AEGISS_TEST_GH_STATE="$GH_STATE" \
  AEGISS_GH_REPO="wingbywings/Aegiss" \
    ./release.sh v0.3.0 --ci --target "$TARGET_SHA" --no-docker --draft --prerelease --watch --yes >/dev/null
  assert_contains "$GH_STATE/gh.log" "workflow run release.yml --ref main" "dispatches release.yml on main"
  assert_contains "$GH_STATE/gh.log" "-f tag=v0.3.0" "passes tag input"
  assert_contains "$GH_STATE/gh.log" "-f target_ref=${TARGET_SHA}" "passes resolved target commit"
  assert_contains "$GH_STATE/gh.log" "-f draft=true" "passes draft=true"
  assert_contains "$GH_STATE/gh.log" "-f prerelease=true" "passes prerelease=true"
  assert_contains "$GH_STATE/gh.log" "-f publish_docker=false" "passes publish_docker=false"
  assert_contains "$GH_STATE/gh.log" "run watch 987654 --exit-status" "--watch tracks dispatched workflow run"
)

pass "all release verification tests passed"
