// Package observer 擁有雙階段審查的輸出契約、prompt 組裝、Layer 2 確定性閘門與 Layer 3 Critic。
// LLM 輸出是未知輸入，只能經過這裡的 Parse 才進入系統。
package observer

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/jsonx"
	"github.com/TinyYana/SideEye/internal/pet"
)

const (
	MaxWatchlist   = 3
	MaxHookRunes   = 40 // 氣泡一行放得下；超過代表模型沒在濃縮
	MaxMurmurRunes = 24 // 回合結束輕量角色碎念上限，保持一眼讀完、不帶句尾句號
	// MaxOutputBytes 限制單次模型輸出，超過視為不合法。
	MaxOutputBytes = 256 << 10

	StatusSilent = "silent" // 沒有值得打斷的事，其餘欄位全部忽略
	StatusSignal = "signal"

	TagYouShouldKnow = "you_should_know" // 補齊底層概念與心智模型
	TagHeadsUp       = "heads_up"        // 揭露主 Agent 未明說的隱性決策、代價或跳過的驗證

	AttrUser      = "user"
	AttrMainAgent = "main_agent"
	AttrShared    = "shared"

	EvidenceTranscript = "transcript"
	EvidenceGitDiff    = "git_diff"
)

// WatchItem 是 Stage 1 在使用者送出 prompt 後產出的內部關注點，不直接給使用者看。
type WatchItem struct {
	ID      string `json:"id"`
	Concern string `json:"concern"`
	Risk    string `json:"risk"` // low 或 high
}

// Stage1 是 prompt_submit 階段的輸出。HighRisk 只會讓桌寵切 side_eye 微表情，不彈氣泡。
type Stage1 struct {
	Watchlist []WatchItem `json:"watchlist"`
	HighRisk  bool        `json:"high_risk"`
}

