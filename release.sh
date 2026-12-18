#!/usr/bin/env bash
# Aegiss manual GitHub Release CLI.
# Supports two manual release modes:
#   1) --local (default): validate, cross-build via ./build.sh, verify SHA256SUMS,
#      and atomically publish (draft -> upload -> publish) via `gh release`.
#   2) --ci: dispatch `.github/workflows/release.yml` on GitHub Actions via `gh workflow run`.
#
# Compatible with macOS Bash 3.2 and Linux Bash 4/5.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$REPO_ROOT"

# shellcheck source=scripts/build-output.sh
. ./scripts/build-output.sh

usage() {
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    cat <<'EOF'
用法：
  ./release.sh <VERSION> [选项]

示例：
  ./release.sh v0.1.0                    # 本地验证、交叉编译并发布到 GitHub Release
  ./release.sh 0.1.0 --draft             # 自动补全为 v0.1.0 并创建草稿 Release
  ./release.sh v0.1.0 --ci --watch       # 触发 GitHub Actions Release 工作流并实时跟踪
  ./release.sh v0.1.0 --dry-run          # 仅预检并打印计划，不修改远程或生成正式发布

模式：
  --local                本地构建五平台程序包并直接上传到 GitHub Release（默认）
  --ci, --workflow       通过 GitHub Actions (release.yml) 构建并发布（含 GHCR 多架构镜像）

通用选项：
  --target <REF>         指定要发布的分支、Tag 或 Commit SHA（默认：HEAD）
  --draft                发布为草稿 Release（不会更新 latest 标记）
  --prerelease           强制标记为预发布（默认：版本号含 '-' 时自动识别）
  --no-prerelease        强制标记为正式发布
  --overwrite            允许覆盖更新已发布的同版本 GitHub Release
  --push                 若目标提交尚未推送到 origin，则自动推送当前分支后再发布
  --dry-run              演练模式：执行预检并打印将要执行的发布操作
  -y, --yes              跳过交互确认直接执行
  -h, --help             显示帮助信息

--local 模式选项：
  --targets <LIST>       覆盖目标平台列表（默认：linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64）
  --notes-file <FILE>    使用自定义 Release 说明文件（默认由 scripts/release-notes.sh 生成）
  --skip-build           复用 dist/releases/<TAG> 中已构建的压缩包与 SHA256SUMS
  --skip-tests           跳过本地 go vet/test 与前端检查
  --allow-dirty          允许在存在未提交本地修改时执行本地构建发布

--ci 模式选项：
  --no-docker            在 Actions 中跳过构建与推送 GHCR 容器镜像
  --workflow-ref <REF>   指定包含 release.yml 的远端分支（默认当前已推送分支或默认分支）
  --watch                触发工作流后持续跟踪执行状态直至结束
EOF
  else
    cat <<'EOF'
Usage:
  ./release.sh <VERSION> [options]

Examples:
  ./release.sh v0.1.0                    # Validate, cross-build locally, and publish to GitHub Release
  ./release.sh 0.1.0 --draft             # Normalize to v0.1.0 and create a draft GitHub Release
  ./release.sh v0.1.0 --ci --watch       # Dispatch GitHub Actions Release workflow and watch progress
  ./release.sh v0.1.0 --dry-run          # Run preflight checks and print plan without mutating GitHub

Modes:
  --local                Build cross-platform archives locally and publish via `gh release` (default)
  --ci, --workflow       Trigger GitHub Actions (release.yml) to build binaries and GHCR images

Common options:
  --target <REF>         Branch, tag, or commit SHA to release (default: HEAD)
  --draft                Create as a draft Release (does not move latest)
  --prerelease           Force mark as prerelease (default: auto-detected from '-' suffix)
  --no-prerelease        Force mark as stable release
  --overwrite            Allow updating an already-published Release for the same tag
  --push                 Push current branch to origin if target commit is not yet pushed
  --dry-run              Run preflight checks and print the planned actions without executing
  -y, --yes              Skip interactive confirmation prompt
  -h, --help             Show help

--local mode options:
  --targets <LIST>       Override target platforms (default: linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64)
  --notes-file <FILE>    Use a custom release notes Markdown file
  --skip-build           Reuse existing archives and SHA256SUMS under dist/releases/<TAG>
  --skip-tests           Skip local Go and frontend verification checks
  --allow-dirty          Allow local build/release with uncommitted working tree changes

--ci mode options:
  --no-docker            Skip building/pushing GHCR Docker images in GitHub Actions
  --workflow-ref <REF>   Branch containing release.yml (default: current pushed branch or default branch)
  --watch                Watch the dispatched GitHub Actions workflow run until completion
EOF
  fi
}

