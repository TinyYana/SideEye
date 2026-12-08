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
		vals := []float32{o.R.X, o.R.Y, o.R.W, o.R.H, o.X2, o.Y2}
		for _, p := range o.Pts {
			vals = append(vals, p.X, p.Y)
			if p.X < 32 || p.Y < 32 || p.X > CanvasSize-32 || p.Y > CanvasSize-32 {
				t.Errorf("op[%d]（%s）折線頂點 %v 超出 32 單位安全邊", i, o.Name, p)
			}
		}
		for _, v := range vals {
			if math.Mod(float64(v), 4) != 0 {
				t.Errorf("op[%d]（%s）座標 %v 不在 4 的格線上：%+v", i, o.Name, v, o)
			}
		}
		if o.Kind == OpPolyline {
			continue
		}
		if o.R.X < 32 || o.R.Y < 32 || o.R.X+o.R.W > CanvasSize-32 || o.R.Y+o.R.H > CanvasSize-32 {
			t.Errorf("op[%d]（%s）超出 32 單位安全邊：%+v", i, o.Name, o)
		}
	}
}

// pupils 取出瞳孔（Fill 為 ink 的小圓）的中心。
func pupils(f Frame) []Point {
	var out []Point
	for _, o := range f.Ops {
		if o.Name == "pupil" {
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
	if len(named(calm, "lid")) != 0 || len(named(side, "lid")) != 2 {
		t.Error("side_eye 應有上眼瞼，calm 不應有")
	}
	if len(named(alert, "ahoge")) != 1 || len(named(alert, "badge")) != 1 || len(named(calm, "badge")) != 0 {
		t.Error("alert 才有警示徽記，且每個 mood 都有呆毛")
	}
}

// named 取出某部位標籤的全部 Op。
func named(f Frame, name string) []Op {
	var out []Op
	for _, o := range f.Ops {
		if o.Name == name {
			out = append(out, o)
		}
	}
	return out
}

// settled 讓 renderer 在固定 mood 下跑到淡入與彈跳結束，回傳最後一幀。
func settled(r CharacterRenderer, in RenderInput) Frame {
	var f Frame
	in.Delta = 50 * time.Millisecond
	for i := 0; i < 20; i++ {
		f = r.Render(in)
	}
	return f
}

// alert 不能用語意色包住眼眶：任何 Op 的外框都不得是語意色，語意色只出現在小徽記的填色。
func TestAlertHasNoSemanticEyeRing(t *testing.T) {
	f := settled(NewVectorRenderer(1), RenderInput{Mood: Alert, Accent: TokTomato9})
	for _, o := range f.Ops {
		if o.Stroke == TokTomato9 || o.Stroke == TokAmber9 || o.Stroke == TokCyan9 {
			t.Errorf("%s 的外框用了語意色 %s", o.Name, o.Stroke)
		}
		if o.Name == "eye" && (o.Stroke != TokInk || o.StrokeW != eyeLineW) {
			t.Errorf("alert 眼眶應與其他 mood 相同（墨線 %d），實際 %s/%v", eyeLineW, o.Stroke, o.StrokeW)
		}
	}
	badge := named(f, "badge")
	if len(badge) != 1 || badge[0].Fill != TokTomato9 || badge[0].R.W > 64 {
		t.Errorf("警示徽記應為小巧的語意色圓點：%+v", badge)
	}
	brows := named(f, "brow")
	if len(brows) != 2 || brows[0].StrokeW < 8 || brows[0].Pts[0].Y >= brows[0].Pts[2].Y {
		t.Errorf("alert 需要兩道內側下壓的粗眉：%+v", brows)
	}
}

// side_eye 鎖定水平側視：游標再怎麼往上拉，瞳孔的 Y 也不動；方向固定朝右。
func TestSideEyeLocksHorizontalGaze(t *testing.T) {
	base := pupils(settled(NewVectorRenderer(1), RenderInput{Mood: SideEye, ReduceMotion: true}))
	calm := pupils(settled(NewVectorRenderer(1), RenderInput{Mood: Calm, ReduceMotion: true}))
	for _, ptr := range []Point{{256, -4000}, {-4000, -4000}, {4000, -4000}, {256, 4000}, {0, 0},
		{-4000, 176}, {4000, 176}, {-4000, 4000}, {4000, 4000}} { // 極左、極右（含水平中線與對角）
		r := NewVectorRenderer(1)
		got := pupils(settled(r, RenderInput{Mood: SideEye, ReduceMotion: true, HasPointer: true, Pointer: ptr}))
		for i := range got {
			if got[i] != base[i] {
				t.Fatalf("游標 %v 不應改變 side_eye 視線：%v 對 %v", ptr, got[i], base[i])
			}
			if got[i].Y != calm[i].Y {
				t.Errorf("side_eye 瞳孔 Y=%v 應與水平中線 %v 相同", got[i].Y, calm[i].Y)
			}
			if got[i].X-calm[i].X < 10 {
				t.Errorf("side_eye 應清楚朝右看，位移只有 %v", got[i].X-calm[i].X)
			}
		}
	}
}

// calm 的瞳孔永遠離眼眶有舒適餘裕：不論游標在哪個極端（含方形對角線），瞳孔邊緣到眼眶至少 10 單位。
func TestCalmPupilKeepsRimMargin(t *testing.T) {
	rest := pupils(NewVectorRenderer(1).Render(restInput(Calm)))
	for _, ptr := range []Point{{-4000, -4000}, {4000, -4000}, {-4000, 4000}, {4000, 4000}, {0, 0}, {512, 176}} {
		got := pupils(settled(NewVectorRenderer(1), RenderInput{Mood: Calm, ReduceMotion: true, HasPointer: true, Pointer: ptr}))
		for i, p := range got {
			off := math.Hypot(float64(p.X-rest[i].X), float64(p.Y-rest[i].Y))
			if gap := eyeBox/2 - pupilD/2 - off; gap < 10 {
				t.Errorf("游標 %v：瞳孔邊緣離眼眶只有 %.1f", ptr, gap)
			}
			if off < 1 && (ptr != Point{0, 0}) && ptr.X != 512 {
				t.Errorf("游標 %v：calm 仍應柔和跟隨", ptr)
			}
		}
	}
}

// 任何 mood、任何游標位置，瞳孔都在眼眶內並保留餘裕（圓形限幅，不沿方形角落跑出去）。
func TestPupilNeverLeavesEye(t *testing.T) {
	for _, m := range []Mood{Calm, SideEye, Curious, Alert} {
		for _, ptr := range []Point{{-4000, -4000}, {4000, 4000}, {-4000, 4000}, {4000, -4000}} {
			f := settled(NewVectorRenderer(1), RenderInput{Mood: m, ReduceMotion: true, HasPointer: true, Pointer: ptr})
			eyes, ps := named(f, "eye"), named(f, "pupil")
			for i := range ps {
				ec := Point{eyes[i].R.X + eyes[i].R.W/2, eyes[i].R.Y + eyes[i].R.H/2}
				pc := Point{ps[i].R.X + ps[i].R.W/2, ps[i].R.Y + ps[i].R.H/2}
				if far := math.Hypot(float64(pc.X-ec.X), float64(pc.Y-ec.Y)) + float64(ps[i].R.W/2); far > float64(eyes[i].R.W/2)-float64(pupilMargin)+0.01 {
					t.Errorf("%s 游標 %v：瞳孔超出眼眶餘裕（%.1f）", m, ptr, far)
				}
			}
		}
	}
}

// 每顆睜開的眼睛都有兩個白色高光，位置跟著瞳孔。
func TestEyesHaveCatchlights(t *testing.T) {
	for _, m := range []Mood{Calm, SideEye, Curious, Alert} {
		f := settled(NewVectorRenderer(1), RenderInput{Mood: m, ReduceMotion: true})
		if got := len(named(f, "catchlight")); got != 4 {
			t.Errorf("%s：高光 %d 個，需要每眼 2 個共 4 個", m, got)
		}
		for _, o := range named(f, "catchlight") {
			if o.Fill != TokEyeWhite {
				t.Errorf("%s：高光應為白色", m)
			}
		}
	}
}

// 新造型的辨識要素：頭髮、瀏海、耳、臉頰、領口與呆毛都在，且是髮色而不是光頭灰方塊。
func TestVectorHasCharacterSilhouette(t *testing.T) {
	f := NewVectorRenderer(1).Render(restInput(Calm))
	for _, name := range []string{"hair", "bang", "ear", "cheek", "collar", "lapel", "ahoge", "brow", "hand", "shoe", "torso"} {
		if len(named(f, name)) == 0 {
			t.Errorf("缺少部位 %s", name)
		}
	}
	if h := named(f, "hair")[0]; h.Fill != TokHair || h.R.W <= named(f, "head")[0].R.W {
		t.Errorf("髮型應比臉寬並使用髮色：%+v", h)
	}
	if len(named(f, "bang")) < 4 {
		t.Error("瀏海需要參差的多段輪廓")
	}
}

// 呆毛隨警覺度豎起：alert 的尖端比 calm 高。
func TestAhogeRisesOnAlert(t *testing.T) {
	tip := func(m Mood) float32 {
		return named(settled(NewVectorRenderer(1), RenderInput{Mood: m, ReduceMotion: true}), "ahoge")[0].Pts[3].Y
	}
	if tip(Alert) >= tip(Calm) {
		t.Errorf("alert 呆毛 %v 應高於 calm %v", tip(Alert), tip(Calm))
	}
}

func mouthHeight(f Frame) float32 { return named(f, "mouth")[0].R.H }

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
	if p.X-base.X < 4 {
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

func blinking(f Frame) bool { return len(named(f, "lid")) > 0 }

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
	if a.Ops[0].R != b.Ops[0].R {
		t.Error("減少動態時不應有呼吸縮放")
	}
	g := r.Render(RenderInput{Mood: Alert, ReduceMotion: true, Delta: ActiveInterval})
	if g.Ops[0].R.Y != a.Ops[0].R.Y {
		t.Error("減少動態時不應彈跳或位移")
	}
}

func TestBreathScalesFromBaseline(t *testing.T) {
	r := NewVectorRenderer(3)
	top := func(f Frame) float32 { return named(f, "head")[0].R.Y }
	rest := top(r.Render(RenderInput{Mood: Calm}))
	var f Frame
	for at := time.Duration(0); at < breathPeriod/2; at += 100 * time.Millisecond {
		f = r.Render(RenderInput{Mood: Calm, Delta: 100 * time.Millisecond})
	}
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
		ys[named(r.Render(RenderInput{Mood: Curious, Delta: 16 * time.Millisecond}), "head")[0].R.Y] = true
	}
	if len(ys) < 5 {
		t.Error("升到 curious 應有彈跳位移")
	}
	r2 := NewVectorRenderer(3)
	r2.Render(RenderInput{Mood: Alert})
	r2.Render(RenderInput{Mood: Calm, Delta: time.Second}) // 降級不彈跳
	f := r2.Render(RenderInput{Mood: Calm, Delta: time.Second})
	g := r2.Render(RenderInput{Mood: Calm, Delta: 10 * time.Millisecond})
	if math.Abs(float64(named(f, "head")[0].R.Y-named(g, "head")[0].R.Y)) > 1 {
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

// countingLoader 回傳 512×512 小圖並記錄每個名稱解碼了幾次；fail 內的名稱解碼時失敗。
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

// 執行中某張差分壞了（檔案被刪、截斷）：永久退回向量保底，不 panic、不重試。
func TestSpriteFallsBackWhenLoadFailsAtRuntime(t *testing.T) {
	c := newCounting()
	s := NewSpriteRenderer(c.load, 1)
	s.Render(restInput(Calm))
	c.fail["alert"] = true
	f := s.Render(RenderInput{Mood: Alert, Delta: 20 * time.Millisecond})
	if s.Name() != "vector" || s.Err() == nil || len(f.Ops) == 0 || len(s.cache) != 0 {
		t.Fatalf("應退回向量：name=%s err=%v ops=%d", s.Name(), s.Err(), len(f.Ops))
	}
	before := c.total()
	for i := 0; i < 5; i++ {
		if g := s.Render(RenderInput{Mood: Curious, Delta: 20 * time.Millisecond}); len(g.Ops) == 0 {
			t.Fatal("退回後仍要能繪製")
		}
	}
	if c.total() != before {
		t.Error("退回後不應再碰檔案")
	}
}

func TestSpriteNilImageFallsBack(t *testing.T) {
	s := NewSpriteRenderer(func(string) (image.Image, error) { return nil, nil }, 1)
	if f := s.Render(restInput(Calm)); len(f.Ops) == 0 || s.Name() != "vector" {
		t.Error("載入器回傳 nil 圖應退回向量")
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

// 啟動驗證後才有人刪掉或截斷差分：第一次用到時退回向量，而不是 panic。
func TestLoadRendererSpriteSurvivesFileDamageAfterStartup(t *testing.T) {
	dir := spriteDir(t)
	l := LoadRenderer(dir, 1)
	os.WriteFile(filepath.Join(dir, "alert.png"), mustRead(t, filepath.Join(dir, "alert.png"))[:80], 0o644)
	os.Remove(filepath.Join(dir, "curious.png"))
	l.Renderer.Render(restInput(Calm))
	f := l.Renderer.Render(RenderInput{Mood: Curious, Delta: 20 * time.Millisecond})
	if l.Renderer.Name() != "vector" || len(f.Ops) == 0 {
		t.Errorf("應退回向量：%s", l.Renderer.Name())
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
