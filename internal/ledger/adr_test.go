package ledger

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/TinyYana/SideEye/internal/observer"
)

func cardIn(cwd, session, topic, quote string) Card {
	c := card(topic)
	c.CWD, c.SessionID = cwd, session
	c.Signal.Evidence = []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 8", Quote: quote}}
	return c
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExportADRContentAndScope(t *testing.T) {
	e := open(t)
	apply(t, e, cardIn("/work/proj", "s1", "skip-db-tests", "skip db tests"), Archive)
	apply(t, e, cardIn("/work/proj/", "s2", "other", "api_key=sk-abcdefghijklmnop1234"), Dismiss)
	apply(t, e, cardIn("/work/other", "s3", "elsewhere", "NOT-THIS-PROJECT"), Archive)
	dir := filepath.Join(e.dir, "adr")
	res, err := e.l.ExportADR(context.Background(), "/work/proj", dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 2 || filepath.Base(res.Path) != "adr-2026-12-08-proj.md" {
		t.Fatalf("結果 %+v", res)
	}
	got := read(t, res.Path)
	for _, want := range []string{"kind: shadow_adr", "2026-12-08 10:30 UTC 跳過了 migration 測試", "- 處置：歸檔", "- 處置：忽略",
		"- 歸屬：主 Agent 決定", "- 分類：留意", "go test ./db/...", "證據 STEP 8", "> skip db tests", "[redacted]"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "NOT-THIS-PROJECT") || strings.Contains(got, "sk-abcdefghij") {
		t.Fatalf("不同 cwd 或密鑰洩漏：\n%s", got)
	}
	if strings.Index(got, `"skip-db-tests"`) > strings.Index(got, `"other"`) {
		t.Error("應由舊到新")
	}
}

func TestExportADRNeverOverwrites(t *testing.T) {
	e := open(t)
	apply(t, e, cardIn("/work/proj", "s1", "a", "q"), Archive)
	dir := filepath.Join(e.dir, "adr")
	first, err := e.l.ExportADR(context.Background(), "/work/proj", dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.l.ExportADR(context.Background(), "/work/proj", dir, 0)
	if err != nil || filepath.Base(second.Path) != "adr-2026-12-08-proj-2.md" || first.Path == second.Path {
		t.Fatalf("連續匯出：%+v %v", second, err)
	}
	// 指定完整路徑：已存在就明確失敗，原內容不變。
	target := filepath.Join(e.dir, "out", "ADR.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.l.ExportADR(context.Background(), "/work/proj", target, 0); err == nil || read(t, target) != "mine" {
		t.Fatalf("應拒絕覆寫，err=%v", err)
	}
	// 不會匯出成規則本體檔名。
	for _, name := range []string{"AGENTS.md", "claude.md"} {
		if _, err := e.l.ExportADR(context.Background(), "/work/proj", filepath.Join(e.dir, "x", name), 0); err == nil {
			t.Errorf("不應寫出 %s", name)
		}
	}
}

func TestExportADRRefusesSymlinkTarget(t *testing.T) {
	e := open(t)
	apply(t, e, cardIn("/work/proj", "s1", "a", "q"), Archive)
	victim := filepath.Join(e.dir, "victim.txt")
	os.WriteFile(victim, []byte("keep"), 0o644)
	link := filepath.Join(e.dir, "link.md")
	if err := os.Symlink(victim, link); err != nil {
		t.Skip("無法建立符號連結：", err)
	}
	if _, err := e.l.ExportADR(context.Background(), "/work/proj", link, 0); err == nil || read(t, victim) != "keep" {
		t.Fatalf("不得跟隨符號連結，err=%v", err)
	}
}

func TestExportEmptyIsCleanAndWritesNothing(t *testing.T) {
	e := open(t)
	dir := filepath.Join(e.dir, "out")
	adr, err := e.l.ExportADR(context.Background(), "/work/proj", dir, 0)
	if err != nil || adr.Path != "" || adr.Entries != 0 {
		t.Fatalf("空帳本 ADR：%+v %v", adr, err)
	}
	dr, err := e.l.ExportDrafts(context.Background(), "/work/proj", dir, 2)
	if err != nil || dr.Path != "" {
		t.Fatalf("空帳本草稿：%+v %v", dr, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("沒有內容時不該建立目錄")
	}
	if _, err := e.l.Records(context.Background(), "  ", 0); err == nil {
		t.Fatal("空 cwd 應失敗")
	}
}

func TestDraftsThresholdAndCrossSession(t *testing.T) {
	e := open(t)
	ctx := context.Background()
	apply(t, e, cardIn("/work/proj", "s1", "Skip-DB-Tests", "q1"), Archive)
	apply(t, e, cardIn("/work/proj", "s1", "single", "q2"), Archive)
	apply(t, e, cardIn("/work/other", "s9", "skip-db-tests", "q3"), Archive) // 他專案不計入
	if cs, _ := e.l.RuleCandidates(ctx, "/work/proj", 2); len(cs) != 0 {
		t.Fatalf("1 次不該達標：%+v", cs)
	}
	apply(t, e, cardIn("/work/proj", "s2", "skip-db-tests ", "q4"), KnewThis)
	apply(t, e, cardIn("/work/proj", "s3", "skip-db-tests", "q5"), FalsePositive) // 誤報不算
	cs, err := e.l.RuleCandidates(ctx, "/work/proj", 2)
	if err != nil || len(cs) != 1 {
		t.Fatalf("候選 %+v %v", cs, err)
	}
	c := cs[0]
	if c.TopicKey != "skip-db-tests" || c.Triggers != 2 || c.Sessions != 2 || c.VerifyAction != "go test ./db/..." {
		t.Fatalf("候選內容 %+v", c)
	}
	if cs, _ := e.l.RuleCandidates(ctx, "/work/proj", 3); len(cs) != 0 {
		t.Fatal("門檻 3 不該達標")
	}
	if _, err := e.l.RuleCandidates(ctx, "/work/proj", 0); err == nil {
		t.Fatal("門檻 0 應失敗")
	}

	agents := filepath.Join(e.dir, "repo", "AGENTS.md")
	os.MkdirAll(filepath.Dir(agents), 0o755)
	os.WriteFile(agents, []byte("original"), 0o644)
	dir := filepath.Join(e.dir, "drafts")
	res, err := e.l.ExportDrafts(ctx, "/work/proj", dir, 2)
	if err != nil || filepath.Base(res.Path) != "agents-draft-2026-12-08-proj.md" {
		t.Fatalf("草稿 %+v %v", res, err)
	}
	got := read(t, res.Path)
	for _, want := range []string{"kind: agents_md_draft", "觸發 2 次，涉及 2 個 session", "```md\n- 跳過了 migration 測試。動手前先查證：`go test ./db/...`\n```"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "single") || strings.Contains(got, "/work/other") {
		t.Fatalf("草稿混入其他主題或專案：\n%s", got)
	}
	if read(t, agents) != "original" {
		t.Fatal("不得改動 AGENTS.md")
	}
	again, err := e.l.ExportDrafts(ctx, "/work/proj", dir, 2)
	if err != nil || filepath.Base(again.Path) != "agents-draft-2026-12-08-proj-2.md" {
		t.Fatalf("連續匯出 %+v %v", again, err)
	}
}

func TestDraftsDedupesRepeatedEventInSession(t *testing.T) {
	e := open(t)
	for i := 0; i < 3; i++ { // 同 session 同證據連按忽略：一次觸發
		apply(t, e, cardIn("/work/proj", "s1", "dup", "same evidence"), Dismiss)
	}
	if cs, _ := e.l.RuleCandidates(context.Background(), "/work/proj", 2); len(cs) != 0 {
		t.Fatalf("重複列不該累計：%+v", cs)
	}
	apply(t, e, cardIn("/work/proj", "s1", "dup", "different evidence"), Archive) // 同 session 的獨立事件
	if cs, _ := e.l.RuleCandidates(context.Background(), "/work/proj", 2); len(cs) != 1 || cs[0].Triggers != 2 || cs[0].Sessions != 1 {
		t.Fatalf("獨立事件應累計：%+v", cs)
	}
}

func TestDraftsRedactAndStayOneLine(t *testing.T) {
	e := open(t)
	cwd := filepath.Join(e.home, "proj")
	for _, s := range []string{"s1", "s2"} {
		c := cardIn(cwd, s, "leak", "q"+s)
		c.Signal.Title = "token=ghp_abcdefghijklmnopqrstuvwxyz1234\n換行"
		c.Signal.VerifyAction = "cat " + cwd + "/x.log `whoami`\n```"
		apply(t, e, c, Archive)
	}
	res, err := e.l.ExportDrafts(context.Background(), cwd, filepath.Join(e.dir, "d"), 2)
	if err != nil {
		t.Fatal(err)
	}
	got := read(t, res.Path)
	if strings.Contains(got, "ghp_abc") || strings.Contains(got, e.home) || strings.Contains(got, "`whoami`") {
		t.Fatalf("未去識別化：\n%s", got)
	}
	if strings.Count(got, "```md") != 1 || !strings.Contains(got, "cat ./x.log 'whoami'") {
		t.Fatalf("條目應為單行單一區塊：\n%s", got)
	}
}

func TestConcurrentExportsGetDistinctFiles(t *testing.T) {
	e := open(t)
	apply(t, e, cardIn("/work/proj", "s1", "a", "q1"), Archive)
	apply(t, e, cardIn("/work/proj", "s2", "a", "q2"), Archive)
	dir := filepath.Join(e.dir, "out")
	var wg sync.WaitGroup
	paths := make([]string, 8)
	for i := range paths {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				var r ADRResult
				r, err = e.l.ExportADR(context.Background(), "/work/proj", dir, 0)
				paths[i] = r.Path
			} else {
				var r DraftResult
				r, err = e.l.ExportDrafts(context.Background(), "/work/proj", dir, 2)
				paths[i] = r.Path
			}
			if err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] {
			t.Fatalf("路徑重複或為空：%v", paths)
		}
		seen[p] = true
	}
}

func TestExportOnClosedLedgerFails(t *testing.T) {
	e := open(t)
	e.l.Close()
	if _, err := e.l.ExportADR(context.Background(), "/work/proj", e.dir, 0); err == nil {
		t.Fatal("關閉後應失敗")
	}
}

func TestRecordsRootCWDDoesNotMatchEmptyCWD(t *testing.T) {
	e := open(t)
	apply(t, e, cardIn("", "s1", "no-cwd", "q"), Archive)
	apply(t, e, cardIn("/", "s2", "root", "q"), Archive)
	recs, err := e.l.Records(context.Background(), "/", 0)
	if err != nil || len(recs) != 1 || recs[0].TopicKey != "root" {
		t.Fatalf("根目錄只該命中自己：%+v %v", recs, err)
	}
}