// Evidence 是可被 Go 閘門回頭比對原文的證據；Quote 必須逐字出現在 Ref 指到的來源。
type Evidence struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`   // 例如 "STEP 7" 或檔案路徑
	Quote string `json:"quote"` // 逐字引用
}

// Stage2 是增量審查的標準輸出。
// status 為 silent 時可附帶可選的 murmur（回合結束輕量角色點評）與非告警 mood，完全向後相容既有 {"status":"silent"}。
type Stage2 struct {
	Status               string     `json:"status"`
	Murmur               string     `json:"murmur,omitempty"`
	Tag                  string     `json:"tag,omitempty"`
	Attribution          string     `json:"attribution,omitempty"`
	Severity             string     `json:"severity,omitempty"`
	Mood                 pet.Mood   `json:"mood,omitempty"`
	TopicKey             string     `json:"topic_key,omitempty"`
	HookLine             string     `json:"hook_line,omitempty"`
	Title                string     `json:"title,omitempty"`
	ExplainMD            string     `json:"explain_md,omitempty"`
	VerifyAction         string     `json:"verify_action,omitempty"`
	Evidence             []Evidence `json:"evidence,omitempty"`
	ResolvedWatchlistIDs []string   `json:"resolved_watchlist_ids,omitempty"`
}

func decode(data []byte, v any) error {
	if len(data) > MaxOutputBytes {
		return fmt.Errorf("輸出超過上限 %d bytes", MaxOutputBytes)
	}
	if err := jsonx.DecodeBytes(data, v); err != nil {
		return fmt.Errorf("JSON 不合法：%w", err)
	}
	return nil
}

// ParseStage1 解析並驗證 Stage 1 輸出。
func ParseStage1(data []byte) (*Stage1, error) {
	var s Stage1
	if err := decode(data, &s); err != nil {
		return nil, err
	}
	if len(s.Watchlist) > MaxWatchlist {
		return nil, fmt.Errorf("watchlist 最多 %d 項，收到 %d", MaxWatchlist, len(s.Watchlist))
	}
	seen := map[string]bool{}
	for i, w := range s.Watchlist {
		switch {
		case w.ID == "" || seen[w.ID]:
			return nil, fmt.Errorf("watchlist[%d].id 需為非空且不重複", i)
		case strings.TrimSpace(w.Concern) == "":
			return nil, fmt.Errorf("watchlist[%d].concern 不可為空", i)
		case w.Risk != "low" && w.Risk != "high":
			return nil, fmt.Errorf("watchlist[%d].risk 需為 low 或 high", i)
		}
		seen[w.ID] = true
	}
	return &s, nil
}

// ParseStage2 解析並驗證 Stage 2 輸出。精準優先：signal 沒有逐字證據就整筆拒絕。
func ParseStage2(data []byte) (*Stage2, error) {
	var s Stage2
	if err := decode(data, &s); err != nil {
		return nil, err
	}
	switch s.Status {
	case StatusSilent:
		s.Murmur = NormalizeMurmur(s.Murmur)
		if s.Mood != pet.Calm && s.Mood != pet.SideEye {
			s.Mood = ""
		}
		return &s, nil
	case StatusSignal:
		s.Murmur = ""
	default:
		return nil, fmt.Errorf("status %q 需為 %s 或 %s", s.Status, StatusSilent, StatusSignal)
	}
	if err := s.validateSignal(); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *Stage2) validateSignal() error {
	if s.Tag != TagYouShouldKnow && s.Tag != TagHeadsUp {
		return fmt.Errorf("tag %q 需為 %s 或 %s", s.Tag, TagYouShouldKnow, TagHeadsUp)
	}
	if s.Attribution != AttrUser && s.Attribution != AttrMainAgent && s.Attribution != AttrShared {
		return fmt.Errorf("attribution %q 需為 user、main_agent 或 shared", s.Attribution)
	}
	if s.Severity != "low" && s.Severity != "medium" && s.Severity != "high" {
		return fmt.Errorf("severity %q 需為 low、medium 或 high", s.Severity)
	}
	if !s.Mood.Valid() {
		return fmt.Errorf("mood %q 不合法", s.Mood)
	}
	for name, v := range map[string]string{"topic_key": s.TopicKey, "hook_line": s.HookLine, "title": s.Title, "explain_md": s.ExplainMD} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("signal 需要 %s", name)
		}
	}
	if n := utf8.RuneCountInString(s.HookLine); n > MaxHookRunes {
		return fmt.Errorf("hook_line %d 字，上限 %d", n, MaxHookRunes)
	}
	if s.Tag == TagHeadsUp && strings.TrimSpace(s.VerifyAction) == "" {
		return errors.New("heads_up 需要 verify_action，讓使用者知道怎麼查證")
	}
	if len(s.Evidence) == 0 {
		return errors.New("signal 需要至少一筆 evidence")
	}
	for i, e := range s.Evidence {
		if err := ValidateEvidence(e); err != nil {
			return fmt.Errorf("evidence[%d]: %w", i, err)
		}
	}
	return nil
}

// cannedMurmurs 是禁止出現的萬用罐頭廢話。寧可靜默，也不讓角色吐空話。
var cannedMurmurs = map[string]bool{
	"辛苦了": true, "繼續加油": true, "加油": true, "一切正常": true,
	"沒有問題": true, "沒問題": true, "做得很好": true, "很棒": true,
	"太棒了": true, "不錯": true, "不錯喔": true, "幹得好": true,
	"沒事": true, "一切順利": true, "正常運作": true, "完成了": true,
}

// NormalizeMurmur 清洗並驗證回合結束的輕量角色點評：收斂空白、去除句尾句號、
// 擋下萬用罐頭廢話與超過 MaxMurmurRunes 的長句。不符條件回傳空字串，不讓靜默回合變解析失敗。
func NormalizeMurmur(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	s = strings.TrimRight(s, "。.")
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > MaxMurmurRunes {
		return ""
	}
	bare := strings.Trim(s, "！!～~，,、？? ")
	if bare == "" || cannedMurmurs[bare] {
		return ""
	}
	return s
}

// ValidateEvidence 檢查單筆證據是否符合 Stage 2 契約：合法 kind、非空 ref 與 quote，
// quote 扣除稽核樣板後至少 MinEvidenceQuoteRunes 個非空白字元。帳本統計重複觸發時沿用同一規則。
func ValidateEvidence(e Evidence) error {
	if e.Kind != EvidenceTranscript && e.Kind != EvidenceGitDiff {
		return fmt.Errorf("kind %q 需為 transcript 或 git_diff", e.Kind)
	}
	if e.Ref == "" || strings.TrimSpace(e.Quote) == "" {
		return errors.New("需要 ref 與 quote")
	}
	if _, ok := quoteForMatch(e); !ok {
		return fmt.Errorf("quote 需至少 %d 個非空白字元，且不得只含稽核樣板", MinEvidenceQuoteRunes)
	}
	return nil
}
