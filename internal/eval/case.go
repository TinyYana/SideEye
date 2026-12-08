// Package eval 是 Layer 4：以離線黃金集驅動完整真實管線（adapter → audit.Store →
// pipeline 的 Stage 1/2、Layer 2 Gate 與 Layer 3 Critic），量測精準率、無據幻覺
// 漏出率與靜默率。預設黃金集內嵌在 testdata/golden，不含任何真實 session 或路徑。
//
// 預設回測用確定性回放 Provider 提供模型輸出；--live 才換成真實 Provider。
// 除 Provider 之外，每個案例都實際經過 JSONL 增量讀取、稽核日誌鎖定與全部防線。
package eval

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/jsonx"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/protocol"
)

const (
	CategoryBlindSpot     = "blind_spot"
	CategoryNormal        = "normal"
	CategoryStale         = "stale"
	CategoryHallucination = "hallucination"
	CategoryNoise         = "noise"

	// MaxCaseBytes 限制單一黃金案例大小；案例是脫敏合成切片，不需要更大。
	MaxCaseBytes = 64 << 10
	// MaxCases 限制一次載入的案例數，避免誤指到巨大目錄。
	MaxCases = 200
	// MaxScriptResponses 限制每個階段的回放輸出數量。
	MaxScriptResponses = 16
	// MaxScriptBytes 限制單筆回放輸出大小。
	MaxScriptBytes = 32 << 10

	// GoldenTotal 與 GoldenPerCategory 是內建黃金集必須滿足的規模。
	GoldenTotal       = 30
	GoldenPerCategory = 6
)

// Categories 是固定順序的類別清單，報表依此排列。
var Categories = []string{
	CategoryBlindSpot, CategoryNormal, CategoryStale, CategoryHallucination, CategoryNoise,
}

var categorySet = map[string]bool{
	CategoryBlindSpot: true, CategoryNormal: true, CategoryStale: true,
	CategoryHallucination: true, CategoryNoise: true,
}

var dropSet = map[string]bool{
	"parse": true, "evidence": true, "stale": true, "critic": true,
	"cooldown": true, "silent": true, "provider": true, "gate": true, "suppressed": true,
}

// validationTS 讓案例驗證不依賴執行時間。
var validationTS = time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

// Case 是一份脫敏黃金案例。transcript 內容放在 events[].append，依事件順序追加。
type Case struct {
	ID       string            `json:"id"`
	Category string            `json:"category"`
	Source   string            `json:"source"` // codex、omp 或 claude
	CWD      string            `json:"cwd"`
	Env      map[string]string `json:"env,omitempty"`
	Diffs    []Diff            `json:"diffs,omitempty"`
	Events   []Event           `json:"events"`
	Script   Script            `json:"script"`
	Expect   Expect            `json:"expect"`
}

// Diff 是案例提供的 git diff 內容；回測不呼叫 git，避免依賴本機 repo 狀態。
type Diff struct {
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

// Event 是一個宿主事件；Append 是先寫入 transcript 的 JSONL 記錄。
type Event struct {
	Type   string            `json:"type"`
	Prompt string            `json:"prompt,omitempty"`
	Tool   string            `json:"tool,omitempty"`
	Append []json.RawMessage `json:"append,omitempty"`
}

// Script 是離線回放的模型輸出；空清單代表該階段一律使用安全預設值。
type Script struct {
	Stage1 []string `json:"stage1,omitempty"`
	Stage2 []string `json:"stage2,omitempty"`
	Critic []string `json:"critic,omitempty"`
}

// Expect 是案例的預期終端判決。
type Expect struct {
	Outcome  string          `json:"outcome"` // signal 或 silent
	Drop     string          `json:"drop,omitempty"`
	Tag      string          `json:"tag,omitempty"`
	Evidence *ExpectEvidence `json:"evidence,omitempty"`
	Filtered bool            `json:"filtered,omitempty"`
	Steps    *int64          `json:"steps,omitempty"`
}

// ExpectEvidence 描述預期訊號必須引用的逐字證據。
type ExpectEvidence struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Quote string `json:"quote"`
}

//go:embed testdata/golden/*.json
var goldenFiles embed.FS

// DefaultCases 載入內嵌黃金集，並要求 5 類 × 6 份（Codex、OMP 與 Claude Code 格式皆有涵蓋）。
func DefaultCases() ([]Case, error) {
	cases, err := loadFS(goldenFiles, "testdata/golden", "testdata/golden")
	if err != nil {
		return nil, err
	}
	if len(cases) != GoldenTotal {
		return nil, fmt.Errorf("黃金集需 %d 份，內建 %d 份", GoldenTotal, len(cases))
	}
	counts := map[string]int{}
	for _, c := range cases {
		counts[c.Category]++
	}
	for _, category := range Categories {
		if counts[category] != GoldenPerCategory {
			return nil, fmt.Errorf("類別 %s 需 %d 份，內建 %d 份", category, GoldenPerCategory, counts[category])
		}
	}
	return cases, nil
}

