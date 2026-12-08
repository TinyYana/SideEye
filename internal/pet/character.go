// Package pet 擁有角色包契約（character.json）與桌寵的 4 級 mood 狀態機。繪製與視窗不在此處。
package pet

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/jsonx"
)

// Mood 同時是 Stage 2 輸出的 mood 欄位值。Level 對應 DESIGN_SYSTEM.md 的注意力打斷梯。
type Mood string

const (
	Calm    Mood = "calm"     // Lv.0 靜默：只有呼吸與眨眼
	SideEye Mood = "side_eye" // Lv.1 微表情：不出氣泡
	Curious Mood = "curious"  // Lv.2 短氣泡
	Alert   Mood = "alert"    // Lv.3 持續提示：直到使用者看過或忽略
)

var byLevel = [...]Mood{Calm, SideEye, Curious, Alert}

func (m Mood) Valid() bool { return m.Level() >= 0 }

// Level 回傳 0 至 3；未知值回傳 -1。
func (m Mood) Level() int {
	for i, v := range byLevel {
		if v == m {
			return i
		}
	}
	return -1
}

const (
	CanvasSize = 512
	// MaxCharacterBytes 限制 character.json 大小。
	MaxCharacterBytes = 64 << 10
	SkinPNG           = "png"
	defaultHoldS      = 1500 // ms
	defaultHoldC      = 4000 // ms
)

// FrameNames 是 PNG 角色包必備的狀態鍵：四種 mood 加眨眼與睡眠。多個鍵可共用同一張圖。
var FrameNames = []string{"calm", "curious", "side_eye", "alert", "blink", "sleep"}

func validFrameName(name string) bool {
	return name == "talk" || name == "smug" || slices.Contains(FrameNames, name)
}

var (
	idPattern    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	voices       = map[string]bool{"gremlin": true, "dry_wit": true, "mentor": true}
	holdableMood = map[string]bool{"side_eye": true, "curious": true}
)

// Character 是 character.json 的內容。
type Character struct {
	Schema int               `json:"schema"`
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Voice  string            `json:"voice"`
	Canvas int               `json:"canvas"`
	Skin   string            `json:"skin"`
	Frames map[string]string `json:"frames,omitempty"`
	HoldMS map[string]int    `json:"hold_ms,omitempty"`
}

// MaxFrameBytes 限制單張差分 PNG 的檔案大小，避免誤指到巨大檔案時整檔讀入。
const MaxFrameBytes = 4 << 20

// Load 讀取角色包目錄，驗證契約，並確認每張 PNG 存在、為 512×512 且像素資料完整。
func Load(dir string) (*Character, error) {
	fsys, err := openPackDir(dir)
	if err != nil {
		return nil, err
	}
	return loadCharacterFS(fsys)
}

func openPackDir(dir string) (fs.FS, error) {
	if dir == "" {
		return nil, fmt.Errorf("角色包目錄路徑為空")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s 不是角色包目錄", dir)
	}
	return os.DirFS(dir), nil
}

// loadCharacterFS 從 fs.FS 讀取並驗證 character.json 與每張差分 PNG。
// 驗證時一次只解碼一張並立即丟棄：啟動後不常駐任何像素，SpriteRenderer 在要畫時才按需解碼。
func loadCharacterFS(fsys fs.FS) (*Character, error) {
	if fsys == nil {
		return nil, fmt.Errorf("角色包檔案系統為空")
	}
	f, err := fsys.Open("character.json")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxCharacterBytes+1))
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, err
	}
	checked := make(map[string]bool, len(c.Frames))
	for name, file := range c.Frames {
		if !checked[file] {
			if _, err := decodeFrameFS(fsys, file, c.Canvas); err != nil {
				return nil, fmt.Errorf("frames.%s（%s）：%w", name, file, err)
			}
			checked[file] = true
		}
	}
	return c, nil
}

func decodeFrameFS(fsys fs.FS, file string, canvas int) (image.Image, error) {
	f, err := fsys.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxFrameBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFrameBytes {
		return nil, fmt.Errorf("超過上限 %d bytes", MaxFrameBytes)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data)) // 先只讀檔頭：尺寸不符就不配置像素記憶體
	if err != nil {
		return nil, fmt.Errorf("無法解碼為 PNG：%w", err)
	}
	if cfg.Width != canvas || cfg.Height != canvas {
		return nil, fmt.Errorf("為 %d×%d，需為 %d×%d", cfg.Width, cfg.Height, canvas, canvas)
	}
	img, err := png.Decode(bytes.NewReader(data)) // 尺寸通過後才完整解碼，截斷的像素資料會在這裡失敗
	if err != nil {
		return nil, fmt.Errorf("像素資料不完整：%w", err)
	}
	return img, nil
}

