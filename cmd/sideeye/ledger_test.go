package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
)

func runLedger(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"ledger"}, args...), strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

// seedLedger 在暫存目錄建立有資料的帳本：proj 有兩個 session 重複同一主題，other 是另一個專案。
func seedLedger(t *testing.T) (db, proj string) {
	t.Helper()
	dir := t.TempDir()
	db, proj = filepath.Join(dir, "sideeye.db"), filepath.Join(dir, "proj")
	led, err := ledger.Open(db, ledger.Options{NotesDir: filepath.Join(dir, "kb"), CandidatesDir: filepath.Join(dir, "reg")})
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()
	add := func(cwd, session, topic, quote string, act ledger.Action) {
		sig := observer.Stage2{Status: observer.StatusSignal, Tag: observer.TagHeadsUp, Attribution: observer.AttrMainAgent,
			Severity: "medium", Mood: "alert", TopicKey: topic, HookLine: "x", Title: "跳過測試 " + topic, ExplainMD: "e",
			VerifyAction: "go test ./...", Evidence: []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "evidence " + quote}}}
		if _, err := led.Apply(context.Background(), ledger.Card{SessionID: session, CWD: cwd, Signal: sig}, act); err != nil {
			t.Fatal(err)
		}
	}
	add(proj, "s1", "skip-tests", "q1", ledger.Archive)
	add(proj, "s2", "skip-tests", "q2", ledger.KnewThis)
	add(proj, "s1", "once", "q3", ledger.Dismiss)
	add(filepath.Join(dir, "other"), "s3", "other-topic", "q4", ledger.Archive)
	return db, proj
}

func TestLedgerCommandListFormats(t *testing.T) {
	db, proj := seedLedger(t)
	code, out, errs := runLedger(t, "--db", db, "--cwd", proj)
	if code != 0 || errs != "" || strings.Count(out, "\n") != 3 || strings.Contains(out, "other-topic") || !strings.Contains(out, "skip-tests") {
		t.Fatalf("text：exit=%d out=%q err=%q", code, out, errs)
	}
	code, out, _ = runLedger(t, "--db", db, "--cwd", proj, "--format", "json", "--limit", "2")
	var rows []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 || rows[1]["topic_key"] != "once" {
		t.Fatalf("json：exit=%d out=%q", code, out)
	}
	code, out, _ = runLedger(t, "--db", db, "--cwd", proj, "--format", "markdown")
	if code != 0 || !strings.Contains(out, "kind: shadow_adr") || !strings.Contains(out, "go test ./...") || strings.Contains(out, "other-topic") {
		t.Fatalf("markdown：exit=%d out=%q", code, out)
	}
}

func TestLedgerCommandDefaultsToWorkingDirectory(t *testing.T) {
	db, proj := seedLedger(t)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	code, out, _ := runLedger(t, "--db", db)
	if code != 0 || !strings.Contains(out, "skip-tests") {
		t.Fatalf("exit=%d out=%q", code, out)
	}
}

