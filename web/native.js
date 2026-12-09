/* 桌面插件視圖的實機媒體：依 /api/status 的 media_available 動態建立影片與截圖，
   檔案不存在就整塊不渲染，不留空框也不發出會失敗的請求 */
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

  SE.native = { renderMedia: renderMedia };
})();
