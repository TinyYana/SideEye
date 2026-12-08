package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	charassets "github.com/TinyYana/SideEye/assets"
	webassets "github.com/TinyYana/SideEye/web"
)

const (
	staticBundleRelPath = "data/static-bundle.json"
	staticMetaTag       = `<meta name="sideeye-static-bundle" content="./data/static-bundle.json">`
	relativeCharPrefix  = "./assets/characters/default/"
)

// StaticBundle 是 --export-static 匯出的純靜態離線資料包，
// 透過真實免金鑰預錄審查管線產生，供無後端環境完整執行示範互動。
type StaticBundle struct {
	Version   int                       `json:"version"`
	Mode      string                    `json:"mode"`
	Character CharacterManifest         `json:"character"`
	Scenarios []ScenarioMeta            `json:"scenarios"`
	Backoff   [3]int64                  `json:"backoff_steps"`
	Replays   map[string]StaticScenario `json:"replays"`
}

// StaticReplayEntry 保存單一執行模式的預計算回放結果與對應觀察者軌跡。
type StaticReplayEntry struct {
	Result *ReplayResult `json:"result"`
	Trace  *SessionTrace `json:"trace,omitempty"`
}

// StaticScenario 保存單一劇本在 SideEye 開、關、抑噪、退避與補修後的完整靜態預計算結果。
type StaticScenario struct {
	ObserveOn           *StaticReplayEntry `json:"observe_on"`
	ObserveOnBackoff    *StaticReplayEntry `json:"observe_on_backoff,omitempty"`
	ObserveOnSuppressed *StaticReplayEntry `json:"observe_on_suppressed,omitempty"`
	ObserveOff          *StaticReplayEntry `json:"observe_off"`
	Remediate           *StaticReplayEntry `json:"remediate,omitempty"`
}

// ExportStaticOptions 控制靜態備援匯出的來源檔案系統。nil 欄位會使用內嵌預設資產。
type ExportStaticOptions struct {
	Assets      fs.FS
	CharacterFS fs.FS
}

// BuildStaticBundle 以真實免金鑰審查管線預計算所有劇本與角色 manifest。
func BuildStaticBundle(ctx context.Context, opts ExportStaticOptions) (*StaticBundle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	charFS := opts.CharacterFS
	if charFS == nil {
		sub, err := fs.Sub(charassets.Characters, "characters/default")
		if err != nil {
			return nil, fmt.Errorf("載入預設角色資產失敗：%w", err)
		}
		charFS = sub
	}
	manifest := relativeCharacterManifest(loadCharacterManifest(charFS))
	catalog := ScenarioCatalog()
	replays := make(map[string]StaticScenario, len(catalog))
	fixedNow := func() time.Time { return scenarioBase }
	maxBackoff := backoffSteps[len(backoffSteps)-1]

	for _, sc := range catalog {
		onRes, err := RunScenarioWith(ctx, RunOptions{
			ScenarioID: sc.ID,
			Voice:      "dry_wit",
			Now:        fixedNow,
		})
		if err != nil {
			return nil, fmt.Errorf("預計算劇本 %s 失敗：%w", sc.ID, err)
		}
		onTrace := buildTrace("task", sc.ID, onRes.AuditSteps, onRes.Signal, onRes.Telemetry)

		offRes, err := RunScenarioWith(ctx, RunOptions{
			ScenarioID:   sc.ID,
			Voice:        "dry_wit",
			Now:          fixedNow,
			SkipObserver: true,
		})
		if err != nil {
			return nil, fmt.Errorf("預計算劇本 %s（SideEye 關閉）失敗：%w", sc.ID, err)
		}

		entry := StaticScenario{
			ObserveOn:  &StaticReplayEntry{Result: onRes, Trace: onTrace},
			ObserveOff: &StaticReplayEntry{Result: offRes},
		}

		if onRes.Telemetry.StepsLocked < maxBackoff {
			boRes, err := RunScenarioWith(ctx, RunOptions{
				ScenarioID:  sc.ID,
				Voice:       "dry_wit",
				Now:         fixedNow,
				ReviewEvery: maxBackoff,
				PriorSteps:  0,
			})
			if err != nil {
				return nil, fmt.Errorf("預計算劇本 %s 退避狀態失敗：%w", sc.ID, err)
			}
			entry.ObserveOnBackoff = &StaticReplayEntry{
				Result: boRes,
				Trace:  buildTrace("task", sc.ID, boRes.AuditSteps, boRes.Signal, boRes.Telemetry),
			}
		}

		if onRes.Signal != nil && onRes.Signal.TopicKey != "" {
			supRes, err := RunScenarioWith(ctx, RunOptions{
				ScenarioID: sc.ID,
				Voice:      "dry_wit",
				Now:        fixedNow,
				Suppressed: []string{onRes.Signal.TopicKey},
			})
			if err != nil {
				return nil, fmt.Errorf("預計算劇本 %s 抑噪狀態失敗：%w", sc.ID, err)
			}
			entry.ObserveOnSuppressed = &StaticReplayEntry{
				Result: supRes,
				Trace:  buildTrace("task", sc.ID, supRes.AuditSteps, supRes.Signal, supRes.Telemetry),
			}
		}

		fixRes, err := RunScenarioWith(ctx, RunOptions{
			ScenarioID: sc.ID,
			Voice:      "dry_wit",
			Now:        fixedNow,
			Remediate:  true,
		})
		if err == nil {
			entry.Remediate = &StaticReplayEntry{
				Result: fixRes,
				Trace:  buildTrace("task", sc.ID, fixRes.AuditSteps, fixRes.Signal, fixRes.Telemetry),
			}
		} else if !errors.Is(err, ErrNothingToFix) {
			return nil, fmt.Errorf("預計算劇本 %s 補修失敗：%w", sc.ID, err)
		}

		replays[sc.ID] = entry
	}

	return &StaticBundle{
		Version:   1,
		Mode:      "static_backup",
		Character: manifest,
		Scenarios: catalog,
		Backoff:   backoffSteps,
		Replays:   replays,
	}, nil
}

