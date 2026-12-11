package pet

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/assets"
)

var defaultPackDir = filepath.Join("..", "..", "assets", "characters", "default")

func TestDefaultCharacterPack(t *testing.T) {
	loaded := LoadRenderer(defaultPackDir, 1)
	r, ok := loaded.Renderer.(*SpriteRenderer)
	if !ok || loaded.Err != nil || loaded.FellBack || loaded.Character.Skin != SkinPNG || loaded.Character.HoldMS["side_eye"] != 1500 {
		t.Fatalf("default pack did not load into SpriteRenderer: %+v", loaded)
	}
	if len(r.cache) != 0 {
		t.Fatal("sprite pixels must be loaded on demand")
	}
	files := map[string]string{
		"calm": "idle_open.png", "blink": "idle_blink.png",
		"side_eye": "side_eye.png", "curious": "curious.png",
		"talk": "talk_open.png", "smug": "smug.png",
	}
	if loaded.Character.Frames["alert"] != files["talk"] || loaded.Character.Frames["sleep"] != files["blink"] {
		t.Fatal("alert and sleep must use the packaged talk and blink files")
	}
	r.Render(RenderInput{Mood: Calm, Talking: true})
	talking := r.Render(RenderInput{Mood: Calm, Talking: true, Delta: 160 * time.Millisecond})
	if len(talking.Ops) != 1 || talking.Ops[0].Name != "talk" || talking.Ops[0].Image == nil {
		t.Fatalf("talking did not use the packaged mouth frame: %+v", talking.Ops)
	}
	open, closed := r.cache["talk"], r.cache["calm"]
	if open == nil || closed == nil {
		t.Fatalf("mouth cycling must retain its open and closed poses: %v", talking.Retain)
	}
	for _, pose := range []string{"calm", "talk", "calm", "talk"} {
		f := r.Render(RenderInput{Mood: Calm, Talking: true, Delta: 160 * time.Millisecond})
		if len(f.Ops) != 1 || f.Ops[0].Name != pose || len(f.Retain) != maxResident ||
			len(r.cache) != maxResident || r.cache["calm"] != closed || r.cache["talk"] != open {
			t.Fatalf("mouth cycling must reuse the two decoded poses: %v", f.Retain)
		}
	}

	neutral := readPackPNG(t, filepath.Join(defaultPackDir, files["calm"]))
	bounds := verifyPackSilhouette(t, neutral)
	face := image.Rect(160, 205, 355, 335)
	for state, file := range files {
		if loaded.Character.Frames[state] != file {
			t.Fatalf("SpriteRenderer is missing %s (%s)", state, file)
		}
		im := readPackPNG(t, filepath.Join(defaultPackDir, file))
		if im.Bounds() != neutral.Bounds() {
			t.Fatalf("%s bounds are %s", file, im.Bounds())
		}
		decoded, err := r.load(state)
		sprite, ok := decoded.(*image.NRGBA)
		if err != nil || !ok || !bytes.Equal(sprite.Pix, im.Pix) {
			t.Fatalf("SpriteRenderer cannot decode %s as %s: %v", state, file, err)
		}
		changes := 0
		for y := range CanvasSize {
			for x := range CanvasSize {
				p, q := im.NRGBAAt(x, y), neutral.NRGBAAt(x, y)
				if p == q {
					continue
				}
				if p.A != q.A || !image.Pt(x, y).In(face) {
					t.Fatalf("%s changes the silhouette or pixels outside the face at %d,%d", file, x, y)
				}
				changes++
			}
		}
		if file != files["calm"] && changes == 0 {
			t.Fatalf("%s has no expression changes", file)
		}
	}
	t.Logf("6 RGBA8 sprites at 512x512. Alpha matches at all %d pixels. Margins L/T/R/B: %d/%d/%d/%d px.",
		CanvasSize*CanvasSize, bounds.Min.X, bounds.Min.Y, CanvasSize-bounds.Max.X, CanvasSize-bounds.Max.Y)
}

