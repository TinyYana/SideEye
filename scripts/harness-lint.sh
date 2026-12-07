#!/usr/bin/env bash
# 機械化 harness 規則。每條失敗都印出怎麼修。散文規則能寫成檢查就寫在這裡，不寫進 AGENTS.md。
set -u
cd "$(dirname "$0")/.."
fail=0
bad() { echo "harness-lint: $1" >&2; fail=1; }

lines=$(wc -l < AGENTS.md | tr -d ' ')
[ "$lines" -le 120 ] || bad "AGENTS.md 有 $lines 行，上限 120。把細節搬到 docs/ 再用索引指過去。"

[ -L CLAUDE.md ] && [ "$(readlink CLAUDE.md)" = "AGENTS.md" ] \
  || bad "CLAUDE.md 需為指向 AGENTS.md 的相對 symlink：ln -sf AGENTS.md CLAUDE.md"

# 檔案類檢查只看 git 已追蹤的路徑（NUL 分隔，不受 git quoting 影響），且只印路徑，不印任何檔案內容。
# 未追蹤檔靠 .gitignore 擋；下面的 check-ignore 探針確保規則還在。需先 git add 新檔再跑本腳本。
# 逐路徑元件用參數展開切分（不經 read，路徑含換行也不會被截斷）。
# .env.example 與 .env.sample 只在最後一個元件（檔名）放行，作為目錄名仍會被攔。
while IFS= read -r -d '' path; do
  rest=$path
  while :; do
    part=${rest%%/*}
    if [ "$part" = "$rest" ]; then last=1; else last=0; fi
    case "$part" in
      ._*) bad "AppleDouble 檔不得入版，請 git rm：${path//$'\n'/?}" ;;
      .DS_Store) bad ".DS_Store 不得入版，請 git rm：${path//$'\n'/?}" ;;
      *.db|*.db-journal|*.db-wal|*.db-shm) bad "資料庫檔不得入版，請 git rm：${path//$'\n'/?}" ;;
      .env.example|.env.sample) [ "$last" = 1 ] || bad ".env 類目錄名不得入版（${part}），請移出 repo：${path//$'\n'/?}" ;;
      .env*) bad ".env 類路徑不得入版（含元件 ${part}），請移出 repo：${path//$'\n'/?}" ;;
    esac
    [ "$last" = 1 ] && break
    rest=${rest#*/}
  done
done < <(git ls-files -z)
for probe in .env .env.foo .env-foo .env.local ._x; do
  git check-ignore -q "$probe" || bad ".gitignore 沒有擋下 ${probe}；保留 .env* 與 ._* 規則"
done

