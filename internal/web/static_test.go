package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/pet"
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

var webFiles = []string{"index.html", "styles.css", "app.js", "flow.js", "stream.js", "drawer.js", "native.js", "pet.js", "skins.js", "sprite.js", "custom.js", "theme.js"}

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
	if !strings.Contains(petRule[1], "bottom: 0") {
		t.Errorf(".pet must stay grounded at bottom: 0, got %s", petRule[1])
	}
	for _, prop := range []string{"background", "border", "box-shadow"} {
		if strings.Contains(petRule[1], prop) {
			t.Errorf(".pet container must stay frameless, found %s", prop)
		}
	}
	for _, label := range []string{"體驗任務", "自由對話", "SideEye", "毒舌", "冷面", "導師", "2D 動態", "TUI 字符", "觀察者紀錄", "本次判定軌跡", "桌面插件", "請主代理補修", "我原本就知道", "這是誤報", "略過", "發生什麼", "為什麼重要", "怎麼查證", "除錯資訊", "全程安靜"} {
		if !strings.Contains(html, label) {
			t.Errorf("index.html missing control %q", label)
		}
	}
	for _, disclaimer := range []string{"體驗任務是預錄的模擬環境", "送往第三方模型", "不寫入永久對話資料庫", "id=\"composer-note\"", "所有資料皆於瀏覽器本機記憶體執行"} {
		if strings.Contains(html, disclaimer) || strings.Contains(readWeb(t, "app.js"), disclaimer) {
			t.Errorf("web UI must not display disclaimer %q", disclaimer)
		}
	}
	if !strings.Contains(html, `id="pet-tui"`) || !strings.Contains(html, `id="trace-debug"`) || !strings.Contains(html, `id="trace-timeline"`) {
		t.Errorf("index.html missing #pet-tui, #trace-debug, or #trace-timeline")
	}
	if strings.Contains(html, `<details class="trace-debug" id="trace-debug" open`) {
		t.Errorf("#trace-debug must be collapsed by default (no open attribute)")
	}
	if strings.Contains(html, "方塊精靈") {
		t.Errorf("index.html still mentions 方塊精靈")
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
	for _, want := range []string{"套用變更", "先停下來檢查", "開著 SideEye 再跑一次"} {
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

func TestTUISpriteAndNoVectorFacesOrBlob(t *testing.T) {
	sprite := readWeb(t, "sprite.js")
	skins := readWeb(t, "skins.js")
	petJS := readWeb(t, "pet.js")
	drawer := readWeb(t, "drawer.js")

	for name, src := range map[string]string{
		"sprite.js": sprite, "skins.js": skins, "pet.js": petJS, "drawer.js": drawer,
	} {
		for _, forbidden := range []string{"FACES", "createVector", "createBlock", "方塊精靈", "<svg", "createElementNS"} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s contains removed legacy/vector symbol %q", name, forbidden)
			}
		}
	}
	for _, want := range []string{"canvas", "fillRect", "imageSmoothingEnabled = false", "resolvePose", "validPack", "cellSize"} {
		if !strings.Contains(sprite, want) {
			t.Errorf("sprite.js missing %q", want)
		}
	}
	for _, legacy := range []string{"'▀'", "'▄'", "'█'", "parseHalfBlocks"} {
		if strings.Contains(sprite, legacy) {
			t.Errorf("sprite.js still contains legacy half-block text glyph logic %q", legacy)
		}
	}
	if !strings.Contains(skins, "createOrb") || strings.Contains(skins, "fillRect") {
		t.Errorf("skins.js must use minimal orb fallback without geometric face rects")
	}
	if !strings.Contains(drawer, "Tab") || !strings.Contains(drawer, "shiftKey") {
		t.Errorf("drawer.js missing Tab focus trap")
	}
}

func parseCSSHex(t *testing.T, s string) pet.Color {
	t.Helper()
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		t.Fatalf("bad hex color %q", s)
	}
	r, _ := strconv.ParseUint(s[0:2], 16, 8)
	g, _ := strconv.ParseUint(s[2:4], 16, 8)
	b, _ := strconv.ParseUint(s[4:6], 16, 8)
	return pet.Color{R: uint8(r), G: uint8(g), B: uint8(b)}
}

func TestWebDiffContrastMeetsWCAGAA(t *testing.T) {
	css := readWeb(t, "styles.css")
	darkSplit := strings.Index(css, "@media (prefers-color-scheme: dark)")
	if darkSplit < 0 {
		t.Fatalf("styles.css missing dark color-scheme block")
	}
	tuiSplit := strings.Index(css, `html[data-theme="tui"] {`)
	if tuiSplit < darkSplit {
		t.Fatalf("styles.css missing html[data-theme=\"tui\"] block after the dark block")
	}
	themes := map[string]string{
		"light": css[:darkSplit],
		"dark":  css[darkSplit:tuiSplit],
		"tui":   css[tuiSplit:],
	}
	varRe := regexp.MustCompile(`--(add-bg|add-text|del-bg|del-text):\s*(#[0-9a-fA-F]{6})`)
	for theme, block := range themes {
		vars := map[string]pet.Color{}
		for _, m := range varRe.FindAllStringSubmatch(block, -1) {
			vars[m[1]] = parseCSSHex(t, m[2])
		}
		for _, pair := range [][2]string{{"add-text", "add-bg"}, {"del-text", "del-bg"}} {
			fg, ok1 := vars[pair[0]]
			bg, ok2 := vars[pair[1]]
			if !ok1 || !ok2 {
				t.Fatalf("%s theme missing %s or %s", theme, pair[0], pair[1])
			}
			ratio := pet.Contrast(fg, bg)
			if ratio < 4.5 {
				t.Errorf("%s theme %s on %s contrast = %.2f:1, want >= 4.5:1", theme, pair[0], pair[1], ratio)
			}
		}
	}
}