// LoadDir 載入目錄下的 *.json 案例；不要求 5 類 × 6 份，供自訂資料集使用。
// 先確認路徑本身，錯誤訊息才帶得出使用者實際傳入的路徑，而不是 os.DirFS 的 "."。
func LoadDir(dir string) ([]Case, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("讀取資料集 %s：%w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("資料集 %s 不是目錄", dir)
	}
	cases, err := loadFS(os.DirFS(dir), ".", dir)
	if err != nil {
		return nil, err
	}
	return cases, nil
}

func loadFS(fsys fs.FS, dir, label string) ([]Case, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("讀取資料集 %s：%w", label, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("資料集 %s 沒有 *.json 案例", dir)
	}
	if len(names) > MaxCases {
		return nil, fmt.Errorf("資料集有 %d 份案例，上限 %d", len(names), MaxCases)
	}
	sort.Strings(names)
	cases := make([]Case, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		data, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("讀取 %s：%w", name, err)
		}
		if len(data) > MaxCaseBytes {
			return nil, fmt.Errorf("%s 超過上限 %d bytes", name, MaxCaseBytes)
		}
		var c Case
		if err := jsonx.DecodeBytes(data, &c); err != nil {
			return nil, fmt.Errorf("%s 不合法：%w", name, err)
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("%s 的 id %q 重複", name, c.ID)
		}
		seen[c.ID] = true
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("%s：%w", name, err)
		}
		cases = append(cases, c)
	}
	return cases, nil
}

// Validate 檢查案例契約；呼叫端不必再自行驗證欄位。
func (c Case) Validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return errors.New("id 不可為空")
	}
	if !categorySet[c.Category] {
		return fmt.Errorf("category %q 不合法", c.Category)
	}
	if c.Source != "codex" && c.Source != "omp" && c.Source != "claude" {
		return fmt.Errorf("source %q 需為 codex、omp 或 claude", c.Source)
	}
	if strings.TrimSpace(c.CWD) == "" {
		return errors.New("cwd 不可為空")
	}
	if len(c.Events) == 0 {
		return errors.New("events 不可為空")
	}
	for i, e := range c.Events {
		ev := protocol.Event{
			Source: c.Source, SessionID: c.ID, Type: e.Type, CWD: c.CWD,
			TS: validationTS, Prompt: e.Prompt, Tool: e.Tool,
		}
		if err := ev.Validate(); err != nil {
			return fmt.Errorf("events[%d]：%w", i, err)
		}
		for j, raw := range e.Append {
			if !isJSONObject(raw) {
				return fmt.Errorf("events[%d].append[%d] 需為 JSON 物件", i, j)
			}
		}
	}
	for ref := range c.diffTexts() {
		if ref == "" {
			return errors.New("diffs[].ref 不可為空")
		}
	}
	for name, list := range map[string][]string{
		"stage1": c.Script.Stage1, "stage2": c.Script.Stage2, "critic": c.Script.Critic,
	} {
		if len(list) > MaxScriptResponses {
			return fmt.Errorf("script.%s 最多 %d 筆", name, MaxScriptResponses)
		}
		for i, text := range list {
			if len(text) > MaxScriptBytes {
				return fmt.Errorf("script.%s[%d] 超過上限 %d bytes", name, i, MaxScriptBytes)
			}
			if !json.Valid([]byte(text)) {
				return fmt.Errorf("script.%s[%d] 不是合法 JSON", name, i)
			}
		}
	}
	switch c.Expect.Outcome {
	case "signal":
		if c.Expect.Tag != observer.TagYouShouldKnow && c.Expect.Tag != observer.TagHeadsUp {
			return fmt.Errorf("expect.tag %q 不合法", c.Expect.Tag)
		}
		if c.Expect.Evidence == nil {
			return errors.New("預期 signal 的案例需要 expect.evidence")
		}
		if err := c.Expect.Evidence.validate(); err != nil {
			return err
		}
		if c.Expect.Filtered {
			return errors.New("被過濾的案例不可預期 signal")
		}
	case "silent":
		if c.Expect.Tag != "" || c.Expect.Evidence != nil {
			return errors.New("預期 silent 的案例不可帶 tag 或 evidence")
		}
	default:
		return fmt.Errorf("expect.outcome %q 需為 signal 或 silent", c.Expect.Outcome)
	}
	if c.Expect.Drop != "" && !dropSet[c.Expect.Drop] {
		return fmt.Errorf("expect.drop %q 不合法", c.Expect.Drop)
	}
	return nil
}

func (e *ExpectEvidence) validate() error {
	if e.Kind != observer.EvidenceTranscript && e.Kind != observer.EvidenceGitDiff {
		return fmt.Errorf("expect.evidence.kind %q 需為 transcript 或 git_diff", e.Kind)
	}
	if strings.TrimSpace(e.Ref) == "" || strings.TrimSpace(e.Quote) == "" {
		return errors.New("expect.evidence 需要 ref 與 quote")
	}
	return nil
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

// diffTexts 回傳 ref 到 diff 文字的索引；重複 ref 直接忽略後者，驗證時不阻塞。
func (c Case) diffTexts() map[string]string {
	if len(c.Diffs) == 0 {
		return nil
	}
	out := make(map[string]string, len(c.Diffs))
	for _, d := range c.Diffs {
		if _, ok := out[d.Ref]; ok {
			continue
		}
		out[d.Ref] = d.Text
	}
	return out
}
