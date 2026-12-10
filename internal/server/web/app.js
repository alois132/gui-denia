/* ---------- 虚质粒子：升起即消解 ---------- */

(function particles() {
  const canvas = document.getElementById('rain');
  if (!canvas) return;
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
    canvas.style.display = 'none';
    return;
  }

  const ctx = canvas.getContext('2d');
  let w = 0;
  let h = 0;
  let motes = [];
  let last = 0;

  function make(startY) {
    return {
      x: Math.random() * w,
      y: startY !== undefined ? startY : Math.random() * h,
      base: Math.random() * 1.5 + 0.35,
      vy: -(Math.random() * 0.24 + 0.06),
      vx: (Math.random() - 0.5) * 0.14,
      a: Math.random() * 0.5 + 0.16,
      // 存在度：0 = 刚出现，1 = 完全消解
      life: Math.random(),
      drift: Math.random() * 0.0016 + 0.0007,
      ph: Math.random() * Math.PI * 2,
      pale: Math.random() < 0.12,
    };
  }

  function spawn() {
    const count = Math.max(60, Math.min(220, Math.round((w * h) / 9000)));
    motes = Array.from({ length: count }, () => make());
  }

  function resize() {
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    w = window.innerWidth;
    h = window.innerHeight;
    canvas.width = Math.floor(w * dpr);
    canvas.height = Math.floor(h * dpr);
    canvas.style.width = w + 'px';
    canvas.style.height = h + 'px';
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    spawn();
  }

  function draw(ts) {
    requestAnimationFrame(draw);
    if (document.hidden) return;
    if (ts - last < 33) return;
    last = ts;

    ctx.clearRect(0, 0, w, h);

    // 深处的高维空间：一点冷紫辉光
    const glow = ctx.createRadialGradient(w * 0.5, h * 0.44, 0, w * 0.5, h * 0.44, Math.max(w, h) * 0.7);
    glow.addColorStop(0, 'rgba(46, 26, 78, 0.55)');
    glow.addColorStop(0.55, 'rgba(22, 13, 40, 0.28)');
    glow.addColorStop(1, 'rgba(7, 5, 11, 0)');
    ctx.fillStyle = glow;
    ctx.fillRect(0, 0, w, h);

    for (const m of motes) {
      m.life += m.drift;
      if (m.life >= 1 || m.y < -14) {
        Object.assign(m, make(h + 14));
        m.life = 0;
        continue;
      }

      m.ph += 0.012;
      m.x += m.vx + Math.sin(m.ph) * 0.16;
      m.y += m.vy;

      // 频率逸散：越接近消失，半径越小、越透明
      const fade = 1 - m.life;
      const r = Math.max(0.2, m.base * (0.35 + 0.65 * fade));
      const alpha = m.a * fade * (0.55 + 0.45 * Math.sin(m.ph * 1.7));

      ctx.beginPath();
      ctx.arc(m.x, m.y, r, 0, Math.PI * 2);
      ctx.fillStyle = m.pale
        ? 'rgba(246, 236, 255,' + alpha.toFixed(3) + ')'
        : 'rgba(186, 150, 255,' + alpha.toFixed(3) + ')';
      ctx.fill();

      if (r > 0.9) {
        ctx.beginPath();
        ctx.arc(m.x, m.y, r * 4.5, 0, Math.PI * 2);
        ctx.fillStyle = 'rgba(150, 110, 230,' + (alpha * 0.045).toFixed(3) + ')';
        ctx.fill();
      }
    }
  }

  resize();
  window.addEventListener('resize', resize);
  requestAnimationFrame(draw);
})();

/* 虚质防壁：网格跟着指针，只在近处显形 */
(function barrier() {
  let queued = false;
  let px = 0;
  let py = 0;
  window.addEventListener('pointermove', (e) => {
    px = e.clientX;
    py = e.clientY;
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => {
      queued = false;
      const root = document.documentElement;
      root.style.setProperty('--mx', px + 'px');
      root.style.setProperty('--my', py + 'px');
    });
  }, { passive: true });
})();

