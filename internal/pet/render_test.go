package pet

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestVectorRestFrameOnGrid(t *testing.T) {
	f := NewVectorRenderer(1).Render(restInput(Calm))
	if len(f.Ops) == 0 {
		t.Fatal("沒有繪製指令")
	}
	for i, o := range f.Ops {
		for _, v := range []float32{o.R.X, o.R.Y, o.R.W, o.R.H, o.Radius, o.X2, o.Y2} {
			if math.Mod(float64(v), 4) != 0 {
				t.Errorf("op[%d] 座標 %v 不在 4 的格線上：%+v", i, v, o)
			}
		}
		if o.R.X < 32 || o.R.Y < 32 || o.R.X+o.R.W > CanvasSize-32 || o.R.Y+o.R.H > CanvasSize-32 {
			t.Errorf("op[%d] 超出 32 單位安全邊：%+v", i, o)
		}
	}
}

// pupils 取出瞳孔（Fill 為 ink 的小圓）的中心。
func pupils(f Frame) []Point {
	var out []Point
	for _, o := range f.Ops {
		if o.Kind == OpRect && o.Fill == TokInk && o.R.W == pupilD && o.R.H != 0 && o.Radius == pupilD/2 {
			out = append(out, Point{o.R.X + o.R.W/2, o.R.Y + o.R.H/2})
		}
	}
	return out
}

func TestVectorMoodsAreDistinct(t *testing.T) {
	calm := NewVectorRenderer(1).Render(restInput(Calm))
	side := NewVectorRenderer(1).Render(restInput(SideEye))
	cur := NewVectorRenderer(1).Render(restInput(Curious))
	alert := NewVectorRenderer(1).Render(RenderInput{Mood: Alert, ReduceMotion: true, Accent: TokTomato9})
	pc, ps, pu := pupils(calm), pupils(side), pupils(cur)
	if len(pc) != 2 || len(ps) != 2 || len(pu) != 2 {
		t.Fatalf("瞳孔數量不符：%d %d %d", len(pc), len(ps), len(pu))
	}
	if ps[0].X <= pc[0].X {
		t.Error("side_eye 瞳孔應偏向一側")
	}
	if pu[0].Y >= pc[0].Y {
		t.Error("curious 瞳孔應偏上")
	}
	hasLid := func(f Frame) bool {
		for _, o := range f.Ops {
			if o.Kind == OpRect && o.Fill == TokFace && o.Radius == 0 {
				return true
			}
		}
		return false
	}
	if hasLid(calm) || !hasLid(side) {
		t.Error("side_eye 應有上眼瞼，calm 不應有")
	}
	rim, brows := false, 0
	for _, o := range alert.Ops {
		if o.Stroke == TokTomato9 {
			rim = true
		}
		if o.Kind == OpLine && o.StrokeW == 8 {
			brows++
		}
	}
	if !rim || brows != 2 {
		t.Errorf("alert 需要語意色細邊與兩道眉線：rim=%v brows=%d", rim, brows)
	}
	for _, f := range []Frame{calm, side, cur} {
		for _, o := range f.Ops {
			if o.Stroke == TokTomato9 || o.Stroke == TokAmber9 || o.Stroke == TokCyan9 {
				t.Error("只有 alert 使用語意色細邊")
			}
		}
	}
}

func mouthHeight(f Frame) float32 {
	last := f.Ops[len(f.Ops)-1]
	return last.R.H
}

func TestVectorTalkingMouthCycles(t *testing.T) {
	r := NewVectorRenderer(1)
	in := RenderInput{Mood: Curious, Talking: true, Delta: 40 * time.Millisecond}
	lo, hi := float32(1e9), float32(0)
	for i := 0; i < 40; i++ {
		h := mouthHeight(r.Render(in))
		lo, hi = min(lo, h), max(hi, h)
	}
	if hi-lo < 4 {
		t.Errorf("說話時嘴型沒有開合：%v 至 %v", lo, hi)
	}
	in.Talking = false
	var h float32
	for i := 0; i < 40; i++ {
		h = mouthHeight(r.Render(in))
	}
	if want := faceFor(Curious).mouthH; math.Abs(float64(h-want*1.0)) > 0.51 {
		t.Errorf("停止說話後嘴型應回到 %v，實際 %v", want, h)
	}
}

func TestPointerFollowAndRecenter(t *testing.T) {
	r := NewVectorRenderer(1)
	in := RenderInput{Mood: Calm, ReduceMotion: false, HasPointer: true, Pointer: Point{512, 192}, Delta: 16 * time.Millisecond}
	base := pupils(NewVectorRenderer(1).Render(restInput(Calm)))[0]
	var p Point
	for i := 0; i < 60; i++ {
		p = pupils(r.Render(in))[0]
	}
	if p.X-base.X < 6 {
		t.Errorf("瞳孔沒有追隨游標：%v 對 %v", p, base)
	}
	in.HasPointer = false
	for i := 0; i < 120; i++ {
		p = pupils(r.Render(in))[0]
	}
	if math.Abs(float64(p.X-base.X)) > 0.5 {
		t.Errorf("游標消失後瞳孔應回中：%v 對 %v", p, base)
	}
}

