package pet

import (
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// advance 依 Frame.Next 推進模擬時間並繪製，直到累計 total；回傳每一幀。
func advance(r CharacterRenderer, in RenderInput, total time.Duration) []Frame {
	var out []Frame
	f := r.Render(in)
	out = append(out, f)
	for at := time.Duration(0); at < total; {
		step := f.Next
		if step == 0 {
			step = ActiveInterval
		}
		at += step
		in.Delta = step
		f = r.Render(in)
		out = append(out, f)
	}
	return out
}

func restInput(m Mood) RenderInput { return RenderInput{Mood: m, ReduceMotion: true} }

// named 取出某元件標籤的全部 Op。
func named(f Frame, name string) []Op {
	var out []Op
	for _, o := range f.Ops {
		if o.Name == name {
			out = append(out, o)
		}
	}
	return out
}

func TestOrbRendererMinimalGeometryOnly(t *testing.T) {
	banned := map[string]bool{
		"head": true, "hair": true, "bang": true, "ear": true, "eye": true,
		"pupil": true, "catchlight": true, "lid": true, "lidline": true,
		"brow": true, "mouth": true, "cheek": true, "ahoge": true,
		"torso": true, "collar": true, "lapel": true, "hand": true, "shoe": true, "badge": true,
	}
	allowed := map[string]bool{"orb": true, "status_ring": true, "status_dot": true}

	inputs := []RenderInput{
		{Mood: Calm, ReduceMotion: true},
		{Mood: SideEye, ReduceMotion: true},
		{Mood: Curious, ReduceMotion: true, Talking: true, Delta: 80 * time.Millisecond},
		{Mood: Alert, ReduceMotion: true, Accent: TokTomato9},
		{Mood: Calm, Sleeping: true},
	}
	r := NewOrbRenderer(1)
	if r.Name() != "orb" {
		t.Fatalf("OrbRenderer.Name() = %q, want orb", r.Name())
	}
	for _, in := range inputs {
		f := r.Render(in)
		if len(f.Ops) != 3 {
			t.Fatalf("%+v: want 3 minimal orb ops, got %d", in, len(f.Ops))
		}
		if len(f.Retain) != 0 {
			t.Fatalf("%+v: OrbRenderer must retain 0 sprites, got %v", in, f.Retain)
		}
		for _, o := range f.Ops {
			if o.Kind != OpRect || o.R.W != o.R.H || o.Radius != o.R.W/2 {
				t.Fatalf("OrbRenderer must emit circular OpRect only: %+v", o)
			}
			if banned[o.Name] || !allowed[o.Name] {
				t.Fatalf("unexpected orb op name %q", o.Name)
			}
		}
		orb := named(f, "orb")
		if len(orb) != 1 || orb[0].Fill != TokBubbleBg || orb[0].Stroke != TokBubbleEdge {
			t.Fatalf("orb base must use dark Radix palette: %+v", orb)
		}
	}
}

func TestOrbBreathStaysCircular(t *testing.T) {
	r := NewOrbRenderer(1)
	check := func(f Frame) {
		t.Helper()
		for _, o := range f.Ops {
			if o.Kind != OpRect {
				t.Fatalf("unexpected op kind: %+v", o)
			}
			if math.Abs(float64(o.R.W-o.R.H)) > 1e-4 {
				t.Fatalf("%s stretched into ellipse: W=%v H=%v", o.Name, o.R.W, o.R.H)
			}
			if math.Abs(float64(o.Radius-o.R.W/2)) > 1e-4 {
				t.Fatalf("%s radius mismatch: R=%v W=%v", o.Name, o.Radius, o.R.W)
			}
		}
	}

	var sawScaled bool
	for _, f := range advance(r, RenderInput{Mood: Calm}, breathPeriod) {
		check(f)
		if orb := named(f, "orb")[0]; orb.R.W > 256 {
			sawScaled = true
		}
	}
	if !sawScaled {
		t.Fatal("expected breathing cycle to scale orb uniformly")
	}
	for _, f := range advance(r, RenderInput{Mood: Curious, Talking: true}, 500*time.Millisecond) {
		check(f)
	}
}

func TestOrbMoodsAreDistinct(t *testing.T) {
	r := NewOrbRenderer(1)
	wantDot := map[Mood]Token{
		Calm:    TokSlate11,
		SideEye: TokCyan9,
		Curious: TokAmber9,
		Alert:   TokTomato9,
	}
	for m, tok := range wantDot {
		f := r.Render(RenderInput{Mood: m, ReduceMotion: true, Accent: TokTomato9, Delta: 200 * time.Millisecond})
		dot := named(f, "status_dot")
		ring := named(f, "status_ring")
		if len(dot) != 1 || dot[0].Fill != tok || len(ring) != 1 || ring[0].Stroke != tok {
			t.Fatalf("%s: want token %s, dot=%+v ring=%+v", m, tok, dot, ring)
		}
	}
	// Alert 使用傳入的 Accent；未傳時退回 TokTomato9。
	fCustom := NewOrbRenderer(1).Render(RenderInput{Mood: Alert, ReduceMotion: true, Accent: TokCyan9})
	if dot := named(fCustom, "status_dot"); dot[0].Fill != TokCyan9 {
		t.Fatalf("Alert with custom Accent: got %s, want %s", dot[0].Fill, TokCyan9)
	}
	fSleep := NewOrbRenderer(1).Render(RenderInput{Mood: Calm, Sleeping: true})
	if fSleep.Next != 0 || named(fSleep, "orb")[0].Alpha >= 1 {
		t.Fatalf("Sleeping orb should be static and dimmed: %+v", fSleep)
	}
}

func TestPointerFollowAndRecenter(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 1)
	in := RenderInput{Mood: Calm, ReduceMotion: false, HasPointer: true, Pointer: Point{512, 192}, Delta: 16 * time.Millisecond}
	base := NewSpriteRenderer(c.load, 1).Render(restInput(Calm)).Ops[0].R.X
	var x float32
	for i := 0; i < 60; i++ {
		x = r.Render(in).Ops[0].R.X
	}
	if x-base < 2 {
		t.Errorf("Sprite 沒有追隨游標：%v 對 %v", x, base)
	}
	in.HasPointer = false
	for i := 0; i < 120; i++ {
		x = r.Render(in).Ops[0].R.X
	}
	if math.Abs(float64(x-base)) > 0.25 {
		t.Errorf("游標消失後應回中：%v 對 %v", x, base)
	}
}

