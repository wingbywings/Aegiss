#!/usr/bin/env bash
# Generate Markdown release notes for a GitHub Release by extracting the
# matching version section from CHANGELOG.md and appending artifact/image notes.
# Compatible with macOS Bash 3.2 and Linux Bash 4/5.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# shellcheck source=scripts/build-output.sh
. "${SCRIPT_DIR}/build-output.sh"

usage() {
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    cat <<'EOF'
用法：
  ./scripts/release-notes.sh --tag v1.0.0 [选项]

选项：
  --tag <TAG>            必填，语义化版本标签（例如 v1.0.0 或 v1.0.0-rc.1）
  --changelog <FILE>     CHANGELOG 文件路径（默认：CHANGELOG.md）
  --image-owner <OWNER>  容器镜像命名空间（默认从 git origin 解析或 wingbywings）
  --with-docker          包含 GHCR 容器镜像说明（默认）
  --no-docker            不包含容器镜像说明
  --prerelease           标记为预发布版本（说明中不附带 :latest）
  --draft                标记为草稿版本（说明中不附带 :latest）
  --output <FILE>        将结果写入指定文件（默认输出到标准输出）
  -h, --help             显示帮助信息
EOF
  else
    cat <<'EOF'
Usage:
  ./scripts/release-notes.sh --tag v1.0.0 [options]

Options:
  --tag <TAG>            Required semver release tag (e.g. v1.0.0 or v1.0.0-rc.1)
  --changelog <FILE>     Path to CHANGELOG.md (default: CHANGELOG.md)
  --image-owner <OWNER>  Container registry owner (default: parsed from origin or wingbywings)
  --with-docker          Include GHCR container image section (default)
  --no-docker            Omit container image section
  --prerelease           Mark as prerelease (omits :latest tag note)
  --draft                Mark as draft release (omits :latest tag note)
  --output <FILE>        Write generated Markdown to file instead of stdout
  -h, --help             Show help
EOF
  fi
}

parse_owner_from_origin() {
  local remote_url="" path_part="" owner=""
  if ! command -v git >/dev/null 2>&1; then
    return 0
  fi
  remote_url="$(git -C "$REPO_ROOT" remote get-url origin 2>/dev/null || true)"
  case "$remote_url" in
    git@*:*/*)
      path_part="${remote_url#*:}"
      ;;
    ssh://*/?*/*)
      path_part="${remote_url#*://*/}"
      ;;
    https://*/*/*|http://*/*/*)
      path_part="${remote_url#*://*/}"
      ;;
    *)
      return 0
      ;;
  esac
  owner="${path_part%%/*}"
  if [ -n "$owner" ]; then
    printf '%s' "$owner" | tr '[:upper:]' '[:lower:]'
  fi
}

extract_changelog_section() {
  local file="$1" ver="$2"
  [ -f "$file" ] || return 0
  awk -v ver="$ver" '
    function is_match(line,    rest, next_ch) {
      if (index(line, "## [" ver "]") == 1 || index(line, "## [v" ver "]") == 1) {
        return 1
      }
      if (index(line, "## v" ver) == 1) {
        rest = substr(line, length("## v" ver) + 1)
        if (rest == "") return 1
        next_ch = substr(rest, 1, 1)
        if (next_ch == " " || next_ch == "\t" || next_ch == "-" || next_ch == "(" || substr(rest, 1, 2) == "·") return 1
      }
      if (index(line, "## " ver) == 1) {
        rest = substr(line, length("## " ver) + 1)
        if (rest == "") return 1
        next_ch = substr(rest, 1, 1)
        if (next_ch == " " || next_ch == "\t" || next_ch == "-" || next_ch == "(" || substr(rest, 1, 2) == "·") return 1
      }
      return 0
    }
    {
      sub(/\r$/, "", $0)
      if (!found) {
        if (is_match($0)) {
          found = 1
        }
        next
      }
      if (index($0, "## ") == 1) {
        exit
      }
      lines[++count] = $0
    }
    END {
      if (!found) exit 0
      start = 1
      while (start <= count && lines[start] ~ /^[[:space:]]*$/) start++
      end = count
      while (end >= start && lines[end] ~ /^[[:space:]]*$/) end--
      for (i = start; i <= end; i++) {
        print lines[i]
      }
    }
  ' "$file"
}

