#!/usr/bin/env bash
# Aegiss cross-platform release builder.
#
# The default mode builds one target and embeds the already-exported frontend.
# `./build.sh --release` builds and packages all supported desktop/server targets.
#
# Environment variables:
#   AEGISS_TARGET_OS=linux             One target OS in single-target mode.
#   AEGISS_TARGET_ARCH=amd64           One target arch in single-target mode.
#   AEGISS_TARGETS=linux/amd64,...     Comma-separated targets for multi-target mode.
#   AEGISS_BUILD_VERSION=v0.3.3        Version embedded in the binary and archive name.
#   AEGISS_OUTPUT=/path/to/aegiss       Explicit binary path in single-target mode.
#   AEGISS_OUTPUT_DIR=dist             Directory for default binary paths.
#   AEGISS_PACKAGE=1                   Create a zip archive for each target.
#   AEGISS_PACKAGE_DIR=dist            Directory for release archives.
#   AEGISS_COMPRESS=off                UPX mode: off, auto, or required.
#   AEGISS_UPX_ARGS="--best --lzma"    Arguments passed to UPX.
#   AEGISS_SKIP_FRONTEND=1             Reuse server/runtime/webui/dist (for CI artifact builds).
#   AEGISS_SKIP_NPM_CI=1               Skip npm ci while rebuilding the frontend.
#   AEGISS_GOSUMDB=sum.golang.org      Go checksum database.
set -euo pipefail

cd "$(cd "$(dirname "$0")" && pwd)"

# shellcheck source=scripts/build-output.sh
. ./scripts/build-output.sh

usage() {
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    cat <<'EOF'
用法：
  ./build.sh                         编译当前系统当前架构
  ./build.sh --target linux/amd64   编译一个指定目标
  ./build.sh --release               编译并打包全部支持的目标
  ./build.sh --release --version v1.0.0  指定构建/打包版本号

选项：
  --release              构建 Linux、macOS、Windows 的 amd64/arm64 目标并生成 zip
  --target OS/ARCH       设置单个目标，例如 windows/amd64
  --version VERSION      指定嵌入二进制与发布包名的版本号（等价于 AEGISS_BUILD_VERSION）
  --upx                  强制使用 UPX 压缩二进制（可能影响部分 Linux 环境兼容性）
  --no-compress          不使用 UPX，仅使用 Go linker 裁剪并压缩 zip
  --help                 显示帮助

多目标列表可通过 AEGISS_TARGETS 覆盖，例如：
  AEGISS_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
EOF
  else
    cat <<'EOF'
Usage:
  ./build.sh                         Build for current OS/ARCH
  ./build.sh --target linux/amd64    Build for a specific target
  ./build.sh --release               Build and package all supported targets
  ./build.sh --release --version v1.0.0  Specify build/package version

Options:
  --release              Build amd64/arm64 targets for Linux, macOS, Windows and create zips
  --target OS/ARCH       Set a single target, e.g. windows/amd64
  --version VERSION      Set embedded binary and package version (same as AEGISS_BUILD_VERSION)
  --upx                  Require UPX binary compression (may affect some Linux environments)
  --no-compress          Skip UPX; use Go linker stripping and zip compression only
  --help                 Show this help

Override target list via AEGISS_TARGETS, e.g.:
  AEGISS_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
EOF
  fi
}

RELEASE_TARGETS_DEFAULT="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64"
AEGISS_RELEASE="${AEGISS_RELEASE:-0}"
AEGISS_COMPRESS="${AEGISS_COMPRESS:-off}"
AEGISS_PACKAGE="${AEGISS_PACKAGE:-0}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --release)
      AEGISS_RELEASE=1
      AEGISS_PACKAGE=1
      shift
      ;;
    --target)
      [ "$#" -ge 2 ] || die_l "--target 需要 OS/ARCH 参数" "--target requires an OS/ARCH value"
      target_arg="$2"
      case "$target_arg" in
        */*)
          AEGISS_TARGET_OS="${target_arg%%/*}"
          AEGISS_TARGET_ARCH="${target_arg##*/}"
          AEGISS_TARGETS="$target_arg"
          ;;
        *) die_l "目标必须是 OS/ARCH，例如 linux/amd64" "Target must be OS/ARCH, e.g. linux/amd64" ;;
      esac
      shift 2
      ;;
    --version)
      [ "$#" -ge 2 ] || die_l "--version 需要版本号参数" "--version requires a version value"
      [ -n "$2" ] || die_l "--version 不能为空" "--version cannot be empty"
      AEGISS_BUILD_VERSION="$2"
      shift 2
      ;;
    --no-compress)
      AEGISS_COMPRESS=0
      shift
      ;;
    --upx)
      AEGISS_COMPRESS=required
      shift
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *) die_l "未知参数：$1（使用 --help 查看用法）" "Unknown option: $1 (use --help for usage)" ;;
  esac
done

