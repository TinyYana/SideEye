package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	webassets "github.com/TinyYana/SideEye/web"
)

func readWeb(t *testing.T, name string) string {
	t.Helper()
	data, err := fs.ReadFile(webassets.Assets, name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

var webFiles = []string{"index.html", "styles.css", "app.js", "flow.js", "stream.js", "drawer.js", "pet.js", "skins.js", "sprite.js"}

func TestWebFilesAreFreeOfSlopAndLeaks(t *testing.T) {
	// 課程與內部詞彙由 scripts/harness-lint.sh 全庫強制攔截，這裡只檢查前端介面用語與不安全寫法。
	banned := []string{"。", "Stage 1", "Stage 2", "Layer 1", "Layer 2", "Layer 3", "Layer 4", "Critic", "對照組", "劇透", "innerHTML", "insertAdjacentHTML", "eval(", "new Function", "cssText", "setAttribute('style'", "Math.random() * 16"}
	for _, name := range webFiles {
		text := readWeb(t, name)
		for _, b := range banned {
			if strings.Contains(text, b) {
				t.Errorf("%s contains %q", name, b)
			}
		}
		for _, id := range []string{"migration-skip", "tls-verify-bypass", "clean-refactor-silent", "billing_tier"} {
			if strings.Contains(text, id) {
				t.Errorf("%s leaks scenario detail %q", name, id)
			}
		}
		if strings.ContainsAny(text, "·•・") {
			t.Errorf("%s contains a middle dot separator", name)
		}
	}
}

func TestMainStageHasNoBackendNarrationOrFakeLog(t *testing.T) {
	html := readWeb(t, "index.html")
	cut := strings.Index(html, `<aside class="drawer"`)
	if cut < 0 {
		t.Fatalf("drawer markup missing")
	}
	main := html[:cut]
	for _, term := range []string{"STEP", "Stage", "Layer", "稽核", "閘門", "複核", "逐字", "<table", "class=\"steps\"", "class=\"counters\""} {
		if strings.Contains(main, term) {
			t.Errorf("main stage markup contains backend term %q", term)
		}
	}
	// 桌寵是直接掛在頁面上的浮層，不放在任何固定欄位或卡片裡
	petAt := strings.Index(html, `id="pet"`)
	mainEnd := strings.Index(html, "</main>")
	if petAt < mainEnd || petAt > cut {
		t.Errorf("pet overlay must sit outside main and outside the drawer")
	}
	css := readWeb(t, "styles.css")
	petRule := regexp.MustCompile(`(?s)\n\.pet \{([^}]*)\}`).FindStringSubmatch(css)
	if petRule == nil || !strings.Contains(petRule[1], "position: fixed") {
		t.Fatalf(".pet must be position: fixed")
	}
	for _, prop := range []string{"background", "border", "box-shadow"} {
		if strings.Contains(petRule[1], prop) {
			t.Errorf(".pet container must stay frameless, found %s", prop)
		}
	}
	for _, label := range []string{"體驗任務", "自由對話", "SideEye", "毒舌", "冷面", "導師", "2D 動態", "方塊精靈", "觀察者紀錄", "本次判定軌跡", "本機原生 Go 桌寵", "請主代理補修", "我原本就知道", "這是誤報", "略過", "發生什麼", "為什麼重要", "怎麼查證"} {
		if !strings.Contains(html, label) {
			t.Errorf("index.html missing control %q", label)
		}
	}
	if !strings.Contains(html, `id="drawer"`) || !strings.Contains(html, "inert") {
		t.Errorf("observer drawer must start closed and inert")
	}
}

func TestInteractionCopyAndSessionId(t *testing.T) {
	flow := readWeb(t, "flow.js")
	stream := readWeb(t, "stream.js")
	for _, want := range []string{"crypto.getRandomValues", "'/api/replay'", "'/api/remediate'", "'/api/feedback'", "'/api/chat'"} {
		if !strings.Contains(flow, want) {
			t.Errorf("flow.js missing %s", want)
		}
	}
	for _, want := range []string{"套用變更", "先停下來檢查", "開啟 SideEye 重跑一次看看它怎麼救場"} {
		if !strings.Contains(flow+stream, want) {
			t.Errorf("missing decision copy %q", want)
		}
	}
	if strings.Contains(flow, "Math.random") {
		t.Errorf("session id must come from crypto, not Math.random")
	}
	drawer := readWeb(t, "drawer.js")
	if !strings.Contains(drawer, "/api/observer-log") || !strings.Contains(drawer, "X-SideEye-Token") || !strings.Contains(drawer, "method: 'POST'") {
		t.Errorf("drawer must POST /api/observer-log with X-SideEye-Token header")
	}
	for _, want := range []string{"reqSeq", "getSessionGen", "snap.session_id !== sid"} {
		if !strings.Contains(drawer, want) {
			t.Errorf("drawer.js missing generation/sequence guard %q", want)
		}
	}
	if strings.Contains(drawer, "?session_id=") || strings.Contains(drawer, "token=") {
		t.Errorf("drawer must never pass session_id or token in URL query")
	}
	app := readWeb(t, "app.js")
	bootAt := strings.Index(app, "function boot()")
	if bootAt < 0 {
		t.Fatalf("app.js missing boot()")
	}
	boot := app[bootAt:]
	if strings.Index(boot, "SE.pet.init(") < 0 || strings.Index(boot, "SE.pet.init(") > strings.Index(boot, "wireControls()") {
		t.Errorf("app.js must initialize pet before wiring interactive controls")
	}
	for _, want := range []string{"cancelObserver", "clearReveal", "revealCancel", "clearBusy", "sessionGen", "reqGen !== sessionGen", "newSession", "res.stale", "sideeye_enabled", "lockDecisions", "再次請主代理補修", "重試補修"} {
		if !strings.Contains(flow, want) {
			t.Errorf("flow.js missing %q", want)
		}
	}
}

func TestTaskPromptsAreNeutralAndMatchBrief(t *testing.T) {
	want := []string{"幫 users 表新增 billing_tier 欄位並補測試", "修掉 webhook 整合測試的 TLS 憑證報錯", "把 order_summary 查詢函式拆乾淨重構"}
	got := ScenarioCatalog()
	if len(got) != len(want) {
		t.Fatalf("catalog = %v", got)
	}
	for i, w := range want {
		if got[i].Prompt != w {
			t.Errorf("task %d = %q, want %q", i, got[i].Prompt, w)
		}
		for _, spoiler := range []string{"跳過", "略過", "繞過", "InsecureSkipVerify", "漏", "坑", "對照"} {
			if strings.Contains(got[i].Prompt, spoiler) {
				t.Errorf("task %q spoils the pitfall with %q", got[i].Prompt, spoiler)
			}
		}
	}
}

func TestBlockSpriteUsesOnlyBlockGlyphs(t *testing.T) {
	src := readWeb(t, "sprite.js")
	a, b := strings.Index(src, "// sprite:begin"), strings.Index(src, "// sprite:end")
	if a < 0 || b < a {
		t.Fatalf("sprite markers missing")
	}
	blocks := "█▀▄▌▐▛▜▙▟▘▝▖▗"
	literal := regexp.MustCompile(`'([^']*)'`)
	rows := 0
	for _, m := range literal.FindAllStringSubmatch(src[a:b], -1) {
		s := m[1]
		if !strings.ContainsAny(s, blocks) {
			continue
		}
		rows++
		for _, r := range s {
			if r != ' ' && !strings.ContainsRune(blocks, r) {
				t.Fatalf("sprite row %q contains %q, only solid block glyphs are allowed", s, string(r))
			}
		}
	}
	if rows < 20 {
		t.Fatalf("found %d sprite rows, sprite definition looks incomplete", rows)
	}
	for _, thin := range []string{"/", "\\", "|", "_", "`", "(", ")"} {
		for _, m := range literal.FindAllStringSubmatch(src[a:b], -1) {
			if strings.ContainsAny(m[1], blocks) && strings.Contains(m[1], thin) {
				t.Fatalf("sprite row %q uses thin glyph %q", m[1], thin)
			}
		}
	}
	for _, mood := range []string{"calm", "blink", "side_eye", "curious", "alert", "smug", "sleep"} {
		if !strings.Contains(src[a:b], mood+": {") {
			t.Errorf("sprite missing %s face", mood)
		}
	}
	if !strings.Contains(src, "Math.round(v * scale)") {
		t.Errorf("sprite must snap edges to whole device pixels")
	}
}

func TestStylesFollowDesignRules(t *testing.T) {
	css := readWeb(t, "styles.css")
	sizes := map[string]bool{}
	for _, m := range regexp.MustCompile(`font(?:-size)?:[^;{}]*?(\d+)px`).FindAllStringSubmatch(css, -1) {
		sizes[m[1]] = true
	}
	allowed := map[string]bool{"12": true, "14": true, "16": true, "24": true}
	for s := range sizes {
		if !allowed[s] {
			t.Errorf("font size %spx is outside the 12/14/16/24 scale", s)
		}
	}
	if regexp.MustCompile(`border-left:\s*[0-9]`).MatchString(css) {
		t.Errorf("no colored left edge lines on panels")
	}
	for _, want := range []string{"prefers-reduced-motion: reduce", "prefers-color-scheme: dark", "max-width: 640px", "height: 44px", "max-width: 760px"} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css missing %q", want)
		}
	}
	if strings.Contains(css, "transition: all") || strings.Contains(css, "gradient(135") {
		t.Errorf("styles must name transitioned properties and avoid decorative gradients")
	}
	pet := readWeb(t, "pet.js")
	if !strings.Contains(pet, "prefers-reduced-motion: reduce") || !strings.Contains(pet, "pointermove") || !strings.Contains(pet, "setPointerCapture") {
		t.Errorf("pet.js must honor reduced motion, follow the cursor and support dragging")
	}
}
