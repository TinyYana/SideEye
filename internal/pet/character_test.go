package pet

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultCharacterPack(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "assets", "characters", "default"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Skin != SkinVector || c.HoldMS["side_eye"] != 1500 {
		t.Fatalf("unexpected default pack: %+v", c)
	}
}

const base = `{"schema":1,"id":"x","name":"X","voice":"mentor","canvas":512,"skin":"vector_eyes"%s}`

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"schema":       strings.Replace(base, `"schema":1`, `"schema":2`, 1),
		"voice":        strings.Replace(base, `mentor`, `shouty`, 1),
		"canvas":       strings.Replace(base, `512`, `256`, 1),
		"skin":         strings.Replace(base, `vector_eyes`, `gif`, 1),
		"unknown key":  `{"schema":1,"id":"x","name":"X","voice":"mentor","canvas":512,"skin":"vector_eyes","oops":1}`,
		"png no frame": strings.Replace(base, `vector_eyes`, `png`, 1),
		"hold range":   `{"schema":1,"id":"x","name":"X","voice":"mentor","canvas":512,"skin":"vector_eyes","hold_ms":{"curious":5}}`,
		"hold alert":   `{"schema":1,"id":"x","name":"X","voice":"mentor","canvas":512,"skin":"vector_eyes","hold_ms":{"alert":900}}`,
		"frame path":   `{"schema":1,"id":"x","name":"X","voice":"mentor","canvas":512,"skin":"png","frames":{"calm":"../a.png","curious":"b.png","side_eye":"c.png","alert":"d.png","blink":"e.png","sleep":"f.png"}}`,
	}
	for name, body := range cases {
		if _, err := Parse([]byte(strings.ReplaceAll(body, "%s", ""))); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := Parse([]byte(strings.ReplaceAll(base, "%s", ""))); err != nil {
		t.Fatalf("valid base rejected: %v", err)
	}
}

func TestLoadChecksPNGSize(t *testing.T) {
	dir := t.TempDir()
	frames := ""
	for i, name := range FrameNames {
		size := CanvasSize
		if name == "sleep" {
			size = 256 // 故意錯誤
		}
		f, _ := os.Create(filepath.Join(dir, name+".png"))
		if err := png.Encode(f, image.NewGray(image.Rect(0, 0, size, size))); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if i > 0 {
			frames += ","
		}
		frames += `"` + name + `":"` + name + `.png"`
	}
	body := `{"schema":1,"id":"x","name":"X","voice":"gremlin","canvas":512,"skin":"png","frames":{` + frames + `}}`
	if err := os.WriteFile(filepath.Join(dir, "character.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "256") {
		t.Fatalf("want size error, got %v", err)
	}
}

func TestParseRejectsTrailingAndOversize(t *testing.T) {
	good := strings.ReplaceAll(base, "%s", "")
	if _, err := Parse([]byte(good + good)); err == nil {
		t.Error("second JSON value accepted")
	}
	if _, err := Parse([]byte(good + " x")); err == nil {
		t.Error("trailing junk accepted")
	}
	if _, err := Parse([]byte(good + strings.Repeat(" ", MaxCharacterBytes))); err == nil {
		t.Error("oversize accepted")
	}
}

func TestLoadRejectsTruncatedPNG(t *testing.T) {
	dir := t.TempDir()
	frames := ""
	for i, name := range FrameNames {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, CanvasSize, CanvasSize))); err != nil {
			t.Fatal(err)
		}
		data := buf.Bytes()
		if name == "alert" {
			data = data[:len(data)/2] // 檔頭完整、像素資料被截斷
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			frames += ","
		}
		frames += `"` + name + `":"` + name + `.png"`
	}
	body := `{"schema":1,"id":"x","name":"X","voice":"gremlin","canvas":512,"skin":"png","frames":{` + frames + `}}`
	if err := os.WriteFile(filepath.Join(dir, "character.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "alert") {
		t.Fatalf("want truncated alert.png error, got %v", err)
	}
}

func TestMachineLadder(t *testing.T) {
	c, _ := Parse([]byte(strings.ReplaceAll(base, "%s", "")))
	m := c.NewMachine()
	t0 := time.Unix(0, 0)
	ms := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Millisecond) }

	if !m.Set(Curious, t0) {
		t.Fatal("Calm -> Curious should apply")
	}
	if m.Set(SideEye, ms(100)) {
		t.Fatal("lower level must not interrupt higher level")
	}
	if got := m.Tick(ms(3999)); got != Curious {
		t.Fatalf("before hold: %s", got)
	}
	if got := m.Tick(ms(4000)); got != SideEye {
		t.Fatalf("Curious should step down to SideEye, got %s", got)
	}
	if got := m.Tick(ms(4000 + 1500 + 10)); got != Calm {
		t.Fatalf("SideEye should settle to Calm, got %s", got)
	}
	if _, ok := m.NextChange(); ok {
		t.Fatal("Calm has nothing scheduled")
	}

	m.Set(Alert, ms(10000))
	if got := m.Tick(ms(10000 + 3600000)); got != Alert {
		t.Fatalf("Alert must persist until Ack, got %s", got)
	}
	if _, ok := m.NextChange(); ok {
		t.Fatal("Alert has nothing scheduled")
	}
	m.Ack(ms(20000))
	if got := m.Tick(ms(20000)); got != Calm {
		t.Fatalf("Ack -> %s", got)
	}
}

func TestMoodLevel(t *testing.T) {
	for i, m := range []Mood{Calm, SideEye, Curious, Alert} {
		if m.Level() != i || !m.Valid() {
			t.Errorf("%s level = %d", m, m.Level())
		}
	}
	if Mood("angry").Valid() {
		t.Error("unknown mood accepted")
	}
}
