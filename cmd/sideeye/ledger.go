package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/ledger"
)

// ledgerCmd 是專案決策帳本的唯讀查詢與安全匯出：列出、Shadow ADR、AGENTS.md 草稿。
// 不啟動 GUI 或常駐實例；匯出只建立新檔，絕不改寫任何現有檔案（含目標專案的 AGENTS.md）。
// exit 0 成功（含沒有資料），1 執行失敗，2 用法錯誤。
func ledgerCmd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("ledger")
	dbPath := fs.String("db", config.Path("sideeye.db"), "SQLite 資料庫路徑")
	cwd := fs.String("cwd", "", "專案目錄；預設為目前工作目錄")
	limit := fs.Int("limit", 0, "只取最新幾筆；0 為全部")
	format := fs.String("format", "text", "列出格式：text、json 或 markdown")
	adr := fs.String("export-adr", "", "匯出 Shadow ADR 到此目錄，或以 .md 結尾的完整檔案路徑（已存在則失敗）")
	drafts := fs.Bool("export-drafts", false, "把重複觸發的主題匯出成 AGENTS.md 草稿")
	draftsDir := fs.String("drafts-dir", "", "草稿目錄；預設為資料目錄下的 drafts")
	threshold := fs.Int("threshold", ledger.DefaultRuleThreshold, "草稿的最少獨立觸發次數")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(stdout)
			fmt.Fprintln(stdout, "用法：sideeye ledger [旗標]\n列出或匯出某個專案的決策帳本；匯出只建立新檔，不改寫 AGENTS.md。")
			fs.PrintDefaults()
			return 0
		}
		fmt.Fprintf(stderr, "sideeye ledger: %v\n", err)
		return 2
	}
	switch {
	case fs.NArg() > 0:
		fmt.Fprintf(stderr, "sideeye ledger: 不認得的參數 %q\n", fs.Arg(0))
		return 2
	case *format != "text" && *format != "json" && *format != "markdown":
		fmt.Fprintf(stderr, "sideeye ledger: --format 需為 text、json 或 markdown\n")
		return 2
	case *limit < 0:
		fmt.Fprintf(stderr, "sideeye ledger: --limit 不可為負數\n")
		return 2
	case *threshold < 1:
		fmt.Fprintf(stderr, "sideeye ledger: --threshold 需為正整數\n")
		return 2
	case *dbPath == "":
		fmt.Fprintf(stderr, "sideeye ledger: 找不到資料目錄，請用 --db 指定資料庫\n")
		return 2
	}
	cwdSet := false
	fs.Visit(func(f *flag.Flag) { cwdSet = cwdSet || f.Name == "cwd" })
	if cwdSet && strings.TrimSpace(*cwd) == "" { // 顯式傳入空白不是「預設目錄」，filepath.Abs 會把它變成目前目錄
		fmt.Fprintf(stderr, "sideeye ledger: --cwd 不可為空白\n")
		return 2
	}
	dir := *cwd
	if dir == "" {
		var err error
		if dir, err = os.Getwd(); err != nil {
			fmt.Fprintf(stderr, "sideeye ledger: 取得目前目錄：%v\n", err)
			return 2
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye ledger: --cwd：%v\n", err)
		return 2
	}

	// 唯讀查詢不替使用者建立資料庫：檔案不存在就直接說還沒有帳本。
	if _, err := os.Stat(*dbPath); errors.Is(err, os.ErrNotExist) {
		if *format == "json" && *adr == "" && !*drafts { // stdout 維持合法 JSON，說明文字放 stderr
			fmt.Fprintf(stderr, "尚無決策帳本：%s 不存在\n", *dbPath)
			fmt.Fprintln(stdout, "[]")
		} else {
			fmt.Fprintf(stdout, "尚無決策帳本：%s 不存在\n", *dbPath)
		}
		return 0
	} else if err != nil {
		fmt.Fprintf(stderr, "sideeye ledger: %v\n", err)
		return 1
	}
	// 唯讀開啟：不建表、不建 WAL、不改資料庫；匯出只新增檔案。
	led, err := ledger.OpenReadOnly(*dbPath, ledger.Options{DraftsDir: *draftsDir})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye ledger: %v\n", err)
		return 1
	}
	defer led.Close()
	ctx := context.Background()

	if *adr != "" || *drafts {
		if *adr != "" {
			res, err := led.ExportADR(ctx, dir, *adr, *limit)
			if err != nil {
				fmt.Fprintf(stderr, "sideeye ledger: 匯出 Shadow ADR：%v\n", err)
				return 1
			}
			if res.Path == "" {
				fmt.Fprintf(stdout, "沒有 %s 的決策帳本紀錄，未匯出 Shadow ADR\n", dir)
			} else {
				fmt.Fprintf(stdout, "已匯出 Shadow ADR（%d 筆）：%s\n", res.Entries, res.Path)
			}
		}
		if *drafts {
			res, err := led.ExportDrafts(ctx, dir, *draftsDir, *threshold)
			if err != nil {
				fmt.Fprintf(stderr, "sideeye ledger: 匯出 AGENTS.md 草稿：%v\n", err)
				return 1
			}
			if res.Path == "" {
				fmt.Fprintf(stdout, "沒有達到 %d 次獨立觸發的重複主題，未產生草稿\n", *threshold)
			} else {
				fmt.Fprintf(stdout, "已產生 AGENTS.md 草稿（%d 個主題）：%s\nSideEye 不會改寫 AGENTS.md，請審過後自行複貼\n", len(res.Candidates), res.Path)
			}
		}
		return 0
	}

	recs, err := led.Records(ctx, dir, *limit)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye ledger: 讀取帳本：%v\n", err)
		return 1
	}
	if err := writeLedgerList(stdout, led, *format, dir, recs); err != nil {
		fmt.Fprintf(stderr, "sideeye ledger: 輸出：%v\n", err)
		return 1
	}
	return 0
}