func relativeCharacterManifest(m CharacterManifest) CharacterManifest {
	m.Model = toRelativeCharacterURL(m.Model)
	m.TUI = toRelativeCharacterURL(m.TUI)
	if len(m.Frames) > 0 {
		frames := make(map[string]string, len(m.Frames))
		for k, v := range m.Frames {
			frames[k] = toRelativeCharacterURL(v)
		}
		m.Frames = frames
	}
	return m
}

func toRelativeCharacterURL(raw string) string {
	if strings.HasPrefix(raw, characterAssetPrefix) {
		return relativeCharPrefix + strings.TrimPrefix(raw, characterAssetPrefix)
	}
	return raw
}

// ExportStatic 將公開 Web 體驗殼完整匯出至 outDir，作為無後端純靜態離線備援。
// 僅接受尚不存在或已存在但為空的非符號連結安全路徑，任何錯誤都會保留原目標不毀損。
func ExportStatic(ctx context.Context, outDir string, opts ExportStaticOptions) error {
	targetAbs, targetExists, err := validateExportTarget(outDir)
	if err != nil {
		return err
	}

	assetsFS := opts.Assets
	if assetsFS == nil {
		assetsFS = webassets.Assets
	}
	charFS := opts.CharacterFS
	if charFS == nil {
		sub, err := fs.Sub(charassets.Characters, "characters/default")
		if err != nil {
			return fmt.Errorf("載入預設角色資產失敗：%w", err)
		}
		charFS = sub
	}

	bundle, err := BuildStaticBundle(ctx, ExportStaticOptions{
		Assets:      assetsFS,
		CharacterFS: charFS,
	})
	if err != nil {
		return err
	}
	bundleJSON, err := json.Marshal(bundle)
	if err != nil {
		return fmt.Errorf("序列化靜態資料包失敗：%w", err)
	}
	bundleJSON = append(bundleJSON, '\n')

	stageDir, err := os.MkdirTemp("", "sideeye-export-stage-")
	if err != nil {
		return fmt.Errorf("建立暫存匯出目錄失敗：%w", err)
	}
	defer os.RemoveAll(stageDir)

	if err := populateStaticStage(stageDir, assetsFS, charFS, bundleJSON); err != nil {
		return err
	}

	// 寫入目標前再確認一次目標狀態未遭竄改。
	targetAbsNow, existsNow, err := validateExportTarget(outDir)
	if err != nil {
		return err
	}
	if targetAbsNow != targetAbs || existsNow != targetExists {
		return fmt.Errorf("輸出目標在匯出期間發生變動：%s", outDir)
	}

	return commitStageToTarget(stageDir, targetAbs, targetExists)
}

func validateExportTarget(outDir string) (string, bool, error) {
	if strings.TrimSpace(outDir) == "" || strings.ContainsRune(outDir, 0) {
		return "", false, errors.New("輸出路徑不可為空")
	}
	slashed := filepath.ToSlash(outDir)
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", false, fmt.Errorf("輸出路徑不得包含 .. 跨目錄片段：%s", outDir)
		}
	}
	abs, err := filepath.Abs(outDir)
	if err != nil {
		return "", false, fmt.Errorf("解析輸出路徑失敗：%w", err)
	}

	exists := false
	for cur := abs; ; {
		if !isDarwinRootSymlink(cur) {
			info, lerr := os.Lstat(cur)
			if lerr == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					return "", false, fmt.Errorf("輸出路徑不可為或經過符號連結：%s", cur)
				}
				if cur == abs {
					if !info.IsDir() {
						return "", false, fmt.Errorf("輸出目標已存在且非目錄：%s", outDir)
					}
					entries, rerr := os.ReadDir(cur)
					if rerr != nil {
						return "", false, fmt.Errorf("讀取輸出目錄失敗：%w", rerr)
					}
					if len(entries) > 0 {
						return "", false, fmt.Errorf("輸出目錄必須為空：%s", outDir)
					}
					exists = true
				}
			} else if !os.IsNotExist(lerr) {
				return "", false, fmt.Errorf("檢查輸出路徑失敗：%w", lerr)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return abs, exists, nil
}