command -v go >/dev/null 2>&1 || die_l "未检测到 Go（项目需要 Go 1.26 或更高版本）" "Go not found (Go 1.26 or newer is required)"
AEGISS_GOSUMDB="${AEGISS_GOSUMDB:-sum.golang.org}"
if [ -z "${AEGISS_BUILD_VERSION:-}" ]; then
  if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    AEGISS_BUILD_VERSION="$(git describe --tags --always --dirty)"
  else
    AEGISS_BUILD_VERSION="dev"
  fi
fi
# Release tags are commonly passed as v0.3.3; keep the binary version consistent.
AEGISS_BUILD_VERSION="${AEGISS_BUILD_VERSION#v}"
AEGISS_OUTPUT_DIR="${AEGISS_OUTPUT_DIR:-dist}"
AEGISS_PACKAGE_DIR="${AEGISS_PACKAGE_DIR:-$AEGISS_OUTPUT_DIR}"
AEGISS_UPX_ARGS="${AEGISS_UPX_ARGS:---best --lzma}"

if [ "${AEGISS_RELEASE}" = "1" ]; then
  AEGISS_TARGETS="${AEGISS_TARGETS:-$RELEASE_TARGETS_DEFAULT}"
else
  AEGISS_TARGET_OS="${AEGISS_TARGET_OS:-$(GOSUMDB="$AEGISS_GOSUMDB" go env GOOS)}"
  AEGISS_TARGET_ARCH="${AEGISS_TARGET_ARCH:-$(GOSUMDB="$AEGISS_GOSUMDB" go env GOARCH)}"
  AEGISS_TARGETS="${AEGISS_TARGETS:-${AEGISS_TARGET_OS}/${AEGISS_TARGET_ARCH}}"
fi

if [ "${AEGISS_SKIP_FRONTEND:-0}" = "1" ]; then
  [ -d server/runtime/webui/dist ] || die_l "AEGISS_SKIP_FRONTEND=1 但 server/runtime/webui/dist 不存在" "AEGISS_SKIP_FRONTEND=1 but server/runtime/webui/dist does not exist"
else
  command -v npm >/dev/null 2>&1 || die_l "未检测到 npm（前端静态构建需要 Node.js/npm）" "npm not found (Node.js/npm is required for static frontend build)"
  command -v rsync >/dev/null 2>&1 || die_l "未检测到 rsync" "rsync not found"
  info_l "构建前端静态资源" "Building static frontend assets"
  if [ "${AEGISS_SKIP_NPM_CI:-0}" != "1" ]; then
    (cd web && npm ci)
  fi
  (cd web && npm run build:static)
  info_l "同步前端资源到 server/runtime/webui/dist" "Syncing frontend assets to server/runtime/webui/dist"
  mkdir -p server/runtime/webui/dist
  rsync -a --delete --delete-excluded \
    --exclude=/logo.png --exclude=/logo.svg --exclude=/favicon.ico --exclude=/icon.png \
    web/out/ server/runtime/webui/dist/
fi

compress_binary() {
  binary="$1"
  goos="$2"
  case "$AEGISS_COMPRESS" in
    0|off|false|none)
      info_l "跳过 UPX：$binary" "Skipping UPX: $binary"
      return 0
      ;;
    auto|required|true|1) ;;
    *) die_l "AEGISS_COMPRESS 必须是 off、auto 或 required" "AEGISS_COMPRESS must be off, auto, or required" ;;
  esac

  if ! command -v upx >/dev/null 2>&1; then
    if [ "$AEGISS_COMPRESS" = "required" ]; then
      die_l "AEGISS_COMPRESS=required 但未检测到 upx" "AEGISS_COMPRESS=required but upx was not found"
    fi
    warn_l "未检测到 upx，保留 linker 压缩结果：$binary" "upx not found; keeping linker-stripped binary: $binary"
    return 0
  fi

  before=$(wc -c < "$binary" | tr -d ' ')
  upx_args="$AEGISS_UPX_ARGS"
  [ "$goos" = "darwin" ] && upx_args="$upx_args --force-macos"
  # shellcheck disable=SC2086
  if ! upx $upx_args -- "$binary"; then
    if [ "$AEGISS_COMPRESS" = "required" ]; then
      die_l "UPX 压缩失败：$binary" "UPX compression failed: $binary"
    fi
    warn_l "UPX 不支持该目标格式，保留未压缩二进制：$binary" "UPX does not support this target; keeping uncompressed binary: $binary"
    return 0
  fi
  after=$(wc -c < "$binary" | tr -d ' ')
  ok_l "UPX 压缩完成：$binary (${before} -> ${after} bytes)" "UPX compression complete: $binary (${before} -> ${after} bytes)"
}

package_binary() {
  binary="$1"
  goos="$2"
  goarch="$3"
  package_name="aegiss-${AEGISS_BUILD_VERSION}-${goos}-${goarch}"
  package_root="${AEGISS_PACKAGE_DIR}/${package_name}"
  archive="${AEGISS_PACKAGE_DIR}/${package_name}.zip"

  command -v zip >/dev/null 2>&1 || die_l "打包需要 zip" "zip is required for packaging"
  rm -rf "$package_root" "$archive"
  mkdir -p "$package_root"
  cp "$binary" "$package_root/"
  cp "$4" "$package_root/"
  cp config.example.json README.md README_EN.md LICENSE "$package_root/"
  (cd "$AEGISS_PACKAGE_DIR" && zip -q -r -9 "$(basename "$archive")" "$(basename "$package_root")")
  rm -rf "$package_root"
  ok_l "Release 压缩包：$archive" "Release archive: $archive"
}

