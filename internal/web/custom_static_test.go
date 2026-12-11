package web

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/pet"
)

func tuiThemeBlock(t *testing.T, css string) string {
	t.Helper()
	at := strings.Index(css, `html[data-theme="tui"] {`)
	if at < 0 {
		t.Fatalf(`styles.css missing html[data-theme="tui"] token block`)
	}
	end := strings.Index(css[at:], "@media (prefers-reduced-motion")
	if end < 0 {
		t.Fatalf("tui theme block must sit before the reduced-motion block")
	}
	return css[at : at+end]
}

func TestTUIThemeIsAFullDarkTerminalSkin(t *testing.T) {
	css := readWeb(t, "styles.css")
	block := tuiThemeBlock(t, css)

	vars := map[string]pet.Color{}
	for _, m := range regexp.MustCompile(`--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})`).FindAllStringSubmatch(block, -1) {
		vars[m[1]] = parseCSSHex(t, m[2])
	}
	// 文字與強調色在每一種底色上都不低於 WCAG AA 4.5:1
	for _, fg := range []string{"text", "text-2"} {
		for _, bg := range []string{"bg", "bg-2", "bg-3"} {
			if r := pet.Contrast(vars[fg], vars[bg]); r < 4.5 {
				t.Errorf("tui %s on %s = %.2f:1, want >= 4.5", fg, bg, r)
			}
		}
	}
	for _, p := range [][2]string{{"accent-text", "bg"}, {"accent-text", "accent-bg"}, {"amber-text", "bg-2"}, {"add-text", "add-bg"}, {"del-text", "del-bg"}, {"accent", "bg"}} {
		if r := pet.Contrast(vars[p[0]], vars[p[1]]); r < 4.5 {
			t.Errorf("tui %s on %s = %.2f:1, want >= 4.5", p[0], p[1], r)
		}
	}
	// 沉穩深炭灰底，不是霓虹
	if bg := vars["bg"]; bg.R > 40 || bg.G > 40 || bg.B > 45 {
		t.Errorf("tui background should be deep charcoal, got %+v", bg)
	}
	for _, neon := range []string{"#00ff", "#0f0", "lime", "text-shadow", "#39ff14"} {
		if strings.Contains(strings.ToLower(block), neon) {
			t.Errorf("tui theme must not use neon or glow effects (%s)", neon)
		}
	}
	for _, want := range []string{`"SF Mono"`, `"JetBrains Mono"`, "ui-monospace", `"PingFang TC"`, `"Noto Sans TC"`, "monospace", "color-scheme: dark"} {
		if !strings.Contains(block, want) {
			t.Errorf("tui theme missing %s", want)
		}
	}
	// 終端構件：狀態列提示符、輸入列 >、工具清單 ▸ ✓ !、使用者回聲 >
	for _, want := range []string{`.wordmark::before { content: "❯ "`, `.composer-row::before { content: ">"`, `content: "▸"`, `content: "▾"`, `content: "✓ "`, `content: "! "`, `.msg-user::before { content: "> "`, `.task::before { content: "❯"`} {
		if !strings.Contains(block, want) {
			t.Errorf("tui theme missing terminal widget %q", want)
		}
	}
	// 終端框線感：圓角一律不超過 4px，不加卡片陰影層級
	for _, m := range regexp.MustCompile(`border-radius:\s*(\d+)px`).FindAllStringSubmatch(block, -1) {
		if m[1] != "0" && m[1] != "2" && m[1] != "4" {
			t.Errorf("tui theme radius %spx is softer than a terminal frame", m[1])
		}
	}
	// 2D 與 TUI 不共用選擇器：切回 2D 不會殘留終端樣式
	for _, r := range parseCSSRules(block) {
		for _, sel := range splitTopLevelCommas(r.selector) {
			if !strings.HasPrefix(sel, `html[data-theme="tui"]`) {
				t.Errorf("tui rule %q leaks outside the tui theme", sel)
			}
		}
	}
	// TUI 字符角色在深底上靠冷色細邊貼合，不加方框
	if !strings.Contains(block, "--pet-contour-filter: drop-shadow(0 0 1px rgba(205, 214, 232") {
		t.Errorf("tui theme must define a light rim contour for the pixel girl")
	}
	if regexp.MustCompile(`\.tui-pet\s*\{[^}]*(border|background|box-shadow)`).MatchString(css) {
		t.Errorf(".tui-pet must stay frameless")
	}
}