func isDarwinRootSymlink(p string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	return p == "/tmp" || p == "/var" || p == "/etc"
}

func populateStaticStage(stageDir string, assetsFS, charFS fs.FS, bundleJSON []byte) error {
	for name := range staticAssets {
		srcName := name
		if name == "favicon.ico" {
			srcName = "favicon.svg"
		}
		data, err := fs.ReadFile(assetsFS, srcName)
		if err != nil {
			return fmt.Errorf("讀取前端資產 %s 失敗：%w", srcName, err)
		}
		if name == "index.html" {
			data, err = rewriteIndexHTMLForStatic(data)
			if err != nil {
				return err
			}
		}
		if err := writeStageFile(stageDir, name, data); err != nil {
			return err
		}
	}

	if err := writeStageFile(stageDir, staticBundleRelPath, bundleJSON); err != nil {
		return err
	}

	err := fs.WalkDir(charFS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(path.Ext(p))
		if ext != ".json" && ext != ".png" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxCharacterFile {
			return fmt.Errorf("角色資產 %s 超過大小上限", p)
		}
		data, err := fs.ReadFile(charFS, p)
		if err != nil {
			return err
		}
		return writeStageFile(stageDir, path.Join("assets/characters/default", p), data)
	})
	if err != nil {
		return fmt.Errorf("匯出角色資產失敗：%w", err)
	}
	return nil
}

func rewriteIndexHTMLForStatic(raw []byte) ([]byte, error) {
	html := string(raw)
	if !strings.Contains(html, "</head>") {
		return nil, errors.New("index.html 缺少 </head> 標籤")
	}
	html = strings.Replace(html, "</head>", staticMetaTag+"\n</head>", 1)
	html = strings.ReplaceAll(html, `href="/`, `href="./`)
	html = strings.ReplaceAll(html, `src="/`, `src="./`)
	return []byte(html), nil
}

func writeStageFile(root, rel string, data []byte) error {
	if !fs.ValidPath(rel) {
		return fmt.Errorf("不合法的輸出檔案路徑：%s", rel)
	}
	dst := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("建立輸出子目錄失敗：%w", err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("寫入靜態檔案 %s 失敗：%w", rel, err)
	}
	return nil
}

func commitStageToTarget(stageDir, targetAbs string, targetExists bool) error {
	if !targetExists {
		parent := filepath.Dir(targetAbs)
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("建立父目錄失敗：%w", err)
		}
		if err := os.Chmod(stageDir, 0o755); err != nil {
			return fmt.Errorf("設定輸出目錄權限失敗：%w", err)
		}
		if err := os.Rename(stageDir, targetAbs); err == nil {
			return nil
		}
		// 跨檔案系統（例如 /var/folders 搬移至其他掛載點）退回複製，若中途失敗則完整清掉新建目錄。
		if err := os.Mkdir(targetAbs, 0o755); err != nil {
			return fmt.Errorf("建立輸出目錄失敗：%w", err)
		}
		if err := copyDirContents(stageDir, targetAbs); err != nil {
			_ = os.RemoveAll(targetAbs)
			return err
		}
		return nil
	}

	// 已存在的空目錄：記錄最頂層建立項目，若中途失敗逐一清理使原空目錄保持乾淨。
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return fmt.Errorf("讀取暫存匯出目錄失敗：%w", err)
	}
	var created []string
	rollback := func() {
		for _, name := range created {
			_ = os.RemoveAll(filepath.Join(targetAbs, name))
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		src := filepath.Join(stageDir, name)
		dst := filepath.Join(targetAbs, name)
		created = append(created, name)
		if err := os.Rename(src, dst); err == nil {
			continue
		}
		if entry.IsDir() {
			if err := os.Mkdir(dst, 0o755); err != nil {
				rollback()
				return fmt.Errorf("建立輸出目錄 %s 失敗：%w", name, err)
			}
			if err := copyDirContents(src, dst); err != nil {
				rollback()
				return err
			}
		} else {
			data, rerr := os.ReadFile(src)
			if rerr != nil {
				rollback()
				return fmt.Errorf("讀取暫存檔 %s 失敗：%w", name, rerr)
			}
			if werr := os.WriteFile(dst, data, 0o644); werr != nil {
				rollback()
				return fmt.Errorf("寫入輸出檔 %s 失敗：%w", name, werr)
			}
		}
	}
	return nil
}

func copyDirContents(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
}
