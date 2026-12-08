package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/observer"
)

// 專案級彙整與 Markdown 匯出：Shadow ADR（同 cwd 的決策帳本）與 Harness 反哺草稿（同 cwd 重複觸發的主題）。
// 兩者都只寫新檔（O_EXCL，撞名加後綴），永遠不改寫任何現有檔案，尤其是目標專案的 AGENTS.md。見 docs/SPEC.md 第 6 節。

// DefaultRuleThreshold 是反哺草稿的觸發次數門檻：同 cwd 同 topic_key 至少 2 次獨立觸發。
const DefaultRuleThreshold = 2

const quoteExcerptRunes = 300

// Record 是帳本的一列加上由卡片 JSON 還原的欄位。卡片 JSON 無法解析時只保留資料欄位。
type Record struct {
	Entry
	Tag          string
	Attribution  string
	Severity     string
	VerifyAction string
	Evidence     []observer.Evidence
	Decoded      bool // 卡片 JSON 成功還原；舊版或損毀的卡片為 false
}

// windowsPaths 決定專案路徑的比對規則：只有 Windows 把反斜線當分隔符號；POSIX 的反斜線是合法的目錄名稱字元。
var windowsPaths = runtime.GOOS == "windows"

// canonCWD 把 cwd 正規化成比對用的鍵：去掉尾端分隔符號，根目錄保留為 "/"（Windows 的磁碟根為 "C:/"）。
// 空字串維持空字串，不會與根目錄相等。
func canonCWD(p string, windows bool) string {
	if windows {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	t := strings.TrimRight(p, "/")
	switch {
	case t == "" && p != "":
		return "/"
	case windows && strings.HasSuffix(t, ":"):
		return t + "/"
	}
	return t
}

// Records 回傳某個 cwd 的完整決策帳本，依時間由舊到新。limit > 0 時取時間最新的 limit 筆（先比 created_at，
// 同秒再比 id，所以較晚寫入的舊時間戳紀錄不會被當成最新）；cwd 不可為空，尾端的路徑分隔符視為同一專案。
// 資料表不存在（0 位元組或尚未初始化的資料庫）時回傳空。
func (l *Ledger) Records(ctx context.Context, cwd string, limit int) ([]Record, error) {
	release, err := l.enter()
	if err != nil {
		return nil, err
	}
	defer release()
	if strings.TrimSpace(cwd) == "" {
		return nil, errors.New("專案帳本需要 cwd")
	}
	want := canonCWD(cwd, windowsPaths)
	// SQL 只做寬鬆的預篩（反斜線視同斜線、忽略尾端分隔符號），精確比對交給 canonCWD 依平台判斷。
	rows, err := l.db.QueryContext(ctx, `SELECT id, created_at, session_id, cwd, topic_key, tag, attribution, severity, title, action, card, export_path
		FROM ledger_entries WHERE RTRIM(REPLACE(cwd, char(92), '/'), '/') = RTRIM(REPLACE(?, char(92), '/'), '/')
		ORDER BY created_at DESC, id DESC`, cwd)
	if err != nil {
		return nil, noTableIsEmpty(err)
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var r Record
		var at int64
		var act, card string
		if err := rows.Scan(&r.ID, &at, &r.SessionID, &r.CWD, &r.TopicKey, &r.Tag, &r.Attribution, &r.Severity, &r.Title, &act, &card, &r.ExportPath); err != nil {
			return nil, err
		}
		if canonCWD(r.CWD, windowsPaths) != want {
			continue
		}
		r.CreatedAt, r.Action = time.Unix(at, 0), Action(act)
		var s observer.Stage2
		if json.Unmarshal([]byte(card), &s) == nil { // 資料庫是自己寫的；舊版或損毀的卡片只失去證據，不讓整份匯出失敗
			r.VerifyAction, r.Evidence, r.Decoded = s.VerifyAction, s.Evidence, true
		}
		out = append(out, r)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// noTableIsEmpty 把「還沒有 ledger_entries 資料表」視為空帳本（nil），其餘錯誤原樣回傳。
func noTableIsEmpty(err error) error {
	if strings.Contains(err.Error(), "no such table: ledger_entries") {
		return nil
	}
	return err
}

var actionText = map[Action]string{
	Archive: "歸檔", KnewThis: "我原本就知道", FalsePositive: "這是誤報", Dismiss: "忽略",
}

func (l *Ledger) display(path string) string { return Redact(path, "", l.opts.Home) }

// quoteBlock 把多行文字轉成 Markdown 引用區塊，過長的逐字證據截斷為節錄。
func quoteBlock(s string) string {
	s = strings.TrimRight(redactSecrets(s), "\n")
	if r := []rune(s); len(r) > quoteExcerptRunes {
		s = string(r[:quoteExcerptRunes]) + " …"
	}
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		fmt.Fprintf(&b, "> %s\n", line)
	}
	return b.String()
}

func fence(s string) string {
	return strings.ReplaceAll(redactSecrets(strings.TrimSpace(s)), "```", "'''")
}

// FormatADR 把一組紀錄轉成 Shadow ADR Markdown。純函式：同一份輸入永遠產生同一份輸出。
// 所有來自模型的文字都先去識別化：cwd 前綴換成 .，家目錄與其他使用者目錄換成 ~，並剝除密鑰與信箱。
func (l *Ledger) FormatADR(cwd string, recs []Record, now time.Time) string {
	clean := func(s string) string { return Redact(s, cwd, l.opts.Home) }
	var b strings.Builder
	fmt.Fprintf(&b, "---\nkind: shadow_adr\ncwd: %s\ngenerated: %s\nentries: %d\n---\n\n", yamlString(l.display(cwd)), now.UTC().Format("2006-01-02"), len(recs))
	fmt.Fprintf(&b, "# 決策帳本 %s\n\n", oneLine(clean(filepath.Base(filepath.Clean(cwd)))))
	for _, r := range recs {
		fmt.Fprintf(&b, "## %s %s\n\n", r.CreatedAt.UTC().Format("2006-01-02 15:04 UTC"), oneLine(clean(r.Title)))
		fmt.Fprintf(&b, "- 處置：%s\n- 分類：%s\n- 歸屬：%s\n- 嚴重度：%s\n- topic_key：%s\n- session：%s\n\n",
			actionText[r.Action], tagText[r.Tag], attributionText[r.Attribution], oneLine(r.Severity),
			yamlString(clean(r.TopicKey)), yamlString(clean(r.SessionID)))
		if v := strings.TrimSpace(r.VerifyAction); v != "" {
			fmt.Fprintf(&b, "怎麼查證\n\n```\n%s\n```\n\n", strings.ReplaceAll(clean(v), "```", "'''"))
		}
		for _, ev := range r.Evidence {
			fmt.Fprintf(&b, "證據 %s\n\n%s\n", oneLine(clean(ev.Ref)), quoteBlock(clean(ev.Quote)))
		}
	}
	return b.String()
}

// ADRResult 是 ExportADR 的結果。沒有紀錄時 Path 為空、不建立檔案。
type ADRResult struct {
	Path    string
	Entries int
}

// ExportADR 把 cwd 的決策帳本寫成 Shadow ADR。dest 以 .md 結尾視為完整檔案路徑，已存在就失敗；
// 否則視為目錄，檔名 adr-YYYY-MM-DD-<專案名>.md，撞名加 -2、-3。dest 為空使用 Options.ADRDir。
func (l *Ledger) ExportADR(ctx context.Context, cwd, dest string, limit int) (ADRResult, error) {
	recs, err := l.Records(ctx, cwd, limit)
	if err != nil || len(recs) == 0 {
		return ADRResult{}, err
	}
	now := l.opts.Now()
	content := []byte(l.FormatADR(cwd, recs, now))
	path, err := l.writeExport(ctx, dest, l.opts.ADRDir, "adr-"+now.UTC().Format("2006-01-02")+"-"+slug(filepath.Base(filepath.Clean(cwd)), "project"), content, true)
	return ADRResult{Path: path, Entries: len(recs)}, err
}

// Candidate 是達到門檻、值得寫進 AGENTS.md 的重複主題。
type Candidate struct {
	TopicKey     string // 已正規化（小寫），分組用
	DisplayKey   string // 最近一次的原始 topic_key，顯示用；小寫化會讓路徑去識別化比對失敗
	Title        string // 最近一次的標題
	Triggers     int    // 去重後的獨立觸發次數
	Sessions     int
	Attribution  string
	VerifyAction string // 最近一次非空的查證方式
	FirstSeen    time.Time
	LastSeen     time.Time
}

// RuleCandidates 統計 cwd 內同一 topic_key 的獨立觸發次數，回傳達到 threshold 的主題，次數多的在前。
// 「這是誤報」不算觸發；同一 session 內證據相同的重複列（例如連按忽略）只算一次。
func (l *Ledger) RuleCandidates(ctx context.Context, cwd string, threshold int) ([]Candidate, error) {
	if threshold < 1 {
		return nil, errors.New("門檻需為正整數")
	}
	recs, err := l.Records(ctx, cwd, 0)
	if err != nil {
		return nil, err
	}
	type acc struct {
		Candidate
		seen     map[string]bool
		sessions map[string]bool
	}
	byTopic := map[string]*acc{}
	for _, r := range recs { // 由舊到新，後面的覆蓋「最近一次」欄位
		key := observer.NormalizeKey(r.TopicKey)
		if key == "" || r.Action == FalsePositive || len(verifiableEvidence(r)) == 0 {
			continue // 無法還原的卡片或沒有可查證證據的列不算觸發
		}
		a := byTopic[key]
		if a == nil {
			a = &acc{Candidate: Candidate{TopicKey: key, FirstSeen: r.CreatedAt}, seen: map[string]bool{}, sessions: map[string]bool{}}
			byTopic[key] = a
		}
		a.sessions[r.SessionID] = true
		a.Title, a.DisplayKey, a.Attribution, a.LastSeen = oneLine(r.Title), oneLine(r.TopicKey), r.Attribution, r.CreatedAt
		if v := strings.TrimSpace(r.VerifyAction); v != "" {
			a.VerifyAction = v
		}
		a.seen[eventKey(r)] = true
	}
	var out []Candidate
	for _, a := range byTopic {
		a.Triggers, a.Sessions = len(a.seen), len(a.sessions)
		if a.Triggers >= threshold {
			out = append(out, a.Candidate)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Triggers != out[j].Triggers {
			return out[i].Triggers > out[j].Triggers
		}
		return out[i].TopicKey < out[j].TopicKey
	})
	return out, nil
}

// verifiableEvidence 回傳通過 observer.ValidateEvidence 的證據（合法 kind、ref 與實質 quote）；卡片無法還原時為空。
func verifiableEvidence(r Record) []observer.Evidence {
	if !r.Decoded {
		return nil
	}
	var out []observer.Evidence
	for _, ev := range r.Evidence {
		if observer.ValidateEvidence(ev) == nil {
			ev.Ref, ev.Quote = strings.TrimSpace(ev.Ref), strings.TrimSpace(ev.Quote)
			out = append(out, ev)
		}
	}
	return out
}

// eventKey 辨識「同一次觸發」：同 session 且可查證證據的 (kind, ref, quote) 集合相同。
// 集合先去重再排序，所以證據換順序或重複列出都是同一次觸發。
func eventKey(r Record) string {
	parts := map[string]bool{}
	for _, ev := range verifiableEvidence(r) {
		parts[ev.Kind+"\x00"+ev.Ref+"\x00"+ev.Quote] = true
	}
	keys := make([]string, 0, len(parts))
	for k := range parts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return r.SessionID + "\x01" + strings.Join(keys, "\x01")
}

// FormatDraft 產生 AGENTS.md 草稿：每個主題一段說明加一則可直接複貼的條目。
func (l *Ledger) FormatDraft(cwd string, cands []Candidate, threshold int, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nkind: agents_md_draft\ncwd: %s\ngenerated: %s\nthreshold: %d\n---\n\n", yamlString(l.display(cwd)), now.UTC().Format("2006-01-02"), threshold)
	b.WriteString("# AGENTS.md 草稿\n\nSideEye 只產生草稿，不會改寫 AGENTS.md。審過後自行複貼需要的條目。\n\n")
	for i, c := range cands {
		clean := func(v string) string { return oneLine(Redact(v, cwd, l.opts.Home)) }
		fmt.Fprintf(&b, "## %d. %s\n\n觸發 %d 次，涉及 %d 個 session，%s，最近一次 %s\n\n",
			i+1, clean(c.DisplayKey), c.Triggers, c.Sessions, attributionText[c.Attribution], c.LastSeen.UTC().Format("2006-01-02"))
		line := "- " + strings.TrimRight(clean(c.Title), "。.")
		if c.VerifyAction != "" {
			line += "。動手前先查證：`" + strings.ReplaceAll(clean(c.VerifyAction), "`", "'") + "`"
		}
		fmt.Fprintf(&b, "```md\n%s\n```\n\n", fence(line))
	}
	return b.String()
}

// DraftResult 是 ExportDrafts 的結果。沒有達標主題時 Path 為空、不建立檔案。
type DraftResult struct {
	Path       string
	Candidates []Candidate
}

// ExportDrafts 把達標主題寫成草稿檔 agents-draft-YYYY-MM-DD-<專案名>.md，撞名加 -2、-3。
// dir 為空使用 Options.DraftsDir（預設資料目錄下的 drafts）。
func (l *Ledger) ExportDrafts(ctx context.Context, cwd, dir string, threshold int) (DraftResult, error) {
	cands, err := l.RuleCandidates(ctx, cwd, threshold)
	if err != nil || len(cands) == 0 {
		return DraftResult{}, err
	}
	now := l.opts.Now()
	content := []byte(l.FormatDraft(cwd, cands, threshold, now))
	path, err := l.writeExport(ctx, dir, l.opts.DraftsDir, "agents-draft-"+now.UTC().Format("2006-01-02")+"-"+slug(filepath.Base(filepath.Clean(cwd)), "project"), content, false)
	return DraftResult{Path: path, Candidates: cands}, err
}

// writeExport 在匯出鎖內寫出新檔。allowFile 為真且 dest 以 .md 結尾時，dest 是完整檔案路徑。
func (l *Ledger) writeExport(ctx context.Context, dest, defaultDir, base string, content []byte, allowFile bool) (string, error) {
	release, err := l.enter()
	if err != nil {
		return "", err
	}
	defer release()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, l.opts.Timeout)
	defer cancel()
	unlock, err := l.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if dest == "" {
		dest = defaultDir
	}
	if allowFile && strings.EqualFold(filepath.Ext(dest), ".md") {
		return createExact(dest, 0o644, content)
	}
	return createExclusive(dest, base, ".md", 0o644, content)
}

// createExact 以 O_EXCL 建立使用者指定的檔案；已存在就失敗，不覆寫。
// 拒絕 AGENTS.md 與 CLAUDE.md 這類宿主工具讀取的規則檔名，匯出不可能偽裝成規則本體。
func createExact(path string, perm os.FileMode, content []byte) (string, error) {
	for _, reserved := range []string{"AGENTS.md", "CLAUDE.md"} {
		if strings.EqualFold(filepath.Base(path), reserved) {
			return "", fmt.Errorf("不匯出成 %s：請指定其他檔名", reserved)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("建立匯出目錄：%w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%s 已存在，不覆寫", path)
	}
	if err != nil {
		return "", fmt.Errorf("建立 %s：%w", path, err)
	}
	_, werr := f.Write(content)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path)
		return "", fmt.Errorf("寫入 %s：%w", path, werr)
	}
	return path, nil
}
