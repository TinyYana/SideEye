package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/TinyYana/SideEye/internal/observer"
)

// exported 記錄這次新建的匯出檔，資料庫寫入失敗時只移除自己剛建立的檔案。
type exported struct{ path string }

func (e *exported) undo() {
	if e != nil && e.path != "" {
		os.Remove(e.path)
	}
}

const maxNameCollisions = 99

// createExclusive 在 dir 內以 O_EXCL 建立 base+ext，撞名就加 -2、-3 後綴，絕不覆寫既有檔案
// （O_EXCL 也不會跟隨既有的符號連結）。內容寫入失敗時移除自己建立的檔案。
func createExclusive(dir, base, ext string, perm os.FileMode, content []byte) (string, error) {
	dirPerm := os.FileMode(0o755)
	if perm == 0o600 {
		dirPerm = 0o700
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return "", fmt.Errorf("建立匯出目錄：%w", err)
	}
	for n := 1; n <= maxNameCollisions; n++ {
		name := base + ext
		if n > 1 {
			name = fmt.Sprintf("%s-%d%s", base, n, ext)
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("建立 %s：%w", name, err)
		}
		_, werr := f.Write(content)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(path)
			return "", fmt.Errorf("寫入 %s：%w", name, werr)
		}
		return path, nil
	}
	return "", fmt.Errorf("%s 底下 %s 的檔名已有 %d 個，放棄匯出", dir, base, maxNameCollisions)
}

// slug 把 LLM 產生的 topic_key 清成安全的檔名片段：只留小寫英數與連字號，沒有可用字元就用 fallback。
func slug(s, fallback string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return fallback
	}
	return out
}

// oneLine 把多行文字壓成單行，避免模型輸出的換行破壞 Markdown 標題與 frontmatter。
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// yamlString 以 JSON 字串表示 YAML 純量（JSON 是 YAML 的子集），不會被特殊字元或換行帶出結構。
func yamlString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(oneLine(s))
	return strings.TrimSpace(buf.String())
}

var attributionText = map[string]string{
	observer.AttrUser:      "使用者決定",
	observer.AttrMainAgent: "主 Agent 決定",
	observer.AttrShared:    "雙方共同決定",
}

var tagText = map[string]string{
	observer.TagYouShouldKnow: "該知道",
	observer.TagHeadsUp:       "留意",
}

// exportNote 把訊號寫成獨立的 Markdown 條目：YAML frontmatter（tag、topic_key、cwd、date、attribution）
// 加與 Detail Card 同順序的段落。
func (l *Ledger) exportNote(card Card, now time.Time) (*exported, error) {
	s := card.Signal
	date := now.Format("2006-01-02")
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntag: %s\ntopic_key: %s\ncwd: %s\ndate: %s\nattribution: %s\n---\n\n",
		yamlString(s.Tag), yamlString(redactSecrets(s.TopicKey)), yamlString(card.CWD), date, yamlString(s.Attribution))
	fmt.Fprintf(&b, "# %s\n\n", redactSecrets(oneLine(s.Title)))
	fmt.Fprintf(&b, "分類 %s\n\n歸屬 %s\n\n", tagText[s.Tag], attributionText[s.Attribution])
	fmt.Fprintf(&b, "## 說明\n\n%s\n\n", strings.TrimSpace(redactSecrets(s.ExplainMD)))
	if v := strings.TrimSpace(s.VerifyAction); v != "" {
		fmt.Fprintf(&b, "## 怎麼查證\n\n```\n%s\n```\n\n", strings.ReplaceAll(redactSecrets(v), "```", "'''"))
	}
	b.WriteString("## 證據\n\n")
	for _, ev := range s.Evidence {
		fmt.Fprintf(&b, "%s\n\n", oneLine(redactSecrets(ev.Ref)))
		for _, line := range strings.Split(strings.TrimRight(redactSecrets(ev.Quote), "\n"), "\n") {
			fmt.Fprintf(&b, "> %s\n", line)
		}
		b.WriteString("\n")
	}
	path, err := createExclusive(l.opts.NotesDir, date+"-"+slug(s.TopicKey, "note"), ".md", 0o644, []byte(b.String()))
	if err != nil {
		return nil, err
	}
	return &exported{path: path}, nil
}

// candidate 是 false_positive 匯出的回歸候選切片：已去識別化，預期結果固定是 silent。
// 它只帶卡片上的欄位，要變成 internal/eval 的黃金案例時，由維護者補上 transcript 切片。
type candidate struct {
	Schema       int                 `json:"schema"`
	Kind         string              `json:"kind"`
	Created      string              `json:"created"`
	Expect       string              `json:"expect"`
	Tag          string              `json:"tag"`
	Attribution  string              `json:"attribution"`
	Severity     string              `json:"severity"`
	TopicKey     string              `json:"topic_key"`
	HookLine     string              `json:"hook_line"`
	Title        string              `json:"title"`
	ExplainMD    string              `json:"explain_md"`
	VerifyAction string              `json:"verify_action,omitempty"`
	Evidence     []observer.Evidence `json:"evidence"`
}

func (l *Ledger) exportCandidate(card Card, now time.Time) (*exported, error) {
	s := card.Signal
	clean := func(v string) string { return Redact(v, card.CWD, l.opts.Home) }
	c := candidate{
		Schema: 1, Kind: "false_positive_candidate", Created: now.Format("2006-01-02"), Expect: observer.StatusSilent,
		Tag: s.Tag, Attribution: s.Attribution, Severity: s.Severity,
		TopicKey: clean(s.TopicKey), HookLine: clean(s.HookLine), Title: clean(s.Title),
		ExplainMD: clean(s.ExplainMD), VerifyAction: clean(s.VerifyAction),
	}
	for _, ev := range s.Evidence {
		c.Evidence = append(c.Evidence, observer.Evidence{Kind: ev.Kind, Ref: clean(ev.Ref), Quote: clean(ev.Quote)})
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	path, err := createExclusive(l.opts.CandidatesDir, "fp-"+now.Format("20060102")+"-"+slug(s.TopicKey, "case"), ".json", 0o600, append(data, '\n'))
	if err != nil {
		return nil, err
	}
	return &exported{path: path}, nil
}