func TestBlinkTimingAndDuration(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 7)
	in := RenderInput{Mood: Calm, Delta: ActiveInterval}
	var start, end time.Duration
	for at := time.Duration(0); at < 8*time.Second; at += ActiveInterval {
		f := r.Render(in)
		if len(f.Ops) > 0 && f.Ops[0].Name == "blink" {
			if start == 0 {
				start = at
			}
			end = at
		}
	}
	if start < blinkMin-ActiveInterval || start > blinkMax+100*time.Millisecond {
		t.Errorf("眨眼起點 %v 不在 3 至 7 秒內", start)
	}
	// SpriteRenderer 在 st.blink >= 0.5 期間切換為 blink 差分圖（210ms 的後半閉合＋前半睜開 ≈ 105ms）。
	if d := end - start; d < 64*time.Millisecond || d > 160*time.Millisecond {
		t.Errorf("blink 差分顯示持續 %v，預期約 105ms", d)
	}
}

func TestIdleFrameBudget(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 3)
	frames := advance(r, RenderInput{Mood: Calm, HasPointer: true, Pointer: Point{400, 200}}, 20*time.Second)
	fps := float64(len(frames)) / 20
	t.Logf("待機 %.1f FPS", fps)
	if fps < 15 || fps > 20 {
		t.Errorf("待機 %.1f FPS，需在 15 至 20 之間", fps)
	}
	for _, f := range frames {
		if f.Next != IdleInterval && f.Next != BlinkInterval {
			t.Fatalf("意外的排程間隔 %v", f.Next)
		}
	}
}

func TestReduceMotionStopsBreathingAndSleepsBetweenBlinks(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 3)
	f := r.Render(RenderInput{Mood: Calm, ReduceMotion: true, Delta: time.Second})
	if f.Next < time.Second {
		t.Errorf("減少動態時待機應睡到下次眨眼，Next=%v", f.Next)
	}
	a := r.Render(RenderInput{Mood: Calm, ReduceMotion: true, Delta: 900 * time.Millisecond})
	b := r.Render(RenderInput{Mood: Calm, ReduceMotion: true, Delta: 900 * time.Millisecond})
	if a.Ops[0].R != b.Ops[0].R {
		t.Error("減少動態時不應有呼吸縮放")
	}
	g := r.Render(RenderInput{Mood: Alert, ReduceMotion: true, Delta: ActiveInterval})
	if g.Ops[len(g.Ops)-1].R.Y != a.Ops[0].R.Y {
		t.Error("減少動態時不應彈跳或位移")
	}
}