func TestBlinkTimingAndDuration(t *testing.T) {
	r := NewVectorRenderer(7)
	in := RenderInput{Mood: Calm, Delta: ActiveInterval}
	var start, end time.Duration
	for at := time.Duration(0); at < 8*time.Second; at += ActiveInterval {
		f := r.Render(in)
		if blinking(f) {
			if start == 0 {
				start = at
			}
			end = at
		}
	}
	if start < blinkMin-ActiveInterval || start > blinkMax+ActiveInterval {
		t.Errorf("眨眼起點 %v 不在 3 至 7 秒內", start)
	}
	if d := end - start; d < 150*time.Millisecond || d > 260*time.Millisecond {
		t.Errorf("眨眼持續 %v，預期約 210ms", d)
	}
}

func blinking(f Frame) bool {
	for _, o := range f.Ops {
		if o.Kind == OpRect && o.Fill == TokFace && o.Radius == 0 {
			return true
		}
		if o.Kind == OpLine && o.StrokeW == 6 {
			return true
		}
	}
	return false
}

func TestIdleFrameBudget(t *testing.T) {
	r := NewVectorRenderer(3)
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
	r := NewVectorRenderer(3)
	f := r.Render(RenderInput{Mood: Calm, ReduceMotion: true, Delta: time.Second})
	if f.Next < time.Second {
		t.Errorf("減少動態時待機應睡到下次眨眼，Next=%v", f.Next)
	}
	a := r.Render(RenderInput{Mood: Calm, ReduceMotion: true, Delta: 900 * time.Millisecond})
	b := r.Render(RenderInput{Mood: Calm, ReduceMotion: true, Delta: 900 * time.Millisecond})
	if a.Ops[0] != b.Ops[0] {
		t.Error("減少動態時不應有呼吸縮放")
	}
	g := r.Render(RenderInput{Mood: Alert, ReduceMotion: true, Delta: ActiveInterval})
	if g.Ops[0].R.Y != a.Ops[0].R.Y {
		t.Error("減少動態時不應彈跳或位移")
	}
}

func TestBreathScalesFromBaseline(t *testing.T) {
	r := NewVectorRenderer(3)
	top := func(f Frame) float32 { return f.Ops[5].R.Y } // 頭部
	rest := top(r.Render(RenderInput{Mood: Calm}))
	f := r.Render(RenderInput{Mood: Calm, Delta: breathPeriod / 2})
	if top(f) >= rest {
		t.Errorf("吸氣到頂時頭部應上移：%v 對 %v", top(f), rest)
	}
	if got := rest - top(f); got > 8 {
		t.Errorf("呼吸位移 %v 超過 1.5%% 縮放的預期", got)
	}
}

func TestBounceOnEscalationOnly(t *testing.T) {
	r := NewVectorRenderer(3)
	r.Render(RenderInput{Mood: Calm})
	r.Render(RenderInput{Mood: Curious, Delta: 60 * time.Millisecond})
	ys := map[float32]bool{}
	for i := 0; i < 15; i++ {
		ys[r.Render(RenderInput{Mood: Curious, Delta: 16 * time.Millisecond}).Ops[5].R.Y] = true
	}
	if len(ys) < 5 {
		t.Error("升到 curious 應有彈跳位移")
	}
	r2 := NewVectorRenderer(3)
	r2.Render(RenderInput{Mood: Alert})
	r2.Render(RenderInput{Mood: Calm, Delta: time.Second}) // 降級不彈跳
	f := r2.Render(RenderInput{Mood: Calm, Delta: time.Second})
	g := r2.Render(RenderInput{Mood: Calm, Delta: 10 * time.Millisecond})
	if math.Abs(float64(f.Ops[5].R.Y-g.Ops[5].R.Y)) > 1 {
		t.Error("降級不應彈跳")
	}
}

func TestSleepingIsStatic(t *testing.T) {
	r := NewVectorRenderer(3)
	f := r.Render(RenderInput{Mood: Calm, Sleeping: true, Delta: time.Second})
	if f.Next != 0 {
		t.Errorf("sleep 不應排程更新，Next=%v", f.Next)
	}
	if !blinking(f) || len(pupils(f)) != 0 {
		t.Error("sleep 應為閉眼")
	}
}

func TestDeltaIsClamped(t *testing.T) {
	r := NewVectorRenderer(3)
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

func TestLoadRendererFallsBackGracefully(t *testing.T) {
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
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := spriteDir(t)
			mutate(t, dir)
			l := LoadRenderer(dir, 1)
			if l.Renderer == nil || l.Renderer.Name() != "vector" || !l.FellBack || l.Err == nil || l.Character == nil {
				t.Fatalf("應優雅退回向量皮膚並說明原因：%+v", l)
			}
			if f := l.Renderer.Render(RenderInput{Mood: Alert}); len(f.Ops) == 0 {
				t.Error("退回後仍要能繪製")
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

func TestLoadRendererWithoutAssetsNeverFails(t *testing.T) {
	l := LoadRenderer("", 1)
	if l.FellBack || l.Err != nil || l.Renderer.Name() != "vector" {
		t.Fatalf("無外部資產時應直接使用向量保底：%+v", l)
	}
	d := LoadRenderer(filepath.Join("..", "..", "assets", "characters", "default"), 1)
	if d.FellBack || d.Renderer.Name() != "vector" {
		t.Fatalf("預設角色包為向量皮膚：%+v", d)
	}
}

func TestNewSpriteRendererRejectsIncomplete(t *testing.T) {
	if _, err := NewSpriteRenderer(map[string]image.Image{"calm": image.NewNRGBA(image.Rect(0, 0, 512, 512))}, 1); err == nil {
		t.Error("缺差分應回傳錯誤")
	}
	if _, err := NewSpriteRenderer(nil, 1); err == nil {
		t.Error("nil 應回傳錯誤")
	}
}
