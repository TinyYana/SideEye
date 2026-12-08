package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	webassets "github.com/TinyYana/SideEye/web"
)

// 角色只准用實心方塊集合與空白，嚴禁細線 ASCII 線稿字元。
const (
	solidBlocks = "█▀▄▌▐▛▜▙▟▘▝▖▗"
	halfBlocks  = "█▀▄"
	thinLines   = "/\\|_'.,-()"
)

type mascotPose struct {
	Ch          []string          `json:"ch"`
	Fg          []string          `json:"fg"`
	Bg          []string          `json:"bg"`
	Palette     map[string]string `json:"palette"`
	PaletteHigh map[string]string `json:"palette_high"`
}

type mascotDef struct {
	Name    string                `json:"name"`
	Cols    int                   `json:"cols"`
	Rows    int                   `json:"rows"`
	QW      int                   `json:"qw"`
	QH      int                   `json:"qh"`
	Palette map[string]string     `json:"palette"`
	Poses   map[string]mascotPose `json:"poses"`
}

type mascotFile struct {
	Version  int                  `json:"version"`
	Default  string               `json:"default"`
	Mascots  map[string]mascotDef `json:"mascots"`
	rawBytes []byte
}

func loadMascotFile(t *testing.T) mascotFile {
	t.Helper()
	raw, err := webassets.Assets.ReadFile("mascots.json")
	if err != nil {
		t.Fatalf("read embedded mascots.json: %v", err)
	}
	var f mascotFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("mascots.json 不是合法 JSON：%v", err)
	}
	f.rawBytes = raw
	return f
}