TAG=""
CHANGELOG_FILE="${REPO_ROOT}/CHANGELOG.md"
IMAGE_OWNER=""
WITH_DOCKER=1
PRERELEASE=0
DRAFT=0
OUTPUT_FILE=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --tag)
      [ "$#" -ge 2 ] || die_l "--tag 需要版本参数" "--tag requires a tag value"
      TAG="$2"
      shift 2
      ;;
    --changelog)
      [ "$#" -ge 2 ] || die_l "--changelog 需要文件路径" "--changelog requires a file path"
      CHANGELOG_FILE="$2"
      shift 2
      ;;
    --image-owner)
      [ "$#" -ge 2 ] || die_l "--image-owner 需要名称参数" "--image-owner requires an owner value"
      IMAGE_OWNER="$2"
      shift 2
      ;;
    --with-docker)
      WITH_DOCKER=1
      shift
      ;;
    --no-docker)
      WITH_DOCKER=0
      shift
      ;;
    --prerelease)
      PRERELEASE=1
      shift
      ;;
    --draft)
      DRAFT=1
      shift
      ;;
    --output)
      [ "$#" -ge 2 ] || die_l "--output 需要文件路径" "--output requires a file path"
      OUTPUT_FILE="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die_l "未知参数：$1（使用 --help 查看用法）" "Unknown option: $1 (use --help for usage)"
      ;;
  esac
done

[ -n "$TAG" ] || die_l "必须传入 --tag <TAG>" "--tag <TAG> is required"

SEMVER_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$'
printf '%s\n' "$TAG" | grep -Eq "$SEMVER_RE" || \
  die_l "版本号必须符合 semver，例如 v1.0.0 或 v1.0.0-rc.1：$TAG" \
        "Release tag must follow semver, e.g. v1.0.0 or v1.0.0-rc.1: $TAG"

VER="${TAG#v}"
if [ -z "$IMAGE_OWNER" ]; then
  IMAGE_OWNER="$(parse_owner_from_origin)"
fi
IMAGE_OWNER="${IMAGE_OWNER:-wingbywings}"
IMAGE_OWNER="$(printf '%s' "$IMAGE_OWNER" | tr '[:upper:]' '[:lower:]')"

CHANGELOG_SECTION="$(extract_changelog_section "$CHANGELOG_FILE" "$VER")"

render_notes() {
  if [ -n "$CHANGELOG_SECTION" ]; then
    printf '%s\n\n---\n\n' "$CHANGELOG_SECTION"
  fi

  cat <<EOF
### Prebuilt Binaries & Verification / 预编译程序包与校验

- Linux (\`amd64\` / \`arm64\`): \`aegiss-${VER}-linux-amd64.zip\`, \`aegiss-${VER}-linux-arm64.zip\`
- macOS (\`amd64\` / \`arm64\`): \`aegiss-${VER}-darwin-amd64.zip\`, \`aegiss-${VER}-darwin-arm64.zip\`
- Windows (\`amd64\`): \`aegiss-${VER}-windows-amd64.zip\`
- Checksums / 校验清单: \`SHA256SUMS\`

\`\`\`bash
# macOS
shasum -a 256 -c SHA256SUMS

# Linux
sha256sum -c SHA256SUMS
\`\`\`
EOF

  if [ "$WITH_DOCKER" = "1" ]; then
    local latest_note=""
    if [ "$PRERELEASE" = "0" ] && [ "$DRAFT" = "0" ]; then
      latest_note=" (also \`latest\` / 同时提供 \`latest\`)"
    fi
    cat <<EOF

### Container Images (GHCR) / 容器镜像

- Control plane / 主服务: \`ghcr.io/${IMAGE_OWNER}/aegiss:${TAG}\`${latest_note}
- Sandbox / 沙箱环境: \`ghcr.io/${IMAGE_OWNER}/aegiss-sandbox:${TAG}\`${latest_note}

\`\`\`bash
./install.sh --docker --tag ${TAG}
# or upgrade an existing deployment / 或升级现有部署:
./update.sh --upgrade --tag ${TAG}
\`\`\`
EOF
  fi
}

if [ -n "$OUTPUT_FILE" ]; then
  mkdir -p "$(dirname "$OUTPUT_FILE")"
  render_notes > "$OUTPUT_FILE"
else
  render_notes
fi
