package main

import (
	"fmt"
	"io"

	"github.com/TinyYana/SideEye/internal/setup"
)

// runSetup 只在使用者主動執行時寫入 adapter 設定，且全部為非破壞式冪等合併。
func runSetup(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("setup")
	remove := fs.Bool("remove", false, "移除 SideEye 的 hooks 與擴充檔")
	codexHome := fs.String("codex-home", setup.CodexHome(), "Codex 設定目錄（預設 CODEX_HOME 或 ~/.codex）")
	claudeHome := fs.String("claude-home", setup.ClaudeHome(), "Claude Code 設定目錄（預設 CLAUDE_CONFIG_DIR 或 ~/.claude）")
	ompHome := fs.String("omp-home", setup.OMPHome(), "OMP 設定目錄（預設 OMP_HOME 或 ~/.omp）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	opts := setup.Options{Executable: setup.ResolveHookExecutable()}
	hooks, err := setup.SideEyeCodexHooks(*codexHome, *remove, opts)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye setup: %v\n", err)
		return 1
	}
	claudeSettings, err := setup.SideEyeClaudeHooks(*claudeHome, *remove, opts)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye setup: %v\n", err)
		return 1
	}
	omp, err := setup.SideEyeOMPExtension(*ompHome, *remove, opts)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye setup: %v\n", err)
		return 1
	}
	state := func(r setup.Result) string {
		if r.Changed {
			return "已更新"
		}
		return "已是最新"
	}
	if *remove {
		fmt.Fprintf(stdout, "Codex hooks：%s（%s）\n", state(hooks), hooks.Path)
		fmt.Fprintf(stdout, "Claude Code hooks：%s（%s）\n", state(claudeSettings), claudeSettings.Path)
		fmt.Fprintf(stdout, "OMP 擴充：%s（%s）\n", state(omp), omp.Path)
		return 0
	}
	fmt.Fprintf(stdout, "Codex hooks：%s（%s）\n", state(hooks), hooks.Path)
	fmt.Fprintf(stdout, "Claude Code hooks：%s（%s），新工作階段生效。\n", state(claudeSettings), claudeSettings.Path)
	fmt.Fprintf(stdout, "OMP 擴充：%s（%s），重新啟動 omp 後生效。\n", state(omp), omp.Path)
	fmt.Fprintf(stdout, "hook 命令指向：%s\n", hookTarget(opts))
	fmt.Fprintln(stdout, setupBackendLine(stderr))
	if hooks.Changed {
		fmt.Fprintln(stdout, "Codex hook 命令有更新：進 Codex 輸入 /hooks 重新信任，之前信任過的也要，沒信任之前 Codex 不會執行。")
	} else {
		fmt.Fprintln(stdout, "進 Codex 輸入 /hooks，確認 SideEye 的 hook 已信任，沒信任之前 Codex 不會執行。")
	}
	fmt.Fprintln(stdout, "掛好後執行 sideeye 啟動桌寵，再跑 sideeye doctor 一秒確認連線。")
	return 0
}

// hookTarget 是 setup 寫進 hook 的執行檔位置；解析不到絕對路徑時退回裸命令，並說明後果。
func hookTarget(opts setup.Options) string {
	if opts.Executable == "" {
		return "裸命令 sideeye（解析不到自己的絕對路徑，agent 的 PATH 找不到 sideeye 時 hook 會靜默失效）"
	}
	return opts.Executable
}
