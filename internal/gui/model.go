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
	sectionVerify      = "怎麼查證"
	detailsCollapsed   = "查看查證與證據 ▸"
	detailsExpanded    = "收合查證與證據 ▴"
)

// FeedbackButton 是回饋列的一個動作，內部值對應 ledger.Action。
type FeedbackButton struct {
	Label  string
	Action ledger.Action
}

// 回饋列分兩組，順序與 docs/SPEC.md 第 6 節一致。主要動作是實心鈕與柔和鈕，放在左側；
// 校準動作是無框文字連結，放在右側並與主要動作拉開距離，避免像問卷四選一。
var (
	FeedbackPrimary   = [2]FeedbackButton{{"歸檔", ledger.Archive}, {"忽略", ledger.Dismiss}}
	FeedbackCalibrate = [2]FeedbackButton{{"原本就知道", ledger.KnewThis}, {"誤報", ledger.FalsePositive}}
)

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

// CardModel 是 Detail Card 顯示的內容。預設只露出狀態列（標籤與歸屬）、標題與說明，
// 怎麼查證與證據收在可展開的折疊列裡。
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
	return pet.Bubble{FindingID: c.FindingID, AlertGen: c.AlertGen, SessionID: c.SessionID, Text: s.HookLine, Mood: s.Mood, Tag: s.Tag, Severity: s.Severity}
}

// HasDetails 回報是否有可展開的查證與證據。
func (m CardModel) HasDetails() bool { return m.Verify != "" || len(m.Evidence) > 0 }

// 卡片版面（DIP），card.go 的繪製與 CardHeight 的估算共用，兩邊不會各說各話。
const (
	cardPadX      = 18
	cardPadTop    = 12
	cardPadBot    = 14
	cardHeadH     = 24 // 狀態列與關閉鈕的高度，關閉鈕熱區 24x24
	cardHeadGap   = 8
	cardGapY      = 6  // 標題與說明的間距
	cardFoldGap   = 10 // 說明與折疊列的間距
	cardFoldH     = 20
	cardDetailGap = 12 // 展開後各段之間的間距
	cardFootGap   = 14
	cardFootH     = 28 // 回饋列高度，同 mygoui 小尺寸按鈕
	cardEvPadY    = 6
	cardEvPadX    = 10
	lineTitle     = 22
	lineBody      = 21
	lineSmall     = 18
)

// lineHeightFor 回傳字級對應的行高倍率，乘回字級就是上面的 line* 常數。
func lineHeightFor(size float32) float32 {
	switch size {
	case sizeTitle:
		return float32(lineTitle) / sizeTitle
	case sizeBody:
		return float32(lineBody) / sizeBody
	}
	return float32(lineSmall) / sizeSmall
}

// CardHeight 依內容與展開狀態估出卡片視窗高度（DIP），限制在 pet.CardMinH 與 pet.CardH 之間；
// 超長內容靠卡片內捲動（狀態列與回饋列固定）。字寬由 pet.TextWidth 估算，估不準時最差是捲動或底部略有空白。
func CardHeight(m CardModel, expanded bool) int {
	lines := func(s string, size float32, w float32) int {
		n := 0
		for _, para := range strings.Split(s, "\n") {
			n += max(1, int(math.Ceil(float64(pet.TextWidth(para, size)/w))))
		}
		return n
	}
	contentW := float32(pet.CardW - 2*cardPadX)
	h := 2 + cardPadTop + cardHeadH + cardHeadGap + cardFootGap + cardFootH + cardPadBot // 2 是上下邊框各 1
	h += lines(m.Title, sizeTitle, contentW)*lineTitle + cardGapY + lines(m.Explain, sizeBody, contentW)*lineBody
	if m.HasDetails() {
		h += cardFoldGap + cardFoldH
		if expanded {
			if m.Verify != "" {
				h += cardDetailGap + lineSmall + lines(m.Verify, sizeBody, contentW)*lineBody
			}
			for _, e := range m.Evidence {
				h += cardDetailGap + 2*cardEvPadY + lineSmall + lines(e.Quote, sizeBody, contentW-2*cardEvPadX)*lineBody
			}
		}
	}
	return pet.ClampCardH(h)
}