func TestWebHeadlessDOMBehavior(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)

	script := `
const fs = require('fs');
const assert = require('assert');
const vm = require('vm');

const tuiJSON = JSON.parse(fs.readFileSync('../../assets/characters/default/tui.json', 'utf8'));
const spriteJS = fs.readFileSync('../../web/sprite.js', 'utf8');
const skinsJS = fs.readFileSync('../../web/skins.js', 'utf8');
const petJS = fs.readFileSync('../../web/pet.js', 'utf8');
const drawerJS = fs.readFileSync('../../web/drawer.js', 'utf8');

function makeStyle() {
  const m = {};
  return {
    _m: m,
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
    this.tabIndex = 0;
    this._text = '';
    this.width = 0;
    this.height = 0;
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    return this.children.map(c => c.textContent).join('');
  }
  set textContent(v) {
    this.children = [];
    this._text = String(v === undefined || v === null ? '' : v);
  }
  appendChild(c) {
    c.parentNode = this;
    this.children.push(c);
    return c;
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === 'tabindex') this.tabIndex = Number(v);
  }
  removeAttribute(k) {
    delete this.attrs[k];
    if (k === 'tabindex') this.tabIndex = 0;
  }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  addEventListener(ev, fn) { (this.listeners[ev] = this.listeners[ev] || []).push(fn); }
  dispatchEvent(ev) {
    (this.listeners[ev.type] || []).forEach(fn => fn(ev));
  }
  focus() { doc.activeElement = this; }
  contains(node) {
    if (node === this) return true;
    return this.children.some(c => c.contains(node));
  }
  closest(sel) {
    let cur = this;
    while (cur) {
      if (sel === '[hidden]' && cur.hidden) return cur;
      cur = cur.parentNode;
    }
    return null;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  querySelectorAll(sel) {
    const out = [];
    const walk = (n) => {
      n.children.forEach(c => {
        if (sel === '[role="tab"][aria-selected="true"]') {
          if (c.getAttribute('role') === 'tab' && c.getAttribute('aria-selected') === 'true') out.push(c);
        } else if (sel.includes('button:not([disabled])')) {
          if (c.tagName === 'BUTTON' && !c.disabled) out.push(c);
        }
        walk(c);
      });
    };
    walk(this);
    return out;
  }
  getBoundingClientRect() {
    if (this.id === 'pet') return { left: 1056, right: 1252, top: 576, bottom: 800, width: 196, height: 224 };
    return { left: 100, right: 240, top: 500, bottom: 640, width: 140, height: 140 };
  }
  setPointerCapture() {}
  getContext() {
    if (this._ctx) return this._ctx;
    const ops = [];
    this._ctx = {
      ops,
      fillStyle: '',
      strokeStyle: '',
      lineWidth: 0,
      globalAlpha: 1,
      imageSmoothingEnabled: true,
      setTransform() {},
      clearRect() { ops.push({ op: 'clearRect' }); },
      translate() {},
      scale() {},
      beginPath() { ops.push({ op: 'beginPath' }); },
      arc(x, y, r) { ops.push({ op: 'arc', x, y, r }); },
      fill() { ops.push({ op: 'fill', style: this.fillStyle }); },
      stroke() { ops.push({ op: 'stroke', style: this.strokeStyle, lw: this.lineWidth }); },
      fillRect(x, y, w, h) { ops.push({ op: 'fillRect', x, y, w, h, style: this.fillStyle }); },
      moveTo() { throw new Error('must not draw vector moveTo'); },
      lineTo() { throw new Error('must not draw vector lineTo'); },
      drawImage() { throw new Error('must not drawImage'); }
    };
    return this._ctx;
  }
}

const byId = {};
function reg(tag, id) { const e = new El(tag, id); byId[id] = e; return e; }
const petRoot = reg('div', 'pet');
const petBody = reg('button', 'pet-body');
const petCanvas = reg('canvas', 'pet-canvas');
const petTui = reg('div', 'pet-tui');
const petBubble = reg('div', 'pet-bubble');
const petBubbleText = reg('button', 'pet-bubble-text');
const evidence = reg('section', 'evidence');
petBody.appendChild(petCanvas);
petBody.appendChild(petTui);
petRoot.appendChild(petBubble);
petRoot.appendChild(evidence);
petRoot.appendChild(petBody);
petBubble.appendChild(petBubbleText);
petBubble.hidden = true;
evidence.hidden = true;

const logOpen = reg('button', 'log-open');
const drawer = reg('aside', 'drawer');
drawer.inert = true;
const logClose = reg('button', 'log-close');
drawer.appendChild(logClose);
const panelTrace = reg('section', 'panel-trace');
drawer.appendChild(panelTrace);
reg('p', 'trace-empty');
const traceContent = reg('div', 'trace-content'); traceContent.hidden = true;
const traceTimeline = reg('ol', 'trace-timeline'); traceTimeline.hidden = true;
const traceQuiet = reg('p', 'trace-quiet'); traceQuiet.hidden = true;
const traceDebug = reg('details', 'trace-debug'); traceDebug.open = false;
const traceDebugSummary = new El('summary');
traceDebug.appendChild(traceDebugSummary);
traceContent.appendChild(traceTimeline);
traceContent.appendChild(traceQuiet);
traceContent.appendChild(traceDebug);
panelTrace.appendChild(traceContent);
reg('dl', 'trace-verdict');
reg('ul', 'trace-evidence');
reg('div', 'trace-backoff');
reg('p', 'trace-suppressed');
reg('ol', 'trace-audit');
const scrim = reg('div', 'scrim'); scrim.hidden = true;

const docListeners = {};
const doc = {
  activeElement: logOpen,
  hidden: false,
  getElementById: (id) => byId[id] || null,
  createElement: (tag) => new El(tag),
  addEventListener: (ev, fn) => { (docListeners[ev] = docListeners[ev] || []).push(fn); }
};
function dispatchDoc(ev) { (docListeners[ev.type] || []).forEach(fn => fn(ev)); }

let rafCb = null;
let nowMs = 1000;
let failAssets = true;
const fetchedUrls = [];
const failedImages = [];
let pendingLogResolvers = [];
const sandbox = {
  window: null,
  document: doc,
  performance: { now: () => nowMs },
  requestAnimationFrame: (cb) => { rafCb = cb; return 1; },
  setTimeout, clearTimeout,
  fetch: (url, opts) => {
    fetchedUrls.push(url);
    if (url === '/assets/characters/default/tui.json') {
      if (failAssets) return Promise.resolve({ ok: false, status: 500 });
      return Promise.resolve({ ok: true, json: async () => tuiJSON });
    }
    if (url === '/assets/characters/default/keshin/model.json') {
      return Promise.resolve({ ok: false, status: 500 });
    }
    if (url === '/api/observer-log') {
      const reqBody = opts && opts.body ? JSON.parse(opts.body) : {};
      return new Promise((resolve) => {
        pendingLogResolvers.push({ sid: reqBody.session_id, resolve });
      });
    }
    return Promise.resolve({ ok: false, status: 404 });
  },
  Image: class { set src(u) { failedImages.push(u); setTimeout(() => this.onerror && this.onerror(), 0); } },
  Math, Array, Object, Promise, Error, Number, String, JSON
};
sandbox.window = sandbox;
sandbox.window.devicePixelRatio = 2;
sandbox.window.matchMedia = () => ({ matches: false, addEventListener() {} });
sandbox.window.addEventListener = () => {};
sandbox.window.innerWidth = 1280;
sandbox.window.innerHeight = 800;

vm.createContext(sandbox);
vm.runInContext(spriteJS, sandbox);
vm.runInContext(skinsJS, sandbox);
vm.runInContext(petJS, sandbox);
vm.runInContext(drawerJS, sandbox);

(async () => {
  const SE = sandbox.window.SE;
  const fullManifest = {
    skin: 'png',
    model: '/assets/characters/default/keshin/model.json',
    tui: '/assets/characters/default/tui.json',
    frames: {
      calm: '/assets/characters/default/idle_open.png',
      curious: '/assets/characters/default/curious.png',
      side_eye: '/assets/characters/default/side_eye.png',
      alert: '/assets/characters/default/talk_open.png',
      blink: '/assets/characters/default/idle_blink.png',
      sleep: '/assets/characters/default/idle_blink.png'
    }
  };

  // 1. 帶真實 URL 觸發資產請求失敗（keshin/frames/tui.json 全敗）：真實驗證只繪製深色同心狀態圓點
  await SE.pet.init({ manifest: fullManifest });
  assert.ok(fetchedUrls.includes('/assets/characters/default/keshin/model.json'), 'must attempt model.json fetch');
  assert.ok(fetchedUrls.includes('/assets/characters/default/tui.json'), 'must attempt tui.json fetch');
  assert.ok(failedImages.length >= 6, 'must attempt frame PNG loads before falling back');
  assert.strictEqual(SE.pet.skinKind(), 'orb');
  assert.strictEqual(SE.pet.setSkin('tui'), 'orb', 'tui mode with failed tui.json must also fall back to orb');
  assert.strictEqual(petRoot.dataset.skin, 'tui');
  const orbCtx = petCanvas.getContext('2d');
  orbCtx.ops.length = 0;
  if (rafCb) rafCb((nowMs = 1016));
  const arcs = orbCtx.ops.filter(o => o.op === 'arc');
  const fills = orbCtx.ops.filter(o => o.op === 'fill');
  const strokes = orbCtx.ops.filter(o => o.op === 'stroke');
  assert.strictEqual(orbCtx.ops.filter(o => o.op === 'fillRect').length, 0, 'orb must not draw fillRect');
  assert.strictEqual(arcs.length, 3, 'orb must draw exactly 3 concentric circles');
  arcs.forEach(a => { assert.strictEqual(a.x, 256); assert.strictEqual(a.y, 256); });
  assert.strictEqual(fills[0].style, '#161a22');
  assert.strictEqual(strokes[0].style, '#646f83');
  assert.strictEqual(fills[1].style, '#b0b4ba');

  SE.pet.setMood('alert');
  orbCtx.ops.length = 0;
  if (rafCb) rafCb((nowMs = 1032));
  assert.strictEqual(orbCtx.ops.filter(o => o.op === 'fill')[1].style, '#e54d2e');
  SE.pet.setMood('calm');

  // 2. 恢復 tui.json 並切換為 TUI 字符：<canvas> 整數像素格繪製（桌機 196x224px、Retina 2x backing buffer、零 SVG）
  failAssets = false;
  await SE.pet.loadManifest(fullManifest);
  const kind = SE.pet.setSkin('tui');
  assert.strictEqual(kind, 'tui');
  assert.strictEqual(petCanvas.hidden, true);
  assert.strictEqual(petTui.hidden, false);
  if (rafCb) rafCb((nowMs = 1048));
  const tuiCanvas = petTui.children.find(c => c.tagName === 'CANVAS' && c.className === 'tui-canvas');
  assert.ok(tuiCanvas, 'TUI DOM must mount <canvas class="tui-canvas">');
  assert.strictEqual(petTui.children.some(c => c.tagName === 'SVG'), false, 'TUI DOM must contain 0 <svg> elements');
  assert.strictEqual(tuiCanvas.style.getPropertyValue('width'), '196px');
  assert.strictEqual(tuiCanvas.style.getPropertyValue('height'), '224px');
  const cssH = parseInt(tuiCanvas.style.getPropertyValue('height'), 10);
  assert.ok(cssH >= 200 && cssH <= 240, 'desktop TUI canvas height must sit in 200-240px, got ' + cssH);
  assert.strictEqual(tuiCanvas.width, 28 * 14, '2x DPR integer backing width = 28 * 14');
  assert.strictEqual(tuiCanvas.height, 32 * 14, '2x DPR integer backing height = 32 * 14');
  const tuiCtx = tuiCanvas.getContext('2d');
  assert.strictEqual(tuiCtx.imageSmoothingEnabled, false, 'pixel canvas must disable imageSmoothingEnabled');

  const snapshotCanvas = () => {
    const map = Array.from({ length: 32 }, () => Array(28).fill(''));
    for (const op of tuiCtx.ops) {
      if (op.op === 'clearRect') {
        for (let y = 0; y < 32; y++) map[y].fill('');
      } else if (op.op === 'fillRect') {
        assert.strictEqual(op.w, 14, 'cell width must be integer 14');
        assert.strictEqual(op.h, 14, 'cell height must be integer 14');
        assert.strictEqual(op.x % 14, 0, 'x must align to integer grid');
        assert.strictEqual(op.y % 14, 0, 'y must align to integer grid');
        map[op.y / 14][op.x / 14] = op.style;
      }
    }
    return map;
  };
  const idleMap = snapshotCanvas();
  const idleGrid = tuiJSON.poses.idle_open;
  for (let y = 0; y < 32; y++) {
    for (let x = 0; x < 28; x++) {
      assert.strictEqual(idleMap[y][x], idleGrid[y][x], 'pixel (' + x + ',' + y + ') mismatch');
    }
  }
  const snapAll = (m) => m.map(r => r.join(',')).join(';');
  const regionSnap = (m, y0, y1, x0, x1) => {
    const out = [];
    for (let y = y0; y <= y1; y++) {
      for (let x = x0; x <= x1; x++) out.push(m[y][x]);
    }
    return out.join(',');
  };

  // 驗證 calm 說話會切到 talk_open，而 curious / alert 提醒期間說話與眨眼皆不切回笑嘴
  const calmSnap = snapAll(idleMap);
  SE.pet.say('這是測試句子');
  if (rafCb) rafCb((nowMs = 1200)); // floor(1200/160)=7 -> st.mouth = 1
  const calmTalkSnap = snapAll(snapshotCanvas());
  assert.notStrictEqual(calmSnap, calmTalkSnap, 'calm talk should animate mouth to talk_open');
  SE.pet.hideBubble();

  for (const seriousMood of ['curious', 'alert']) {
    SE.pet.setMood(seriousMood);
    if (rafCb) rafCb((nowMs += 100));
    const quietMap = snapshotCanvas();
    const quietSnap = snapAll(quietMap);
    const openEyeSnap = regionSnap(quietMap, 16, 17, 8, 11);
    const seriousMouthSnap = regionSnap(quietMap, 18, 20, 12, 15);
    assert.notStrictEqual(calmSnap, quietSnap, seriousMood + ' pose must differ from calm');
    SE.pet.say('這個測試被跳過了');
    let sawBlink = false;
    // 推進超過 8 秒（大於 blink 最大間隔 7 秒）確保一定觸發 active 眨眼
    for (let step = 0; step < 170; step++) {
      nowMs += 50;
      if (rafCb) rafCb(nowMs);
      const curMap = snapshotCanvas();
      assert.strictEqual(regionSnap(curMap, 18, 20, 12, 15), seriousMouthSnap, seriousMood + ' mouth must stay serious across speech and blink');
      if (regionSnap(curMap, 16, 17, 8, 11) !== openEyeSnap) {
        sawBlink = true;
        if (seriousMood === 'alert') {
          assert.strictEqual(curMap[3][25], '#e54d2e', 'alert blink must keep ! badge top');
          assert.strictEqual(curMap[4][25], '#e54d2e', 'alert blink must keep ! badge mid');
          assert.strictEqual(curMap[6][25], '#e54d2e', 'alert blink must keep ! badge dot');
        }
      }
    }
    assert.ok(sawBlink, seriousMood + ' should blink naturally while keeping serious mouth');
    SE.pet.hideBubble();
  }

  // 驗證拖動僅允許沿 bottom: 0 水平滑動，完全忽略 Y 軸位移，且 popover 恆往上展開
  petBody.dispatchEvent({ type: 'pointerdown', button: 0, pointerId: 1, clientX: 1100, clientY: 700 });
  petBody.dispatchEvent({ type: 'pointermove', button: 0, pointerId: 1, clientX: 920, clientY: 120 });
  petBody.dispatchEvent({ type: 'pointerup', button: 0, pointerId: 1, clientX: 920, clientY: 120 });
  assert.strictEqual(petRoot.style.getPropertyValue('top'), '', 'drag must never set top');
  assert.strictEqual(petRoot.style.getPropertyValue('left'), '', 'drag must never set left');
  assert.notStrictEqual(petRoot.style.getPropertyValue('bottom'), 'auto', 'drag must never lift bottom off 0');
  assert.strictEqual(petRoot.style.getPropertyValue('right'), '208px', 'horizontal drag must move right cleanly');
  SE.pet.openPopover();
  assert.strictEqual(petRoot.dataset.flip, 'up', 'grounded pet popover must always open upward');
  SE.pet.closePopover();

  // 驗證手機窄版 (<= 640px) TUI <canvas> 採整數 4px/格 (112x128px)
  const prevMatchMedia = sandbox.window.matchMedia;
  sandbox.window.matchMedia = (q) => ({ matches: String(q || '').includes('max-width: 640px'), addEventListener() {} });
  // 重新呼叫 setSkin('tui') 檢查手機端不需重新初始化即可取得 112x128 尺寸
  const narrowMetrics = SE.sprite.create(tuiJSON).metrics(true);
  assert.strictEqual(narrowMetrics.w, 112);
  assert.strictEqual(narrowMetrics.h, 128);
  sandbox.window.matchMedia = prevMatchMedia;

  // 3. 觀察者抽屜 Tab / Shift+Tab focus trap、Esc 復原與 reset() 丟棄舊會話遲到回應
  let session = 's1', gen = 0, tok = 'tok-s1';
  SE.drawer.init({ getSession: () => session, getToken: () => tok, getSessionGen: () => gen });
  logOpen.focus();
  SE.drawer.open();
  assert.strictEqual(drawer.dataset.open, 'true');
  assert.strictEqual(drawer.inert, false);
  assert.strictEqual(doc.activeElement, logClose);
  assert.strictEqual(pendingLogResolvers.length, 1);

  // 抽屜只有關閉鈕可聚焦：Shift+Tab 與 Tab 都留在抽屜內
  let prev1 = false;
  dispatchDoc({ type: 'keydown', key: 'Tab', shiftKey: true, preventDefault() { prev1 = true; } });
  assert.strictEqual(prev1, true);
  assert.strictEqual(doc.activeElement, logClose);

  let prev2 = false;
  dispatchDoc({ type: 'keydown', key: 'Tab', shiftKey: false, preventDefault() { prev2 = true; } });
  assert.strictEqual(prev2, true);
  assert.strictEqual(doc.activeElement, logClose);

  // 切換會話並呼叫 reset() 後，遲到的 s1 回應不得寫入新會話 DOM
  session = 's2'; gen = 1; tok = 'tok-s2';
  SE.drawer.reset();
  const s1Req = pendingLogResolvers.shift();
  s1Req.resolve({
    ok: true,
    json: async () => ({
      session_id: 's1',
      trace: { source: 'task', telemetry: { steps_locked: 9 }, audit_steps: ['[STEP 1] OLD_STALE_STEP'] }
    })
  });
  await new Promise(r => setTimeout(r, 0));
  assert.strictEqual(byId['trace-content'].hidden, true, 'stale s1 response after reset must not populate trace-content');
  assert.ok(!byId['trace-audit'].textContent.includes('OLD_STALE_STEP'), 'stale s1 audit step leaked after reset');

  // 新會話 s2 主動 refresh 應正確顯示 s2 資料；再次 reset() 後即便同會話遲到回應亦被丟棄
  SE.drawer.refresh();
  assert.strictEqual(pendingLogResolvers.length, 1);
  const s2Req1 = pendingLogResolvers.shift();
  s2Req1.resolve({
    ok: true,
    json: async () => ({
      session_id: 's2',
      trace: { source: 'task', telemetry: { steps_locked: 3 }, audit_steps: ['[STEP 1] FRESH_S2_STEP'] }
    })
  });
  await new Promise(r => setTimeout(r, 0));
  assert.strictEqual(byId['trace-content'].hidden, false);
  assert.strictEqual(traceDebug.open, false, 'trace-debug <details> must stay collapsed by default');
  assert.strictEqual(traceQuiet.hidden, false, 'quiet trace without signal must show 全程安靜');
  assert.strictEqual(traceQuiet.textContent, '全程安靜');
  assert.ok(!traceQuiet.textContent.includes('[STEP') && !traceQuiet.textContent.includes('Stage') && !traceQuiet.textContent.includes('Layer'), 'default summary must never expose raw telemetry');
  assert.ok(byId['trace-audit'].textContent.includes('FRESH_S2_STEP'));

  SE.drawer.refresh();
  const s2StaleReq = pendingLogResolvers.shift();
  SE.drawer.reset();
  s2StaleReq.resolve({
    ok: true,
    json: async () => ({
      session_id: 's2',
      trace: { source: 'task', telemetry: { steps_locked: 99 }, audit_steps: ['[STEP 1] POST_RESET_STALE'] }
    })
  });
  await new Promise(r => setTimeout(r, 0));
  assert.strictEqual(byId['trace-content'].hidden, true, 'pre-reset response for same session must be ignored after reset');

  // Esc closes drawer and returns focus to logOpen
  dispatchDoc({ type: 'keydown', key: 'Escape', preventDefault() {} });
  assert.strictEqual(drawer.dataset.open, 'false');
  assert.strictEqual(drawer.inert, true);
  assert.strictEqual(scrim.hidden, true);
  assert.strictEqual(doc.activeElement, logOpen);

  // Reopen, click scrim closes drawer and returns focus to logOpen
  SE.drawer.open();
  assert.strictEqual(drawer.dataset.open, 'true');
  scrim.dispatchEvent({ type: 'click' });
  assert.strictEqual(drawer.dataset.open, 'false');
  assert.strictEqual(doc.activeElement, logOpen);
})().catch(e => { console.error(e); process.exit(1); });
`

	cmd := exec.CommandContext(ctx, nodeBin, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node headless DOM test failed: %v\n%s", err, string(out))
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
	if strings.Contains(css, "tui-stage") || regexp.MustCompile(`\.tui-[^{]*\{[^}]*transform:\s*scale`).MatchString(css) {
		t.Errorf("TUI canvas must use pure integer pixel sizes without fractional transform: scale()")
	}
	for _, want := range []string{"image-rendering: crisp-edges; image-rendering: pixelated;", "--pet-contour-filter:", "filter: var(--pet-contour-filter)", "@media (min-width: 641px) and (max-width: 1288px)"} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css missing %q", want)
		}
	}
	darkBlock := regexp.MustCompile(`(?s)@media \(prefers-color-scheme: dark\)\s*\{(.*?)\n\}`).FindStringSubmatch(css)
	if darkBlock == nil || !strings.Contains(darkBlock[1], "--pet-contour-filter:") {
		t.Errorf("dark color-scheme block must override --pet-contour-filter")
	}
	if regexp.MustCompile(`#pet-canvas,\s*\.tui-canvas\s*\{\s*filter:\s*drop-shadow`).MatchString(css) {
		t.Errorf("#pet-canvas, .tui-canvas must use var(--pet-contour-filter) instead of literal filter that overrides dark mode")
	}
	midDesktopRule := regexp.MustCompile(`(?s)@media \(min-width: 641px\) and \(max-width: 1288px\)\s*\{(.*?)\n\}`).FindStringSubmatch(css)
	if midDesktopRule == nil || !strings.Contains(midDesktopRule[1], ".composer { padding-right: calc(var(--pet-w) + 44px); }") {
		t.Errorf("mid-width desktop media query must reserve the live pet footprint (--pet-w + 44px) on .composer")
	}
	tuiPetRule := regexp.MustCompile(`\.tui-pet\s*\{([^}]*)\}`).FindStringSubmatch(css)
	if tuiPetRule == nil || !strings.Contains(tuiPetRule[1], "overflow: visible") {
		t.Errorf(".tui-pet must set overflow: visible with top padding so ahoge is never clipped on bounce")
	}
	if err := checkTUISleepCSS(css); err != nil {
		t.Error(err)
	}
	if !strings.Contains(css, `.tui-pet { padding: 16px 3px 0; }`) {
		t.Errorf("narrow mobile .tui-pet top padding must be >= 16px to clear -16px bounce")
	}
	if !strings.Contains(css, `.pet { right: 12px; bottom: 0; }`) {
		t.Errorf("narrow mobile .pet must also stay grounded at bottom: 0")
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

type cssRule struct {
	selector string
	body     string
}

func parseCSSRules(css string) []cssRule {
	stripped := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	var out []cssRule
	var scan func(src string)
	scan = func(src string) {
		i := 0
		for i < len(src) {
			open := strings.IndexByte(src[i:], '{')
			if open < 0 {
				return
			}
			sel := strings.TrimSpace(src[i : i+open])
			start := i + open + 1
			depth := 1
			j := start
			for j < len(src) && depth > 0 {
				if src[j] == '{' {
					depth++
				} else if src[j] == '}' {
					depth--
				}
				j++
			}
			body := src[start : j-1]
			if strings.HasPrefix(sel, "@") {
				scan(body)
			} else if sel != "" {
				out = append(out, cssRule{selector: sel, body: body})
			}
			i = j
		}
	}
	scan(stripped)
	return out
}

func splitTopLevelCommas(s string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	out = append(out, strings.TrimSpace(s[start:]))
	return out
}

// checkTUISleepCSS 掃描整份樣式表（含 @media 區塊），確保共享睡眠規則僅過渡 opacity、
// 隔離非 TUI 的 scale(0.75) 與 transform 過渡，且 .tui-* / [data-skin="tui"] 不含 transition/scale。
func checkTUISleepCSS(css string) error {
	rules := parseCSSRules(css)
	sharedSleepCount := 0
	nonTUISleepCount := 0
	for _, r := range rules {
		subs := splitTopLevelCommas(r.selector)
		isSharedSleep := false
		isNonTUISleep := false
		isTUISelector := false
		for _, sub := range subs {
			hasSleep := strings.Contains(sub, `.pet[data-sleeping="true"]`)
			excludesTUI := strings.Contains(sub, `:not([data-skin="tui"])`)
			if hasSleep && !excludesTUI {
				isSharedSleep = true
			}
			if hasSleep && excludesTUI {
				isNonTUISleep = true
			}
			if strings.Contains(sub, ".tui-") || (strings.Contains(sub, `[data-skin="tui"]`) && !excludesTUI) {
				isTUISelector = true
			}
		}
		if isSharedSleep {
			sharedSleepCount++
			if sharedSleepCount > 1 {
				return fmt.Errorf("duplicate shared .pet[data-sleeping=\"true\"] rule (%d)", sharedSleepCount)
			}
			if regexp.MustCompile(`(?i)\btransform\s*:`).MatchString(r.body) {
				return fmt.Errorf("shared .pet[data-sleeping=\"true\"] must not set transform: %s", r.body)
			}
			sawOpacity := false
			for _, decl := range strings.Split(r.body, ";") {
				decl = strings.TrimSpace(decl)
				if decl == "" {
					continue
				}
				colon := strings.IndexByte(decl, ':')
				if colon < 0 {
					continue
				}
				prop := strings.ToLower(strings.TrimSpace(decl[:colon]))
				val := strings.TrimSpace(decl[colon+1:])
				if prop != "transition" && prop != "transition-property" {
					continue
				}
				for _, item := range splitTopLevelCommas(val) {
					fields := strings.Fields(item)
					if len(fields) == 0 || strings.ToLower(fields[0]) != "opacity" {
						return fmt.Errorf("shared .pet[data-sleeping=\"true\"] %s allows only opacity, got %q", prop, item)
					}
					sawOpacity = true
				}
			}
			if !sawOpacity {
				return fmt.Errorf("shared .pet[data-sleeping=\"true\"] missing opacity transition")
			}
		}
		if isNonTUISleep && strings.Contains(r.body, "scale(0.75)") && strings.Contains(r.body, "transform 250ms") {
			nonTUISleepCount++
		}
		if isTUISelector {
			if regexp.MustCompile(`(?i)\btransition(-property)?\s*:`).MatchString(r.body) {
				return fmt.Errorf("TUI selector %q must not declare transition: %s", r.selector, r.body)
			}
			if regexp.MustCompile(`(?i)transform\s*:[^;]*scale`).MatchString(r.body) {
				return fmt.Errorf("TUI selector %q must not declare transform scale: %s", r.selector, r.body)
			}
		}
	}
	if sharedSleepCount != 1 {
		return fmt.Errorf("expected exactly 1 shared .pet[data-sleeping=\"true\"] rule, got %d", sharedSleepCount)
	}
	if nonTUISleepCount == 0 {
		return fmt.Errorf("non-TUI sleep rule must isolate scale(0.75) and transform transition")
	}
	return nil
}

func TestTUISleepCSSGuardRejectsRegressions(t *testing.T) {
	css := readWeb(t, "styles.css")
	if err := checkTUISleepCSS(css); err != nil {
		t.Fatalf("real styles.css rejected: %v", err)
	}

	// 反例 1：第一條共享規則夾帶 color 250ms 過渡
	withColor := strings.Replace(css,
		"transition: opacity 250ms var(--ease);",
		"transition: opacity 250ms var(--ease), color 250ms var(--ease);", 1)
	if withColor == css {
		t.Fatal("failed to inject color transition test case")
	}
	if err := checkTUISleepCSS(withColor); err == nil {
		t.Errorf("checkTUISleepCSS must reject extra color transition in shared sleep rule")
	}

	// 反例 2：@media (max-width: 640px) 裡新增第二條未排除 TUI 的共享 .pet[data-sleeping="true"] 含 transform 250ms
	withMediaTransform := strings.Replace(css,
		"  .tui-pet { padding: 16px 3px 0; }",
		"  .tui-pet { padding: 16px 3px 0; }\n  .pet[data-sleeping=\"true\"] { transition: transform 250ms var(--ease); }", 1)
	if withMediaTransform == css {
		t.Fatal("failed to inject @media shared sleep rule test case")
	}
	if err := checkTUISleepCSS(withMediaTransform); err == nil {
		t.Errorf("checkTUISleepCSS must reject second shared sleep rule with transform transition inside @media")
	}

	// 反例 3：TUI 規則內出現 transition
	withTUITransition := strings.Replace(css,
		".tui-pet { padding: 16px 4px 0;",
		".tui-pet { transition: transform 250ms var(--ease); padding: 16px 4px 0;", 1)
	if err := checkTUISleepCSS(withTUITransition); err == nil {
		t.Errorf("checkTUISleepCSS must reject transition on .tui-pet")
	}
}

func TestNativeTabMarkupAndCopy(t *testing.T) {
	html := readWeb(t, "index.html")
	// 頂欄三項一級入口
	modeAt := strings.Index(html, `id="mode"`)
	if modeAt < 0 {
		t.Fatalf("index.html missing #mode group")
	}
	modeEnd := strings.Index(html[modeAt:], "</div>")
	modeGroup := html[modeAt : modeAt+modeEnd]
	for _, want := range []string{`data-mode="task">體驗任務`, `data-mode="chat">自由對話`, `data-mode="native">桌面插件`} {
		if !strings.Contains(modeGroup, want) {
			t.Errorf("mode group missing %q", want)
		}
	}
	nativeAt := strings.Index(html, `id="native"`)
	drawerAt := strings.Index(html, `<aside class="drawer"`)
	if nativeAt < 0 || nativeAt > drawerAt {
		t.Fatalf("index.html missing #native view before the drawer")
	}
	view := html[nativeAt:drawerAt]
	for _, want := range []string{
		"<span><code>sideeye setup</code> 一鍵非破壞式掛載 Codex、OMP、Claude Code</span>",
		"<span>增量讀取 <code>.jsonl</code> 旁聽對話，零阻斷、不搶執行緒</span>",
		"<span>原生透明穿透 Go 桌寵餘光提醒，點開 Detail Card 看白話證據並歸還焦點</span>",
		"<dd>30/30</dd>", "<dd>&lt; 50 MB</dd>", "<dd>0%</dd>", "id=\"native-media\"", "id=\"install-files\"", "curl -fsSL https://sideeye.tinyyana.com/install.sh | sh",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("#native view missing %q", want)
		}
	}
	// 媒體由 JS 依 media_available 動態建立，HTML 不放會 404 的 img 與 video
	for _, bad := range []string{"<video", "<img", "/assets/media/"} {
		if strings.Contains(html, bad) {
			t.Errorf("index.html must not statically reference media (%q)", bad)
		}
	}
	// 觀察者紀錄抽屜只剩紀錄本體，原生桌寵說明與佔位框都已移出
	drawer := html[drawerAt:]
	for _, gone := range []string{"tab-native", "panel-native", "role=\"tablist\"", "native-skin"} {
		if strings.Contains(drawer, gone) {
			t.Errorf("drawer must not keep %q", gone)
		}
	}
	// 全部前端與 Go 原始碼零佔位框字樣與舊數字
	banned := []string{"待" + "補", "25" + "/25"}
	for _, name := range webFiles {
		text := readWeb(t, name)
		for _, b := range banned {
			if strings.Contains(text, b) {
				t.Errorf("%s still contains %q", name, b)
			}
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		data, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range banned {
			if strings.Contains(string(data), b) {
				t.Errorf("%s contains %q", e.Name(), b)
			}
		}
	}
	css := readWeb(t, "styles.css")
	for _, want := range []string{`html[data-view="native"] .composer { display: none; }`, `html[data-view="chat"] .empty {`, `html[data-theme="tui"][data-view="chat"] .empty h1 {`, `html[data-theme="tui"] .native-steps li::before { content: "0" counter(step) " ❯"; }`} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css missing %q", want)
		}
	}
}

