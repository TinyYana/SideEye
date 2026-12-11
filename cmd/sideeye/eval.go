package main

import (
	"fmt"
	"io"
	"os"

	sideeval "github.com/TinyYana/SideEye/internal/eval"
	"github.com/TinyYana/SideEye/internal/provider"
)

// evalCmd 是 Layer 4 的離線回測入口。預設用內建 30 份黃金集與確定性回放 Provider；
// --live 才切換真實模型，門檻與報表完全相同。
func evalCmd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("eval")
	dataset := fs.String("dataset", "", "黃金集目錄；未指定時使用內建 30 份")
	format := fs.String("format", "text", "輸出格式：text 或 json")
	live := fs.Bool("live", false, "改用真實 Provider（需要可用的模型金鑰）")
	reviewEvery := fs.Int64("review-every", 0, "Stage 2 每幾步審查一次；0 使用預設")
	caseTimeout := fs.Duration("case-timeout", sideeval.DefaultCaseTimeout, "單一案例逾時")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "sideeye eval: %v\n", err)
		return 2
	}
	if *format != "text" && *format != "json" {
		fmt.Fprintf(stderr, "sideeye eval: --format 需為 text 或 json\n")
		return 2
	}
	if *caseTimeout <= 0 {
		fmt.Fprintf(stderr, "sideeye eval: --case-timeout 需為正數\n")
		return 2
	}

	var cases []sideeval.Case
	var err error
	if *dataset == "" {
		cases, err = sideeval.DefaultCases()
	} else {
		cases, err = sideeval.LoadDir(*dataset)
	}
	if err != nil {
		fmt.Fprintf(stderr, "sideeye eval: 載入黃金集：%v\n", err)
		return 2
	}

	var liveProvider provider.Provider
	if *live {
		b, err := selectBackend(stderr)
		if err != nil {
			fmt.Fprintf(stderr, "sideeye eval: --live 需要可用的推理後端：%s\n", causeText("provider", err))
			return 2
		}
		liveProvider = b.Provider
		fmt.Fprintf(stderr, "sideeye eval: 推理後端：%s\n", b.summary())
	}

	workDir, err := os.MkdirTemp("", "sideeye-eval-")
	if err != nil {
		fmt.Fprintf(stderr, "sideeye eval: eval_tempdir_error，無法建立暫存工作目錄\n") // 不回顯 os.MkdirTemp 的 PathError（含 TMPDIR）
		return 1
	}
	defer os.RemoveAll(workDir)

	report, err := sideeval.Run(cases, sideeval.Options{
		WorkDir:     workDir,
		Live:        liveProvider,
		ReviewEvery: *reviewEvery,
		CaseTimeout: *caseTimeout,
	})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye eval: %v\n", err)
		return 1
	}

	if *format == "json" {
		data, err := report.JSON()
		if err != nil {
			fmt.Fprintf(stderr, "sideeye eval: 輸出報表：%v\n", err)
			return 1
		}
		if _, err := stdout.Write(append(data, '\n')); err != nil {
			return 1
		}
	} else if err := report.WriteText(stdout); err != nil {
		return 1
	}
	if !report.Metrics.Pass {
		return 1
	}
	return 0
}
