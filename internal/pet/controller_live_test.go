package pet

import (
	"testing"
	"time"
)

// moodSpy 記下 Controller 實際交給 renderer 的 mood，驗證「畫成什麼」而不只是狀態機的 mood。
type moodSpy struct {
	CharacterRenderer
	last Mood
}

func (s *moodSpy) Render(in RenderInput) Frame {
	s.last = in.Mood
	return s.CharacterRenderer.Render(in)
}

func liveHarness() (*harness, *moodSpy) {
	h := newHarness()
	spy := &moodSpy{CharacterRenderer: NewOrbRenderer(1)}
	h.c.cfg.Renderer = spy
	return h, spy
}

func TestWorkingShowsSideEyeThenSettlesToCalm(t *testing.T) {
	h, spy := liveHarness()
	h.c.Paint(h.at(0), 0, 0, false)
	if spy.last != Calm {
		t.Fatalf("沒事時畫 calm：%s", spy.last)
	}
	h.c.Activity("s1", ActWorking, h.at(time.Second))
	v := h.c.Paint(h.at(time.Second), 0, 0, false)
	if spy.last != SideEye || v.Bubble.Visible {
		t.Fatalf("工作中應畫側看且不出氣泡：mood=%s bubble=%+v", spy.last, v.Bubble)
	}
	if h.c.m.Tick(h.at(time.Second)) != Calm {
		t.Fatal("專注不該改動 mood 狀態機")
	}
	// 回合結束：緩衝內仍是側看（連續兩輪不閃爍），過了就回 calm。
	h.c.Activity("s1", ActFinished, h.at(2*time.Second))
	h.c.Paint(h.at(2*time.Second+FinishGrace/2), 0, 0, false)
	if spy.last != SideEye {
		t.Fatalf("緩衝內應維持側看：%s", spy.last)
	}
	h.c.Paint(h.at(2*time.Second+FinishGrace+time.Millisecond), 0, 0, false)
	if spy.last != Calm {
		t.Fatalf("緩衝後應回 calm：%s", spy.last)
	}
	// 緩衝內又來新一輪：重新計時。
	h.c.Activity("s1", ActWorking, h.at(10*time.Second))
	h.c.Activity("s1", ActFinished, h.at(10*time.Second))
	h.c.Activity("s1", ActWorking, h.at(10*time.Second+100*time.Millisecond))
	h.c.Paint(h.at(10*time.Second+time.Second), 0, 0, false)
	if spy.last != SideEye {
		t.Fatalf("新一輪應重新專注：%s", spy.last)
	}
}

func TestWorkingExpiresWithoutFurtherEvents(t *testing.T) {
	h, spy := liveHarness()
	h.c.Activity("s1", ActWorking, h.at(0))
	v := h.c.Paint(h.at(time.Second), 0, 0, false)
	if v.Next == 0 || v.Next > WorkingTTL {
		t.Fatalf("專注到期要有人喚醒，Next=%v", v.Next)
	}
	h.c.Paint(h.at(WorkingTTL+time.Second), 0, 0, false)
	if spy.last != Calm {
		t.Fatalf("事件中斷後逾時應自己回 calm：%s", spy.last)
	}
}

func TestSessionLeftAndMultipleSessions(t *testing.T) {
	h, spy := liveHarness()
	h.c.Activity("a", ActWorking, h.at(0))
	h.c.Activity("b", ActWorking, h.at(0))
	h.c.Activity("a", ActLeft, h.at(time.Second))
	h.c.Paint(h.at(2*time.Second), 0, 0, false)
	if spy.last != SideEye {
		t.Fatalf("還有別的 session 在工作時維持側看：%s", spy.last)
	}
	h.c.Activity("b", ActLeft, h.at(3*time.Second))
	h.c.Paint(h.at(3*time.Second), 0, 0, false)
	if spy.last != Calm {
		t.Fatalf("全部離開後回 calm：%s", spy.last)
	}
}

// 正式提示優先：專注不會把 curious 或 alert 沖掉，氣泡與卡片照常運作。
func TestWorkingNeverOverridesFormalSignal(t *testing.T) {
	h, spy := liveHarness()
	h.c.Activity("s1", ActWorking, h.at(0))
	h.c.Show(bubble(Alert), h.at(time.Second))
	h.c.Activity("s1", ActWorking, h.at(2*time.Second))
	v := h.c.Paint(h.at(3*time.Second), 0, 0, false)
	if spy.last != Alert || !v.Bubble.Visible || !v.Bubble.Interactive || v.Bubble.Text != "測試沒跑" {
		t.Fatalf("alert 不該被專注蓋掉：mood=%s bubble=%+v", spy.last, v.Bubble)
	}
	h.c.Activity("s1", ActFinished, h.at(4*time.Second))
	h.c.Paint(h.at(5*time.Second), 0, 0, false)
	if spy.last != Alert {
		t.Fatalf("回合結束也不該讓 alert 變 calm：%s", spy.last)
	}
	if !h.c.Click(h.at(5 * time.Second)) {
		t.Fatal("alert 氣泡仍可點開卡片")
	}
}

