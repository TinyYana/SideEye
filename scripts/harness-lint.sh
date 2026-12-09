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
hygiene() { # 參數：標籤、regex（前綴 i: 表示忽略大小寫），其餘參數為額外 git pathspec 排除
  local label=$1 re=$2 flags=-InE hits
  shift 2
  case "$re" in i:*) flags=-InEi; re=${re#i:} ;; esac
  hits=$(git grep $flags -e "$re" -- . "${allow[@]}" "$@" 2>/dev/null | cut -d: -f1,2)
  [ -z "$hits" ] || bad "公開衛生（${label}）命中，請改成中性寫法：
$hits"
}
hygiene "個人絕對路徑" '/Users/[^/]+|\\/Users\\/|[A-Za-z]:(\\+|/)Users(\\+|/)|/home/[a-z]|\\/home\\/|tinyyana_agent'
hygiene "個人機器與內部代號" 'MacBook|Mac ?mini|iMac|/Volumes/|冴|紬|(^|[^[:alnum:]])Sae([^[:alnum:]]|$)|Tsumugi|task_[0-9a-f]{12}|orca_session'
hygiene "私人信箱" 'i:@(gmail|outlook|hotmail|live|msn|icloud)\.com|@yahoo\.|@(proton\.me|protonmail\.(com|ch)|pm\.me)'
hygiene "課程詞彙（正式報告外）" 'NTUCOOL|期末專題|評審|教授|同學|HAII' ':(exclude)docs/report/*.md'
hygiene "學號與個人識別" '學號'
hygiene "私有工具依賴" 'agent-kit|verify\.mjs|agent-checks\.json'
hygiene "單人化文案" '待 TinyYana|等 TinyYana|只用 TinyYana|由 TinyYana'

