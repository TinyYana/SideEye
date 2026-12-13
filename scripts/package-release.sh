#!/usr/bin/env bash
# 本機四平台打包：交叉編譯 sideeye、封裝壓縮包，產出 SHA256SUMS 與 manifest.json。
# 全程在本機執行，不使用任何 CI 額度。相容 macOS /bin/bash 3.2 與 Linux bash。
#
# 用法：bash scripts/package-release.sh [--version <ver>] [--out <dir>]
#   --version  注入 main.version，預設 git describe --tags --always，沒有 git 資訊時用 0.1.0-dev
#   --out      輸出目錄，預設 ./dist；只覆寫本腳本產生的六個檔案，不清空目錄
# 產物約定見 deploy/DEPLOY.md：把六個檔案放進 SIDEEYE_WEB_RELEASES_DIR 即可由 /releases/ 提供下載。
set -euo pipefail
cd "$(dirname "$0")/.."

version=""
out="./dist"
while [ $# -gt 0 ]; do
  case "$1" in
    --version) [ $# -ge 2 ] || { echo "package-release: --version 需要值" >&2; exit 2; }; version="$2"; shift 2 ;;
    --out) [ $# -ge 2 ] || { echo "package-release: --out 需要值" >&2; exit 2; }; out="$2"; shift 2 ;;
    -h | --help) sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "package-release: 未知參數 $1" >&2; exit 2 ;;
  esac
done
if [ -z "$version" ]; then
  version=$(git describe --tags --always 2>/dev/null || true)
  [ -n "$version" ] || version="0.1.0-dev"
fi
# 版本會進 -ldflags 與 manifest.json，限制字元集避免空白、引號或跳脫字元破壞兩者
case "$version" in
  *[!0-9A-Za-z._+-]* | "" | [!0-9A-Za-z]*) echo "package-release: 版本 '$version' 只能含英數字與 . _ + -，且以英數字開頭" >&2; exit 2 ;;
esac
command -v zip >/dev/null 2>&1 || { echo "package-release: 找不到 zip，無法封裝 Windows 壓縮包" >&2; exit 1; }
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$@"; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$@"; }
else
  echo "package-release: 找不到 sha256sum 或 shasum" >&2; exit 1
fi

mkdir -p "$out"
out=$(cd "$out" && pwd)
commit=$(git rev-parse HEAD 2>/dev/null || echo unknown)
built_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
trap 'exit 1' HUP INT TERM
mkdir "$stage/pkg"

cat > "$stage/QUICKSTART.txt" <<'QS'
SideEye 快速上手

一、桌面雙擊啟動（免開終端機）
- macOS：第一次請雙擊「首次開啟 SideEye（解除 macOS 下載隔離）.command」，之後直接雙擊 SideEye.app。
- Windows：雙擊 SideEye-Desktop.exe（無黑色命令列視窗）。
- 啟動後點擊右下角桌寵即可開啟「狀態與引導小卡」，一鍵掛載／解除 hooks、從剪貼簿填入 API Key、測試連線、切換語氣與安全離開。

二、終端機 CLI 用法（可選）
1. 掛載 Codex、Claude Code 與 OMP（非破壞式且可重複執行）
     sideeye setup

2. 啟動與確認
   (1) 執行 sideeye（桌寵出現在螢幕右下角）或 sideeye tui（終端機互動模式）
   (2) 進 Codex 輸入 /hooks，信任 SideEye 的 hook
   (3) 執行 sideeye doctor，一秒確認連線

模型連線：本機已有 omp、claude 或 codex CLI 時，SideEye 直接沿用，免申請 API Key。
想改走直連 API，可在桌寵小卡點「從剪貼簿填入 API Key」，或寫進 ~/.sideeye/env（Windows 為 %USERPROFILE%\.sideeye\env）：
  chmod 600 ~/.sideeye/env

更多說明與原始碼：https://github.com/TinyYana/SideEye
QS

# 跨平台產生 macOS AppIcon.icns（純 Go 封裝 PNG chunk，macOS 與 Linux 皆可重現）
go run ./scripts/gen_icns.go assets/characters/default/idle_open.png "$stage/AppIcon.icns"

# macOS 首次開啟輔助指令（解除瀏覽器下載的 com.apple.quarantine 並啟動 SideEye.app）
cat > "$stage/open-mac.command" <<'MACCMD'
#!/bin/sh
set -eu
DIR="$(cd "$(dirname "$0")" && pwd)"
xattr -dr com.apple.quarantine "$DIR/SideEye.app" "$DIR/sideeye" 2>/dev/null || true
open "$DIR/SideEye.app"
MACCMD
chmod 755 "$stage/open-mac.command"
mac_launcher="首次開啟 SideEye（解除 macOS 下載隔離）.command"

# macOS 的 tar 會把檔案的 xattr（例如 com.apple.provenance）寫成 PAX 標頭，GNU tar 解壓時會警告 unknown keyword
tarx=""
if tar --no-xattrs -cf /dev/null /dev/null 2>/dev/null; then tarx="--no-xattrs"; fi

