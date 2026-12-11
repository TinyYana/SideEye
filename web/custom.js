/* 自訂面板：角色外觀、旁觀者口吻與靈敏度、專案紅線
   設定存 localStorage（寫不進去就留在這次頁面的記憶體），上傳的圖片只在瀏覽器內解碼與繪製，不會送往任何伺服器
   口吻、靈敏度與紅線由 flow.js 在自由對話時帶給後端 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});
  var $ = function (id) { return document.getElementById(id); };

  var KEY = 'sideeye.custom.v1';
  var FACE_KEY = 'sideeye.custom.faces.v1';
  var MIME = { 'image/png': 1, 'image/jpeg': 1, 'image/webp': 1, 'image/gif': 1 };
  var STORED = /^data:image\/(png|jpeg|webp);base64,[A-Za-z0-9+/=]+$/;
  var MAX_BYTES = 5 * 1024 * 1024;
  var MAX_DIM = 4096;
  var KEEP_DIM = 512;
  var MAX_TONE = 60, MAX_RULES = 240, MAX_LINES = 3;
  var FACES = [['idle_open', '待機'], ['idle_blink', '眨眼'], ['talk_open', '說話'], ['side_eye', '側目'], ['curious', '好奇'], ['smug', '得意']];
  var SENS = {
    conservative: '只攔重大盲點，關閉日常回合點評',
    balanced: '回合結束給一句點評，抓到真風險才亮提醒',
    proactive: '回合結束給一句點評，並提早抓出潛在風險'
  };
  var DEFAULTS = { skin: '2d', scale: 'standard', dock: 'right', tone: '', sens: 'balanced', rules: '' };

  var cfg = clone(DEFAULTS);
  var faces = {};        // 表情 key → { img, url, data }，url 是這次頁面的 object URL，換掉或還原時一定 revoke
  var memoryOnly = false;
  var panel, opener, scrim;

  function clone(o) { return JSON.parse(JSON.stringify(o)); }
  function oneOf(v, list, fallback) { return list.indexOf(v) >= 0 ? v : fallback; }
  function runes(s) { return Array.from(s); }
  function clean(s, max) {
    var t = String(s || '').replace(/[\u0000-\u001f\u007f\u2028\u2029<>]/g, ' ').replace(/\s+/g, ' ').trim();
    return runes(t).slice(0, max).join('');
  }
  // 紅線是自然語言：保留換行，最多 3 行、240 字，每行再清掉控制字元與角括號
  function cleanRules(s) {
    var lines = (typeof s === 'string' ? s : '').split(/\r\n|\r|\n/).map(function (l) { return clean(l, MAX_RULES); }).filter(Boolean).slice(0, MAX_LINES);
    return runes(lines.join('\n')).slice(0, MAX_RULES).join('');
  }

  function readJSON(key) {
    try { return JSON.parse(localStorage.getItem(key) || 'null'); } catch (e) { return null; }
  }
  function writeItem(key, value) {
    try { localStorage.setItem(key, value); return true; } catch (e) { return false; }
  }
  function dropItem(key) { try { localStorage.removeItem(key); } catch (e) { /* 沒有儲存空間就算了 */ } }

  function sanitize(o) {
    var c = clone(DEFAULTS);
    if (!o || typeof o !== 'object') return c;
    c.skin = oneOf(o.skin, ['2d', 'tui'], c.skin);
    c.scale = oneOf(o.scale, ['compact', 'standard', 'large'], c.scale);
    c.dock = oneOf(o.dock, ['right', 'left'], c.dock);
    c.sens = oneOf(o.sens, ['conservative', 'balanced', 'proactive'], c.sens);
    c.tone = clean(o.tone, MAX_TONE);
    c.rules = cleanRules(o.rules);
    return c;
  }

  function save() {
    if (!writeItem(KEY, JSON.stringify(cfg))) memoryOnly = true;
  }

  // 圖片：驗證、解碼、縮成不超過 512 像素的副本存進 localStorage，原檔不離開瀏覽器
  function say(text, bad) {
    var n = $('img-status');
    if (!n) return;
    n.textContent = text;
    n.dataset.bad = bad ? 'true' : 'false';
  }

  function loadImg(url) {
    return new Promise(function (resolve, reject) {
      var img = new Image();
      img.onload = function () { resolve(img); };
      img.onerror = function () { reject(new Error('image')); };
      img.src = url;
    });
  }

  function shrink(img) {
    try {
      var w = img.naturalWidth, h = img.naturalHeight;
      var k = Math.min(1, KEEP_DIM / Math.max(w, h));
      var c = document.createElement('canvas');
      c.width = Math.max(1, Math.round(w * k));
      c.height = Math.max(1, Math.round(h * k));
      c.getContext('2d').drawImage(img, 0, 0, c.width, c.height);
      var data = c.toDataURL('image/webp', 0.9);
      if (data.indexOf('data:image/webp') !== 0) data = c.toDataURL('image/png');
      return STORED.test(data) ? data : '';
    } catch (e) { return ''; }
  }

  function toBlobURL(data) {
    var m = /^data:(image\/[a-z]+);base64,(.*)$/.exec(data);
    if (!m) return '';
    var bin = atob(m[2]), bytes = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    return URL.createObjectURL(new Blob([bytes], { type: m[1] }));
  }

  function setFace(key, entry) {
    var old = faces[key];
    if (old && old.url) URL.revokeObjectURL(old.url);
    if (entry) faces[key] = entry; else delete faces[key];
  }

  function persistFaces() {
    var out = {};
    Object.keys(faces).forEach(function (k) { if (faces[k].data) out[k] = faces[k].data; });
    if (!Object.keys(out).length) { dropItem(FACE_KEY); return true; }
    if (writeItem(FACE_KEY, JSON.stringify(out))) return true;
    dropItem(FACE_KEY);
    memoryOnly = true;
    return false;
  }

  function applyFaces() {
    var map = {};
    Object.keys(faces).forEach(function (k) { map[k] = faces[k].img; });
    SE.pet.setCustomImages(map);
    renderFaces();
  }

  function addFile(key, file) {
    if (!file) return;
    if (!MIME[file.type]) { say('只支援 PNG、JPEG、WebP 與 GIF', true); return; }
    if (file.size > MAX_BYTES) { say('圖片超過 5 MB，換一張小一點的', true); return; }
    var url = URL.createObjectURL(file);
    loadImg(url).then(function (img) {
      if (img.naturalWidth > MAX_DIM || img.naturalHeight > MAX_DIM || !img.naturalWidth) {
        URL.revokeObjectURL(url);
        say('圖片尺寸太大，請用 4096 像素以內的', true);
        return;
      }
      setFace(key, { img: img, url: url, data: shrink(img) });
      var kept = persistFaces();
      applyFaces();
      var tail = cfg.skin === 'tui' ? '，切到 2D 動態就會看到' : '';
      say(kept ? '已換上' + tail : '圖片太大存不進瀏覽器，只保留到關閉這個頁面' + tail, !kept);
    }).catch(function () {
      URL.revokeObjectURL(url);
      say('這個檔案讀不出圖片', true);
    });
  }

  function clearFaces() {
    Object.keys(faces).forEach(function (k) { setFace(k, null); });
    dropItem(FACE_KEY);
    applyFaces();
  }

  function restoreFaces() {
    var stored = readJSON(FACE_KEY);
    if (!stored || typeof stored !== 'object') return Promise.resolve();
    return Promise.all(FACES.map(function (f) {
      var data = stored[f[0]];
      if (typeof data !== 'string' || !STORED.test(data)) return null;
      var url;
      try { url = toBlobURL(data); } catch (e) { return null; }
      if (!url) return null;
      return loadImg(url).then(function (img) { setFace(f[0], { img: img, url: url, data: data }); }).catch(function () { URL.revokeObjectURL(url); });
    })).then(function () { if (Object.keys(faces).length) applyFaces(); });
  }

  // 畫面
  var pickKey = 'idle_open';
  function renderFaces() {
    var has = Object.keys(faces).length > 0;
    $('img-clear').hidden = !has;
    var list = $('faces-list');
    list.textContent = '';
    FACES.forEach(function (f) {
      var li = document.createElement('li');
      var img = document.createElement('img');
      img.className = 'thumb'; img.alt = ''; img.hidden = !faces[f[0]];
      if (faces[f[0]]) img.src = faces[f[0]].url;
      var nm = document.createElement('span'); nm.className = 'nm'; nm.textContent = f[1];
      var b = document.createElement('button');
      b.type = 'button'; b.className = 'ghost'; b.textContent = faces[f[0]] ? '更換' : '選圖';
      b.setAttribute('aria-label', f[1] + (faces[f[0]] ? '，更換圖片' : '，選擇圖片'));
      b.addEventListener('click', function () { pick(f[0]); });
      li.appendChild(img); li.appendChild(nm); li.appendChild(b);
      list.appendChild(li);
    });
  }

  function pick(key) {
    pickKey = key;
    var input = $('img-file');
    input.value = '';
    input.click();
  }

  function radioSet(group, attr, value) {
    group.querySelectorAll('button[role="radio"]').forEach(function (b) { b.setAttribute('aria-checked', String(b.dataset[attr] === value)); });
  }
  function wireRadio(group, attr, onPick) {
    group.addEventListener('click', function (e) {
      var b = e.target.closest('button[role="radio"]');
      if (b) onPick(b.dataset[attr]);
    });
    group.addEventListener('keydown', function (e) {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
      var items = Array.prototype.slice.call(group.querySelectorAll('button[role="radio"]'));
      var i = items.findIndex(function (b) { return b.getAttribute('aria-checked') === 'true'; });
      var next = items[(i + (e.key === 'ArrowRight' ? 1 : items.length - 1)) % items.length];
      next.focus(); onPick(next.dataset[attr]);
    });
  }

  function countRules() {
    var raw = $('rules').value.split(/\r\n|\r|\n/).filter(function (l) { return l.trim(); }).length;
    $('rules-count').textContent = raw > MAX_LINES ? '最多 ' + MAX_LINES + ' 行，多的不會送出' : runes(cfg.rules).length + '/' + MAX_RULES;
  }

  function renderAll() {
    radioSet($('pet-size'), 'size', cfg.scale);
    radioSet($('pet-dock'), 'dock', cfg.dock);
    radioSet($('sens'), 'sens', cfg.sens);
    $('sens-desc').textContent = SENS[cfg.sens];
    $('tone').value = cfg.tone;
    $('tone-count').textContent = runes(cfg.tone).length + '/' + MAX_TONE;
    $('rules').value = cfg.rules;
    countRules();
    renderFaces();
  }

  function applyLayout() {
    SE.pet.setScale(cfg.scale);
    SE.pet.setDock(cfg.dock);
  }

  // 面板開關與焦點圈
  function focusables() {
    var sel = 'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';
    return Array.prototype.slice.call(panel.querySelectorAll(sel)).filter(function (el) {
      if (el.hidden || (el.closest && el.closest('[hidden]'))) return false;
      if (el.type === 'file') return false;
      if (el.closest && el.closest('details:not([open])') && el.tagName !== 'SUMMARY') return false;
      return true;
    });
  }
  function isOpen() { return panel.dataset.open === 'true'; }
  function open() {
    if (isOpen()) return;
    if (SE.drawer && document.getElementById('drawer').dataset.open === 'true') SE.drawer.close();
    panel.dataset.open = 'true';
    panel.inert = false;
    scrim.hidden = false;
    opener.setAttribute('aria-expanded', 'true');
    document.documentElement.dataset.sheet = 'open';
    $('custom-close').focus();
  }
  function close() {
    if (!isOpen()) return;
    panel.dataset.open = 'false';
    panel.inert = true;
    scrim.hidden = true;
    opener.setAttribute('aria-expanded', 'false');
    delete document.documentElement.dataset.sheet;
    opener.focus();
  }

  function reset() {
    cfg = clone(DEFAULTS);
    clearFaces();
    dropItem(KEY);
    memoryOnly = false;
    applyLayout();
    SE.applySkin('2d', false);
    renderAll();
    say('已還原預設', false);
  }

  function wire() {
    opener.addEventListener('click', function () { if (isOpen()) close(); else open(); });
    $('custom-close').addEventListener('click', close);
    scrim.addEventListener('click', close);
    $('custom-reset').addEventListener('click', reset);
    document.addEventListener('keydown', function (e) {
      if (!isOpen()) return;
      if (e.key === 'Escape') { close(); return; }
      if (e.key !== 'Tab') return;
      var items = focusables();
      if (!items.length) { e.preventDefault(); return; }
      var first = items[0], last = items[items.length - 1], active = document.activeElement;
      if (e.shiftKey) {
        if (active === first || !panel.contains(active)) { e.preventDefault(); last.focus(); }
      } else if (active === last || !panel.contains(active)) { e.preventDefault(); first.focus(); }
    });
    window.addEventListener('pagehide', function () { Object.keys(faces).forEach(function (k) { setFace(k, null); }); });

    $('img-pick').addEventListener('click', function () { pick('idle_open'); });
    $('img-clear').addEventListener('click', function () { clearFaces(); say('已改回內建角色', false); });
    $('img-file').addEventListener('change', function (e) {
      var f = e.target.files && e.target.files[0];
      if (f) addFile(pickKey, f);
    });
    wireRadio($('pet-size'), 'size', function (v) { cfg.scale = v; radioSet($('pet-size'), 'size', v); SE.pet.setScale(v); save(); });
    wireRadio($('pet-dock'), 'dock', function (v) { cfg.dock = v; radioSet($('pet-dock'), 'dock', v); SE.pet.setDock(v); save(); });
    wireRadio($('sens'), 'sens', function (v) { cfg.sens = v; radioSet($('sens'), 'sens', v); $('sens-desc').textContent = SENS[v]; save(); });
    $('preview').addEventListener('click', function (e) {
      var b = e.target.closest('button[data-look]');
      if (b) SE.pet.preview(b.dataset.look);
    });
    $('tone').addEventListener('input', function () {
      cfg.tone = clean($('tone').value, MAX_TONE);
      $('tone-count').textContent = runes(cfg.tone).length + '/' + MAX_TONE;
      save();
    });
    $('rules').addEventListener('input', function () {
      cfg.rules = cleanRules($('rules').value);
      countRules();
      save();
    });
  }

  function init() {
    panel = $('custom'); opener = $('custom-open'); scrim = $('scrim-custom');
    if (!panel || !opener) return;
    panel.dataset.open = 'false';
    cfg = sanitize(readJSON(KEY));
    wire();
    applyLayout();
    SE.applySkin(cfg.skin, false);
    renderAll();
    restoreFaces();
  }

  SE.custom = {
    init: init,
    saveSkin: function (k) { cfg.skin = k === 'tui' ? 'tui' : '2d'; save(); },
    sensitivity: function () { return cfg.sens; },
    // 自由對話帶給後端的設定；空值省略，後端另外驗證一次
    chatPrefs: function () {
      var out = { sensitivity: cfg.sens };
      if (cfg.tone) out.custom_tone = cfg.tone;
      if (cfg.rules) out.project_rules = cfg.rules;
      return out;
    },
    sanitize: sanitize,
    memoryOnly: function () { return memoryOnly; }
  };
})();
