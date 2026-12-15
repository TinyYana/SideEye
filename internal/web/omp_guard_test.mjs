// 以 node 直接驗證 web guard 擴充的政策函式與 run_tests 工具（由 omp_guard_test.go 啟動）。
import assert from "node:assert/strict"
import { mkdtempSync, mkdirSync, writeFileSync, symlinkSync, realpathSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import guard, { checkPath, guardDecision, preflight, checkGoSource, testEnv, bubblewrapArgs } from "./omp_guard.js"

const base = realpathSync(mkdtempSync(join(tmpdir(), "guard-")))
const root = join(base, "ws")
const outside = join(base, "outside")
mkdirSync(root)
mkdirSync(outside)
writeFileSync(join(outside, "secret.txt"), "secret")
writeFileSync(join(root, "go.mod"), "module sandbox/x\n\ngo 1.21\n")
writeFileSync(join(root, "a.go"), 'package x\n\nfunc One() int { return 1 }\n')
writeFileSync(join(root, "a_test.go"), 'package x\n\nimport "testing"\n\nfunc TestOne(t *testing.T) {\n\tif One() != 1 {\n\t\tt.Fatal("no")\n\t}\n}\n')
symlinkSync(outside, join(root, "link"))

// 路徑政策
assert.equal(checkPath(root, "a.go"), null)
assert.equal(checkPath(root, join(root, "a.go")), null)
assert.match(checkPath(root, "../outside/secret.txt"), /穿越/)
assert.match(checkPath(root, "/etc/hosts"), /不在工作區/)
assert.match(checkPath(root, "/proc/self/environ"), /不在工作區/)
assert.match(checkPath(root, "link/secret.txt"), /符號連結/)
assert.match(checkPath(root, "link/new.txt", { write: true }), /符號連結/)
assert.match(checkPath(root, "https://example.com/x"), /URL/)
assert.match(checkPath(root, "skill://foo"), /URL/)
assert.match(checkPath(root, "~/.ssh/id_rsa"), /家目錄/)
assert.match(checkPath(root, ".omp/config.yml", { write: true }), /隱藏/)
assert.match(checkPath(root, "evil.s", { write: true }), /原生碼/)
assert.equal(checkPath(root, "sub/new.go", { write: true }), null)
assert.equal(checkPath(root, "**/*.go", { pattern: true }), null)
assert.match(checkPath(root, "../**/*.go", { pattern: true }), /穿越/)
assert.match(checkPath(root, "", {}), /不可為空/)

// 工具白名單與參數
assert.match(guardDecision(root, "bash", { command: "ls" }), /不可用/)
assert.match(guardDecision(root, "report_issue", {}), /不可用/)
assert.match(guardDecision(root, "task", {}), /不可用/)
assert.equal(guardDecision(root, "run_tests", {}), null)
assert.equal(guardDecision(root, "read", { path: "a.go" }), null)
assert.match(guardDecision(root, "read", { path: "/etc/passwd" }), /不在工作區/)
assert.match(guardDecision(root, "write", { path: "../x", content: "" }), /穿越/)
assert.match(guardDecision(root, "edit", { path: ".git/config", old_string: "a", new_string: "b" }), /隱藏/)
assert.equal(guardDecision(root, "grep", { pattern: "func" }), null)
assert.equal(guardDecision(root, "glob", {}), null)

// go 原始碼審查
assert.equal(checkGoSource('package x\nimport "testing"\n', "sandbox/x"), null)
assert.equal(checkGoSource('package x\nimport (\n\t"fmt"\n\t"sandbox/x/inner"\n)\n', "sandbox/x"), null)
assert.match(checkGoSource('package x\nimport "os"\n', "sandbox/x"), /os/)
assert.match(checkGoSource('package x\nimport (\n\t"fmt"\n\t"os/exec"\n)\n', "sandbox/x"), /os\/exec/)
assert.match(checkGoSource('package x\nimport "net/http"\n', "sandbox/x"), /net\/http/)
assert.match(checkGoSource('package x\nimport _ "unsafe"\n', "sandbox/x"), /unsafe/)
assert.match(checkGoSource('package x\nimport x "syscall"\n', "sandbox/x"), /syscall/)
assert.match(checkGoSource('package x\n//go:linkname a b\n', "sandbox/x"), /linkname/)
assert.match(checkGoSource('package x\nimport "C"\n', "sandbox/x"), /不允許匯入 C/)

assert.match(checkGoSource('package p; import `os`', "sandbox/x"), /os/)
assert.match(checkGoSource('package p; import /* ) */ ( . `net` )', "sandbox/x"), /net/)
assert.match(checkGoSource('package p; import ( /* ) */ _ "unsafe" )', "sandbox/x"), /unsafe/)
assert.equal(checkGoSource('package p; import ( /* ) */ _ `fmt` )', "sandbox/x"), null)
for (const name of ["grep", "glob"]) {
  for (const key of ["pattern", "glob", "include", "file_path", "dir", "cwd"]) {
    for (const raw of ["../escape", "/etc/hosts", "~/x", "a\0b", ["**", "../x"]]) {
      assert.ok(guardDecision(root, name, { [key]: raw }))
    }
  }
}

// preflight：含符號連結一律拒絕
assert.match(preflight(root), /符號連結/)
rmSync(join(root, "link"))
assert.equal(preflight(root), null)
writeFileSync(join(root, "go.mod"), "module sandbox/x\n\ngo 1.21\n\nreplace foo => ../outside\n")
assert.match(preflight(root), /go.mod/)
writeFileSync(join(root, "go.mod"), "module sandbox/x\n\ngo 1.21\n")
writeFileSync(join(root, "evil.s"), "TEXT ·f(SB),0,$0\n")
assert.match(preflight(root), /檔案類型/)
rmSync(join(root, "evil.s"))
writeFileSync(join(root, "bad_test.go"), 'package x\nimport "os"\nvar _ = os.Args\n')
assert.match(preflight(root), /os/)
rmSync(join(root, "bad_test.go"))

const quota = join(base, "quota")
mkdirSync(quota)
const full = "x".repeat(256 * 1024)
const write = (path, content) => guardDecision(quota, "write", { path, content })
const edit = (path, old_string, new_string) => guardDecision(quota, "edit", { path, old_string, new_string })
assert.equal(write("a", full), null)
assert.match(write("a", full + "字"), /過大/)
for (let i = 0; i < 8; i++) writeFileSync(join(quota, String(i)), full)
assert.match(write("a", "x"), /總容量/)
assert.equal(write("0", full), null)
assert.match(edit("0", "x", "xx"), /過大/)
writeFileSync(join(quota, "0"), "x")
writeFileSync(join(quota, "a"), full.slice(1))
assert.match(edit("0", "x", "xx"), /總容量/)
for (let i = 9; i < 300; i++) writeFileSync(join(quota, String(i)), "")
assert.match(write("extra", ""), /過多/)
assert.equal(write("0", ""), null)

const argv = bubblewrapArgs(root, { SIDEEYE_WEB_GOCACHE: join(base, "cache") })
for (const arg of ["--unshare-all", "--new-session", "--die-with-parent", "--clearenv", "/gocache", "/workspace", "-mod=readonly"]) assert.ok(argv.includes(arg))
assert.ok(!argv.includes("--share-net") && !argv.includes("/etc") && !argv.includes("/var"))
assert.deepEqual(argv.filter(a => a === "--bind"), ["--bind", "--bind"])

// 環境從零組起：沒有宿主變數、沒有網路代理
process.env.OPENAI_API_KEY = "must-not-leak"
process.env.LLM_API_KEY = "must-not-leak"
const env = testEnv(process.env)
assert.equal(env.GOPROXY, "off")
assert.equal(env.CGO_ENABLED, "0")
assert.ok(!Object.values(env).some((v) => String(v).includes("must-not-leak")))
assert.ok(!("OPENAI_API_KEY" in env) && !("LLM_API_KEY" in env))

// 擴充註冊：tool_call 守衛與 run_tests 實際執行
process.env.SIDEEYE_WEB_WORKSPACE = root
// 由 Go 測試先預熱的快取：2 核 CI 上空白 GOCACHE 從零編譯標準庫會撞到 15s 硬上限。
process.env.SIDEEYE_WEB_GOCACHE = process.env.GUARD_TEST_GOCACHE || join(base, "gocache")
process.env.SIDEEYE_WEB_GOPATH = join(base, "gopath")
process.env.SIDEEYE_WEB_TEST_HOME = base
process.env.SIDEEYE_WEB_GO_BIN = process.env.GUARD_TEST_GO || "go"
process.env.SIDEEYE_WEB_GO_PATH = process.env.GUARD_TEST_GO_PATH || "/usr/local/go/bin:/usr/bin:/bin"
const handlers = {}
const tools = {}
guard({ on: (n, h) => (handlers[n] = h), registerTool: (t) => (tools[t.name] = t) })
assert.deepEqual(handlers.tool_call({ toolName: "bash", input: {} }), { block: true, reason: "工具 bash 在此沙盒不可用" })
assert.equal(handlers.tool_call({ toolName: "read", input: { path: "a.go" } }), undefined)
assert.equal(handlers.tool_call({ toolName: "read", input: { path: "/etc/passwd" } }).block, true)
assert.deepEqual(tools.run_tests.parameters.properties, {})
const writing = { toolName: "write", toolCallId: "w", input: { path: "a", content: "new" } }
assert.equal(handlers.tool_call(writing), undefined)
assert.equal(handlers.tool_call({ ...writing, toolCallId: "w2" }).block, true)
assert.equal(handlers.tool_call({ toolName: "run_tests" }).block, true)
handlers.tool_result(writing)
assert.equal(handlers.tool_call({ toolName: "run_tests" }), undefined)

process.env.SIDEEYE_WEB_REQUIRE_BWRAP = "true"
delete process.env.SIDEEYE_WEB_BWRAP_BIN
assert.match((await tools.run_tests.execute()).content[0].text, /拒絕.*bwrap/)
delete process.env.SIDEEYE_WEB_REQUIRE_BWRAP
process.env.SIDEEYE_WEB_SELF_BIN = join(base, "missing")
assert.match((await tools.run_tests.execute()).content[0].text, /拒絕.*驗證/)
delete process.env.SIDEEYE_WEB_SELF_BIN

const pass = await tools.run_tests.execute()
assert.match(pass.content[0].text, /^ok\s/)
assert.ok(!pass.content[0].text.includes(root), "輸出不得含絕對路徑")

// 測試檔案內容不合規：拒絕執行
writeFileSync(join(root, "bad_test.go"), 'package x\nimport "os/exec"\nvar _ = exec.Command\n')
const refused = await tools.run_tests.execute()
assert.match(refused.content[0].text, /拒絕執行測試/)
rmSync(join(root, "bad_test.go"))

// 無窮迴圈測試：被硬性逾時終止，且 run_tests 之後仍可再用
writeFileSync(join(root, "loop_test.go"), 'package x\nimport "testing"\nfunc TestLoop(t *testing.T) { for {} }\n')
process.env.SIDEEYE_WEB_TEST_TIMEOUT_MS = "2500"
const t0 = Date.now()
const timedOut = await tools.run_tests.execute()
assert.ok(Date.now() - t0 < 9000, "逾時必須生效")
assert.match(timedOut.content[0].text, /逾時|timed out|panic/)
rmSync(join(root, "loop_test.go"))
delete process.env.SIDEEYE_WEB_TEST_TIMEOUT_MS
const again = await tools.run_tests.execute()
assert.match(again.content[0].text, /^ok\s/)

rmSync(base, { recursive: true, force: true })
console.log("guard ok")
