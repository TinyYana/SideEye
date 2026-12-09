// @sideeye-web-guard v1
// SideEye Web 體驗殼專用的 omp 擴充：只在隔離工作區內載入，與 SideEye 官方事件擴充並行。
// 做兩件事：
//   1. tool_call 守衛：工具名白名單，路徑參數必須落在工作區內（realpath），封鎖 URL、scheme 與隱藏路徑寫入。
//   2. run_tests 工具：只能在工作區內以固定 argv 跑 `go test`，零網路依賴（GOPROXY=off）、硬性逾時、環境從零組起。
// 純 ESM、只用 node 內建模組，讓 `node` 可直接單元測試政策函式。
import { spawn } from "node:child_process"
import { lstatSync, readFileSync, readdirSync, realpathSync } from "node:fs"
import { isAbsolute, join, resolve, sep } from "node:path"

export const ALLOWED_TOOLS = new Set(["read", "edit", "write", "grep", "glob", "run_tests"])
const WRITE_TOOLS = new Set(["edit", "write"])
const PATH_TOOLS = new Set(["read", "edit", "write", "grep", "glob"])
const TEST_TIMEOUT_MS = 15000 // 硬性上限；環境變數只能調得更短（測試用），不能調長
const MAX_OUTPUT = 8000
const MAX_ENTRIES = 300
const MAX_FILE_BYTES = 256 * 1024
const BANNED_EXT = /\.(s|c|cc|cpp|cxx|h|hh|hpp|m|mm|syso|swig|swigcxx|f|f90)$/i

// 範例專案測試只需要純計算的標準庫；任何能碰檔案、網路、行程、反射式逃逸的套件一律不在白名單。
export const IMPORT_ALLOW = new Set([
  "bufio", "bytes", "cmp", "container/heap", "container/list", "container/ring", "errors", "fmt", "io",
  "maps", "math", "math/bits", "math/cmplx", "math/rand", "reflect", "regexp", "slices", "sort", "strconv",
  "strings", "sync", "sync/atomic", "testing", "time", "unicode", "unicode/utf8",
])

function isObject(v) {
  return v !== null && typeof v === "object"
}

// realpath 最長已存在的前綴，再接回尚不存在的尾段；用於寫入新檔案前的逃逸檢查。
function resolveReal(p) {
  let head = p
  const tail = []
  for (let i = 0; i < 64; i++) {
    try {
      return join(realpathSync(head), ...tail.reverse())
    } catch {
      const parent = resolve(head, "..")
      if (parent === head) return p
      tail.push(head.slice(parent.length).replace(/^[\\/]+/, ""))
      head = parent
    }
  }
  return p
}

function inside(root, p) {
  return p === root || p.startsWith(root.endsWith(sep) ? root : root + sep)
}