type ledgerJSON struct {
	ID           int64            `json:"id"`
	Time         string           `json:"time"`
	SessionID    string           `json:"session_id"`
	CWD          string           `json:"cwd"`
	TopicKey     string           `json:"topic_key"`
	Tag          string           `json:"tag"`
	Attribution  string           `json:"attribution"`
	Severity     string           `json:"severity"`
	Title        string           `json:"title"`
	Action       string           `json:"action"`
	VerifyAction string           `json:"verify_action,omitempty"`
	Evidence     []ledgerEvidence `json:"evidence"`
}

type ledgerEvidence struct {
	Ref   string `json:"ref"`
	Quote string `json:"quote"`
}

// writeLedgerList 輸出列表。標題、查證與證據先剝除密鑰與使用者目錄，讓輸出可以直接貼進 issue。
func writeLedgerList(w io.Writer, led *ledger.Ledger, format, cwd string, recs []ledger.Record) error {
	home, _ := os.UserHomeDir()
	clean := func(s string) string { return ledger.Redact(s, cwd, home) }
	switch format {
	case "markdown":
		_, err := io.WriteString(w, led.FormatADR(cwd, recs, time.Now()))
		return err
	case "json":
		out := make([]ledgerJSON, 0, len(recs))
		for _, r := range recs {
			j := ledgerJSON{ID: r.ID, Time: r.CreatedAt.UTC().Format(time.RFC3339), SessionID: clean(r.SessionID), CWD: ledger.Redact(r.CWD, "", home),
				TopicKey: clean(r.TopicKey), Tag: r.Tag, Attribution: r.Attribution, Severity: r.Severity,
				Title: clean(r.Title), Action: string(r.Action), VerifyAction: clean(r.VerifyAction), Evidence: []ledgerEvidence{}}
			for _, ev := range r.Evidence {
				j.Evidence = append(j.Evidence, ledgerEvidence{Ref: clean(ev.Ref), Quote: clean(ev.Quote)})
			}
			out = append(out, j)
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		_, err = w.Write(append(data, '\n'))
		return err
	}
	if len(recs) == 0 {
		_, err := fmt.Fprintf(w, "沒有 %s 的決策帳本紀錄\n", cwd)
		return err
	}
	for _, r := range recs {
		if _, err := fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.CreatedAt.UTC().Format("2006-01-02 15:04"),
			r.Action, r.Tag, clean(oneLineText(r.TopicKey)), clean(oneLineText(r.Title))); err != nil {
			return err
		}
	}
	return nil
}

func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }
