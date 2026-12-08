// Package gui 是原生桌寵的 mygo 與 mygoui 綁定：透明的桌寵視窗（角色加短氣泡）與點擊才開的 Detail Card 視窗。
// 版面、節流、輸入區域與焦點歸還的邏輯在 internal/pet，這裡只負責把它們畫出來、接上視窗事件。
// 本檔是不依賴 ui 的文案與資料模型，可在無頭環境測試。
package gui

import (
	"math"
	"strings"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
)

// 介面文案。短句不加句號，不用中點或項目圓點（docs/DESIGN_SYSTEM.md 第 3 節）。
const (
	labelYouShouldKnow = "該知道"
	labelHeadsUp       = "留意"
	sectionAttribution = "歸屬"
	sectionExplain     = "說明"
	sectionVerify      = "怎麼查證"
	sectionEvidence    = "證據"
)

// FeedbackButtons 是 Detail Card 底部固定的四個動作，順序與 docs/SPEC.md 第 6 節一致。
var FeedbackButtons = [4]struct {
	Label  string
	Action ledger.Action
}{
	{"歸檔", ledger.Archive},
	{"我原本就知道", ledger.KnewThis},
	{"這是誤報", ledger.FalsePositive},
	{"忽略", ledger.Dismiss},
}

var attribution = map[string]string{
	observer.AttrUser:      "使用者決定",
	observer.AttrMainAgent: "主 Agent 決定",
	observer.AttrShared:    "雙方共同決定",
}

// Marker 是標題列的語意標記點。高嚴重度除了 tomato 色，形狀也從圓形改成方形，狀態不只靠顏色。
type Marker struct {
	Token  pet.Token
	Square bool
}

// EvidenceLine 是一筆逐字證據。
type EvidenceLine struct{ Ref, Quote string }

// CardModel 是 Detail Card 顯示的內容，段落順序固定：標題與標籤、歸屬、說明、怎麼查證、證據。
type CardModel struct {
	Title        string
	TagLabel     string
	TagTextToken pet.Token // 標籤字用 11 階，標記點用 9 階
	Marker       Marker
	Attribution  string
	Explain      string
	Verify       string // 沒有時為空，整段不顯示
	Evidence     []EvidenceLine
}

// NewCardModel 把已通過全部防線的訊號整理成卡片內容。
func NewCardModel(c ledger.Card) CardModel {
	s := c.Signal
	m := CardModel{
		Title:       strings.TrimSpace(s.Title),
		Attribution: attribution[s.Attribution],
		Explain:     strings.TrimSpace(s.ExplainMD),
		Verify:      strings.TrimSpace(s.VerifyAction),
	}
	switch s.Tag {
	case observer.TagYouShouldKnow:
		m.TagLabel, m.TagTextToken, m.Marker = labelYouShouldKnow, pet.TokCyan11, Marker{Token: pet.TokCyan9}
	default:
		m.TagLabel, m.TagTextToken, m.Marker = labelHeadsUp, pet.TokAmber11, Marker{Token: pet.TokAmber9}
	}
	if s.Severity == "high" { // 標記點與標籤字同為 tomato，不再紅方塊配橘黃字
		m.Marker, m.TagTextToken = Marker{Token: pet.TokTomato9, Square: true}, pet.TokTomato11
	}
	for _, ev := range s.Evidence {
		m.Evidence = append(m.Evidence, EvidenceLine{Ref: ev.Ref, Quote: ev.Quote})
	}
	return m
}

// BubbleFor 把訊號轉成氣泡資料。
func BubbleFor(c ledger.Card) pet.Bubble {
	s := c.Signal
	return pet.Bubble{SessionID: c.SessionID, Text: s.HookLine, Mood: s.Mood, Tag: s.Tag, Severity: s.Severity}
}

// CardHeight 依內容估出卡片視窗高度（DIP），限制在 pet.CardMinH 與 pet.CardH 之間；
// 超長內容靠卡片內捲動。字寬以全形一個字級、半形 0.55 個字級估算，估不準時最差是捲動或底部略有空白。
func CardHeight(m CardModel) int {
	const (
		contentW = pet.CardW - 2*20
		gap      = 14
		fixed    = 2*20 + 22 + 1 + 36 + 4*gap // 上下內距、標題列、兩條細線、按鈕列、五個區塊的四個間距
	)
	lines := func(s string, size float32) int {
		n := 0
		for _, para := range strings.Split(s, "\n") {
			var w float32
			for _, r := range para {
				if r < 0x2E80 {
					w += size * 0.55
				} else {
					w += size
				}
			}
			n += max(1, int(math.Ceil(float64(w/contentW))))
		}
		return n
	}
	h := fixed
	section := func(body int) { h += gap + int(sizeSmall*1.5) + 4 + body }
	section(lines(m.Attribution, sizeBody) * 21)
	section(lines(m.Explain, sizeBody) * 21)
	if m.Verify != "" {
		section(lines(m.Verify, sizeBody) * 21)
	}
	ev := 0
	for _, e := range m.Evidence {
		ev += lines(e.Ref, sizeSmall)*18 + lines(e.Quote, sizeBody)*21
	}
	section(ev)
	return pet.ClampCardH(h)
}