func TestBreathScalesFromBaseline(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 3)
	rest := r.Render(RenderInput{Mood: Calm}).Ops[0].R
	var f Frame
	for at := time.Duration(0); at < breathPeriod/2; at += 100 * time.Millisecond {
		f = r.Render(RenderInput{Mood: Calm, Delta: 100 * time.Millisecond})
	}
	cur := f.Ops[0].R
	if cur.Y >= rest.Y || cur.H <= rest.H {
		t.Errorf("吸氣到頂時應向上伸展：%v 對 %v", cur, rest)
	}
	if got := rest.Y - cur.Y; got > 10 {
		t.Errorf("呼吸位移 %v 超過 1.5%% 縮放的預期", got)
	}
}

func TestBounceOnEscalationOnly(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 3)
	r.Render(RenderInput{Mood: Calm})
	r.Render(RenderInput{Mood: Curious, Delta: 60 * time.Millisecond})
	ys := map[float32]bool{}
	for i := 0; i < 15; i++ {
		f := r.Render(RenderInput{Mood: Curious, Delta: 16 * time.Millisecond})
		ys[f.Ops[len(f.Ops)-1].R.Y] = true
	}
	if len(ys) < 5 {
		t.Error("升到 curious 應有彈跳位移")
	}
	r2 := NewSpriteRenderer(c.load, 3)
	r2.Render(RenderInput{Mood: Alert})
	r2.Render(RenderInput{Mood: Calm, Delta: time.Second}) // 降級不彈跳
	f := r2.Render(RenderInput{Mood: Calm, Delta: time.Second})
	g := r2.Render(RenderInput{Mood: Calm, Delta: 10 * time.Millisecond})
	if math.Abs(float64(f.Ops[0].R.Y-g.Ops[0].R.Y)) > 1 {
		t.Error("降級不應彈跳")
	}
}

func TestSleepingIsStatic(t *testing.T) {
	c := newCounting()
	r := NewSpriteRenderer(c.load, 3)
	f := r.Render(RenderInput{Mood: Calm, Sleeping: true, Delta: time.Second})
	if f.Next != 0 {
		t.Errorf("sleep 不應排程更新，Next=%v", f.Next)
	}
	if len(f.Ops) != 1 || f.Ops[0].Name != "sleep" {
		t.Errorf("sleep 應顯示 sleep 差分：%+v", f.Ops)
	}
}

func TestDeltaIsClamped(t *testing.T) {
	r := NewOrbRenderer(3)
	r.Render(RenderInput{Mood: Calm})
	r.Render(RenderInput{Mood: Calm, Delta: 24 * time.Hour})
	if r.a.elapsed > MaxDelta {
		t.Errorf("單次推進 %v 超過上限 %v", r.a.elapsed, MaxDelta)
	}
}