parse_repo_from_origin() {
  local remote_url="" path_part=""
  remote_url="$(git remote get-url origin 2>/dev/null || true)"
  case "$remote_url" in
    git@github.com:*)
      path_part="${remote_url#git@github.com:}"
      ;;
    ssh://git@github.com/*)
      path_part="${remote_url#ssh://git@github.com/}"
      ;;
    https://github.com/*|http://github.com/*)
      path_part="${remote_url#*github.com/}"
      ;;
    *)
      return 0
      ;;
  esac
  path_part="${path_part%.git}"
  case "$path_part" in
    */*) printf '%s\n' "$path_part" ;;
  esac
}

verify_sha256sums() {
  local dir="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$dir" && sha256sum -c SHA256SUMS)
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$dir" && shasum -a 256 -c SHA256SUMS)
  else
    die_l "未检测到 sha256sum 或 shasum，无法验证 SHA256SUMS" "Neither sha256sum nor shasum found; cannot verify SHA256SUMS"
  fi
}

commit_exists_on_origin() {
  local commit="$1"
  local remote_branches=""
  remote_branches="$(git branch -r --contains "$commit" 2>/dev/null || true)"
  if printf '%s\n' "$remote_branches" | grep -Eq '^[[:space:]]*origin/'; then
    return 0
  fi
  if [ -n "${RELEASE_TAG:-}" ]; then
    local remote_tag_sha=""
    remote_tag_sha="$(git ls-remote --tags origin "refs/tags/${RELEASE_TAG}" "refs/tags/${RELEASE_TAG}^{}" 2>/dev/null | awk 'END{print $1}')"
    if [ -n "$remote_tag_sha" ] && [ "$remote_tag_sha" = "$commit" ]; then
      return 0
    fi
  fi
  return 1
}

resolve_default_remote_branch() {
  local ref=""
  ref="$(git symbolic-ref -q --short refs/remotes/origin/HEAD 2>/dev/null || true)"
  if [ -n "$ref" ]; then
    printf '%s\n' "${ref#origin/}"
    return 0
  fi
  if git rev-parse --verify --quiet refs/remotes/origin/main >/dev/null 2>&1; then
    printf 'main\n'
    return 0
  fi
  if git rev-parse --verify --quiet refs/remotes/origin/master >/dev/null 2>&1; then
    printf 'master\n'
    return 0
  fi
  return 1
}

gh_cmd() {
  if [ -n "$GH_REPO_SPEC" ]; then
    gh -R "$GH_REPO_SPEC" "$@"
  else
    gh "$@"
  fi
}

VERSION_ARG=""
MODE="local"
TARGET_REF="HEAD"
DRAFT="false"
PRERELEASE_MODE="auto"
OVERWRITE="false"
PUSH_BEFORE_RELEASE="false"
DRY_RUN="false"
ASSUME_YES="false"
TARGETS="${AEGISS_TARGETS:-linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64}"
NOTES_FILE=""
SKIP_BUILD="false"
SKIP_TESTS="false"
ALLOW_DIRTY="false"
PUBLISH_DOCKER="true"
WORKFLOW_REF=""
WATCH_CI="false"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --local) MODE="local"; shift ;;
    --ci|--workflow) MODE="ci"; shift ;;
    --target)
      [ "$#" -ge 2 ] || die_l "--target 需要引用参数" "--target requires a ref argument"
      TARGET_REF="$2"
      shift 2
      ;;
    --draft) DRAFT="true"; shift ;;
    --prerelease) PRERELEASE_MODE="true"; shift ;;
    --no-prerelease) PRERELEASE_MODE="false"; shift ;;
    --overwrite) OVERWRITE="true"; shift ;;
    --push) PUSH_BEFORE_RELEASE="true"; shift ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -y|--yes) ASSUME_YES="true"; shift ;;
    --targets)
      [ "$#" -ge 2 ] || die_l "--targets 需要目标列表" "--targets requires a target list"
      TARGETS="$2"
      shift 2
      ;;
    --notes-file)
      [ "$#" -ge 2 ] || die_l "--notes-file 需要文件路径" "--notes-file requires a file path"
      NOTES_FILE="$2"
      shift 2
      ;;
    --skip-build) SKIP_BUILD="true"; shift ;;
    --skip-tests) SKIP_TESTS="true"; shift ;;
    --allow-dirty) ALLOW_DIRTY="true"; shift ;;
    --no-docker) PUBLISH_DOCKER="false"; shift ;;
    --workflow-ref)
      [ "$#" -ge 2 ] || die_l "--workflow-ref 需要分支名" "--workflow-ref requires a branch name"
      WORKFLOW_REF="$2"
      shift 2
      ;;
    --watch) WATCH_CI="true"; shift ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      break
      ;;
    -*)
      die_l "未知选项：$1（使用 --help 查看用法）" "Unknown option: $1 (use --help for usage)"
      ;;
    *)
      if [ -n "$VERSION_ARG" ]; then
        die_l "只能指定一个版本号：$1" "Only one version argument is allowed: $1"
      fi
      VERSION_ARG="$1"
      shift
      ;;
  esac
done

[ -n "$VERSION_ARG" ] || die_l "请提供发布版本号，例如：./release.sh v0.1.0" "Please provide a release version, e.g.: ./release.sh v0.1.0"

RELEASE_TAG="$VERSION_ARG"
case "$RELEASE_TAG" in
  v*) ;;
  *)
    RELEASE_TAG="v${RELEASE_TAG}"
    info_l "版本号自动补全为 ${RELEASE_TAG}" "Normalized version tag to ${RELEASE_TAG}"
    ;;
esac

SEMVER_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
printf '%s\n' "$RELEASE_TAG" | grep -Eq "$SEMVER_RE" || \
  die_l "版本号必须符合语义化版本格式，例如 v0.1.0 或 v1.0.0-rc.1（当前：$RELEASE_TAG）" \
        "Version must follow semver, e.g. v0.1.0 or v1.0.0-rc.1 (got: $RELEASE_TAG)"

VERSION_NO_V="${RELEASE_TAG#v}"

case "$PRERELEASE_MODE" in
  true) PRERELEASE="true" ;;
  false) PRERELEASE="false" ;;
  auto)
    case "$RELEASE_TAG" in
      *-*) PRERELEASE="true" ;;
      *) PRERELEASE="false" ;;
    esac
    ;;
esac

command -v git >/dev/null 2>&1 || die_l "未检测到 git" "git not found"
command -v gh >/dev/null 2>&1 || die_l "未检测到 GitHub CLI (gh)，请先安装：https://cli.github.com/" "GitHub CLI (gh) not found; install from https://cli.github.com/"
git rev-parse --is-inside-work-tree >/dev/null 2>&1 || die_l "当前目录不是 git 仓库" "Current directory is not a git repository"

GH_REPO_SPEC="${AEGISS_GH_REPO:-}"
if [ -z "$GH_REPO_SPEC" ]; then
  GH_REPO_SPEC="$(parse_repo_from_origin)"
fi

GH_AUTHENTICATED="false"
if gh auth status >/dev/null 2>&1; then
  GH_AUTHENTICATED="true"
elif [ "$DRY_RUN" = "true" ]; then
  warn_l "gh 尚未登录认证，--dry-run 将跳过远端 Release 查询" "gh is not authenticated; --dry-run will skip remote Release lookup"
else
  die_l "gh 尚未登录 GitHub，请先运行 gh auth login" "gh is not authenticated; please run 'gh auth login' first"
fi

TARGET_COMMIT="$(git rev-parse --verify "${TARGET_REF}^{commit}" 2>/dev/null || true)"
[ -n "$TARGET_COMMIT" ] || die_l "无法将目标引用 '${TARGET_REF}' 解析为有效提交" "Unable to resolve target ref '${TARGET_REF}' to a commit"

HEAD_COMMIT="$(git rev-parse --verify HEAD 2>/dev/null || true)"
CURRENT_BRANCH="$(git symbolic-ref -q --short HEAD 2>/dev/null || true)"

if [ "$MODE" = "local" ]; then
  if [ "$SKIP_BUILD" != "true" ] && [ "$TARGET_COMMIT" != "$HEAD_COMMIT" ]; then
    die_l "本地构建模式需要目标提交与当前 HEAD 一致（当前 HEAD=${HEAD_COMMIT}，目标=${TARGET_COMMIT}）。请先切换提交，或使用 --ci --target ${TARGET_REF}" \
          "Local build mode requires target commit to match HEAD (HEAD=${HEAD_COMMIT}, target=${TARGET_COMMIT}). Checkout that commit or use --ci --target ${TARGET_REF}"
  fi
  if [ "$SKIP_BUILD" != "true" ] && [ "$ALLOW_DIRTY" != "true" ]; then
    if [ -n "$(git status --porcelain)" ]; then
      die_l "工作区存在未提交改动，请先提交或清理（调试可加 --allow-dirty）" \
            "Working tree has uncommitted changes; commit or clean first (or pass --allow-dirty)"
    fi
  fi
  if [ -n "$NOTES_FILE" ] && [ ! -f "$NOTES_FILE" ]; then
    die_l "指定的说明文件不存在：${NOTES_FILE}" "Specified notes file does not exist: ${NOTES_FILE}"
  fi
fi

# Ensure target commit exists on origin so GitHub Release points to an existing remote commit.
if ! commit_exists_on_origin "$TARGET_COMMIT"; then
  if [ "$PUSH_BEFORE_RELEASE" = "true" ]; then
    [ -n "$CURRENT_BRANCH" ] || die_l "当前处于 detached HEAD 状态，无法自动 --push" "Cannot auto-push from detached HEAD state"
    if ! git merge-base --is-ancestor "$TARGET_COMMIT" "$HEAD_COMMIT" 2>/dev/null; then
      die_l "目标提交不在当前分支历史中，无法通过 --push 推送" "Target commit is not in current branch history; cannot auto-push"
    fi
    if [ "$DRY_RUN" = "true" ]; then
      info_l "[dry-run] 将执行：git push -u origin ${CURRENT_BRANCH}" "[dry-run] Would run: git push -u origin ${CURRENT_BRANCH}"
    else
      info_l "正在推送分支 ${CURRENT_BRANCH} 到 origin…" "Pushing branch ${CURRENT_BRANCH} to origin..."
      git push -u origin "$CURRENT_BRANCH"
    fi
  else
    die_l "目标提交 ${TARGET_COMMIT} 尚未推送到 origin。请先 git push，或追加 --push 参数" \
          "Target commit ${TARGET_COMMIT} is not on origin yet. Push first or pass --push"
  fi
fi

# Guard against mismatched remote tag.
REMOTE_TAG_SHA="$(git ls-remote --tags origin "refs/tags/${RELEASE_TAG}" "refs/tags/${RELEASE_TAG}^{}" 2>/dev/null | awk 'END{print $1}' || true)"
if [ -n "$REMOTE_TAG_SHA" ] && [ "$REMOTE_TAG_SHA" != "$TARGET_COMMIT" ]; then
  die_l "远端已存在 Tag ${RELEASE_TAG} 且指向不同提交（${REMOTE_TAG_SHA} != ${TARGET_COMMIT}）" \
        "Remote tag ${RELEASE_TAG} already exists and points to a different commit (${REMOTE_TAG_SHA} != ${TARGET_COMMIT})"
fi

RELEASE_EXISTS="false"
EXISTING_IS_DRAFT="false"
if [ "$GH_AUTHENTICATED" = "true" ]; then
  TMP_ERR="$(mktemp)"
  TMP_JSON="$(mktemp)"
  if gh_cmd release view "$RELEASE_TAG" --json isDraft > "$TMP_JSON" 2> "$TMP_ERR"; then
    RELEASE_EXISTS="true"
    if command -v jq >/dev/null 2>&1; then
      EXISTING_IS_DRAFT="$(jq -r '.isDraft' "$TMP_JSON")"
    elif grep -q '"isDraft":[[:space:]]*true' "$TMP_JSON"; then
      EXISTING_IS_DRAFT="true"
    else
      EXISTING_IS_DRAFT="false"
    fi
    if [ "$EXISTING_IS_DRAFT" != "true" ] && [ "$OVERWRITE" != "true" ]; then
      rm -f "$TMP_ERR" "$TMP_JSON"
      die_l "GitHub Release ${RELEASE_TAG} 已处于发布状态。如需更新请传入 --overwrite" \
            "GitHub Release ${RELEASE_TAG} is already published. Pass --overwrite to update it"
    fi
  else
    if ! grep -qiE 'release not found|HTTP 404' "$TMP_ERR"; then
      cat "$TMP_ERR" >&2
      rm -f "$TMP_ERR" "$TMP_JSON"
      exit 1
    fi
  fi
  rm -f "$TMP_ERR" "$TMP_JSON"
fi

if [ "$MODE" = "ci" ] && [ -z "$WORKFLOW_REF" ]; then
  if [ -n "$CURRENT_BRANCH" ] && git rev-parse --verify --quiet "refs/remotes/origin/${CURRENT_BRANCH}" >/dev/null 2>&1; then
    WORKFLOW_REF="$CURRENT_BRANCH"
  else
    WORKFLOW_REF="$(resolve_default_remote_branch || true)"
  fi
  [ -n "$WORKFLOW_REF" ] || die_l "无法确定远端工作流分支，请显式传入 --workflow-ref <分支>" \
                                  "Cannot determine workflow ref on origin; please pass --workflow-ref <branch>"
fi

echo ""
info_l "发布计划摘要" "Release Plan Summary"
echo "  mode:       $MODE"
echo "  repo:       ${GH_REPO_SPEC:-<gh default>}"
echo "  tag:        $RELEASE_TAG"
echo "  commit:     $TARGET_COMMIT"
echo "  draft:      $DRAFT"
echo "  prerelease: $PRERELEASE (mode: $PRERELEASE_MODE)"
echo "  overwrite:  $OVERWRITE (exists: $RELEASE_EXISTS, existing_draft: $EXISTING_IS_DRAFT)"
if [ "$MODE" = "local" ]; then
  echo "  targets:    $TARGETS"
  echo "  skip_build: $SKIP_BUILD"
  echo "  skip_tests: $SKIP_TESTS"
else
  echo "  workflow:   release.yml @ $WORKFLOW_REF"
  echo "  docker:     $PUBLISH_DOCKER"
  echo "  watch:      $WATCH_CI"
fi
echo ""

if [ "$DRY_RUN" = "true" ]; then
  ok_l "--dry-run 预检通过，未对本地产物或 GitHub 执行写入" "--dry-run preflight passed; no release artifacts or GitHub changes made"
  exit 0
fi

if [ "$ASSUME_YES" != "true" ]; then
  reply=""
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    printf '确认继续执行以上发布操作？[y/N]: '
  else
    printf 'Proceed with this release? [y/N]: '
  fi
  read -r reply
  case "$reply" in
    y|Y|yes|YES) ;;
    *)
      warn_l "已取消发布" "Release cancelled"
      exit 1
      ;;
  esac
fi

if [ "$MODE" = "ci" ]; then
  info_l "正在触发 GitHub Actions 工作流 release.yml（ref=${WORKFLOW_REF}）…" \
         "Dispatching GitHub Actions workflow release.yml (ref=${WORKFLOW_REF})..."
  gh_cmd workflow run release.yml \
    --ref "$WORKFLOW_REF" \
    -f "tag=${RELEASE_TAG}" \
    -f "target_ref=${TARGET_COMMIT}" \
    -f "draft=${DRAFT}" \
    -f "prerelease=${PRERELEASE_MODE}" \
    -f "publish_docker=${PUBLISH_DOCKER}" \
    -f "overwrite_release=${OVERWRITE}"
  ok_l "已触发 release.yml 工作流" "Dispatched release.yml workflow"

  if [ "$WATCH_CI" = "true" ]; then
    info_l "等待工作流运行记录出现…" "Waiting for workflow run ID..."
    run_id=""
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      sleep 2
      run_id="$(gh_cmd run list --workflow=release.yml --event=workflow_dispatch --branch="$WORKFLOW_REF" --limit=1 --json databaseId --jq '.[0].databaseId // empty' 2>/dev/null || true)"
      [ -n "$run_id" ] && break
    done
    if [ -n "$run_id" ]; then
      info_l "开始跟踪运行 #${run_id}…" "Watching run #${run_id}..."
      gh_cmd run watch "$run_id" --exit-status
      ok_l "CI 发布完成！" "CI release finished!"
    else
      warn_l "暂未获取到运行 ID，请前往 GitHub Actions 页面查看" "Run ID not yet visible; check GitHub Actions UI"
    fi
  fi
  exit 0
fi

# ── Local build & atomic upload flow ─────────────────────────────────────────
PACKAGE_DIR="${REPO_ROOT}/dist/releases/${RELEASE_TAG}"
BIN_DIR="${PACKAGE_DIR}/bin"
BUILD_SCRIPT="${AEGISS_BUILD_SCRIPT:-./build.sh}"

if [ "$SKIP_BUILD" != "true" ] && [ "$SKIP_TESTS" != "true" ]; then
  info_l "运行本地后端与前端验证检查…" "Running local backend and frontend checks..."
  go vet ./...
  go test -count=1 ./...
  (cd web && npm run check && npx tsc --noEmit && npm run test:i18n && npm run test:utils)
  ok_l "本地验证检查通过" "Local verification checks passed"
fi

if [ "$SKIP_BUILD" != "true" ]; then
  info_l "开始交叉编译并打包（输出目录：${PACKAGE_DIR}）…" "Building and packaging targets into ${PACKAGE_DIR}..."
  mkdir -p "$PACKAGE_DIR" "$BIN_DIR"
  AEGISS_TARGETS="$TARGETS" \
  AEGISS_OUTPUT_DIR="$BIN_DIR" \
  AEGISS_PACKAGE_DIR="$PACKAGE_DIR" \
  AEGISS_COMPRESS="${AEGISS_COMPRESS:-off}" \
  "$BUILD_SCRIPT" --release --version "$RELEASE_TAG"
fi

[ -d "$PACKAGE_DIR" ] || die_l "构建输出目录不存在：${PACKAGE_DIR}" "Package directory does not exist: ${PACKAGE_DIR}"
[ -f "${PACKAGE_DIR}/SHA256SUMS" ] || die_l "缺少校验清单：${PACKAGE_DIR}/SHA256SUMS" "Missing checksum manifest: ${PACKAGE_DIR}/SHA256SUMS"

ASSETS=()
old_ifs="$IFS"
IFS=','
read -r -a target_arr <<< "$TARGETS"
IFS="$old_ifs"
for target in "${target_arr[@]}"; do
  target="${target//[[:space:]]/}"
  [ -n "$target" ] || continue
  goos="${target%%/*}"
  goarch="${target##*/}"
  archive="${PACKAGE_DIR}/aegiss-${VERSION_NO_V}-${goos}-${goarch}.zip"
  [ -s "$archive" ] || die_l "缺少或为空的发布包：${archive}" "Missing or empty release archive: ${archive}"
  ASSETS+=("$archive")
