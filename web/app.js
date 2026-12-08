(() => {
  "use strict";

  // 角色以方塊字元網格描述（web/mascots.json：每格 char、fg、bg），不依賴字型，
  // 由 canvas 以整數像素逐格填色，格與格之間沒有字型行距造成的橫縫。
  // 以 URL query 切換候選：?mascot=a（Clawd 風厚實剪影，預設）或 ?mascot=b（▀▄ 雙色半塊像素）。
  const QUADRANTS = {
    "█": 15, "▀": 12, "▄": 3, "▌": 10, "▐": 5,
    "▛": 14, "▜": 13, "▙": 11, "▟": 7,
    "▘": 8, "▝": 4, "▖": 2, "▗": 1
  };
  const ACCENT_DEFAULT = "#ffc53d";
  const ACCENT_KNOW = "#4ccce6";

  const MOOD_LABELS = {
    calm: "Lv.0 待機",
    side_eye: "Lv.1 側目",
    curious: "Lv.2 好奇",
    alert: "Lv.3 警覺"
  };

  const MOOD_HINTS = {
    calm: "靜默觀察中",
    side_eye: "側目留意中",
    curious: "發現可留意訊號",
    alert: "高風險待確認"
  };

  const ATTRIBUTION_LABELS = {
    main_agent: "主 Agent 決定",
    shared: "共同決定",
    user: "使用者決定"
  };

  const FEEDBACK_LABELS = {
    archive: "已記錄：歸檔（僅留存於本階段畫面與匿名計數）",
    knew_this: "已記錄：我原本就知道",
    false_positive: "已記錄：這是誤報",
    dismiss: "已記錄：忽略"
  };

  const TAG_LABELS = {
    heads_up: "留意",
    you_should_know: "該知道",
    silent: "靜默"
  };

  const ACTOR_LABELS = {
    developer: "開發者",
    main_agent: "主代理",
    tool_call: "工具呼叫",
    tool_result: "工具輸出"
  };

  const TELEMETRY_LABELS = {
    passed: "通過",
    skipped: "未觸發",
    dropped: "已攔截",
    downgraded: "降級微表情"
  };

  const reducedMotionQuery = window.matchMedia("(prefers-reduced-motion: reduce)");
  const narrowQuery = window.matchMedia("(max-width: 420px)");

  const state = {
    mode: "replay",
    voice: "dry_wit",
    mood: "calm",
    scenarios: [],
    selectedScenarioId: "",
    replayResult: null,
    replayTimerIds: [],
    currentSignal: null,
    detailOpen: false,
    lastFocusTrigger: null,
    feedbackByTopic: {},
    status: {
      live_chat_enabled: false,
      max_input_runes: 800,
      session_max_turns: 6,
      quota: null
    },
    chatSessionId: "",
    chatTurnsUsed: 0,
    chatSending: false,
    blinkTimer: null,
    blinkRestoreTimer: null,
    mascots: null,
    mascotId: "a",
    pose: "calm",
    severity: "low",
    accent: ACCENT_DEFAULT
  };

  const el = {
    modeReplayBtn: document.getElementById("mode-replay-btn"),
    modeChatBtn: document.getElementById("mode-chat-btn"),
    voiceBtns: Array.from(document.querySelectorAll("[data-voice]")),
    quotaPill: document.getElementById("server-quota-pill"),
    replayPane: document.getElementById("replay-pane"),
    chatPane: document.getElementById("chat-pane"),
    scenarioList: document.getElementById("scenario-list"),
    replayRunBtn: document.getElementById("replay-run-btn"),
    replaySkipBtn: document.getElementById("replay-skip-btn"),
    replayProgress: document.getElementById("replay-progress"),
    replayTimeline: document.getElementById("replay-timeline"),
    replayTelemetry: document.getElementById("replay-telemetry"),
    telSteps: document.getElementById("tel-steps"),
    telGate: document.getElementById("tel-gate"),
    telCritic: document.getElementById("tel-critic"),
    telMood: document.getElementById("tel-mood"),
    chatTurnsLabel: document.getElementById("chat-turns-label"),
    chatResetBtn: document.getElementById("chat-reset-btn"),
    chatDegraded: document.getElementById("chat-degraded"),
    chatDegradedMsg: document.getElementById("chat-degraded-msg"),
    switchToReplayBtn: document.getElementById("switch-to-replay-btn"),
    chatTimeline: document.getElementById("chat-timeline"),
    chatForm: document.getElementById("chat-form"),
    chatInput: document.getElementById("chat-input"),
    chatCharCount: document.getElementById("chat-char-count"),
    chatError: document.getElementById("chat-error"),
    chatSendBtn: document.getElementById("chat-send-btn"),
    observerStage: document.getElementById("observer-stage"),
    moodLabel: document.getElementById("mood-label"),
    observerStateHint: document.getElementById("observer-state-hint"),
    chibiGrid: document.getElementById("chibi-grid"),
    hookBubble: document.getElementById("hook-bubble"),
    hookText: document.getElementById("hook-text"),
    signalReopenBtn: document.getElementById("signal-reopen-btn"),
    detailCard: document.getElementById("detail-card"),
    detailTag: document.getElementById("detail-tag"),
    detailTagText: document.getElementById("detail-tag-text"),
    detailTitle: document.getElementById("detail-title"),
    detailCloseBtn: document.getElementById("detail-close-btn"),
    detailAttribution: document.getElementById("detail-attribution"),
    detailWhat: document.getElementById("detail-what"),
    detailWhyWrap: document.getElementById("detail-why-wrap"),
    detailWhy: document.getElementById("detail-why"),
    detailVerify: document.getElementById("detail-verify"),
    copyVerifyBtn: document.getElementById("copy-verify-btn"),
    detailEvidence: document.getElementById("detail-evidence"),
    feedbackBtns: Array.from(document.querySelectorAll(".fb-btn")),
    feedbackStatus: document.getElementById("feedback-status")
  };

  function pickMascotId(data) {
    const want = (new URLSearchParams(window.location.search).get("mascot") || "").toLowerCase();
    if (data.mascots[want]) return want;
    return data.default;
  }

  async function loadMascots() {
    try {
      const res = await fetch("/mascots.json");
      if (!res.ok) return;
      const data = await res.json();
      state.mascots = data;
      state.mascotId = pickMascotId(data);
      el.observerStage.dataset.mascot = state.mascotId;
      renderChibiPose(state.pose);
    } catch (_err) {
      // 角色資料載入失敗時舞台留白，其餘互動不受影響
    }
  }

  // 每個 quadrant 取整數裝置像素，整張 canvas 是整數格，相鄰格必然精準相接
  function renderChibiPose(poseName) {
    state.pose = poseName;
    const data = state.mascots;
    if (!data) return;
    const m = data.mascots[state.mascotId];
    const pose = m.poses[poseName] || m.poses.calm;
    const dpr = window.devicePixelRatio || 1;
    const scale = narrowQuery.matches ? 0.8 : 1;
    const qw = Math.max(1, Math.round(m.qw * scale * dpr));
    const qh = Math.max(1, Math.round(m.qh * scale * dpr));
    const cw = qw * 2;
    const ch = qh * 2;

    let canvas = el.chibiGrid.firstElementChild;
    if (!canvas) {
      canvas = document.createElement("canvas");
      canvas.setAttribute("aria-hidden", "true");
      el.chibiGrid.appendChild(canvas);
    }
    canvas.width = m.cols * cw;
    canvas.height = m.rows * ch;
    canvas.style.width = canvas.width / dpr + "px";
    canvas.style.height = canvas.height / dpr + "px";

    const palette = Object.assign({}, m.palette, { X: state.accent }, pose.palette);
    if (state.mood === "alert" && state.severity === "high" && pose.palette_high) {
      Object.assign(palette, pose.palette_high);
    }
    const ctx = canvas.getContext("2d");
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    for (let r = 0; r < m.rows; r++) {
      for (let c = 0; c < m.cols; c++) {
        const mask = QUADRANTS[pose.ch[r][c]];
        if (!mask) continue;
        const x = c * cw;
        const y = r * ch;
        const bgKey = pose.bg[r][c];
        if (bgKey !== " ") {
          ctx.fillStyle = palette[bgKey];
          ctx.fillRect(x, y, cw, ch);
        }
        ctx.fillStyle = palette[pose.fg[r][c]];
        if (mask & 8) ctx.fillRect(x, y, qw, qh);
        if (mask & 4) ctx.fillRect(x + qw, y, qw, qh);
        if (mask & 2) ctx.fillRect(x, y + qh, qw, qh);
        if (mask & 1) ctx.fillRect(x + qw, y + qh, qw, qh);
      }
    }
  }

  function accentFor(mood, signal) {
    if (mood === "curious" && signal && signal.tag === "you_should_know") return ACCENT_KNOW;
    return ACCENT_DEFAULT;
  }

  function scheduleBlink() {
    clearTimeout(state.blinkTimer);
    clearTimeout(state.blinkRestoreTimer);
    if (state.mood !== "calm" || reducedMotionQuery.matches) return;
    const delay = 3000 + Math.floor(Math.random() * 4000);
    state.blinkTimer = window.setTimeout(() => {
      if (state.mood !== "calm") return;
      renderChibiPose("blink");
      state.blinkRestoreTimer = window.setTimeout(() => {
        if (state.mood === "calm") {
          renderChibiPose("calm");
          scheduleBlink();
        }
      }, 140);
    }, delay);
  }

  function setMood(nextMood, signal) {
    const valid = MOOD_LABELS[nextMood] ? nextMood : "calm";
    state.mood = valid;
    el.observerStage.dataset.mood = valid;
    el.observerStage.dataset.tag = signal ? signal.tag || "" : "";
    el.observerStage.dataset.severity = signal ? signal.severity || "low" : "low";
    el.moodLabel.textContent = MOOD_LABELS[valid];
    el.observerStateHint.textContent = MOOD_HINTS[valid];
    el.chibiGrid.setAttribute("aria-label", "SideEye 旁觀者角色，目前為 " + MOOD_LABELS[valid]);

    state.severity = signal ? signal.severity || "low" : "low";
    state.accent = accentFor(valid, signal);
    renderChibiPose(valid);
    el.chibiGrid.classList.remove("is-popping");
    if (valid === "curious" && !reducedMotionQuery.matches) {
      void el.chibiGrid.offsetWidth;
      el.chibiGrid.classList.add("is-popping");
    }

    if (valid === "calm") {
      scheduleBlink();
    } else {
      clearTimeout(state.blinkTimer);
      clearTimeout(state.blinkRestoreTimer);
    }

    updateBubbleVisibility();
  }

  function resolveHookLine(signal) {
    if (!signal) return "";
    if (signal.hook_lines && signal.hook_lines[state.voice]) {
      return signal.hook_lines[state.voice];
    }
    return signal.hook_line || "";
  }

  function updateBubbleVisibility() {
    const sig = state.currentSignal;
    const showBubble = Boolean(sig && (state.mood === "curious" || state.mood === "alert"));
    if (showBubble) {
      el.hookText.textContent = resolveHookLine(sig);
      el.hookBubble.hidden = false;
      el.hookBubble.setAttribute("aria-expanded", String(state.detailOpen));
      el.signalReopenBtn.hidden = true;
    } else {
      el.hookBubble.hidden = true;
      el.hookBubble.setAttribute("aria-expanded", "false");
      el.signalReopenBtn.hidden = !sig || state.detailOpen;
    }
  }

  function ensureDetailCardVisible() {
    const vh = window.innerHeight || document.documentElement.clientHeight;
    const cardRect = el.detailCard.getBoundingClientRect();
    const margin = 16;
    const safeTop = 16;
    let delta = 0;

    if (cardRect.top < safeTop) {
      delta = cardRect.top - safeTop;
    } else if (cardRect.bottom > vh - margin) {
      delta = cardRect.bottom - (vh - margin);
      if (window.innerWidth > 860) {
        // 桌機雙欄展開詳情時保住右上角角色完整可見
        const stageRect = el.observerStage.getBoundingClientRect();
        const maxSafeDelta = Math.max(0, stageRect.top - safeTop);
        delta = Math.min(delta, maxSafeDelta);
      } else {
        const maxCardDelta = Math.max(0, cardRect.top - safeTop);
        delta = Math.min(delta, maxCardDelta);
      }
    }

    if (Math.abs(delta) > 1) {
      window.scrollBy({
        top: delta > 0 ? Math.ceil(delta) : Math.floor(delta),
        behavior: reducedMotionQuery.matches ? "auto" : "smooth"
      });
    }
  }

  function openDetailCard(triggerEl) {
    if (!state.currentSignal) return;
    state.lastFocusTrigger = triggerEl || el.hookBubble;
    state.detailOpen = true;
    renderDetailCard(state.currentSignal);
    el.detailCard.hidden = false;
    updateBubbleVisibility();
    el.detailCard.focus({ preventScroll: true });
    ensureDetailCardVisible();
  }

  function closeDetailCard(restoreFocus) {
    state.detailOpen = false;
    el.detailCard.hidden = true;
    updateBubbleVisibility();
    if (restoreFocus && state.lastFocusTrigger && !state.lastFocusTrigger.hidden) {
      state.lastFocusTrigger.focus({ preventScroll: true });
    }
  }

  function renderDetailCard(sig) {
    const tag = sig.tag || "heads_up";
    el.detailTag.dataset.tag = tag;
    el.detailTag.dataset.severity = sig.severity || "medium";
    el.detailTagText.textContent = TAG_LABELS[tag] || tag;
    el.detailTitle.textContent = sig.title || "";
    el.detailAttribution.textContent = ATTRIBUTION_LABELS[sig.attribution] || sig.attribution || "";
    el.detailWhat.textContent = sig.what_happened || sig.explain_md || "";
    if (sig.why_it_matters) {
      el.detailWhy.textContent = sig.why_it_matters;
      el.detailWhyWrap.hidden = false;
    } else {
      el.detailWhy.textContent = "";
      el.detailWhyWrap.hidden = true;
    }
    el.detailVerify.textContent = sig.verify_action || "檢視相關步驟與測試輸出";
    el.copyVerifyBtn.textContent = "複製指令";

    const evFrag = document.createDocumentFragment();
    (sig.evidence || []).forEach((item) => {
      const li = document.createElement("li");
      li.className = "evidence-item";
      const ref = document.createElement("span");
      ref.className = "evidence-ref";
      ref.textContent = item.ref || item.kind;
      const quote = document.createElement("pre");
      quote.className = "evidence-quote";
      quote.textContent = item.quote || "";
      li.append(ref, quote);
      evFrag.appendChild(li);
    });
    el.detailEvidence.replaceChildren(evFrag);

    const chosen = state.feedbackByTopic[sig.topic_key] || "";
    el.feedbackBtns.forEach((btn) => {
      const isChosen = btn.dataset.action === chosen;
      btn.classList.toggle("is-chosen", isChosen);
      btn.setAttribute("aria-pressed", String(isChosen));
    });
    if (chosen && FEEDBACK_LABELS[chosen]) {
      el.feedbackStatus.textContent = FEEDBACK_LABELS[chosen];
    } else {
      el.feedbackStatus.textContent = "";
    }
  }

  function clearReplayTimers() {
    state.replayTimerIds.forEach((id) => clearTimeout(id));
    state.replayTimerIds = [];
  }

  function formatStepRef(opts) {
    if (opts.stepLabel) return opts.stepLabel;
    const end = Number(opts.stepSeq) || 0;
    const start = Number(opts.stepSeqStart) || 0;
    if (end <= 0) return "";
    if (start > 0 && start < end) {
      return "STEP " + start + "–" + end;
    }
    return "STEP " + end;
  }

  function createTimelineEntry(opts) {
    const li = document.createElement("li");
    li.className = "entry";

    const head = document.createElement("div");
    head.className = "entry-head";

    const actor = document.createElement("span");
    actor.className = "entry-actor";
    actor.textContent = opts.tool
      ? (ACTOR_LABELS[opts.actor] || opts.actor) + " " + opts.tool
      : (ACTOR_LABELS[opts.actor] || opts.actor);
    head.appendChild(actor);

    const rightWrap = document.createElement("div");
    rightWrap.className = "pane-actions";

    const stepText = formatStepRef(opts);
    if (stepText) {
      const stepSpan = document.createElement("span");
      stepSpan.className = "entry-step-ref";
      stepSpan.textContent = stepText;
      rightWrap.appendChild(stepSpan);
    }

    if (opts.signalForJump) {
      const jumpBtn = document.createElement("button");
      jumpBtn.type = "button";
      jumpBtn.className = "evidence-jump-btn";
      jumpBtn.dataset.tag = opts.signalForJump.tag || "heads_up";
      jumpBtn.dataset.severity = opts.signalForJump.severity || "medium";
      const dot = document.createElement("span");
      dot.className = "tag-dot";
      dot.setAttribute("aria-hidden", "true");
      const label = document.createElement("span");
      label.textContent = TAG_LABELS[opts.signalForJump.tag] || "查看證據";
      jumpBtn.append(dot, label);
      jumpBtn.addEventListener("click", () => {
        state.currentSignal = opts.signalForJump;
        openDetailCard(jumpBtn);
      });
      rightWrap.appendChild(jumpBtn);
    }

    head.appendChild(rightWrap);
    li.appendChild(head);

    const body = document.createElement("p");
    body.className = opts.isCode ? "entry-body is-code" : "entry-body";
    body.textContent = opts.text || "";
    li.appendChild(body);

    if (opts.note) {
      const note = document.createElement("p");
      note.className = "entry-note";
      note.textContent = opts.note;
      li.appendChild(note);
    }
    return li;
  }

  function renderTelemetry(res) {
    const t = res.telemetry || {};
    el.telSteps.textContent = String(t.steps_locked || 0) + " 步";
    el.telGate.textContent = TELEMETRY_LABELS[t.gate_status] || t.gate_status || "未觸發";
    el.telCritic.textContent = TELEMETRY_LABELS[t.critic_status] || t.critic_status || "未觸發";
    el.telMood.textContent = MOOD_LABELS[res.final_mood] || res.final_mood || "Lv.0 待機";
    el.replayTelemetry.hidden = false;
  }

  function finishReplayImmediate(res) {
    clearReplayTimers();
    el.replayTimeline.replaceChildren();
    const total = res.entries.length;
    res.entries.forEach((entry) => {
      const node = createTimelineEntry({
        actor: entry.actor,
        tool: entry.tool,
        stepSeq: entry.step_seq,
        stepSeqStart: entry.step_seq_start,
        stepLabel: entry.step_label,
        text: entry.text,
        isCode: entry.actor === "tool_call" || entry.actor === "tool_result",
        note: entry.stage_note,
        signalForJump: entry.is_evidenced ? res.signal : null
      });
      el.replayTimeline.appendChild(node);
    });
    state.currentSignal = res.signal || null;
    setMood(res.final_mood || "calm", state.currentSignal);
    renderTelemetry(res);
    el.replayProgress.textContent = "已完成 " + total + " 個事件節點";
    el.replaySkipBtn.hidden = true;
  }

  function playReplayResult(res) {
    state.replayResult = res;
    clearReplayTimers();
    closeDetailCard(false);
    state.currentSignal = null;
    setMood("calm", null);
    el.replayTimeline.replaceChildren();
    el.replayTelemetry.hidden = true;

    if (reducedMotionQuery.matches) {
      finishReplayImmediate(res);
      return;
    }

    const total = res.entries.length;
    el.replaySkipBtn.hidden = false;
    el.replayProgress.textContent = "回放中 0 / " + total;

    res.entries.forEach((entry, idx) => {
      const timerId = window.setTimeout(() => {
        const isLast = idx === total - 1;
        const node = createTimelineEntry({
          actor: entry.actor,
          tool: entry.tool,
          stepSeq: entry.step_seq,
          stepSeqStart: entry.step_seq_start,
          stepLabel: entry.step_label,
          text: entry.text,
          isCode: entry.actor === "tool_call" || entry.actor === "tool_result",
          note: entry.stage_note,
          signalForJump: isLast && entry.is_evidenced ? res.signal : null
        });
        el.replayTimeline.appendChild(node);
        el.replayProgress.textContent = "回放中 " + (idx + 1) + " / " + total;

        if (isLast) {
          // 回補先前已出現且為證據的節點標記
          finishReplayImmediate(res);
        } else {
          setMood(entry.mood_after || "calm", null);
        }
      }, idx * 650);
      state.replayTimerIds.push(timerId);
    });
  }

  async function runSelectedScenario() {
    if (!state.selectedScenarioId) return;
    el.replayRunBtn.disabled = true;
    el.replayProgress.textContent = "執行真實審查管線中";
    try {
      const res = await fetch("/api/replay", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          scenario_id: state.selectedScenarioId,
          voice: state.voice
        })
      });
      const data = await res.json();
      if (!res.ok) {
        el.replayProgress.textContent = data.message || "回放載入失敗";
        return;
      }
      playReplayResult(data);
    } catch (_err) {
      el.replayProgress.textContent = "連線失敗，請重試";
    } finally {
      el.replayRunBtn.disabled = false;
    }
  }

  function renderScenarioButtons() {
    const frag = document.createDocumentFragment();
    state.scenarios.forEach((sc) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "scenario-btn" + (sc.id === state.selectedScenarioId ? " is-selected" : "");
      btn.setAttribute("role", "tab");
      btn.setAttribute("aria-selected", String(sc.id === state.selectedScenarioId));

      const head = document.createElement("div");
      head.className = "scenario-btn-head";
      const tag = document.createElement("span");
      tag.className = "tag-inline";
      tag.dataset.tag = sc.expected_tag || "silent";
      const dot = document.createElement("span");
      dot.className = "tag-dot";
      dot.setAttribute("aria-hidden", "true");
      const tagText = document.createElement("span");
      tagText.textContent = TAG_LABELS[sc.expected_tag] || sc.expected_tag;
      tag.append(dot, tagText);
      head.appendChild(tag);

      if (sc.attribution && ATTRIBUTION_LABELS[sc.attribution]) {
        const attr = document.createElement("span");
        attr.className = "meta-text";
        attr.textContent = ATTRIBUTION_LABELS[sc.attribution];
        head.appendChild(attr);
      }

      const title = document.createElement("span");
      title.className = "scenario-btn-title";
      title.textContent = sc.title;

      const summary = document.createElement("span");
      summary.className = "scenario-btn-summary";
      summary.textContent = sc.summary;

      btn.append(head, title, summary);
      btn.addEventListener("click", () => {
        state.selectedScenarioId = sc.id;
        renderScenarioButtons();
        runSelectedScenario();
      });
      frag.appendChild(btn);
    });
    el.scenarioList.replaceChildren(frag);
  }

  function setMode(nextMode) {
    state.mode = nextMode;
    const isReplay = nextMode === "replay";
    el.replayPane.hidden = !isReplay;
    el.chatPane.hidden = isReplay;
    el.modeReplayBtn.classList.toggle("is-active", isReplay);
    el.modeReplayBtn.setAttribute("aria-pressed", String(isReplay));
    el.modeChatBtn.classList.toggle("is-active", !isReplay);
    el.modeChatBtn.setAttribute("aria-pressed", String(!isReplay));
    if (!isReplay) {
      clearReplayTimers();
      syncChatDegradedBanner();
    } else if (state.replayResult) {
      state.currentSignal = state.replayResult.signal || null;
      setMood(state.replayResult.final_mood || "calm", state.currentSignal);
    }
  }

  function setVoice(nextVoice) {
    state.voice = nextVoice;
    el.voiceBtns.forEach((btn) => {
      const active = btn.dataset.voice === nextVoice;
      btn.classList.toggle("is-active", active);
      btn.setAttribute("aria-pressed", String(active));
    });
    updateBubbleVisibility();
  }

  function updateQuotaPill() {
    const st = state.status;
    if (!st.live_chat_enabled) {
      el.quotaPill.textContent = "免金鑰模式";
      return;
    }
    if (st.quota) {
      el.quotaPill.textContent = "今日額度 " + st.quota.ip_remaining + " / " + st.quota.ip_daily_limit;
    } else {
      el.quotaPill.textContent = "沙盒連線可用";
    }
  }

  function syncChatDegradedBanner(customMsg) {
    if (customMsg) {
      el.chatDegradedMsg.textContent = customMsg;
      el.chatDegraded.hidden = false;
      return;
    }
    if (!state.status.live_chat_enabled) {
      el.chatDegradedMsg.textContent = "目前未設定模型金鑰，自由沙盒暫不開放，可直接切回免金鑰示範劇本回放";
      el.chatDegraded.hidden = false;
      return;
    }
    if (state.status.quota && (state.status.quota.ip_remaining <= 0 || state.status.quota.global_remaining <= 0)) {
      el.chatDegradedMsg.textContent = "今日自由對話額度已用完，請改試免金鑰示範劇本回放";
      el.chatDegraded.hidden = false;
      return;
    }
    el.chatDegraded.hidden = true;
  }

  function updateChatMeta() {
    const runes = Array.from(el.chatInput.value).length;
    el.chatCharCount.textContent = runes + " / " + state.status.max_input_runes + " 字";
    el.chatTurnsLabel.textContent = state.chatTurnsUsed + " / " + state.status.session_max_turns + " 輪";
  }

  async function submitChatTurn(evt) {
    evt.preventDefault();
    if (state.chatSending) return;
    el.chatError.hidden = true;

    const text = el.chatInput.value.trim();
    if (!text) {
      el.chatError.textContent = "請先輸入開發指令";
      el.chatError.hidden = false;
      el.chatInput.focus();
      return;
    }
    if (Array.from(text).length > state.status.max_input_runes) {
      el.chatError.textContent = "輸入超過 " + state.status.max_input_runes + " 字上限";
      el.chatError.hidden = false;
      return;
    }

    state.chatSending = true;
    el.chatSendBtn.disabled = true;
    el.chatSendBtn.textContent = "審查中";

    try {
      const res = await fetch("/api/chat", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          session_id: state.chatSessionId,
          message: text,
          voice: state.voice
        })
      });
      const data = await res.json();

      if (data.quota) {
        state.status.quota = data.quota;
        updateQuotaPill();
      }
      if (data.session_id) {
        state.chatSessionId = data.session_id;
      }
      if (typeof data.turns_used === "number") {
        state.chatTurnsUsed = data.turns_used;
      }
      if (typeof data.turns_max === "number" && data.turns_max > 0) {
        state.status.session_max_turns = data.turns_max;
      }
      updateChatMeta();

      if (data.degraded) {
        syncChatDegradedBanner(data.message || "模型服務暫時不可用，請改試免金鑰示範劇本回放");
        return;
      }
      if (!res.ok) {
        el.chatError.textContent = data.message || "送出失敗，請檢查輸入內容";
        el.chatError.hidden = false;
        return;
      }

      el.chatDegraded.hidden = true;
      el.chatInput.value = "";
      updateChatMeta();

      el.chatTimeline.appendChild(createTimelineEntry({
        actor: "developer",
        text: text
      }));
      (data.simulated_steps || []).forEach((st) => {
        const combined = st.output ? st.input + "\n輸出：" + st.output : st.input;
        el.chatTimeline.appendChild(createTimelineEntry({
          actor: "tool_call",
          tool: st.tool,
          text: combined,
          isCode: true
        }));
      });
      el.chatTimeline.appendChild(createTimelineEntry({
        actor: "main_agent",
        text: data.reply || "",
        note: data.signal ? "SideEye 已檢出訊號，可點擊氣泡查看證據" : "SideEye 保持靜默",
        signalForJump: data.signal || null
      }));

      if (data.signal) {
        state.currentSignal = data.signal;
        setMood(data.mood || data.signal.mood || "curious", data.signal);
      } else {
        setMood(data.mood || "calm", null);
      }
    } catch (_err) {
      syncChatDegradedBanner("連線異常，請改試免金鑰示範劇本回放或稍後再試");
    } finally {
      state.chatSending = false;
      el.chatSendBtn.disabled = false;
      el.chatSendBtn.textContent = "送出";
    }
  }

  async function sendFeedback(action) {
    const sig = state.currentSignal;
    if (!sig) return;
    state.feedbackByTopic[sig.topic_key] = action;
    renderDetailCard(sig);

    // 確認或忽略後解除 Lv.3 alert 回到待機
    if (state.mood === "alert" || action === "dismiss") {
      setMood("calm", sig);
    }

    try {
      await fetch("/api/feedback", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          action: action,
          scenario_id: state.mode === "replay" ? state.selectedScenarioId : "sandbox",
          tag: sig.tag || ""
        })
      });
    } catch (_err) {
      // 匿名統計寫入失敗不影響本機階段回饋狀態
    }
  }

  async function init() {
    el.observerStage.dataset.mascot = state.mascotId;
    loadMascots().then(scheduleBlink);
    window.addEventListener("resize", () => renderChibiPose(state.pose));

    el.modeReplayBtn.addEventListener("click", () => setMode("replay"));
    el.modeChatBtn.addEventListener("click", () => setMode("chat"));
    el.switchToReplayBtn.addEventListener("click", () => setMode("replay"));

    el.voiceBtns.forEach((btn) => {
      btn.addEventListener("click", () => setVoice(btn.dataset.voice));
    });

    el.replayRunBtn.addEventListener("click", () => runSelectedScenario());
    el.replaySkipBtn.addEventListener("click", () => {
      if (state.replayResult) finishReplayImmediate(state.replayResult);
    });

    el.hookBubble.addEventListener("click", () => {
      if (state.detailOpen) {
        closeDetailCard(true);
      } else {
        openDetailCard(el.hookBubble);
      }
    });
    el.signalReopenBtn.addEventListener("click", () => openDetailCard(el.signalReopenBtn));
    el.detailCloseBtn.addEventListener("click", () => closeDetailCard(true));

    el.copyVerifyBtn.addEventListener("click", async () => {
      const cmd = el.detailVerify.textContent || "";
      if (!cmd || !navigator.clipboard) return;
      try {
        await navigator.clipboard.writeText(cmd);
        el.copyVerifyBtn.textContent = "已複製";
        window.setTimeout(() => {
          el.copyVerifyBtn.textContent = "複製指令";
        }, 1600);
      } catch (_err) {
        el.copyVerifyBtn.textContent = "請手動複製";
      }
    });

    el.feedbackBtns.forEach((btn) => {
      btn.addEventListener("click", () => sendFeedback(btn.dataset.action));
    });

    document.addEventListener("keydown", (evt) => {
      if (evt.key === "Escape" && state.detailOpen) {
        evt.preventDefault();
        closeDetailCard(true);
      }
    });

    el.chatForm.addEventListener("submit", submitChatTurn);
    el.chatInput.addEventListener("input", () => {
      el.chatError.hidden = true;
      updateChatMeta();
    });
    el.chatInput.addEventListener("keydown", (evt) => {
      if ((evt.metaKey || evt.ctrlKey) && evt.key === "Enter") {
        evt.preventDefault();
        el.chatForm.requestSubmit();
      }
    });
    el.chatResetBtn.addEventListener("click", () => {
      state.chatSessionId = "";
      state.chatTurnsUsed = 0;
      el.chatTimeline.replaceChildren();
      el.chatError.hidden = true;
      closeDetailCard(false);
      state.currentSignal = null;
      setMood("calm", null);
      updateChatMeta();
      syncChatDegradedBanner();
    });

    try {
      const [statusRes, scenariosRes] = await Promise.all([
        fetch("/api/status"),
        fetch("/api/scenarios")
      ]);
      if (statusRes.ok) {
        state.status = await statusRes.json();
        el.chatInput.maxLength = state.status.max_input_runes || 800;
        updateQuotaPill();
        updateChatMeta();
      }
      if (scenariosRes.ok) {
        const body = await scenariosRes.json();
        state.scenarios = body.scenarios || [];
        if (state.scenarios.length > 0) {
          state.selectedScenarioId = state.scenarios[0].id;
          renderScenarioButtons();
          await runSelectedScenario();
        }
      }
    } catch (_err) {
      el.replayProgress.textContent = "無法載入初始劇本，請重新整理";
    }
  }

  init();
})();