// spriteDir 寫出合法的 6 張差分與 character.json；mutate 可在寫完後破壞其中一部分。
func spriteDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	frames := make([]string, 0, len(FrameNames))
	for i, name := range FrameNames {
		img := image.NewNRGBA(image.Rect(0, 0, CanvasSize, CanvasSize))
		img.Set(0, 0, color.NRGBA{R: uint8(10 * (i + 1)), A: 255})
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
		frames = append(frames, `"`+name+`":"`+name+`.png"`)
	}
	body := `{"schema":1,"id":"x","name":"X","voice":"gremlin","canvas":512,"skin":"png","frames":{` + strings.Join(frames, ",") + `}}`
	if err := os.WriteFile(filepath.Join(dir, "character.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadRendererSprite(t *testing.T) {
	l := LoadRenderer(spriteDir(t), 1)
	if l.FellBack || l.Err != nil || l.Renderer.Name() != "sprite" {
		t.Fatalf("合法差分應載入 sprite：%+v", l)
	}
	f := l.Renderer.Render(RenderInput{Mood: SideEye, ReduceMotion: true})
	if len(f.Ops) != 1 || f.Ops[0].Name != "side_eye" || f.Ops[0].Image == nil {
		t.Fatalf("sprite 繪製幀不符：%+v", f.Ops)
	}
	cross := l.Renderer.Render(RenderInput{Mood: Alert, Delta: 40 * time.Millisecond})
	if len(cross.Ops) != 2 || cross.Ops[0].Name != "side_eye" || cross.Ops[1].Name != "alert" || cross.Ops[1].Alpha <= 0 || cross.Ops[1].Alpha >= 1 {
		t.Fatalf("mood 切換應 crossfade：%+v", cross.Ops)
	}
	if got := l.Renderer.Render(RenderInput{Mood: Alert, Sleeping: true}); got.Ops[0].Name != "sleep" || got.Next != 0 {
		t.Errorf("sleep 差分不符：%+v", got)
	}
}

func TestLoadRendererFallsBackGracefullyToEmbeddedSprite(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"missing frame": func(t *testing.T, dir string) { os.Remove(filepath.Join(dir, "alert.png")) },
		"corrupt frame": func(t *testing.T, dir string) {
			os.WriteFile(filepath.Join(dir, "calm.png"), []byte("not a png"), 0o644)
		},
		"truncated frame": func(t *testing.T, dir string) {
			os.WriteFile(filepath.Join(dir, "blink.png"), mustRead(t, filepath.Join(dir, "blink.png"))[:80], 0o644)
		},
		"wrong size": func(t *testing.T, dir string) {
			f, _ := os.Create(filepath.Join(dir, "sleep.png"))
			png.Encode(f, image.NewNRGBA(image.Rect(0, 0, 64, 64)))
			f.Close()
		},
		"empty file":  func(t *testing.T, dir string) { os.WriteFile(filepath.Join(dir, "curious.png"), nil, 0o644) },
		"bad json":    func(t *testing.T, dir string) { os.WriteFile(filepath.Join(dir, "character.json"), []byte("{"), 0o644) },
		"no json":     func(t *testing.T, dir string) { os.Remove(filepath.Join(dir, "character.json")) },
		"missing dir": func(t *testing.T, dir string) { os.RemoveAll(dir) },
		"vector skin": func(t *testing.T, dir string) {
			os.WriteFile(filepath.Join(dir, "character.json"), []byte(`{"schema":1,"id":"x","name":"X","voice":"dry_wit","canvas":512,"skin":"vector_eyes"}`), 0o644)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := spriteDir(t)
			mutate(t, dir)
			l := LoadRenderer(dir, 1)
			sr, ok := l.Renderer.(*SpriteRenderer)
			if !ok || l.Renderer.Name() != "sprite" || !l.FellBack || l.Err == nil || l.Character == nil || l.Character.ID != "default" {
				t.Fatalf("應退回內嵌 PR #11 預設角色包並說明原因：%+v", l)
			}
			if len(sr.cache) != 0 {
				t.Fatalf("退回內嵌角色包啟動時不應預先解碼像素：%d", len(sr.cache))
			}
			f := l.Renderer.Render(RenderInput{Mood: Alert})
			if len(f.Ops) == 0 || f.Ops[0].Kind != OpSprite || f.Ops[0].Image == nil || len(f.Retain) > maxResident {
				t.Fatalf("退回內嵌角色包後應正常繪製差分圖：%+v", f)
			}
		})
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLoadRendererDefaultUsesEmbeddedSprite(t *testing.T) {
	l := LoadRenderer("", 1)
	sr, ok := l.Renderer.(*SpriteRenderer)
	if !ok || l.FellBack || l.Err != nil || l.Renderer.Name() != "sprite" || l.Character == nil || l.Character.ID != "default" {
		t.Fatalf("未指定 --character 時應直接啟用內嵌 PR #11 預設角色包：%+v", l)
	}
	if !sr.hasTalk || l.Character.Frames["talk"] != "talk_open.png" || l.Character.Frames["smug"] != "smug.png" {
		t.Fatalf("內嵌預設角色包應保留 talk 與 smug 鍵：%+v", l.Character.Frames)
	}
	if len(sr.cache) != 0 {
		t.Fatalf("啟動時不應常駐像素：%d", len(sr.cache))
	}
}

func TestLoadRendererExtremeNoImageFallbackUsesOrb(t *testing.T) {
	brokenFS := fstest.MapFS{"character.json": {Data: []byte(`{bad`)}}
	for _, tc := range []Loaded{
		loadRendererWithDefault("", nil, errors.New("no embedded pack"), 1),
		loadRendererWithDefault("", brokenFS, nil, 1),
		loadRendererWithDefault(filepath.Join(t.TempDir(), "missing"), brokenFS, nil, 1),
	} {
		if tc.Renderer == nil || tc.Renderer.Name() != "orb" || !tc.FellBack || tc.Err == nil {
			t.Fatalf("極端無圖邊界應退回極簡狀態圓標：%+v", tc)
		}
		f := tc.Renderer.Render(RenderInput{Mood: Alert, Accent: TokTomato9})
		if len(f.Ops) != 3 || len(f.Retain) != 0 || f.Ops[0].Name != "orb" {
			t.Fatalf("極端無圖邊界只應繪製極簡狀態圓標且不常駐畫格：%+v", f)
		}
	}
}

// countingLoader 回傳 1×1 小圖並記錄每個名稱解碼了幾次；fail 內的名稱解碼時失敗。
type countingLoader struct {
	loads map[string]int
	fail  map[string]bool
}

func newCounting() *countingLoader {
	return &countingLoader{loads: map[string]int{}, fail: map[string]bool{}}
}

func (c *countingLoader) load(name string) (image.Image, error) {
	c.loads[name]++
	if c.fail[name] {
		return nil, os.ErrNotExist
	}
	return image.NewNRGBA(image.Rect(0, 0, 1, 1)), nil
}

func (c *countingLoader) total() int {
	n := 0
	for _, v := range c.loads {
		n += v
	}
	return n
}

func TestSpriteDecodesNothingAtStartup(t *testing.T) {
	c := newCounting()
	s := NewSpriteRenderer(c.load, 1)
	if c.total() != 0 || len(s.cache) != 0 {
		t.Fatalf("建立時不應解碼任何差分：%v", c.loads)
	}
	s.Render(restInput(Calm))
	if c.total() != 1 || c.loads["calm"] != 1 {
		t.Errorf("第一幀只該解碼目前姿勢：%v", c.loads)
	}
}

// 循環所有 mood、眨眼、睡眠與 crossfade：常駐的差分數量任何時刻都不超過 2。
func TestSpriteResidentNeverExceedsTwo(t *testing.T) {
	c := newCounting()
	s := NewSpriteRenderer(c.load, 5)
	moods := []Mood{Calm, Alert, SideEye, Curious, Calm, Curious, Alert, Calm}
	for round := 0; round < 3; round++ {
		for _, m := range moods {
			for i := 0; i < 40; i++ {
				f := s.Render(RenderInput{Mood: m, Delta: 30 * time.Millisecond, Sleeping: round == 2 && i > 30})
				if len(s.cache) > maxResident {
					t.Fatalf("%s 第 %d 幀常駐 %d 張：%v", m, i, len(s.cache), f.Retain)
				}
				if len(f.Retain) != len(s.cache) {
					t.Fatalf("Retain %v 與常駐 %d 張不一致", f.Retain, len(s.cache))
				}
				for _, o := range f.Ops {
					if o.Kind == OpSprite && !contains(f.Retain, o.Name) {
						t.Fatalf("本幀用到的 %s 不在 Retain %v", o.Name, f.Retain)
					}
				}
			}
		}
	}
	// 6 張全部都用過，但從沒同時常駐：每個姿勢的解碼次數有限（靠 blink 留存避免每次眨眼重解碼）。
	if len(c.loads) != 6 {
		t.Errorf("應用過全部 6 個姿勢：%v", c.loads)
	}
	if c.loads["blink"] > 10 {
		t.Errorf("blink 應留存而不是每次眨眼重解碼：%d 次", c.loads["blink"])
	}
}

// crossfade 結束後立刻釋放舊姿勢。
func TestSpriteReleasesPreviousPoseAfterCrossfade(t *testing.T) {
	c := newCounting()
	s := NewSpriteRenderer(c.load, 1)
	s.Render(RenderInput{Mood: Calm, ReduceMotion: true})
	mid := s.Render(RenderInput{Mood: Curious, Delta: 40 * time.Millisecond})
	if len(mid.Ops) != 2 || len(mid.Retain) != 2 {
		t.Fatalf("crossfade 期間應同時持有舊與新姿勢：%+v %v", mid.Ops, mid.Retain)
	}
	done := s.Render(RenderInput{Mood: Curious, Delta: 200 * time.Millisecond})
	if len(done.Ops) != 1 || done.Ops[0].Name != "curious" || contains(done.Retain, "calm") {
		t.Errorf("crossfade 結束後應釋放 calm：%v", done.Retain)
	}
}

// 執行中某張差分壞了（檔案被刪、截斷）：永久退回極簡狀態圓標，不 panic、不重試。
func TestSpriteFallsBackWhenLoadFailsAtRuntime(t *testing.T) {
	c := newCounting()
	s := NewSpriteRenderer(c.load, 1)
	s.Render(restInput(Calm))
	c.fail["alert"] = true
	f := s.Render(RenderInput{Mood: Alert, Delta: 20 * time.Millisecond})
	if s.Name() != "orb" || s.Err() == nil || len(f.Ops) == 0 || len(s.cache) != 0 || len(f.Retain) != 0 {
		t.Fatalf("應退回極簡狀態圓標：name=%s err=%v ops=%d retain=%v", s.Name(), s.Err(), len(f.Ops), f.Retain)
	}
	before := c.total()
	for i := 0; i < 5; i++ {
		if g := s.Render(RenderInput{Mood: Curious, Delta: 20 * time.Millisecond}); len(g.Ops) == 0 || g.Ops[0].Name != "orb" {
			t.Fatal("退回後仍要能繪製極簡狀態圓標")
		}
	}
	if c.total() != before {
		t.Error("退回後不應再碰檔案")
	}
}

func TestSpriteNilImageFallsBack(t *testing.T) {
	s := NewSpriteRenderer(func(string) (image.Image, error) { return nil, nil }, 1)
	if f := s.Render(restInput(Calm)); len(f.Ops) == 0 || s.Name() != "orb" || len(f.Retain) != 0 {
		t.Error("載入器回傳 nil 圖應退回極簡狀態圓標")
	}
}

// 真實 PNG 路徑：啟動驗證通過後不常駐像素，畫面第一幀才解碼，之後常駐 <= 2。
func TestLoadRendererSpriteIsLazy(t *testing.T) {
	l := LoadRenderer(spriteDir(t), 1)
	sr, ok := l.Renderer.(*SpriteRenderer)
	if !ok || len(sr.cache) != 0 {
		t.Fatalf("啟動後不應常駐任何像素：%T", l.Renderer)
	}
	for _, m := range []Mood{Calm, Curious, Alert, SideEye, Calm} {
		sr.Render(RenderInput{Mood: m, Delta: 200 * time.Millisecond})
		if len(sr.cache) > maxResident {
			t.Fatalf("常駐 %d 張", len(sr.cache))
		}
	}
}

// 啟動驗證後才有人刪掉或截斷差分：第一次用到時退回極簡狀態圓標，而不是 panic。
func TestLoadRendererSpriteSurvivesFileDamageAfterStartup(t *testing.T) {
	dir := spriteDir(t)
	l := LoadRenderer(dir, 1)
	os.WriteFile(filepath.Join(dir, "alert.png"), mustRead(t, filepath.Join(dir, "alert.png"))[:80], 0o644)
	os.Remove(filepath.Join(dir, "curious.png"))
	l.Renderer.Render(restInput(Calm))
	f := l.Renderer.Render(RenderInput{Mood: Curious, Delta: 20 * time.Millisecond})
	if l.Renderer.Name() != "orb" || len(f.Ops) == 0 || len(f.Retain) != 0 {
		t.Errorf("應退回極簡狀態圓標：%s ops=%d retain=%v", l.Renderer.Name(), len(f.Ops), f.Retain)
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// calm 待機 30 秒（中間眨眼好幾次）：每個姿勢都只解碼一次，眨眼不會把 calm 淘汰再重解碼。
func TestSpriteBlinkDoesNotReloadPose(t *testing.T) {
	c := newCounting()
	s := NewSpriteRenderer(c.load, 3)
	blinks, wasBlink := 0, false
	for at := time.Duration(0); at < 30*time.Second; at += 30 * time.Millisecond {
		f := s.Render(RenderInput{Mood: Calm, Delta: 30 * time.Millisecond})
		isBlink := f.Ops[0].Name == "blink"
		if isBlink && !wasBlink {
			blinks++
		}
		wasBlink = isBlink
		if len(f.Retain) != 2 && at > time.Second && blinks > 0 {
			t.Fatalf("眨眼過後應常駐 calm 與 blink：%v", f.Retain)
		}
	}
	if blinks < 3 || c.loads["calm"] != 1 || c.loads["blink"] != 1 {
		t.Errorf("眨眼 %d 次，解碼次數 %v：每個姿勢應只解碼一次", blinks, c.loads)
	}
}
