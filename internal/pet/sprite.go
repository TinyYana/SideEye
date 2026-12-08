package pet

import (
	"fmt"
	"image"
	"runtime/debug"
	"sort"
)

// SpriteRenderer 用 6 張 512×512 差分 PNG 繪製角色：mood 之間 crossfade 120ms，
// 呼吸、彈跳與游標微追隨用整張圖的位移與縮放完成，不重畫臉部。
//
// 記憶體：差分只在要畫時才解碼，常駐最多 maxResident 張（目前姿勢加 crossfade 的上一姿勢，
// 或穩態的目前姿勢加 blink／另一個嘴型），其餘立刻丟掉讓 GC 回收。
type SpriteRenderer struct {
	a        *anim
	seed     uint64
	load     FrameLoader
	hasTalk  bool
	cache    map[string]image.Image
	fallback *VectorRenderer // 執行中解碼失敗後永久改用向量保底，之後不再碰檔案
	err      error
}

// FrameLoader 按名稱解碼一張差分。每次呼叫都回傳新圖，快取由 SpriteRenderer 管理。
type FrameLoader func(name string) (image.Image, error)

// maxResident 是同時常駐的差分上限。
const maxResident = 2

// NewSpriteRenderer 以按需解碼的 load 建立 renderer；建立時不解碼任何圖。
func NewSpriteRenderer(load FrameLoader, seed uint64) *SpriteRenderer {
	return &SpriteRenderer{a: newAnim(seed), seed: seed, load: load, cache: make(map[string]image.Image, maxResident)}
}

// Err 回傳執行中退回向量保底的原因；沒有退回時為 nil。
func (s *SpriteRenderer) Err() error { return s.err }

// get 取得 name 的圖，必要時先淘汰不在 need 內的常駐圖再解碼，所以常駐數永遠不超過上限。
func (s *SpriteRenderer) get(name string, need map[string]bool) (image.Image, error) {
	if img, ok := s.cache[name]; ok {
		return img, nil
	}
	for len(s.cache) >= maxResident {
		evicted := false
		for n := range s.cache {
			if !need[n] {
				delete(s.cache, n)
				evicted = true
				break
			}
		}
		if !evicted {
			break
		}
	}
	img, err := s.load(name)
	if err == nil && img == nil {
		err = fmt.Errorf("差分 %s 為空", name)
	}
	if err != nil {
		return nil, fmt.Errorf("載入差分 %s：%w", name, err)
	}
	s.cache[name] = img
	return img, nil
}

// settle 在一幀完成後丟掉不再需要的圖：只留本幀用到的，加上空位足夠時的 companion
// （底下的 mood、blink 或另一個嘴型）。兩張都留著可避免每次眨眼或嘴型切換都重新解碼與上傳貼圖。
// 回傳仍常駐的名稱，供 gui 同步釋放位圖。
func (s *SpriteRenderer) settle(used map[string]bool, companion string) []string {
	if _, ok := s.cache[companion]; ok && !used[companion] && len(used) < maxResident {
		used[companion] = true
	}
	out := make([]string, 0, maxResident)
	for n := range s.cache {
		if !used[n] {
			delete(s.cache, n)
			continue
		}
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (s *SpriteRenderer) Name() string {
	if s.fallback != nil {
		return s.fallback.Name()
	}
	return "sprite"
}

// 游標微追隨時整張圖的最大位移（畫布單位）。
const spriteLook = 4

func (s *SpriteRenderer) Render(in RenderInput) Frame {
	if s.fallback != nil {
		return s.fallback.Render(in)
	}
	st := s.a.step(in)
	var names [2]string // 繪製順序：底圖、（crossfade 中的）上層圖
	n := 1
	companion := "blink"
	talk := in.Talking && st.mood == Calm && s.hasTalk
	switch {
	case st.asleep:
		names[0] = "sleep"
	default:
		cur := string(st.mood)
		if st.blink >= 0.5 {
			cur, companion = "blink", string(st.mood)
		} else if talk {
			companion = "talk"
			if st.mouth >= 0.5 {
				cur, companion = "talk", "calm"
			}
		}
		names[0] = cur
		if st.blend < 1 && st.prev != st.mood {
			names[0], names[1], n = string(st.prev), cur, 2
		}
	}
	need := map[string]bool{names[0]: true}
	if n == 2 {
		need[names[1]] = true
	}
	imgs := [2]image.Image{}
	for i := 0; i < n; i++ {
		img, err := s.get(names[i], need)
		if err != nil { // 檔案在執行中被刪或損壞：永久退回向量，不 panic、不重試
			s.err, s.cache = err, nil
			s.fallback = NewVectorRenderer(s.seed)
			return s.fallback.Render(in)
		}
		imgs[i] = img
	}
	full := Rect{0, 0, CanvasSize, CanvasSize}
	ops := make([]Op, n)
	for i := 0; i < n; i++ {
		alpha := float32(1)
		if i == 1 {
			alpha = st.blend
		}
		ops[i] = Op{Kind: OpSprite, R: full, Image: imgs[i], Name: names[i], Alpha: alpha}
	}
	dx := st.look.X * spriteLook
	dy := st.look.Y * spriteLook
	if !talk {
		dy += st.mouth * 2 // 未提供嘴型的狀態沿用輕微晃動
	}
	for i := range ops {
		ops[i].R.X += dx
		ops[i].R.Y += dy
	}
	finalize(ops, st.breath, st.bounce)
	return Frame{Ops: ops, Next: st.next, Defer: st.until, Retain: s.settle(need, companion)}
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
	c, paths, err := loadCharacter(dir)
	if err != nil {
		return Loaded{Renderer: NewVectorRenderer(seed), Character: def, FellBack: true, Err: err}
	}
	if c.Skin != SkinPNG {
		return Loaded{Renderer: NewVectorRenderer(seed), Character: c}
	}
	for _, name := range FrameNames {
		if paths[name] == "" {
			return Loaded{Renderer: NewVectorRenderer(seed), Character: c, FellBack: true, Err: fmt.Errorf("缺少差分 %s", name)}
		}
	}
	debug.FreeOSMemory() // 驗證時的暫時解碼已丟棄；趁常駐前把堆積的堆還給作業系統，壓低起始 footprint
	load := func(name string) (image.Image, error) { return decodeFrame(paths[name], c.Canvas) }
	sr := NewSpriteRenderer(load, seed)
	sr.hasTalk = paths["talk"] != ""
	return Loaded{Renderer: sr, Character: c}
}
