/* TUI 字符皮膚：從同源 tui.json 載入 28x32 像素格，以整數像素格 <canvas> 零縫隙繪製 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});

  var DEFAULT_MOODS = {
    calm: 'idle_open',
    side_eye: 'side_eye',
    curious: 'curious',
    alert: 'alert',
    blink: 'idle_blink',
    sleep: 'idle_blink',
    talk: 'talk_open',
    smug: 'smug'
  };

  function validColor(v) {
    return v === '' || (typeof v === 'string' && /^#[0-9a-fA-F]{6}$/.test(v));
  }

  function validPack(data) {
    if (!data || data.schema !== 1 || typeof data.width !== 'number' || typeof data.height !== 'number') return false;
    if (data.width < 8 || data.height < 8 || data.height % 2 !== 0) return false;
    if (!data.poses || !Array.isArray(data.poses.idle_open)) return false;
    var req = ['idle_open', 'idle_blink', 'talk_open', 'side_eye', 'curious', 'smug'];
    for (var i = 0; i < req.length; i++) {
      var rows = data.poses[req[i]];
      if (!Array.isArray(rows) || rows.length !== data.height) return false;
      for (var y = 0; y < rows.length; y++) {
        if (!Array.isArray(rows[y]) || rows[y].length !== data.width) return false;
        for (var x = 0; x < rows[y].length; x++) {
          if (!validColor(rows[y][x])) return false;
        }
      }
    }
    return true;
  }

  function resolvePose(pack, st) {
    var poses = pack.poses;
    var moods = pack.moods || DEFAULT_MOODS;
    if (st.sleeping) return poses.idle_blink ? 'idle_blink' : 'idle_open';
    var serious = st.mood === 'curious' || st.mood === 'alert';
    if (st.blink) {
      if (st.mood === 'alert' && poses.alert && poses.idle_blink) return 'alert_blink';
      if ((serious || st.mood === 'side_eye') && poses.idle_blink) return 'serious_blink';
      return poses.idle_blink ? 'idle_blink' : 'idle_open';
    }
    if (st.reaction === 'smug' && poses.smug) return 'smug';
    var base = moods[st.mood] && poses[moods[st.mood]] ? moods[st.mood] : (poses[st.mood] ? st.mood : 'idle_open');
    // curious 與 alert 提醒狀態維持嚴肅神情與一字嘴，不被 talk_open 閃幀覆蓋
    if (serious) return base;
    if (st.mouth > 0.5 && poses.talk_open) return 'talk_open';
    return base;
  }

  function mergeBlinkRows(topPose, blinkPose, mouthPose) {
    return topPose.map(function (row, y) {
      if (y <= 6) return topPose[y];
      if (y <= 17) return blinkPose[y];
      return mouthPose[y];
    });
  }

  // 整數像素格：桌機 5、7、8，窄螢幕 3、4、5，level 依序是精巧、標準、放大
  var CELLS = { wide: [5, 7, 8], narrow: [3, 4, 5] };
  function cellSize(narrow, level) {
    var i = level === 0 || level === 2 ? level : 1;
    return (narrow ? CELLS.narrow : CELLS.wide)[i];
  }

  function create(data) {
    if (!validPack(data)) return null;
    var w = data.width, h = data.height;
    var compiled = {};
    Object.keys(data.poses).forEach(function (name) {
      compiled[name] = data.poses[name];
    });
    var mouthSrc = data.poses.curious || data.poses.side_eye || data.poses.idle_open;
    if (data.poses.idle_blink && mouthSrc) {
      compiled.serious_blink = mergeBlinkRows(data.poses.idle_blink, data.poses.idle_blink, mouthSrc);
    }
    if (data.poses.alert && data.poses.idle_blink) {
      compiled.alert_blink = mergeBlinkRows(data.poses.alert, data.poses.idle_blink, data.poses.alert);
    }

    var mountedHost = null, canvasEl = null, ctx = null;
    var currentCell = 0, currentPx = 0, lastPx = 0, lastPose = '', lastTransform = '';

    function ensureCanvas(host, narrow, level) {
      if (mountedHost !== host || !canvasEl) {
        mountedHost = host;
        host.textContent = '';
        canvasEl = document.createElement('canvas');
        canvasEl.className = 'tui-canvas';
        canvasEl.setAttribute('aria-hidden', 'true');
        host.appendChild(canvasEl);
        ctx = canvasEl.getContext('2d');
        lastPose = '';
        lastTransform = '';
        lastPx = 0;
      }
      var cell = cellSize(!!narrow, level);
      var scale = Math.max(1, Math.round(window.devicePixelRatio || 1));
      var px = cell * scale;
      if (cell !== currentCell || px !== currentPx) {
        currentCell = cell;
        currentPx = px;
        canvasEl.width = w * px;
        canvasEl.height = h * px;
        canvasEl.style.setProperty('width', (w * cell) + 'px');
        canvasEl.style.setProperty('height', (h * cell) + 'px');
        if (ctx) ctx.imageSmoothingEnabled = false;
      }
    }

    function paintPose(poseName) {
      if (!ctx || (poseName === lastPose && currentPx === lastPx)) return;
      var grid = compiled[poseName] || compiled.idle_open;
      ctx.imageSmoothingEnabled = false;
      ctx.setTransform(1, 0, 0, 1, 0, 0);
      ctx.clearRect(0, 0, canvasEl.width, canvasEl.height);
      for (var y = 0; y < h; y++) {
        var row = grid[y];
        var py = y * currentPx;
        for (var x = 0; x < w; x++) {
          var color = row[x];
          if (!color) continue;
          ctx.fillStyle = color;
          ctx.fillRect(x * currentPx, py, currentPx, currentPx);
        }
      }
      lastPose = poseName;
      lastPx = currentPx;
    }

    return {
      kind: 'tui',
      width: w,
      height: h,
      metrics: function (narrow, level) {
        var c = cellSize(!!narrow, level);
        return { w: w * c, h: h * c };
      },
      mount: function (host, narrow, level) {
        ensureCanvas(host, narrow, level);
        paintPose(lastPose || 'idle_open');
      },
      draw: function (host, st, narrow, level) {
        ensureCanvas(host, narrow, level);
        paintPose(resolvePose(data, st));
        // 底部平切穩坐底邊，僅允許水平視線微移，絕不垂直抬離底緣或套用小數縮放
        var tx = Math.round((st.lookX || 0) * 3);
        var tr = 'translate(' + tx + 'px, 0px)';
        if (tr !== lastTransform) {
          canvasEl.style.setProperty('transform', tr);
          lastTransform = tr;
        }
      }
    };
  }

  SE.sprite = { create: create, resolvePose: resolvePose, validPack: validPack, cellSize: cellSize };
})();
