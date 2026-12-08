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
    $('empty').hidden = has;
    $('tasks').hidden = state.mode !== 'task';
    var hint = $('chat-hint');
    var fallback = $('chat-fallback');
    if (state.mode === 'chat' && !state.live) {
      hint.hidden = false;
      hint.textContent = state.staticBackup
        ? '靜態備援模式：目前提供免後端預錄示範回放，無法呼叫即時模型'
        : '自由對話目前沒有開放，請改用體驗任務';
      if (fallback) fallback.hidden = !state.staticBackup;
    } else {
      hint.hidden = true;
      if (fallback) fallback.hidden = true;
    }
    $('composer-input').disabled = state.mode === 'chat' && !state.live;
    $('composer-send').disabled = $('composer-input').disabled;
    if (state.staticBackup) {
      $('composer-input').placeholder = '靜態備援模式：請切換至體驗任務選取預錄劇本';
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
      li2.className = 'empty-note'; li2.textContent = '任務清單沒有載入，重新整理後再試';
      ul.appendChild(li2);
    }
  }

  SE.setMode = function (mode) {
    if (state.busy) return;
    state.mode = mode;
    radio($('mode'), 'mode', mode);
    SE.thread.clear(); SE.flow.resetPet();
    renderEmpty();
  };

  SE.setObserver = function (on) {
    state.observer = !!on;
    var sw = $('observer-switch');
    sw.setAttribute('aria-checked', String(state.observer));
    $('observer-state').textContent = state.observer ? '開' : '關';
    if (!state.observer && SE.flow && SE.flow.cancelObserver) SE.flow.cancelObserver();
    if (SE.pet && SE.pet.setSleeping) SE.pet.setSleeping(!state.observer);
    if (!state.observer) SE.thread.unhighlight();
  };

  function submit() {
    var input = $('composer-input');
    var msg = input.value.trim();
    if (!msg || state.busy) return;
    if (state.mode === 'task') {
      if (!state.live) {
        $('chat-hint').hidden = false;
        $('chat-hint').textContent = state.staticBackup
          ? '靜態備援模式：目前提供免後端預錄示範回放，無法呼叫即時模型，請從上方選一個體驗任務'
          : '自由對話目前沒有開放，請從上方選一個體驗任務';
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

  function wireControls() {
    wireRadio($('mode'), 'mode', function (m) { if (m !== state.mode) SE.setMode(m); });
    if ($('chat-fallback-btn')) $('chat-fallback-btn').addEventListener('click', function () { SE.setMode('task'); });
    wireRadio($('skin'), 'skin', function (k) {
      radio($('skin'), 'skin', k);
      SE.drawer.setSkinKind(SE.pet.setSkin(k));
    });
    $('observer-switch').addEventListener('click', function () { SE.setObserver(!state.observer); });
    $('voice').addEventListener('change', function (e) {
      state.voice = e.target.value;
      if (state.signal && !$('pet-bubble').hidden) SE.pet.say(SE.flow.hook(state.signal), { sticky: state.signal.mood === 'alert' });
    });
    $('composer').addEventListener('submit', function (e) { e.preventDefault(); submit(); });
    $('composer-input').addEventListener('input', autosize);
    $('composer-input').addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); submit(); }
    });
  }

  function boot() {
    state = SE.state;
    SE.thread.init();
    SE.flowInit();
    SE.pet.init({ onOpen: function () { SE.flow.onPetOpen(); } });
    SE.drawer.init({
      getSession: function () { return state.session; },
      getToken: function () { return state.token; },
      getSessionGen: function () { return SE.flow.sessionGen(); }
    });
    wireControls();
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
        state.scenarios = r[1].ok ? r[1].data.scenarios || [] : [];
        var manifest = r[2].ok ? r[2].data : null;
        renderTasks(); renderEmpty();
        return SE.pet.loadManifest(manifest);
      });
    }
    initPromise.then(function () {
      SE.drawer.setSkinKind(SE.pet.skinKind());
      if (!state.observer) {
        SE.pet.setSleeping(true);
      } else if (!state.busy && !state.signal && !$('thread').children.length) {
        var greet = {
          gremlin: '我在右下角盯著喔，你先忙',
          dry_wit: '我在右下角看著，有事會叫你',
          mentor: '我在右下角看著，需要時會提醒你'
        };
        SE.pet.say(greet[state.voice] || greet.dry_wit, { ms: 4800 });
      }
    });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot); else boot();
})();
