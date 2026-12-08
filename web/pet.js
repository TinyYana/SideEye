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

  var st = { mood: 'calm', reaction: null, sleeping: false, blink: false, breath: 0, bounce: 0, mouth: 0, lookX: 0, lookY: 0, dt: 0.016 };
  var target = { x: 0, y: 0 };
  var timers = { blinkAt: 0, blinkUntil: 0, bounceStart: -1, talkUntil: 0, hide: 0, react: 0 };
  var last = 0, raf = 0, dirty = true;
  var dragging = false, suppressClick = false;

  function reduce() { return motionMq.matches; }
  function now() { return performance.now(); }

  function layout() {
    var narrow = narrowMq.matches;
    dpr = Math.min(window.devicePixelRatio || 1, 3);
    if (skin && skin.kind === 'tui') {
      if (canvas) canvas.hidden = true;
      if (tuiEl) {
        tuiEl.hidden = false;
        skin.mount(tuiEl, narrow);
      }
      dirty = true;
      return;
    }
    if (tuiEl) tuiEl.hidden = true;
    if (canvas) {
      canvas.hidden = false;
      size = narrow ? 128 : 224;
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
    return skins.parts || skins.frames || skins.orb;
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
      if (tuiEl) skin.draw(tuiEl, st, narrowMq.matches);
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
    timers.talkUntil = 0;
    if (!bubble) return;
    bubble.hidden = true;
    bubbleText.textContent = '';
  }

  function say(text, opts) {
    if (st.sleeping || !bubble) return;
    opts = opts || {};
    clearTimeout(timers.hide);
    bubbleText.textContent = text;
    bubble.hidden = !text || !popover.hidden;
    var talk = Math.max(800, Math.min(2400, text.length * 80));
    timers.talkUntil = now() + talk;
    if (!opts.sticky) timers.hide = setTimeout(hideBubble, opts.ms || 4000);
    dirty = true; schedule();
  }

  function setSleeping(on) {
    st.sleeping = !!on;
    if (on) {
      clearTimeout(timers.hide);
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
    if (!root) return skinKey;
    skin = pickSkin();
    layout();
    schedule();
    return skin.kind;
  }

  function wireDrag() {
    // 嚴格鎖定 bottom: 0，只允許沿螢幕底邊水平滑動（完全忽略 Y 軸位移）
    var sx = 0, startRight = 28, moved = false;
    function clampRight(val, w) {
      var maxRight = Math.max(8, window.innerWidth - w - 8);
      return Math.max(8, Math.min(maxRight, Math.round(val)));
    }
    body.addEventListener('pointerdown', function (e) {
      if (e.button !== 0) return;
      var r = root.getBoundingClientRect();
      sx = e.clientX;
      startRight = Math.max(8, window.innerWidth - r.right);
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
      root.style.setProperty('right', clampRight(startRight - dx, w) + 'px');
      root.style.setProperty('bottom', '0px');
      schedule();
    });
    function end() { if (dragging && moved) suppressClick = true; dragging = false; setTimeout(function () { suppressClick = false; }, 0); }
    body.addEventListener('pointerup', end);
    body.addEventListener('pointercancel', end);
    window.addEventListener('resize', function () {
      if (root.style.getPropertyValue('right')) {
        var r = root.getBoundingClientRect();
        var curRight = parseFloat(root.style.getPropertyValue('right'));
        var w = root.offsetWidth || r.width || 196;
        if (!isNaN(curRight)) root.style.setProperty('right', clampRight(curRight, w) + 'px');
      }
      if (skin && skin.kind === 'tui') layout();
    });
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
    bubbleText.addEventListener('click', function () { onOpen('bubble'); });
    document.addEventListener('pointermove', onPointerMove, { passive: true });
    document.addEventListener('visibilitychange', function () { if (!document.hidden) { last = 0; schedule(); } });
    narrowMq.addEventListener('change', layout);
    motionMq.addEventListener('change', function () { dirty = true; schedule(); });
    wireDrag();
    schedule();
    return loadManifest(opts.manifest);
  }

  SE.pet = {
    init: init, loadManifest: loadManifest, setSkin: setSkin, setMood: setMood, react: react, say: say, hideBubble: hideBubble,
    setSleeping: setSleeping, openPopover: openPopover, closePopover: closePopover,
    mood: function () { return st.mood; },
    skinKind: function () { return skin ? skin.kind : 'orb'; }
  };
})();