/* ---------- DOM ---------- */

const chatEl = document.getElementById('chat');
const inputEl = document.getElementById('input');
const sendEl = document.getElementById('send');
const resetEl = document.getElementById('reset');
let emptyEl = document.getElementById('empty');
const modelEl = document.getElementById('model');
const hostEl = document.getElementById('host');
const toolsEl = document.getElementById('tools');

const shotRe = /\[screenshot\]\s+(\S+)/;

function newSessionId() {
  return 's_' + Math.random().toString(36).slice(2, 10);
}

let session = localStorage.getItem('denia.session') || newSessionId();
localStorage.setItem('denia.session', session);
let busy = false;

/* ---------- 渲染：一轮对话 = 轨迹 + 正文 ---------- */

function renderMarkdown(bot) {
  if (!window.DeniaMD) {
    bot.answer.innerHTML = escapeText(bot.raw);
    scrollBottom();
    return;
  }
  // 正文里不允许出现工具名/参数，先换成自然语言再渲染
  bot.answer.innerHTML = window.DeniaMD.render(window.DeniaMD.humanize(bot.raw));
  scrollBottom();
}

function scheduleRender(bot) {
  if (bot.renderTimer) return;
  bot.renderTimer = setTimeout(() => {
    bot.renderTimer = null;
    renderMarkdown(bot);
  }, 60);
}

function flushRender(bot) {
  if (bot.renderTimer) {
    clearTimeout(bot.renderTimer);
    bot.renderTimer = null;
  }
  renderMarkdown(bot);
}

function escapeText(s) {
  return String(s)
    .replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' }[c]))
    .replace(/\n/g, '<br>');
}

function scrollBottom() {
  chatEl.scrollTop = chatEl.scrollHeight;
  updateEdgeFade();
}

/* 只有真的能滚动时才淡出上下边缘；贴到顶/底那一侧不淡 */
function updateEdgeFade() {
  const max = chatEl.scrollHeight - chatEl.clientHeight;
  if (max <= 8) {
    chatEl.style.setProperty('--fade-top', '0px');
    chatEl.style.setProperty('--fade-bottom', '0px');
    return;
  }
  const st = chatEl.scrollTop;
  chatEl.style.setProperty('--fade-top', st > 6 ? '76px' : '0px');
  chatEl.style.setProperty('--fade-bottom', st < max - 6 ? '104px' : '0px');
}

chatEl.addEventListener('scroll', updateEdgeFade, { passive: true });
window.addEventListener('resize', updateEdgeFade);

function hideEmpty() {
  if (emptyEl && emptyEl.parentNode) emptyEl.remove();
}

function addAsk(text) {
  const el = document.createElement('div');
  el.className = 'turn user';
  const p = document.createElement('div');
  p.className = 'ask';
  p.textContent = text;
  el.appendChild(p);
  chatEl.appendChild(el);
  scrollBottom();
}

function addTurn() {
  const wrap = document.createElement('div');
  wrap.className = 'turn bot';

  const trace = document.createElement('div');
  trace.className = 'trace';
  trace.hidden = true;

  const head = document.createElement('button');
  head.className = 'trace-head';
  head.type = 'button';

  const steps = document.createElement('div');
  steps.className = 'steps';

  trace.appendChild(head);
  trace.appendChild(steps);

  const answer = document.createElement('div');
  answer.className = 'answer cursor';

  wrap.appendChild(trace);
  wrap.appendChild(answer);
  chatEl.appendChild(wrap);
  scrollBottom();

  const bot = {
    wrap, trace, head, steps, answer,
    raw: '',
    renderTimer: null,
    startedAt: Date.now(),
    stepCount: 0,
    collapsed: false,
    thinking: null,
    running: true,
  };

  head.addEventListener('click', () => {
    if (!bot.stepCount) return;
    bot.collapsed = !bot.collapsed;
    steps.hidden = bot.collapsed;
    renderHead(bot);
  });

  return bot;
}

