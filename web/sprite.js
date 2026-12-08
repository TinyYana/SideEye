/* TUI 字符皮膚：從同源 tui.json 載入 28x32 像素格，以真實等寬半塊字元（▀ / ▄ / █）搭配 fg/bg 色票渲染 */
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

  function parseHalfBlocks(grid, w, h) {
    var rows = [];
    for (var r = 0; r < h / 2; r++) {
      var topRow = grid[2 * r];
      var botRow = grid[2 * r + 1];
      var line = [];
      for (var x = 0; x < w; x++) {
        var top = topRow[x] || '';
        var bot = botRow[x] || '';
        if (!top && !bot) {
          line.push({ ch: ' ', fg: '', bg: '' });
        } else if (top && top === bot) {
          line.push({ ch: '█', fg: top, bg: '' });
        } else if (top && !bot) {
          line.push({ ch: '▀', fg: top, bg: '' });
        } else if (!top && bot) {
          line.push({ ch: '▄', fg: bot, bg: '' });
        } else {
          line.push({ ch: '▀', fg: top, bg: bot });
        }
      }
      rows.push(line);
    }
    return rows;
  }

  function resolvePose(pack, st) {
    var poses = pack.poses;
    var moods = pack.moods || DEFAULT_MOODS;
    if (st.sleeping || st.blink) return poses.idle_blink ? 'idle_blink' : 'idle_open';
    if (st.reaction === 'smug' && poses.smug) return 'smug';
    var base = moods[st.mood] && poses[moods[st.mood]] ? moods[st.mood] : (poses[st.mood] ? st.mood : 'idle_open');
    if (st.mouth > 0.5 && poses.talk_open) return 'talk_open';
    return base;
  }

  function create(data) {
    if (!validPack(data)) return null;
    var w = data.width, h = data.height, halfH = h / 2;
    var compiled = {};
    Object.keys(data.poses).forEach(function (name) {
      compiled[name] = parseHalfBlocks(data.poses[name], w, h);
    });

    var mountedHost = null, stageEl = null, preEl = null;
    var cells = null, prevState = null, lastPose = '', lastTransform = '';

    function ensureDom(host) {
      if (mountedHost === host && preEl) return;
      mountedHost = host;
      host.textContent = '';
      stageEl = document.createElement('div');
      stageEl.className = 'tui-stage';
      preEl = document.createElement('pre');
      preEl.className = 'tui-grid';
      cells = [];
      prevState = [];
      for (var r = 0; r < halfH; r++) {
        var rowEl = document.createElement('div');
        rowEl.className = 'tui-row';
        var rowCells = [];
        var rowPrev = [];
        for (var x = 0; x < w; x++) {
          var sp = document.createElement('span');
          sp.className = 'tui-cell';
          sp.textContent = ' ';
          rowEl.appendChild(sp);
          rowCells.push(sp);
          rowPrev.push({ ch: ' ', fg: '', bg: '' });
        }
        preEl.appendChild(rowEl);
        cells.push(rowCells);
        prevState.push(rowPrev);
      }
      stageEl.appendChild(preEl);
      host.appendChild(stageEl);
      lastPose = '';
      lastTransform = '';
    }

    function paintPose(poseName) {
      if (poseName === lastPose) return;
      var grid = compiled[poseName] || compiled.idle_open;
      for (var r = 0; r < halfH; r++) {
        var row = grid[r];
        var domRow = cells[r];
        var prevRow = prevState[r];
        for (var x = 0; x < w; x++) {
          var next = row[x];
          var prev = prevRow[x];
          if (next.ch === prev.ch && next.fg === prev.fg && next.bg === prev.bg) continue;
          var el = domRow[x];
          if (next.ch !== prev.ch) el.textContent = next.ch;
          if (next.fg !== prev.fg) {
            if (next.fg) el.style.setProperty('color', next.fg); else el.style.removeProperty('color');
          }
          if (next.bg !== prev.bg) {
            if (next.bg) el.style.setProperty('background-color', next.bg); else el.style.removeProperty('background-color');
          }
          prev.ch = next.ch; prev.fg = next.fg; prev.bg = next.bg;
        }
      }
      lastPose = poseName;
    }

    return {
      kind: 'tui',
      width: w,
      height: h,
      metrics: function (narrow) {
        var sc = narrow ? 0.5 : 0.75;
        return { w: Math.round(w * 7.2 * sc), h: Math.round(halfH * 12 * sc) };
      },
      mount: function (host) {
        ensureDom(host);
        paintPose(lastPose || 'idle_open');
      },
      draw: function (host, st) {
        ensureDom(host);
        paintPose(resolvePose(data, st));
        var tx = ((st.lookX || 0) * 3).toFixed(2);
        var ty = (-((st.bounce || 0) * 14)).toFixed(2);
        var sy = (1 + 0.015 * (st.breath || 0)).toFixed(4);
        var tr = 'translate(' + tx + 'px, ' + ty + 'px) scaleY(' + sy + ')';
        if (tr !== lastTransform) {
          preEl.style.setProperty('transform', tr);
          lastTransform = tr;
        }
      }
    };
  }

  SE.sprite = { create: create, parseHalfBlocks: parseHalfBlocks, resolvePose: resolvePose, validPack: validPack };
})();
