/* 桌面插件視圖：實機媒體依 /api/status 的 media_available 動態建立影片與截圖，
   安裝區依 releases_available 動態建立直接下載連結
   檔案不存在就整塊不渲染，不留空框、壞連結，也不發出會失敗的請求 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});
  var BASE = '/assets/media/';

  function figure(cls, media, caption) {
    var f = document.createElement('figure');
    f.className = cls;
    f.appendChild(media);
    var c = document.createElement('figcaption');
    c.textContent = caption;
    f.appendChild(c);
    return f;
  }

  function shot(file, alt, caption) {
    var img = document.createElement('img');
    img.src = BASE + file;
    img.alt = alt;
    img.loading = 'lazy';
    img.decoding = 'async';
    return figure('shot', img, caption);
  }

  function video(withPoster) {
    var v = document.createElement('video');
    v.controls = true;
    v.setAttribute('playsinline', '');
    v.preload = 'metadata';
    if (withPoster) v.poster = BASE + 'native-pet.png';
    v.setAttribute('aria-label', 'SideEye 原生桌寵實機運作影片');
    var src = document.createElement('source');
    src.src = BASE + 'native-plugin.mp4';
    src.type = 'video/mp4';
    v.appendChild(src);
    return figure('clip', v, '實機運作');
  }

  // avail 形如 { video, pet, card }，缺欄位視為不存在
  function renderMedia(avail) {
    var box = document.getElementById('native-media');
    if (!box) return;
    avail = avail || {};
    box.textContent = '';
    var items = [];
    if (avail.video) items.push(video(!!avail.pet));
    if (avail.pet) items.push(shot('native-pet.png', 'SideEye 原生桌寵停在桌面角落的實機畫面', '桌寵視窗'));
    if (avail.card) items.push(shot('native-card.png', 'Detail Card 顯示白話證據的實機畫面', 'Detail Card'));
    items.forEach(function (f) {
      var m = f.children[0];
      // 實際載入失敗時就拿掉該圖卡，全部拿掉後整塊收起，不顯示破圖
      var onFail = function () {
        f.remove();
        box.hidden = !box.children.length;
      };
      (m.tagName === 'VIDEO' ? m.children[0] : m).addEventListener('error', onFail);
      box.appendChild(f);
    });
    box.hidden = !items.length;
  }

  var COMMANDS = {
    unix: 'curl -fsSL https://sideeye.tinyyana.com/install.sh | sh',
    win: 'irm https://sideeye.tinyyana.com/install.ps1 | iex'
  };
  var PLATFORMS = [
    ['darwin_arm64', 'macOS Apple Silicon'],
    ['darwin_amd64', 'macOS Intel'],
    ['windows_amd64', 'Windows x64'],
    ['linux_amd64', 'Linux x64']
  ];

  function detectOS() {
    var nav = typeof navigator === 'undefined' ? {} : navigator;
    var plat = (nav.userAgentData && nav.userAgentData.platform) || nav.platform || '';
    return /^win/i.test(plat) || /Windows/i.test(nav.userAgent || '') ? 'win' : 'unix';
  }

  function fmtSize(n) {
    if (!(n > 0)) return '';
    return n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB' : Math.max(1, Math.round(n / 1024)) + ' KB';
  }

  function selectText(el) {
    var sel = window.getSelection && window.getSelection();
    if (!sel || !document.createRange) return;
    var r = document.createRange();
    r.selectNodeContents(el);
    sel.removeAllRanges();
    sel.addRange(r);
  }

  // 剪貼簿 API 只在安全環境可用，其他情況退回選取加 execCommand
  function copyText(text) {
    var legacy = function () {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.readOnly = true;
      ta.className = 'sr';
      document.body.appendChild(ta);
      ta.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      ta.remove();
      return ok;
    };
    if (typeof navigator !== 'undefined' && navigator.clipboard && navigator.clipboard.writeText && window.isSecureContext) {
      return navigator.clipboard.writeText(text).then(function () { return true; }, function () { return legacy(); });
    }
    return Promise.resolve(legacy());
  }

  function initInstall() {
    var box = document.getElementById('install-cmd-box');
    var cmd = document.getElementById('install-cmd');
    var copy = document.getElementById('install-copy');
    var live = document.getElementById('install-live');
    var group = document.getElementById('install-os');
    if (!box || !cmd || !copy || !group) return;
    var tabs = group.querySelectorAll('button');
    var timer = 0;

    function reset() {
      clearTimeout(timer);
      copy.textContent = '複製';
      if (live) live.textContent = '';
    }
    function pick(os) {
      tabs.forEach(function (b) { b.setAttribute('aria-checked', String(b.dataset.os === os)); });
      cmd.textContent = COMMANDS[os];
      box.dataset.os = os;
      reset();
    }
    tabs.forEach(function (b) {
      b.addEventListener('click', function () { pick(b.dataset.os); });
    });
    // 與頂部模式切換一致：方向鍵在兩個分頁之間循環
    group.addEventListener('keydown', function (e) {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
      var items = Array.prototype.slice.call(tabs);
      var i = items.findIndex(function (b) { return b.getAttribute('aria-checked') === 'true'; });
      var next = items[(i + (e.key === 'ArrowRight' ? 1 : items.length - 1)) % items.length];
      next.focus();
      pick(next.dataset.os);
    });
    copy.addEventListener('click', function () {
      copyText(cmd.textContent).then(function (ok) {
        clearTimeout(timer);
        if (ok) {
          copy.textContent = '已複製';
          if (live) live.textContent = '已複製安裝指令';
          timer = setTimeout(reset, 1800);
        } else {
          selectText(cmd);
          if (live) live.textContent = '無法自動複製，指令已選取，請手動複製';
        }
      });
    });
    pick(detectOS());
  }

  function link(href, text, download) {
    var a = document.createElement('a');
    a.href = href;
    if (window.self !== window.top) {
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
    }
    a.textContent = text;
    if (download) a.setAttribute('download', '');
    return a;
  }

  function span(cls, text) {
    var s = document.createElement('span');
    s.className = cls;
    s.textContent = text;
    return s;
  }

  // avail 形如 { available, version, checksums, platforms: { darwin_arm64: { filename, size_bytes }, ... } }
  // 沒有任何平台壓縮包就整塊收起；只列實際存在的平台，SHA256SUMS 連結只在檔案存在時出現
  function renderInstall(avail) {
    var box = document.getElementById('install-files');
    if (!box) return;
    box.textContent = '';
    var plats = (avail && avail.available && avail.platforms) || {};
    var rows = PLATFORMS.filter(function (p) { return plats[p[0]] && plats[p[0]].filename; });
    if (!rows.length) { box.hidden = true; return; }
    var h = document.createElement('h3');
    h.textContent = avail.version ? '直接下載 ' + avail.version : '直接下載';
    box.appendChild(h);
    var ul = document.createElement('ul');
    rows.forEach(function (p) {
      var f = plats[p[0]];
      var li = document.createElement('li');
      li.appendChild(link('/releases/' + f.filename, p[1], true));
      li.appendChild(span('file', f.filename));
      li.appendChild(span('size', fmtSize(f.size_bytes)));
      ul.appendChild(li);
    });
    box.appendChild(ul);
    if (avail.checksums) {
      var p = document.createElement('p');
      p.className = 'install-sums';
      p.appendChild(link('/releases/SHA256SUMS', 'SHA256SUMS', false));
      box.appendChild(p);
    }
    box.hidden = false;
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', initInstall); else initInstall();

  SE.native = { renderMedia: renderMedia, renderInstall: renderInstall };
})();