func TestEmbeddedDefaultPackExcludesKeshinAndMatchesDisk(t *testing.T) {
	packFS, err := assets.DefaultPack()
	if err != nil {
		t.Fatal(err)
	}
	var gotFiles []string
	err = fs.WalkDir(packFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != "." {
			gotFiles = append(gotFiles, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(gotFiles)
	wantFiles := []string{"character.json", "curious.png", "idle_blink.png", "idle_open.png", "side_eye.png", "smug.png", "talk_open.png"}
	if len(gotFiles) != len(wantFiles) {
		t.Fatalf("DefaultPack files = %v, want %v", gotFiles, wantFiles)
	}
	for i := range wantFiles {
		if gotFiles[i] != wantFiles[i] {
			t.Fatalf("DefaultPack files = %v, want %v", gotFiles, wantFiles)
		}
	}

	loaded := LoadRenderer("", 1)
	r, ok := loaded.Renderer.(*SpriteRenderer)
	if !ok || loaded.Err != nil || loaded.FellBack || loaded.Character == nil || loaded.Character.ID != "default" || loaded.Character.Skin != SkinPNG {
		t.Fatalf("LoadRenderer(\"\") did not load embedded PR #11 SpriteRenderer: %+v", loaded)
	}
	if len(r.cache) != 0 {
		t.Fatal("embedded default sprite pixels must be loaded on demand")
	}
	files := map[string]string{
		"calm": "idle_open.png", "blink": "idle_blink.png", "sleep": "idle_blink.png",
		"side_eye": "side_eye.png", "curious": "curious.png",
		"talk": "talk_open.png", "alert": "talk_open.png", "smug": "smug.png",
	}
	for state, file := range files {
		if loaded.Character.Frames[state] != file {
			t.Fatalf("embedded character missing frame %s -> %s", state, file)
		}
		disk := readPackPNG(t, filepath.Join(defaultPackDir, file))
		decoded, err := r.load(state)
		sprite, ok := decoded.(*image.NRGBA)
		if err != nil || !ok || !bytes.Equal(sprite.Pix, disk.Pix) {
			t.Fatalf("embedded frame %s (%s) mismatch: err=%v ok=%v", state, file, err, ok)
		}
	}
}

func readPackPNG(t *testing.T, path string) *image.NRGBA {
	t.Helper()
	data := mustRead(t, path)
	// IHDR bit depth 8 and color type 6 identify the 32-bit RGBA encoding.
	if len(data) < 26 || data[24] != 8 || data[25] != 6 {
		t.Fatalf("%s is not an RGBA8 PNG", path)
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	im, ok := decoded.(*image.NRGBA)
	if !ok {
		t.Fatalf("%s decoded as %T", path, decoded)
	}
	return im
}

func verifyPackSilhouette(t *testing.T, im *image.NRGBA) image.Rectangle {
	t.Helper()
	bounds := image.Rectangle{}
	// A single 8-connected silhouette at this threshold permits antialiasing
	// and intentional gaps between strands while rejecting background islands.
	opaque := make(map[image.Point]bool)
	start := image.Point{}
	for y := range CanvasSize {
		for x := range CanvasSize {
			p := image.Pt(x, y)
			a := im.NRGBAAt(x, y).A
			if a > 0 {
				bounds = bounds.Union(image.Rectangle{Min: p, Max: p.Add(image.Pt(1, 1))})
			}
			if a >= 16 {
				opaque[p] = true
				start = p
			}
		}
	}
	if bounds.Min.Y < 32 || bounds.Min.Y > 76 {
		t.Fatalf("top margin must be 6–15%%: bounds %s", bounds)
	}
	for _, margin := range []int{bounds.Min.X, CanvasSize - bounds.Max.X} {
		if margin < 62 || margin > 88 {
			t.Fatalf("side margins must be 12–17%%: bounds %s", bounds)
		}
	}
	bottomOpaque := 0
	for x := range CanvasSize {
		if im.NRGBAAt(x, CanvasSize-1).A >= 128 {
			bottomOpaque++
		}
	}
	if bounds.Max.Y != CanvasSize || bottomOpaque == 0 {
		t.Fatalf("character is not opaque at the bottom anchor: bounds %s (bottomOpaque=%d)", bounds, bottomOpaque)
	}
	delete(opaque, start)
	queue := []image.Point{start}
	for i := 0; i < len(queue); i++ {
		p := queue[i]
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				q := p.Add(image.Pt(dx, dy))
				if opaque[q] {
					delete(opaque, q)
					queue = append(queue, q)
				}
			}
		}
	}
	if len(opaque) != 0 {
		t.Fatalf("%d disconnected silhouette pixels", len(opaque))
	}
	return bounds
}

func TestDefaultCharacterPackKeshin(t *testing.T) {
	type eye struct {
		White, Iris, Lid string
		Offset           [2]int
	}
	var model struct {
		Schema int
		Size   [2]int
		Base   []string
		Layers []struct {
			ID, Src    string
			X, Y, W, H int
		}
		Expressions map[string]struct {
			Eyes            map[string]eye
			Mouth, Fallback string
		}
		Motion struct {
			Pivot  [2]int
			Breath struct {
				PeriodMS int     `json:"period_ms"`
				ScaleY   float64 `json:"scale_y"`
			}
			Look struct {
				MaxPx  [2]int  `json:"max_px"`
				Bounce float64 `json:"bounce_px"`
				Settle int     `json:"settle_ms"`
			}
			Blink struct {
				Expression string
				Interval   [2]int `json:"interval_ms"`
				Close      int    `json:"close_ms"`
				Open       int    `json:"open_ms"`
			}
			Talk struct {
				Open     string
				PeriodMS int `json:"period_ms"`
			}
		}
	}
	root := filepath.Join(defaultPackDir, "keshin")
	if err := json.Unmarshal(mustRead(t, filepath.Join(root, "model.json")), &model); err != nil {
		t.Fatal(err)
	}
	if model.Schema != 1 || model.Size != [2]int{CanvasSize, CanvasSize} || model.Motion.Pivot != [2]int{256, 512} {
		t.Fatalf("invalid model schema, canvas, or pivot: %d %v %v", model.Schema, model.Size, model.Motion.Pivot)
	}
	canvas := image.Rect(0, 0, CanvasSize, CanvasSize)
	type part struct {
		im   *image.NRGBA
		rect image.Rectangle
	}
	layers := make(map[string]part, len(model.Layers))
	for _, layer := range model.Layers {
		r := image.Rect(layer.X, layer.Y, layer.X+layer.W, layer.Y+layer.H)
		if layer.ID == "" || layers[layer.ID].im != nil || filepath.Base(layer.Src) != layer.Src || r.Empty() || !r.In(canvas) {
			t.Fatalf("invalid or duplicate layer: %+v", layer)
		}
		im := readPackPNG(t, filepath.Join(root, "parts", layer.Src))
		if im.Bounds().Size() != r.Size() {
			t.Fatalf("%s has size %v, expected %v", layer.Src, im.Bounds().Size(), r.Size())
		}
		layers[layer.ID] = part{im, r}
	}
	get := func(id string) part {
		t.Helper()
		p, ok := layers[id]
		if !ok {
			t.Fatalf("model references missing layer %q", id)
		}
		return p
	}
	rig := image.NewNRGBA(canvas)
	for _, id := range model.Base {
		p := get(id)
		draw.Draw(rig, p.rect, p.im, image.Point{}, draw.Over)
	}
	look, blink, talk, breath := model.Motion.Look, model.Motion.Blink, model.Motion.Talk, model.Motion.Breath
	if look.MaxPx[0] <= 0 || look.MaxPx[1] <= 0 || look.Bounce <= 0 || look.Settle <= 0 ||
		blink.Interval[0] <= 0 || blink.Interval[1] <= blink.Interval[0] || blink.Close <= 0 || blink.Open <= 0 ||
		breath.PeriodMS <= 0 || breath.ScaleY <= 0 || talk.PeriodMS <= 0 {
		t.Fatal("invalid motion settings")
	}
	if model.Expressions[blink.Expression].Fallback == "" {
		t.Fatal("blink points to a missing expression")
	}
	_ = get(talk.Open)
	files := map[string]string{
		"idle": "idle_open.png", "blink": "idle_blink.png", "side_eye": "side_eye.png",
		"curious": "curious.png", "smug": "smug.png", "alert": "talk_open.png",
	}
	for name, file := range files {
		ex := model.Expressions[name]
		if ex.Fallback != file || len(ex.Eyes) != 2 {
			t.Fatalf("%s lacks its fallback or eye layers", name)
		}
		snapshot := readPackPNG(t, filepath.Join(defaultPackDir, file))
		// Recompose the neutral pose and the extremes of pupil motion. The clip
		// is drawn in eye coordinates before the iris is composited onto the rig.
		for _, dir := range []int{0, -1, 1} {
			frame := image.NewNRGBA(canvas)
			draw.Draw(frame, canvas, rig, image.Point{}, draw.Src)
			for _, side := range []string{"left", "right"} {
				e := ex.Eyes[side]
				if e.White != "" {
					white, iris := get(e.White), get(e.Iris)
					draw.Draw(frame, white.rect, white.im, image.Point{}, draw.Over)
					move := image.Pt(e.Offset[0], e.Offset[1])
					move = move.Add(image.Pt(look.MaxPx[0]+int(math.Ceil(look.Bounce)), look.MaxPx[1]+int(math.Ceil(look.Bounce))).Mul(dir))
					moved := iris.rect.Add(move)
					clip := moved.Intersect(white.rect)
					draw.DrawMask(frame, clip, iris.im, clip.Min.Sub(moved.Min), white.im, clip.Min.Sub(white.rect.Min), draw.Over)
				}
				lid := get(e.Lid)
				draw.Draw(frame, lid.rect, lid.im, image.Point{}, draw.Over)
			}
			mouth := get(ex.Mouth)
			draw.Draw(frame, mouth.rect, mouth.im, image.Point{}, draw.Over)
			for y := range CanvasSize {
				for x := range CanvasSize {
					a, b := frame.NRGBAAt(x, y), snapshot.NRGBAAt(x, y)
					if a.A != b.A || (dir == 0 && !samePackPixel(a, b)) {
						t.Fatalf("%s: disjoint parts or mismatched fallback at %d,%d (motion %d): %v vs %v", name, x, y, dir, a, b)
					}
				}
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, "parts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(layers) {
		t.Fatalf("%d part files for %d declared layers", len(entries), len(layers))
	}
	t.Logf("%d RGBA part layers reassembled across %d expressions and two nonzero gaze offsets.", len(layers), len(files))
}

func samePackPixel(a, b color.NRGBA) bool {
	// Pillow and Go round intermediate premultiplied values differently.
	// Compare the displayed colors so faint edge pixels have the right weight.
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	return absPackDiff(ar, br) <= 4*257 && absPackDiff(ag, bg) <= 4*257 && absPackDiff(ab, bb) <= 4*257
}

func absPackDiff(a, b uint32) uint32 {
	return max(a, b) - min(a, b)
}

// 預設角色每一張差分的最底一列都有不透明像素：繪製框底緣貼視窗底緣時，人物下緣沒有透明留白，
// 貼螢幕底緣才是真的零縫隙。
func TestDefaultPackBottomRowOpaque(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(defaultPackDir, "*.png"))
	if err != nil || len(files) == 0 {
		t.Fatalf("找不到預設角色差分圖：%v", err)
	}
	for _, f := range files {
		im := readPackPNG(t, f)
		b, opaque := im.Bounds(), 0
		for x := b.Min.X; x < b.Max.X; x++ {
			if im.NRGBAAt(x, b.Max.Y-1).A >= 128 {
				opaque++
			}
		}
		if opaque == 0 {
			t.Errorf("%s 最底一列全透明，人物會懸空", filepath.Base(f))
		}
	}
}
