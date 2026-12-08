package pet

import (
	"fmt"
	"image"
)

// SpriteRenderer 用 6 張 512×512 差分 PNG 繪製角色：mood 之間 crossfade 120ms，
// 呼吸、彈跳與游標微追隨用整張圖的位移與縮放完成，不重畫臉部。
type SpriteRenderer struct {
	a      *anim
	frames map[string]image.Image
}

// NewSpriteRenderer 以已解碼且尺寸正確的 6 張圖建立 renderer。缺任何一張就回傳錯誤，不會 panic。
func NewSpriteRenderer(frames map[string]image.Image, seed uint64) (*SpriteRenderer, error) {
	for _, name := range FrameNames {
		img := frames[name]
		if img == nil {
			return nil, fmt.Errorf("缺少差分 %s", name)
		}
		if b := img.Bounds(); b.Dx() != CanvasSize || b.Dy() != CanvasSize {
			return nil, fmt.Errorf("差分 %s 為 %d×%d，需為 %d×%d", name, b.Dx(), b.Dy(), CanvasSize, CanvasSize)
		}
	}
	own := make(map[string]image.Image, len(FrameNames))
	for _, name := range FrameNames {
		own[name] = frames[name]
	}
	return &SpriteRenderer{a: newAnim(seed), frames: own}, nil
}

func (*SpriteRenderer) Name() string { return "sprite" }

// 游標微追隨時整張圖的最大位移（畫布單位）。
const spriteLook = 4

func (s *SpriteRenderer) Render(in RenderInput) Frame {
	st := s.a.step(in)
	full := Rect{0, 0, CanvasSize, CanvasSize}
	sprite := func(name string, alpha float32) Op {
		return Op{Kind: OpSprite, R: full, Image: s.frames[name], Name: name, Alpha: alpha}
	}
	var ops []Op
	switch {
	case st.asleep:
		ops = []Op{sprite("sleep", 1)}
	default:
		cur := string(st.mood)
		if st.blink >= 0.5 {
			cur = "blink"
		}
		if st.blend < 1 && st.prev != st.mood {
			ops = []Op{sprite(string(st.prev), 1), sprite(cur, st.blend)}
		} else {
			ops = []Op{sprite(cur, 1)}
		}
	}
	dx := st.look.X * spriteLook
	dy := st.look.Y*spriteLook + st.mouth*2 // 說話時整張圖輕微上下晃，沒有嘴型差分可換
	for i := range ops {
		ops[i].R.X += dx
		ops[i].R.Y += dy
	}
	finalize(ops, st.breath, st.bounce)
	return Frame{Ops: ops, Next: st.next}
}

// Loaded 是 LoadRenderer 的結果。Renderer 永遠可用。
type Loaded struct {
	Renderer  CharacterRenderer
	Character *Character // 角色包契約；角色包目錄無法讀取時為預設內建值
	// FellBack 為 true 時代表要求的 PNG 皮膚載入失敗，已退回向量保底皮膚；Err 說明原因。
	FellBack bool
	Err      error
}

// LoadRenderer 依角色包目錄選擇 renderer：skin 為 png 且 6 張都有效就用 SpriteRenderer，
// 其餘一律是向量保底皮膚。dir 為空代表使用內建預設角色。任何缺失、損壞或尺寸不符都只會退回，
// 不 panic，也不在待機時重複嘗試載入。
func LoadRenderer(dir string, seed uint64) Loaded {
	def := &Character{Schema: 1, ID: "default", Name: "SideEye", Voice: "dry_wit", Canvas: CanvasSize, Skin: SkinVector,
		HoldMS: map[string]int{"side_eye": defaultHoldS, "curious": defaultHoldC}}
	if dir == "" {
		return Loaded{Renderer: NewVectorRenderer(seed), Character: def}
	}
	c, frames, err := LoadFrames(dir)
	if err != nil {
		return Loaded{Renderer: NewVectorRenderer(seed), Character: def, FellBack: true, Err: err}
	}
	if c.Skin != SkinPNG {
		return Loaded{Renderer: NewVectorRenderer(seed), Character: c}
	}
	sr, err := NewSpriteRenderer(frames, seed)
	if err != nil {
		return Loaded{Renderer: NewVectorRenderer(seed), Character: c, FellBack: true, Err: err}
	}
	return Loaded{Renderer: sr, Character: c}
}
