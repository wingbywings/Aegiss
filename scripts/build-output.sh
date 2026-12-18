#!/usr/bin/env bash

# ── 按系统时区自动选择脚本语言（zh / en；支持 AEGISS_LANG 显式覆盖）─────
detect_system_timezone(){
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

detect_script_lang(){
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

msg(){
  if [ "$AEGISS_SCRIPT_LANG" = "zh" ]; then
    printf '%s' "$1"
  else
    printf '%s' "$2"
  fi
}

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
info_l(){ info "$(msg "$1" "$2")"; }
ok_l(){   ok   "$(msg "$1" "$2")"; }
warn_l(){ warn "$(msg "$1" "$2")"; }
die_l(){  die  "$(msg "$1" "$2")"; }
