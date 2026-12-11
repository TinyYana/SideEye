/* 進入點：頂部控制欄、輸入區、模式切換與啟動順序，流程在 flow.js，畫面在 stream.js，桌寵在 pet.js */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});
  var $ = function (id) { return document.getElementById(id); };
  var state;

  function radio(group, attr, value) {
    group.querySelectorAll('button[role="radio"]').forEach(function (b) {
      b.setAttribute('aria-checked', String(b.dataset[attr] === value));
    });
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

  function renderEmpty() {
    var has = $('thread').children.length > 0;
    var isNative = state.mode === 'native';
    $('native').hidden = !isNative;
    $('empty').hidden = has || isNative;
    $('tasks').hidden = state.mode !== 'task';
    var hint = $('chat-hint');
    var fallback = $('chat-fallback');
    if (state.mode === 'chat' && !state.live) {
      hint.hidden = false;
      hint.textContent = state.staticBackup
        ? '離線模式只播預錄示範，自由對話要連上伺服器才能用'
        : '自由對話暫時沒開，先試試體驗任務';
      if (fallback) fallback.hidden = !state.staticBackup;
    } else {
      hint.hidden = true;
      if (fallback) fallback.hidden = true;
    }
    $('composer-input').disabled = state.mode === 'chat' && !state.live;
    $('composer-send').disabled = $('composer-input').disabled;
    if (state.staticBackup) {
      $('composer-input').placeholder = '挑個體驗任務';
    }
  }

  function renderTasks() {
    var ul = $('tasks');
    ul.textContent = '';
    state.scenarios.forEach(function (sc) {
      var li = document.createElement('li');
      var b = document.createElement('button');
      b.type = 'button'; b.className = 'task'; b.textContent = sc.prompt;
      b.addEventListener('click', function () {
        if (state.mode !== 'task') SE.setMode('task');
        SE.flow.runTask(sc);
      });
      li.appendChild(b); ul.appendChild(li);
    });
    if (!state.scenarios.length) {
      var li2 = document.createElement('li');
      li2.className = 'empty-note'; li2.textContent = '任務沒載進來，重新整理再試一次';
      ul.appendChild(li2);
    }
  }

  SE.setMode = function (mode) {
    if (state.busy) return;
    state.mode = mode;
    document.documentElement.dataset.view = mode;
    radio($('mode'), 'mode', mode);
    SE.thread.clear(); SE.flow.resetPet();
    renderEmpty();
  };

  SE.setObserver = function (on) {
    state.observer = !!on;
    var sw = $('observer-switch');
    sw.setAttribute('aria-checked', String(state.observer));
    $('observer-state').textContent = state.observer ? '開' : '關';
    document.documentElement.dataset.observer = state.observer ? 'on' : 'off';
    if (!state.observer && SE.flow && SE.flow.cancelObserver) SE.flow.cancelObserver();
    if (SE.pet && SE.pet.setSleeping) SE.pet.setSleeping(!state.observer);
    if (!state.observer) SE.thread.unhighlight();
  };

  function submit() {
    var input = $('composer-input');
    var msg = input.value.trim();
    if (!msg || state.busy || state.mode === 'native') return;
    if (state.mode === 'task') {
      if (!state.live) {
        $('chat-hint').hidden = false;
        $('chat-hint').textContent = state.staticBackup
          ? '離線模式只播預錄示範，先從上面挑一個體驗任務'
          : '自由對話暫時沒開，先從上面挑一個體驗任務';
        return;
      }
      SE.setMode('chat');
    }
    input.value = ''; autosize();
    $('empty').hidden = true;
    SE.flow.sendChat(msg);
  }

  function autosize() {
    var t = $('composer-input');
    t.style.setProperty('height', 'auto');
    t.style.setProperty('height', Math.min(t.scrollHeight, 160) + 'px');
  }

  function trackComposerHeight() {
    var c = $('composer');
    var set = function () { document.documentElement.style.setProperty('--composer-h', Math.ceil(c.getBoundingClientRect().height) + 'px'); };
    set();
    if (window.ResizeObserver) new ResizeObserver(set).observe(c);
  }

  // 外觀切換：整頁主題與桌寵皮膚同步，並記進自訂設定
  SE.applySkin = function (k, persist) {
    k = k === 'tui' ? 'tui' : '2d';
    radio($('skin'), 'skin', k);
    SE.pet.setSkin(k);
    if (persist !== false && SE.custom) SE.custom.saveSkin(k);
  };

  function wireControls() {
    wireRadio($('mode'), 'mode', function (m) { if (m !== state.mode) SE.setMode(m); });
    if ($('chat-fallback-btn')) $('chat-fallback-btn').addEventListener('click', function () { SE.setMode('task'); });
    wireRadio($('skin'), 'skin', function (k) { SE.applySkin(k); });
    $('observer-switch').addEventListener('click', function () { SE.setObserver(!state.observer); });
    $('voice').addEventListener('change', function (e) {
      state.voice = e.target.value;
      var bubble = $('pet-bubble');
      if (state.signal && !bubble.hidden) {
        SE.pet.say(SE.flow.hook(state.signal), { kind: state.signal.mood === 'alert' ? 'alert' : 'curious', interactive: true, sticky: state.signal.mood === 'alert' });
      } else if (state.murmur && !bubble.hidden && bubble.dataset.kind === 'murmur' && SE.flow.murmurLine) {
        SE.pet.say(SE.flow.murmurLine(state.murmur), { kind: 'murmur', interactive: false, ms: 4500 });
      }
    });
    $('composer').addEventListener('submit', function (e) { e.preventDefault(); submit(); });
    $('composer-input').addEventListener('input', autosize);
    $('composer-input').addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); submit(); }
    });
  }

  function boot() {
    state = SE.state;
    document.documentElement.dataset.view = state.mode;
    SE.thread.init();
    SE.flowInit();
    SE.pet.init({ onOpen: function () { SE.flow.onPetOpen(); } });
    SE.drawer.init({
      getSession: function () { return state.session; },
      getToken: function () { return state.token; },
      getSessionGen: function () { return SE.flow.sessionGen(); }
    });
    wireControls();
    if (SE.custom) SE.custom.init();
    trackComposerHeight();
    state.onChange = renderEmpty;
    renderEmpty();

    var voice = $('voice'); state.voice = voice.value;
    var staticMeta = typeof document.querySelector === 'function'
      ? document.querySelector('meta[name="sideeye-static-bundle"]')
      : null;
    var bundleUrl = staticMeta && staticMeta.getAttribute('content');
    var initPromise;
    if (bundleUrl) {
      state.staticBackup = true;
      state.live = false;
      renderEmpty();
      initPromise = fetch(bundleUrl, { cache: 'no-cache', credentials: 'same-origin' })
        .then(function (r) {
          if (!r.ok) throw new Error('static bundle');
          return r.json();
        })
        .then(function (bundle) {
          SE.flow.initStaticBundle(bundle);
          state.scenarios = (bundle && bundle.scenarios) || [];
          renderTasks(); renderEmpty();
          return SE.pet.loadManifest(bundle ? bundle.character : null);
        })
        .catch(function () {
          state.scenarios = [];
          renderTasks(); renderEmpty();
        });
    } else {
      initPromise = Promise.all([SE.api('/api/status'), SE.api('/api/scenarios'), SE.api('/api/character')]).then(function (r) {
        state.live = !!(r[0].ok && r[0].data.live_chat_enabled);
        if (r[0].ok && SE.native) {
          SE.native.renderMedia(r[0].data.media_available);
          SE.native.renderInstall(r[0].data.releases_available);
        }
        state.scenarios = r[1].ok ? r[1].data.scenarios || [] : [];
        var manifest = r[2].ok ? r[2].data : null;
        renderTasks(); renderEmpty();
        return SE.pet.loadManifest(manifest);
      });
    }
    initPromise.then(function () {
      if (!state.observer) {
        SE.pet.setSleeping(true);
      } else if (!state.busy && !state.signal && !$('thread').children.length) {
        var greet = {
          gremlin: '我在右下角盯場喔，它偷懶我馬上喊你',
          dry_wit: '我在右下角就位了，放它跑吧，出包我會叫你',
          mentor: '我在右下角跟著看，有漏掉的風險會提醒你'
        };
        SE.pet.say(greet[state.voice] || greet.dry_wit, { ms: 4800, corner: true, kind: 'greet', interactive: false });
      }
    });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot); else boot();
})();