# 平台 與 GOOS/GOARCH、檔名、壓縮格式一一對應；bash 3.2 沒有關聯陣列，用平行字串。
targets="darwin-arm64 darwin-amd64 windows-amd64 linux-amd64"
host="$(go env GOOS)-$(go env GOARCH)"
files=""
verified=""

for target in $targets; do
  goos="${target%-*}"
  goarch="${target#*-}"
  bin="sideeye"
  archive="sideeye-$target.tar.gz"
  if [ "$goos" = "windows" ]; then
    bin="sideeye.exe"
    archive="sideeye-$target.zip"
  fi
  echo "package-release: 編譯 $target"
  dir="$stage/pkg/$target"
  mkdir "$dir"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "$dir/$bin" ./cmd/sideeye
  cp "$stage/QUICKSTART.txt" THIRD_PARTY_NOTICES.md "$dir/"
  if [ "$goos" = "windows" ]; then
    CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      go build -trimpath -ldflags "-H=windowsgui -s -w -X main.version=${version}" -o "$dir/SideEye-Desktop.exe" ./cmd/sideeye
    (cd "$dir" && zip -X -q "$stage/$archive" SideEye-Desktop.exe "$bin" QUICKSTART.txt THIRD_PARTY_NOTICES.md)
  elif [ "$goos" = "darwin" ]; then
    app="$dir/SideEye.app"
    mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
    cp "$dir/$bin" "$app/Contents/MacOS/sideeye"
    chmod 755 "$app/Contents/MacOS/sideeye"
    cp "$stage/AppIcon.icns" "$app/Contents/Resources/AppIcon.icns"
    cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleExecutable</key>
  <string>sideeye</string>
  <key>CFBundleIdentifier</key>
  <string>com.tinyyana.sideeye</string>
  <key>CFBundleName</key>
  <string>SideEye</string>
  <key>CFBundleDisplayName</key>
  <string>SideEye</string>
  <key>CFBundleShortVersionString</key>
  <string>${version}</string>
  <key>CFBundleVersion</key>
  <string>${version}</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>LSUIElement</key>
  <true/>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
PLIST
    cp "$stage/open-mac.command" "$dir/$mac_launcher"
    chmod 755 "$dir/$mac_launcher"
    # COPYFILE_DISABLE 讓 macOS 的 tar 不塞 ._ 檔；保留頂層 sideeye 確保 install.sh 完全相容
    (cd "$dir" && COPYFILE_DISABLE=1 tar $tarx -czf "$stage/$archive" "$bin" SideEye.app "$mac_launcher" QUICKSTART.txt THIRD_PARTY_NOTICES.md)
  else
    # COPYFILE_DISABLE 讓 macOS 的 tar 不塞 ._ 檔
    (cd "$dir" && COPYFILE_DISABLE=1 tar $tarx -czf "$stage/$archive" "$bin" QUICKSTART.txt THIRD_PARTY_NOTICES.md)
  fi
  files="$files $archive"

  # 本機能直接執行的平台：從壓縮包解開再跑一次，確認版本號真的注入
  if [ "$target" = "$host" ]; then
    check="$stage/verify-$target"
    mkdir "$check"
    tar -xzf "$stage/$archive" -C "$check"
    got=$("$check/$bin" --version)
    case "$got" in
      "sideeye $version") echo "package-release: $target --version 印出 '$got'" ;;
      *) echo "package-release: $target --version 應為 'sideeye $version'，實際 '$got'" >&2; exit 1 ;;
    esac
    verified="$target"
  fi
done
[ -n "$verified" ] || echo "package-release: 本機是 $host，沒有對應的壓縮包可執行，--version 驗證略過"

(cd "$stage" && sha256 $files > SHA256SUMS)

{
  printf '{\n  "version": "%s",\n  "commit": "%s",\n  "built_at": "%s",\n  "files": [\n' "$version" "$commit" "$built_at"
  first=1
  for archive in $files; do
    platform="${archive#sideeye-}"
    platform="${platform%.tar.gz}"
    platform="${platform%.zip}"
    size=$(wc -c < "$stage/$archive" | tr -d ' ')
    sum=$(sha256 "$stage/$archive" | cut -d' ' -f1)
    [ "$first" = 1 ] || printf ',\n'
    first=0
    printf '    {"platform": "%s", "filename": "%s", "size_bytes": %s, "sha256": "%s"}' "$platform" "$archive" "$size" "$sum"
  done
  printf '\n  ]\n}\n'
} > "$stage/manifest.json"

# 全部成功才寫進輸出目錄，失敗不會留下半套產物
for f in $files SHA256SUMS manifest.json; do
  cp "$stage/$f" "$out/$f.tmp.$$"
  mv -f "$out/$f.tmp.$$" "$out/$f"
done
echo "package-release: 版本 $version 完成，產物在 $out"
ls -l "$out" | sed 's/^/  /'