func TestLedgerCommandExportsADRAndDrafts(t *testing.T) {
	db, proj := seedLedger(t)
	out := t.TempDir()
	agents := filepath.Join(out, "AGENTS.md")
	if err := os.WriteFile(agents, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, errs := runLedger(t, "--db", db, "--cwd", proj, "--export-adr", filepath.Join(out, "adr"), "--export-drafts", "--drafts-dir", filepath.Join(out, "drafts"))
	if code != 0 || errs != "" || !strings.Contains(stdout, "3 筆") || !strings.Contains(stdout, "1 個主題") {
		t.Fatalf("exit=%d out=%q err=%q", code, stdout, errs)
	}
	adrs, _ := filepath.Glob(filepath.Join(out, "adr", "adr-*-proj.md"))
	drafts, _ := filepath.Glob(filepath.Join(out, "drafts", "agents-draft-*-proj.md"))
	if len(adrs) != 1 || len(drafts) != 1 {
		t.Fatalf("檔案：%v %v", adrs, drafts)
	}
	if b, _ := os.ReadFile(drafts[0]); !strings.Contains(string(b), "觸發 2 次") || strings.Contains(string(b), "once") {
		t.Fatalf("草稿內容：%s", b)
	}
	if b, _ := os.ReadFile(agents); string(b) != "keep" {
		t.Fatal("不得改動 AGENTS.md")
	}
	// 指定 .md 路徑：第二次明確失敗 exit 1，不覆寫。
	target := filepath.Join(out, "decisions.md")
	if code, _, _ := runLedger(t, "--db", db, "--cwd", proj, "--export-adr", target); code != 0 {
		t.Fatalf("第一次匯出 exit=%d", code)
	}
	if code, _, errs := runLedger(t, "--db", db, "--cwd", proj, "--export-adr", target); code != 1 || !strings.Contains(errs, "已存在") {
		t.Fatalf("第二次應失敗：exit=%d err=%q", code, errs)
	}
}

func TestLedgerCommandThresholdAndEmptyCases(t *testing.T) {
	db, proj := seedLedger(t)
	drafts := filepath.Join(t.TempDir(), "drafts")
	code, out, _ := runLedger(t, "--db", db, "--cwd", proj, "--export-drafts", "--drafts-dir", drafts, "--threshold", "3")
	if code != 0 || !strings.Contains(out, "未產生草稿") {
		t.Fatalf("exit=%d out=%q", code, out)
	}
	if _, err := os.Stat(drafts); !os.IsNotExist(err) {
		t.Fatal("沒有達標主題不該建立目錄")
	}
	stranger := filepath.Join(filepath.Dir(proj), "nothing")
	if code, out, _ = runLedger(t, "--db", db, "--cwd", stranger); code != 0 || !strings.Contains(out, "沒有") {
		t.Fatalf("無紀錄：exit=%d out=%q", code, out)
	}
	if code, out, _ = runLedger(t, "--db", db, "--cwd", stranger, "--export-adr", t.TempDir()); code != 0 || !strings.Contains(out, "未匯出") {
		t.Fatalf("無紀錄匯出：exit=%d out=%q", code, out)
	}
	if code, out, _ = runLedger(t, "--db", db, "--cwd", stranger, "--format", "json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("無紀錄 json：exit=%d out=%q", code, out)
	}
}

func TestLedgerCommandMissingDBIsNotCreated(t *testing.T) {
	db := filepath.Join(t.TempDir(), "data", "sideeye.db")
	code, out, _ := runLedger(t, "--db", db)
	if code != 0 || !strings.Contains(out, "尚無決策帳本") {
		t.Fatalf("exit=%d out=%q", code, out)
	}
	if _, err := os.Stat(filepath.Dir(db)); !os.IsNotExist(err) {
		t.Fatal("唯讀查詢不該建立資料目錄")
	}
}

func TestLedgerCommandUsageErrorsAndHelp(t *testing.T) {
	db, proj := seedLedger(t)
	for _, args := range [][]string{
		{"--db", db, "--format", "xml"}, {"--db", db, "--limit", "-1"}, {"--db", db, "--threshold", "0"},
		{"--db", db, "--nope"}, {"--db", db, "extra"},
	} {
		if code, _, errs := runLedger(t, args...); code != 2 || !strings.Contains(errs, "sideeye ledger:") {
			t.Errorf("%v：exit=%d err=%q", args, code, errs)
		}
	}
	// 損毀的資料庫是執行失敗，不是用法錯誤。
	bad := filepath.Join(t.TempDir(), "bad.db")
	os.WriteFile(bad, []byte("not sqlite"), 0o600)
	if code, _, errs := runLedger(t, "--db", bad, "--cwd", proj); code != 1 || errs == "" {
		t.Errorf("損毀資料庫：exit=%d err=%q", code, errs)
	}
	code, out, _ := runLedger(t, "--help")
	for _, want := range []string{"用法：sideeye ledger", "-export-adr", "-export-drafts", "-threshold", "-cwd"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("--help 缺少 %q（exit=%d）：%s", want, code, out)
		}
	}
}

func TestLedgerCommandKeepsSecretsOutOfOutput(t *testing.T) {
	db, proj := seedLedger(t)
	led, _ := ledger.Open(db, ledger.Options{})
	defer led.Close()
	sig := observer.Stage2{Status: observer.StatusSignal, Tag: observer.TagHeadsUp, Attribution: observer.AttrUser, Severity: "low", Mood: "alert",
		TopicKey: "leak", HookLine: "x", Title: "token=ghp_abcdefghijklmnopqrstuvwxyz1234", ExplainMD: "e",
		Evidence: []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "r", Quote: "Bearer abcdefghijklmnopqrstuvwxyz"}}}
	if _, err := led.Apply(context.Background(), ledger.Card{SessionID: "s9", CWD: proj, Signal: sig}, ledger.Archive); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json", "markdown"} {
		_, out, _ := runLedger(t, "--db", db, "--cwd", proj, "--format", format)
		if strings.Contains(out, "ghp_abc") || strings.Contains(out, "abcdefghijklmnopqrstuvwxyz") {
			t.Errorf("%s 輸出含密鑰：%s", format, out)
		}
	}
}