# 進程與迴圈防呆：防背景程序殘留、文件無限監看迴圈、Go 測試無超時子程序。
# 三項皆用 POSIX awk（避開 GNU awk 專屬語法與 \b），與 macOS bash 3.2／BSD 工具及 Linux CI 相容。
shell_bg_without_trap() { # stdin: shell 腳本；若有背景啟動 & 但同檔無 trap 清理處理，印出背景啟動行號（逗號分隔）
  awk '
    BEGIN { sq = "\047"; dq = "\""; in_sq = 0; in_dq = 0; in_dsq = 0; qlen = 0; hd_head = 1; hd_tail = 0; has_trap = 0; bg_lines = "" }
    {
      line = $0
      if (hd_head <= hd_tail) {
        chk = line
        if (hd_strip[hd_head]) sub(/^\t+/, "", chk)
        if (chk == hd_delim[hd_head]) hd_head++
        next
      }
      n = length(line)
      code = ""
      for (i = 1; i <= n; i++) {
        c = substr(line, i, 1)
        if (in_sq) {
          if (c == sq) { code = code (qlen > 0 ? "Q" : dq dq); in_sq = 0 } else { qlen++ }
          continue
        }
        if (in_dsq) {
          if (c == "\\") { qlen++; i++ }
          else if (c == sq) { code = code (qlen > 0 ? "Q" : dq dq); in_dsq = 0 }
          else { qlen++ }
          continue
        }
        if (in_dq) {
          if (c == "\\") { qlen++; i++ }
          else if (c == dq) { code = code (qlen > 0 ? "Q" : dq dq); in_dq = 0 }
          else { qlen++ }
          continue
        }
        if (c == "\\") {
          if (i == n) { code = code c; break }
          code = code "E"; i++; continue
        }
        if (substr(line, i, 3) == "$((") {
          depth = 2; j = i + 3
          while (j <= n && depth > 0) {
            ac = substr(line, j, 1)
            if (ac == "(") depth++
            else if (ac == ")") depth--
            j++
          }
          code = code "A"; i = j - 1; continue
        }
        if (c == "$" && substr(line, i + 1, 1) == sq) { in_dsq = 1; qlen = 0; i++; continue }
        if (c == sq) { in_sq = 1; qlen = 0; continue }
        if (c == dq) { in_dq = 1; qlen = 0; continue }
        prev = (i > 1) ? substr(line, i - 1, 1) : ""
        if (c == "#" && (i == 1 || index(" \t;({|&", prev) > 0)) break
        if (substr(line, i, 3) == "<<<") { code = code "<<<"; i += 2; continue }
        if (substr(line, i, 2) == "<<") {
          j = i + 2; strip = 0
          if (substr(line, j, 1) == "-") { strip = 1; j++ }
          while (j <= n && (substr(line, j, 1) == " " || substr(line, j, 1) == "\t")) j++
          delim = ""
          while (j <= n) {
            dc = substr(line, j, 1)
            if (index(" \t;|&)><#", dc) > 0) break
            if (dc == sq || dc == dq) {
              q = dc; j++
              while (j <= n && substr(line, j, 1) != q) { delim = delim substr(line, j, 1); j++ }
              if (j <= n) j++
            } else if (dc == "\\") {
              j++; if (j <= n) { delim = delim substr(line, j, 1); j++ }
            } else {
              delim = delim dc; j++
            }
          }
          if (delim != "") { hd_tail++; hd_delim[hd_tail] = delim; hd_strip[hd_tail] = strip }
          code = code "<<"; i = j - 1; continue
        }
        code = code c
      }
      if (in_sq || in_dq || in_dsq) qlen++
      if (code ~ /(^|[ \t;(&|{])trap[ \t]+(--[ \t]+)?[^ \t"-]/) has_trap = 1
      cn = length(code)
      for (j = 1; j <= cn; j++) {
        if (substr(code, j, 1) != "&") continue
        p = (j > 1) ? substr(code, j - 1, 1) : ""
        nx = (j < cn) ? substr(code, j + 1, 1) : ""
        if (p == ">" || p == "<" || p == ";" || p == "|") continue
        if (nx == "&" || nx == ">" || nx == "^") { j++; continue }
        bg_lines = (bg_lines == "" ? NR : bg_lines "," NR)
        break
      }
    }
    END { if (bg_lines != "" && !has_trap) print bg_lines }
  '
}

docs_loop_without_timeout() { # stdin: Markdown 文件；印出缺超時保護的 while...read 監看迴圈行號（區塊起點:迴圈行）
  awk '
    BEGIN {
      sq = "\047"; dq = "\""; bt = "\140"
      in_fence = 0; fence_ch = ""; fence_len = 0; is_shell = 0
      lp_top = 0; w_cnt = 0
      re_timeout = "(^|[^A-Za-z0-9_])g?timeout[ \t]+((-[A-Za-z][ \t]+[^ \t]+[ \t]+|--[a-z-]+(=[^ \t]+)?[ \t]+|-[A-Za-z]+[ \t]+)*)([0-9]+|\\$)"
      re_alarm = "(^|[^A-Za-z0-9_])alarm([ \t]+|\\()[ \t]*[0-9]+"
      re_read_t = "(^|[^A-Za-z0-9_])read([ \t]+-[A-Za-z]+)*[ \t]+-[A-Za-z]*t[ \t]*[0-9]+"
      re_sec1 = "\\$\\{?SECONDS\\}?[" dq sq "]?[ \t]+(-ge|-gt)[ \t]+"
      re_sec2 = "\\(\\(.*SECONDS.*(>=|>)[ \t]*[0-9$]"
      re_sub1 = "\\$\\(\\((\\([^)]*\\)|[^)])*-(\\([^)]*\\)|[^)])*\\)\\)[" dq sq "]?[ \t]+(-ge|-gt)[ \t]+"
      re_sub2 = "\\(\\((\\([^)]*\\)|[^)])*-(\\([^)]*\\)|[^)])*(>=|>)[ \t]*[0-9$]"
      re_date1 = "date[ \t]+[" dq sq "]?\\+%s[" dq sq "]?.*(-ge|-gt)[ \t]+"
      re_date2 = "\\(\\(.*date[ \t]+[" dq sq "]?\\+%s[" dq sq "]?.*(>=|>)[ \t]*[0-9$]"
      re_var1 = "\\$\\{?(now|deadline|timeout|end_ts|end_time|until_ts)\\}?[" dq sq "]?[ \t]+(-ge|-gt)[ \t]+"
      re_var2 = "\\(\\(.*(now|deadline|timeout|end_ts|end_time|until_ts).*(>=|>)[ \t]*[0-9$]"
      re_bc = "echo[ \t]+[^|]*-[^|]*(>=|>)[ \t]*[0-9][^|]*\\|[ \t]*bc"
      re_env = "[A-Za-z_][A-Za-z0-9_]*=(" dq "[^" dq "]*" dq "|" sq "[^" sq "]*" sq "|[^ \t;|&]*)"
      re_while_read = "(^|[^A-Za-z0-9_])while([ \t]+" re_env ")*[ \t]+read([^A-Za-z0-9_]|$)"
    }
    function strip_sh_comment(s,    n, i, c, prev, isq, idq, out) {
      n = length(s); isq = 0; idq = 0; out = ""
      for (i = 1; i <= n; i++) {
        c = substr(s, i, 1)
        if (isq) { out = out c; if (c == sq) isq = 0; continue }
        if (idq) {
          out = out c
          if (c == "\\" && i < n) { i++; out = out substr(s, i, 1) }
          else if (c == dq) idq = 0
          continue
        }
        if (c == "\\" && i < n) { out = out c substr(s, i + 1, 1); i++; continue }
        if (c == sq) { isq = 1; out = out c; continue }
        if (c == dq) { idq = 1; out = out c; continue }
        prev = (i > 1) ? substr(s, i - 1, 1) : ""
        if (c == "#" && (i == 1 || index(" \t;|&({", prev) > 0)) break
        out = out c
      }
      return out
    }
    function scan_while_read(s, lineno,    n, i, c, isq, idq, uq, cmd_pos, tok, j) {
      n = length(s); isq = 0; idq = 0; uq = ""
      for (i = 1; i <= n; i++) {
        c = substr(s, i, 1)
        if (isq) { if (c == sq) { uq = uq "Q"; isq = 0 }; continue }
        if (idq) { if (c == "\\" && i < n) { i++ } else if (c == dq) { uq = uq "Q"; idq = 0 }; continue }
        if (c == "\\" && i < n) { uq = uq "E"; i++; continue }
        if (c == sq) { isq = 1; continue }
        if (c == dq) { idq = 1; continue }
        uq = uq c
      }
      cmd_pos = 1; i = 1; n = length(uq)
      while (i <= n) {
        c = substr(uq, i, 1)
        if (c == " " || c == "\t") { i++; continue }
        if (index(";|&({", c) > 0) { cmd_pos = 1; i++; continue }
        if (c == ")" || c == "}") { cmd_pos = 0; i++; continue }
        j = i
        while (j <= n && index(" \t;|&(){}", substr(uq, j, 1)) == 0) j++
        tok = substr(uq, i, j - i); i = j
        if (!cmd_pos) continue
        if (tok ~ /^[A-Za-z_][A-Za-z0-9_]*=/) continue
        if (tok == "while") { lp_top++; lp_stk[lp_top] = "w"; w_cnt++; cmd_pos = 1 }
        else if (tok == "for" || tok == "until") { lp_top++; lp_stk[lp_top] = "o"; cmd_pos = 0 }
        else if (tok == "done") { if (lp_top > 0) { if (lp_stk[lp_top] == "w") w_cnt--; lp_top-- }; cmd_pos = 0 }
        else if (tok == "do" || tok == "then" || tok == "else" || tok == "elif" || tok == "if" || tok == "!" || tok == "time") { cmd_pos = 1 }
        else if (tok == "read") { if (w_cnt > 0) { if (!has_while_read) loop_line = lineno; has_while_read = 1 }; cmd_pos = 0 }
        else { cmd_pos = 0 }
      }
    }
    function fence_open(s,    t, ch, k) {
      t = s; sub(/^[ \t]*/, "", t)
      ch = substr(t, 1, 1)
      if (ch != bt && ch != "~") { fch = ""; return 0 }
      k = 0
      while (substr(t, k + 1, 1) == ch) k++
      fch = ch
      return k
    }
    {
      line = $0
      k = fence_open(line)
      if (!in_fence) {
        if (k >= 3) {
          rest = line; sub(/^[ \t]*/, "", rest); rest = substr(rest, k + 1)
          if (fch != bt || index(rest, bt) == 0) {
            sub(/^[ \t]*/, "", rest)
            in_fence = 1; fence_ch = fch; fence_len = k; block_start = NR
            is_shell = (rest ~ /^(sh|bash)([ \t]|$)/) ? 1 : 0
            has_while_read = 0; has_timeout = 0; loop_line = 0; lp_top = 0; w_cnt = 0
          }
        }
        next
      }
      if (fch == fence_ch && k >= fence_len) {
        rest = line; sub(/^[ \t]*/, "", rest); rest = substr(rest, k + 1)
        if (rest ~ /^[ \t]*$/) {
          if (is_shell && has_while_read && !has_timeout) print block_start ":" loop_line
          in_fence = 0; fence_ch = ""; is_shell = 0
          next
        }
      }
      if (!is_shell) next
      s = strip_sh_comment(line)
      if (s ~ /^[ \t]*$/) next
      if (s ~ re_while_read) {
        if (!has_while_read) loop_line = NR
        has_while_read = 1
      }
      scan_while_read(s, NR)
      if (s ~ re_timeout || s ~ re_alarm || s ~ re_read_t || s ~ re_sec1 || s ~ re_sec2 ||
          s ~ re_sub1 || s ~ re_sub2 || s ~ re_date1 || s ~ re_date2 ||
          s ~ re_var1 || s ~ re_var2 || s ~ re_bc) {
        has_timeout = 1
      }
    }
    END { if (in_fence && is_shell && has_while_read && !has_timeout) print block_start ":" loop_line }
  '
}

go_test_exec_command() { # stdin: Go 測試檔；印出直接呼叫 exec.Command( 的行號
  awk '
    BEGIN { sq = "\047"; dq = "\""; bt = "\140"; in_bc = 0; in_raw = 0 }
    {
      line = $0; n = length(line); in_str = 0; in_rune = 0; code = ""
      for (i = 1; i <= n; i++) {
        c = substr(line, i, 1); c2 = substr(line, i, 2)
        if (in_bc) { if (c2 == "*/") { in_bc = 0; i++ }; continue }
        if (in_raw) { if (c == bt) in_raw = 0; continue }
        if (in_str) { if (c == "\\") { i++ } else if (c == dq) { in_str = 0 }; continue }
        if (in_rune) { if (c == "\\") { i++ } else if (c == sq) { in_rune = 0 }; continue }
        if (c2 == "//") break
        if (c2 == "/*") { in_bc = 1; i++; continue }
        if (c == dq) { in_str = 1; code = code "S"; continue }
        if (c == bt) { in_raw = 1; code = code "S"; continue }
        if (c == sq) { in_rune = 1; code = code "R"; continue }
        code = code c
      }
      if (code ~ /(^|[^A-Za-z0-9_])exec\.Command[ \t]*\(/) print NR
    }
  '
}

guard_selftest() { # 參數：檢查函式、期望（hit 或 pass）、測試內容
  local got=pass out
  out=$(printf '%s\n' "$3" | "$1")
  [ -n "$out" ] && got=hit
  [ "$got" = "$2" ] || bad "進程防呆自測失敗（$1）：期望 $2，實際 $got"
}
guard_selftest shell_bg_without_trap pass $'set -eu\ncmd1 && cmd2\ncmd1 &>out.log\ncmd1 2>&1\ncmd1 &^ cmd2\ncmd1 |& cmd2\necho "a & b"'
guard_selftest shell_bg_without_trap pass $'trap "kill $pid 2>/dev/null" EXIT INT TERM\nsleep 10 &\npid=$!'
guard_selftest shell_bg_without_trap hit $'sleep 10 &\npid=$!'
guard_selftest shell_bg_without_trap hit $'cmd 2>&1 &\nwait'
guard_selftest shell_bg_without_trap hit $'cmd1 |& cmd2 &\nwait'
guard_selftest shell_bg_without_trap hit $'# trap cleanup EXIT\ntrap "" EXIT\nsleep 10 &'
guard_selftest docs_loop_without_timeout pass $'```sh\ntimeout 20 tail -F log | while IFS= read -r l; do echo "$l"; done\n```'
guard_selftest docs_loop_without_timeout pass $'```bash\nperl -e '\''alarm 20; exec @ARGV'\'' sh -c '\''while read -r l; do echo "$l"; done'\''\n```'
guard_selftest docs_loop_without_timeout pass $'```sh\nwhile IFS= read -r l; do [ $((now-armed)) -ge 15000 ] && break; done\n```'
guard_selftest docs_loop_without_timeout pass $'```sh\nwhile IFS= read -r -t 5 l; do echo "$l"; done\n```'
guard_selftest docs_loop_without_timeout pass $'~~~sh\nwhile :; do\n  IFS= read -r l || break\n  [ "$SECONDS" -ge 30 ] && break\ndone\n~~~'
guard_selftest docs_loop_without_timeout pass $'```sh\nwhile kill -0 "$PID"; do sleep 1; done\nread -r confirm\n```'
guard_selftest docs_loop_without_timeout hit $'```sh\ntail -F "$LOG" | while IFS= read -r l; do echo "+${SECONDS}s $l" > out.log; done\n```'
guard_selftest docs_loop_without_timeout hit $'```bash\n# timeout 10\nwhile read -r l; do echo "no timeout here"; done\n```'
guard_selftest docs_loop_without_timeout hit $'```sh\nwhile IFS='\'' '\'' read -r l; do echo "$l"; done\n```'
guard_selftest docs_loop_without_timeout hit $'~~~sh\nwhile IFS= read -r l; do echo "$l"; done\n~~~'
guard_selftest docs_loop_without_timeout hit $'```bash\nwhile :; do\n  IFS= read -r l || break\n  echo "$l"\ndone\n```'
guard_selftest go_test_exec_command pass $'ctx, cancel := context.WithTimeout(t.Context(), time.Second)\nt.Cleanup(cancel)\ncmd := exec.CommandContext(ctx, "node", "-v")'
guard_selftest go_test_exec_command pass $'// exec.Command("node")\ns := "exec.Command(" /* exec.Command("x") */'
guard_selftest go_test_exec_command hit $'cmd := exec.Command("node", "-v")'

bg_hits=""
while IFS= read -r -d '' f; do
  [ -L "$f" ] && continue
  lines_hit=$(shell_bg_without_trap < "$f")
  [ -z "$lines_hit" ] || bg_hits+="${f}:${lines_hit}"$'\n'
done < <(git ls-files -z -- 'scripts/*.sh')
[ -z "$bg_hits" ] || bad "scripts/*.sh 含背景啟動 & 但同檔沒有 trap 清理處理，請補上 trap 清理子程序（如 trap 'kill \$pid 2>/dev/null' EXIT INT TERM）：
$bg_hits"

loop_hits=""
while IFS= read -r -d '' f; do
  [ -L "$f" ] && continue
  while IFS= read -r loc; do
    [ -z "$loc" ] || loop_hits+="${f}:${loc}"$'\n'
  done < <(docs_loop_without_timeout < "$f")
done < <(git ls-files -z -- 'docs/*.md')
[ -z "$loop_hits" ] || bad "docs/*.md 的 fenced shell 區塊含 while...read 監看迴圈但缺超時保護，請加上 timeout、alarm、read -t 或時間戳比較逾時條件：
$loop_hits"

exec_hits=""
while IFS= read -r -d '' f; do
  [ -L "$f" ] && continue
  while IFS= read -r n; do
    [ -z "$n" ] || exec_hits+="${f}:${n}"$'\n'
  done < <(go_test_exec_command < "$f")
done < <(git ls-files -z -- '*_test.go')
[ -z "$exec_hits" ] || bad "Go 測試不得直接呼叫 exec.Command(，請改用 exec.CommandContext 搭配 context.WithTimeout 與 t.Cleanup：
$exec_hits"

# 角色包契約只有 internal/pet 一個擁有者；這裡只跑它對真實檔案的測試。
go test -count=1 -run 'TestDefaultCharacterPack' ./internal/pet >/dev/null 2>&1 \
  || { bad "assets/characters/default 不符合 internal/pet 契約："; go test -count=1 -run 'TestDefaultCharacterPack' ./internal/pet 2>&1 | tail -5 >&2; }

# 單向依賴邊界：原生執行檔 cmd/sideeye 絕不可反向引用 Web 體驗殼（cmd/sideeye-web、internal/web、web）。
if sideeye_deps=$(go list -deps ./cmd/sideeye 2>&1); then
  web_leaks=$(printf '%s\n' "$sideeye_deps" | grep -E '^github\.com/TinyYana/SideEye/(cmd/sideeye-web|internal/web|web)(/|$)' || true)
  [ -z "$web_leaks" ] || bad "cmd/sideeye 違反單向依賴紅線，引用了 Web 體驗殼套件（請移除反向 import）：
$web_leaks"
else
  bad "無法檢查 cmd/sideeye 依賴邊界（go list -deps ./cmd/sideeye 失敗）：
$sideeye_deps"
fi

# GUI 隔離：mygo、mygoui 與 internal/gui 只准出現在原生執行檔。公開 Web 殼與核心套件（含 pet 的無頭控制器與 ledger）
# 連結到它們，會讓伺服器與 eval 帶著原生視窗依賴。
for pkg in ./cmd/sideeye-web ./internal/web ./internal/pet ./internal/tui ./internal/ledger ./internal/observer ./internal/pipeline ./internal/eval; do
  if deps=$(go list -deps "$pkg" 2>&1); then
    gui_leaks=$(printf '%s\n' "$deps" | grep -E '^(github\.com/egoist/mygo|github\.com/Cyenoch/mygoui|github\.com/TinyYana/SideEye/internal/gui)(/|$)' || true)
    [ -z "$gui_leaks" ] || bad "${pkg#./} 不得依賴原生 GUI 套件（只有 cmd/sideeye 可以）：
$gui_leaks"
  else
    bad "無法檢查 ${pkg#./} 的依賴邊界（go list -deps 失敗）：
$deps"
  fi
done

[ "$fail" -eq 0 ] && echo "harness-lint: ok"
exit "$fail"
