package ledger

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/lockfile"
	"github.com/TinyYana/SideEye/internal/observer"
)

var clock = time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)

type env struct {
	l    *Ledger
	dir  string
	home string
}

func open(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	l, err := Open(filepath.Join(dir, "data", "sideeye.db"), Options{
		NotesDir: filepath.Join(dir, "kb"), CandidatesDir: filepath.Join(dir, "reg"),
		Home: home, Now: func() time.Time { return clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return &env{l: l, dir: dir, home: home}
}

func card(topic string) Card {
	return Card{SessionID: "s1", CWD: "/work/proj", Signal: observer.Stage2{
		Status: observer.StatusSignal, Tag: observer.TagHeadsUp, Attribution: observer.AttrMainAgent,
		Severity: "medium", Mood: "alert", TopicKey: topic, HookLine: "測試沒跑", Title: "跳過了 migration 測試",
		ExplainMD: "migration 像搬家前先量家具尺寸", VerifyAction: "go test ./db/...",
		Evidence: []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 8", Quote: "skip db tests"}},
	}}
}

func apply(t *testing.T, e *env, c Card, a Action) Outcome {
	t.Helper()
	out, err := e.l.Apply(context.Background(), c, a)
	if err != nil {
		t.Fatalf("%s：%v", a, err)
	}
	return out
}

func TestArchiveWritesLedgerAndMarkdown(t *testing.T) {
	e := open(t)
	out := apply(t, e, card("skip-db-tests"), Archive)
	if out.EntryID == 0 || filepath.Base(out.Path) != "2026-12-08-skip-db-tests.md" {
		t.Fatalf("outcome：%+v", out)
	}
	data, err := os.ReadFile(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, want := range []string{
		"---\ntag: \"heads_up\"\ntopic_key: \"skip-db-tests\"\ncwd: \"/work/proj\"\ndate: 2026-12-08\nattribution: \"main_agent\"\n---",
		"# 跳過了 migration 測試", "歸屬 主 Agent 決定", "分類 留意", "go test ./db/...", "STEP 8", "> skip db tests",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Markdown 缺少 %q：\n%s", want, body)
		}
	}
	entries, err := e.l.Entries(context.Background(), "/work/proj", 10)
	if err != nil || len(entries) != 1 || entries[0].Action != Archive || entries[0].ExportPath != out.Path || !entries[0].CreatedAt.Equal(clock) {
		t.Fatalf("帳本：%+v %v", entries, err)
	}
}

func TestArchiveNeverOverwritesExistingFiles(t *testing.T) {
	e := open(t)
	if err := os.MkdirAll(filepath.Join(e.dir, "kb"), 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(e.dir, "kb", "2026-12-08-skip-db-tests.md")
	if err := os.WriteFile(mine, []byte("使用者自己的筆記"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := apply(t, e, card("skip-db-tests"), Archive)
	b := apply(t, e, card("skip-db-tests"), Archive)
	if got, _ := os.ReadFile(mine); string(got) != "使用者自己的筆記" {
		t.Fatalf("既有檔案被改動：%q", got)
	}
	if filepath.Base(a.Path) != "2026-12-08-skip-db-tests-2.md" || filepath.Base(b.Path) != "2026-12-08-skip-db-tests-3.md" {
		t.Errorf("撞名應加後綴：%s %s", a.Path, b.Path)
	}
}

func TestArchiveDoesNotFollowSymlinkOrEscapeDir(t *testing.T) {
	e := open(t)
	victim := filepath.Join(e.dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.dir, "kb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(e.dir, "kb", "2026-12-08-note.md")); err != nil {
		t.Skip("無法建立符號連結：", err)
	}
	out := apply(t, e, card("../../etc/passwd"), Archive)
	apply(t, e, card("中文主題"), Archive) // 沒有可用字元，退回固定檔名
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("符號連結目標被改動：%q", got)
	}
	if filepath.Dir(out.Path) != filepath.Join(e.dir, "kb") || strings.Contains(filepath.Base(out.Path), "..") {
		t.Errorf("檔名逃出匯出目錄：%s", out.Path)
	}
	for _, name := range []string{"2026-12-08-note-2.md"} {
		if _, err := os.Stat(filepath.Join(e.dir, "kb", name)); err != nil {
			t.Errorf("符號連結撞名後應改用後綴檔名：%v", err)
		}
	}
}

func TestArchiveSanitizesFrontmatterInjection(t *testing.T) {
	e := open(t)
	c := card("t")
	c.Signal.Title = "好標題\ntag: evil"
	c.Signal.Tag = observer.TagYouShouldKnow
	c.CWD = "/w/x\"\n---\nattribution: user"
	out := apply(t, e, c, Archive)
	data, _ := os.ReadFile(out.Path)
	lines := strings.Split(string(data), "\n")
	if len(lines) < 8 || lines[0] != "---" || lines[6] != "---" {
		t.Fatalf("frontmatter 應固定為 5 個鍵：\n%s", data)
	}
	for _, line := range lines {
		if line == "tag: evil" || strings.HasPrefix(line, "attribution: user") {
			t.Errorf("注入的行單獨成行：%q", line)
		}
	}
	if !strings.Contains(string(data), "# 好標題 tag: evil\n") {
		t.Error("標題應壓成單行")
	}
}

func TestKnewThisPersistsAcrossReopen(t *testing.T) {
	e := open(t)
	apply(t, e, card("  Skip-DB   Tests "), KnewThis)
	apply(t, e, card("skip-db tests"), KnewThis)
	got, err := e.l.SuppressedTopics(context.Background())
	if err != nil || len(got) != 1 || got[0] != observer.NormalizeKey("Skip-DB Tests") {
		t.Fatalf("抑噪名單：%v %v", got, err)
	}
	path := filepath.Join(e.dir, "data", "sideeye.db")
	e.l.Close()
	l2, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if got, _ := l2.SuppressedTopics(context.Background()); len(got) != 1 {
		t.Errorf("重開後名單應還在：%v", got)
	}
	g := observer.NewGate(0)
	for _, k := range got {
		g.Suppress(k)
	}
	if !g.Suppressed("SKIP-db tests") {
		t.Error("Gate 應認得載回的主題")
	}
}

func TestFalsePositiveExportIsRedacted(t *testing.T) {
	e := open(t)
	usersRoot := "/Us" + "ers/alice"
	token := "gh" + "p_" + strings.Repeat("a1B2", 9)
	skKey := "sk" + "-" + strings.Repeat("Z9", 12)
	c := card("skip-db-tests")
	c.CWD = usersRoot + "/proj"
	c.Signal.Evidence = []observer.Evidence{
		{Kind: observer.EvidenceGitDiff, Ref: c.CWD + "/db/migrate.go:12", Quote: "export TOKEN=" + token + " # " + usersRoot + "/notes mail dev@example.com"},
		{Kind: observer.EvidenceTranscript, Ref: "STEP 3", Quote: "curl -H 'Authorization: Bearer " + strings.Repeat("abcd", 6) + "' " + skKey + " C:\\Us" + "ers\\bob\\x"},
	}
	c.Signal.ExplainMD = "see " + e.home + "/secret.txt"
	out := apply(t, e, c, FalsePositive)
	raw, err := os.ReadFile(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"alice", "bob", token, skKey, strings.Repeat("abcd", 6), "dev@example.com", e.home} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("回歸候選洩漏 %q：\n%s", leak, raw)
		}
	}
	var got candidate
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("不是合法 JSON：%v", err)
	}
	if got.Expect != "silent" || got.Kind != "false_positive_candidate" || got.Evidence[0].Ref != "./db/migrate.go:12" || got.Evidence[1].Ref != "STEP 3" {
		t.Errorf("候選內容：%+v", got)
	}
	if info, _ := os.Stat(out.Path); info.Mode().Perm() != 0o600 {
		t.Errorf("候選檔權限 %v，應為 0600", info.Mode().Perm())
	}
	if !strings.HasPrefix(filepath.Base(out.Path), "fp-20261208-skip-db-tests") {
		t.Errorf("檔名：%s", out.Path)
	}
}

func TestDismissBackoffLadder(t *testing.T) {
	e := open(t)
	ctx := context.Background()
	if n, err := e.l.ReviewEvery(ctx, "s1"); err != nil || n != 6 {
		t.Fatalf("初始間隔 %d %v", n, err)
	}
	for i, want := range []int64{10, 16, 16, 16} {
		if got := apply(t, e, card("t"), Dismiss).ReviewEvery; got != want {
			t.Errorf("第 %d 次忽略：間隔 %d，預期 %d", i+1, got, want)
		}
	}
	other := card("t")
	other.SessionID = "s2"
	if got := apply(t, e, other, Dismiss).ReviewEvery; got != 10 {
		t.Errorf("退避以 session 為單位：%d", got)
	}
	if n, _ := e.l.ReviewEvery(ctx, "s1"); n != 16 {
		t.Errorf("ReviewEvery 應回傳 16，實際 %d", n)
	}
}

func TestApplyValidation(t *testing.T) {
	e := open(t)
	ctx := context.Background()
	if _, err := e.l.Apply(ctx, card("t"), "nope"); err == nil {
		t.Error("未知動作應失敗")
	}
	if _, err := e.l.Apply(ctx, Card{}, Archive); err == nil {
		t.Error("沒有 session 與 topic 應失敗")
	}
	if entries, _ := e.l.Entries(ctx, "", 10); len(entries) != 0 {
		t.Error("驗證失敗不可留下帳本列")
	}
}

func TestApplyHonoursContextAndLeavesNoFile(t *testing.T) {
	e := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.l.Apply(ctx, card("t"), Archive); err == nil {
		t.Fatal("已取消的 context 應失敗")
	}
	if names, _ := os.ReadDir(filepath.Join(e.dir, "kb")); len(names) != 0 {
		t.Errorf("失敗不可留下匯出檔：%v", names)
	}
}

func TestExportWaitsForForeignLockThenTimesOut(t *testing.T) {
	e := open(t)
	lk, err := lockfile.Acquire(filepath.Join(e.dir, "data", "ledger.lock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := e.l.Apply(ctx, card("t"), Archive); err == nil {
		t.Fatal("鎖被其他程序持有時應逾時")
	}
	if entries, _ := e.l.Entries(context.Background(), "", 10); len(entries) != 0 {
		t.Error("逾時不可留下帳本列")
	}
	lk.Close()
	apply(t, e, card("t"), Archive)
}

func TestDatabaseFailureRemovesOwnExport(t *testing.T) {
	e := open(t)
	if _, err := e.l.db.Exec(`DROP TABLE ledger_entries`); err != nil {
		t.Fatal(err)
	}
	for _, a := range []Action{Archive, FalsePositive} {
		if _, err := e.l.Apply(context.Background(), card("t"), a); err == nil {
			t.Fatalf("%s 應因資料庫失敗而失敗", a)
		}
	}
	for _, d := range []string{"kb", "reg"} {
		if names, _ := os.ReadDir(filepath.Join(e.dir, d)); len(names) != 0 {
			t.Errorf("%s 不該留下半個匯出檔：%v", d, names)
		}
	}
}

func TestCloseIsIdempotentAndBlocksFurtherUse(t *testing.T) {
	e := open(t)
	if err := e.l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.l.Apply(context.Background(), card("t"), Dismiss); err == nil {
		t.Error("關閉後不可使用")
	}
	var nilLedger *Ledger
	if err := nilLedger.Close(); err != nil {
		t.Error("nil 帳本 Close 應為 no-op")
	}
}

func TestOpenRejectsMemory(t *testing.T) {
	if _, err := Open(":memory:", Options{}); err == nil {
		t.Error("帳本需要檔案路徑")
	}
}

func TestRedactHandlesEmptyContext(t *testing.T) {
	if got := Redact("plain text", "", ""); got != "plain text" {
		t.Errorf("沒有敏感內容時不應改動：%q", got)
	}
	if got := Redact("/ same", "/", "/"); got != "/ same" {
		t.Errorf("根目錄不可被當成前綴：%q", got)
	}
}