function renderHead(bot) {
  const secs = ((Date.now() - bot.startedAt) / 1000).toFixed(1);
  const arrow = bot.collapsed ? '▸' : '▾';
  const what = bot.collapsed ? '步' : '步';
  if (bot.running) {
    bot.head.textContent = `▾ 执行中 · ${bot.stepCount} ${what}`;
    return;
  }
  bot.head.textContent = `${arrow} ${bot.stepCount} ${what} · ${secs}s`;
}

/* 一条轨迹行：▸ name args ......... result */
function addStep(bot, name, args) {
  bot.trace.hidden = false;
  bot.stepCount++;
  bot.toolCount = (bot.toolCount || 0) + 1;

  const row = document.createElement('div');
  row.className = 'step';

  const nm = document.createElement('span');
  nm.className = 'name';
  nm.textContent = window.DeniaMD ? window.DeniaMD.label(name, args) : name;

  const ar = document.createElement('span');
  ar.className = 'args';
  ar.textContent = window.DeniaMD ? window.DeniaMD.summary(name, args) : compact(args);

  const res = document.createElement('span');
  res.className = 'res';
  res.textContent = '…';

  const details = document.createElement('details');
  const summary = document.createElement('summary');
  summary.textContent = 'payload';
  const pre = document.createElement('pre');
  pre.textContent = name + ' ' + (args || '{}');
  details.appendChild(summary);
  details.appendChild(pre);

  row.appendChild(nm);
  row.appendChild(ar);
  row.appendChild(res);
  row.appendChild(details);
  row.style.cursor = 'pointer';
  row.addEventListener('click', (e) => {
    if (e.target.closest('details') && e.target.tagName !== 'SUMMARY') return;
    details.open = !details.open;
  });
  bot.steps.appendChild(row);
  renderHead(bot);
  scrollBottom();

  return { row, res, details, pre };
}

function finishStep(step, ev) {
  const text = ev.text || '';
  const first = (text.split('\n').find((l) => l.trim()) || '').trim();
  step.res.textContent = (ev.ok ? first : (ev.code ? ev.code + ' · ' + first : first)) || (ev.ok ? 'ok' : 'fail');
  step.res.title = first;
  if (!ev.ok) step.row.classList.add('err');
  step.pre.textContent = (ev.ok ? '[ok]\n' : '[fail]\n') + text;

  const shot = text.match(shotRe);
  if (shot) {
    const img = document.createElement('img');
    img.className = 'shot';
    img.loading = 'lazy';
    img.src = '/api/shot?path=' + encodeURIComponent(shot[1]);
    img.alt = 'window capture';
    step.details.appendChild(img);
  }
}

/* 思考过程也做成一条轨迹行，避免和正文抢注意力 */
function addThinking(bot) {
  bot.trace.hidden = false;
  const row = document.createElement('div');
  row.className = 'step think';

  const nm = document.createElement('span');
  nm.className = 'name';
  nm.textContent = 'thinking';

  const res = document.createElement('span');
  res.className = 'res';
  res.textContent = '思考中…';

  const details = document.createElement('details');
  const summary = document.createElement('summary');
  summary.textContent = '展开思路';
  const pre = document.createElement('pre');
  pre.textContent = '';
  details.appendChild(summary);
  details.appendChild(pre);

  row.appendChild(nm);
  row.appendChild(res);
  row.appendChild(details);
  bot.steps.insertBefore(row, bot.steps.firstChild);

  bot.thinking = { row, res, pre, chars: 0 };
  renderHead(bot);
}

function compact(args) {
  try {
    const o = typeof args === 'string' ? JSON.parse(args) : args;
    const s = JSON.stringify(o);
    return s.length > 56 ? s.slice(0, 56) + '…' : s;
  } catch {
    return String(args || '');
  }
}

function pretty(text) {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return String(text || '');
  }
}