done
[ "${#ASSETS[@]}" -gt 0 ] || die_l "没有找到任何发布包" "No release archives found"
ASSETS+=("${PACKAGE_DIR}/SHA256SUMS")

info_l "校验 SHA256SUMS…" "Verifying SHA256SUMS..."
verify_sha256sums "$PACKAGE_DIR"

HOST_GOOS="$(go env GOOS 2>/dev/null || true)"
HOST_GOARCH="$(go env GOARCH 2>/dev/null || true)"
if [ -n "$HOST_GOOS" ] && [ -n "$HOST_GOARCH" ]; then
  native_bin="${BIN_DIR}/aegiss-${HOST_GOOS}-${HOST_GOARCH}/aegiss"
  [ "$HOST_GOOS" = "windows" ] && native_bin="${native_bin}.exe"
  if [ -x "$native_bin" ]; then
    native_ver="$("$native_bin" -version 2>/dev/null || true)"
    if [ "$native_ver" != "Aegiss ${VERSION_NO_V}" ]; then
      die_l "本机产物版本校验失败：期望 'Aegiss ${VERSION_NO_V}'，实际 '${native_ver}'" \
            "Native binary version check failed: expected 'Aegiss ${VERSION_NO_V}', got '${native_ver}'"
    fi
    ok_l "本机产物冒烟校验通过：${native_ver}" "Native binary smoke check passed: ${native_ver}"
  fi
