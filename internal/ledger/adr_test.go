package ledger

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/observer"
)

func cardIn(cwd, session, topic, quote string) Card {
	c := card(topic)
	c.CWD, c.SessionID = cwd, session
	c.Signal.Evidence = []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 8", Quote: "evidence " + quote}}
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
		"- 歸屬：主 Agent 決定", "- 分類：留意", "go test ./db/...", "證據 STEP 8", "> evidence skip db tests", "[redacted]"} {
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

func TestRecordsIsolatePOSIXTrailingBackslash(t *testing.T) {
	if windowsPaths {
		t.Skip("Windows 把反斜線當分隔符號")
	}
	e := open(t)
	apply(t, e, cardIn(`/work/a`, "s1", "same", "q1"), Archive)
	apply(t, e, cardIn(`/work/a\`, "s2", "same", "q2"), Archive)
	apply(t, e, cardIn(`/work/a/`, "s3", "tail", "q3"), Archive) // 尾端斜線仍是同一專案
	recs, err := e.l.Records(context.Background(), `/work/a`, 0)
	if err != nil || len(recs) != 2 || recs[0].SessionID != "s1" || recs[1].SessionID != "s3" {
		t.Fatalf("/work/a：%+v %v", recs, err)
	}
	if recs, _ = e.l.Records(context.Background(), `/work/a\`, 0); len(recs) != 1 || recs[0].SessionID != "s2" {
		t.Fatalf(`/work/a\：%+v`, recs)
	}
	for _, cwd := range []string{`/work/a`, `/work/a\`} { // 兩個目錄各 1 次，不得合成草稿
		if cs, _ := e.l.RuleCandidates(context.Background(), cwd, 2); len(cs) != 0 {
			t.Fatalf("%s 誤合成草稿：%+v", cwd, cs)
		}
	}
}

func TestCanonCWDPerPlatform(t *testing.T) {
	for _, c := range []struct {
		in, posix, win string
	}{
		{"/a/b", "/a/b", "/a/b"}, {"/a/b/", "/a/b", "/a/b"}, {"/", "/", "/"}, {"", "", ""},
		{`/a/b\`, `/a/b\`, "/a/b"}, {`C:\a\b\`, `C:\a\b\`, "C:/a/b"}, {`C:\`, `C:\`, "C:/"},
	} {
		if got := canonCWD(c.in, false); got != c.posix {
			t.Errorf("posix %q = %q，要 %q", c.in, got, c.posix)
		}
		if got := canonCWD(c.in, true); got != c.win {
			t.Errorf("windows %q = %q，要 %q", c.in, got, c.win)
		}
	}
}

func TestRecordsLatestByTimestampNotID(t *testing.T) {
	e := open(t)
	at := func(h int) { e.l.opts.Now = func() time.Time { return clock.Add(time.Duration(h) * time.Hour) } }
	at(0)
	apply(t, e, cardIn("/work/proj", "s1", "t", "q1"), Archive)
	at(5)
	newest := cardIn("/work/proj", "s2", "t", "q2")
	newest.Signal.Title = "時間最新"
	apply(t, e, newest, Archive)
	at(-5) // 較晚寫入、時間戳較舊
	late := cardIn("/work/proj", "s3", "t", "q3")
	late.Signal.Title = "遲寫的舊紀錄"
	apply(t, e, late, Archive)
	recs, err := e.l.Records(context.Background(), "/work/proj", 1)
	if err != nil || len(recs) != 1 || recs[0].Title != "時間最新" {
		t.Fatalf("--limit 1 應取時間最新：%+v %v", recs, err)
	}
	all, _ := e.l.Records(context.Background(), "/work/proj", 0)
	if len(all) != 3 || all[0].Title != "遲寫的舊紀錄" || all[2].Title != "時間最新" {
		t.Fatalf("應依時間由舊到新：%+v", all)
	}
	cs, err := e.l.RuleCandidates(context.Background(), "/work/proj", 2)
	if err != nil || len(cs) != 1 || cs[0].Title != "時間最新" || !cs[0].LastSeen.Equal(clock.Add(5*time.Hour)) {
		t.Fatalf("草稿標題應取時間最新：%+v %v", cs, err)
	}
}

func TestDraftsEvidenceOrderDedupeAndBadCards(t *testing.T) {
	e := open(t)
	ctx := context.Background()
	two := func(session string, swap bool) Card {
		c := cardIn("/work/proj", session, "dup", "")
		ev := []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "evidence a"}, {Kind: observer.EvidenceTranscript, Ref: "STEP 2", Quote: "evidence b"}}
		if swap {
			ev[0], ev[1] = ev[1], ev[0]
		}
		c.Signal.Evidence = ev
		return c
	}
	apply(t, e, two("s1", false), Archive)
	apply(t, e, two("s1", true), Dismiss) // 同 session 同證據換順序：同一次觸發
	if cs, _ := e.l.RuleCandidates(ctx, "/work/proj", 2); len(cs) != 0 {
		t.Fatalf("換序不該算兩次：%+v", cs)
	}
	// 1 筆可驗證事件加 1 筆無法還原的卡片，不得過門檻。
	if _, err := e.l.db.Exec(`INSERT INTO ledger_entries (created_at, session_id, cwd, topic_key, tag, attribution, severity, title, action, card)
		VALUES (?, 's2', '/work/proj', 'dup', 'heads_up', 'main_agent', 'low', 'broken', 'archive', '{not json')`, clock.Unix()); err != nil {
		t.Fatal(err)
	}
	// 卡片可解析但沒有證據，同樣不算。
	noEv := cardIn("/work/proj", "s3", "dup", "x")
	noEv.Signal.Evidence = nil
	apply(t, e, noEv, Archive)
	// 證據不符合 observer 契約（空白、過短、未知 kind）同樣不算觸發。
	for i, bad := range []observer.Evidence{
		{Kind: observer.EvidenceTranscript, Ref: "r", Quote: "   "},
		{Kind: observer.EvidenceTranscript, Ref: "r", Quote: "abc"},
		{Kind: "screenshot", Ref: "r", Quote: "a perfectly long quote"},
		{Kind: observer.EvidenceTranscript, Ref: "", Quote: "a perfectly long quote"},
	} {
		c := cardIn("/work/proj", fmt.Sprintf("bad%d", i), "dup", "x")
		c.Signal.Evidence = []observer.Evidence{bad}
		apply(t, e, c, Archive)
	}
	if cs, _ := e.l.RuleCandidates(ctx, "/work/proj", 2); len(cs) != 0 {
		t.Fatalf("壞卡片或無效證據誤過門檻：%+v", cs)
	}
	apply(t, e, cardIn("/work/proj", "s5", "dup", "real"), Archive)
	cs, _ := e.l.RuleCandidates(ctx, "/work/proj", 2)
	if len(cs) != 1 || cs[0].Triggers != 2 || cs[0].Sessions != 2 {
		t.Fatalf("兩個有效事件（s1、s5）才達標：%+v", cs)
	}
	// 壞卡片仍出現在 ADR（只是沒有證據），不讓整份匯出失敗。
	if recs, err := e.l.Records(ctx, "/work/proj", 0); err != nil || len(recs) != 9 {
		t.Fatalf("records %d %v", len(recs), err)
	}
}

func TestFormatADRRedactsHomePaths(t *testing.T) {
	e := open(t)
	cwd := filepath.Join(e.home, "proj")
	c := cardIn(cwd, "s1", "k", "see "+e.home+"/secret/file and /Us"+"ers/someone/else")
	c.Signal.Title = "改了 " + e.home + "/x"
	c.Signal.VerifyAction = "cat " + cwd + "/a.log " + e.home + "/b"
	apply(t, e, c, Archive)
	recs, _ := e.l.Records(context.Background(), cwd, 0)
	got := e.l.FormatADR(cwd, recs, clock)
	for _, bad := range []string{e.home, "/Us" + "ers/someone"} {
		if strings.Contains(got, bad) {
			t.Fatalf("殘留 %q：\n%s", bad, got)
		}
	}
	for _, want := range []string{"改了 ~/x", "cat ./a.log ~/b", "> evidence see ~/secret/file and ~/else"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q\n%s", want, got)
		}
	}
}

func TestOpenReadOnlyDoesNotMutate(t *testing.T) {
	dir := t.TempDir()
	// 0 位元組檔：不改檔案、不建立 WAL 或 SHM，查詢回傳空。
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenReadOnly(empty, Options{})
	if err != nil {
		t.Fatal(err)
	}
	recs, err := l.Records(context.Background(), "/work/proj", 0)
	if err != nil || len(recs) != 0 {
		t.Fatalf("0 位元組：%+v %v", recs, err)
	}
	if res, err := l.ExportADR(context.Background(), "/work/proj", filepath.Join(dir, "adr"), 0); err != nil || res.Path != "" {
		t.Fatalf("空匯出：%+v %v", res, err)
	}
	if _, err := l.Apply(context.Background(), card("x"), Archive); err == nil {
		t.Fatal("唯讀帳本不得 Apply")
	}
	l.Close()
	if fi, err := os.Stat(empty); err != nil || fi.Size() != 0 {
		t.Fatalf("0 位元組檔被改動：%v %v", fi, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("唯讀開啟不該新增檔案：%v", entries)
	}
	// 不存在的檔案：回傳錯誤，且不建立。
	if _, err := OpenReadOnly(filepath.Join(dir, "none.db"), Options{}); err == nil {
		t.Fatal("不存在應失敗")
	}
	if _, err := os.Stat(filepath.Join(dir, "none.db")); !os.IsNotExist(err) {
		t.Fatal("不該建立資料庫")
	}
}

func TestOpenReadOnlyReadsSeededDBWithSpecialName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "we?ird #dir%41")
	path := filepath.Join(dir, "led?ger#1%2f.db")
	w, err := Open(path, Options{NotesDir: filepath.Join(dir, "kb"), CandidatesDir: filepath.Join(dir, "reg"), Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Apply(context.Background(), card("a"), Archive); err != nil {
		t.Fatal(err)
	}
	w.Close()
	before, _ := os.ReadDir(dir)
	mainBefore, _ := os.ReadFile(path)
	r, err := OpenReadOnly(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	recs, err := r.Records(context.Background(), "/work/proj", 0)
	if err != nil || len(recs) != 1 || recs[0].TopicKey != "a" {
		t.Fatalf("特殊檔名：%+v %v", recs, err)
	}
	r.Close() // WAL 資料庫讀取時 SQLite 可能留下 -wal／-shm；資料庫本體位元組必須不變，也不得出現其他新檔
	after, _ := os.ReadDir(dir)
	for _, f := range after {
		known := false
		for _, b := range before {
			known = known || b.Name() == f.Name()
		}
		if !known && !strings.HasSuffix(f.Name(), "-wal") && !strings.HasSuffix(f.Name(), "-shm") {
			t.Fatalf("唯讀查詢新增了 %s", f.Name())
		}
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(now, mainBefore) {
		t.Fatal("資料庫本體被改動")
	}
	// 驅動沒有把路徑在 ? 截斷而另建新檔。
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "we")); !os.IsNotExist(err) {
		t.Fatal("路徑被截斷")
	}
}

func TestOpenReadOnlySeesLiveWriterData(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sideeye.db")
	w, err := Open(path, Options{Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Apply(context.Background(), card("live"), Dismiss); err != nil { // 寫入還在 -wal，尚未檢查點
		t.Fatal(err)
	}
	r, err := OpenReadOnly(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	recs, err := r.Records(context.Background(), "/work/proj", 0)
	if err != nil || len(recs) != 1 || recs[0].TopicKey != "live" {
		t.Fatalf("應讀到常駐實例剛寫的資料：%+v %v", recs, err)
	}
}

func TestSymlinkedLiveWALDatabaseIsNotMissed(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real", "sideeye.db")
	w, err := Open(real, Options{Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("無法建立符號連結：", err)
	}
	r, err := OpenReadOnly(link, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if recs, _ := r.Records(context.Background(), "/work/proj", 0); len(recs) != 0 {
		t.Fatalf("開始時應為空：%+v", recs)
	}
	// 讀取連線開著時，寫者提交（資料在 -wal，尚未檢查點）；之後的查詢必須看得到。
	if _, err := w.Apply(context.Background(), card("later"), Dismiss); err != nil {
		t.Fatal(err)
	}
	recs, err := r.Records(context.Background(), "/work/proj", 0)
	if err != nil || len(recs) != 1 || recs[0].TopicKey != "later" {
		t.Fatalf("經符號連結應讀到寫者之後提交的資料：%+v %v", recs, err)
	}
	// 寫者關閉後再開一次唯讀：同樣讀得到，資料庫本體沒被唯讀連線改動。
	w.Close()
	r2, err := OpenReadOnly(link, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if recs, _ := r2.Records(context.Background(), "/work/proj", 0); len(recs) != 1 {
		t.Fatalf("寫者關閉後：%+v", recs)
	}
}

func TestSessionAndTopicRedactedInDraftAndADR(t *testing.T) {
	e := open(t)
	cwd := filepath.Join(e.home, "proj")
	for _, s := range []string{"s1", "s2"} {
		c := cardIn(cwd, s+"@"+e.home+"/sess", e.home+"/topic", "q"+s)
		apply(t, e, c, Archive)
	}
	cs, err := e.l.RuleCandidates(context.Background(), cwd, 2)
	if err != nil || len(cs) != 1 {
		t.Fatalf("候選 %+v %v", cs, err)
	}
	draft := e.l.FormatDraft(cwd, cs, 2, clock)
	recs, _ := e.l.Records(context.Background(), cwd, 0)
	adr := e.l.FormatADR(cwd, recs, clock)
	for name, got := range map[string]string{"draft": draft, "adr": adr} {
		if strings.Contains(got, e.home) {
			t.Errorf("%s 殘留家目錄：\n%s", name, got)
		}
	}
	if !strings.Contains(draft, "## 1. ~/topic") {
		t.Errorf("草稿主題標題應為 ~/topic：\n%s", draft)
	}
}