// 換模式要重排而不是藏字：TUI 的頂欄、輸入列、氣泡與證據彈窗各有自己的終端編排，
// 桌寵換邊或換尺度時錨點與淨空跟著走
func TestTUIReflowsLayoutInsteadOfHidingText(t *testing.T) {
	css := readWeb(t, "styles.css")
	block := tuiThemeBlock(t, css)
	for _, want := range []string{
		`.seg button::before { content: "["; }`, `.switch::before { content: "○"`, `.switch[aria-checked="true"]::before { content: "●"`,
		`.bar .ghost::before { content: ":"`, `.field::before { content: "語氣"`, `.bar-group > * + * { box-shadow: inset var(--hair) 0 0 var(--line); }`,
		`.task { display: grid; grid-template-columns: 3ch 1fr;`, `.say { display: grid; grid-template-columns: 2ch 1fr;`, `.msg-user { display: grid; grid-template-columns: 2ch 1fr;`,
		`.ln::before { content: " "; display: inline-block; width: 3ch;`, `.tool-stat { margin-left: auto; }`,
		`.composer { padding-top: 8px;`, `border-top: var(--hair) solid var(--line-strong);`, `.composer button::before { content: "["; }`,
		`.bubble::before { content: "SideEye ↘"`, `html[data-theme="tui"][data-dock="left"] .bubble::before { content: "↙ SideEye"`,
		`.pop-body > div { display: grid; grid-template-columns: 5.5em 1fr;`, `.pop-actions { grid-template-columns: auto auto auto;`,
		`.bar-group:last-child::before { content: ""; order: 1; flex-basis: 100%;`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("tui theme lost a real layout rule %q", want)
		}
	}
	// 只有 2D 專用的裝飾箭頭可以在 TUI 關掉，文字內容不能用 display: none 拿掉
	for _, m := range regexp.MustCompile(`([^{}\n]+)\{[^}]*display:\s*none`).FindAllStringSubmatch(block, -1) {
		if sel := strings.TrimSpace(m[1]); !strings.HasSuffix(sel, "::after") {
			t.Errorf("tui rule %q hides content with display: none instead of reflowing it", sel)
		}
	}
	// 氣泡與證據彈窗的淨空跟桌寵實際尺寸連動，不寫死高度或單側
	for _, want := range []string{
		"max-height: calc(100vh - var(--pet-h) - 48px)",
		"bottom: calc(var(--pet-h) + 12px)",
		".bubble { max-width: min(280px, calc(var(--pet-w) + 12px)); }",
		`html[data-dock="left"] .popover { right: auto; left: 0; }`,
		`html[data-dock="left"] .composer { padding-right: 20px; padding-left: calc(var(--pet-w) + 44px); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css lost the pet-linked clearance rule %q", want)
		}
	}
	if !strings.Contains(readWeb(t, "app.js"), "document.documentElement.dataset.observer") {
		t.Error("app.js must expose the observer on/off state on the root for the theme to react")
	}
}

func TestThemeSwitchWiring(t *testing.T) {
	pet := readWeb(t, "pet.js")
	if !strings.Contains(pet, "rootData('theme', skinKey)") {
		t.Errorf("pet.setSkin must sync html[data-theme] with the skin")
	}
	theme := readWeb(t, "theme.js")
	for _, want := range []string{"sideeye.custom.v1", "d.dataset.theme = 'tui'", "d.dataset.dock = 'left'", "d.dataset.petSize"} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme.js missing %q", want)
		}
	}
	html := readWeb(t, "index.html")
	if strings.Index(html, `src="/theme.js"`) > strings.Index(html, "</head>") || strings.Contains(strings.Split(html, "</head>")[0], `src="/theme.js" defer`) {
		t.Errorf("theme.js must load synchronously in <head> to avoid a first-paint flash")
	}
}

func TestCustomPanelMarkupAndPrivacy(t *testing.T) {
	html := readWeb(t, "index.html")
	for _, want := range []string{
		`id="custom-open"`, `id="custom" role="dialog" aria-modal="true"`, `id="custom-reset"`, `還原預設`, `id="scrim-custom"`,
		`accept="image/png,image/jpeg,image/webp,image/gif"`, "分別替換 6 種表情", "自訂口吻", `maxlength="60"`,
		"介入靈敏度", "想讓 SideEye 特別盯什麼", `<textarea id="rules"`, `maxlength="240"`, "換上自己的角色圖", `data-sens="conservative"`, `data-sens="balanced"`, `data-sens="proactive"`,
		`data-size="compact"`, `data-size="standard"`, `data-size="large"`, `data-dock="right"`, `data-dock="left"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	// 專案紅線只有一個自然語言欄位，不做勾選清單
	if strings.Contains(html, `type="checkbox"`) || strings.Contains(html, `id="rule-add"`) {
		t.Error("project rules must stay a single natural-language textarea, no checkbox list")
	}
	for _, look := range []string{"idle", "think", "side_eye", "notice", "alert", "sleep"} {
		if !strings.Contains(html, `data-look="`+look+`"`) {
			t.Errorf("preview button %q missing", look)
		}
	}
	// 首屏維持極簡：面板放在抽屜之後，不出現在主舞台標記裡
	if strings.Index(html, `id="custom"`) < strings.Index(html, `<aside class="drawer"`) {
		t.Errorf("custom panel markup must come after the main stage and drawer")
	}
	for _, f := range webFiles {
		if strings.Contains(readWeb(t, f), "<svg") {
			t.Errorf("%s must stay free of inline SVG", f)
		}
	}
	js := readWeb(t, "custom.js")
	// 圖片只在瀏覽器端處理：沒有任何網路上傳 API
	for _, banned := range []string{"fetch(", "XMLHttpRequest", "sendBeacon", "FormData", "WebSocket", "innerHTML"} {
		if strings.Contains(js, banned) {
			t.Errorf("custom.js must never touch the network or unsafe HTML: found %q", banned)
		}
	}
	for _, want := range []string{"URL.createObjectURL", "URL.revokeObjectURL", "5 * 1024 * 1024", "'image/png': 1", "'image/jpeg': 1", "'image/webp': 1", "'image/gif': 1", "MAX_TONE = 60", "MAX_RULES = 240", "MAX_LINES = 3",
		"'idle_open'", "'idle_blink'", "'talk_open'", "'side_eye'", "'curious'", "'smug'", "localStorage", "memoryOnly", "只保留到關閉這個頁面", "Escape", "e.shiftKey", "opener.focus()"} {
		if !strings.Contains(js, want) {
			t.Errorf("custom.js missing %q", want)
		}
	}
	if strings.Contains(js, "svg") {
		t.Errorf("SVG uploads are not accepted")
	}
	flow := readWeb(t, "flow.js")
	if !strings.Contains(flow, "SE.custom.chatPrefs()") {
		t.Errorf("flow.js must send visitor customization with /api/chat")
	}
	app := readWeb(t, "app.js")
	if !strings.Contains(app, "SE.custom.init()") || !strings.Contains(app, "SE.applySkin") {
		t.Errorf("app.js must boot the custom panel and share skin switching")
	}
	// 嵌入檔與路由表同步
	for _, name := range []string{"custom.js", "theme.js"} {
		if _, ok := staticAssets[name]; !ok {
			t.Errorf("%s missing from staticAssets", name)
		}
	}
}

