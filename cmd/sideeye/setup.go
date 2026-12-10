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
	hooks, err := setup.SideEyeCodexHooks(*codexHome, *remove)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye setup: %v\n", err)
		return 1
	}
	claudeSettings, err := setup.SideEyeClaudeHooks(*claudeHome, *remove)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye setup: %v\n", err)
		return 1
	}
	omp, err := setup.SideEyeOMPExtension(*ompHome, *remove)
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
	fmt.Fprintln(stdout, "請在 Codex 內執行 /hooks 檢視並授權信任新增的 hook；未授權前 hook 不會生效。")
	fmt.Fprintf(stdout, "Claude Code hooks：%s（%s），新工作階段生效；可在 Claude Code 內用 /hooks 檢視。\n", state(claudeSettings), claudeSettings.Path)
	fmt.Fprintf(stdout, "OMP 擴充：%s（%s），重新啟動 omp 後生效。\n", state(omp), omp.Path)
	fmt.Fprintln(stdout, setupBackendLine(stderr))
	return 0
}
