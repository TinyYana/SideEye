package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/setup"
)

const (
	doctorHealthTimeout = 400 * time.Millisecond
	doctorPingTimeout   = 500 * time.Millisecond
	doctorProbeTimeout  = 45 * time.Second
)

// selectProbe 是 --llm 探測的測試縫：測試換成假模型，不呼叫真實後端。
var selectProbe = func(p provider.Provider) provider.Provider { return p }

// doctor 在一秒內回答四件事：桌寵活著嗎、三家 agent 的 hooks 掛好了嗎、用哪個模型後端、
// 桌寵看不看得到連線。只讀、不呼叫模型（--llm 除外）、不印任何金鑰或 token。
// 全部正常回傳 0，有任何一項需要處理回傳 1。
func doctor(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor")
	ping := fs.Bool("ping", true, "常駐桌寵活著時，請它在右下角冒出一則確認氣泡；--ping=false 跳過")
	probe := fs.Bool("llm", false, "實際呼叫一次模型後端並量測回應秒數（會耗少量額度）")
	codexHome := fs.String("codex-home", setup.CodexHome(), "Codex 設定目錄")
	claudeHome := fs.String("claude-home", setup.ClaudeHome(), "Claude Code 設定目錄")
	ompHome := fs.String("omp-home", setup.OMPHome(), "OMP 設定目錄")
	if err := fs.Parse(args); err != nil {
		// 不回顯原始 err：旗標值可能是貼錯位置的路徑或設定值。
		fmt.Fprintln(stderr, "sideeye doctor: doctor_flag_error，參數無法解析。可用參數：--ping、--llm、--codex-home、--claude-home、--omp-home")
		return 2
	}
	explicitPing := false
	fs.Visit(func(f *flag.Flag) { explicitPing = explicitPing || f.Name == "ping" })

	d := &doctorRun{w: stdout, stderr: stderr}
	fmt.Fprintf(stdout, "SideEye %s 自檢\n\n", version)
	rt, state := d.resident()
	d.hooks(*codexHome, *claudeHome, *ompHome)
	d.backend(*probe)
	if *ping {
		d.ping(rt, state, explicitPing)
	}
	if d.problems > 0 {
		fmt.Fprintf(stdout, "\n有 %d 項需要處理，照上面的指示做完再跑一次 sideeye doctor。\n", d.problems)
		return 1
	}
	fmt.Fprintln(stdout, "\n全部正常。")
	return 0
}

type doctorRun struct {
	w, stderr io.Writer
	problems  int
}

// bad 記一項需要處理的問題。
func (d *doctorRun) bad(format string, a ...any) {
	d.problems++
	fmt.Fprintf(d.w, "   需要處理：%s\n", fmt.Sprintf(format, a...))
}

func (d *doctorRun) say(format string, a ...any) { fmt.Fprintf(d.w, format+"\n", a...) }

// 常駐桌寵的狀態。
type residentState int

const (
	residentDown residentState = iota // 沒在跑，或 runtime.json 已是殘留
	residentOld                       // 在跑，但是舊版，不認得自檢端點
	residentUp
)

// resident 檢查常駐桌寵：runtime.json 在不在、本機健康端點回不回。
func (d *doctorRun) resident() (protocol.Runtime, residentState) {
	d.say("1. 常駐桌寵")
	path := config.RuntimePath()
	rt, err := protocol.LoadRuntime(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		d.bad("沒有在執行。在終端機執行 sideeye 就會啟動，桌寵出現在螢幕右下角。")
		return rt, residentDown
	case err != nil:
		d.bad("%s：runtime.json 無法使用。關掉殘留的 sideeye 後重新執行 sideeye。", fileDiag("runtime", err))
		return rt, residentDown
	}
	code, err := localCall(rt, http.MethodGet, protocol.HealthPath, nil, doctorHealthTimeout)
	switch {
	case err != nil:
		d.bad("runtime.json 在，但連不上 PID %d（%s）。多半是上次沒正常結束，重新執行 sideeye 會自動接手。", rt.PID, callDiag("health", err))
		return rt, residentDown
	case code == http.StatusNotFound:
		d.bad("PID %d 還在跑，但是舊版，不認得這個自檢。關掉它，用新版重新執行 sideeye。", rt.PID)
		return rt, residentOld
	case code != http.StatusOK:
		d.bad("PID %d 回應異常（HTTP %d）。關掉它之後重新執行 sideeye。", rt.PID, code)
		return rt, residentDown
	}
	d.say("   正在執行，PID %d，監聽 %s。", rt.PID, rt.Addr)
	return rt, residentUp
}