func TestPetDockScaleAndGroundingRules(t *testing.T) {
	css := readWeb(t, "styles.css")
	// 所有改 .pet 位置的規則只准動左右，bottom 一律是 0
	for _, r := range parseCSSRules(css) {
		for _, sel := range splitTopLevelCommas(r.selector) {
			if strings.HasSuffix(sel, ".pet") || strings.HasSuffix(sel, ".pet[hidden]") {
				if m := regexp.MustCompile(`(?:^|;|\s)bottom:\s*([^;]+)`).FindStringSubmatch(r.body); m != nil && strings.TrimSpace(m[1]) != "0" {
					t.Errorf("%s must stay grounded at bottom: 0, got %s", sel, m[1])
				}
			}
		}
	}
	for _, want := range []string{
		`html[data-dock="left"] .pet { left: 28px; right: auto; align-items: flex-start; }`,
		`html[data-dock="left"] .pet { left: 12px; right: auto; }`,
		`html[data-dock="left"] .popover { right: auto; left: 0; }`,
		`html[data-dock="left"] .composer { padding-right: 20px; padding-left: calc(var(--pet-w) + 44px); }`,
		`html[data-dock="left"] .composer { padding-left: calc(var(--pet-w) + 20px); padding-right: 12px; }`,
		`html[data-pet-size="large"] .composer { padding-right: calc(var(--pet-w) + 44px); }`,
		`@media (min-width: 1289px) and (max-width: 1384px)`,
		`html[data-dock="left"] .pet[data-sleeping="true"]:not([data-skin="tui"]) { transform-origin: left bottom; }`,
		`html[data-sheet="open"] .pet { z-index: 60; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css missing %q", want)
		}
	}
	// 外層透明區不擋點擊的紅線仍在窄螢幕規則裡
	if !strings.Contains(css, "  .pet { pointer-events: none; }") || !strings.Contains(css, "  .pet-body, .bubble, .popover { pointer-events: auto; }") {
		t.Errorf("mobile pointer-events guard regressed")
	}
	if err := checkTUISleepCSS(css); err != nil {
		t.Error(err)
	}
	pj := readWeb(t, "pet.js")
	for _, want := range []string{"function edge()", "dock === 'left' ? 'left' : 'right'", "root.style.setProperty('bottom', '0px')", "setScale", "setDock", "setCustomImages", "preview"} {
		if !strings.Contains(pj, want) {
			t.Errorf("pet.js missing %q", want)
		}
	}
	// 睡眠與 alert 一字嘴護欄維持
	sj := readWeb(t, "sprite.js")
	if !strings.Contains(sj, "if (serious) return base;") {
		t.Errorf("sprite.js must keep alert and curious off the talk_open flicker")
	}
	if !strings.Contains(readWeb(t, "skins.js"), "else if (st.mood === 'curious' || st.mood === 'alert') key = 'curious';") {
		t.Errorf("custom skin must keep alert on the serious frame")
	}
}

func TestCustomizationScriptLogic(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	script := `
const fs = require('fs'), assert = require('assert'), vm = require('vm');
const sandbox = { window: {}, document: {}, console };
sandbox.window = sandbox.window; vm.createContext(sandbox);
for (const f of ['sprite.js', 'skins.js', 'custom.js']) vm.runInContext(fs.readFileSync('../../web/' + f, 'utf8'), Object.assign(sandbox, { window: sandbox.window }), { filename: f });
const SE = sandbox.window.SE;

// 桌寵尺度：TUI 一律整數像素格，三檔桌機 5/7/8、窄螢幕 3/4/5，未指定時維持標準 7/4
assert.deepStrictEqual([0, 1, 2].map(l => SE.sprite.cellSize(false, l)), [5, 7, 8]);
assert.deepStrictEqual([0, 1, 2].map(l => SE.sprite.cellSize(true, l)), [3, 4, 5]);
assert.strictEqual(SE.sprite.cellSize(false), 7);
assert.strictEqual(SE.sprite.cellSize(true), 4);

// 訪客設定清洗：未知值退回預設，字數與條數封頂，控制字元與角括號清掉
const dirty = SE.custom.sanitize({
  skin: 'neon', scale: 'huge', dock: 'top', sens: 'paranoid',
  tone: '口'.repeat(100) + '<b>\u0000',
  rules: 'a<script>\n\n' + '字'.repeat(200) + '\nc\nd\ne'
});
assert.deepStrictEqual([dirty.skin, dirty.scale, dirty.dock, dirty.sens], ['2d', 'standard', 'right', 'balanced']);
assert.strictEqual(Array.from(dirty.tone).length, 60);
assert.ok(Array.from(dirty.rules).length <= 240 && dirty.rules.split('\n').length <= 3 && !/[<>\u0000-\u001f\u2028]/.test(dirty.rules.replace(/\n/g, '')));
assert.strictEqual(dirty.rules.split('\n')[0], 'a script');
assert.strictEqual(SE.custom.sanitize({ rules: ['schema'] }).rules, '');
assert.strictEqual(SE.custom.sanitize(null).sens, 'balanced');
assert.deepStrictEqual(JSON.parse(JSON.stringify(SE.custom.chatPrefs())), { sensitivity: 'balanced' });

// 自訂圖片皮膚：缺的表情退回待機圖，睡眠用眨眼，提醒狀態維持嚴肅那張，不被說話閃幀蓋掉
const mk = name => ({ name, naturalWidth: 100, naturalHeight: 200 });
const drawn = [];
const ctx = new Proxy({}, { get: (_, k) => k === 'drawImage' ? (img) => drawn.push(img.name) : () => {}, set: () => true });
const full = SE.skins.createCustom({ idle_open: mk('idle'), idle_blink: mk('blink'), talk_open: mk('talk'), side_eye: mk('side'), curious: mk('curious'), smug: mk('smug') });
const draw = st => { drawn.length = 0; full.draw(ctx, Object.assign({ mood: 'calm', mouth: 0, bounce: 0, breath: 0 }, st), 100, 1); return drawn[0]; };
assert.strictEqual(draw({}), 'idle');
assert.strictEqual(draw({ mouth: 1 }), 'talk');
assert.strictEqual(draw({ mood: 'alert', mouth: 1 }), 'curious');
assert.strictEqual(draw({ mood: 'curious', mouth: 1 }), 'curious');
assert.strictEqual(draw({ mood: 'side_eye' }), 'side');
assert.strictEqual(draw({ sleeping: true }), 'blink');
assert.strictEqual(draw({ reaction: 'smug' }), 'smug');
const solo = SE.skins.createCustom({ idle_open: mk('only') });
drawn.length = 0; solo.draw(ctx, { mood: 'alert', mouth: 1, sleeping: true }, 100, 1);
assert.strictEqual(drawn[0], 'only');
assert.strictEqual(solo.kind, 'custom');
`
	cmd := exec.CommandContext(ctx, nodeBin, "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node customization logic test failed: %v\n%s", err, out)
	}
}

// 自訂面板的焦點圈：Tab / Shift+Tab 必須進得了 #rules（textarea），也必須在面板兩端折返，
// 而 hidden、file input 與折疊 <details> 內的按鈕不可以被誤收進圈內。
func TestCustomPanelFocusTrapHeadlessDOM(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	script := `
const fs = require('fs'), assert = require('assert'), vm = require('vm');
const customJS = fs.readFileSync('../../web/custom.js', 'utf8');

function makeStyle() {
  const m = {};
  return {
    setProperty(k, v) { m[k] = String(v); },
    removeProperty(k) { delete m[k]; },
    getPropertyValue(k) { return m[k] || ''; }
  };
}

class El {
  constructor(tag, id) {
    this.tagName = tag.toUpperCase();
    this.id = id || '';
    this.className = '';
    this.children = [];
    this.parentNode = null;
    this.dataset = {};
    this.attrs = {};
    this.listeners = {};
    this.style = makeStyle();
    this.hidden = false;
    this.inert = false;
    this.disabled = false;
    this.type = '';
    this.value = '';
    this.open = false;
    this._text = '';
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    return this.children.map(c => c.textContent).join('');
  }
  set textContent(v) {
    this.children = [];
    this._text = String(v === undefined || v === null ? '' : v);
  }
  appendChild(c) { c.parentNode = this; this.children.push(c); return c; }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === 'tabindex') this.tabIndex = Number(v);
  }
  removeAttribute(k) { delete this.attrs[k]; }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  addEventListener(ev, fn) { (this.listeners[ev] = this.listeners[ev] || []).push(fn); }
  dispatchEvent(ev) { (this.listeners[ev.type] || []).forEach(fn => fn(ev)); }
  focus() { doc.activeElement = this; }
  contains(node) {
    if (node === this) return true;
    return this.children.some(c => c.contains(node));
  }
  closest(sel) {
    let cur = this;
    while (cur) {
      if (sel === '[hidden]' && cur.hidden) return cur;
      if (sel === 'details:not([open])' && cur.tagName === 'DETAILS' && !cur.open) return cur;
      cur = cur.parentNode;
    }
    return null;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  // 只支援 custom.js 實際使用的選擇器；未知選擇器直接讓測試紅燈，避免假 DOM 靜默放行
  querySelectorAll(sel) {
    const parts = sel.split(',').map(s => s.trim());
    const match = (c) => parts.some((p) => {
      let m = /^(button|input|select|textarea):not\(\[disabled\]\)$/.exec(p);
      if (m) return c.tagName === m[1].toUpperCase() && !c.disabled && c.getAttribute('disabled') === null;
      if (p === 'summary') return c.tagName === 'SUMMARY';
      if (p === '[tabindex]:not([tabindex="-1"])') {
        const ti = c.getAttribute('tabindex');
        return ti !== null && ti !== '-1';
      }
      m = /^(button|input)\[role="radio"\]$/.exec(p);
      if (m) return c.tagName === m[1].toUpperCase() && c.getAttribute('role') === 'radio';
      throw new Error('fake DOM: unsupported selector ' + p);
    });
    const out = [];
    const walk = (n) => {
      n.children.forEach(c => { if (match(c)) out.push(c); walk(c); });
    };
    walk(this);
    return out;
  }
}

const byId = {};
function reg(tag, id) { const e = new El(tag, id); byId[id] = e; return e; }
function add(parent, el) { parent.appendChild(el); return el; }

const opener = reg('button', 'custom-open');
opener.setAttribute('aria-expanded', 'false');
const outsideAfter = reg('button', 'outside-after');
const panel = reg('aside', 'custom');
panel.inert = true;
const scrim = reg('div', 'scrim-custom'); scrim.hidden = true;

// select 與面板內其他控制項同一焦點圈：面板若補上下拉選單，不得逃出 Tab 圈。
// 放在最前是 fixture 需要（唯一能驗到「select 被漏掉就會整個圈起錯」的位置），不影響真實 DOM 順序。
const select = add(panel, reg('select', 'custom-fixture-select'));
add(select, new El('option'));
const head = add(panel, new El('header'));
const reset = add(head, reg('button', 'custom-reset'));
const close = add(head, reg('button', 'custom-close'));
const body = add(panel, new El('div'));
const imgPick = add(body, reg('button', 'img-pick'));
const imgClear = add(body, reg('button', 'img-clear')); imgClear.hidden = true;
const imgFile = add(body, reg('input', 'img-file')); imgFile.type = 'file'; imgFile.hidden = true;
reg('p', 'img-status');
const faces = add(body, reg('details', 'faces')); faces.open = false;
const facesSummary = add(faces, new El('summary'));
const facesList = add(faces, reg('ul', 'faces-list'));

const sizeGroup = add(body, reg('div', 'pet-size'));
['compact', 'standard', 'large'].forEach((v) => {
  const b = add(sizeGroup, new El('button'));
  b.setAttribute('role', 'radio'); b.setAttribute('aria-checked', 'false'); b.dataset.size = v;
});
const dockGroup = add(body, reg('div', 'pet-dock'));
['right', 'left'].forEach((v) => {
  const b = add(dockGroup, new El('button'));
  b.setAttribute('role', 'radio'); b.setAttribute('aria-checked', 'true'); b.dataset.dock = v;
});
const preview = add(body, reg('div', 'preview'));
['idle', 'think', 'side_eye', 'notice', 'alert', 'sleep'].forEach((v) => {
  const b = add(preview, new El('button')); b.dataset.look = v;
});
const tone = add(body, reg('input', 'tone')); tone.type = 'text';
reg('span', 'tone-count');
const sensGroup = add(body, reg('div', 'sens'));
['conservative', 'balanced', 'proactive'].forEach((v) => {
  const b = add(sensGroup, new El('button'));
  b.setAttribute('role', 'radio'); b.setAttribute('aria-checked', 'true'); b.dataset.sens = v;
});
reg('p', 'sens-desc');
const rules = add(body, reg('textarea', 'rules')); rules.value = '';
reg('span', 'rules-count');

const docListeners = {};
const doc = {
  activeElement: opener,
  documentElement: { dataset: {} },
  getElementById: (id) => byId[id] || null,
  createElement: (tag) => new El(tag),
  addEventListener: (ev, fn) => { (docListeners[ev] = docListeners[ev] || []).push(fn); }
};
function dispatchDoc(ev) { (docListeners[ev.type] || []).forEach(fn => fn(ev)); }

const sandbox = {
  window: null,
  document: doc,
  localStorage: { getItem: () => null, setItem: () => true, removeItem: () => {} },
  console, setTimeout, clearTimeout,
  Array, Object, JSON, String, Number, Error, Promise, Math
};
sandbox.window = sandbox;
sandbox.window.addEventListener = () => {};
sandbox.window.SE = {
  pet: { setScale() {}, setDock() {}, setCustomImages() { return '2d'; } },
  applySkin() {}
};
vm.createContext(sandbox);
vm.runInContext(customJS, sandbox, { filename: 'custom.js' });
const SE = sandbox.window.SE;

// 瀏覽器預設 Tab 順序：原生可聚焦元素，跳過 hidden、disabled、tabindex="-1" 與折疊 details 內容
function isHidden(el) {
  let cur = el;
  while (cur) { if (cur.hidden) return true; cur = cur.parentNode; }
  return false;
}
function collapsedDetailsAncestor(el) {
  let cur = el.parentNode;
  while (cur) {
    if (cur.tagName === 'DETAILS' && !cur.open) return cur;
    cur = cur.parentNode;
  }
  return null;
}
function tabbable(el) {
  if (isHidden(el)) return false;
  const closed = collapsedDetailsAncestor(el);
  if (closed && !(el.tagName === 'SUMMARY' && el.parentNode === closed)) return false;
  if (el.disabled || el.getAttribute('disabled') !== null) return false;
  const ti = el.getAttribute('tabindex');
  if (ti === '-1') return false;
  if (el.type === 'file') return true;
  if (['BUTTON', 'INPUT', 'SELECT', 'TEXTAREA', 'SUMMARY'].includes(el.tagName)) return true;
  return ti !== null && Number(ti) >= 0;
}
function panelTabOrder() {
  const out = [];
  const walk = (n) => n.children.forEach(c => { if (tabbable(c)) out.push(c); walk(c); });
  walk(panel);
  return out;
}
// 模擬瀏覽器 Tab：沒有 preventDefault 才移動焦點；位於面板末端就走到面板外
function pressTab(shift) {
  let prevented = false;
  dispatchDoc({ type: 'keydown', key: 'Tab', shiftKey: !!shift, preventDefault() { prevented = true; } });
  if (!prevented) {
    const order = panelTabOrder();
    const i = order.indexOf(doc.activeElement);
    const next = i >= 0 ? order[i + (shift ? -1 : 1)] : undefined;
    (next || outsideAfter).focus();
  }
  return prevented;
}

SE.custom.init();
assert.strictEqual(panel.dataset.open, 'false');
opener.dispatchEvent({ type: 'click' });
assert.strictEqual(panel.dataset.open, 'true');
assert.strictEqual(panel.inert, false);
assert.strictEqual(scrim.hidden, false);
assert.strictEqual(doc.activeElement, close);
assert.strictEqual(doc.documentElement.dataset.sheet, 'open');

const order = panelTabOrder();
const faceButton = facesList.children[0].children[2];
assert.strictEqual(order[0], select, 'fixture: native tab order must start at select');
assert.strictEqual(order[order.length - 1], rules, 'textarea#rules must be the last control in the panel');
assert.ok(order.includes(facesSummary), 'collapsed <details> summary must stay tabbable');
assert.ok(!order.includes(imgClear) && !order.includes(imgFile), 'hidden / file inputs must not be tabbable');
assert.ok(!order.includes(faceButton), 'collapsed <details> buttons must not be tabbable');

// 隱藏與折疊項目不被焦點圈誤收：Tab 經過時維持原生順序
imgPick.focus();
assert.strictEqual(pressTab(false), false, 'img-pick -> summary must stay native');
assert.strictEqual(doc.activeElement, facesSummary);
assert.strictEqual(pressTab(false), false, 'summary -> first size radio must stay native');
assert.strictEqual(doc.activeElement, sizeGroup.children[0]);

// 展開 details 後，裡面的按鈕才進圈
faces.open = true;
facesSummary.focus();
assert.strictEqual(pressTab(false), false);
assert.strictEqual(doc.activeElement, faceButton, 'expanded face buttons must join the tab ring');
faces.open = false;

// #sens 正向 Tab 必須進 #rules，不得提前折返
const sensButtons = sensGroup.children;
sensButtons[sensButtons.length - 1].focus();
assert.strictEqual(pressTab(false), false, 'Tab from #sens must reach #rules natively, not wrap early');
assert.strictEqual(doc.activeElement, rules);

// #rules 正向 Tab 折返到第一項，不逃到面板外
assert.strictEqual(pressTab(false), true, 'Tab on #rules must be trapped at the panel edge');
assert.strictEqual(doc.activeElement, select);

// #rules 反向 Shift+Tab 回到最後一個靈敏度選項
rules.focus();
assert.strictEqual(pressTab(true), false, 'Shift+Tab from #rules must reach the previous radio natively');
assert.strictEqual(doc.activeElement, sensButtons[sensButtons.length - 1]);

// 第一項反向 Shift+Tab 折返到 #rules
select.focus();
assert.strictEqual(pressTab(true), true, 'Shift+Tab on the first control must be trapped');
assert.strictEqual(doc.activeElement, rules);

// Escape 關閉面板並把焦點還給 opener
dispatchDoc({ type: 'keydown', key: 'Escape', preventDefault() {} });
assert.strictEqual(panel.dataset.open, 'false');
assert.strictEqual(panel.inert, true);
assert.strictEqual(scrim.hidden, true);
assert.strictEqual(doc.activeElement, opener);
assert.strictEqual(doc.documentElement.dataset.sheet, undefined);
`
	cmd := exec.CommandContext(ctx, nodeBin, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node custom focus trap test failed: %v\n%s", err, out)
	}
}

// 開場氣泡的角落要跟桌寵停靠側一致：左側停靠時從第一句就是「左下角」，
// 顯示中切換停靠側也立刻改寫，不留角色已在左邊、氣泡還寫「右下角」的狀態。
func TestPetGreetingFollowsDockHeadlessDOM(t *testing.T) {
	app := readWeb(t, "app.js")
	for _, want := range []string{"我在右下角就位了，放它跑吧，出包我會叫你", "corner: true"} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js greeting missing %q", want)
		}
	}

	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	script := `
const fs = require('fs'), assert = require('assert'), vm = require('vm');

function makeStyle() {
  const m = {};
  return {
    setProperty(k, v) { m[k] = String(v); },
    removeProperty(k) { delete m[k]; },
    getPropertyValue(k) { return m[k] || ''; }
  };
}

class El {
  constructor(tag, id) {
    this.tagName = tag.toUpperCase();
    this.id = id || '';
    this.dataset = {};
    this.style = makeStyle();
    this.hidden = false;
    this.textContent = '';
    this.width = 0;
    this.height = 0;
  }
  addEventListener() {}
  setAttribute() {}
  removeAttribute() {}
  setPointerCapture() {}
  getBoundingClientRect() { return { left: 100, top: 500, right: 240, bottom: 640, width: 140, height: 140 }; }
  getContext() { return { imageSmoothingEnabled: true }; }
}

const byId = {};
function reg(tag, id) { const e = new El(tag, id); byId[id] = e; return e; }
const root = reg('div', 'pet');
const bubble = reg('div', 'pet-bubble'); bubble.hidden = true;
const bubbleText = reg('button', 'pet-bubble-text');
const popover = reg('section', 'evidence'); popover.hidden = true;
reg('button', 'pet-body');
reg('canvas', 'pet-canvas');
reg('div', 'pet-tui');

const sandbox = {
  window: null,
  document: {
    hidden: false,
    documentElement: new El('html'),
    getElementById: (id) => byId[id] || null,
    addEventListener() {}
  },
  performance: { now: () => 1000 },
  requestAnimationFrame: () => 1,
  setTimeout: (fn, ms) => { const t = setTimeout(fn, ms); if (t.unref) t.unref(); return t; },
  clearTimeout,
  console, Math, Array, Object, Promise, Error, String, Number, JSON
};
sandbox.window = sandbox;
sandbox.window.devicePixelRatio = 1;
sandbox.window.matchMedia = () => ({ matches: false, addEventListener() {} });
sandbox.window.addEventListener = () => {};
sandbox.window.SE = {
  skins: { createOrb: () => ({ kind: 'orb', draw() {}, metrics: () => ({ w: 168, h: 224 }) }) }
};
vm.createContext(sandbox);
vm.runInContext(fs.readFileSync('../../web/pet.js', 'utf8'), sandbox, { filename: 'pet.js' });
const SE = sandbox.window.SE;

SE.pet.init({});
SE.pet.setDock('left');
SE.pet.say('我在右下角就位了，放它跑吧，出包我會叫你', { ms: 4800, corner: true, kind: 'greet', interactive: false });
assert.strictEqual(bubble.hidden, false);
assert.strictEqual(bubbleText.textContent, '我在左下角就位了，放它跑吧，出包我會叫你', 'left dock greeting must say 左下角');

SE.pet.setDock('right');
assert.strictEqual(bubbleText.textContent, '我在右下角就位了，放它跑吧，出包我會叫你', 'switching while visible must rewrite the greeting');

// 日常回合點評（murmur）不可互動、無警告點，且有未讀 alert 時讓路
SE.pet.hideBubble();
assert.strictEqual(SE.pet.murmur('只順了結構沒偷改行為，race 也跑綠了'), true);
assert.strictEqual(bubble.dataset.kind, 'murmur');
assert.strictEqual(bubble.dataset.interactive, 'false');
SE.pet.setMood('alert');
assert.strictEqual(SE.pet.murmur('不該蓋過警告'), false, 'murmur must yield to active alert');
SE.pet.setMood('calm');

// 不是開場氣泡的提示不跟著換邊改字
SE.pet.say('先別套用，它剛把檢查關了', { ms: 4000, kind: 'alert', interactive: true });
SE.pet.setDock('left');
assert.strictEqual(bubbleText.textContent, '先別套用，它剛把檢查關了');

SE.pet.hideBubble();
SE.pet.say('我在右下角就位了，放它跑吧，出包我會叫你', { ms: 4800, corner: true, kind: 'greet', interactive: false });
SE.pet.hideBubble();
SE.pet.setDock('right');
assert.strictEqual(bubbleText.textContent, '', 'hidden bubble must stay empty after switching dock');
`
	cmd := exec.CommandContext(ctx, nodeBin, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node pet greeting dock test failed: %v\n%s", err, out)
	}
}
