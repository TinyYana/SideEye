package gui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
)

func testCard(tag, sev, attr string) ledger.Card {
	return ledger.Card{SessionID: "s1", CWD: "/w", Signal: observer.Stage2{
		Status: observer.StatusSignal, Tag: tag, Attribution: attr, Severity: sev, Mood: pet.Alert,
		TopicKey: "t", HookLine: "測試沒跑", Title: "跳過了 migration 測試", ExplainMD: " migration 像搬家前先量尺寸 ",
		VerifyAction: "go test ./db/...",
		Evidence:     []observer.Evidence{{Kind: observer.EvidenceTranscript, Ref: "STEP 8", Quote: "skip db tests"}},
	}}
}

func TestCardModelFollowsDesignOrderAndLabels(t *testing.T) {
	m := NewCardModel(testCard(observer.TagHeadsUp, "medium", observer.AttrMainAgent))
	if m.Title != "跳過了 migration 測試" || m.TagLabel != "留意" || m.Attribution != "主 Agent 決定" ||
		m.Explain != "migration 像搬家前先量尺寸" || m.Verify != "go test ./db/..." {
		t.Fatalf("model = %+v", m)
	}
	if len(m.Evidence) != 1 || m.Evidence[0] != (EvidenceLine{Ref: "STEP 8", Quote: "skip db tests"}) {
		t.Fatalf("證據必須逐字保留：%+v", m.Evidence)
	}
	if m.Marker.Token != pet.TokAmber9 || m.Marker.Square || m.TagTextToken != pet.TokAmber11 {
		t.Errorf("heads_up 用 amber 圓點：%+v", m.Marker)
	}
	k := NewCardModel(testCard(observer.TagYouShouldKnow, "low", observer.AttrUser))
	if k.TagLabel != "該知道" || k.Attribution != "使用者決定" || k.Marker.Token != pet.TokCyan9 || k.TagTextToken != pet.TokCyan11 {
		t.Errorf("you_should_know：%+v", k)
	}
	h := NewCardModel(testCard(observer.TagHeadsUp, "high", observer.AttrShared))
	if h.Marker.Token != pet.TokTomato9 || !h.Marker.Square || h.Attribution != "雙方共同決定" {
		t.Errorf("高嚴重度要換色也換形狀：%+v", h)
	}
	c := testCard(observer.TagHeadsUp, "low", observer.AttrUser)
	c.Signal.VerifyAction = ""
	if NewCardModel(c).Verify != "" {
		t.Error("沒有 verify_action 時整段不顯示")
	}
}

func TestFeedbackButtonsMatchSpec(t *testing.T) {
	want := []struct {
		label string
		act   ledger.Action
	}{{"歸檔", ledger.Archive}, {"我原本就知道", ledger.KnewThis}, {"這是誤報", ledger.FalsePositive}, {"忽略", ledger.Dismiss}}
	for i, w := range want {
		if FeedbackButtons[i].Label != w.label || FeedbackButtons[i].Action != w.act || !w.act.Valid() {
			t.Errorf("按鈕 %d：%+v", i, FeedbackButtons[i])
		}
	}
}

func TestBubbleForUsesHookLine(t *testing.T) {
	b := BubbleFor(testCard(observer.TagHeadsUp, "high", observer.AttrUser))
	if b.Text != "測試沒跑" || b.SessionID != "s1" || b.Mood != pet.Alert || b.Accent() != pet.TokTomato9 {
		t.Errorf("bubble = %+v", b)
	}
}

func TestCanvasRectScalesIntoCharacterBox(t *testing.T) {
	r := canvasRect(pet.Rect{X: 0, Y: 0, W: 512, H: 512}, 0, 0)
	if r.X != pet.CharX || r.Y != pet.CharY || r.W != pet.CharSize || r.H != pet.CharSize {
		t.Errorf("整張畫布應鋪滿角色框：%+v", r)
	}
}

func TestUIColorResolvesTokenAndAlpha(t *testing.T) {
	c := uiColor(pet.TokSlate12, true, 0.5)
	want := pet.Resolve(pet.TokSlate12, true)
	if c.R != want.R || c.G != want.G || c.B != want.B || c.A == 0 || c.A == 255 {
		t.Errorf("色值 %+v 對 %+v", c, want)
	}
}

// 審美紅線：介面文案不用中點或項目圓點，短中文句尾不加句號。
// 掃描 internal/gui 與 internal/pet 的非測試原始碼中，含中文的字串字面值。
func TestUICopyFollowsDesignRules(t *testing.T) {
	for _, dir := range []string{".", "../pet"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			af, err := parser.ParseFile(fset, f, nil, 0) // 註解不是介面文案，不解析
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(af, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil || !hasHan(s) {
					return true
				}
				if strings.ContainsAny(s, "·•・") {
					t.Errorf("%s：%q 含中點或項目圓點", fset.Position(lit.Pos()), s)
				}
				if strings.HasSuffix(s, "。") && utf8.RuneCountInString(s) <= 30 {
					t.Errorf("%s：%q 短中文句尾不加句號", fset.Position(lit.Pos()), s)
				}
				return true
			})
		}
	}
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// 審美紅線：無理由米白背景、紫漸層、左側色條。色票只有 DESIGN_SYSTEM.md 第 2 節的 token，
// 這裡確認程式碼沒有直接寫 ui.Hex 或漸層，所有顏色都經過 pet.Resolve。
func TestNoAdHocColorsOrGradients(t *testing.T) {
	for _, f := range []string{"app.go", "card.go", "paint.go"} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"ui.Hex(", "Gradient", "BorderStartWidth", "ui.Oklch("} {
			if strings.Contains(string(data), banned) {
				t.Errorf("%s 不得使用 %s", f, banned)
			}
		}
	}
}