for f in docs/SPEC.md docs/ARCHITECTURE.md docs/DESIGN_SYSTEM.md docs/MYGO_SPIKE_NOTES.md assets/characters/default/character.json; do
  [ -f "$f" ] || bad "缺少 $f"
  case "$f" in docs/*) grep -q "$f" AGENTS.md || bad "AGENTS.md 的設計文件索引沒有列出 $f" ;; esac
done

# 文件不用 · • ・ 當分隔符。只掃已追蹤的一般檔（略過 symlink，避免跟到被 ignore 的檔案），只印 檔名:行號。
seps=""
while IFS= read -r -d '' f; do
  [ -L "$f" ] && continue
  while IFS=: read -r n _; do seps+="${f}:${n}"$'\n'; done < <(grep -nE '[·•・]' -- "$f" 2>/dev/null)
done < <(git ls-files -z -- AGENTS.md 'docs/*.md')
[ -z "$seps" ] || bad "文件不用 · • ・ 當分隔符，改用換行或版面分組：
$seps"

# AI 自加署名與 session 連結：只擋 AI 工具替自己加上的署名，人類之間的 Co-authored-by 與 DCO Signed-off-by 放行。
# 範圍是待審變更，不掃整個歷史，舊提交不會讓每個 PR 永遠紅燈：
#   SIDEEYE_LINT_BASE 起點（CI 的 push 傳事件前的 SHA，PR 傳 base SHA），沒設定時用 origin/main，再沒有就只看終點
#   SIDEEYE_LINT_HEAD 終點（CI 的 PR 傳 head SHA），預設 HEAD
# 起點全零（新分支、初次推送）時只看終點那一個提交。明確傳入的非零起點或終點找不到（shallow clone、
# force-push 遺失舊 SHA）或 git log 失敗時直接失敗，不退回只看最新提交。
# 提交訊息的 trailer 交給 git interpret-trailers --parse 解析（連 "Co-authored-by : x" 這種帶空白的寫法也認得），
# 再把 Co-authored-by 拆成姓名與信箱，只比對已知 AI 署名與機器人信箱，不比對子字串，
# 所以 Claude Martin、Claude Sonnett 這類人名與 someone@openai.com 這類公司信箱不會被誤攔。
ai_tool='(claude|claude code|claude (opus|sonnet|haiku|fable)( [0-9]+([._][0-9]+)*)?|claude [0-9]+([._][0-9]+)* (opus|sonnet|haiku)|codex|openai codex|chatgpt|gemini|google gemini|copilot|github copilot|deepseek|cursor|cursor agent|antigravity)'
ai_bot_email='^(noreply@anthropic\.com|noreply@openai\.com|[0-9]+\+copilot@users\.noreply\.github\.com)$'
link_re='claude\.com/claude-code|chatgpt\.com/(c|share|codex)/|claude\.ai/(chat|code)/|conversation://|orca_session_id:'
# 署名行：行首（可帶空白、項目符號、emoji）的 Generated with/by 後接工具名（可帶 Markdown 標記），不分大小寫。
# 工具名後不可接字母數字、底線或連字號（cursor-based 不誤攔）。OpenAI 只認 OpenAI Codex，不攔 OpenAI SDK 這類來源描述。
# 單獨的 Cursor 只在其後是標點或行尾時視為署名，Cursor rules 這類一般描述放行；Cursor Agent 一律視為署名。
sign_lead='^[^[:alnum:]]*generated (with|by) [^[:alnum:]]*'
sign_re="${sign_lead}(claude|codex|openai codex|chatgpt|gemini|github copilot|copilot|deepseek|cursor agent|antigravity)([^[:alnum:]_-]|\$)"
sign_cursor_re="${sign_lead}cursor([^[:alnum:]_ -]| *\$)"
trim() { local v=$1; v=${v#"${v%%[![:space:]]*}"}; printf '%s' "${v%"${v##*[![:space:]]}"}"; }
ai_coauthor() { # 參數：提交訊息全文；有任一 Co-authored-by 屬於 AI 就成功
  local line v name email
  while IFS= read -r line; do
    v=$(trim "${line#*:}")
    name=$v email=
    case "$v" in *"<"*">"*) email=${v##*<}; email=${email%%>*}; name=${v%%<*} ;; esac
    name=$(trim "$name") email=$(trim "$email")
    printf '%s\n' "$name" | grep -qiE "^${ai_tool}\$" && return 0
    [ -n "$email" ] && printf '%s\n' "$email" | grep -qiE "$ai_bot_email" && return 0
  done < <(printf '%s\n' "$1" | git interpret-trailers --parse | grep -iE '^co-authored-by[[:space:]]*:')
  return 1
}
ai_attributed() { # 參數：提交訊息全文
  ai_coauthor "$1" && return 0
  printf '%s\n' "$1" | grep -qiE "$link_re" && return 0
  printf '%s\n' "$1" | grep -qiE "$sign_re|$sign_cursor_re"
}
selftest() { # 參數：期望（hit 或 pass）與訊息
  local got=pass
  ai_attributed "$2" && got=hit
  [ "$got" = "$1" ] || bad "署名檢查自測失敗：期望 $1，實際 $got：$(printf '%s' "$2" | tr '\n' ' ')"
}
selftest pass $'fix: x\n\nCo-authored-by: Jane Doe <jane@users.noreply.github.com>'
selftest pass $'fix: x\n\nCo-authored-by: Claude Martin <claude.martin@example.com>'
selftest pass $'fix: x\n\nCo-authored-by: Claude Sonnett <sonnett@example.com>'
selftest pass $'fix: x\n\nCo-authored-by: Sam Lee <sam@openai.com>'
selftest pass $'fix: x\n\nSigned-off-by: Jane Doe <jane@users.noreply.github.com>'
selftest pass $'fix: x\n\nSigned-off-by: Claude Martin <claude.martin@example.com>'
selftest pass $'docs: x\n\nGenerated with go generate'
selftest pass $'docs: x\n\nGenerated with OpenAI SDK from the API schema'
selftest pass $'docs: x\n\ncode generated with cursor-based pagination'
selftest pass $'docs: x\n\nGenerated with Cursor rules disabled'
selftest hit $'fix: x\n\nCo-authored-by: Claude <noreply@anthropic.com>'
selftest hit $'fix: x\n\nCo-authored-by: Claude Opus 4.1 <noreply@anthropic.com>'
selftest hit $'fix: x\n\nCo-authored-by: Claude Sonnet 5.5 <claude@example.com>'
selftest hit $'fix: x\n\nCo-Authored-By: Codex <codex@example.com>'
selftest hit $'fix: x\n\nCo-authored-by: OpenAI Codex <x@example.com>'
selftest hit $'fix: x\n\nCo-authored-by: Someone <noreply@openai.com>'
selftest hit $'fix: x\n\nCo-authored-by : Assistant <noreply@openai.com>'
selftest hit $'fix: x\n\nCo-authored-by: Assistant < noreply@openai.com >'
selftest hit $'fix: x\n\nCo-authored-by: ChatGPT'
selftest hit $'fix: x\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)'
selftest hit $'fix: x\n\ngenerated with Claude Code'
selftest hit $'fix: x\n\nGenerated with **Codex**'
selftest hit $'fix: x\n\nGenerated with OpenAI Codex'
selftest hit $'fix: x\n\nGenerated with DeepSeek'
selftest hit $'fix: x\n\nGenerated with GitHub Copilot'
selftest hit $'fix: x\n\nGenerated with Cursor Agent'
selftest hit $'fix: x\n\ngenerated with cursor agent'
selftest hit $'fix: x\n\nGenerated with [Cursor](https://cursor.com)'
selftest hit $'fix: x\n\nsession: https://claude.ai/code/abc'
if git rev-parse --verify -q HEAD >/dev/null; then
  base=${SIDEEYE_LINT_BASE:-}
  head=${SIDEEYE_LINT_HEAD:-HEAD}
  range=
  if ! git rev-parse --verify -q "$head^{commit}" >/dev/null; then
    bad "找不到 SIDEEYE_LINT_HEAD=${head}。請確認該提交已 fetch（CI 的 checkout 需要 fetch-depth: 0）。"
  elif [ -z "$base" ]; then
    if git rev-parse --verify -q "origin/main^{commit}" >/dev/null; then range="origin/main..$head"; else range="-1 $head"; fi
  elif [[ $base =~ ^0+$ ]]; then
    range="-1 $head"
  elif git rev-parse --verify -q "$base^{commit}" >/dev/null; then
    range="$base..$head"
  else
    bad "找不到 SIDEEYE_LINT_BASE=${base}。可能是 shallow clone 或 force-push 遺失了舊提交；請 fetch 完整歷史（fetch-depth: 0）後重跑。"
  fi
  if [ -n "$range" ]; then
    if hashes=$(git log --format=%H $range 2>&1); then
      for h in $hashes; do
        if ! msg=$(git log -1 --format=%B "$h" 2>&1); then
          bad "讀不到提交 ${h} 的訊息，無法檢查署名：${msg}"
        elif ai_attributed "$msg"; then
          bad "提交 ${h} 含 AI 自加的署名或 session 連結，請用 git commit --amend 或 rebase 移除。人類共同作者與 Signed-off-by 不受影響。"
        fi
      done
    else
      bad "git log ${range} 失敗，無法檢查署名範圍：${hashes}"
    fi
  fi
fi

# 公開衛生：已追蹤檔不得含個人路徑、私人機器與信箱、內部代號、課程詞彙、私有工具依賴與單人化文案。
# 白名單集中在 scripts/public-hygiene.allow（每行一個路徑，# 開頭為註解），只放檢查定義本身。
# 只印 檔名:行號，不印命中內容。regex 避開 \b，BSD 與 GNU grep 行為一致。
allow=()
while IFS= read -r line; do
  case "$line" in ''|'#'*) ;; *) allow+=(":(exclude)$line") ;; esac
done < scripts/public-hygiene.allow
hygiene() { # 參數：標籤、regex（前綴 i: 表示忽略大小寫）
  local flags=-InE re=$2 hits
  case "$re" in i:*) flags=-InEi; re=${re#i:} ;; esac
  hits=$(git grep $flags -e "$re" -- . "${allow[@]}" 2>/dev/null | cut -d: -f1,2)
  [ -z "$hits" ] || bad "公開衛生（$1）命中，請改成中性寫法：
$hits"
}
hygiene "個人絕對路徑" '/Users/[^/]+|\\/Users\\/|[A-Za-z]:(\\+|/)Users(\\+|/)|/home/[a-z]|\\/home\\/|tinyyana_agent'
hygiene "個人機器與內部代號" 'MacBook|Mac ?mini|iMac|/Volumes/|冴|紬|(^|[^[:alnum:]])Sae([^[:alnum:]]|$)|Tsumugi|task_[0-9a-f]{12}|orca_session'
hygiene "私人信箱" 'i:@(gmail|outlook|hotmail|live|msn|icloud)\.com|@yahoo\.|@(proton\.me|protonmail\.(com|ch)|pm\.me)'
hygiene "課程與內部詞彙" 'NTUCOOL|期末專題|評審|教授|同學|學號|HAII'
hygiene "私有工具依賴" 'agent-kit|verify\.mjs|agent-checks\.json'
hygiene "單人化文案" '待 TinyYana|等 TinyYana|只用 TinyYana|由 TinyYana'

# 角色包契約只有 internal/pet 一個擁有者；這裡只跑它對真實檔案的測試。
go test -count=1 -run 'TestDefaultCharacterPack' ./internal/pet >/dev/null 2>&1 \
  || { bad "assets/characters/default 不符合 internal/pet 契約："; go test -count=1 -run 'TestDefaultCharacterPack' ./internal/pet 2>&1 | tail -5 >&2; }

[ "$fail" -eq 0 ] && echo "harness-lint: ok"
exit "$fail"