func TestNoteAutoHidesAndNeverInteractive(t *testing.T) {
	h, spy := liveHarness()
	h.c.Notice("我在右下角看著，有事會叫你", false, h.at(0))
	v := h.c.Paint(h.at(time.Second), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Interactive || v.Bubble.Alpha != 1 || v.Bubble.Text != "我在右下角看著，有事會叫你" {
		t.Fatalf("便箋應顯示、不可互動：%+v", v.Bubble)
	}
	if spy.last != Calm {
		t.Fatalf("不帶側目時畫 calm：%s", spy.last)
	}
	if rects, _ := h.c.Region(); len(rects) != len(CharacterRegion()) {
		t.Fatal("便箋不可進輸入區域，點擊要穿透")
	}
	if h.c.Click(h.at(time.Second)) {
		t.Fatal("點便箋不可開卡片")
	}
	if v := h.c.Paint(h.at(NoteHold-50*time.Millisecond), 0, 0, false); !v.Bubble.Visible || v.Bubble.Alpha >= 1 {
		t.Fatalf("結束前應淡出：%+v", v.Bubble)
	}
	if v := h.c.Paint(h.at(NoteHold+time.Millisecond), 0, 0, false); v.Bubble.Visible {
		t.Fatalf("約 3 秒後應自動消失：%+v", v.Bubble)
	}
}

func TestNoteGlanceAndYieldsToFormalBubble(t *testing.T) {
	h, spy := liveHarness()
	h.c.Notice("連線正常", true, h.at(0))
	h.c.Paint(h.at(time.Second), 0, 0, false)
	if spy.last != SideEye {
		t.Fatalf("ping 便箋應側目：%s", spy.last)
	}
	h.c.Paint(h.at(NoteHold+time.Second), 0, 0, false)
	if spy.last != Calm {
		t.Fatalf("便箋結束後回 calm：%s", spy.last)
	}
	// 正式提示出現時便箋讓路；進行中的正式提示不被便箋蓋掉。
	h.c.Notice("連線正常", true, h.at(10*time.Second))
	h.c.Show(bubble(Curious), h.at(11*time.Second))
	v := h.c.Paint(h.at(12*time.Second), 0, 0, false)
	if v.Bubble.Text != "測試沒跑" || !v.Bubble.Interactive {
		t.Fatalf("正式氣泡應取代便箋：%+v", v.Bubble)
	}
	h.c.Notice("連線正常", true, h.at(12*time.Second))
	v = h.c.Paint(h.at(13*time.Second), 0, 0, false)
	if v.Bubble.Text != "測試沒跑" {
		t.Fatalf("正式氣泡進行中便箋不可蓋掉它：%+v", v.Bubble)
	}
}

// Detail Card 開著時使用者正在讀證據：便箋與專注的側看都不能打斷，卡片關掉後才恢復。
func TestOpenCardBlocksNoticeAndWorkingGlance(t *testing.T) {
	h, spy := liveHarness()
	h.c.Show(bubble(Curious), h.at(0))
	if !h.c.Click(h.at(time.Second)) || !h.c.CardOpen() {
		t.Fatal("測試前提：點氣泡要開卡片")
	}
	// 卡片開著才來的專注：記帳，但不畫側看。
	h.c.Activity("s1", ActWorking, h.at(2*time.Second))
	h.c.Paint(h.at(3*time.Second), 0, 0, false)
	if spy.last == SideEye {
		t.Fatalf("卡片開著不該畫側看：%s", spy.last)
	}
	// 啟動、ping 便箋（含側目）一律不顯示、不排隊。
	h.c.Notice("連線正常，我在右下角看著了", true, h.at(4*time.Second))
	v := h.c.Paint(h.at(4*time.Second+100*time.Millisecond), 0, 0, false)
	if v.Bubble.Visible || spy.last == SideEye {
		t.Fatalf("卡片開著不該顯示便箋或側目：bubble=%+v mood=%s", v.Bubble, spy.last)
	}
	// 卡片關閉後：被擋掉的便箋不補播；專注仍在，恢復側看。
	h.c.CardClosed(CloseEsc)
	v = h.c.Paint(h.at(5*time.Second), 0, 0, false)
	if v.Bubble.Visible {
		t.Fatalf("被擋掉的便箋不該在關卡片後補播：%+v", v.Bubble)
	}
	if spy.last != SideEye {
		t.Fatalf("卡片關閉後專注應恢復側看：%s", spy.last)
	}
	h.c.Notice("之後的便箋照常顯示", false, h.at(6*time.Second))
	if v := h.c.Paint(h.at(6*time.Second+100*time.Millisecond), 0, 0, false); !v.Bubble.Visible {
		t.Fatal("卡片關閉後便箋恢復顯示")
	}
}

func TestMurmurAutoHidesWithoutDotAndYieldsToAlert(t *testing.T) {
	h, spy := liveHarness()
	h.c.Murmur("測試跑綠了，這刀改得還算老實", h.at(0))
	v := h.c.Paint(h.at(time.Second), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Interactive || v.Bubble.Accent != "" || v.Bubble.Text != "測試跑綠了，這刀改得還算老實" {
		t.Fatalf("murmur 應可見、無警告點且不可互動：%+v", v.Bubble)
	}
	if spy.last != Calm {
		t.Fatalf("murmur 不應拉高 mood：%s", spy.last)
	}
	if h.c.Click(h.at(time.Second)) {
		t.Fatal("點 murmur 不可開 Detail Card")
	}
	if v := h.c.Paint(h.at(MurmurHold+time.Millisecond), 0, 0, false); v.Bubble.Visible {
		t.Fatalf("murmur 4.5s 後應自動淡出：%+v", v.Bubble)
	}
	// 有未讀 alert 時 murmur 讓路
	h.c.Show(bubble(Alert), h.at(10*time.Second))
	h.c.Murmur("不該蓋過警告", h.at(11*time.Second))
	v = h.c.Paint(h.at(12*time.Second), 0, 0, false)
	if v.Bubble.Text != "測試沒跑" || !v.Bubble.Interactive {
		t.Fatalf("alert 期間 murmur 不可覆蓋：%+v", v.Bubble)
	}
}