build_target() {
  target="$1"
  case "$target" in
    */*) ;;
    *) die_l "无效目标：$target（必须是 OS/ARCH）" "Invalid target: $target (must be OS/ARCH)" ;;
  esac
  goos="${target%%/*}"
  goarch="${target##*/}"
  case "$goos" in
    linux|darwin|windows) ;;
    *) die_l "不支持的系统：$goos（支持 linux、darwin、windows）" "Unsupported OS: $goos (supported: linux, darwin, windows)" ;;
  esac

  binary_name="aegiss"
  [ "$goos" = "windows" ] && binary_name="aegiss.exe"
  if [ -n "${AEGISS_OUTPUT:-}" ] && [ "$AEGISS_RELEASE" != "1" ]; then
    output="$AEGISS_OUTPUT"
  else
    output="${AEGISS_OUTPUT_DIR}/aegiss-${goos}-${goarch}/${binary_name}"
  fi
  mkdir -p "$(dirname "$output")"
  recovery_name="aegiss-recovery"
  [ "$goos" = "windows" ] && recovery_name="aegiss-recovery.exe"
  recovery_output="$(dirname "$output")/$recovery_name"

  info_l "编译 ${goos}/${goarch}，版本 ${AEGISS_BUILD_VERSION}" "Building ${goos}/${goarch}, version ${AEGISS_BUILD_VERSION}"
  GOSUMDB="$AEGISS_GOSUMDB" \
  CGO_ENABLED=0 \
  GOOS="$goos" \
  GOARCH="$goarch" \
  go build \
    -tags embedui \
    -trimpath \
    -ldflags "-s -w -buildid= -X main.version=${AEGISS_BUILD_VERSION}" \
    -o "$output" \
    ./cmd/aegiss
  GOSUMDB="$AEGISS_GOSUMDB" CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -buildid=" -o "$recovery_output" ./cmd/aegiss-recovery

  compress_binary "$output" "$goos"
  if command -v file >/dev/null 2>&1; then file "$output"; fi
  if [ "$AEGISS_PACKAGE" = "1" ]; then package_binary "$output" "$goos" "$goarch" "$recovery_output"; fi
  ok_l "编译完成：$output" "Build complete: $output"
}

write_checksums() {
  [ "$AEGISS_PACKAGE" = "1" ] || return 0
  checksum_file="$AEGISS_PACKAGE_DIR/SHA256SUMS"
  hash_tool=""
  if command -v sha256sum >/dev/null 2>&1; then
    hash_tool="sha256sum"
  elif command -v shasum >/dev/null 2>&1; then
    hash_tool="shasum -a 256"
  else
    warn_l "未检测到 sha256sum 或 shasum，跳过 SHA256SUMS" "Neither sha256sum nor shasum found; skipping SHA256SUMS"
    return 0
  fi

  (
    cd "$AEGISS_PACKAGE_DIR"
    export LC_ALL=C
    tmp_sums="$(basename "$checksum_file").tmp.$$"
    : > "$tmp_sums"
    found=0
    for archive in "aegiss-${AEGISS_BUILD_VERSION}-"*.zip; do
      [ -f "$archive" ] || continue
      found=1
      # shellcheck disable=SC2086
      $hash_tool "$archive" >> "$tmp_sums"
    done
    if [ "$found" -eq 0 ]; then
      rm -f "$tmp_sums"
      exit 2
    fi
    mv "$tmp_sums" "$(basename "$checksum_file")"
  ) || die_l "未找到版本 ${AEGISS_BUILD_VERSION} 对应的 zip 压缩包，无法生成 SHA256SUMS" \
            "No zip archives found for version ${AEGISS_BUILD_VERSION}; cannot write SHA256SUMS"
  ok_l "校验文件：$checksum_file" "Checksums written: $checksum_file"
}

mkdir -p "$AEGISS_OUTPUT_DIR"
if [ "$AEGISS_PACKAGE" = "1" ]; then mkdir -p "$AEGISS_PACKAGE_DIR"; fi

old_ifs="$IFS"
IFS=','
read -r -a targets <<< "$AEGISS_TARGETS"
IFS="$old_ifs"
[ "${#targets[@]}" -gt 0 ] || die_l "AEGISS_TARGETS 不能为空" "AEGISS_TARGETS cannot be empty"
for target in "${targets[@]}"; do
  target="${target//[[:space:]]/}"
  [ -n "$target" ] || continue
  build_target "$target"
done

if [ "$AEGISS_PACKAGE" = "1" ]; then
  write_checksums
  info_l "Release 包已生成于：$AEGISS_PACKAGE_DIR" "Release archives generated in: $AEGISS_PACKAGE_DIR"
fi
