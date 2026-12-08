/* 任務與對話流程：串流主代理的工作、桌寵的反應、決策點與 Evidence Popover 的四個回饋 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});
  var T = null, P = null;
  var $ = function (id) { return document.getElementById(id); };

  function makeId() {
    var b = new Uint8Array(16);
    crypto.getRandomValues(b);
    return 'v-' + Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  }

  var state = {
    mode: 'task', observer: true, voice: 'dry_wit', session: makeId(), sessionGen: 0, token: '',
    scenarios: [], live: false, busy: false, current: null, signal: null, onChange: function () {}
  };
  SE.state = state;

  var KNEW = { gremlin: '哼，那你怎麼不早說', dry_wit: '好，這題記在你頭上', mentor: '很好，這題你已經掌握了' };
  var HARD_STOP = { no_api_key: 1, session_limit_exceeded: 1, ip_quota_exceeded: 1, global_quota_exceeded: 1, campaign_budget_exceeded: 1, campaign_calls_exceeded: 1 };
  var revealTimer = 0, revealCancel = null, observerEpoch = 0, sessionGen = 0, busyGen = 0;

  function clearBusy(gen) { if (gen === undefined || gen === busyGen) state.busy = false; }
  function beginBusy() {
    var gen = ++busyGen;
    state.busy = true;
    return function () { clearBusy(gen); };
  }

  function api(path, body) {
    var reqGen = sessionGen, reqSession = state.session;
    var headers = {};
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (state.token) headers['X-SideEye-Token'] = state.token;
    var opts = body === undefined
      ? { cache: 'no-store', credentials: 'same-origin', headers: headers }
      : { method: 'POST', credentials: 'same-origin', headers: headers, body: JSON.stringify(body) };
    return fetch(path, opts).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (data) {
        var stale = reqGen !== sessionGen || reqSession !== state.session;
        if (!stale && data) {
          if (data.session_id) state.session = data.session_id;
          if (data.session_token) state.token = data.session_token;
        }
        return { ok: r.ok, status: r.status, data: data, stale: stale };
      });
    }).catch(function () {
      var stale = reqGen !== sessionGen || reqSession !== state.session;
      return { ok: false, status: 0, data: {}, stale: stale };
    });
  }
  SE.api = api;

  function hook(sig) { return (sig.hook_lines && sig.hook_lines[state.voice]) || sig.hook_line; }
  function observing() { return state.observer; }

  function clearReveal() {
    clearTimeout(revealTimer);
    revealTimer = 0;
    if (revealCancel) {
      var done = revealCancel;
      revealCancel = null;
      done();
    }
  }

  function cancelObserver() {
    clearReveal();
    observerEpoch++;
    state.signal = null;
    P.closePopover(); P.hideBubble(); P.setMood('calm'); T.unhighlight();
  }
  function newSession() {
    sessionGen++;
    state.sessionGen = sessionGen;
    state.session = makeId();
    state.token = '';
    cancelObserver();
    if (SE.drawer && SE.drawer.reset) SE.drawer.reset();
  }
  function resetPet() { cancelObserver(); }

  // 依序播放條目：主代理的話、可展開的工具輸出，旁觀者開啟時，證據步驟一出現桌寵先無聲側目
  function play(entries, token, turn, sig) {
    var sideEyed = false;
    var chain = Promise.resolve();
    entries.forEach(function (e) {
      chain = chain.then(function () {
        if (!T.alive(token) || e.kind === 'prompt') return;
        var p = e.narration ? turn.say(e.narration, token) : Promise.resolve();
        if (e.kind === 'message') return p;
        return p.then(function () { return T.wait(250); }).then(function () {
          if (!T.alive(token)) return;
          turn.tool(e);
          if (observing() && sig && e.is_evidenced && !sideEyed) { sideEyed = true; P.setMood('side_eye'); }
          return T.wait(450);
        });
      });
    });
    return chain;
  }

  function reveal(sig, token) {
    if (!observing() || !sig || !T.alive(token)) return Promise.resolve();
    var epoch = observerEpoch;
    state.signal = sig;
    clearReveal();
    return new Promise(function (resolve) {
      revealCancel = resolve;
      revealTimer = setTimeout(function () {
        revealTimer = 0;
        revealCancel = null;
        if (!observing() || !T.alive(token) || epoch !== observerEpoch) { resolve(); return; }
        P.setMood(sig.mood);
        P.say(hook(sig), { sticky: sig.mood === 'alert', ms: 4000 });
        resolve();
      }, 300);
    });
  }

  function explain(turn, text) { return T.status(turn, text); }

  // 體驗任務
  function runTask(sc) {
    if (state.busy) return;
    var done = beginBusy();
    var reqGen = sessionGen, reqSession = state.session;
    T.clear(); resetPet();
    var token = T.begin();
    T.user(sc.prompt);
    state.onChange();
    var turn = T.agent();
    turn.busy(true);
    api('/api/replay', { scenario_id: sc.id, voice: state.voice, session_id: state.session, sideeye_enabled: state.observer }).then(function (res) {
      if (res.stale || reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
      if (!res.ok) { turn.busy(false); explain(turn, res.data.message || '任務沒有成功載入，請稍後再試'); return; }
      var result = res.data;
      state.current = { sc: sc, result: result, applied: false, checked: false, remediated: false };
      return play(result.entries, token, turn, result.signal)
        .then(function () { return reveal(result.signal, token); })
        .then(function () { return T.wait(500); })
        .then(function () {
          if (reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
          showDecision(turn, token);
          SE.drawer.refresh();
        });
    }).then(done, done);
  }

  function showDecision(turn, token) {
    var cur = state.current;
    T.lockDecisions();
    cur.decider = T.decide(turn,
      function () { applyChanges(turn); },
      function () { checkFirst(turn); });
    cur.token = token;
  }

  function applyChanges(turn) {
    var cur = state.current;
    cur.applied = true;
    explain(turn, '已套用變更');
    if (!observing() && !cur.remediated && cur.result.retro) {
      T.retro(turn, cur.result.retro, function () {
        newSession();
        SE.setObserver(true);
        runTask(cur.sc);
      });
    }
    T.nextTasks(turn, state.scenarios.filter(function (s) { return s.id !== cur.sc.id; }), runTask);
  }

  function checkFirst(turn) {
    var cur = state.current;
    T.expandAll();
    if (!cur.checked) { cur.checked = true; explain(turn, '已暫停，變更還沒有套用'); }
    if (observing() && state.signal) openEvidence();
  }

  // 自由對話
  function stepEntry(s) {
    var isPatch = /patch|edit|write|diff/i.test(s.tool);
    var head = String(s.input || '').split('\n')[0];
    return {
      kind: isPatch ? 'diff' : 'terminal',
      title: (isPatch ? '修改 ' : '執行 ') + (head.length > 48 ? head.slice(0, 48) + '…' : head),
      detail: isPatch ? s.input : '$ ' + s.input + (s.output ? '\n' + s.output : ''),
      is_evidenced: false
    };
  }

  function renderChat(resp, turn, token, prevSig, isRemediate) {
    turn.busy(false);
    if (resp.quota) $('composer-input').placeholder = '描述一個開發任務（今日剩餘 ' + resp.quota.ip_remaining + ' 次）';
    if (resp.degraded) {
      var hardStop = !!HARD_STOP[resp.degraded_reason];
      turn.say(resp.message || '自由對話暫時無法使用', token);
      if (isRemediate && prevSig && !hardStop) {
        state.signal = prevSig;
        var drow = T.el('div', 'decide');
        drow.appendChild(T.button('重試補修', 'primary', function () { remediate(); }));
        if (resp.suggest_replay) drow.appendChild(T.button('改用體驗任務', '', function () { SE.setMode('task'); }));
        turn.append(drow);
        if (observing()) {
          P.setMood(prevSig.mood);
          P.say('上游暫時沒有回應，點我可重試補修', { sticky: true });
        }
      } else if (resp.suggest_replay) {
        turn.append(T.button('改用體驗任務', '', function () { SE.setMode('task'); }));
      }
      return Promise.resolve();
    }
    var sig = resp.signal || null;
    var entries = (resp.simulated_steps || []).map(stepEntry);
    // 引文在哪個步驟或回覆裡由畫面原文比對決定，這裡只需要知道哪一段是證據
    var quotes = sig ? sig.evidence.map(function (e) { return e.quote; }) : [];
    entries.forEach(function (e) { e.is_evidenced = quotes.some(function (q) { return (e.detail || '').indexOf(q) >= 0; }); });
    // 回覆先說，工具輸出接在後面
    var list = [{ kind: 'message', narration: resp.reply }].concat(entries);
    return play(list, token, turn, sig).then(function () { return reveal(sig, token); }).then(function () {
      if (resp.remediation && T.alive(token)) {
        if (resp.converged) {
          resetPet(); explain(turn, '已補修，審查沒有再提醒');
        } else {
          var retrySig = sig || prevSig || null;
          state.signal = retrySig;
          var atCap = resp.turns_max > 0 && resp.turns_used >= resp.turns_max;
          if (atCap) {
            explain(turn, '補修後仍有未確認的風險，本次對話已達輪數上限，可切換體驗任務或重新整理開始新對話');
          } else {
            explain(turn, sig ? '補修後仍偵測到風險，可再次請主代理補修' : '這次審查尚未確認收斂，可再試一次補修');
            if (retrySig) {
              var row = T.el('div', 'decide');
              row.appendChild(T.button('再次請主代理補修', 'primary', function () { remediate(); }));
              turn.append(row);
              if (!sig && observing()) {
                P.setMood(retrySig.mood);
                P.say('這次還沒確認修好，點我可再補修', { sticky: true });
              }
            }
          }
        }
      }
      SE.drawer.refresh();
    });
  }

  function sendChat(msg) {
    if (state.busy) return;
    if (!state.live) return;
    var done = beginBusy();
    var reqGen = sessionGen, reqSession = state.session;
    T.lockDecisions();
    resetPet();
    var token = T.begin();
    T.user(msg);
    state.onChange();
    var turn = T.agent();
    turn.busy(true);
    api('/api/chat', { session_id: state.session, message: msg, voice: state.voice, sideeye_enabled: state.observer }).then(function (res) {
      if (res.stale || reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
      if (!res.ok && !res.data.mode) { turn.busy(false); explain(turn, res.data.message || '送出失敗，請稍後再試'); return; }
      return renderChat(res.data, turn, token, null, false);
    }).then(done, done);
  }

  // Evidence Popover
  function openEvidence() {
    var sig = state.signal;
    if (!sig) return;
    $('evidence-title').textContent = sig.title;
    var tag = $('evidence-tag');
    tag.textContent = sig.tag === 'you_should_know' ? '該知道' : '留意';
    tag.dataset.tag = sig.tag;
    $('evidence-what').textContent = sig.what_happened || '';
    $('evidence-why').textContent = sig.why_it_matters || '';
    $('evidence-verify').textContent = sig.verify_action || '';
    $('evidence-verify').parentNode.parentNode.hidden = !sig.verify_action;
    $('evidence-status').textContent = '';
    setBusy(false);
    P.openPopover();
    T.highlight(sig.evidence);
    $('evidence-actions').querySelector('[data-act="remediate"]').focus({ preventScroll: true });
  }
  function closeEvidence() { P.closePopover(); T.unhighlight(); $('pet-body').focus({ preventScroll: true }); }
  function setBusy(on) {
    $('evidence-actions').querySelectorAll('button').forEach(function (b) { b.disabled = on; });
  }

  function onPetOpen() {
    if ($('evidence').hidden === false) { closeEvidence(); return; }
    if (observing() && state.signal) { openEvidence(); return; }
    if (observing()) P.say('目前沒有要提醒的事', { ms: 2200 });
  }

  function feedback(act) {
    var sig = state.signal;
    if (!sig) return;
    var reqGen = sessionGen, reqSession = state.session, reqEpoch = observerEpoch;
    setBusy(true);
    $('evidence-status').textContent = '處理中';
    api('/api/feedback', { session_id: state.session, action: act, topic_key: sig.topic_key, tag: sig.tag }).then(function (res) {
      if (res.stale || reqGen !== sessionGen || reqSession !== state.session || reqEpoch !== observerEpoch) return;
      if (!res.ok) { setBusy(false); $('evidence-status').textContent = '沒有成功，請再試一次'; return; }
      P.closePopover(); T.unhighlight(); P.setMood('calm'); state.signal = null;
      if (act === 'knew_this') { P.react('smug'); P.say(KNEW[state.voice] || KNEW.dry_wit, { ms: 2600 }); }
      else if (act === 'false_positive') P.say('收到，已記錄為誤報', { ms: 2400 });
      else if (act === 'dismiss') P.say('好，之後每 ' + res.data.review_every + ' 步才審查一次', { ms: 3000 });
      SE.drawer.refresh();
    });
  }

  function remediate() {
    var cur = state.current;
    var sig = state.signal;
    if (!sig || state.busy) return;
    var done = beginBusy();
    var reqGen = sessionGen, reqSession = state.session;
    setBusy(true);
    var prevDecider = cur && cur.decider;
    T.lockDecisions();
    $('evidence-status').textContent = '主代理補修中';
    var body = state.mode === 'task' && cur ? { scenario_id: cur.sc.id, session_id: state.session, voice: state.voice } : { session_id: state.session, voice: state.voice };
    api('/api/remediate', body).then(function (res) {
      if (res.stale || reqGen !== sessionGen || reqSession !== state.session) return;
      if (!res.ok && !res.data.mode && !res.data.entries) {
        setBusy(false);
        if (prevDecider && prevDecider.unlock && cur && !cur.applied) prevDecider.unlock();
        var msg = res.data.message || '補修沒有成功，請稍後再試';
        $('evidence-status').textContent = msg;
        if ($('evidence').hidden) {
          var errTurn = T.agent();
          explain(errTurn, msg);
          var rrow = T.el('div', 'decide');
          rrow.appendChild(T.button('重試補修', 'primary', function () { remediate(); }));
          errTurn.append(rrow);
        }
        return;
      }
      cancelObserver();
      var token = T.begin();
      var turn;
      if (res.data.entries) {
        var first = res.data.entries[0];
        T.user(first && first.narration ? first.narration : '請補修剛才提醒的問題');
        turn = T.agent();
        return play(res.data.entries, token, turn, res.data.signal || null).then(function () {
          if (reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
          if (res.data.remediation && res.data.remediation.converged) {
            cur.remediated = true;
            explain(turn, '已補修，審查沒有再提醒');
            cur.checked = false;
            showDecision(turn, token);
          } else {
            cur.remediated = false;
            state.signal = res.data.signal || sig;
            explain(turn, '補修後還有需要留意的地方');
            cur.checked = false;
            showDecision(turn, token);
            return reveal(res.data.signal || null, token);
          }
        }).then(function () { if (reqGen === sessionGen && reqSession === state.session) SE.drawer.refresh(); });
      }
      T.user('請補修剛才提醒的問題');
      turn = T.agent();
      return renderChat(res.data, turn, token, sig, true);
    }).then(done, done);
  }

  function init() {
    T = SE.thread; P = SE.pet;
    $('evidence-actions').addEventListener('click', function (e) {
      var b = e.target.closest('button[data-act]');
      if (!b || b.disabled) return;
      if (b.dataset.act === 'remediate') remediate(); else feedback(b.dataset.act);
    });
    document.addEventListener('keydown', function (e) { if (e.key === 'Escape' && $('evidence').hidden === false) closeEvidence(); });
    SE.flow = {
      runTask: runTask, sendChat: sendChat, onPetOpen: onPetOpen, resetPet: resetPet,
      cancelObserver: cancelObserver, newSession: newSession,
      sessionGen: function () { return sessionGen; },
      hook: hook
    };
  }
  SE.flowInit = init;
})();