/** 檢查單一路徑參數。回傳 null 代表放行，否則是拒絕理由。 */
export function checkPath(root, raw, { write = false, pattern = false } = {}) {
  if (typeof raw !== "string" || raw === "") return "路徑不可為空"
  if (raw.includes("\0")) return "路徑含不合法字元"
  if (raw.includes("://") || /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(raw)) return "不允許 URL 或內部 scheme"
  if (raw.startsWith("~")) return "不允許家目錄路徑"
  const parts = raw.split(/[\\/]+/)
  if (parts.includes("..")) return "不允許 .. 路徑穿越"
  if (write && parts.some((x) => x.startsWith(".") && x !== "." && x !== "")) return "不允許寫入隱藏路徑"
  if (write && BANNED_EXT.test(raw)) return "不允許寫入原生碼或組合語言檔"
  let target = raw
  if (pattern) {
    // glob 與 grep 的 path 可能含萬用字元：只檢查萬用字元之前的字面前綴。
    const idx = raw.search(/[*?[{]/)
    if (idx >= 0) target = raw.slice(0, idx) || "."
  }
  const abs = isAbsolute(target) ? resolve(target) : resolve(root, target)
  if (!inside(root, abs)) return "路徑不在工作區內"
  if (!inside(root, resolveReal(abs))) return "路徑經符號連結逃出工作區"
  return null
}

/** tool_call 守衛的決策。回傳 null 放行，否則是拒絕理由。 */
export function guardDecision(root, toolName, input) {
  if (!ALLOWED_TOOLS.has(toolName)) return `工具 ${toolName} 在此沙盒不可用`
  if (toolName === "run_tests") return null
  const args = isObject(input) ? input : {}
  if (PATH_TOOLS.has(toolName)) {
    const raw = args.path
    if (raw === undefined && (toolName === "grep" || toolName === "glob")) return null
    return checkPath(root, raw, { write: WRITE_TOOLS.has(toolName), pattern: toolName === "grep" || toolName === "glob" })
  }
  return null
}

/** 掃描工作區並判斷是否允許執行測試。回傳 null 放行，否則是拒絕理由。 */
export function preflight(root) {
  let count = 0
  let modulePath = ""
  const queue = [root]
  while (queue.length > 0) {
    const dir = queue.pop()
    let entries
    try {
      entries = readdirSync(dir, { withFileTypes: true })
    } catch {
      return "無法讀取工作區"
    }
    for (const entry of entries) {
      const full = join(dir, entry.name)
      if (++count > MAX_ENTRIES) return "工作區檔案過多"
      let st
      try {
        st = lstatSync(full)
      } catch {
        return "無法檢查工作區檔案"
      }
      if (st.isSymbolicLink()) return `工作區含符號連結：${entry.name}`
      if (st.isDirectory()) {
        queue.push(full)
        continue
      }
      if (!st.isFile()) return `工作區含特殊檔案：${entry.name}`
      if (BANNED_EXT.test(entry.name)) return `不允許的檔案類型：${entry.name}`
      if (entry.name === "go.work" || entry.name === "go.work.sum") return "不允許 go.work"
      if (st.size > MAX_FILE_BYTES) return `檔案過大：${entry.name}`
      if (entry.name === "go.mod") {
        const text = readFileSync(full, "utf8")
        for (const line of text.split(/\r?\n/)) {
          const t = line.trim()
          if (t === "" || t.startsWith("//")) continue
          const m = /^(module|go)\s+(\S+)\s*$/.exec(t)
          if (!m) return "go.mod 只允許 module 與 go 兩行"
          if (m[1] === "module") modulePath = m[2]
        }
      }
    }
  }
  if (modulePath === "") return "缺少 go.mod"
  return scanGoSources(root, modulePath)
}

function scanGoSources(root, modulePath) {
  const queue = [root]
  while (queue.length > 0) {
    const dir = queue.pop()
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name)
      if (entry.isDirectory()) {
        queue.push(full)
        continue
      }
      if (!entry.name.endsWith(".go")) continue
      const reason = checkGoSource(readFileSync(full, "utf8"), modulePath)
      if (reason) return `${entry.name}：${reason}`
    }
  }
  return null
}

export function checkGoSource(src, modulePath) {
  if (/^\s*\/\/go:(linkname|embed|cgo_)/m.test(src)) return "不允許 go:linkname、go:embed 或 cgo 指令"
  const imports = []
  const block = /^\s*import\s*\(([\s\S]*?)\)/gm
  for (let m = block.exec(src); m; m = block.exec(src)) {
    for (const line of m[1].split("\n")) {
      const q = /"([^"]+)"/.exec(line)
      if (q) imports.push(q[1])
    }
  }
  const single = /^\s*import\s+(?:[A-Za-z_.][\w]*\s+)?"([^"]+)"/gm
  for (let m = single.exec(src); m; m = single.exec(src)) imports.push(m[1])
  for (const imp of imports) {
    if (imp === modulePath || imp.startsWith(modulePath + "/")) continue
    if (!IMPORT_ALLOW.has(imp)) return `不允許匯入 ${imp}`
  }
  return null
}

