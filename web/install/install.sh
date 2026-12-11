#!/bin/sh
# SideEye 一鍵安裝（macOS 與 Linux）：curl -fsSL https://sideeye.tinyyana.com/install.sh | sh
#
# 下載對應平台的壓縮包與 SHA256SUMS，雜湊相符才解壓並安裝 sideeye，最後執行 sideeye setup。
# 環境變數：
#   SIDEEYE_BASE_URL     下載來源，預設 https://sideeye.tinyyana.com
#   SIDEEYE_INSTALL_DIR  安裝目錄，預設 $HOME/.local/bin
#   SIDEEYE_SKIP_SETUP=1 只安裝執行檔，不執行 sideeye setup
set -eu

# 全部包在函式裡，下載被截斷時 sh 讀不到最後一行呼叫，就不會執行半截腳本
main() {
  BASE_URL="${SIDEEYE_BASE_URL:-https://sideeye.tinyyana.com}"
  BASE_URL="${BASE_URL%/}"
  INSTALL_DIR="${SIDEEYE_INSTALL_DIR:-${HOME}/.local/bin}"
  tmp=""
  staged=""
  trap cleanup EXIT
  trap 'exit 1' HUP INT TERM

  case "$(uname -s)/$(uname -m)" in
    Darwin/arm64) platform="darwin-arm64" ;;
    Darwin/x86_64) platform="darwin-amd64" ;;
    Linux/x86_64 | Linux/amd64) platform="linux-amd64" ;;
    *)
      die "不支援的平台 $(uname -s)/$(uname -m)。目前支援 macOS（arm64、x86_64）與 Linux x86_64，Windows 請在 PowerShell 執行 irm ${BASE_URL}/install.ps1 | iex"
      ;;
  esac
  archive="sideeye-${platform}.tar.gz"

  if command -v curl >/dev/null 2>&1; then
    fetcher="curl"
  elif command -v wget >/dev/null 2>&1; then
    fetcher="wget"
  else
    die "找不到 curl 或 wget，請先安裝其中一個"
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    hasher="sha256sum"
  elif command -v shasum >/dev/null 2>&1; then
    hasher="shasum"
  else
    die "找不到 sha256sum 或 shasum，無法校驗下載內容"
  fi

  tmp=$(mktemp -d) || die "無法建立暫存目錄"

  say "下載 ${archive}"
  fetch "${BASE_URL}/releases/${archive}" "${tmp}/${archive}"
  fetch "${BASE_URL}/releases/SHA256SUMS" "${tmp}/SHA256SUMS"

  # 校驗不過就在這裡結束：不解壓，也不動安裝目錄裡既有的檔案
  expected=$(awk -v f="${archive}" '{ n = $2; sub(/^\*/, "", n); if (n == f) { print $1; exit } }' "${tmp}/SHA256SUMS")
  [ -n "${expected}" ] || die "SHA256SUMS 裡沒有 ${archive} 的條目，已中止安裝"
  [ "${#expected}" -eq 64 ] || die "SHA256SUMS 裡 ${archive} 的雜湊格式不正確，已中止安裝"
  case "${expected}" in *[!0-9a-fA-F]*) die "SHA256SUMS 裡 ${archive} 的雜湊格式不正確，已中止安裝" ;; esac
  expected=$(printf '%s' "${expected}" | tr 'A-F' 'a-f')
  if [ "${hasher}" = "sha256sum" ]; then
    actual=$(sha256sum "${tmp}/${archive}" | cut -d' ' -f1)
  else
    actual=$(shasum -a 256 "${tmp}/${archive}" | cut -d' ' -f1)
  fi
  [ "${actual}" = "${expected}" ] || die "${archive} 的 SHA-256 與 SHA256SUMS 不符（預期 ${expected}，實際 ${actual}），已中止安裝"
  say "SHA-256 校驗通過"

  mkdir "${tmp}/x"
  tar -xzf "${tmp}/${archive}" -C "${tmp}/x" sideeye || die "解壓 ${archive} 失敗"
  [ -f "${tmp}/x/sideeye" ] || die "${archive} 裡沒有 sideeye 執行檔"

  mkdir -p "${INSTALL_DIR}" || die "無法建立 ${INSTALL_DIR}"
  # 先放在同一個目錄，驗過能執行再用 rename 換上去，失敗不會留下壞掉的 sideeye
  staged="${INSTALL_DIR}/.sideeye.new.$$"
  cp "${tmp}/x/sideeye" "${staged}" || die "無法寫入 ${INSTALL_DIR}"
  chmod 755 "${staged}"
  version=$("${staged}" --version </dev/null 2>&1) || die "下載的 sideeye 無法在這台機器執行：${version}"
  mv -f "${staged}" "${INSTALL_DIR}/sideeye" || die "無法安裝到 ${INSTALL_DIR}/sideeye"
  staged=""
  say "已安裝 ${version} 到 ${INSTALL_DIR}/sideeye"

  case ":${PATH}:" in
    *":${INSTALL_DIR}:"*) ;;
    *)
      say ""
      say "${INSTALL_DIR} 不在 PATH 裡，加上這一行再開新終端機："
      say "  export PATH=\"${INSTALL_DIR}:\$PATH\""
      ;;
  esac

  setup_ok=1
  if [ "${SIDEEYE_SKIP_SETUP:-}" = "1" ]; then
    say "已略過 sideeye setup（SIDEEYE_SKIP_SETUP=1）"
  else
    say ""
    if ! "${INSTALL_DIR}/sideeye" setup </dev/null; then
      setup_ok=0
      printf 'sideeye setup 沒有完成，執行檔已安裝。修好上面的錯誤後再執行一次：%s/sideeye setup\n' "${INSTALL_DIR}" >&2
    fi
  fi

  say ""
  say "裝完後三步"
  say "  1. 執行 sideeye，桌寵會停在螢幕右下角"
  say "  2. 進 Codex 輸入 /hooks，信任 SideEye 的 hook"
  say "  3. 執行 sideeye doctor，一秒確認連線"
  say ""
  say "本機已有 omp、claude 或 codex CLI 就直接沿用，免申請 API Key。"
  say "改走直連 API：把 LLM_API_KEY 寫進 ~/.sideeye/env，再執行 chmod 600 ~/.sideeye/env"
  [ "${setup_ok}" = "1" ] || return 1
}

say() { printf '%s\n' "$*"; }

die() {
  printf 'sideeye 安裝失敗：%s\n' "$*" >&2
  exit 1
}

cleanup() {
  [ -z "${tmp}" ] || rm -rf "${tmp}"
  [ -z "${staged}" ] || rm -f "${staged}"
}

fetch() {
  if [ "${fetcher}" = "curl" ]; then
    curl -fsSL "$1" -o "$2" || die "下載失敗：$1"
  else
    wget -qO "$2" "$1" || die "下載失敗：$1"
  fi
}

main "$@"
