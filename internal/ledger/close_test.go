package ledger

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// 背景 Apply 與讀取跑到一半時 Close：不可資料競爭、不可 nil 解參考；
// Close 回來之後的呼叫一律回已關閉錯誤，成功的 Apply 都留下帳本列與匯出檔。
func TestConcurrentCloseDuringApplyAndReads(t *testing.T) {
	e := open(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			act := []Action{Archive, KnewThis, FalsePositive, Dismiss}[i%4]
			e.l.Apply(ctx, card("t"), act)
			e.l.SuppressedTopics(ctx)
			e.l.ReviewEvery(ctx, "s1")
			e.l.Entries(ctx, "", 5)
		}(i)
	}
	wg.Add(1)
	go func() { defer wg.Done(); <-start; e.l.Close() }()
	close(start)
	wg.Wait()

	if _, err := e.l.Apply(ctx, card("t"), Archive); err == nil {
		t.Error("Close 後 Apply 應失敗")
	}
	if _, err := e.l.SuppressedTopics(ctx); err == nil {
		t.Error("Close 後 SuppressedTopics 應失敗")
	}
	if _, err := e.l.ReviewEvery(ctx, "s1"); err == nil {
		t.Error("Close 後 ReviewEvery 應失敗")
	}
	if _, err := e.l.Entries(ctx, "", 5); err == nil {
		t.Error("Close 後 Entries 應失敗")
	}
}

// Close 之後的 Apply 在拿檔鎖與寫檔之前就失敗，不能留下匯出檔。
func TestApplyAfterCloseWritesNothing(t *testing.T) {
	e := open(t)
	e.l.Close()
	for _, a := range []Action{Archive, FalsePositive} {
		if _, err := e.l.Apply(context.Background(), card("t"), a); err == nil {
			t.Fatalf("%s：關閉後應失敗", a)
		}
	}
	for _, d := range []string{"kb", "reg"} {
		if names, _ := os.ReadDir(filepath.Join(e.dir, d)); len(names) != 0 {
			t.Errorf("%s 不該有檔案：%v", d, names)
		}
	}
}

// 空白 topic_key 正規化後是空字串；寫進抑噪名單會變成萬用空鍵。
func TestApplyRejectsBlankSessionAndTopic(t *testing.T) {
	e := open(t)
	ctx := context.Background()
	for _, tc := range []struct{ session, topic string }{{"s1", "   "}, {"s1", "\t\n"}, {"  ", "t"}, {"", "t"}} {
		c := card(tc.topic)
		c.SessionID = tc.session
		if _, err := e.l.Apply(ctx, c, KnewThis); err == nil {
			t.Errorf("session=%q topic=%q 應被拒絕", tc.session, tc.topic)
		}
	}
	if keys, _ := e.l.SuppressedTopics(ctx); len(keys) != 0 {
		t.Errorf("抑噪名單不可出現空鍵：%q", keys)
	}
	if entries, _ := e.l.Entries(ctx, "", 10); len(entries) != 0 {
		t.Error("被拒絕的回饋不可留下帳本列")
	}
}

func TestRedactWindowsForwardSlashHomeAndGoogleKey(t *testing.T) {
	key := "AIza" + strings.Repeat("a1B_-", 7) // 4 + 35
	win := "C:" + "/Us" + "ers/someone/proj/main.go"
	got := Redact("open "+win+" with "+key, "", "")
	if strings.Contains(got, "someone") || strings.Contains(got, "AIza") {
		t.Errorf("沒有去識別化：%q", got)
	}
	if !strings.Contains(got, "~/proj/main.go") {
		t.Errorf("路徑尾端要保留：%q", got)
	}
	back := Redact(`C:\\`+`Us`+`ers\\someone\\x`, "", "")
	if strings.Contains(back, "someone") {
		t.Errorf("反斜線家目錄也要處理：%q", back)
	}
}