fi

GENERATED_NOTES=""
if [ -z "$NOTES_FILE" ]; then
  GENERATED_NOTES="$(mktemp)"
  NOTES_FILE="$GENERATED_NOTES"
  note_args=(--tag "$RELEASE_TAG" --no-docker --output "$NOTES_FILE")
  if [ "$PRERELEASE" = "true" ]; then
    note_args+=(--prerelease)
  fi
  if [ "$DRAFT" = "true" ]; then
    note_args+=(--draft)
  fi
  ./scripts/release-notes.sh "${note_args[@]}"

  if [ -n "$GH_REPO_SPEC" ]; then
    auto_notes="$(gh api "repos/${GH_REPO_SPEC}/releases/generate-notes" -f "tag_name=${RELEASE_TAG}" -f "target_commitish=${TARGET_COMMIT}" --jq '.body' 2>/dev/null || true)"
    if [ -n "$auto_notes" ]; then
      {
        echo ""
        echo "---"
        echo ""
        printf '%s\n' "$auto_notes"
      } >> "$NOTES_FILE"
    fi
  fi
fi

cleanup_notes() {
  if [ -n "${GENERATED_NOTES:-}" ]; then
    rm -f "$GENERATED_NOTES"
  fi
}
trap cleanup_notes EXIT

