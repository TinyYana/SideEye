/* 右下角浮動桌寵：無框、可拖曳、視線跟隨，呼吸、眨眼與狀態微彈
   皮膚由 skins.js 與 sprite.js 提供，兩種外觀共用同一套狀態與氣泡 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});

  var RANK = { calm: 0, side_eye: 1, curious: 2, alert: 3 };
  var root, body, canvas, ctx, tuiEl, bubble, bubbleText, popover;
  var narrowMq = window.matchMedia('(max-width: 640px)');
  var motionMq = window.matchMedia('(prefers-reduced-motion: reduce)');
  var onOpen = function () {};
  var skins = {};
  var skinKey = '2d';
  var skin = null;
  var dpr = 1, size = 224;
  var SIZES = { wide: [168, 224, 280], narrow: [104, 128, 140] }; // 精巧、標準、放大
  var LEVEL = { compact: 0, standard: 1, large: 2 };
  var scaleKey = 'standard', dock = 'right', previewTimer = 0;
  var bubbleCorner = null; // 開場氣泡原文：切換停靠側時改寫成當前那一側

  var st = { mood: 'calm', reaction: null, sleeping: false, blink: false, breath: 0, bounce: 0, mouth: 0, lookX: 0, lookY: 0, dt: 0.016 };
  var target = { x: 0, y: 0 };
  var timers = { blinkAt: 0, blinkUntil: 0, bounceStart: -1, talkUntil: 0, hide: 0, fade: 0, react: 0 };
  var last = 0, raf = 0, dirty = true;
  var dragging = false, suppressClick = false;

  function reduce() { return motionMq.matches; }
  function now() { return performance.now(); }

  function rootData(key, value) {
    var d = document.documentElement;
    if (!d || !d.dataset) return;
    if (value) d.dataset[key] = value; else delete d.dataset[key];
  }
  // 桌寵實際佔的寬高交給樣式表，輸入列與內容區才知道要讓出多少空間
  function footprint(w, h) {
    var d = document.documentElement;
    if (!d || !d.style) return;
    d.style.setProperty('--pet-w', w + 'px');
    d.style.setProperty('--pet-h', h + 'px');
  }

  function layout() {
    var narrow = narrowMq.matches;
    var lvl = LEVEL[scaleKey];
    dpr = Math.min(window.devicePixelRatio || 1, 3);
    if (skin && skin.kind === 'tui') {
      if (canvas) canvas.hidden = true;
      if (tuiEl) {
        tuiEl.hidden = false;
        skin.mount(tuiEl, narrow, lvl);
        var tm = skin.metrics(narrow, lvl);
        footprint(tm.w + (narrow ? 6 : 8), tm.h + 16);
      }
      dirty = true;
      return;
    }
    if (tuiEl) tuiEl.hidden = true;
    if (canvas) {
      canvas.hidden = false;
      size = (narrow ? SIZES.narrow : SIZES.wide)[lvl];
      footprint(size, size);
      var m = skin.metrics(size);
      canvas.width = Math.round(m.w * dpr);
      canvas.height = Math.round(m.h * dpr);
      canvas.style.setProperty('width', m.w + 'px');
      canvas.style.setProperty('height', m.h + 'px');
      ctx = canvas.getContext('2d');
      ctx.imageSmoothingEnabled = true;
    }
    dirty = true;
  }

  function pickSkin() {
    if (skinKey === 'tui') return skins.tui || skins.orb;
    return skins.custom || skins.parts || skins.frames || skins.orb;
  }

  function schedule() {
    if (raf || document.hidden) return;
    raf = requestAnimationFrame(tick);
  }

  function animating(t) {
    return dragging || timers.bounceStart >= 0 || t < timers.talkUntil || t < timers.blinkUntil || Math.abs(st.lookX) > 0.01 || Math.abs(st.lookY) > 0.01 || dirty;
  }

  function tick(t) {
    raf = 0;
    var dtMs = last ? t - last : 16;
    var busy = animating(t);
    if (!busy && dtMs < 66) { schedule(); return; } // 待機約 15 FPS
    last = t;
    st.dt = Math.min(dtMs, 100) / 1000;
    var calmMotion = !reduce();

    st.breath = calmMotion && !st.sleeping ? (Math.sin((t / 3600) * Math.PI * 2) + 1) / 2 : 0;
    if (!timers.blinkAt) timers.blinkAt = t + 3000 + Math.random() * 4000;
    if (!st.sleeping && t >= timers.blinkAt) { timers.blinkUntil = t + 120; timers.blinkAt = t + 3000 + Math.random() * 4000; }
    st.blink = t < timers.blinkUntil;

    if (timers.bounceStart >= 0) {
      var p = (t - timers.bounceStart) / 350;
      if (p >= 1) { timers.bounceStart = -1; st.bounce = 0; } else { st.bounce = Math.sin(p * Math.PI); }
    }
    st.mouth = t < timers.talkUntil ? (Math.floor(t / 160) % 2 ? 1 : 0.2) : 0;

    // 視線追隨：指數平滑，時間常數 120 毫秒；減少動態時不追隨
    var tx = calmMotion && !st.sleeping ? target.x : 0, ty = calmMotion && !st.sleeping ? target.y : 0;
    var k = 1 - Math.exp(-st.dt / 0.12);
    st.lookX += (tx - st.lookX) * k;
    st.lookY += (ty - st.lookY) * k;

    if (skin.kind === 'tui') {
      if (tuiEl) skin.draw(tuiEl, st, narrowMq.matches, LEVEL[scaleKey]);
    } else if (ctx) {
      skin.draw(ctx, st, size, dpr);
    }
    dirty = false;
    schedule();
  }

  function onPointerMove(e) {
    if (st.sleeping || reduce()) return;
    var r = body.getBoundingClientRect();
    var dx = e.clientX - (r.left + r.width / 2), dy = e.clientY - (r.top + r.height / 2);
    var d = Math.max(1, Math.hypot(dx, dy));
    var strength = Math.min(1, d / 240);
    target.x = (dx / d) * strength;
    target.y = (dy / d) * strength;
    schedule();
  }

  function setMood(mood) {
    if (!(mood in RANK)) mood = 'calm';
    if (st.sleeping) return;
    var up = RANK[mood] > RANK[st.mood] && RANK[mood] >= RANK.curious;
    st.mood = mood;
    if (root) root.dataset.state = mood;
    if (up && !reduce()) timers.bounceStart = now();
    dirty = true; schedule();
  }

  function react(name, ms) {
    if (st.sleeping || !root) return;
    st.reaction = name;
    clearTimeout(timers.react);
    timers.react = setTimeout(function () { st.reaction = null; dirty = true; schedule(); }, ms || 1600);
    if (!reduce()) timers.bounceStart = now();
    dirty = true; schedule();
  }

  function hideBubble() {
    clearTimeout(timers.hide);
    clearTimeout(timers.fade);
    timers.talkUntil = 0;
    bubbleCorner = null;
    if (!bubble) return;
    delete bubble.dataset.fading;
    delete bubble.dataset.kind;
    delete bubble.dataset.interactive;
    bubble.hidden = true;
    bubbleText.textContent = '';
  }

  // 只換「左下角／右下角」這個詞，其餘文案保持原樣
  function cornerText(text) {
    return text.replace(/[左右]下角/, dock === 'left' ? '左下角' : '右下角');
  }

  function say(text, opts) {
    if (st.sleeping || !bubble) return;
    opts = opts || {};
    clearTimeout(timers.hide);
    clearTimeout(timers.fade);
    var kind = opts.kind || (opts.sticky ? 'alert' : 'greet');
    var interactive = opts.interactive !== undefined ? !!opts.interactive : (kind === 'alert' || kind === 'curious');
    bubbleCorner = opts.corner ? text : null;
    bubble.dataset.kind = kind;
    bubble.dataset.interactive = interactive ? 'true' : 'false';
    delete bubble.dataset.fading;
    bubbleText.textContent = opts.corner ? cornerText(text) : text;
    bubble.hidden = !text || !popover.hidden;
    var talk = Math.max(800, Math.min(2400, text.length * 80));
    timers.talkUntil = now() + talk;
    if (!opts.sticky) {
      var hold = opts.ms || 4000;
      if (!reduce() && hold >= 600) {
        timers.fade = setTimeout(function () { if (bubble && !bubble.hidden) bubble.dataset.fading = 'true'; }, hold - 180);
      }
      timers.hide = setTimeout(hideBubble, hold);
    }
    dirty = true; schedule();
  }

  // 回合結束後的輕量角色點評：不亮警告點、不可點開證據彈窗、有未讀提醒或彈窗開著時讓路
  function murmur(text, opts) {
    if (st.sleeping || !bubble || !text) return false;
    if (popover && !popover.hidden) return false;
    if (RANK[st.mood] >= RANK.curious) return false;
    if (!bubble.hidden && bubble.dataset.interactive === 'true') return false;
    say(text, { kind: 'murmur', interactive: false, ms: (opts && opts.ms) || 4500 });
    return true;
  }

  function setSleeping(on) {
    st.sleeping = !!on;
    if (on) {
      clearTimeout(timers.hide);
      clearTimeout(timers.fade);
      clearTimeout(timers.react);
      timers.bounceStart = -1;
      timers.talkUntil = 0;
      st.reaction = null;
      st.bounce = 0;
      st.mouth = 0;
      st.mood = 'calm';
    }
    if (!root) return;
    root.dataset.sleeping = on ? 'true' : 'false';
    if (on) { hideBubble(); closePopover(); root.dataset.state = 'calm'; }
    if (on) body.setAttribute('tabindex', '-1'); else body.removeAttribute('tabindex');
    dirty = true; schedule();
  }

  function openPopover() {
    if (!root || !popover) return;
    // 半身立繪永遠貼齊視窗底緣 bottom: 0，詳情面板一律往上展開
    root.dataset.flip = 'up';
    popover.hidden = false;
    bubble.hidden = true;
  }
  function closePopover() { if (popover) popover.hidden = true; }

  function setSkin(key) {
    skinKey = key === 'tui' ? 'tui' : '2d';
    if (root) root.dataset.skin = skinKey;
    rootData('theme', skinKey);
    if (!root) return skinKey;
    skin = pickSkin();
    layout();
    schedule();
    return skin.kind;
  }

  function edge() { return dock === 'left' ? 'left' : 'right'; }

  function wireDrag() {
    // 嚴格鎖定 bottom: 0，只允許沿螢幕底邊水平滑動（完全忽略 Y 軸位移）；停靠哪一側就量哪一側的距離
    var sx = 0, startEdge = 28, moved = false;
    function edgeNow() {
      var r = root.getBoundingClientRect();
      return Math.max(8, dock === 'left' ? r.left : window.innerWidth - r.right);
    }
    function clampEdge(val, w) {
      var max = Math.max(8, window.innerWidth - w - 8);
      return Math.max(8, Math.min(max, Math.round(val)));
    }
    body.addEventListener('pointerdown', function (e) {
      if (e.button !== 0) return;
      sx = e.clientX;
      startEdge = edgeNow();
      moved = false;
      dragging = true;
      body.setPointerCapture(e.pointerId);
    });
    body.addEventListener('pointermove', function (e) {
      if (!dragging) return;
      var dx = e.clientX - sx;
      if (!moved && Math.abs(dx) < 4) return;
      moved = true;
      var w = root.offsetWidth || root.getBoundingClientRect().width || 196;
      root.style.setProperty(edge(), clampEdge(startEdge + (dock === 'left' ? dx : -dx), w) + 'px');
      root.style.setProperty('bottom', '0px');
      schedule();
    });
    function end() { if (dragging && moved) suppressClick = true; dragging = false; setTimeout(function () { suppressClick = false; }, 0); }
    body.addEventListener('pointerup', end);
    body.addEventListener('pointercancel', end);
    window.addEventListener('resize', function () {
      var cur = parseFloat(root.style.getPropertyValue(edge()));
      if (!isNaN(cur)) {
        var w = root.offsetWidth || root.getBoundingClientRect().width || 196;
        root.style.setProperty(edge(), clampEdge(cur, w) + 'px');
      }
      if (skin && skin.kind === 'tui') layout();
    });
  }

  // 自訂面板的外觀設定：尺度三檔、貼底停靠左右、訪客自己的圖片
  function setScale(key) {
    scaleKey = key in LEVEL ? key : 'standard';
    rootData('petSize', scaleKey === 'standard' ? '' : scaleKey);
    if (root) { layout(); schedule(); }
  }
  function setDock(side) {
    dock = side === 'left' ? 'left' : 'right';
    rootData('dock', dock === 'left' ? 'left' : '');
    if (!root) return;
    root.dataset.dock = dock;
    // 角色已經換邊，開場氣泡還開著就同步改寫角落，不留下「右下角」的字
    if (bubbleCorner && bubble && !bubble.hidden) bubbleText.textContent = cornerText(bubbleCorner);
    // 換邊後清掉拖曳留下的位置，回到停靠邊的預設距離
    root.style.removeProperty('left');
    root.style.removeProperty('right');
    dirty = true; schedule();
  }
  function setCustomImages(map) {
    skins.custom = map && Object.keys(map).length ? SE.skins.createCustom(map) : null;
    if (root) { skin = pickSkin(); layout(); schedule(); }
    return skin ? skin.kind : 'orb';
  }

  // 試看表情：暫時喚醒桌寵展示一個狀態，結束後回到真實狀態（睡眠、提醒中的 mood）
  var LOOKS = {
    idle: ['calm', '你先寫，我在角落看著', 'greet'],
    think: ['calm', '等等，剛那段我再瞄一眼', 'murmur'],
    side_eye: ['side_eye', '嗯，這步有點像偷吃步', 'murmur'],
    notice: ['curious', '喂，這個改動你最好看一下', 'curious'],
    alert: ['alert', '先別套用，它剛把檢查關了', 'alert']
  };
  function endPreview() {
    previewTimer = 0;
    hideBubble();
    st.reaction = null;
    var obs = !SE.state || SE.state.observer;
    setSleeping(!obs);
    if (obs) setMood(SE.state && SE.state.signal ? SE.state.signal.mood : 'calm');
  }
  function preview(kind) {
    if (!root) return;
    clearTimeout(previewTimer);
    hideBubble();
    if (kind === 'sleep') {
      setSleeping(true);
    } else if (LOOKS[kind]) {
      setSleeping(false);
      st.reaction = null;
      setMood(LOOKS[kind][0]);
      say(LOOKS[kind][1], { kind: LOOKS[kind][2], interactive: false, ms: 4200 });
    } else {
      return;
    }
    previewTimer = setTimeout(endPreview, 4600);
  }

  function loadManifest(manifest) {
    // 優先載入分件模型與 TUI 字符包，缺分件時才下載整張差分圖，載入失敗就退回極簡狀態圓點
    if (!manifest) return Promise.resolve();
    var p2d = SE.skins.loadParts(manifest).then(function (parts) {
      skins.parts = parts || null;
      return parts ? null : SE.skins.loadFrames(manifest);
    }).then(function (frames) {
      skins.frames = frames || null;
    });
    var ptui = SE.skins.loadTUI(manifest).then(function (tui) {
      skins.tui = tui || null;
    });
    return Promise.all([p2d, ptui]).then(function () {
      if (root) { skin = pickSkin(); layout(); schedule(); }
    });
  }

  function init(opts) {
    opts = opts || {};
    root = document.getElementById('pet');
    body = document.getElementById('pet-body');
    canvas = document.getElementById('pet-canvas');
    tuiEl = document.getElementById('pet-tui');
    bubble = document.getElementById('pet-bubble');
    bubbleText = document.getElementById('pet-bubble-text');
    popover = document.getElementById('evidence');
    onOpen = opts.onOpen || onOpen;
    skins.orb = SE.skins.createOrb();
    skin = pickSkin();
    layout();
    root.dataset.skin = skinKey;
    root.hidden = false;
    setSleeping(st.sleeping);
    body.addEventListener('click', function () { if (!suppressClick) onOpen('pet'); });
    bubbleText.addEventListener('click', function () {
      if (bubble && bubble.dataset.interactive === 'false') return;
      onOpen('bubble');
    });
    document.addEventListener('pointermove', onPointerMove, { passive: true });
    document.addEventListener('visibilitychange', function () { if (!document.hidden) { last = 0; schedule(); } });
    narrowMq.addEventListener('change', layout);
    motionMq.addEventListener('change', function () { dirty = true; schedule(); });
    wireDrag();
    schedule();
    return loadManifest(opts.manifest);
  }

  SE.pet = {
    init: init, loadManifest: loadManifest, setSkin: setSkin, setMood: setMood, react: react, say: say, murmur: murmur, hideBubble: hideBubble,
    setSleeping: setSleeping, openPopover: openPopover, closePopover: closePopover,
    setScale: setScale, setDock: setDock, setCustomImages: setCustomImages, preview: preview,
    mood: function () { return st.mood; },
    skinKind: function () { return skin ? skin.kind : 'orb'; }
  };
})();
