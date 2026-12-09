/* 觀察者紀錄抽屜：預設收合，分頁一預設只顯示人讀精簡紀錄，底層除錯資訊收進折疊 <details>；
   分頁二說明本機原生 Go 桌寵 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});
  var $ = function (id) { return document.getElementById(id); };
  var drawer, opener, scrim, getSession, getToken, getSessionGen, getStaticSnapshot, reqSeq = 0, renderedSid = '', renderedGen = -1, lastKind = 'orb';
  var timeline = [];
  var EMPTY_MSG = '還沒有判定軌跡，完成一個任務後會出現在這裡';

  var GATE = { passed: '通過', dropped: '丟棄', skipped: '未觸發' };
  var REVIEW = { passed: '通過', dropped: '丟棄', downgraded: '降為側目', skipped: '未觸發' };
  var REASON = {
    evidence: '引文不在日誌裡', stale: '問題之後已被補上', cooldown: '同主題冷卻中', suppressed: '已標記知情',
    backoff: '退避間隔內，暫緩審查', silent: '審查後沒有要提醒的事', critic: '複核判定不值得打擾',
    provider: '模型沒有回應', parse: '模型輸出格式不合', gate: '未通過閘門', sensitivity: '依靈敏度略過'
  };
  var ATTRIBUTION = {
    main_agent: '主 Agent 決定',
    user: '使用者要求',
    shared: '共同決定'
  };
  var SKIN_TEXT = {
    tui: 'TUI 字符，同源半塊字符格',
    orb: '極簡狀態圓點（圖檔未載入）',
    custom: '你上傳的自訂圖片',
    frames: '2D 動態，角色包差分圖',
    parts: '2D 動態，角色包分件'
  };

  function row(dl, k, v) {
    var d = document.createElement('div');
    var dt = document.createElement('dt'); dt.textContent = k;
    var dd = document.createElement('dd'); dd.textContent = v;
    d.appendChild(dt); d.appendChild(dd); dl.appendChild(d);
  }
  function node(tag, text, cls) {
    var n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (cls) n.className = cls;
    return n;
  }

  function clearTrace(msg) {
    var tl = $('trace-timeline');
    if (tl) { tl.textContent = ''; tl.hidden = true; }
    var quiet = $('trace-quiet');
    if (quiet) quiet.hidden = true;
    var dbg = $('trace-debug');
    if (dbg) { dbg.open = false; dbg.removeAttribute('open'); }
    $('trace-verdict').textContent = '';
    $('trace-evidence').textContent = '';
    $('trace-backoff').textContent = '';
    $('trace-suppressed').textContent = '';
    $('trace-audit').textContent = '';
    $('trace-content').hidden = true;
    $('trace-empty').textContent = msg || EMPTY_MSG;
    $('trace-empty').hidden = false;
  }

  function formatTime(d) {
    var hh = ('0' + d.getHours()).slice(-2);
    var mm = ('0' + d.getMinutes()).slice(-2);
    var ss = ('0' + d.getSeconds()).slice(-2);
    return hh + ':' + mm + ':' + ss;
  }

  function record(item) {
    if (!item) return;
    timeline.push({
      topic_key: item.topic_key || '',
      title: item.title || item.hook_line || 'SideEye 提醒',
      hook_line: item.hook_line || '',
      attribution: item.attribution || 'main_agent',
      status: item.status || '待確認',
      time: item.time || formatTime(new Date())
    });
  }

  function updateStatus(topicKey, status) {
    if (!status) return;
    for (var i = timeline.length - 1; i >= 0; i--) {
      if (!topicKey || timeline[i].topic_key === topicKey || timeline[i].status === '待確認') {
        timeline[i].status = status;
        return;
      }
    }
  }

  function renderTimeline(tr) {
    var tl = $('trace-timeline');
    var quiet = $('trace-quiet');
    var items = timeline.slice();
    if (!items.length && tr && tr.signal) {
      items.push({
        title: tr.signal.title || tr.signal.hook_line || 'SideEye 提醒',
        hook_line: tr.signal.title && tr.signal.hook_line ? tr.signal.hook_line : '',
        attribution: tr.signal.attribution || 'main_agent',
        status: '待確認',
        time: ''
      });
    }
    if (tl) tl.textContent = '';
    if (!items.length) {
      if (tl) tl.hidden = true;
      if (quiet) { quiet.textContent = '全程安靜'; quiet.hidden = false; }
      return;
    }
    if (quiet) quiet.hidden = true;
    if (!tl) return;
    tl.hidden = false;
    items.forEach(function (it) {
      var li = document.createElement('li');
      li.className = 'trace-item';

      var head = document.createElement('div');
      head.className = 'trace-item-head';
      head.appendChild(node('strong', it.title, 'trace-item-title'));
      head.appendChild(node('span', it.status, 'trace-item-status'));
      li.appendChild(head);

      if (it.hook_line && it.hook_line !== it.title) {
        li.appendChild(node('p', it.hook_line, 'trace-item-hook'));
      }

      var meta = document.createElement('div');
      meta.className = 'trace-item-meta';
      meta.appendChild(node('span', '歸屬：' + (ATTRIBUTION[it.attribution] || it.attribution || '主 Agent 決定')));
      if (it.time) meta.appendChild(node('span', it.time));
      li.appendChild(meta);

      tl.appendChild(li);
    });
  }

  function render(snap) {
    var tr = snap && snap.trace;
    if (!tr) { clearTrace(EMPTY_MSG); return; }
    $('trace-empty').hidden = true;
    $('trace-content').hidden = false;
    var tele = tr.telemetry || {};

    // 預設展開只呈現人一眼看得懂的精簡紀錄（或全程安靜），工程細節收進折疊 <details>
    renderTimeline(tr);

    var verdict = $('trace-verdict'); verdict.textContent = '';
    row(verdict, '來源', tr.source === 'task' ? '預錄任務' : '自由對話');
    row(verdict, '鎖定步驟', String(tele.steps_locked || 0));
    row(verdict, '逐字閘門', GATE[tele.gate_status] || '未觸發');
    row(verdict, '複核', REVIEW[tele.critic_status] || '未觸發');
    if (tele.drop_reason) row(verdict, '未提醒原因', REASON[tele.drop_reason] || tele.drop_reason);
    if (tr.source === 'task') row(verdict, '模型呼叫', '觀察 ' + (tele.stage1_calls || 0) + '，審查 ' + (tele.stage2_calls || 0) + '，複核 ' + (tele.critic_calls || 0));

    var list = $('trace-evidence'); list.textContent = '';
    var refs = {};
    (tr.evidence || []).forEach(function (ev) {
      refs[String(ev.ref).replace(/\D+/g, '')] = true;
      var li = document.createElement('li');
      li.appendChild(node('strong', ev.ref + (ev.verbatim ? '，已逐字核對' : '')));
      li.appendChild(node('code', ev.quote));
      if (ev.excerpt) li.appendChild(node('code', ev.excerpt));
      list.appendChild(li);
    });
    if (!tr.evidence || !tr.evidence.length) list.appendChild(node('li', '沒有證據項目，這次沒有提醒', 'muted'));

    var bo = $('trace-backoff'); bo.textContent = '';
    (snap.backoff_steps || [6, 10, 16]).forEach(function (n) {
      var s = node('span', String(n));
      s.dataset.on = String(n === snap.review_every);
      bo.appendChild(s);
    });
    $('trace-suppressed').textContent = (snap.suppressed_topics && snap.suppressed_topics.length)
      ? '已標記知情的主題：' + snap.suppressed_topics.join('、')
      : '目前沒有標記知情的主題';

    var audit = $('trace-audit'); audit.textContent = '';
    (tr.audit_steps || []).forEach(function (line) {
      var m = /^\[STEP (\d+)\]/.exec(line);
      audit.appendChild(node('li', line, m && refs[m[1]] ? 'hit' : ''));
    });
  }

  function currentGen() { return getSessionGen ? getSessionGen() : 0; }
  function isCurrent(seq, sid, gen) {
    return seq === reqSeq && drawer.dataset.open === 'true' && currentGen() === gen && (getSession ? getSession() : '') === sid;
  }

  function reset() {
    reqSeq++;
    renderedSid = '';
    renderedGen = -1;
    timeline = [];
    if (!drawer) return;
    clearTrace(EMPTY_MSG);
  }

  function refresh() {
    if (drawer.dataset.open !== 'true') return Promise.resolve();
    var seq = ++reqSeq;
    var sid = getSession ? getSession() : '';
    var gen = currentGen();
    var tok = getToken ? getToken() : '';
    var switched = sid !== renderedSid || gen !== renderedGen;
    var staticSnap = getStaticSnapshot
      ? getStaticSnapshot()
      : (SE.flow && SE.flow.isStatic && SE.flow.isStatic() && SE.flow.staticSnapshot ? SE.flow.staticSnapshot() : null);
    if (staticSnap) {
      if (!isCurrent(seq, sid, gen)) return Promise.resolve();
      if (staticSnap.session_id && staticSnap.session_id !== sid) return Promise.resolve();
      renderedSid = sid;
      renderedGen = gen;
      render(staticSnap);
      return Promise.resolve();
    }
    if (!tok) {
      renderedSid = sid;
      renderedGen = gen;
      clearTrace(EMPTY_MSG);
      return Promise.resolve();
    }
    if (switched) {
      renderedSid = '';
      renderedGen = -1;
      clearTrace('載入中');
    }
    return fetch('/api/observer-log', {
      method: 'POST',
      cache: 'no-store',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-SideEye-Token': tok },
      body: JSON.stringify({ session_id: sid })
    })
      .then(function (r) {
        if (!r.ok) return { err: true };
        return r.json().then(function (snap) { return { snap: snap }; }).catch(function () { return { err: true }; });
      })
      .catch(function () { return { err: true }; })
      .then(function (out) {
        if (!isCurrent(seq, sid, gen)) return;
        if (out.err || !out.snap) {
          renderedSid = '';
          renderedGen = -1;
          clearTrace('觀察者紀錄載入失敗，請稍後再試');
          return;
        }
        if (out.snap.session_id && out.snap.session_id !== sid) return;
        renderedSid = sid;
        renderedGen = gen;
        render(out.snap);
      });
  }

  function focusables() {
    var sel = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';
    return Array.prototype.slice.call(drawer.querySelectorAll(sel)).filter(function (el) {
      if (el.hidden || (el.closest && el.closest('[hidden]'))) return false;
      if ((typeof el.tabIndex === 'number' && el.tabIndex < 0) || el.getAttribute('tabindex') === '-1') return false;
      if (typeof window.getComputedStyle === 'function') {
        var cs = window.getComputedStyle(el);
        if (cs && (cs.display === 'none' || cs.visibility === 'hidden')) return false;
      }
      return true;
    });
  }

  function open() {
    drawer.dataset.open = 'true';
    drawer.inert = false;
    scrim.hidden = false;
    opener.setAttribute('aria-expanded', 'true');
    var activeTab = drawer.querySelector('[role="tab"][aria-selected="true"]') || $('tab-trace');
    if (activeTab) activeTab.focus();
    refresh();
  }
  function close() {
    reqSeq++;
    drawer.dataset.open = 'false';
    drawer.inert = true;
    scrim.hidden = true;
    opener.setAttribute('aria-expanded', 'false');
    opener.focus();
  }

  function selectTab(which) {
    ['trace', 'native'].forEach(function (k) {
      var on = k === which;
      $('tab-' + k).setAttribute('aria-selected', String(on));
      $('tab-' + k).tabIndex = on ? 0 : -1;
      $('panel-' + k).hidden = !on;
    });
  }

  function setSkinKind(kind) {
    lastKind = kind || lastKind;
    $('native-skin').textContent = '網頁版目前使用' + (SKIN_TEXT[lastKind] || SKIN_TEXT.orb);
  }

  function init(opts) {
    drawer = $('drawer'); opener = $('log-open'); scrim = $('scrim');
    getSession = opts.getSession; getToken = opts.getToken; getSessionGen = opts.getSessionGen; getStaticSnapshot = opts.getStaticSnapshot;
    drawer.dataset.open = 'false';
    opener.addEventListener('click', function () { if (drawer.dataset.open === 'true') close(); else open(); });
    $('log-close').addEventListener('click', close);
    scrim.addEventListener('click', close);
    document.addEventListener('keydown', function (e) {
      if (drawer.dataset.open !== 'true') return;
      if (e.key === 'Escape') { close(); return; }
      if (e.key === 'Tab') {
        var items = focusables();
        if (!items.length) { e.preventDefault(); return; }
        var first = items[0], last = items[items.length - 1], active = document.activeElement;
        if (e.shiftKey) {
          if (active === first || !drawer.contains(active)) { e.preventDefault(); last.focus(); }
        } else {
          if (active === last || !drawer.contains(active)) { e.preventDefault(); first.focus(); }
        }
      }
    });
    $('tab-trace').addEventListener('click', function () { selectTab('trace'); });
    $('tab-native').addEventListener('click', function () { selectTab('native'); });
    $('tab-trace').parentNode.addEventListener('keydown', function (e) {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
      var next = $('tab-trace').getAttribute('aria-selected') === 'true' ? 'native' : 'trace';
      selectTab(next); $('tab-' + next).focus();
    });
    setSkinKind(lastKind);
  }

  SE.drawer = {
    init: init, open: open, close: close, refresh: refresh, reset: reset,
    setSkinKind: setSkinKind, record: record, updateStatus: updateStatus
  };
})();
