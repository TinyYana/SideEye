/* 對話串：使用者訊息、主代理的話與可展開的 diff 與終端輸出，以及證據高亮
   這個檔案只處理畫面，不碰網路與桌寵 */
(function () {
  'use strict';
  var SE = (window.SE = window.SE || {});
  var thread, run = 0;
  var motionMq = window.matchMedia('(prefers-reduced-motion: reduce)');

  function reduce() { return motionMq.matches; }
  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined) n.textContent = text;
    return n;
  }
  function wait(ms) {
    return new Promise(function (resolve) { setTimeout(resolve, reduce() ? Math.min(ms, 60) : ms); });
  }
  function follow(node) {
    var nearBottom = window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 280;
    if (nearBottom) node.scrollIntoView({ block: 'end', behavior: reduce() ? 'auto' : 'smooth' });
  }

  function init() { thread = document.getElementById('thread'); }

  function clear() {
    run++;
    thread.textContent = '';
  }
  // 每次開始新的串流就換一個 token，舊的串流醒來後發現過期就自行結束
  function begin() { run++; return run; }
  function alive(token) { return token === run; }

  function user(text) {
    var li = el('li', 'msg-user', text);
    thread.appendChild(li);
    follow(li);
    return li;
  }

  function agent() {
    var li = el('li', 'msg-agent');
    thread.appendChild(li);
    var working = null;
    var turn = {
      el: li,
      busy: function (on, label) {
        if (working) { working.remove(); working = null; }
        if (on) { working = el('p', 'working', label || '處理中'); li.appendChild(working); follow(working); }
      },
      say: function (text, token) {
        if (working) { working.remove(); working = null; }
        var p = el('p', 'say');
        p.dataset.kind = 'say';
        li.appendChild(p);
        if (reduce() || text.length < 2) { p.textContent = text; follow(p); return Promise.resolve(p); }
        return new Promise(function (resolve) {
          var i = 0, chunk = Math.max(1, Math.ceil(text.length / 48));
          (function step() {
            if (!alive(token)) { resolve(p); return; }
            i = Math.min(text.length, i + chunk);
            p.textContent = text.slice(0, i);
            follow(p);
            if (i >= text.length) resolve(p); else setTimeout(step, 24);
          })();
        });
      },
      tool: function (entry) { var d = toolBlock(entry); li.appendChild(d); follow(d); return d; },
      append: function (node) { li.appendChild(node); follow(node); return node; }
    };
    return turn;
  }

  function classify(line, kind) {
    if (kind === 'diff') {
      if (/^(\*\*\*|\+\+\+|---|@@)/.test(line)) return 'meta';
      if (line.charAt(0) === '+') return 'add';
      if (line.charAt(0) === '-') return 'del';
      return '';
    }
    if (line.indexOf('$ ') === 0) return 'meta';
    if (/FAIL|panic|error|failed|x509/i.test(line)) return 'del';
    if (/^(ok|PASS|DONE)\b/.test(line)) return 'add';
    return '';
  }

  function toolBlock(entry) {
    var d = el('details', 'tool');
    d.dataset.step = entry.step_label || '';
    var sum = el('summary');
    sum.appendChild(el('span', 'tool-title', entry.title || '工具'));
    var lines = String(entry.detail || '').split('\n');
    var code = el('pre', 'code');
    var add = 0, del = 0;
    lines.forEach(function (text) {
      var cls = classify(text, entry.kind);
      if (cls === 'add' && entry.kind === 'diff') add++;
      if (cls === 'del' && entry.kind === 'diff') del++;
      code.appendChild(el('span', 'ln ' + cls, text || ' '));
    });
    if (entry.kind === 'diff') sum.appendChild(el('span', 'tool-stat', '+' + add + ' −' + del));
    if (entry.kind !== 'diff' && lines.some(function (t) { return classify(t, entry.kind) === 'del'; })) d.dataset.status = 'fail';
    d.appendChild(sum);
    d.appendChild(code);
    return d;
  }

  // 證據高亮：先找逐行相符，找不到再用整個區塊的文字比對，引文是稽核日誌的逐字摘錄，所以在畫面原文裡找得到
  function norm(s) { return String(s || '').replace(/\s+/g, ' ').trim(); }
  function highlight(evidence) {
    unhighlight();
    var first = null;
    (evidence || []).forEach(function (ev) {
      var q = norm(ev.quote);
      if (!q) return;
      var hit = false;
      thread.querySelectorAll('.ln').forEach(function (ln) {
        if (norm(ln.textContent).indexOf(q) >= 0) { mark(ln); hit = true; }
      });
      if (!hit) {
        thread.querySelectorAll('.tool').forEach(function (t) {
          if (norm(t.textContent).indexOf(q) >= 0) { t.classList.add('hl'); t.open = true; hit = true; first = first || t; }
        });
      }
      if (!hit) {
        thread.querySelectorAll('.say').forEach(function (s) {
          if (norm(s.textContent).indexOf(q) >= 0) { s.classList.add('hl'); first = first || s; }
        });
      }
    });
    function mark(ln) {
      ln.classList.add('hl');
      var tool = ln.closest('.tool');
      if (tool) { tool.open = true; tool.classList.add('hl'); }
      first = first || ln;
    }
    if (first) first.scrollIntoView({ block: 'center', behavior: reduce() ? 'auto' : 'smooth' });
    return !!first;
  }
  function unhighlight() {
    thread.querySelectorAll('.hl').forEach(function (n) { n.classList.remove('hl'); });
  }
  function expandAll() { thread.querySelectorAll('.tool').forEach(function (t) { t.open = true; }); }

  function status(turn, text) {
    var p = el('p', 'status', text);
    turn.append(p);
    return p;
  }

  function button(label, cls, onClick) {
    var b = el('button', cls || '', label);
    b.type = 'button';
    b.addEventListener('click', onClick);
    return b;
  }

  // 關鍵決策點：兩個真實操作
  function decide(turn, onApply, onCheck) {
    var row = el('div', 'decide');
    var apply = button('套用變更', 'primary', function () { lock(); onApply(); });
    var check = button('先停下來檢查', '', function () { onCheck(); });
    function lock() { apply.disabled = true; check.disabled = true; }
    function unlock() { apply.disabled = false; check.disabled = false; }
    row.appendChild(apply);
    row.appendChild(check);
    turn.append(row);
    return { row: row, lock: lock, unlock: unlock, remove: function () { row.remove(); } };
  }

  function lockDecisions() {
    thread.querySelectorAll('.decide button').forEach(function (b) { b.disabled = true; });
  }

  // 沒有旁觀者時事後揭示剛才漏掉的代價
  function retro(turn, info, onRerun) {
    var box = el('section', 'retro');
    box.appendChild(el('h2', '', '剛才沒有被注意到的事'));
    box.appendChild(el('p', '', info.what_happened));
    box.appendChild(el('p', '', info.why_it_matters));
    if (info.verify_action) {
      var p = el('p');
      p.appendChild(document.createTextNode('查證指令 '));
      p.appendChild(el('code', '', info.verify_action));
      box.appendChild(p);
    }
    box.appendChild(button('開著 SideEye 再跑一次', 'primary', onRerun));
    turn.append(box);
    return box;
  }

  // 做完一個任務後讓訪客接著試其他任務
  function nextTasks(turn, items, onPick) {
    var ul = el('ul', 'tasks');
    items.forEach(function (it) {
      var li = el('li');
      var b = el('button', 'task', it.prompt);
      b.type = 'button';
      b.addEventListener('click', function () { onPick(it); });
      li.appendChild(b);
      ul.appendChild(li);
    });
    turn.append(ul);
    return ul;
  }

  SE.thread = {
    init: init, clear: clear, begin: begin, alive: alive, wait: wait, user: user, agent: agent,
    highlight: highlight, unhighlight: unhighlight, expandAll: expandAll, status: status,
    decide: decide, lockDecisions: lockDecisions, retro: retro, nextTasks: nextTasks, button: button, el: el, toolBlock: toolBlock
  };
})();
