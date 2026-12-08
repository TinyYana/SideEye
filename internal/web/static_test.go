package web

import (
	"context"
	"fmt"
	"io/fs"
	"os/exec"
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
	for _, label := range []string{"體驗任務", "自由對話", "SideEye", "毒舌", "冷面", "導師", "2D 動態", "TUI 字符", "觀察者紀錄", "本次判定軌跡", "本機原生 Go 桌寵", "請主代理補修", "我原本就知道", "這是誤報", "略過", "發生什麼", "為什麼重要", "怎麼查證"} {
		if !strings.Contains(html, label) {
			t.Errorf("index.html missing control %q", label)
		}
	}
	if !strings.Contains(html, `id="pet-tui"`) {
		t.Errorf("index.html missing #pet-tui container")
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

func TestTUISpriteAndNoVectorFacesOrBlob(t *testing.T) {
	sprite := readWeb(t, "sprite.js")
	skins := readWeb(t, "skins.js")
	petJS := readWeb(t, "pet.js")
	drawer := readWeb(t, "drawer.js")

	for name, src := range map[string]string{
		"sprite.js": sprite, "skins.js": skins, "pet.js": petJS, "drawer.js": drawer,
	} {
		for _, forbidden := range []string{"FACES", "createVector", "createBlock", "方塊精靈"} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s contains removed legacy symbol/copy %q", name, forbidden)
			}
		}
	}
	for _, want := range []string{"'▀'", "'▄'", "'█'", "background-color", "parseHalfBlocks"} {
		if !strings.Contains(sprite, want) {
			t.Errorf("sprite.js missing %q", want)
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
	themes := map[string]string{
		"light": css[:darkSplit],
		"dark":  css[darkSplit:],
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
  getBoundingClientRect() { return { left: 100, top: 500, width: 140, height: 140 }; }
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
      setTransform() {},
      clearRect() { ops.push({ op: 'clearRect' }); },
      translate() {},
      scale() {},
      beginPath() { ops.push({ op: 'beginPath' }); },
      arc(x, y, r) { ops.push({ op: 'arc', x, y, r }); },
      fill() { ops.push({ op: 'fill', style: this.fillStyle }); },
      stroke() { ops.push({ op: 'stroke', style: this.strokeStyle, lw: this.lineWidth }); },
      moveTo() { throw new Error('orb fallback must not draw vector moveTo'); },
      lineTo() { throw new Error('orb fallback must not draw vector lineTo'); },
      fillRect() { throw new Error('orb fallback must not draw fillRect'); },
      drawImage() { throw new Error('orb fallback must not drawImage'); }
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
const tabs = new El('div');
const tabTrace = reg('button', 'tab-trace');
tabTrace.setAttribute('role', 'tab'); tabTrace.setAttribute('aria-selected', 'true');
const tabNative = reg('button', 'tab-native');
tabNative.setAttribute('role', 'tab'); tabNative.setAttribute('aria-selected', 'false'); tabNative.setAttribute('tabindex', '-1');
const logClose = reg('button', 'log-close');
tabs.appendChild(tabTrace); tabs.appendChild(tabNative);
drawer.appendChild(tabs); drawer.appendChild(logClose);
const panelTrace = reg('section', 'panel-trace');
const panelNative = reg('section', 'panel-native'); panelNative.hidden = true;
drawer.appendChild(panelTrace); drawer.appendChild(panelNative);
reg('p', 'trace-empty');
reg('div', 'trace-content').hidden = true;
reg('dl', 'trace-verdict');
reg('ul', 'trace-evidence');
reg('div', 'trace-backoff');
reg('p', 'trace-suppressed');
reg('ol', 'trace-audit');
reg('p', 'native-skin');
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

  // 2. 恢復 tui.json 並切換為 TUI 字符：逐格嚴格對照 tuiJSON 驗證 ▀ / ▄ / █ 與非空 fg/bg 色票
  failAssets = false;
  await SE.pet.loadManifest(fullManifest);
  const kind = SE.pet.setSkin('tui');
  assert.strictEqual(kind, 'tui');
  assert.strictEqual(petCanvas.hidden, true);
  assert.strictEqual(petTui.hidden, false);
  if (rafCb) rafCb((nowMs = 1048));
  const txt = petTui.textContent;
  assert.ok(txt.includes('▀') && txt.includes('▄') && txt.includes('█'), 'TUI DOM must contain all three half-block glyphs ▀/▄/█');
  const cells = [];
  (function walk(n) { if (n.className === 'tui-cell') cells.push(n); n.children.forEach(walk); })(petTui);
  assert.strictEqual(cells.length, 28 * 16);
  const snapCells = () => cells.map(c => c.textContent + '|' + c.style.getPropertyValue('color') + '|' + c.style.getPropertyValue('background-color')).join(';');
  const idleGrid = tuiJSON.poses.idle_open;
  let dualColorCount = 0;
  for (let r = 0; r < 16; r++) {
    for (let x = 0; x < 28; x++) {
      const cell = cells[r * 28 + x];
      const top = idleGrid[2 * r][x];
      const bot = idleGrid[2 * r + 1][x];
      const fg = cell.style.getPropertyValue('color');
      const bg = cell.style.getPropertyValue('background-color');
      if (!top && !bot) {
        assert.strictEqual(cell.textContent, ' ');
        assert.strictEqual(fg, '');
        assert.strictEqual(bg, '');
      } else if (top && top === bot) {
        assert.strictEqual(cell.textContent, '█');
        assert.strictEqual(fg, top);
        assert.strictEqual(bg, '');
      } else if (top && !bot) {
        assert.strictEqual(cell.textContent, '▀');
        assert.strictEqual(fg, top);
        assert.strictEqual(bg, '');
      } else if (!top && bot) {
        assert.strictEqual(cell.textContent, '▄');
        assert.strictEqual(fg, bot);
        assert.strictEqual(bg, '');
      } else {
        dualColorCount++;
        assert.strictEqual(cell.textContent, '▀');
        assert.strictEqual(fg, top);
        assert.strictEqual(bg, bot, 'dual-pixel cell must write exact non-empty bg color');
      }
    }
  }
  assert.ok(dualColorCount > 100, 'expected >100 dual-pixel cells with both fg and bg, got ' + dualColorCount);

  // 驗證 calm 說話會切到 talk_open，而 curious / alert 提醒期間說話與眨眼皆不切回笑嘴
  const calmSnap = snapCells();
  SE.pet.say('這是測試句子');
  if (rafCb) rafCb((nowMs = 1200)); // floor(1200/160)=7 -> st.mouth = 1
  const calmTalkSnap = snapCells();
  assert.notStrictEqual(calmSnap, calmTalkSnap, 'calm talk should animate mouth to talk_open');
  SE.pet.hideBubble();

  const regionSnap = (r0, r1, c0, c1) => {
    const out = [];
    for (let r = r0; r <= r1; r++) {
      for (let c = c0; c <= c1; c++) {
        const el = cells[r * 28 + c];
        out.push(el.textContent + '|' + el.style.getPropertyValue('color') + '|' + el.style.getPropertyValue('background-color'));
      }
    }
    return out.join(';');
  };

  for (const seriousMood of ['curious', 'alert']) {
    SE.pet.setMood(seriousMood);
    if (rafCb) rafCb((nowMs += 100));
    const quietSnap = snapCells();
    const openEyeSnap = regionSnap(8, 8, 8, 11);
    const seriousMouthSnap = regionSnap(9, 10, 12, 15);
    assert.notStrictEqual(calmSnap, quietSnap, seriousMood + ' pose must differ from calm');
    SE.pet.say('這個測試被跳過了');
    let sawBlink = false;
    // 推進超過 8 秒（大於 blink 最大間隔 7 秒）確保一定觸發 active 眨眼
    for (let step = 0; step < 170; step++) {
      nowMs += 50;
      if (rafCb) rafCb(nowMs);
      assert.strictEqual(regionSnap(9, 10, 12, 15), seriousMouthSnap, seriousMood + ' mouth must stay serious across speech and blink');
      if (regionSnap(8, 8, 8, 11) !== openEyeSnap) {
        sawBlink = true;
        if (seriousMood === 'alert') {
          const badgeCell = cells[1 * 28 + 25];
          assert.strictEqual(badgeCell.textContent, '▄');
          assert.strictEqual(badgeCell.style.getPropertyValue('color'), '#e54d2e', 'alert blink must keep ! badge');
        }
      }
    }
    assert.ok(sawBlink, seriousMood + ' should blink naturally while keeping serious mouth');
    SE.pet.hideBubble();
  }

  // 3. 觀察者抽屜 Tab / Shift+Tab focus trap、Esc 復原與 reset() 丟棄舊會話遲到回應
  let session = 's1', gen = 0, tok = 'tok-s1';
  SE.drawer.init({ getSession: () => session, getToken: () => tok, getSessionGen: () => gen });
  logOpen.focus();
  SE.drawer.open();
  assert.strictEqual(drawer.dataset.open, 'true');
  assert.strictEqual(drawer.inert, false);
  assert.strictEqual(doc.activeElement, tabTrace);
  assert.strictEqual(pendingLogResolvers.length, 1);

  // Shift+Tab from first focusable wraps to logClose
  let prev1 = false;
  dispatchDoc({ type: 'keydown', key: 'Tab', shiftKey: true, preventDefault() { prev1 = true; } });
  assert.strictEqual(prev1, true);
  assert.strictEqual(doc.activeElement, logClose);

  // Tab from last focusable wraps to tabTrace
  let prev2 = false;
  dispatchDoc({ type: 'keydown', key: 'Tab', shiftKey: false, preventDefault() { prev2 = true; } });
  assert.strictEqual(prev2, true);
  assert.strictEqual(doc.activeElement, tabTrace);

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
	// 像素格點陣圖（.tui-grid）採純整數 8px/6px 避免 Retina DSF 2 細縫；其餘排版字級維持 12/14/16/24 規範。
	typographicCSS := regexp.MustCompile(`\.tui-grid\s*\{[^}]*\}`).ReplaceAllString(css, "")
	sizes := map[string]bool{}
	for _, m := range regexp.MustCompile(`font(?:-size)?:[^;{}]*?(\d+)px`).FindAllStringSubmatch(typographicCSS, -1) {
		sizes[m[1]] = true
	}
	allowed := map[string]bool{"12": true, "14": true, "16": true, "24": true}
	for s := range sizes {
		if !allowed[s] {
			t.Errorf("font size %spx is outside the 12/14/16/24 scale", s)
		}
	}
	if strings.Contains(css, "tui-stage") || regexp.MustCompile(`\.tui-[^{]*\{[^}]*transform:\s*scale`).MatchString(css) {
		t.Errorf("TUI grid must use pure integer pixel sizes without fractional transform: scale()")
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
