/* 角色皮膚，每個皮膚都實作同一個介面，對應後端的 CharacterRenderer 概念：
     skin.metrics(size)         回傳 { w, h }，單位為 CSS 像素
     skin.draw(ctx, st, size, dpr)   依狀態 st 繪製；st 的欄位見 pet.js
   皮膚只決定怎麼畫，mood、氣泡與動效節奏由 pet.js 共用 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});

  var INK = '#1c2024', EYE_WHITE = '#fcfcfd', FACE = '#f0f0f3', BODY = '#d9d9e0', RIM = '#e54d2e';
  var EYE = 72, EYE_Y = 168, EYE_X = [168, 272], PUPIL = 32, BASE = 464;

  // 與 internal/pet 的 VectorRenderer 同一組參數
  var FACES = {
    calm: { scale: 1, lid: 0, lx: 0, ly: 0, brow: 0, mw: 24, mh: 8 },
    side_eye: { scale: 1, lid: 0.3, lx: 0.7, ly: 0, brow: 0, mw: 16, mh: 8 },
    curious: { scale: 1.1, lid: 0, lx: 0, ly: -0.5, brow: 0, mw: 20, mh: 20 },
    alert: { scale: 1.2, lid: 0, lx: 0, ly: 0, brow: 1, mw: 32, mh: 8 },
    smug: { scale: 1, lid: 0.45, lx: 0, ly: -0.3, brow: 0, mw: 40, mh: 12 }
  };

  function lerp(a, b, t) { return a + (b - a) * t; }
  function rr(ctx, x, y, w, h, r) {
    ctx.beginPath();
    ctx.moveTo(x + r, y);
    ctx.arcTo(x + w, y, x + w, y + h, r);
    ctx.arcTo(x + w, y + h, x, y + h, r);
    ctx.arcTo(x, y + h, x, y, r);
    ctx.arcTo(x, y, x + w, y, r);
    ctx.closePath();
  }
  function stage(ctx, st, size, dpr, drawInner) {
    var s = (size * dpr) / 512;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, size * dpr, size * dpr);
    ctx.globalAlpha = st.sleeping ? 0.8 : 1;
    // 呼吸以腳底為基準做垂直縮放，彈跳往上位移
    ctx.setTransform(s, 0, 0, s, 0, 0);
    ctx.translate(256, BASE);
    ctx.scale(1, 1 + 0.015 * (st.breath || 0));
    ctx.translate(-256, -BASE - (st.bounce || 0) * 28);
    drawInner();
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.globalAlpha = 1;
  }

  // 內建向量皮膚：免外部圖檔，永遠可用
  function createVector() {
    var cur = null;
    return {
      kind: 'vector',
      metrics: function (size) { return { w: size, h: size }; },
      draw: function (ctx, st, size, dpr) {
        var target = FACES[st.reaction === 'smug' ? 'smug' : st.mood] || FACES.calm;
        var t = cur ? Math.min(1, (st.dt || 0.016) / 0.12) : 1;
        if (!cur) cur = {};
        for (var k in target) cur[k] = cur[k] === undefined ? target[k] : lerp(cur[k], target[k], t);
        var closed = st.blink || st.sleeping;
        stage(ctx, st, size, dpr, function () {
          ctx.lineWidth = 4; ctx.strokeStyle = INK; ctx.lineJoin = 'round';
          // 身體、手、腳
          ctx.fillStyle = BODY;
          rr(ctx, 208, 336, 96, 112, 28); ctx.fill(); ctx.stroke();
          rr(ctx, 196, 440, 52, 24, 12); ctx.fill(); ctx.stroke();
          rr(ctx, 264, 440, 52, 24, 12); ctx.fill(); ctx.stroke();
          ctx.beginPath(); ctx.arc(188, 392, 18, 0, 7); ctx.fill(); ctx.stroke();
          ctx.beginPath(); ctx.arc(324, 392, 18, 0, 7); ctx.fill(); ctx.stroke();
          // 大頭
          ctx.fillStyle = FACE;
          rr(ctx, 96, 80, 320, 256, 64); ctx.fill(); ctx.stroke();
          // 眼睛
          for (var i = 0; i < 2; i++) {
            var cx = EYE_X[i] + EYE / 2, cy = EYE_Y + EYE / 2, e = EYE * cur.scale;
            ctx.save();
            if (closed) {
              ctx.beginPath(); ctx.moveTo(cx - 28, cy + 4); ctx.lineTo(cx + 28, cy + 4); ctx.stroke();
            } else {
              ctx.fillStyle = EYE_WHITE; ctx.strokeStyle = cur.brow > 0.5 ? RIM : INK;
              rr(ctx, cx - e / 2, cy - e / 2, e, e, 24); ctx.fill(); ctx.stroke();
              ctx.save();
              rr(ctx, cx - e / 2, cy - e / 2, e, e, 24); ctx.clip();
              var travel = (e / 2 - PUPIL / 2) * 0.8;
              var lx = Math.max(-1, Math.min(1, cur.lx + (st.lookX || 0) * 0.5));
              var ly = Math.max(-1, Math.min(1, cur.ly + (st.lookY || 0) * 0.5));
              ctx.fillStyle = INK;
              ctx.beginPath(); ctx.arc(cx + lx * travel, cy + ly * travel, PUPIL / 2, 0, 7); ctx.fill();
              if (cur.lid > 0.01) {
                ctx.fillStyle = FACE;
                ctx.fillRect(cx - e / 2 - 2, cy - e / 2 - 2, e + 4, e * cur.lid + 2);
                ctx.strokeStyle = INK; ctx.beginPath();
                ctx.moveTo(cx - e / 2, cy - e / 2 + e * cur.lid); ctx.lineTo(cx + e / 2, cy - e / 2 + e * cur.lid); ctx.stroke();
              }
              ctx.restore();
            }
            ctx.restore();
          }
          // 眉線：外高內低
          if (cur.brow > 0.05) {
            ctx.strokeStyle = INK; ctx.globalAlpha *= cur.brow;
            ctx.beginPath(); ctx.moveTo(160, 148); ctx.lineTo(236, 164); ctx.moveTo(352, 148); ctx.lineTo(276, 164); ctx.stroke();
            ctx.globalAlpha = st.sleeping ? 0.8 : 1;
          }
          // 嘴：說話時高度隨 st.mouth 開合
          var mh = cur.mh + (st.mouth || 0) * 20;
          ctx.fillStyle = INK;
          rr(ctx, 256 - cur.mw / 2, 280 - mh / 2, cur.mw, mh, Math.min(mh / 2, 10)); ctx.fill();
        });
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
            var s = (size * dpr) / 512;
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.clearRect(0, 0, size * dpr, size * dpr);
            ctx.setTransform(s, 0, 0, s, 0, 0);
            ctx.translate(256 + (st.lookX || 0) * 6, BASE - (st.bounce || 0) * 28 + (st.lookY || 0) * 3);
            ctx.scale(1, 1 + 0.015 * (st.breath || 0));
            ctx.translate(-256, -BASE);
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
            var s = (size * dpr) / 512;
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.clearRect(0, 0, size * dpr, size * dpr);
            ctx.globalAlpha = st.sleeping ? 0.8 : 1;
            ctx.imageSmoothingQuality = 'high';
            // 整張合成圖沿腳底樞紐一起呼吸、彈跳、輕微跟隨視線
            ctx.setTransform(s, 0, 0, s, 0, 0);
            ctx.translate(+pivot[0] + (st.lookX || 0) * 3, +pivot[1] - (st.bounce || 0) * 28);
            ctx.scale(1, 1 + breath * (st.breath || 0));
            ctx.translate(-pivot[0], -pivot[1]);
            ctx.drawImage(comp, 0, 0);
            ctx.setTransform(1, 0, 0, 1, 0, 0);
            ctx.globalAlpha = 1;
          }
        };
      });
    }).catch(function () { return null; });
  }

  function createBlock() {
    var sp = SE.sprite;
    return {
      kind: 'block',
      metrics: function (unit) { return { w: sp.width(unit), h: sp.height(unit) }; },
      draw: function (ctx, st, unit, dpr) { ctx.setTransform(1, 0, 0, 1, 0, 0); sp.draw(ctx, st, unit, dpr); }
    };
  }

  SE.skins = { createVector: createVector, createBlock: createBlock, loadFrames: loadFrames, loadParts: loadParts };
})();