if [ "$RELEASE_EXISTS" = "false" ]; then
  info_l "创建草稿 Release ${RELEASE_TAG} 并上传发布资产…" "Creating draft Release ${RELEASE_TAG} and uploading assets..."
  create_args=(
    "$RELEASE_TAG"
    --draft
    --target "$TARGET_COMMIT"
    --title "Aegiss ${RELEASE_TAG}"
    --notes-file "$NOTES_FILE"
  )
  if [ "$PRERELEASE" = "true" ]; then
    create_args+=(--prerelease)
  fi
  gh_cmd release create "${create_args[@]}" "${ASSETS[@]}"
else
  info_l "更新已有 Release ${RELEASE_TAG} 并覆盖上传资产…" "Updating existing Release ${RELEASE_TAG} and uploading assets..."
  gh_cmd release upload "$RELEASE_TAG" "${ASSETS[@]}" --clobber
  edit_args=(
    "$RELEASE_TAG"
    --title "Aegiss ${RELEASE_TAG}"
    --notes-file "$NOTES_FILE"
    "--prerelease=${PRERELEASE}"
  )
  if [ "$EXISTING_IS_DRAFT" = "true" ]; then
    edit_args+=(--target "$TARGET_COMMIT")
  fi
  gh_cmd release edit "${edit_args[@]}"
fi

if [ "$DRAFT" != "true" ]; then
  latest_flag="true"
  if [ "$PRERELEASE" = "true" ]; then
    latest_flag="false"
  fi
  info_l "正式发布 GitHub Release ${RELEASE_TAG}…" "Publishing GitHub Release ${RELEASE_TAG}..."
  gh_cmd release edit "$RELEASE_TAG" \
    --draft=false \
    "--prerelease=${PRERELEASE}" \
    "--latest=${latest_flag}"
fi

release_url="$(gh_cmd release view "$RELEASE_TAG" --json url --jq '.url' 2>/dev/null || true)"
ok_l "GitHub Release 发布完成：${release_url:-$RELEASE_TAG}" "GitHub Release published: ${release_url:-$RELEASE_TAG}"
info_l "提示：可运行 'git fetch --tags origin' 将远端 Tag 同步到本地。" "Tip: run 'git fetch --tags origin' to sync the tag locally."