func TestWebStaticBackupHeadlessDOM(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)

	exportDir := filepath.Join(t.TempDir(), "static-export")
	if err := ExportStatic(ctx, exportDir, ExportStaticOptions{}); err != nil {
		t.Fatalf("ExportStatic: %v", err)
	}
	bundleBytes, err := os.ReadFile(filepath.Join(exportDir, "data", "static-bundle.json"))
	if err != nil {
		t.Fatalf("read exported static-bundle.json: %v", err)
	}
	var bundleCheck StaticBundle
	if err := json.Unmarshal(bundleBytes, &bundleCheck); err != nil {
		t.Fatalf("invalid static-bundle.json: %v", err)
	}
	bundleEnv, err := json.Marshal(string(bundleBytes))
	if err != nil {
		t.Fatal(err)
	}

	script := fmt.Sprintf(`
const fs = require('fs');
const assert = require('assert');
const vm = require('vm');
const crypto = require('crypto');

const bundleRaw = %s;
const bundleJSON = JSON.parse(bundleRaw);
const modelJSON = JSON.parse(fs.readFileSync('../../assets/characters/default/keshin/model.json', 'utf8'));
const tuiJSON = JSON.parse(fs.readFileSync('../../assets/characters/default/tui.json', 'utf8'));

const scripts = ['sprite.js', 'skins.js', 'pet.js', 'stream.js', 'drawer.js', 'native.js', 'flow.js', 'app.js'].map(
  f => fs.readFileSync('../../web/' + f, 'utf8')
);

function makeDOM() {
  const byId = {};
  const docListeners = {};
  let metaTag = null;

  function makeStyle() {
    const m = {};
    return {
      _m: m,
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
      this.classList = {
        _set: new Set(),
        add: (...cls) => cls.forEach(c => this.classList._set.add(c)),
        remove: (...cls) => cls.forEach(c => this.classList._set.delete(c)),
        contains: (c) => this.classList._set.has(c)
      };
      this.hidden = false;
      this.inert = false;
      this.disabled = false;
      this.open = false;
      this.value = '';
      this.placeholder = '';
      this.tabIndex = 0;
      this._text = '';
      this.width = 0;
      this.height = 0;
      this.open = false;
    }
    get textContent() {
      if (this.children.length === 0) return this._text;
      return this.children.map(c => c.textContent).join('');
    }
    set textContent(v) {
      this.children = [];
      this._text = String(v === undefined || v === null ? '' : v);
    }
    appendChild(c) {
      c.parentNode = this;
      this.children.push(c);
      return c;
    }
    remove() {
      if (this.parentNode) {
        this.parentNode.children = this.parentNode.children.filter(x => x !== this);
        this.parentNode = null;
      }
    }
    setAttribute(k, v) {
      this.attrs[k] = String(v);
      if (k === 'tabindex') this.tabIndex = Number(v);
    }
    removeAttribute(k) {
      delete this.attrs[k];
      if (k === 'tabindex') this.tabIndex = 0;
    }
    getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
    addEventListener(ev, fn) { (this.listeners[ev] = this.listeners[ev] || []).push(fn); }
    dispatchEvent(ev) {
      const e = Object.assign({ type: ev.type, target: this, preventDefault() {} }, ev);
      (this.listeners[ev.type] || []).forEach(fn => fn(e));
      let cur = this.parentNode;
      while (cur) {
        (cur.listeners[ev.type] || []).forEach(fn => fn(e));
        cur = cur.parentNode;
      }
    }
    click() { this.dispatchEvent({ type: 'click' }); }
    focus() { doc.activeElement = this; }
    scrollIntoView() {}
    contains(node) {
      if (node === this) return true;
      return this.children.some(c => c.contains(node));
    }
    closest(sel) {
      let cur = this;
      while (cur) {
        if (sel === '[hidden]' && cur.hidden) return cur;
        if (sel === '.tool' && cur.className.split(' ').includes('tool')) return cur;
        if (sel === 'button[role="radio"]' && cur.tagName === 'BUTTON' && cur.getAttribute('role') === 'radio') return cur;
        if (sel === 'button[data-act]' && cur.tagName === 'BUTTON' && cur.dataset.act) return cur;
        cur = cur.parentNode;
      }
      return null;
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => {
        n.children.forEach(c => {
          if (sel === 'button[role="radio"]' && c.tagName === 'BUTTON' && c.getAttribute('role') === 'radio') out.push(c);
          else if (sel === '[role="tab"][aria-selected="true"]' && c.getAttribute('role') === 'tab' && c.getAttribute('aria-selected') === 'true') out.push(c);
          else if (sel === 'button' && c.tagName === 'BUTTON') out.push(c);
          else if (sel === '[data-act="remediate"]' && c.dataset.act === 'remediate') out.push(c);
          else if (sel === '.decide button' && c.tagName === 'BUTTON' && c.parentNode && c.parentNode.className === 'decide') out.push(c);
          else if (sel === '.ln' && c.className.split(' ').includes('ln')) out.push(c);
          else if (sel === '.tool' && c.className.split(' ').includes('tool')) out.push(c);
          else if (sel === '.say' && c.className.split(' ').includes('say')) out.push(c);
          else if (sel === '.hl' && c.classList.contains('hl')) out.push(c);
          else if (sel.includes('button:not([disabled])') && c.tagName === 'BUTTON' && !c.disabled) out.push(c);
          walk(c);
        });
      };
      walk(this);
      return out;
    }
    getBoundingClientRect() { return { left: 100, top: 500, width: 140, height: 140 }; }
    setPointerCapture() {}
    getContext() {
      if (this._ctx) return this._ctx;
      this._ctx = {
        fillStyle: '', strokeStyle: '', lineWidth: 0, globalAlpha: 1, globalCompositeOperation: 'source-over', imageSmoothingQuality: 'high', imageSmoothingEnabled: true,
        setTransform() {}, clearRect() {}, translate() {}, scale() {}, beginPath() {}, arc() {}, fill() {}, stroke() {}, fillRect() {}, drawImage() {}
      };
      return this._ctx;
    }
  }

  function reg(tag, id) { const e = new El(tag, id); byId[id] = e; return e; }

  const modeGroup = reg('div', 'mode');
  const btnModeTask = new El('button'); btnModeTask.setAttribute('role', 'radio'); btnModeTask.setAttribute('aria-checked', 'true'); btnModeTask.dataset.mode = 'task';
  const btnModeChat = new El('button'); btnModeChat.setAttribute('role', 'radio'); btnModeChat.setAttribute('aria-checked', 'false'); btnModeChat.dataset.mode = 'chat';
  const btnModeNative = new El('button'); btnModeNative.setAttribute('role', 'radio'); btnModeNative.setAttribute('aria-checked', 'false'); btnModeNative.dataset.mode = 'native';
  modeGroup.appendChild(btnModeTask); modeGroup.appendChild(btnModeChat); modeGroup.appendChild(btnModeNative);

  const skinGroup = reg('div', 'skin');
  const btnSkin2d = reg('button', 'skin-2d'); btnSkin2d.setAttribute('role', 'radio'); btnSkin2d.setAttribute('aria-checked', 'true'); btnSkin2d.dataset.skin = '2d';
  const btnSkinTui = reg('button', 'skin-tui'); btnSkinTui.setAttribute('role', 'radio'); btnSkinTui.setAttribute('aria-checked', 'false'); btnSkinTui.dataset.skin = 'tui';
  skinGroup.appendChild(btnSkin2d); skinGroup.appendChild(btnSkinTui);

  const obsSwitch = reg('button', 'observer-switch');
  obsSwitch.appendChild(reg('strong', 'observer-state'));
  const voiceSel = reg('select', 'voice'); voiceSel.value = 'dry_wit';

  reg('section', 'empty');
  reg('section', 'native').hidden = true;
  reg('div', 'native-media').hidden = true;
  const installOS = reg('div', 'install-os');
  const btnInstallUnix = new El('button'); btnInstallUnix.setAttribute('role', 'radio'); btnInstallUnix.setAttribute('aria-checked', 'true'); btnInstallUnix.dataset.os = 'unix';
  const btnInstallWin = new El('button'); btnInstallWin.setAttribute('role', 'radio'); btnInstallWin.setAttribute('aria-checked', 'false'); btnInstallWin.dataset.os = 'win';
  installOS.appendChild(btnInstallUnix); installOS.appendChild(btnInstallWin);
  reg('div', 'install-cmd-box').dataset.os = 'unix';
  reg('code', 'install-cmd').textContent = 'curl -fsSL https://sideeye.tinyyana.com/install.sh | sh';
  reg('button', 'install-copy').textContent = '複製';
  reg('span', 'install-live');
  reg('div', 'install-files').hidden = true;
  reg('ul', 'tasks');
  reg('p', 'chat-hint').hidden = true;
  const chatFallback = reg('div', 'chat-fallback'); chatFallback.hidden = true;
  chatFallback.appendChild(reg('button', 'chat-fallback-btn'));
  reg('ol', 'thread');

  reg('form', 'composer');
  reg('textarea', 'composer-input');
  reg('button', 'composer-send');

  const petRoot = reg('div', 'pet');
  const petBubble = reg('div', 'pet-bubble'); petBubble.hidden = true;
  petBubble.appendChild(reg('button', 'pet-bubble-text'));
  const evidence = reg('section', 'evidence'); evidence.hidden = true;
  reg('h2', 'evidence-title');
  reg('span', 'evidence-tag');
  reg('dd', 'evidence-what');
  reg('dd', 'evidence-why');
  const evVerifyWrap = new El('div');
  const evVerifyRow = new El('dd');
  evVerifyRow.appendChild(reg('code', 'evidence-verify'));
  evVerifyWrap.appendChild(evVerifyRow);
  evidence.appendChild(evVerifyWrap);
  const evActions = reg('div', 'evidence-actions');
  ['remediate', 'knew_this', 'false_positive', 'dismiss'].forEach(act => {
    const b = new El('button'); b.dataset.act = act; evActions.appendChild(b);
  });
  evidence.appendChild(evActions);
  reg('p', 'evidence-status');
  const petBody = reg('button', 'pet-body');
  petBody.appendChild(reg('canvas', 'pet-canvas'));
  petBody.appendChild(reg('div', 'pet-tui'));
  petRoot.appendChild(petBubble); petRoot.appendChild(evidence); petRoot.appendChild(petBody);

  const logOpen = reg('button', 'log-open');
  const drawer = reg('aside', 'drawer'); drawer.inert = true;
  drawer.appendChild(reg('button', 'log-close'));
  reg('section', 'panel-trace');
  reg('p', 'trace-empty');
  const traceContent = reg('div', 'trace-content'); traceContent.hidden = true;
  const traceTimeline = reg('ol', 'trace-timeline'); traceTimeline.hidden = true;
  const traceQuiet = reg('p', 'trace-quiet'); traceQuiet.hidden = true;
  const traceDebug = reg('details', 'trace-debug'); traceDebug.open = false;
  traceDebug.appendChild(new El('summary'));
  traceContent.appendChild(traceTimeline);
  traceContent.appendChild(traceQuiet);
  traceContent.appendChild(traceDebug);
  reg('dl', 'trace-verdict');
  reg('ul', 'trace-evidence');
  reg('div', 'trace-backoff');
  reg('p', 'trace-suppressed');
  reg('ol', 'trace-audit');
  reg('div', 'scrim').hidden = true;

  const doc = {
    activeElement: logOpen,
    readyState: 'complete',
    hidden: false,
    documentElement: new El('html'),
    getElementById: (id) => byId[id] || null,
    createElement: (tag) => new El(tag),
    createTextNode: (t) => { const e = new El('span'); e.textContent = t; return e; },
    addEventListener: (ev, fn) => { (docListeners[ev] = docListeners[ev] || []).push(fn); },
    querySelector: (sel) => (sel === 'meta[name="sideeye-static-bundle"]' ? metaTag : null)
  };
  return {
    doc, byId,
    setStaticMeta(url) {
      metaTag = url ? { getAttribute: (k) => (k === 'content' ? url : null) } : null;
    }
  };
}

function runEnv(staticMode, media, releases, nav) {
  const dom = makeDOM();
  if (staticMode) dom.setStaticMeta('./data/static-bundle.json');
  const fetched = [];
  const loadedImages = [];
  const consoleErrors = [];
  const sandbox = {
    window: null,
    document: dom.doc,
    performance: { now: () => 1000 },
    requestAnimationFrame: () => 1,
    setTimeout: (fn, ms) => { const t = setTimeout(fn, ms >= 1000 ? 5000 : 0); if (t.unref) t.unref(); return t; },
    clearTimeout: (id) => clearTimeout(id),
    crypto: { getRandomValues: (arr) => crypto.randomFillSync(arr) },
    console: {
      log() {},
      warn() {},
      error(...args) { consoleErrors.push(args.join(' ')); }
    },
    fetch: (url) => {
      fetched.push(url);
      if (staticMode) {
        if (url === './data/static-bundle.json') return Promise.resolve({ ok: true, status: 200, json: async () => bundleJSON });
        if (url === './assets/characters/default/keshin/model.json') return Promise.resolve({ ok: true, status: 200, json: async () => modelJSON });
        if (url === './assets/characters/default/tui.json') return Promise.resolve({ ok: true, status: 200, json: async () => tuiJSON });
        return Promise.resolve({ ok: false, status: 404, json: async () => ({}) });
      }
      if (url === '/api/status') return Promise.resolve({ ok: true, status: 200, json: async () => Object.assign({ live_chat_enabled: false }, media === undefined ? {} : { media_available: media }, releases === undefined ? {} : { releases_available: releases }) });
      if (url === '/api/scenarios') return Promise.resolve({ ok: true, status: 200, json: async () => ({ scenarios: bundleJSON.scenarios }) });
      if (url === '/api/character') return Promise.resolve({ ok: true, status: 200, json: async () => ({ skin: 'vector_eyes', hold_ms: { side_eye: 1500, curious: 4000 } }) });
      return Promise.resolve({ ok: false, status: 404, json: async () => ({}) });
    },
    Image: class {
      set src(u) {
        loadedImages.push(u);
        Promise.resolve().then(() => this.onload && this.onload());
      }
    },
    Math, Array, Object, Promise, Error, Number, String, JSON, Uint8Array, Set
  };
  if (nav) sandbox.navigator = nav;
  sandbox.window = sandbox;
  sandbox.window.isSecureContext = true;
  sandbox.window.devicePixelRatio = 1;
  sandbox.window.matchMedia = (q) => ({ matches: String(q || '').includes('reduced-motion'), addEventListener() {} });
  sandbox.window.addEventListener = () => {};
  sandbox.window.innerWidth = 1280;
  sandbox.window.innerHeight = 800;
  sandbox.window.scrollY = 0;
  sandbox.window.innerHeight = 800;

  vm.createContext(sandbox);
  scripts.forEach(s => vm.runInContext(s, sandbox));
  return { sandbox, dom, fetched, loadedImages, consoleErrors };
}

const flush = () => new Promise(r => setTimeout(r, 20));

(async () => {
  // 1. 線上伺服器模式：絕不多打 static-bundle.json（零額外 404）
  const online = runEnv(false);
  for (let i = 0; i < 6; i++) await flush();
  assert.deepStrictEqual(online.fetched.slice().sort(), ['/api/character', '/api/scenarios', '/api/status']);
  assert.strictEqual(online.fetched.some(u => u.includes('static-bundle.json')), false, 'online mode must never probe static-bundle.json');
  assert.strictEqual(online.consoleErrors.length, 0);

  // 1b. 三種模式切換：task / chat / native，桌面插件視圖只在 native 顯示且不殘留聊天空狀態
  {
    const SEo = online.sandbox.window.SE, byId = online.dom.byId, root = online.dom.doc.documentElement;
    const checked = () => byId['mode'].children.filter(b => b.getAttribute('aria-checked') === 'true').map(b => b.dataset.mode);
    assert.strictEqual(root.dataset.view, 'task');
    assert.strictEqual(byId['native'].hidden, true);
    assert.strictEqual(byId['empty'].hidden, false);
    assert.strictEqual(byId['tasks'].hidden, false);
    byId['mode'].children[2].click();
    assert.strictEqual(SEo.state.mode, 'native');
    assert.strictEqual(root.dataset.view, 'native');
    assert.deepStrictEqual(checked(), ['native']);
    assert.strictEqual(byId['native'].hidden, false);
    assert.strictEqual(byId['empty'].hidden, true);
    byId['mode'].children[1].click();
    assert.strictEqual(SEo.state.mode, 'chat');
    assert.strictEqual(root.dataset.view, 'chat');
    assert.deepStrictEqual(checked(), ['chat']);
    assert.strictEqual(byId['native'].hidden, true);
    assert.strictEqual(byId['empty'].hidden, false);
    assert.strictEqual(byId['tasks'].hidden, true);
    byId['mode'].children[0].click();
    assert.strictEqual(root.dataset.view, 'task');
    assert.strictEqual(byId['tasks'].hidden, false);
    // 鍵盤方向鍵在三項之間循環
    byId['mode'].dispatchEvent({ type: 'keydown', key: 'ArrowLeft', preventDefault() {} });
    assert.strictEqual(SEo.state.mode, 'native');
  }

  // 1c. 實機媒體依 /api/status 的 media_available 動態渲染，沒有的檔案不渲染也不請求
  {
    const none = [undefined, { video: false, pet: false, card: false }, {}];
    for (const m of none) {
      const e = runEnv(false, m);
      for (let i = 0; i < 6; i++) await flush();
      assert.strictEqual(e.dom.byId['native-media'].hidden, true, 'no media must hide the whole block');
      assert.strictEqual(e.dom.byId['native-media'].children.length, 0);
      assert.strictEqual(e.fetched.some(u => u.includes('/assets/media')), false);
      assert.strictEqual(e.consoleErrors.length, 0);
    }
    const all = runEnv(false, { video: true, pet: true, card: true });
    for (let i = 0; i < 6; i++) await flush();
    const box = all.dom.byId['native-media'];
    assert.strictEqual(box.hidden, false);
    assert.strictEqual(box.children.length, 3);
    const vid = box.children[0].children[0];
    assert.strictEqual(vid.tagName, 'VIDEO');
    assert.strictEqual(vid.controls, true);
    assert.strictEqual(vid.preload, 'metadata');
    assert.strictEqual(vid.getAttribute('playsinline'), '');
    assert.strictEqual(vid.poster, '/assets/media/native-pet.png');
    assert.strictEqual(vid.children[0].tagName, 'SOURCE');
    assert.strictEqual(vid.children[0].src, '/assets/media/native-plugin.mp4');
    assert.strictEqual(vid.children[0].type, 'video/mp4');
    const imgs = box.children.slice(1).map(f => f.children[0]);
    assert.deepStrictEqual(imgs.map(i => i.tagName), ['IMG', 'IMG']);
    assert.deepStrictEqual(imgs.map(i => i.src), ['/assets/media/native-pet.png', '/assets/media/native-card.png']);
    assert.ok(imgs.every(i => i.alt.length > 6), 'screenshots need explicit alt');
    // 只有部分存在就只顯示有的；沒有截圖時影片不帶 poster
    const part = runEnv(false, { video: true, card: true });
    for (let i = 0; i < 6; i++) await flush();
    const pb = part.dom.byId['native-media'];
    assert.strictEqual(pb.children.length, 2);
    assert.strictEqual(pb.children[0].children[0].poster, undefined, 'no pet screenshot means no poster');
    assert.strictEqual(pb.children[1].children[0].src, '/assets/media/native-card.png');
    // 實際載入失敗（檔案在狀態查詢後被移走）時拿掉該圖卡，全拿掉就收起整塊
    const gone = runEnv(false, { card: true });
    for (let i = 0; i < 6; i++) await flush();
    const gb = gone.dom.byId['native-media'];
    assert.strictEqual(gb.hidden, false);
    gb.children[0].children[0].dispatchEvent({ type: 'error' });
    assert.strictEqual(gb.children.length, 0);
    assert.strictEqual(gb.hidden, true);
  }

  // 1d. 安裝區：分頁預選與切換、複製回饋、直接下載只在 releases_available 有檔案時渲染
  {
    const release = (extra) => Object.assign({ available: true, version: 'v1.2.3', checksums: true, platforms: {
      darwin_arm64: { filename: 'sideeye-darwin-arm64.tar.gz', size_bytes: 9500000 },
      windows_amd64: { filename: 'sideeye-windows-amd64.zip', size_bytes: 2048 }
    } }, extra);
    for (const r of [undefined, null, {}, { available: false, checksums: true, platforms: {} }, { available: true, platforms: {} }]) {
      const e = runEnv(false, undefined, r);
      for (let i = 0; i < 6; i++) await flush();
      assert.strictEqual(e.dom.byId['install-files'].hidden, true, 'no archives must hide the download block');
      assert.strictEqual(e.dom.byId['install-files'].children.length, 0);
      assert.strictEqual(e.consoleErrors.length, 0);
    }
    // 靜態備份模式不呼叫 status，也就不會出現下載區或任何 /releases 請求
    const stat = runEnv(true, undefined, release());
    for (let i = 0; i < 6; i++) await flush();
    assert.strictEqual(stat.dom.byId['install-files'].hidden, true);
    assert.strictEqual(stat.fetched.some(u => u.includes('/releases')), false);

    const e = runEnv(false, undefined, release());
    for (let i = 0; i < 6; i++) await flush();
    const box = e.dom.byId['install-files'];
    assert.strictEqual(box.hidden, false);
    assert.strictEqual(box.children[0].tagName, 'H3');
    assert.strictEqual(box.children[0].textContent, '直接下載 v1.2.3');
    const links = [];
    const walk = (n) => { n.children.forEach(c => { if (c.tagName === 'A') links.push(c); walk(c); }); };
    walk(box);
    assert.deepStrictEqual(links.map(a => a.href), ['/releases/sideeye-darwin-arm64.tar.gz', '/releases/sideeye-windows-amd64.zip', '/releases/SHA256SUMS']);
    assert.deepStrictEqual(links.slice(0, 2).map(a => a.textContent), ['macOS Apple Silicon', 'Windows x64']);
    const rows = box.children[1].children;
    assert.strictEqual(rows.length, 2, 'only platforms that exist are listed');
    assert.deepStrictEqual(rows.map(li => li.children[2].textContent), ['9.1 MB', '2 KB']);
    assert.strictEqual(e.fetched.some(u => u.includes('/releases/')), false, 'rendering the list must not request any release file');
    // 沒有 SHA256SUMS 就沒有那個連結；沒有版本就不帶版本
    const noSums = runEnv(false, undefined, release({ checksums: false, version: undefined }));
    for (let i = 0; i < 6; i++) await flush();
    const nb = noSums.dom.byId['install-files'];
    assert.strictEqual(nb.children[0].textContent, '直接下載');
    assert.strictEqual(nb.children.length, 2, 'no SHA256SUMS means no checksum link');

    // 預選：Windows 訪客預選 Windows，其餘預選 macOS / Linux；切換分頁換指令並同步 aria-checked
    const unixCmd = 'curl -fsSL https://sideeye.tinyyana.com/install.sh | sh';
    const winCmd = 'irm https://sideeye.tinyyana.com/install.ps1 | iex';
    const mac = runEnv(false, undefined, undefined, { platform: 'MacIntel', userAgent: 'Mozilla/5.0 (Macintosh)' });
    assert.strictEqual(mac.dom.byId['install-cmd'].textContent, unixCmd);
    const win = runEnv(false, undefined, undefined, { userAgentData: { platform: 'Windows' }, userAgent: 'x' });
    assert.strictEqual(win.dom.byId['install-cmd'].textContent, winCmd);
    assert.strictEqual(win.dom.byId['install-cmd-box'].dataset.os, 'win');
    const winTabs = win.dom.byId['install-os'].children;
    assert.deepStrictEqual(winTabs.map(b => b.getAttribute('aria-checked')), ['false', 'true']);
    winTabs[0].click();
    assert.strictEqual(win.dom.byId['install-cmd'].textContent, unixCmd);
    assert.deepStrictEqual(winTabs.map(b => b.getAttribute('aria-checked')), ['true', 'false']);
    win.dom.byId['install-os'].dispatchEvent({ type: 'keydown', key: 'ArrowRight', preventDefault() {} });
    assert.strictEqual(win.dom.byId['install-cmd'].textContent, winCmd, 'ArrowRight moves to the Windows tab');
    win.dom.byId['install-os'].dispatchEvent({ type: 'keydown', key: 'ArrowRight', preventDefault() {} });
    assert.strictEqual(win.dom.byId['install-cmd'].textContent, unixCmd, 'arrow keys wrap around');

    // 複製：成功顯示「已複製」並通知輔助科技，之後復原；失敗保留「複製」並提示手動複製
    const copied = [];
    const ok = runEnv(false, undefined, undefined, { platform: 'Win32', clipboard: { writeText: (t) => { copied.push(t); return Promise.resolve(); } } });
    ok.dom.byId['install-copy'].click();
    for (let i = 0; i < 3; i++) await flush();
    assert.deepStrictEqual(copied, [winCmd]);
    assert.strictEqual(ok.dom.byId['install-copy'].textContent, '已複製');
    assert.strictEqual(ok.dom.byId['install-live'].textContent, '已複製安裝指令');
    ok.dom.byId['install-os'].children[0].click();
    assert.strictEqual(ok.dom.byId['install-copy'].textContent, '複製', 'switching tabs resets the copy feedback');
    assert.strictEqual(ok.dom.byId['install-live'].textContent, '');
    const failing = runEnv(false, undefined, undefined, { clipboard: { writeText: () => Promise.reject(new Error('denied')) } });
    failing.sandbox.document.execCommand = () => false;
    failing.sandbox.document.body = { appendChild() {} };
    const origCreate = failing.sandbox.document.createElement;
    failing.sandbox.document.createElement = (tag) => { const el = origCreate(tag); el.select = () => {}; el.remove = () => {}; return el; };
    failing.dom.byId['install-copy'].click();
    for (let i = 0; i < 3; i++) await flush();
    assert.strictEqual(failing.dom.byId['install-copy'].textContent, '複製');
    assert.ok(failing.dom.byId['install-live'].textContent.includes('手動複製'));
    assert.strictEqual(failing.consoleErrors.length, 0);
  }

  // 2. 純靜態備援模式＋進站開場氣泡＋TUI 整數格 Canvas 尺寸檢查
  const st = runEnv(true);
  for (let i = 0; i < 12; i++) await flush();
  assert.deepStrictEqual(
    st.fetched.slice().sort(),
    ['./assets/characters/default/keshin/model.json', './assets/characters/default/tui.json', './data/static-bundle.json']
  );
  assert.strictEqual(st.fetched.some(u => u.startsWith('/api/')), false, 'static mode must never call /api/*');
  assert.strictEqual(st.loadedImages.length, 26, 'must load all 26 keshin part PNGs');
  assert.ok(st.loadedImages.every(u => u.startsWith('./assets/characters/default/keshin/parts/')), 'all part images must use relative ./assets/ URLs');
  assert.strictEqual(st.dom.byId['pet-bubble'].hidden, false, 'opening presence bubble must appear on boot');
  assert.ok(st.dom.byId['pet-bubble-text'].textContent.includes('右下角'), 'opening greeting should ground presence in bottom-right');
  assert.strictEqual(st.fetched.some(u => u.includes('/assets/media')), false, 'static mode must never request live media');
  assert.strictEqual(st.dom.byId['native-media'].hidden, true);
  assert.strictEqual(st.dom.byId['native-media'].children.length, 0);
  assert.strictEqual(st.sandbox.window.SE.pet.skinKind(), 'parts');
  assert.strictEqual(st.sandbox.window.SE.pet.setSkin('tui'), 'tui');
  const stTuiCanvas = st.dom.byId['pet-tui'].children.find(c => c.tagName === 'CANVAS');
  assert.ok(stTuiCanvas, 'static mode TUI skin must render <canvas>');
  assert.strictEqual(stTuiCanvas.style.getPropertyValue('width'), '196px');
  assert.strictEqual(stTuiCanvas.style.getPropertyValue('height'), '224px');
  assert.strictEqual(st.sandbox.window.SE.pet.setSkin('2d'), 'parts');

  // 3. 自由對話在靜態模式顯示友善說明並引導切換 3 套預錄劇本，絕不呼叫 /api/chat
  st.sandbox.window.SE.setMode('chat');
  assert.strictEqual(st.dom.byId['chat-hint'].hidden, false);
  assert.ok(st.dom.byId['chat-hint'].textContent.includes('離線模式只播預錄示範'));
  assert.strictEqual(st.dom.byId['composer-input'].disabled, true);
  assert.strictEqual(st.dom.byId['composer-send'].disabled, true);
  assert.strictEqual(st.dom.byId['chat-fallback'].hidden, false);
  st.sandbox.window.SE.flow.sendChat('hello');
  st.dom.byId['chat-fallback-btn'].click();
  assert.strictEqual(st.sandbox.window.SE.state.mode, 'task');

  // 4. SideEye 關 -> 套用變更顯示 retro -> 開啟 SideEye 重跑救場
  st.sandbox.window.SE.setObserver(false);
  const taskBtns = st.dom.byId['tasks'].querySelectorAll('button');
  assert.strictEqual(taskBtns.length, 3);
  taskBtns[0].click();
  for (let i = 0; i < 16; i++) await flush();
  assert.strictEqual(st.sandbox.window.SE.pet.mood(), 'calm');
  st.sandbox.window.SE.drawer.open();
  await flush();
  assert.strictEqual(st.dom.byId['trace-content'].hidden, true, 'SideEye off must leave trace empty');
  const decideBtnsOff = st.dom.byId['thread'].querySelectorAll('.decide button');
  decideBtnsOff[0].click(); // 套用變更
  await flush();
  assert.ok(st.dom.byId['thread'].textContent.includes('剛才沒有被注意到的事'), 'SideEye off apply must show retro');
  const rerunBtn = st.dom.byId['thread'].querySelectorAll('button').find(b => b.textContent.includes('開著 SideEye 再跑一次'));
  assert.ok(rerunBtn, 'retro must offer rerun with SideEye button');
  rerunBtn.click();
  for (let i = 0; i < 16; i++) await flush();
  assert.strictEqual(st.sandbox.window.SE.state.observer, true);
  assert.strictEqual(st.sandbox.window.SE.pet.mood(), 'curious');
  assert.strictEqual(st.dom.byId['pet-bubble'].hidden, false);
  assert.strictEqual(st.dom.byId['trace-content'].hidden, false, 'SideEye on must populate observer trace');
  assert.strictEqual(st.dom.byId['trace-debug'].open, false, 'debug <details> must remain collapsed by default');
  const tlText1 = st.dom.byId['trace-timeline'].textContent;
  assert.ok(tlText1.includes('歸屬：主 Agent 決定') && tlText1.includes('待確認'), 'default timeline must show human-readable attribution and pending status');
  assert.ok(!tlText1.includes('[STEP') && !tlText1.includes('Stage') && !tlText1.includes('Layer') && !tlText1.includes('topic_key'), 'default timeline must not leak raw debug terms');

  // 5. Evidence Popover 請主代理補修 -> diff + retro 消解 + 觀察者軌跡更新
  st.sandbox.window.SE.flow.onPetOpen();
  assert.strictEqual(st.dom.byId['evidence'].hidden, false);
  st.dom.byId['evidence-actions'].querySelector('[data-act="remediate"]').click();
  for (let i = 0; i < 16; i++) await flush();
  assert.strictEqual(st.sandbox.window.SE.pet.mood(), 'calm');
  assert.strictEqual(st.sandbox.window.SE.state.signal, null);
  assert.ok(st.dom.byId['thread'].textContent.includes('已補修，審查沒有再提醒'));
  assert.strictEqual(st.dom.byId['trace-content'].hidden, false);
  assert.ok(st.dom.byId['trace-timeline'].textContent.includes('已修正'), 'remediated timeline item must update status to 已修正');
  const decideAfterFix = st.dom.byId['thread'].querySelectorAll('.decide button');
  decideAfterFix[0].click(); // 套用變更（已補修不應再現 retro）
  await flush();
  assert.strictEqual(st.dom.byId['thread'].textContent.includes('剛才沒有被注意到的事'), false, 'remediated task must not trigger retro');

  // 6. 退避 6 -> 10 -> 16 與 knew_this 抑噪
  st.sandbox.window.SE.flow.newSession();
  await flush();
  assert.strictEqual(st.dom.byId['trace-content'].hidden, true, 'newSession must clear drawer trace');

  const sc2 = bundleJSON.scenarios[1];
  st.sandbox.window.SE.flow.runTask(sc2);
  for (let i = 0; i < 16; i++) await flush();
  assert.strictEqual(st.sandbox.window.SE.pet.mood(), 'alert');
  st.sandbox.window.SE.flow.onPetOpen();
  st.dom.byId['evidence-actions'].children.find(b => b.dataset.act === 'dismiss').click();
  await flush();
  assert.strictEqual(st.sandbox.window.SE.flow.staticSnapshot().review_every, 10);

  st.sandbox.window.SE.flow.runTask(sc2);
  for (let i = 0; i < 16; i++) await flush();
  st.sandbox.window.SE.flow.onPetOpen();
  st.dom.byId['evidence-actions'].children.find(b => b.dataset.act === 'dismiss').click();
  await flush();
  assert.strictEqual(st.sandbox.window.SE.flow.staticSnapshot().review_every, 16);
  const activeBackoff = st.dom.byId['trace-backoff'].children.find(s => s.dataset.on === 'true');
  assert.strictEqual(activeBackoff && activeBackoff.textContent, '16');

  // 12 < 16 暫緩審查
  st.sandbox.window.SE.flow.runTask(sc2);
  for (let i = 0; i < 16; i++) await flush();
  assert.strictEqual(st.sandbox.window.SE.state.signal, null, '12 < 16 must defer review under backoff');
  assert.ok(st.dom.byId['trace-verdict'].textContent.includes('退避間隔內，暫緩審查'));

  // 累積 24 >= 16 重新觸發審查
  st.sandbox.window.SE.flow.runTask(sc2);
  for (let i = 0; i < 16; i++) await flush();
  assert.ok(st.sandbox.window.SE.state.signal, 'cumulative 24 >= 16 must trigger review again');

  // 我原本就知道 -> 抑噪
  st.sandbox.window.SE.flow.onPetOpen();
  st.dom.byId['evidence-actions'].children.find(b => b.dataset.act === 'knew_this').click();
  await flush();
  assert.ok(st.dom.byId['trace-timeline'].textContent.includes('原本就知道'), 'knew_this must update timeline item status');
  assert.ok(st.dom.byId['trace-suppressed'].textContent.includes('tls-insecure-skip-verify'));
  st.sandbox.window.SE.flow.runTask(sc2);
  for (let i = 0; i < 16; i++) await flush();
  assert.strictEqual(st.sandbox.window.SE.state.signal, null, 'suppressed topic must stay silent');
  assert.ok(st.dom.byId['trace-verdict'].textContent.includes('已標記知情'));
  assert.ok(!st.dom.byId['trace-timeline'].textContent.includes('tls-insecure-skip-verify'), 'topic_key must remain inside collapsed debug section');

  // 全程零 /api/* 請求、零 console.error
  assert.strictEqual(st.fetched.some(u => u.startsWith('/api/')), false, 'static mode must issue zero /api/* calls');
  assert.strictEqual(st.consoleErrors.length, 0, 'expected zero console errors, got: ' + st.consoleErrors.join('; '));
})().catch(e => { console.error(e); process.exit(1); });
`, string(bundleEnv))

	cmd := exec.CommandContext(ctx, nodeBin, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node static backup DOM test failed: %v\n%s", err, string(out))
	}
}


// 手機寬度下 .pet 外層透明區不攔截點擊（PR #21 的 pointer-events 修正），可互動子元素明確恢復，睡眠時不恢復。
func TestMobilePetPointerEvents(t *testing.T) {
	css := readWeb(t, "styles.css")
	block := regexp.MustCompile(`(?s)@media \(max-width: 640px\)\s*\{(.*?)\n\}`).FindStringSubmatch(css)
	if block == nil {
		t.Fatal("missing @media (max-width: 640px) block")
	}
	for _, want := range []string{
		".pet { pointer-events: none; }",
		".pet-body, .bubble, .popover { pointer-events: auto; }",
		`[data-sleeping="true"] .pet-body, [data-sleeping="true"] .bubble, [data-sleeping="true"] .popover { pointer-events: none; }`,
	} {
		if !strings.Contains(block[1], want) {
			t.Errorf("mobile block missing %q", want)
		}
	}
}