/* 回答一开始，就把轨迹收起来（Kimi / DeepSeek 的做法） */
function collapseTrace(bot) {
  if (bot.collapsed || bot.stepCount === 0) return;
  bot.collapsed = true;
  bot.steps.hidden = true;
  renderHead(bot);
}

/* ---------- 事件 ---------- */

function handle(ev, bot) {
  switch (ev.type) {
    case 'thinking':
      if (!bot.thinking) addThinking(bot);
      bot.thinking.chars += (ev.text || '').length;
      bot.thinking.pre.textContent += ev.text || '';
      if (bot.thinking.pre.textContent.length > 4000) {
        bot.thinking.pre.textContent = bot.thinking.pre.textContent.slice(-4000);
      }
      bot.thinking.res.textContent = '思考 ' + bot.thinking.chars + ' 字';
      scrollBottom();
      break;

    case 'token':
      collapseTrace(bot);
      bot.raw += ev.text || '';
      scheduleRender(bot);
      break;

    case 'tool_call':
      bot.pendingStep = addStep(bot, ev.name, ev.args);
      break;

    case 'tool_result':
      if (bot.pendingStep) {
        finishStep(bot.pendingStep, ev);
        bot.pendingStep = null;
      }
      scrollBottom();
      break;

    case 'error': {
      const step = addStep(bot, 'error', '');
      step.res.textContent = ev.code || 'error';
      step.row.classList.add('err');
      step.pre.textContent = ev.text || '';
      scrollBottom();
      break;
    }

    case 'done':
      bot.running = false;
      flushRender(bot);
      bot.answer.classList.remove('cursor');
      renderHead(bot);
      break;
  }
}

/* ---------- 发送 ---------- */

async function send(text) {
  if (busy) return;
  const value = (text !== undefined ? text : inputEl.value).trim();
  if (!value) return;

  hideEmpty();
  inputEl.value = '';
  autoGrow();
  addAsk(value);
  const bot = addTurn();

  busy = true;
  setBusy(true);
  try {
    const resp = await fetch('/api/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ session, text: value }),
    });
    if (!resp.ok || !resp.body) throw new Error('HTTP ' + resp.status);

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buf = '';

    for (;;) {
      const { value: chunk, done } = await reader.read();
      if (done) break;
      buf += decoder.decode(chunk, { stream: true });

      let idx;
      while ((idx = buf.indexOf('\n\n')) >= 0) {
        const raw = buf.slice(0, idx);
        buf = buf.slice(idx + 2);
        const line = raw.split('\n').find((l) => l.startsWith('data: '));
        if (!line) continue;
        try {
          handle(JSON.parse(line.slice(6)), bot);
        } catch {
          /* 心跳 */
        }
      }
    }
  } catch (e) {
    bot.raw += (bot.raw ? '\n\n' : '') + '!! request failed: ' + e.message;
    flushRender(bot);
  } finally {
    bot.running = false;
    bot.answer.classList.remove('cursor');
    renderHead(bot);
    busy = false;
    setBusy(false);
  }
}

function setBusy(v) {
  sendEl.disabled = v;
  sendEl.textContent = v ? '发送中' : '发送';
}

/* ---------- 交互 ---------- */

function autoGrow() {
  inputEl.style.height = 'auto';
  inputEl.style.height = Math.min(inputEl.scrollHeight, 160) + 'px';
}

chatEl.addEventListener('click', (e) => {
  const btn = e.target.closest('.code-copy');
  if (!btn) return;
  const code = btn.closest('.code-block')?.querySelector('code');
  if (!code) return;
  const text = code.textContent;
  const done = () => { btn.textContent = 'copied'; setTimeout(() => { btn.textContent = 'copy'; }, 1200); };
  if (navigator.clipboard) navigator.clipboard.writeText(text).then(done, done);
});

inputEl.addEventListener('input', autoGrow);
inputEl.addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    send();
  }
});
sendEl.addEventListener('click', () => send());

document.querySelectorAll('.chips button').forEach((b) => {
  b.addEventListener('click', () => send(b.dataset.text));
});

