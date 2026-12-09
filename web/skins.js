/* 角色皮膚，每個皮膚都實作同一個介面：
     skin.kind                'parts' | 'frames' | 'tui' | 'orb'
     skin.metrics(size)       回傳 { w, h }，單位為 CSS 像素
     skin.draw(target, st, size, dpr)   依狀態 st 繪製；st 的欄位見 pet.js
   皮膚只決定怎麼畫，mood、氣泡與動效節奏由 pet.js 共用 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});

  var BASE = 464;
  var ORB_STATUS = {
    calm: { color: '#b0b4ba', dot: 32, ring: 4, alpha: 0.35 },
    side_eye: { color: '#00a2c7', dot: 40, ring: 6, alpha: 0.85 },
    curious: { color: '#ffc53d', dot: 52, ring: 8, alpha: 1 },
    alert: { color: '#e54d2e', dot: 64, ring: 10, alpha: 1 }
  };

  // 極端無圖邊界下的極簡深色 Radix 狀態圓點（只含深色圓底、狀態環與中心色點，絕不繪製五官或人形輪廓）
  function createOrb() {
    return {
      kind: 'orb',
      metrics: function (size) { return { w: size, h: size }; },
      draw: function (ctx, st, size, dpr) {
        var s = (size * dpr) / 512;
        var spec = ORB_STATUS[st.mood] || ORB_STATUS.calm;
        var baseAlpha = st.sleeping ? 0.75 : 1;
        var ringAlpha = st.sleeping ? 0.35 : spec.alpha;
        var dotAlpha = st.sleeping ? 0.45 : 1;
        var dotD = spec.dot + (st.sleeping ? 0 : (st.mouth || 0) * 12);

        ctx.setTransform(1, 0, 0, 1, 0, 0);
        ctx.clearRect(0, 0, size * dpr, size * dpr);
        ctx.setTransform(s, 0, 0, s, 0, 0);
        ctx.translate(256, BASE);
        ctx.scale(1, 1 + 0.015 * (st.breath || 0));
        ctx.translate(-256, -BASE - (st.bounce || 0) * 28);

        ctx.globalAlpha = baseAlpha;
        ctx.fillStyle = '#161a22';
        ctx.strokeStyle = '#646f83';
        ctx.lineWidth = 6;
        ctx.beginPath();
        ctx.arc(256, 256, 128, 0, Math.PI * 2);
        ctx.fill();
        ctx.stroke();

        ctx.globalAlpha = ringAlpha;
        ctx.strokeStyle = spec.color;
        ctx.lineWidth = spec.ring;
        ctx.beginPath();
        ctx.arc(256, 256, 128, 0, Math.PI * 2);
        ctx.stroke();

        ctx.globalAlpha = dotAlpha;
        ctx.fillStyle = spec.color;
        ctx.beginPath();
        ctx.arc(256, 256, dotD / 2, 0, Math.PI * 2);
        ctx.fill();

        ctx.globalAlpha = 1;
        ctx.setTransform(1, 0, 0, 1, 0, 0);
      }
    };
  }

  function loadImage(url) {
    return new Promise(function (resolve, reject) {
      var img = new Image();
      img.onload = function () { resolve(img); };
      img.onerror = function () { reject(new Error('image')); };
      img.src = url;
    });
  }

  // 6 張差分 PNG：mood 之間 crossfade 120 毫秒，呼吸、彈跳與視線用整張圖位移與縮放
  function loadFrames(manifest) {
    var names = ['calm', 'curious', 'side_eye', 'alert', 'blink', 'sleep'];
    if (!manifest || manifest.skin !== 'png' || !manifest.frames) return Promise.resolve(null);
    return Promise.all(names.map(function (n) { return manifest.frames[n] ? loadImage(manifest.frames[n]) : Promise.reject(new Error('frame')); }))
      .then(function (imgs) {
        var map = {}; names.forEach(function (n, i) { map[n] = imgs[i]; });
        var prev = null, curName = null, fade = 1;
        return {
          kind: 'frames',
          metrics: function (size) { return { w: size, h: size }; },
          draw: function (ctx, st, size, dpr) {
            var name = st.sleeping ? 'sleep' : st.blink ? 'blink' : (map[st.mood] ? st.mood : 'calm');
            if (st.reaction === 'smug') name = map.smug ? 'smug' : 'calm';
            if (name === 'alert') name = 'curious';
            if (name !== curName) { prev = curName; curName = name; fade = prev ? 0 : 1; }
            fade = Math.min(1, fade + (st.dt || 0.016) / 0.12);
            var b = st.bounce || 0;
            var s = (size * dpr) / 512;
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.clearRect(0, 0, size * dpr, size * dpr);
            ctx.setTransform(s, 0, 0, s, 0, 0);
            ctx.translate(256 + (st.lookX || 0) * 6, 512);
            ctx.scale(1 - 0.015 * b, 1 + 0.015 * (st.breath || 0) + 0.04 * b);
            ctx.translate(-256, -512);
            if (prev && fade < 1) { ctx.globalAlpha = 1 - fade; ctx.drawImage(map[prev], 0, 0, 512, 512); }
            ctx.globalAlpha = prev && fade < 1 ? fade : 1;
            ctx.drawImage(map[curName], 0, 0, 512, 512);
            ctx.globalAlpha = 1;
            ctx.setTransform(1, 0, 0, 1, 0, 0);
          }
        };
      }).catch(function () { return null; });
  }

  // 分件模型：對齊角色包 keshin/model.json 第 1 版（size、layers、base、expressions、motion）
  // 頭、臉底色、前後髮是互相遮擋的緊密裁切層，一律先在 512 畫布合成再整張變形，不做獨立位移
  var MOOD_EXPR = { calm: 'idle', curious: 'curious', side_eye: 'side_eye', alert: 'curious' };
  // 嚴重提醒與冷眼時說話用小圓嘴，避免張大嘴像開心大笑
  var SERIOUS = { side_eye: 1, alert: 1 };
  function safeSrc(v) { return typeof v === 'string' && /^[A-Za-z0-9_.-]+\.png$/.test(v); }
  function loadParts(manifest) {
    if (!manifest || !manifest.model) return Promise.resolve(null);
    var base = manifest.model.replace(/[^/]*$/, '');
    return fetch(manifest.model).then(function (r) { return r.ok ? r.json() : null; }).then(function (model) {
      if (!model || model.schema !== 1 || !Array.isArray(model.layers) || !model.layers.length || model.layers.length > 64) return null;
      if (!model.expressions || !Array.isArray(model.base)) return null;
      var layers = {};
      return Promise.all(model.layers.map(function (l) {
        if (!l || typeof l.id !== 'string' || !safeSrc(l.src)) return Promise.reject(new Error('layer'));
        return loadImage(base + 'parts/' + l.src).then(function (img) { layers[l.id] = { img: img, x: +l.x || 0, y: +l.y || 0 }; });
      })).then(function () {
        var need = model.base.concat(['mouth_closed', 'mouth_curious']);
        for (var i = 0; i < need.length; i++) if (!layers[need[i]]) return null;
        var motion = model.motion || {};
        var breath = (motion.breath && +motion.breath.scale_y) || 0.015;
        var look = (motion.look && motion.look.max_px) || [5, 3];
        var pivot = motion.pivot || [256, 512];
        var comp = document.createElement('canvas'); comp.width = comp.height = 512;
        var eye = document.createElement('canvas'); eye.width = eye.height = 512;
        var cc = comp.getContext('2d'), ec = eye.getContext('2d');
        function put(c, id, dx, dy) { var l = layers[id]; if (l) c.drawImage(l.img, l.x + (dx || 0), l.y + (dy || 0)); }
        function drawEye(spec, lx, ly) {
          if (!spec) return;
          if (spec.white) {
            ec.clearRect(0, 0, 512, 512);
            ec.globalCompositeOperation = 'source-over'; put(ec, spec.white);
            // 虹膜只留在眼白範圍內
            ec.globalCompositeOperation = 'source-atop';
            var off = spec.offset || [0, 0];
            put(ec, spec.iris, (+off[0] || 0) + lx, (+off[1] || 0) + ly);
            ec.globalCompositeOperation = 'source-over';
            cc.drawImage(eye, 0, 0);
          }
          if (spec.lid) put(cc, spec.lid);
        }
        function exprName(st) {
          if (st.sleeping || st.blink) return 'blink';
          if (st.reaction === 'smug') return 'smug';
          return MOOD_EXPR[st.mood] || 'idle';
        }
        return {
          kind: 'parts',
          metrics: function (size) { return { w: size, h: size }; },
          draw: function (ctx, st, size, dpr) {
            var name = exprName(st);
            var ex = model.expressions[name] || model.expressions.curious || model.expressions.side_eye || model.expressions.idle;
            if (!ex) return;
            cc.clearRect(0, 0, 512, 512);
            model.base.forEach(function (id) { put(cc, id); });
            var lx = (st.lookX || 0) * (+look[0] || 5), ly = (st.lookY || 0) * (+look[1] || 3);
            drawEye(ex.eyes && ex.eyes.left, lx, ly);
            drawEye(ex.eyes && ex.eyes.right, lx, ly);
            var baseMouth = st.mood === 'alert' ? (layers.mouth_side_eye ? 'mouth_side_eye' : 'mouth_closed') : ex.mouth;
            var mouth = baseMouth;
            if (st.mouth > 0 && name !== 'blink') {
              var talkOpen = (motion.talk && motion.talk.open && layers[motion.talk.open]) ? motion.talk.open : (layers.mouth_open ? 'mouth_open' : 'mouth_curious');
              var open = SERIOUS[st.mood] ? 'mouth_curious' : talkOpen;
              mouth = st.mouth > 0.5 ? open : baseMouth;
            }
            put(cc, mouth);
            var b = st.bounce || 0;
            var s = (size * dpr) / 512;
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.clearRect(0, 0, size * dpr, size * dpr);
            ctx.globalAlpha = st.sleeping ? 0.8 : 1;
            ctx.imageSmoothingQuality = 'high';
            // 整張合成圖沿底緣樞紐一起呼吸與微幅彈跳，底部平切緊貼 bottom: 0 不懸空
            ctx.setTransform(s, 0, 0, s, 0, 0);
            ctx.translate(+pivot[0] + (st.lookX || 0) * 3, +pivot[1]);
            ctx.scale(1 - 0.015 * b, 1 + breath * (st.breath || 0) + 0.04 * b);
            ctx.translate(-pivot[0], -pivot[1]);
            ctx.drawImage(comp, 0, 0);
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.globalAlpha = 1;
          }
        };
      });
    }).catch(function () { return null; });
  }

  // 訪客自己的圖片：map 是 表情 key → 已解碼的 Image，缺的表情退回待機圖或任何一張
  // 嚴重提醒維持 curious 那張，不被說話閃幀蓋掉
  function createCustom(map) {
    var any = null;
    Object.keys(map).forEach(function (k) { any = any || map[k]; });
    function pick(st) {
      var key = 'idle_open';
      if (st.sleeping || st.blink) key = 'idle_blink';
      else if (st.reaction === 'smug') key = 'smug';
      else if (st.mood === 'side_eye') key = 'side_eye';
      else if (st.mood === 'curious' || st.mood === 'alert') key = 'curious';
      else if (st.mouth > 0.5) key = 'talk_open';
      return map[key] || map.idle_open || any;
    }
    return {
      kind: 'custom',
      metrics: function (size) { return { w: size, h: size }; },
      draw: function (ctx, st, size, dpr) {
        var img = pick(st);
        var s = size * dpr;
        ctx.setTransform(1, 0, 0, 1, 0, 0);
        ctx.clearRect(0, 0, s, s);
        if (!img) return;
        var iw = img.naturalWidth || img.width, ih = img.naturalHeight || img.height;
        if (!iw || !ih) return;
        var fit = Math.min(s / iw, s / ih), w = iw * fit, h = ih * fit;
        var b = st.bounce || 0;
        ctx.imageSmoothingQuality = 'high';
        ctx.globalAlpha = st.sleeping ? 0.8 : 1;
        // 沿底緣中央呼吸與微彈，圖片底邊貼著畫布底部
        ctx.translate(s / 2 + (st.lookX || 0) * 3 * dpr, s);
        ctx.scale(1 - 0.015 * b, 1 + 0.015 * (st.breath || 0) + 0.04 * b);
        ctx.drawImage(img, -w / 2, -h, w, h);
        ctx.globalAlpha = 1;
        ctx.setTransform(1, 0, 0, 1, 0, 0);
      }
    };
  }

  function loadTUI(manifest) {
    if (!manifest || !manifest.tui) return Promise.resolve(null);
    return fetch(manifest.tui)
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (data) { return data && SE.sprite ? SE.sprite.create(data) : null; })
      .catch(function () { return null; });
  }

  SE.skins = { createOrb: createOrb, createCustom: createCustom, loadTUI: loadTUI, loadFrames: loadFrames, loadParts: loadParts };
})();
