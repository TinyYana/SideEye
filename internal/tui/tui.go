// Package tui 讀取同源半塊字符包（tui.json）並輸出終端 24-bit truecolor ANSI 半塊圖形。
// 只依賴標準函式庫與 internal/jsonx，不含任何原生視窗或 Web 套件依賴。
package tui

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TinyYana/SideEye/internal/jsonx"
)

const (
	MaxBytes = 256 << 10
	minDim   = 8
	maxDim   = 64
)

// RequiredPoses 是與 6 張 512x512 透明差分 PNG 同源的必要姿態鍵。
var RequiredPoses = []string{"idle_open", "idle_blink", "talk_open", "side_eye", "curious", "smug"}

// RequiredMoods 是桌寵 4 級 mood 對應表必備的鍵。
var RequiredMoods = []string{"calm", "side_eye", "curious", "alert"}

// Pack 是 tui.json 的結構契約。
type Pack struct {
	Schema int                   `json:"schema"`
	ID     string                `json:"id"`
	Width  int                   `json:"width"`
	Height int                   `json:"height"`
	Moods  map[string]string     `json:"moods"`
	Poses  map[string][][]string `json:"poses"`
}

// Cell 代表終端或 Web 字符格中的一個半塊儲存格。
type Cell struct {
	Glyph rune
	FG    string
	BG    string
}

// LoadFS 從 fs.FS 讀取並驗證 tui.json。
func LoadFS(fsys fs.FS, name string) (*Pack, error) {
	if fsys == nil {
		return nil, errors.New("tui: nil filesystem")
	}
	f, err := fsys.Open(name)
	if err != nil {
		return nil, fmt.Errorf("tui: 開啟 %s：%w", name, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("tui: 讀取 %s：%w", name, err)
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("tui: %s 超過大小上限 %d bytes", name, MaxBytes)
	}
	return Parse(data)
}

// LoadDir 從角色包目錄讀取並驗證 tui.json。
func LoadDir(dir string) (*Pack, error) {
	return LoadFS(os.DirFS(dir), "tui.json")
}

// Parse 以嚴格 JSON schema 解析並驗證 tui.json 位元組。
func Parse(data []byte) (*Pack, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("tui: 資料超過上限 %d bytes", MaxBytes)
	}
	var p Pack
	if err := jsonx.DecodeBytes(data, &p); err != nil {
		return nil, fmt.Errorf("tui: JSON 不合法：%w", err)
	}
	if err := p.validate(); err != nil {
		return nil, fmt.Errorf("tui: %w", err)
	}
	return &p, nil
}

func (p *Pack) validate() error {
	if p.Schema != 1 {
		return fmt.Errorf("不支援的 schema %d", p.Schema)
	}
	if strings.TrimSpace(p.ID) == "" {
		return errors.New("id 不可為空")
	}
	if p.Width < minDim || p.Width > maxDim || p.Height < minDim || p.Height > maxDim || p.Height%2 != 0 {
		return fmt.Errorf("尺寸 %dx%d 不合法（寬高需介於 %d–%d 且高度為偶數）", p.Width, p.Height, minDim, maxDim)
	}
	for _, name := range RequiredPoses {
		if _, ok := p.Poses[name]; !ok {
			return fmt.Errorf("缺少必要姿態 %q", name)
		}
	}
	for name, rows := range p.Poses {
		if len(rows) != p.Height {
			return fmt.Errorf("姿態 %q 列數為 %d，預期 %d", name, len(rows), p.Height)
		}
		for y, row := range rows {
			if len(row) != p.Width {
				return fmt.Errorf("姿態 %q 第 %d 列寬度為 %d，預期 %d", name, y, len(row), p.Width)
			}
			for x, c := range row {
				if c != "" && !validHexColor(c) {
					return fmt.Errorf("姿態 %q (%d,%d) 色票 %q 格式錯誤", name, x, y, c)
				}
			}
		}
	}
	for _, mood := range RequiredMoods {
		pose, ok := p.Moods[mood]
		if !ok || p.Poses[pose] == nil {
			return fmt.Errorf("moods.%s 對應不到有效姿態 %q", mood, pose)
		}
	}
	for mood, pose := range p.Moods {
		if p.Poses[pose] == nil {
			return fmt.Errorf("moods.%s 指向不存在的姿態 %q", mood, pose)
		}
	}
	return nil
}

func validHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ResolveMood 將 mood（calm、side_eye、curious、alert 等）解析為實際姿態鍵名。
func (p *Pack) ResolveMood(mood string) (string, error) {
	pose, ok := p.Moods[mood]
	if !ok {
		return "", fmt.Errorf("未知的 mood %q", mood)
	}
	return pose, nil
}

// HalfBlockRows 將指定姿態轉成 Height/2 × Width 的半塊儲存格陣列。
func (p *Pack) HalfBlockRows(pose string) ([][]Cell, error) {
	grid, ok := p.Poses[pose]
	if !ok {
		return nil, fmt.Errorf("未知的姿態 %q", pose)
	}
	out := make([][]Cell, p.Height/2)
	for r := 0; r < p.Height/2; r++ {
		topRow := grid[2*r]
		botRow := grid[2*r+1]
		row := make([]Cell, p.Width)
		for x := 0; x < p.Width; x++ {
			top := topRow[x]
			bot := botRow[x]
			switch {
			case top == "" && bot == "":
				row[x] = Cell{Glyph: ' '}
			case top != "" && top == bot:
				row[x] = Cell{Glyph: '█', FG: top}
			case top != "" && bot == "":
				row[x] = Cell{Glyph: '▀', FG: top}
			case top == "" && bot != "":
				row[x] = Cell{Glyph: '▄', FG: bot}
			default:
				row[x] = Cell{Glyph: '▀', FG: top, BG: bot}
			}
		}
		out[r] = row
	}
	return out, nil
}

// RenderANSI 將指定姿態渲染為 24-bit truecolor ANSI 半塊字串。
func (p *Pack) RenderANSI(pose string) (string, error) {
	rows, err := p.HalfBlockRows(pose)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, row := range rows {
		curFG, curBG := "", ""
		for _, cell := range row {
			if cell.FG == "" && cell.BG == "" {
				if curFG != "" || curBG != "" {
					b.WriteString("\x1b[0m")
					curFG, curBG = "", ""
				}
				b.WriteRune(' ')
				continue
			}
			if cell.FG != curFG {
				r, g, bl := parseHex(cell.FG)
				fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm", r, g, bl)
				curFG = cell.FG
			}
			if cell.BG != curBG {
				if cell.BG == "" {
					b.WriteString("\x1b[49m")
				} else {
					r, g, bl := parseHex(cell.BG)
					fmt.Fprintf(&b, "\x1b[48;2;%d;%d;%dm", r, g, bl)
				}
				curBG = cell.BG
			}
			b.WriteRune(cell.Glyph)
		}
		if curFG != "" || curBG != "" {
			b.WriteString("\x1b[0m")
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// RenderMoodANSI 依 mood 解析姿態並渲染為 24-bit truecolor ANSI 半塊字串。
func (p *Pack) RenderMoodANSI(mood string) (string, error) {
	pose, err := p.ResolveMood(mood)
	if err != nil {
		return "", err
	}
	return p.RenderANSI(pose)
}

func parseHex(s string) (uint8, uint8, uint8) {
	r, _ := strconv.ParseUint(s[1:3], 16, 8)
	g, _ := strconv.ParseUint(s[3:5], 16, 8)
	b, _ := strconv.ParseUint(s[5:7], 16, 8)
	return uint8(r), uint8(g), uint8(b)
}

// DefaultPackDir 回傳相對於 repo 根目錄的預設角色包路徑，供測試與工具使用。
func DefaultPackDir() string {
	return filepath.Join("assets", "characters", "default")
}