// hooks 檢查 Codex、Claude Code 與 OMP：掛了沒有，hook 指向的 sideeye 執行檔還在不在。
func (d *doctorRun) hooks(codexHome, claudeHome, ompHome string) {
	d.say("2. Agent hooks")
	mounted := 0
	for _, a := range []struct {
		name, file string
		required   setup.HookContract
	}{
		{"Codex", filepath.Join(codexHome, "hooks.json"), setup.CodexHookContract()},
		{"Claude Code", filepath.Join(claudeHome, "settings.json"), setup.ClaudeHookContract()},
	} {
		if d.hookFile(a.name, a.file, a.required) {
			mounted++
		}
	}
	ext := setup.OMPExtensionPath(ompHome)
	if data, err := os.ReadFile(ext); err == nil && bytes.HasPrefix(data, []byte(setup.OMPMarker)) {
		mounted++
		d.say("   OMP：擴充已安裝（%s），直接連本機桌寵，不經 sideeye 命令。", tilde(ext))
	} else {
		d.say("   OMP：沒有安裝。用 OMP 才需要。")
	}
	if mounted == 0 {
		d.bad("三家都沒掛。執行 sideeye setup。")
	}
}

// hookFile 回傳該 agent 是否有掛 SideEye；掛了就逐一核對必要事件、每筆命令能不能解析、
// 實際傳給 emit 的事件名是不是對應的那個，以及指向的執行檔。
func (d *doctorRun) hookFile(name, file string, want setup.HookContract) bool {
	byEvent, err := setup.InstalledHooks(file)
	if err != nil {
		d.bad("%s：%s，設定檔無法使用。檢查該 agent 的設定檔權限與 JSON 格式，或重新執行 sideeye setup。", name, fileDiag("hook", err))
		return false
	}
	if len(byEvent) == 0 {
		d.say("   %s：沒有掛。用 %s 才需要。", name, name)
		return false
	}
	var missing, names []string
	seen := map[string]bool{}
	healthy := true
	for _, ev := range want.Events {
		names = append(names, ev.Name)
		good := 0
		for _, c := range byEvent[ev.Name] {
			h, err := setup.ParseHook(c)
			if errors.Is(err, setup.ErrHookSyntax) {
				d.bad("%s 的 %s hook 命令無法解析（引號沒有閉合，或含未引用的換行、分號、管線、& 等會讓 shell 多執行別條命令的字元）。重新執行 sideeye setup 修復。", name, ev.Name)
				healthy = false
				continue
			}
			if err != nil {
				d.bad("%s 的 %s hook 命令結構不對：應該恰為 emit --source %s --event %s，不能有多餘參數、放錯位置的旗標或 -- 之後的旗標。重新執行 sideeye setup 修復。", name, ev.Name, want.Source, ev.Emit)
				healthy = false
				continue
			}
			if h.Source != want.Source || h.Event != ev.Emit {
				// 不回顯設定檔裡實際的 source、event：那是檔案內容，可能被改成任何字串。
				d.bad("%s 的 %s hook 的來源或事件與預期不符（hook_args_mismatch），應該是 emit --source %s --event %s。重新執行 sideeye setup 修復。", name, ev.Name, want.Source, ev.Emit)
				healthy = false
				continue
			}
			exe := h.Exe
			good++
			if !seen[exe] {
				seen[exe] = true
				// 執行檔通過驗證才顯示路徑；失敗只報固定診斷，不回顯設定檔裡的路徑。
				if d.checkExecutable(name, exe) {
					d.say("   %s：hook 指向 %s。", name, tilde(exe))
				}
			}
		}
		if good == 0 {
			missing = append(missing, ev.Name)
		}
	}
	if len(missing) > 0 {
		d.bad("%s 少了 %s 的 hook。重新執行 sideeye setup 補齊。", name, strings.Join(missing, "、"))
		healthy = false
	}
	if healthy {
		d.say("   %s：%s 都已掛上。", name, strings.Join(names, "、"))
	}
	if name == "Codex" {
		d.say("   Codex 在新增或改過 hook 後要信任才會執行：進 Codex 輸入 /hooks，確認 SideEye 那幾筆已信任。")
	}
	return true
}