resetEl.addEventListener('click', async () => {
  try {
    await fetch('/api/reset', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ session }),
    });
  } catch {
    /* ignore */
  }
  session = newSessionId();
  localStorage.setItem('denia.session', session);
  chatEl.innerHTML =
    '<div class="empty"><p class="lead">◇ session cleared · context = ∅</p>' +
    '<p class="lead dim">工具与电脑状态保持不变。</p></div>';
  emptyEl = document.getElementById('empty');
});

/* ---------- 模型配置面板 ---------- */

const overlay = document.getElementById('settings');
const cfgBase = document.getElementById('cfg-base');
const cfgModel = document.getElementById('cfg-model');
const cfgKey = document.getElementById('cfg-key');
const cfgHint = document.getElementById('cfg-hint');
const cfgStatus = document.getElementById('cfg-status');
const cfgSave = document.getElementById('cfg-save');
const cfgTest = document.getElementById('cfg-test');

function cfgStatusText(text, kind) {
  cfgStatus.textContent = text;
  cfgStatus.className = 'panel-status' + (kind ? ' ' + kind : '');
}

async function openSettings() {
  overlay.hidden = false;
  cfgStatusText('', '');
  try {
    const resp = await fetch('/api/config');
    const c = await resp.json();
    cfgBase.value = c.base_url || '';
    cfgModel.value = c.model || '';
    cfgKey.value = '';
    cfgKey.placeholder = c.has_key ? '已保存 ' + c.key_hint + '，留空则不改' : '粘贴 API Key';
    cfgHint.textContent =
      '当前模型 ' + (c.model || c.provider || '未配置') +
      ' · 被操作端 ' + (c.host || '-') +
      (c.can_edit ? ' · 配置文件 ' + c.config_path : ' · 启动时未指定配置文件，只读');
    cfgSave.disabled = !c.can_edit;
    cfgTest.disabled = false;
  } catch (e) {
    cfgHint.textContent = '读取失败：' + e.message;
  }
  setTimeout(() => cfgBase.focus(), 30);
}

function closeSettings() {
  overlay.hidden = true;
}

function cfgPayload() {
  const body = { base_url: cfgBase.value.trim(), model: cfgModel.value.trim() };
  const k = cfgKey.value.trim();
  if (k) body.api_key = k;
  return body;
}

cfgTest.addEventListener('click', async () => {
  cfgTest.disabled = true;
  cfgStatusText('testing…', '');
  try {
    const resp = await fetch('/api/config/test', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(cfgPayload()),
    });
    const r = await resp.json();
    if (r.ok) {
      cfgStatusText('ok · ' + r.latency_ms + 'ms · ' + (r.reply || ''), 'ok');
    } else {
      cfgStatusText('fail · ' + (r.error || 'unknown'), 'err');
    }
  } catch (e) {
    cfgStatusText('fail · ' + e.message, 'err');
  } finally {
    cfgTest.disabled = false;
  }
});

cfgSave.addEventListener('click', async () => {
  cfgSave.disabled = true;
  cfgStatusText('saving…', '');
  try {
    const resp = await fetch('/api/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(cfgPayload()),
    });
    if (!resp.ok) {
      cfgStatusText('fail · ' + (await resp.text()).trim(), 'err');
      return;
    }
    const c = await resp.json();
    cfgStatusText('saved · 从下一条消息开始生效', 'ok');
    cfgKey.value = '';
    cfgKey.placeholder = c.has_key ? '已保存 ' + c.key_hint + '，留空则不改' : '粘贴 API Key';
    modelEl.textContent = '模型 ' + (c.model || c.provider || 'mock');
    setTimeout(closeSettings, 700);
  } catch (e) {
    cfgStatusText('fail · ' + e.message, 'err');
  } finally {
    cfgSave.disabled = false;
  }
});

document.getElementById('cfg-open').addEventListener('click', openSettings);
document.getElementById('cfg-close').addEventListener('click', closeSettings);
overlay.addEventListener('click', (e) => {
  if (e.target === overlay) closeSettings();
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && !overlay.hidden) closeSettings();
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    overlay.hidden ? openSettings() : closeSettings();
  }
});