var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func TestMascotsJSONServedAndComplete(t *testing.T) {
	srv, err := NewServer(Config{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	req := httptest.NewRequest(http.MethodGet, "/mascots.json", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /mascots.json status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var served mascotFile
	if err := json.Unmarshal(rec.Body.Bytes(), &served); err != nil {
		t.Fatalf("served mascots.json invalid: %v", err)
	}
	if served.Default != "a" {
		t.Fatalf("default mascot = %q, want a", served.Default)
	}
	for _, id := range []string{"a", "b"} {
		if _, ok := served.Mascots[id]; !ok {
			t.Fatalf("mascots.json missing candidate %q", id)
		}
	}
}

func TestMascotGridsAreSolidBlocksOnly(t *testing.T) {
	f := loadMascotFile(t)
	poseNames := []string{"calm", "blink", "side_eye", "curious", "alert"}
	// 候選 A：約 5–7 列 × 9–13 欄；候選 B：約 8–10 列（半塊 2 倍垂直解析度）
	bounds := map[string][4]int{"a": {5, 7, 9, 13}, "b": {8, 10, 8, 18}}

	for id, m := range f.Mascots {
		b, ok := bounds[id]
		if !ok {
			t.Fatalf("unexpected mascot %q", id)
		}
		if m.Rows < b[0] || m.Rows > b[1] || m.Cols < b[2] || m.Cols > b[3] {
			t.Fatalf("mascot %s size %dx%d out of range rows %d–%d cols %d–%d", id, m.Cols, m.Rows, b[0], b[1], b[2], b[3])
		}
		if m.QW < 1 || m.QH < 1 {
			t.Fatalf("mascot %s needs positive qw/qh", id)
		}
		allowed := solidBlocks + " "
		if id == "b" {
			allowed = halfBlocks + " "
		}
		for _, pn := range poseNames {
			p, ok := m.Poses[pn]
			if !ok {
				t.Fatalf("mascot %s missing pose %s", id, pn)
			}
			if len(p.Ch) != m.Rows || len(p.Fg) != m.Rows || len(p.Bg) != m.Rows {
				t.Fatalf("mascot %s pose %s row count mismatch", id, pn)
			}
			for r := 0; r < m.Rows; r++ {
				for _, row := range []string{p.Ch[r], p.Fg[r], p.Bg[r]} {
					if utf8.RuneCountInString(row) != m.Cols {
						t.Fatalf("mascot %s pose %s row %d has %d cols, want %d", id, pn, r, utf8.RuneCountInString(row), m.Cols)
					}
				}
				chs, fgs, bgs := []rune(p.Ch[r]), []rune(p.Fg[r]), []rune(p.Bg[r])
				for c := 0; c < m.Cols; c++ {
					ch := chs[c]
					if strings.ContainsRune(thinLines, ch) {
						t.Fatalf("mascot %s pose %s (%d,%d) uses thin line char %q", id, pn, c, r, ch)
					}
					if !strings.ContainsRune(allowed, ch) {
						t.Fatalf("mascot %s pose %s (%d,%d) char %q not in solid block set", id, pn, c, r, ch)
					}
					if ch == ' ' {
						if fgs[c] != ' ' || bgs[c] != ' ' {
							t.Fatalf("mascot %s pose %s (%d,%d) blank cell must not carry colors", id, pn, c, r)
						}
						continue
					}
					if !validColorKey(m, p, string(fgs[c])) {
						t.Fatalf("mascot %s pose %s (%d,%d) fg key %q has no color", id, pn, c, r, fgs[c])
					}
					if bgs[c] != ' ' {
						if !validColorKey(m, p, string(bgs[c])) {
							t.Fatalf("mascot %s pose %s (%d,%d) bg key %q has no color", id, pn, c, r, bgs[c])
						}
						// 實心 █ 不需要背景色；半塊必須雙色，上下撞色也要有明確 bg
						if ch == '█' {
							t.Fatalf("mascot %s pose %s (%d,%d) full block must not carry bg", id, pn, c, r)
						}
						if bgs[c] == fgs[c] {
							t.Fatalf("mascot %s pose %s (%d,%d) fg == bg wastes a half block", id, pn, c, r)
						}
					}
				}
			}
		}
		for k, v := range m.Palette {
			if !hexColor.MatchString(v) {
				t.Fatalf("mascot %s palette %s = %q is not #rrggbb", id, k, v)
			}
		}
		for pn, p := range m.Poses {
			for _, pal := range []map[string]string{p.Palette, p.PaletteHigh} {
				for k, v := range pal {
					if !hexColor.MatchString(v) {
						t.Fatalf("mascot %s pose %s palette %s = %q is not #rrggbb", id, pn, k, v)
					}
				}
			}
		}

		// 四態一眼可辨：每個姿勢的字元或色彩格必須彼此不同
		sig := map[string]string{}
		for _, pn := range poseNames {
			p := m.Poses[pn]
			s := strings.Join(p.Ch, "\n") + "|" + strings.Join(p.Fg, "\n") + "|" + strings.Join(p.Bg, "\n")
			if other, dup := sig[s]; dup {
				t.Fatalf("mascot %s poses %s and %s are identical", id, pn, other)
			}
			sig[s] = pn
		}
	}

	// B 必須真的使用雙色半塊（▀/▄ 搭配 bg），而不是只有單色剪影
	b := f.Mascots["b"]
	twoTone := 0
	for _, row := range b.Poses["calm"].Bg {
		twoTone += len(strings.ReplaceAll(row, " ", ""))
	}
	if twoTone < 20 {
		t.Fatalf("mascot b calm pose has only %d two-tone cells, want >= 20", twoTone)
	}
}

// 回歸：舊版 ASCII 線稿角色與依賴字型的格子樣式不得回來。
func TestFrontendHasNoThinLineMascotRegression(t *testing.T) {
	read := func(name string) string {
		raw, err := webassets.Assets.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(raw)
	}
	js, css, html := read("app.js"), read("styles.css"), read("index.html")
	for _, banned := range []string{"CHIBI_POSES", `"|v|v|"`, "/[*]\\", "ch-cell", "ch-hair", "GRID_COLS"} {
		if strings.Contains(js, banned) || strings.Contains(css, banned) {
			t.Fatalf("legacy ASCII mascot artifact %q must not return", banned)
		}
	}
	for _, want := range []string{`get("mascot")`, "/mascots.json", "QUADRANTS", "fillRect", "reducedMotionQuery.matches"} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
	if !strings.Contains(css, "image-rendering: pixelated") {
		t.Fatalf("styles.css must render the mascot canvas without smoothing")
	}
	if !strings.Contains(css, "prefers-reduced-motion: reduce") {
		t.Fatalf("styles.css must keep prefers-reduced-motion support")
	}
	if strings.Contains(html, "字符旁觀者") {
		t.Fatalf("index.html still describes the mascot as a character-grid figure")
	}
}

func validColorKey(m mascotDef, p mascotPose, key string) bool {
	if key == "X" { // 語意強調色，由前端依訊號標籤決定
		return true
	}
	if _, ok := p.Palette[key]; ok {
		return true
	}
	_, ok := m.Palette[key]
	return ok
}