// checkExecutable 確認 hook 指向的 sideeye 真的存在而且可執行，通過才回傳 true。
func (d *doctorRun) checkExecutable(agent, exe string) bool {
	if exe == "sideeye" {
		if p, err := lookPath("sideeye"); err == nil {
			again := "重新執行 sideeye setup 改成絕對路徑，新工作階段生效。"
			if agent == "Codex" {
				again = "重新執行 sideeye setup 改成絕對路徑，再到 Codex 輸入 /hooks 重新信任。"
			}
			d.bad("%s 的 hook 還是裸命令 sideeye。目前 PATH 找得到（%s），但桌面 App 啟動的 agent 常常 PATH 不同，會靜默失效。%s", agent, tilde(p), again)
		} else {
			d.bad("%s 的 hook 是裸命令 sideeye，而且 PATH 上找不到。重新執行 sideeye setup。", agent)
		}
		return false
	}
	info, err := os.Stat(exe)
	switch {
	case err != nil:
		d.bad("%s 的 hook 指向的執行檔找不到（executable_missing）。重新執行 sideeye setup 指到現在的位置。", agent)
	case !info.Mode().IsRegular():
		d.bad("%s 的 hook 指向的不是一般檔案（executable_not_regular）。重新執行 sideeye setup。", agent)
	case runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0:
		d.bad("%s 的 hook 指向的檔案沒有執行權限（executable_not_executable）。chmod +x 或重新安裝後再執行 sideeye setup。", agent)
	default:
		return true
	}
	return false
}

// backend 回報實際會用的模型後端，不印金鑰；probe 為 true 時實際呼叫一次並量測秒數。
func (d *doctorRun) backend(probe bool) {
	d.say("3. 模型後端")
	b, err := selectBackend(d.stderr)
	switch {
	case errors.Is(err, provider.ErrNoBackend):
		d.bad("沒有可用的後端。先登入本機 omp、claude 或 codex 其中一個，或在 ~/.sideeye/env 寫入 LLM_API_KEY。")
		return
	case err != nil:
		d.bad("後端設定不可用：%s", causeText("provider", err))
		return
	}
	d.say("   %s。", b.summary())
	if !probe {
		d.say("   想確認它夠不夠快：sideeye doctor --llm。")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), doctorProbeTimeout)
	defer cancel()
	start := time.Now()
	_, err = selectProbe(b.Provider).Complete(ctx, provider.Request{
		System: "你是連線測試。只輸出 {\"ok\":true}。", User: "ping", Effort: provider.EffortLow, JSON: true, MaxTokens: 16,
	})
	took := time.Since(start).Round(100 * time.Millisecond)
	switch {
	case err != nil:
		d.bad("實際呼叫失敗（%s）：%s", took, causeText("provider", err))
	case took > pipeline.DefaultStage1Timeout/2:
		d.bad("呼叫成功，但一個極短的請求就花了 %s。審查要處理的內容大得多，容易逾時（提問階段上限 %s，增量審查上限 %s）。換較快的模型或後端。", took, pipeline.DefaultStage1Timeout, pipeline.DefaultStage2Timeout)
	default:
		d.say("   實際呼叫成功，極短請求 %s 回應（提問階段上限 %s，增量審查上限 %s）。", took, pipeline.DefaultStage1Timeout, pipeline.DefaultStage2Timeout)
	}
}

// ping 請常駐桌寵冒出確認便箋。便箋走本機 IPC，不經審查管線，不耗 token。
func (d *doctorRun) ping(rt protocol.Runtime, state residentState, explicit bool) {
	d.say("4. 桌寵反應")
	if state != residentUp {
		if state == residentOld {
			d.say("   舊版桌寵不會回應確認，換成新版後再跑。")
		} else if explicit {
			d.say("   桌寵沒有在執行，沒辦法請它說話。先在終端機執行 sideeye，再跑 sideeye doctor --ping。")
		} else {
			d.say("   桌寵沒有在執行，略過。")
		}
		return
	}
	code, err := localCall(rt, http.MethodPost, protocol.NotifyTestPath, nil, doctorPingTimeout)
	switch {
	case err != nil:
		d.bad("送不到桌寵（%s）。", callDiag("notify", err))
	case code != http.StatusNoContent:
		d.bad("桌寵回應異常（HTTP %d）。這個版本的 sideeye 可能比執行中的舊，關掉桌寵後重新執行 sideeye。", code)
	default:
		d.say("   已請桌寵側目一下並說「%s」，請看螢幕右下角。沒看到的話，桌寵可能被其他視窗蓋住或跑在別的螢幕。", noticePing)
	}
}

// tilde 把家目錄換成 ~，輸出短一點。
func tilde(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// 診斷碼只用固定字串，不回顯原始 err：PathError、SIDEEYE_HOME 與各 agent 的設定目錄都可能夾帶使用者填的路徑，
// 解析錯誤也可能夾帶檔案內容。

// fileDiag 把讀檔或解析錯誤轉成 <kind>_read_error（開檔、stat 失敗）或 <kind>_invalid（權限、格式不合法）。
func fileDiag(kind string, err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return kind + "_read_error"
	}
	return kind + "_invalid"
}

// callDiag 把本機 HTTP 呼叫錯誤轉成 <kind>_timeout 或 <kind>_unreachable。
func callDiag(kind string, err error) string {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return kind + "_timeout"
	}
	return kind + "_unreachable"
}