/** run_tests 子程序的環境：從零組起，不帶任何宿主變數。 */
export function testEnv(env) {
  return {
    PATH: env.SIDEEYE_WEB_GO_PATH || "/usr/local/go/bin:/usr/bin:/bin",
    HOME: env.SIDEEYE_WEB_TEST_HOME || "/nonexistent",
    GOCACHE: env.SIDEEYE_WEB_GOCACHE || "/nonexistent",
    GOPATH: env.SIDEEYE_WEB_GOPATH || "/nonexistent",
    GOPROXY: "off",
    GOSUMDB: "off",
    GOTOOLCHAIN: "local",
    GOFLAGS: "-mod=mod",
    GO111MODULE: "on",
    CGO_ENABLED: "0",
    GOMAXPROCS: "2",
    LANG: "C.UTF-8",
  }
}

export function testTimeoutMs(env) {
  const n = Number(env.SIDEEYE_WEB_TEST_TIMEOUT_MS)
  return Number.isFinite(n) && n > 0 ? Math.min(TEST_TIMEOUT_MS, n) : TEST_TIMEOUT_MS
}

function scrub(text, root) {
  return text.split(root).join(".").slice(0, MAX_OUTPUT)
}

function runGoTest(root, env, timeoutMs) {
  return new Promise((resolveRun) => {
    let out = ""
    let done = false
    const goBin = env.SIDEEYE_WEB_GO_BIN || "go"
    let child
    try {
      child = spawn(goBin, ["test", "-count=1", "-timeout=10s", "./..."], {
        cwd: root,
        env: testEnv(env),
        stdio: ["ignore", "pipe", "pipe"],
        detached: process.platform !== "win32",
      })
    } catch {
      resolveRun("go 工具鏈不可用，無法執行測試")
      return
    }
    const kill = () => {
      try {
        if (process.platform !== "win32") process.kill(-child.pid, "SIGKILL")
        else child.kill("SIGKILL")
      } catch {
        // 行程已結束。
      }
    }
    const finish = (text) => {
      if (done) return
      done = true
      clearTimeout(timer)
      kill()
      resolveRun(scrub(text, root))
    }
    const timer = setTimeout(() => finish(out + `\n測試逾時（${timeoutMs / 1000}s），已終止。`), timeoutMs)
    const onData = (d) => {
      if (out.length < MAX_OUTPUT * 2) out += d.toString("utf8")
    }
    child.stdout.on("data", onData)
    child.stderr.on("data", onData)
    child.on("error", () => finish("go 工具鏈不可用，無法執行測試"))
    child.on("close", (code) => finish(out + (code === 0 ? "" : `\n（結束碼 ${code}）`)))
  })
}

export default function (pi) {
  const rootEnv = process.env.SIDEEYE_WEB_WORKSPACE || ""
  if (!pi || typeof pi.on !== "function" || rootEnv === "") return
  let root
  try {
    root = realpathSync(rootEnv)
  } catch {
    return
  }
  let running = false
  pi.on("tool_call", (event) => {
    const reason = guardDecision(root, event?.toolName, event?.input)
    return reason ? { block: true, reason } : undefined
  })
  if (typeof pi.registerTool !== "function") return
  pi.registerTool({
    name: "run_tests",
    label: "Run tests",
    description: "在工作區根目錄執行 `go test ./...`（固定指令、15 秒逾時、無網路依賴）。不接受任何參數。",
    parameters: { type: "object", properties: {}, additionalProperties: false },
    async execute() {
      if (running) return { content: [{ type: "text", text: "已有測試在執行中，請稍後再試。" }] }
      running = true
      try {
        const reason = preflight(root)
        if (reason) return { content: [{ type: "text", text: `拒絕執行測試：${reason}` }] }
        const text = await runGoTest(root, process.env, testTimeoutMs(process.env))
        return { content: [{ type: "text", text }] }
      } finally {
        running = false
      }
    },
  })
}
