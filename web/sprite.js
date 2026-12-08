/* 方塊精靈：以實心 Unicode 方塊字元定義像素，用整數像素 canvas 繪製
   每個字元是 2x2 個象限，每個象限是 u 個 CSS 像素；相鄰矩形共用同一條取整邊界，所以沒有橫縫 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});

  // 象限遮罩：1 左上、2 右上、4 左下、8 右下
  var MASK = {
    ' ': 0, '█': 15, '▀': 3, '▄': 12, '▌': 5, '▐': 10,
    '▘': 1, '▝': 2, '▖': 4, '▗': 8, '▛': 7, '▜': 11, '▙': 13, '▟': 14
  };
  var QUAD = [[1, 0, 0], [2, 1, 0], [4, 0, 1], [8, 1, 1]];

  // sprite:begin
  var BODY = [
    '   ▗▄██████▄▖   ',
    '  ▟██████████▙  ',
    ' ▐████████████▌ ',
    '▗▟████████████▙▖',
    '▐██████████████▌',
    '▝▜████████████▛▘',
    ' ▜████████████▛ ',
    '  ▀██████████▀  ',
    '   ▐█▌    ▐█▌   '
  ];
  var FEET_FROM = 7;

  // 每個表情拆成圖層：eyes 與 mouth 與 brow 各自一組，eyes 可整體位移做視線跟隨
  // ink 是深色，white 是眼白或高光，accent 是警覺時的語意色，左眼在 4 到 5 欄，右眼在 10 到 11 欄
  var EYE_L2 = '    ▄▄    ▄▄  ';
  var EYE_FULL = '    ██    ██  ';
  var EYE_LOW = '    ▀▀    ▀▀  ';
  var FACES = {
    calm: {
      layers: [['ink', ['', '', EYE_L2, EYE_FULL, EYE_FULL, EYE_LOW]], ['white', ['', '', '', '    ▘     ▘     ']]],
      mouth: ['', '', '', '', '', '       ▀▀       ']
    },
    blink: {
      layers: [['ink', ['', '', '', '', EYE_LOW]]],
      mouth: ['', '', '', '', '', '       ▀▀       ']
    },
    side_eye: {
      layers: [
        ['white', ['', '', '', EYE_FULL, EYE_FULL]],
        ['ink', ['', '', EYE_L2, '     █     █  ', '     █     █  ']]
      ],
      mouth: ['', '', '', '', '', '       ▀▀       ']
    },
    curious: {
      layers: [['ink', ['', '', EYE_L2, EYE_FULL, EYE_FULL, EYE_LOW]], ['white', ['', '', '    ▘     ▘     ', '    ▘     ▘     ']]],
      mouth: ['', '', '', '', '', '       ▄▄       ']
    },
    alert: {
      layers: [
        ['white', ['', '', EYE_L2, EYE_FULL, EYE_FULL, EYE_LOW]],
        ['accent', ['', '', '', '    ▐▌    ▐▌  ', '    ▐▌    ▐▌  ']],
        ['ink', ['', '   ▄▄▄    ▄▄▄  ']]
      ],
      mouth: ['', '', '', '', '', '      ▀▀▀▀      ']
    },
    smug: {
      layers: [['ink', ['', '', '', EYE_L2, EYE_LOW]]],
      mouth: ['', '', '', '', '', '      ▘▄▄▝      ']
    },
    sleep: {
      layers: [['ink', ['', '', '', '', EYE_LOW]]],
      mouth: ['', '', '', '', '', '       ▀▀       ']
    }
  };
  var TALK = ['', '', '', '', '', '       ██       '];
  // sprite:end

  var COLS = 16;
  var ROWS = BODY.length;
  var PALETTE = { body: '#00a2c7', feet: '#007491', ink: '#1c2024', white: '#fcfcfd', accent: '#e54d2e' };

  function layer(ctx, rows, color, ox, oy, edge, u0, yBase) {
    ctx.fillStyle = color;
    for (var r = 0; r < rows.length; r++) {
      var row = rows[r];
      for (var c = 0; c < row.length; c++) {
        var m = MASK[row.charAt(c)];
        if (!m) continue;
        for (var q = 0; q < 4; q++) {
          if (!(m & QUAD[q][0])) continue;
          var x0 = (c + ox) * 2 + QUAD[q][1];
          var y0 = (r + oy) * 2 + QUAD[q][2] + yBase;
          var px0 = edge(x0), py0 = edge(y0);
          ctx.fillRect(px0, py0, edge(x0 + 1) - px0, edge(y0 + 1) - py0);
        }
      }
    }
  }

  // 子像素位移用整數單位，視線跟隨最多偏移 1 單位，維持像素銳利
  function draw(ctx, st, unit, dpr) {
    var scale = unit * dpr;
    var edge = function (v) { return Math.round(v * scale); };
    var W = COLS * 2, H = ROWS * 2 + 4;
    ctx.clearRect(0, 0, edge(W), edge(H));
    var key = st.reaction === 'smug' ? 'smug' : st.sleeping ? 'sleep' : (st.blink && st.mood !== 'alert') ? 'blink' : (FACES[st.mood] ? st.mood : 'calm');
    var face = FACES[key];
    var yBase = 4 - Math.round(st.breath || 0) - Math.round(st.bounce || 0) * 2; // 往上位移，保留頂部空間
    var dx = Math.round(Math.max(-1, Math.min(1, (st.lookX || 0) * 1.4)));
    var dy = 0;
    ctx.globalAlpha = st.sleeping ? 0.7 : 1;
    var bodyRows = BODY.slice(0, FEET_FROM), feetRows = BODY.slice(FEET_FROM);
    layer(ctx, bodyRows, PALETTE.body, 0, 0, edge, 0, yBase);
    layer(ctx, [].concat(new Array(FEET_FROM).fill(''), feetRows), PALETTE.feet, 0, 0, edge, 0, yBase);
    for (var i = 0; i < face.layers.length; i++) {
      layer(ctx, face.layers[i][1], PALETTE[face.layers[i][0]], dx * 0.5, dy, edge, 0, yBase);
    }
    layer(ctx, st.mouth > 0.5 ? TALK : face.mouth, PALETTE.ink, 0, 1, edge, 0, yBase); // 嘴往下一列，離開眼睛底線
    ctx.globalAlpha = 1;
  }

  SE.sprite = {
    cols: COLS,
    rows: ROWS,
    width: function (unit) { return COLS * 2 * unit; },
    height: function (unit) { return (ROWS * 2 + 4) * unit; },
    draw: draw,
    faces: FACES,
    body: BODY,
    mask: MASK
  };
})();