/* ---------- 开发预览：?demo=1 ---------- */

function renderDemo() {
  hideEmpty();
  addAsk('帮我启动一下网易云');
  const bot = addTurn();

  handle({ type: 'thinking', text: '用户想启动网易云音乐，但不确定 bundle id，先搜已安装应用。' }, bot);
  handle({ type: 'tool_call', name: 'computer_find_app', args: '{"query":"网易云"}' }, bot);
  handle({
    type: 'tool_result', ok: true,
    text: '找到 1 个匹配：\n- 网易云音乐\tcom.netease.163music\t未运行',
  }, bot);
  handle({ type: 'tool_call', name: 'computer_launch', args: '{"app":"com.netease.163music"}' }, bot);
  handle({ type: 'tool_result', ok: true, text: '已启动 网易云音乐（1 个窗口）。' }, bot);
  handle({ type: 'tool_call', name: 'computer_observe', args: '{"app":"com.netease.163music","screenshot":true}' }, bot);
  handle({
    type: 'tool_result', ok: false, code: 'STALE_OBSERVATION',
    text: 'APP_NOT_SURFACE: 该应用在运行但没有窗口（可能在后台、菜单栏或还在启动）',
  }, bot);

  const answer = [
    '### 已启动并观察',
    '',
    '网易云音乐已经启动，主界面可用。但有两点需要说明：',
    '',
    '- **AX 树几乎是空的**（只有 1 个窗口节点），属于自绘界面',
    '- 要操作里面的按钮，只能 *看截图点坐标*',
    '',
    '| 能力 | 是否可用 |',
    '| --- | --- |',
    '| 启动 / 切换 | ✅ |',
    '| 读控件编号 | ❌ |',
    '| 坐标点击 | ✅（0-1000） |',
    '',
    '下一步可以这么试：',
    '',
    '```bash',
    'denia run-macos --dry-run',
    '```',
    '',
    '或者直接让我截个图，我看看当前界面长什么样。',
  ].join('\n');
  handle({ type: 'token', text: answer }, bot);
  handle({ type: 'done', ok: true }, bot);

  // ?demo=1&open=1 时保持轨迹展开，方便看样式
  if (new URLSearchParams(location.search).get('open') === '1') {
    bot.collapsed = false;
    bot.steps.hidden = false;
    renderHead(bot);
  }
}

/* ---------- 启动 ---------- */

(async function init() {
  try {
    const resp = await fetch('/api/info');
    const info = await resp.json();
    modelEl.textContent = '模型 ' + (info.model || info.provider || '未知');
    hostEl.textContent = '被操作端 ' + (info.host || '无');
    toolsEl.textContent = '工具 ' + (info.tools ? info.tools.length : 0) + ' 个';
  } catch {
    modelEl.textContent = '离线';
  }

  // 调试：?scroll=120 把聊天区滚到指定位置，方便看边缘溶解
  const sTop = new URLSearchParams(location.search).get('scroll');
  if (sTop) {
    chatEl.scrollTop = parseInt(sTop, 10) || 0;
    updateEdgeFade();
  }

  if (new URLSearchParams(location.search).get('cfg') === '1') {
    openSettings();
  }

  if (new URLSearchParams(location.search).get('demo') === '1') {
    renderDemo();
    return;
  }

  try {
    const resp = await fetch('/api/history?session=' + encodeURIComponent(session));
    const data = await resp.json();
    const msgs = data.messages || [];
    if (msgs.length) {
      hideEmpty();
      for (const m of msgs) {
        if (m.role === 'user') {
          addAsk(m.content);
        } else {
          const bot = addTurn();
          bot.running = false;
          bot.raw = m.content;
          flushRender(bot);
          bot.answer.classList.remove('cursor');
        }
      }
      scrollBottom();
    }
  } catch {
    /* 没有历史 */
  }
})();
