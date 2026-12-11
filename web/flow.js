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
    scenarios: [], live: false, staticBackup: false, busy: false, current: null, signal: null, murmur: null, onChange: function () {}
  };
  SE.state = state;

  var KNEW = { gremlin: '哼，早知道還不先講', dry_wit: '行，這題算你心裡有數', mentor: '了解，這項我之後不再打擾' };
  var HARD_STOP = { no_api_key: 1, no_omp: 1, session_limit_exceeded: 1, ip_quota_exceeded: 1, global_quota_exceeded: 1, campaign_budget_exceeded: 1, campaign_calls_exceeded: 1 };
  var BACKOFF_STEPS = [6, 10, 16];
  var revealTimer = 0, revealCancel = null, observerEpoch = 0, sessionGen = 0, busyGen = 0;
  var staticBundle = null, staticSession = null;

  function normalizeKey(s) { return String(s || '').trim().replace(/\s+/g, ' ').toLowerCase(); }
  function cloneJSON(v) { return v === undefined || v === null ? v : JSON.parse(JSON.stringify(v)); }

  function resetStaticSession() {
    staticSession = {
      suppressed: [],
      dismissLevel: 0,
      reviewEvery: BACKOFF_STEPS[0],
      pendingSteps: 0,
      feedback: {},
      trace: null
    };
  }

  function initStaticBundle(bundle) {
    staticBundle = bundle || null;
    state.staticBackup = !!staticBundle;
    if (bundle && Array.isArray(bundle.backoff_steps) && bundle.backoff_steps.length === 3) {
      BACKOFF_STEPS = bundle.backoff_steps.slice();
    }
    resetStaticSession();
  }

  function applyVoiceToReplay(res, trace, voice) {
    if (!res) return;
    res.voice = voice;
    if (res.signal) {
      if (res.signal.hook_lines && res.signal.hook_lines[voice]) {
        res.signal.hook_line = res.signal.hook_lines[voice];
      }
      if (trace && trace.signal) {
        trace.signal.hook_line = res.signal.hook_line;
      }
    }
    if (res.murmurs && res.murmurs[voice]) {
      res.murmur = res.murmurs[voice];
    }
  }

  function getStaticSnapshot() {
    if (!staticBundle) return null;
    if (!staticSession) resetStaticSession();
    return {
      session_id: state.session,
      suppressed_topics: staticSession.suppressed.slice(),
      backoff_level: staticSession.dismissLevel,
      review_every: staticSession.reviewEvery,
      backoff_steps: BACKOFF_STEPS.slice(),
      feedback: cloneJSON(staticSession.feedback),
      trace: cloneJSON(staticSession.trace)
    };
  }

  function handleStaticAPI(path, body, reqGen, reqSession) {
    return Promise.resolve().then(function () {
      var stale = reqGen !== sessionGen || reqSession !== state.session;
      if (!staticSession) resetStaticSession();
      var req = body || {};
      var voice = req.voice || state.voice || 'dry_wit';

      if (path === '/api/replay') {
        var scData = staticBundle.replays && staticBundle.replays[req.scenario_id];
        if (!scData || !scData.observe_on) {
          return { ok: false, status: 400, data: { error: 'invalid_scenario', message: '找不到劇本 ' + (req.scenario_id || '') }, stale: stale };
        }
        var observe = req.sideeye_enabled !== undefined ? !!req.sideeye_enabled : (req.observe !== undefined ? !!req.observe : true);
        if (!observe) {
          var offEntry = scData.observe_off || scData.observe_on;
          var offRes = cloneJSON(offEntry.result);
          applyVoiceToReplay(offRes, null, voice);
          if (!stale) staticSession.trace = null;
          return { ok: true, status: 200, data: offRes, stale: stale };
        }
        var base = scData.observe_on;
        var steps = (base.result && base.result.telemetry && base.result.telemetry.steps_locked) || 0;
        var sigKey = (base.result && base.result.signal && normalizeKey(base.result.signal.topic_key)) || '';
        var chosen = base;
        var nextPending = 0;
        if (sigKey && staticSession.suppressed.indexOf(sigKey) >= 0 && scData.observe_on_suppressed) {
          chosen = scData.observe_on_suppressed;
          nextPending = 0;
        } else if (staticSession.reviewEvery > BACKOFF_STEPS[0] && (staticSession.pendingSteps + steps) < staticSession.reviewEvery && scData.observe_on_backoff) {
          chosen = scData.observe_on_backoff;
          nextPending = staticSession.pendingSteps + steps;
        }
        var onRes = cloneJSON(chosen.result);
        var onTrace = cloneJSON(chosen.trace || null);
        applyVoiceToReplay(onRes, onTrace, voice);
        if (req.sensitivity === 'conservative') {
          delete onRes.murmur;
          delete onRes.murmurs;
        }
        if (!stale) {
          staticSession.pendingSteps = nextPending;
          staticSession.trace = onTrace;
        }
        return { ok: true, status: 200, data: onRes, stale: stale };
      }

      if (path === '/api/remediate') {
        var fixData = req.scenario_id && staticBundle.replays && staticBundle.replays[req.scenario_id];
        if (!fixData || !fixData.remediate) {
          return { ok: false, status: 409, data: { error: 'nothing_to_fix', message: '這個任務沒有需要補修的問題' }, stale: stale };
        }
        var fixRes = cloneJSON(fixData.remediate.result);
        var fixTrace = cloneJSON(fixData.remediate.trace || null);
        applyVoiceToReplay(fixRes, fixTrace, voice);
        if (req.sensitivity === 'conservative') {
          delete fixRes.murmur;
          delete fixRes.murmurs;
        }
        if (!stale) {
          staticSession.pendingSteps = 0;
          staticSession.trace = fixTrace;
        }
        return { ok: true, status: 200, data: fixRes, stale: stale };
      }

      if (path === '/api/feedback') {
        var act = req.action;
        if (act !== 'archive' && act !== 'knew_this' && act !== 'false_positive' && act !== 'dismiss') {
          return { ok: false, status: 400, data: { error: 'invalid_action', message: '不支援的回饋動作' }, stale: stale };
        }
        if (act === 'knew_this') {
          var key = normalizeKey(req.topic_key);
          var last = staticSession.trace && staticSession.trace.signal ? normalizeKey(staticSession.trace.signal.topic_key) : '';
          if (!key || key !== last) {
            return { ok: false, status: 409, data: { error: 'unknown_topic', message: '找不到對應的提醒主題' }, stale: stale };
          }
          if (!stale && staticSession.suppressed.indexOf(key) < 0) {
            staticSession.suppressed.push(key);
            staticSession.suppressed.sort();
          }
        }
        if (!stale) {
          if (act === 'dismiss' && staticSession.dismissLevel < BACKOFF_STEPS.length - 1) {
            staticSession.dismissLevel++;
            staticSession.reviewEvery = BACKOFF_STEPS[staticSession.dismissLevel];
          }
          staticSession.feedback[act] = (staticSession.feedback[act] || 0) + 1;
        }
        return {
          ok: true,
          status: 200,
          data: {
            recorded: true,
            action: act,
            suppressed_topics: staticSession.suppressed.slice(),
            backoff_level: staticSession.dismissLevel,
            review_every: staticSession.reviewEvery
          },
          stale: stale
        };
      }

      return {
        ok: false,
        status: 503,
        data: {
          mode: 'degraded',
          degraded: true,
          degraded_reason: 'static_backup',
          message: '離線模式只播預錄示範，自由對話要連上伺服器才能用',
          suggest_replay: true
        },
        stale: stale
      };
    });
  }

  function clearBusy(gen) { if (gen === undefined || gen === busyGen) state.busy = false; }
  function beginBusy() {
    var gen = ++busyGen;
    state.busy = true;
    return function () { clearBusy(gen); };
  }

  function api(path, body) {
    var reqGen = sessionGen, reqSession = state.session;
    if (staticBundle) return handleStaticAPI(path, body, reqGen, reqSession);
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

  // 即時對話走 NDJSON 串流：每一行是 text / step / mood / files / done 事件
  // 回合在送出任何事件前就降級時，伺服器回一般 JSON（含正確狀態碼），這裡一併處理
  function apiStream(path, body, onEvent) {
    var reqGen = sessionGen, reqSession = state.session;
    var headers = { 'Content-Type': 'application/json' };
    if (state.token) headers['X-SideEye-Token'] = state.token;
    function finish(r, data) {
      var stale = reqGen !== sessionGen || reqSession !== state.session;
      if (!stale && data) {
        if (data.session_id) state.session = data.session_id;
        if (data.session_token) state.token = data.session_token;
      }
      return { ok: r.ok, status: r.status, data: data || {}, stale: stale };
    }
    return fetch(path + '?stream=1', { method: 'POST', credentials: 'same-origin', headers: headers, body: JSON.stringify(body) }).then(function (r) {
      var ct = r.headers.get('Content-Type') || '';
      if (ct.indexOf('application/x-ndjson') < 0 || !r.body || !r.body.getReader) {
        return r.json().catch(function () { return {}; }).then(function (data) { return finish(r, data); });
      }
      var reader = r.body.getReader(), dec = new TextDecoder(), buf = '', result = null;
      function handle(line) {
        if (!line.trim()) return;
        var ev;
        try { ev = JSON.parse(line); } catch (e) { return; }
        if (ev.event === 'done') result = ev.result || {};
        else onEvent(ev);
      }
      function pump() {
        return reader.read().then(function (chunk) {
          if (chunk.done) { buf += dec.decode(); handle(buf); return finish(r, result || { degraded: true, mode: 'degraded', degraded_reason: 'upstream_unavailable', suggest_replay: true, message: '串流中斷，請稍後再試' }); }
          buf += dec.decode(chunk.value, { stream: true });
          var lines = buf.split('\n');
          buf = lines.pop();
          lines.forEach(handle);
          return pump();
        });
      }
      return pump();
    }).catch(function () {
      var stale = reqGen !== sessionGen || reqSession !== state.session;
      return { ok: false, status: 0, data: {}, stale: stale };
    });
  }

  function hook(sig) { return (sig.hook_lines && sig.hook_lines[state.voice]) || sig.hook_line; }
  function murmurLine(m) { return (m && m.murmurs && m.murmurs[state.voice]) || (m && m.text) || ''; }
  function currentSensitivity() { return SE.custom && SE.custom.sensitivity ? SE.custom.sensitivity() : 'balanced'; }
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
    state.murmur = null;
    P.closePopover(); P.hideBubble(); P.setMood('calm'); T.unhighlight();
  }
  function newSession() {
    sessionGen++;
    state.sessionGen = sessionGen;
    state.session = makeId();
    state.token = '';
    if (staticBundle) resetStaticSession();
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
    state.murmur = null;
    clearReveal();
    return new Promise(function (resolve) {
      revealCancel = resolve;
      revealTimer = setTimeout(function () {
        revealTimer = 0;
        revealCancel = null;
        if (!observing() || !T.alive(token) || epoch !== observerEpoch) { resolve(); return; }
        P.setMood(sig.mood);
        P.say(hook(sig), { kind: sig.mood === 'alert' ? 'alert' : 'curious', interactive: true, sticky: sig.mood === 'alert', ms: 4000 });
        if (SE.drawer && SE.drawer.record) {
          SE.drawer.record({
            topic_key: sig.topic_key,
            title: sig.title,
            hook_line: hook(sig),
            attribution: sig.attribution,
            status: '待確認'
          });
        }
        resolve();
      }, 300);
    });
  }

  // 回合結束後的輕量角色點評：無警告點、約 4.5 秒淡出、不寫入判定紀錄、克制模式關閉
  function revealMurmur(text, murmurs, token) {
    if (!observing() || !text || state.signal || !T.alive(token)) return Promise.resolve();
    if (currentSensitivity() === 'conservative') return Promise.resolve();
    var epoch = observerEpoch;
    var payload = { text: text, murmurs: murmurs || null };
    state.murmur = payload;
    clearReveal();
    return new Promise(function (resolve) {
      revealCancel = resolve;
      revealTimer = setTimeout(function () {
        revealTimer = 0;
        revealCancel = null;
        if (!observing() || state.signal || !T.alive(token) || epoch !== observerEpoch) { resolve(); return; }
        if (P.murmur) P.murmur(murmurLine(payload), { ms: 4500 });
        resolve();
      }, 250);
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
    api('/api/replay', { scenario_id: sc.id, voice: state.voice, sensitivity: currentSensitivity(), session_id: state.session, sideeye_enabled: state.observer }).then(function (res) {
      if (res.stale || reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
      if (!res.ok) { turn.busy(false); explain(turn, res.data.message || '任務沒有成功載入，請稍後再試'); return; }
      var result = res.data;
      state.current = { sc: sc, result: result, applied: false, checked: false, remediated: false };
      return play(result.entries, token, turn, result.signal)
        .then(function () {
          if (result.signal) return reveal(result.signal, token);
          if (result.murmur) return revealMurmur(result.murmur, result.murmurs, token);
        })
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

  // 自由對話：真實 omp 的工具步驟（read / edit / write / grep / glob / run_tests）
  var TOOL_LABEL = { read: '讀取', grep: '搜尋', glob: '尋找檔案', run_tests: '執行測試', edit: '修改', write: '寫入' };
  function stepEntry(s) {
    var isPatch = s.tool === 'edit' || s.tool === 'write';
    var head = String(s.input || '').split('\n')[0];
    var label = (TOOL_LABEL[s.tool] || s.tool) + (head && s.tool !== 'run_tests' ? ' ' + (head.length > 48 ? head.slice(0, 48) + '…' : head) : '');
    var detail;
    if (isPatch) detail = s.diff || (s.output || s.input || '');
    else detail = '$ ' + (s.tool === 'run_tests' ? 'go test ./...' : s.tool + ' ' + (s.input || '')) + (s.output ? '\n' + s.output : '');
    return { kind: isPatch ? 'diff' : 'terminal', title: label, detail: detail, is_evidenced: false };
  }

  function renderChat(resp, turn, token, prevSig, isRemediate, streamed) {
    turn.busy(false);
    // 窄螢幕的輸入框被桌寵擠窄，剩餘次數放不進 placeholder 就不放
    if (resp.quota) $('composer-input').placeholder = window.matchMedia('(max-width: 640px)').matches ? '描述開發任務' : '描述開發任務（今日剩餘 ' + resp.quota.ip_remaining + ' 次）';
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
          P.say('那邊暫時沒回應，點我重試補修', { kind: prevSig.mood === 'alert' ? 'alert' : 'curious', interactive: true, sticky: true });
        }
      } else if (resp.suggest_replay) {
        turn.append(T.button('改用體驗任務', '', function () { SE.setMode('task'); }));
      }
      return Promise.resolve();
    }
    var sig = resp.signal || null;
    var entries = (resp.steps || []).map(stepEntry);
    // 引文在哪個步驟或回覆裡由畫面原文比對決定，這裡只需要知道哪一段是證據
    var quotes = sig ? sig.evidence.map(function (e) { return e.quote; }) : [];
    entries.forEach(function (e) { e.is_evidenced = quotes.some(function (q) { return (e.detail || '').indexOf(q) >= 0; }); });
    // 回覆先說，工具輸出接在後面
    var list = [{ kind: 'message', narration: resp.reply }].concat(entries);
    // 串流時文字與步驟已經即時畫好，只剩旁觀者的揭示
    var shown = streamed ? Promise.resolve() : play(list, token, turn, sig);
    return shown.then(function () {
      if (sig) return reveal(sig, token);
      if (!resp.remediation && resp.murmur) return revealMurmur(resp.murmur, null, token);
    }).then(function () {
      if (resp.remediation && T.alive(token)) {
        if (resp.converged) {
          if (prevSig && SE.drawer && SE.drawer.updateStatus) SE.drawer.updateStatus(prevSig.topic_key, '已修正');
          resetPet(); explain(turn, '已補修，審查沒有再提醒');
          if (resp.murmur) return revealMurmur(resp.murmur, null, token);
        } else {
          var retrySig = sig || prevSig || null;
          state.signal = retrySig;
          var atCap = resp.turns_max > 0 && resp.turns_used >= resp.turns_max;
          if (atCap) {
            explain(turn, '補修後還有沒確認的風險，這段對話的輪數用完了，改試體驗任務或重新整理再開一段');
          } else {
            explain(turn, sig ? '補修後還是有風險，可以再請主代理補修一次' : '這次沒能確認修好，可以再補修一次');
            if (retrySig) {
              var row = T.el('div', 'decide');
              row.appendChild(T.button('再次請主代理補修', 'primary', function () { remediate(); }));
              turn.append(row);
              if (!sig && observing()) {
                P.setMood(retrySig.mood);
                P.say('還沒確認修好，點我再補修一次', { kind: retrySig.mood === 'alert' ? 'alert' : 'curious', interactive: true, sticky: true });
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
    if (!state.live || state.staticBackup) return;
    var done = beginBusy();
    var reqGen = sessionGen, reqSession = state.session;
    T.lockDecisions();
    resetPet();
    var token = T.begin();
    T.user(msg);
    state.onChange();
    var turn = T.agent();
    turn.busy(true, '主代理工作中');
    var say = null, streamed = false;
    function onEvent(ev) {
      if (reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
      if (ev.event === 'text') {
        streamed = true;
        if (!say) { turn.busy(false); say = T.el('p', 'say'); say.dataset.kind = 'say'; turn.append(say); }
        say.textContent += ev.delta || '';
      } else if (ev.event === 'step' && ev.step) {
        streamed = true;
        turn.busy(false);
        say = null;
        turn.tool(stepEntry(ev.step));
      } else if (ev.event === 'mood' && observing() && ev.mood) {
        P.setMood(ev.mood);
      } else if (ev.event === 'files' && ev.files && ev.files.length) {
        say = null;
        explain(turn, '本輪變更 ' + ev.files.length + ' 個檔案：' + ev.files.map(function (f) { return f.path; }).join('、'));
      }
    }
    var chatBody = { session_id: state.session, message: msg, voice: state.voice, sideeye_enabled: state.observer };
    // 自訂口吻、靈敏度與專案紅線只在自由對話帶給後端，後端會再驗證一次
    var prefs = SE.custom ? SE.custom.chatPrefs() : {};
    Object.keys(prefs).forEach(function (k) { chatBody[k] = prefs[k]; });
    apiStream('/api/chat', chatBody, onEvent).then(function (res) {
      if (res.stale || reqGen !== sessionGen || reqSession !== state.session || !T.alive(token)) return;
      if (!res.ok && !res.data.mode) { turn.busy(false); explain(turn, res.data.message || '送出失敗，請稍後再試'); return; }
      return renderChat(res.data, turn, token, null, false, streamed);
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
    // 彈窗是短欄位，模型寫的句尾句號一併去掉
    var tidy = function (t) { return String(t || '').replace(/\u3002(?=\n|$)/g, ''); };
    $('evidence-what').textContent = tidy(sig.what_happened);
    var qs = (sig.evidence || []).slice(0, 2);
    var qd = $('evidence-quote');
    if (qd) {
      qd.textContent = '';
      qs.forEach(function (e) { var c = document.createElement('code'); c.textContent = e.quote; qd.appendChild(c); });
      qd.parentNode.hidden = !qs.length;
    }
    $('evidence-why').textContent = tidy(sig.why_it_matters);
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
    if (observing()) P.say('這輪暫時沒抓到包，我繼續看著', { kind: 'greet', interactive: false, ms: 2400 });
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
      var statusMap = { archive: '已歸檔', knew_this: '原本就知道', false_positive: '已標記誤報', dismiss: '已略過' };
      if (SE.drawer && SE.drawer.updateStatus) SE.drawer.updateStatus(sig.topic_key, statusMap[act] || act);
      if (act === 'knew_this') { P.react('smug'); P.say(KNEW[state.voice] || KNEW.dry_wit, { kind: 'greet', interactive: false, ms: 2600 }); }
      else if (act === 'false_positive') P.say('收到，這筆算我誤看，記下來了', { kind: 'greet', interactive: false, ms: 2400 });
      else if (act === 'dismiss') P.say('好，退遠一點，之後每 ' + res.data.review_every + ' 步再看', { kind: 'greet', interactive: false, ms: 3000 });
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
    var body = state.mode === 'task' && cur
      ? { scenario_id: cur.sc.id, session_id: state.session, voice: state.voice, sensitivity: currentSensitivity() }
      : { session_id: state.session, voice: state.voice };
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
            if (SE.drawer && SE.drawer.updateStatus) SE.drawer.updateStatus(sig.topic_key, '已修正');
            explain(turn, '已補修，審查沒有再提醒');
            cur.checked = false;
            showDecision(turn, token);
            if (res.data.murmur) return revealMurmur(res.data.murmur, res.data.murmurs, token);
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
      hook: hook,
      murmurLine: murmurLine,
      initStaticBundle: initStaticBundle,
      staticSnapshot: getStaticSnapshot,
      isStatic: function () { return !!staticBundle; }
    };
  }
  SE.flowInit = init;
})();