func TestLedgerCommandRejectsBlankCWD(t *testing.T) {
	db, _ := seedLedger(t)
	for _, blank := range []string{"   ", "", "\t"} {
		if code, out, errs := runLedger(t, "--db", db, "--cwd", blank); code != 2 || out != "" || !strings.Contains(errs, "--cwd") {
			t.Errorf("--cwd %q：exit=%d out=%q err=%q", blank, code, out, errs)
		}
	}
}

func TestLedgerCommandMissingDBJSONIsValid(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sideeye.db")
	code, out, errs := runLedger(t, "--db", db, "--format", "json")
	var rows []any
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 0 || !strings.Contains(errs, "尚無決策帳本") {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errs)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestLedgerCommandReadOnlyLeavesDatabaseUntouched(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json", "markdown"} {
		if code, _, errs := runLedger(t, "--db", empty, "--cwd", dir, "--format", format); code != 0 {
			t.Fatalf("%s：exit=%d err=%q", format, code, errs)
		}
	}
	if fi, _ := os.Stat(empty); fi.Size() != 0 || len(dirNames(t, dir)) != 1 {
		t.Fatalf("0 位元組快照被改動：size=%d files=%v", fi.Size(), dirNames(t, dir))
	}
	// 已有資料的帳本：列出不改資料庫位元組，也不新增 sidecar 以外的檔案。
	db, proj := seedLedger(t)
	before, _ := os.ReadFile(db)
	files := dirNames(t, filepath.Dir(db))
	if code, out, _ := runLedger(t, "--db", db, "--cwd", proj); code != 0 || !strings.Contains(out, "skip-tests") {
		t.Fatalf("exit=%d out=%q", code, out)
	}
	if after, _ := os.ReadFile(db); !bytes.Equal(before, after) {
		t.Fatal("資料庫內容被改動")
	}
	for _, name := range dirNames(t, filepath.Dir(db)) { // WAL 資料庫讀取時 SQLite 可能留下 -wal／-shm，其餘不得有新檔
		if !strings.HasSuffix(name, "-wal") && !strings.HasSuffix(name, "-shm") && !strings.Contains(strings.Join(files, ","), name) {
			t.Fatalf("唯讀列出新增了 %s", name)
		}
	}
}

func TestLedgerCommandDBPathWithURICharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), uriTestName("a?b#c", "a#b c"))
	db := filepath.Join(dir, uriTestName("x?y%20z#.db", "x#y%20z .db"))
	led, err := ledger.Open(db, ledger.Options{})
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(dir, "proj")
	sig := observer.Stage2{Status: observer.StatusSignal, Tag: observer.TagHeadsUp, Attribution: observer.AttrUser, Severity: "low", Mood: "alert",
		TopicKey: "uri-name", HookLine: "x", Title: "t", ExplainMD: "e",
		Evidence: []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "r", Quote: "evidence q"}}}
	if _, err := led.Apply(context.Background(), ledger.Card{SessionID: "s", CWD: proj, Signal: sig}, ledger.Dismiss); err != nil {
		t.Fatal(err)
	}
	led.Close()
	code, out, errs := runLedger(t, "--db", db, "--cwd", proj)
	if code != 0 || !strings.Contains(out, "uri-name") {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "a")); !os.IsNotExist(err) {
		t.Fatal("路徑被 ? 截斷而另建檔案")
	}
}

func TestLedgerCommandMarkdownRedactsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	db := filepath.Join(home, ".sideeye", "sideeye.db")
	proj := filepath.Join(home, "proj")
	led, err := ledger.Open(db, ledger.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sig := observer.Stage2{Status: observer.StatusSignal, Tag: observer.TagHeadsUp, Attribution: observer.AttrUser, Severity: "low", Mood: "alert",
		TopicKey: "home-path", HookLine: "x", Title: "改了 " + home + "/notes", ExplainMD: "e", VerifyAction: "cat " + home + "/a.log",
		Evidence: []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "r", Quote: "see " + home + "/x and /Us" + "ers/zed/y"}}}
	if _, err := led.Apply(context.Background(), ledger.Card{SessionID: "sess-" + home + "/s", CWD: proj, Signal: sig}, ledger.Archive); err != nil {
		t.Fatal(err)
	}
	led.Close()
	for _, format := range []string{"markdown", "text", "json"} {
		code, out, _ := runLedger(t, "--db", db, "--cwd", proj, "--format", format)
		if code != 0 || strings.Contains(out, home) || strings.Contains(out, "/Us"+"ers/zed") {
			t.Errorf("%s 殘留家目錄：exit=%d\n%s", format, code, out)
		}
	}
}

func uriTestName(unix, windows string) string {
	if os.PathSeparator == '\\' {
		return windows
	}
	return unix
}