// Parse 驗證 character.json 位元組（不碰檔案系統），並補上預設停留時間。
func Parse(data []byte) (*Character, error) {
	var c Character
	if len(data) > MaxCharacterBytes {
		return nil, fmt.Errorf("character.json 超過上限 %d bytes", MaxCharacterBytes)
	}
	if err := jsonx.DecodeBytes(data, &c); err != nil {
		return nil, fmt.Errorf("character.json 不合法：%w", err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("character.json：%w", err)
	}
	if c.HoldMS == nil {
		c.HoldMS = map[string]int{}
	}
	if c.HoldMS["side_eye"] == 0 {
		c.HoldMS["side_eye"] = defaultHoldS
	}
	if c.HoldMS["curious"] == 0 {
		c.HoldMS["curious"] = defaultHoldC
	}
	return &c, nil
}

func (c *Character) validate() error {
	switch {
	case c.Schema != 1:
		return fmt.Errorf("schema %d 不支援", c.Schema)
	case !idPattern.MatchString(c.ID):
		return fmt.Errorf("id %q 需為小寫識別字", c.ID)
	case c.Name == "":
		return fmt.Errorf("name 不可為空")
	case !voices[c.Voice]:
		return fmt.Errorf("voice %q 需為 gremlin、dry_wit 或 mentor", c.Voice)
	case c.Canvas != CanvasSize:
		return fmt.Errorf("canvas 需為 %d", CanvasSize)
	case c.Skin != SkinPNG:
		return fmt.Errorf("skin %q 需為 %s", c.Skin, SkinPNG)
	}
	for _, name := range FrameNames {
		if c.Frames[name] == "" {
			return fmt.Errorf("frames.%s 缺少；PNG 皮膚需 6 張：%s", name, strings.Join(FrameNames, "、"))
		}
	}
	for name, file := range c.Frames {
		if !validFrameName(name) {
			return fmt.Errorf("frames.%s 不是支援的差分鍵", name)
		}
		if file != filepath.Base(file) || !strings.HasSuffix(file, ".png") {
			return fmt.Errorf("frames.%s %q 需為角色包目錄內的 .png 檔名", name, file)
		}
	}
	for name, ms := range c.HoldMS {
		if !holdableMood[name] {
			return fmt.Errorf("hold_ms.%s 不存在；只有 side_eye、curious 會自動降級", name)
		}
		if ms < 200 || ms > 60000 {
			return fmt.Errorf("hold_ms.%s 需介於 200 至 60000", name)
		}
	}
	return nil
}

// Machine 是 4 級 mood 狀態機。高等級可覆蓋低等級，低等級不會打斷高等級。
// side_eye 與 curious 在停留時間後逐級降一級；alert 只會被 Ack 解除。
// 時間由呼叫端傳入，所以測試不需 sleep，GUI 也能事件驅動（只在 NextChange 喚醒）。
type Machine struct {
	hold  map[Mood]time.Duration
	cur   Mood
	since time.Time
}

func (c *Character) NewMachine() *Machine {
	return &Machine{
		cur: Calm,
		hold: map[Mood]time.Duration{
			SideEye: time.Duration(c.HoldMS["side_eye"]) * time.Millisecond,
			Curious: time.Duration(c.HoldMS["curious"]) * time.Millisecond,
		},
	}
}

// DefaultMachine 回傳預設停留時間的狀態機（side_eye 1500ms、curious 4000ms）。
// 供不需要角色包檔案的呼叫端使用，數值與 assets/characters/default 一致。
func DefaultMachine() *Machine {
	return (&Character{HoldMS: map[string]int{
		"side_eye": defaultHoldS,
		"curious":  defaultHoldC,
	}}).NewMachine()
}

// Set 嘗試切到 m；比目前低級就忽略並回傳 false。
func (m *Machine) Set(next Mood, now time.Time) bool {
	m.Tick(now)
	if next.Level() < m.cur.Level() {
		return false
	}
	m.cur, m.since = next, now
	return true
}

// Ack 表示使用者看過或忽略，直接回到 Calm。
func (m *Machine) Ack(now time.Time) { m.cur, m.since = Calm, now }

// Tick 套用已到期的降級並回傳目前 mood。
func (m *Machine) Tick(now time.Time) Mood {
	for {
		d, ok := m.hold[m.cur]
		if !ok || now.Sub(m.since) < d {
			return m.cur
		}
		m.since = m.since.Add(d)
		m.cur = byLevel[m.cur.Level()-1]
	}
}

// NextChange 回傳下一次自動降級的時間；沒有待降級（Calm 或 Alert）時回傳 false，GUI 可完全休眠。
func (m *Machine) NextChange() (time.Time, bool) {
	d, ok := m.hold[m.cur]
	return m.since.Add(d), ok
}
