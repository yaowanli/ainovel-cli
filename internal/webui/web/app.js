'use strict';

// 前端只依赖两个契约：REST（命令）+ SSE（事实流）。所有状态都从 SSE 的 snapshot
// 重建，不做本地乐观更新——引擎是唯一事实源。

const $ = (s) => document.querySelector(s);
const el = (t, cls, txt) => {
  const n = document.createElement(t);
  if (cls) n.className = cls;
  if (txt !== undefined) n.textContent = txt;
  return n;
};

const state = {
  projects: new Map(),
  selected: null,
  events: new Map(),   // id -> 行元素（进行中的调用原地更新）
  order: [],
  stream: '',
  chapter: 0,
};

function toast(msg) {
  const t = $('#toast');
  t.textContent = msg;
  t.style.display = 'block';
  clearTimeout(toast._t);
  toast._t = setTimeout(() => (t.style.display = 'none'), 4000);
}

function authToken() {
  const urlTok = new URLSearchParams(location.search).get('token') || '';
  return (localStorage.getItem('ainovel_token') || urlTok || '').trim();
}

function withToken(path) {
  const tok = authToken();
  if (!tok) return path;
  return path + (path.includes('?') ? '&' : '?') + 'token=' + encodeURIComponent(tok);
}

async function api(path, body) {
  const headers = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const tok = authToken();
  if (tok) headers['Authorization'] = 'Bearer ' + tok;
  const opt = body === undefined
    ? { headers }
    : { method: 'POST', headers, body: JSON.stringify(body) };
  const res = await fetch(path, opt);
  const text = await res.text();
  let data = {};
  try { data = text ? JSON.parse(text) : {}; } catch (_) { data = { error: text }; }
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

// ── 渲染：项目列表 ──

// holderLabel 说明是谁占着这本书。服务端只能确定是 ainovel 家族的哪个二进制，
// 区分不出 TUI 与 headless（同一个可执行文件），所以文案落在"CLI/TUI"这一档。
function holderLabel(p) {
  const h = p.holder || {};
  if (h.kind === 'server') return '被另一个服务端占用';
  if (h.kind === 'cli') return '被 TUI / CLI 占用';
  return '被其他进程占用';
}

function isLocked(p) { return !!p && p.state === 'locked'; }

// 占用期间禁用全部控制按钮：服务端本来就驱动不了这本书（上游跨进程 flock），
// 与其让用户点下去吃一个 409，不如直接置灰并说明原因。
// 只有"控制"按钮受占用门禁约束。读章节、刷新列表是纯读，必须永远可用——
// 上游独占锁只挡驱动，不挡读。
const CONTROLS = ['#b-resume', '#b-abort', '#b-review', '#b-auto', '#b-next', '#b-steer', '#b-continue'];

function renderLockBanner() {
  let box = document.getElementById('lockbox');
  const p = state.projects.get(state.selected);
  if (!isLocked(p)) { if (box) box.remove(); return; }
  if (!box) {
    box = el('div');
    box.id = 'lockbox';
    box.style.cssText = 'background:#13233d;border:1px solid #2b4a7d;color:#cfe3ff;padding:7px 9px;border-radius:6px;margin-bottom:8px;font-size:12px';
    $('#stat').after(box);
  }
  const h = p.holder || {};
  box.textContent = `本书正被 ${holderLabel(p)}（PID ${h.pid || '?'}${h.name ? ' · ' + h.name : ''}）驱动，控制已禁用。关闭那个终端后本页会自动恢复可操作；数据仍可阅读。`;
  for (const sel of CONTROLS) { const b = $(sel); if (b) b.disabled = true; }
}

function unlockControls() {
  for (const sel of CONTROLS) { const b = $(sel); if (b) b.disabled = false; }
}

function renderList() {
  const box = $('#list');
  box.textContent = '';
  if (state.projects.size === 0) {
    box.appendChild(el('div', 'hint', '还没有项目。左下角写一句话需求即可开新书。'));
    return;
  }
  for (const p of [...state.projects.values()].sort((a, b) => a.id.localeCompare(b.id))) {
    const card = el('div', 'card' + (p.id === state.selected ? ' sel' : ''));
    const head = el('div', 'row');
    head.appendChild(el('div', 't', p.title || p.id));
    head.appendChild(el('span', 'grow'));
    const st = el('span', 'tag ' + (p.error ? 'err' : p.state), stateLabel(p));
    head.appendChild(st);
    card.appendChild(head);
    const sub = el('div', 'sub', `${p.id} · ${p.completed || 0} 章` + (p.total_chapters ? ` / ${p.total_chapters}` : ''));
    if (p.state === 'locked') {
    const h = p.holder || {};
    card.appendChild(el('div', 'sub', `${holderLabel(p)} · PID ${h.pid || '?'}`));
  }
  if (p.dir && p.dir.indexOf('/workspace/') < 0) {
      sub.textContent += ' · 挂载 · ' + p.dir;
      sub.title = p.dir;
    }
    card.appendChild(sub);
    if (p.cost_usd) card.appendChild(el('div', 'sub', `花费 $${p.cost_usd.toFixed(2)}`));
    if (p.total_chapters && p.completed < p.total_chapters) {
      const bar = el('div', 'bar');
      const i = el('i');
      i.style.width = Math.round((p.completed / p.total_chapters) * 100) + '%';
      bar.appendChild(i);
      card.appendChild(bar);
    }
    card.onclick = () => select(p.id);
    box.appendChild(card);
  }
  const shelf = $('#shelf');
  if (shelf && shelf.style.display !== 'none') renderShelf();
}

// ── 书架 ──

const COVER_PALETTES = [
  ['#1f3b73', '#3b6ea5'], ['#5a2030', '#9c4154'], ['#1f4d3d', '#3f7d63'],
  ['#4a2f5c', '#7b4f92'], ['#5c3a1e', '#a56534'], ['#273142', '#4f5d76'],
  ['#4b3b1a', '#8f7330'], ['#203f55', '#3c7891'], ['#5b2638', '#a24b64'],
];

function coverPalette(id, title) {
  const s = (id || '') + (title || '');
  let h = 0;
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0;
  return COVER_PALETTES[h % COVER_PALETTES.length];
}

function shelfStatus(p) {
  if (p.error) return { text: '异常', cls: 'err', group: 'paused' };
  if (p.state === 'running') return { text: '创作中', cls: 'running', group: 'running' };
  if (p.state === 'locked') return { text: holderLabel(p), cls: 'locked', group: 'locked' };
  if (p.phase === 'complete') return { text: '已完结', cls: 'done', group: 'complete' };
  if (p.state === 'paused') return { text: '已暂停', cls: 'paused', group: 'paused' };
  if (p.state === 'done') return { text: '已停止', cls: 'done', group: 'paused' };
  return { text: '待命', cls: 'idle', group: 'paused' };
}

function renderShelf() {
  const grid = $('#shelf-grid');
  if (!grid) return;
  const q = ($('#shelf-search').value || '').trim().toLowerCase();
  const filter = $('#shelf-filter').value || 'all';
  const sortBy = $('#shelf-sort').value || 'title';
  let books = [...state.projects.values()].filter((p) => {
    const st = shelfStatus(p);
    if (filter !== 'all' && st.group !== filter && !(filter === 'complete' && p.phase === 'complete')) return false;
    if (q) {
      const hay = ((p.title || '') + ' ' + (p.id || '') + ' ' + (p.synopsis || '')).toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
  books.sort((a, b) => {
    if (sortBy === 'progress') {
      const pa = a.total_chapters ? (a.completed || 0) / a.total_chapters : 0;
      const pb = b.total_chapters ? (b.completed || 0) / b.total_chapters : 0;
      return pb - pa || (a.title || a.id).localeCompare(b.title || b.id);
    }
    if (sortBy === 'id') return a.id.localeCompare(b.id);
    return (a.title || a.id).localeCompare(b.title || b.id, 'zh-CN');
  });
  grid.textContent = '';
  $('#shelf-empty').style.display = books.length ? 'none' : '';
  $('#shelf-empty').textContent = state.projects.size ? '没有符合筛选条件的书。' : '书架空空的，先在左侧新建一本书吧。';
  $('#shelf-count').textContent = `${books.length} / ${state.projects.size} 本`;

  for (const p of books) {
    const st = shelfStatus(p);
    const title = p.title || p.id;
    const pal = coverPalette(p.id, title);
    const card = el('div', 'book-card' + (p.id === state.selected ? ' sel' : ''));
    card.dataset.id = p.id;
    const cover = el('div', 'book-cover');
    cover.style.background = `linear-gradient(145deg, ${pal[0]}, ${pal[1]})`;
    cover.appendChild(el('div', 'book-badge', st.text));
    cover.appendChild(el('div', 'book-title', title));
    cover.appendChild(el('div', 'book-char', (title || '书').trim().slice(0, 1)));
    card.appendChild(cover);

    const meta = el('div', 'book-meta');
    meta.appendChild(el('div', 'book-name', title));
    const total = p.total_chapters || 0;
    const done = p.completed || 0;
    const progressText = total ? `${done} / ${total} 章` : `${done} 章`;
    meta.appendChild(el('div', 'book-sub', `${st.text} · ${progressText}${p.cost_usd ? ' · $' + p.cost_usd.toFixed(2) : ''}`));
    meta.appendChild(el('div', 'book-sub', p.id));
    meta.appendChild(el('div', 'book-syn', p.synopsis || '（暂无简介）'));
    if (total) {
      const bar = el('div', 'book-progress');
      const i = el('i');
      i.style.width = Math.min(100, Math.round((done / total) * 100)) + '%';
      bar.appendChild(i);
      meta.appendChild(bar);
    }
    const actions = el('div', 'book-actions');
    const openBtn = el('button', 'pri', '打开');
    openBtn.onclick = (e) => { e.stopPropagation(); openFromShelf(p.id, false); };
    actions.appendChild(openBtn);
    if (done > 0) {
      const readBtn = el('button', null, '阅读最新章');
      readBtn.onclick = (e) => { e.stopPropagation(); openFromShelf(p.id, true); };
      actions.appendChild(readBtn);
    }
    meta.appendChild(actions);
    card.appendChild(meta);
    card.onclick = () => openFromShelf(p.id, false);
    grid.appendChild(card);
  }
}

function openShelf() {
  const shelf = $('#shelf');
  if (!shelf) return;
  shelf.style.display = 'flex';
  renderShelf();
}
function closeShelf() {
  const shelf = $('#shelf');
  if (shelf) shelf.style.display = 'none';
}
function openFromShelf(id, readLatest) {
  select(id);
  closeShelf();
  if (readLatest) {
    const p = state.projects.get(id);
    const n = (p && p.completed) || 0;
    showPane('chapters');
    if (n) refreshChapters(id).then(() => loadChapter(n));
  }
}

$('#open-shelf').onclick = openShelf;
$('#shelf-close').onclick = closeShelf;
$('#shelf-refresh').onclick = () => refreshProjects().then(renderShelf);
$('#shelf-search').addEventListener('input', renderShelf);
$('#shelf-filter').onchange = renderShelf;
$('#shelf-sort').onchange = renderShelf;
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && $('#shelf').style.display !== 'none') closeShelf();
});

// refreshProjects 重新拉一次项目列表。被占用的项目不会推送状态变化，只能靠轮询。
async function refreshProjects() {
  try {
    const list = await api('/api/projects');
    state.projects.clear();
    for (const p of list) state.projects.set(p.id, p);
    renderList();
    if (state.selected) renderStat();
  } catch (_) { /* 断线时静默，SSE 重连后会补 */ }
}

function stateLabel(p) {
  if (p.error) return '异常';
  if (p.state === 'running') return '运行中';
  if (p.state === 'done') return p.phase === 'complete' ? '完本' : '已停';
  if (p.state === 'paused') return '暂停';
  if (p.state === 'idle') return '待命';
  // locked = 同一本书正被另一个进程驱动：数据照常显示，但服务端不能接管。
  if (p.state === 'locked') return holderLabel(p);
  return '未在服务端打开';
}

function renderStat() {
  const box = $('#stat');
  box.textContent = '';
  const p = state.projects.get(state.selected);
  if (!p) {
    $('#cur-title').textContent = '未选择项目';
    $('#cur-state').textContent = '-';
    box.appendChild(el('div', 'hint', '从左侧选择一个项目。'));
    return;
  }
  $('#cur-title').textContent = p.title || p.id;
  $('#cur-state').textContent = stateLabel(p);
  $('#cur-state').className = 'tag ' + (p.error ? 'err' : p.state);
  if (isLocked(p)) renderLockBanner(); else { unlockControls(); const b = document.getElementById('lockbox'); if (b) b.remove(); }

  const kv = el('div', 'kv');
  const L = p.live || {};
  const put = (k, v) => { if (v !== undefined && v !== '' && v !== 0) { kv.appendChild(el('b', null, k)); kv.appendChild(el('span', null, String(v))); } };
  put('目录', p.dir);
  put('模型', L.model || (L.provider ? '' : ''));
  put('provider', L.provider);
  put('推理', L.thinking);
  put('风格', L.style);
  put('阶段', `${L.phase || p.phase || '-'}${L.flow ? ' / ' + L.flow : ''}`);
  put('进度', `${L.completed || p.completed || 0} 章 · ${L.words || 0} 字`);
  put('上下文', L.context_window ? `${L.context_window}` : '');
  put('Token', L.total_input_tokens ? `in ${L.total_input_tokens} / out ${L.total_output_tokens}` : '');
  put('缓存', L.cache_capable && L.total_cache_read_tokens ? `read ${L.total_cache_read_tokens}` : '');
  put('花费', L.total_cost_usd ? `$${L.total_cost_usd.toFixed(3)}${L.budget_limit_usd ? ' / $' + L.budget_limit_usd : ''}` : '');
  put('推进模式', L.advance_mode === 'review' ? '逐章验收' : '自动');
  if (L.advance_hold) put('待放行', L.advance_hold_reason);
  if (L.pending_rewrites && L.pending_rewrites.length) put('待重写', L.pending_rewrites.join(','));
  if (L.pending_steer) put('待处理干预', L.pending_steer);
  put('状态', L.status_label);
  box.appendChild(kv);
  if (p.synopsis) {
    const s = el('div', 'sub', p.synopsis);
    s.style.marginTop = '8px';
    s.style.whiteSpace = 'pre-wrap';
    box.appendChild(s);
  }

  // agent 面板
  for (const a of L.agents || []) {
    const n = el('div', 'agent');
    n.appendChild(el('div', 'row')).appendChild(el('div', 't', a.Name));
    n.appendChild(el('div', 'st', `${a.State}${a.Summary ? ' · ' + a.Summary : ''}`));
    if (a.Context && a.Context.Percent > 0) {
      n.appendChild(el('div', 'st', `上下文 ${(a.Context.Percent * 100).toFixed(0)}% · ${a.Context.Scope} · ${a.Context.Strategy}`));
    }
    box.appendChild(n);
  }
  $('#ctx').textContent = L.context_window ? `ctx ${L.context_window}` : '';
}

// ── 渲染：事件流 ──

function pushEvent(ev) {
  const log = $('#log');
  const atBottom = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
  let node = ev.id ? state.events.get(ev.id) : null;
  if (!node) {
    node = el('div', 'ev');
    node.appendChild(el('span', 'c'));
    node.appendChild(el('span', 'txt'));
    node.appendChild(el('span', 'ms'));
    log.appendChild(node);
    if (ev.id) {
      state.events.set(ev.id, node);
      // 只在新建时登记：更新路径重复 push 会让 400 条上限提前淘汰仍在更新的 id，
      // 下次更新时 map miss → 追加新节点 → 完成事件跑到日志最末尾。
      state.order.push(ev.id);
      if (state.order.length > 400) {
        const old = state.order.shift();
        if (old && state.events.get(old)) state.events.get(old).remove();
        state.events.delete(old);
      }
    }
  }
  node.className = 'ev ' + ev.category + (ev.running ? ' running' : '');
  node.children[0].textContent = `${fmtTime(ev.time)} ${ev.category}${ev.agent ? '/' + ev.agent : ''}`;
  node.children[1].textContent = ev.summary || ev.detail || '';
  node.children[2].textContent = ev.duration_ms ? `${(ev.duration_ms / 1000).toFixed(1)}s` : '';
  if (atBottom) log.scrollTop = log.scrollHeight;
}

function fmtTime(t) {
  if (!t) return '--:--:--';
  const d = new Date(t);
  const p = (n) => String(n).padStart(2, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

// ── 渲染：输出流 / 章节 ──

// STREAM_LIMIT 兜住长时间生成：state.stream 只在收到 clear 时重置，而 clear 与
// delta 走同一条会"丢最旧"的订阅缓冲——丢掉一个 clear 就意味着本轮输出再也
// 清不空，且每次 pushDelta 都要重排整段文本（长轮次下是 O(n²) 的 DOM 工作）。
const STREAM_LIMIT = 200000;

function pushDelta(text) {
  const out = $('#out');
  if (out.dataset.mode !== 'stream') { out.textContent = ''; out.dataset.mode = 'stream'; }
  state.stream += text;
  if (state.stream.length > STREAM_LIMIT) {
    state.stream = state.stream.slice(state.stream.length - STREAM_LIMIT);
  }
  out.textContent = state.stream;
  out.scrollTop = out.scrollHeight;
}

function clearStream() {
  state.stream = '';
  const out = $('#out');
  out.dataset.mode = 'stream';
  out.textContent = '';
}

function showChapter(n, content) {
  const out = $('#out');
  out.dataset.mode = 'chapter';
  out.textContent = '';
  out.appendChild(el('div', 'hint', `第 ${n} 章`));
  out.appendChild(el('pre', 'ch', content));
}

// ── SSE ──

let globalES = null;
function connectGlobal() {
  // 单例：每次刷新都新建 EventSource 会永久泄漏服务端订阅者（一个 goroutine +
  // 一个 512 槽通道），且每次 publish 的扇出成本翻倍。
  if (globalES) globalES.close();
  const es = new EventSource(withToken('/api/events'));
  globalES = es;
  es.addEventListener('open', () => { $('#conn').textContent = '已连接'; $('#conn').className = 'tag done'; });
  es.addEventListener('error', () => { $('#conn').textContent = '重连中'; $('#conn').className = 'tag err'; });
  es.addEventListener('snapshot', (m) => {
    const s = JSON.parse(m.data).data;
    state.projects.set(s.id, s);
    renderList();
    if (s.id === state.selected) renderStat();
  });
  es.addEventListener('error', (m) => {
    if (m.data) { try { toast(JSON.parse(m.data).data.error); } catch (_) {} }
  });
}

let projES = null;
function select(id) {
  state.selected = id;
  $('#log').textContent = '';
  state.events.clear();
  state.order = [];
  clearStream();
  renderList();
  // renderStat 内部已经按 locked 状态决定置灰/解锁，这里不能再无条件 unlockControls()，
  // 否则"选中一本被占用的书"会把刚禁用的按钮全部重新打开。
  renderStat();
  if (projES) projES.close();
  projES = new EventSource(withToken(`/api/projects/${id}/events`));
  projES.addEventListener('snapshot', (m) => {
    const s = JSON.parse(m.data).data;
    state.projects.set(s.id, s);
    renderList();
    if (s.id === state.selected) renderStat();
  });
  projES.addEventListener('event', (m) => pushEvent(JSON.parse(m.data).data));
  projES.addEventListener('delta', (m) => pushDelta(JSON.parse(m.data).data));
  projES.addEventListener('clear', () => clearStream());
  projES.addEventListener('error', (m) => {
    if (m.data) { try { toast(JSON.parse(m.data).data.error); } catch (_) {} }
  });
  refreshChapters(id);
}

// ── 交互 ──

function act(fn) {
  return async () => {
    if (!state.selected) { toast('先选一个项目'); return; }
    const p = state.projects.get(state.selected);
    if (isLocked(p)) { toast(holderLabel(p) + '：请先关闭那个进程'); return; }
    try { await fn(state.selected); } catch (e) { toast(e.message); }
  };
}

$('#np-file').onchange = async () => {
  const f = $('#np-file').files && $('#np-file').files[0];
  if (!f) return;
  const text = await f.text();
  $('#np-prompt').value = text;
  toast('已读取文件：' + f.name);
};

$('#np-go').onclick = async () => {
  const prompt = $('#np-prompt').value.trim();
  if (!prompt) { toast('写一句话需求'); return; }
  try {
    const r = await api('/api/projects', { id: $('#np-id').value.trim(), prompt });
    $('#np-prompt').value = '';
    $('#np-id').value = '';
    // Start 失败时服务端返回 202（项目已建、只是没开写），仍要选中它，
    // 否则用户看到一个"建了但界面跳不过去"的项目。
    select(r.id);
    if (r.error) toast(r.error);
  } catch (e) { toast(e.message); }
};
$('#np-scan').onclick = () => refreshProjects();
$('#mt-go').onclick = async () => {
  const dir = $('#mt-dir').value.trim();
  if (!dir) { toast('填书目录绝对路径'); return; }
  try {
    const r = await api('/api/projects/mount', { dir });
    $('#mt-dir').value = '';
    select(r.id);
  } catch (e) { toast(e.message); }
};

$('#b-resume').onclick = act((id) => api(`/api/projects/${id}/resume`, {}));
$('#b-abort').onclick = act((id) => api(`/api/projects/${id}/abort`, {}));
$('#b-next').onclick = act((id) => api(`/api/projects/${id}/next`, {}));
$('#b-review').onclick = act((id) => api(`/api/projects/${id}/advance`, { mode: 'review' }));
$('#b-auto').onclick = act((id) => api(`/api/projects/${id}/advance`, { mode: 'auto' }));
$('#b-steer').onclick = act(async (id) => {
  const text = $('#steer').value.trim();
  if (!text) { toast('干预内容为空'); throw new Error('干预内容为空'); }
  await api(`/api/projects/${id}/steer`, { text });
  $('#steer').value = '';
});
$('#b-continue').onclick = act(async (id) => {
  const text = $('#steer').value.trim();
  await api(`/api/projects/${id}/continue`, { text });
  $('#steer').value = '';
});
// 读章节不受占用门禁约束：书被 TUI 占着时正文照样读得到。
$('#b-chapter').onclick = async () => {
  if (!state.selected) { toast('先选一个项目'); return; }
  try {
    const p = state.projects.get(state.selected);
    const n = (p && p.completed) || 0;
    if (!n) { toast('还没有已完成章节'); return; }
    const r = await api(`/api/projects/${state.selected}/chapters/${n}`);
    showChapter(r.chapter, r.content);
  } catch (e) { toast(e.message); }
};

$('#steer').addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); $('#b-steer').click(); }
});

// ── 页签 / 章节 / 工具 / 模型 ──

function showPane(name) {
  for (const n of ['out', 'chapters', 'tools', 'models']) {
    const pane = document.getElementById('pane-' + n);
    if (pane) pane.style.display = n === name ? '' : 'none';
  }
  for (const b of document.querySelectorAll('.tabbtn')) b.classList.toggle('sel', b.dataset.tab === name);
  if (name === 'models') loadModels();
  if (name === 'chapters') refreshChapters();
}

for (const b of document.querySelectorAll('.tabbtn')) b.onclick = () => showPane(b.dataset.tab);

function showTool(v) {
  const box = $('#tool-result');
  if (!box) return;
  if (v && typeof v === 'object' && typeof v.markdown === 'string') {
    box.textContent = v.markdown;
    return;
  }
  box.textContent = typeof v === 'string' ? v : JSON.stringify(v, null, 2);
}

async function toolCall(label, path, body, render) {
  showTool('正在执行：' + label + ' ...');
  try {
    const r = await api(path, body);
    showTool(render ? render(r) : (r.data !== undefined ? r.data : r));
    refreshProjects();
  } catch (e) {
    showTool(label + ' 失败：' + e.message);
    toast(e.message);
  }
}

function selectedID() {
  if (!state.selected) { toast('先选一个项目'); return null; }
  return state.selected;
}
function numVal(sel) {
  const v = parseInt($(sel).value, 10);
  return Number.isFinite(v) ? v : 0;
}

async function refreshChapters(id) {
  const pid = id || state.selected;
  const sel = $('#chapter-select');
  if (!pid || !sel) return;
  try {
    const r = await api(`/api/projects/${pid}/chapters`);
    const list = (r.data && r.data.chapters) || [];
    const cur = sel.value;
    sel.textContent = '';
    for (const c of list) {
      const opt = el('option', null, `第 ${c.chapter} 章 ${c.title || ''} · ${c.words || 0} 字`);
      opt.value = String(c.chapter);
      sel.appendChild(opt);
    }
    if (cur && [...sel.options].some(o => o.value === cur)) sel.value = cur;
  } catch (_) { /* 未打开项目或无章节 */ }
}

async function loadChapter(n) {
  const pid = state.selected;
  if (!pid) return;
  const ch = n || numVal('#chapter-select');
  if (!ch) { toast('先选择章节'); return; }
  try {
    const r = await api(`/api/projects/${pid}/chapters/${ch}`);
    $('#chapter-view').textContent = r.content || '';
    showPane('chapters');
  } catch (e) { toast(e.message); }
}

$('#ch-refresh').onclick = () => refreshChapters();
$('#ch-load').onclick = () => loadChapter();

// 验收 / 同步 / 导出
$('#t-verify').onclick = () => { const id = selectedID(); if (id) toolCall('验收', `/api/projects/${id}/verify`, {}); };
$('#t-sync-check').onclick = () => { const id = selectedID(); if (id) toolCall('检查手改', `/api/projects/${id}/sync`, { check: true }); };
$('#t-sync').onclick = () => { const id = selectedID(); if (id) toolCall('接纳手改', `/api/projects/${id}/sync`, { check: false }); };
$('#t-export').onclick = () => {
  const id = selectedID(); if (!id) return;
  toolCall('导出', `/api/projects/${id}/export`, {
    format: $('#t-export-format').value,
    from: numVal('#t-export-from'), to: numVal('#t-export-to'),
    path: $('#t-export-path').value.trim(),
    overwrite: $('#t-export-overwrite').checked,
    force: $('#t-export-force').checked,
  });
};

// 返工 / 去AI味 / 重开
$('#t-rework-plan').onclick = () => { const id = selectedID(); if (id) toolCall('返工预览', `/api/projects/${id}/rework`, { action: 'plan', start: numVal('#t-rw-start'), end: numVal('#t-rw-end') }); };
$('#t-rework-start').onclick = () => { const id = selectedID(); if (id) toolCall('开始返工', `/api/projects/${id}/rework`, { action: 'start', start: numVal('#t-rw-start'), end: numVal('#t-rw-end') }); };
$('#t-rework-status').onclick = () => { const id = selectedID(); if (id) toolCall('返工状态', `/api/projects/${id}/rework`, { action: 'status' }); };
$('#t-rework-stop').onclick = () => { const id = selectedID(); if (id) toolCall('停止返工', `/api/projects/${id}/rework`, { action: 'stop' }); };
$('#t-deai-plan').onclick = () => { const id = selectedID(); if (id) toolCall('AI 味扫描', `/api/projects/${id}/deai`, { action: 'plan', start: numVal('#t-deai-start'), end: numVal('#t-deai-end'), all: $('#t-deai-all').checked }); };
$('#t-deai-start-btn').onclick = () => { const id = selectedID(); if (id) toolCall('开始打磨', `/api/projects/${id}/deai`, { action: 'start', start: numVal('#t-deai-start'), end: numVal('#t-deai-end'), all: $('#t-deai-all').checked }); };
$('#t-deai-report').onclick = () => { const id = selectedID(); if (id) toolCall('AI 味对比', `/api/projects/${id}/deai`, { action: 'report', start: numVal('#t-deai-start'), end: numVal('#t-deai-end') }); };
$('#t-reopen').onclick = () => { const id = selectedID(); if (id) toolCall('重开', `/api/projects/${id}/reopen`, { direction: $('#t-reopen-dir').value.trim() }); };

// 规则 / 诊断
$('#t-rules-list').onclick = () => { const id = selectedID(); if (id) toolCall('规则列表', `/api/projects/${id}/rules`, { action: 'list' }); };
$('#t-rules-sweep').onclick = () => { const id = selectedID(); if (id) toolCall('全稿扫描', `/api/projects/${id}/rules`, { action: 'sweep' }); };
$('#t-rules-proposals').onclick = () => { const id = selectedID(); if (id) toolCall('待裁决候选', `/api/projects/${id}/rules`, { action: 'proposals' }); };
$('#t-rules-era').onclick = () => { const id = selectedID(); if (id) toolCall('静态候选', `/api/projects/${id}/rules`, { action: 'era', era: $('#t-era').value.trim() }); };
$('#t-rules-propose').onclick = () => { const id = selectedID(); if (id) toolCall('模型生成候选', `/api/projects/${id}/rules`, { action: 'propose', era: $('#t-era').value.trim() }); };
$('#t-rules-adopt').onclick = () => { const id = selectedID(); if (id) toolCall('采纳候选', `/api/projects/${id}/rules`, { action: 'adopt', word: $('#t-word').value.trim() }); };
$('#t-rules-reject').onclick = () => { const id = selectedID(); if (id) toolCall('否决候选', `/api/projects/${id}/rules`, { action: 'reject', word: $('#t-word').value.trim() }); };
$('#t-diag').onclick = async () => {
  const id = selectedID(); if (!id) return;
  showTool('正在生成诊断报告...');
  try {
    const r = await api(`/api/projects/${id}/diag`);
    showTool(r.data);
  } catch (e) { showTool('诊断失败：' + e.message); toast(e.message); }
};

// 导入 / 仿写 / 风格 / Fork
$('#t-import-go').onclick = () => {
  const id = selectedID(); if (!id) return;
  toolCall('导入外部小说', `/api/projects/${id}/import`, {
    path: $('#t-import-path').value.trim(),
    auto_confirm: $('#t-import-yes').checked,
    continue_after: $('#t-import-cont').checked,
  });
};
$('#t-sim-go').onclick = () => {
  const id = selectedID(); if (!id) return;
  toolCall('仿写/风格任务', `/api/projects/${id}/simulate`, {
    mode: $('#t-sim-mode').value, source: $('#t-sim-source').value.trim(),
  });
};
$('#t-fork-go').onclick = () => {
  const id = selectedID(); if (!id) return;
  toolCall('Fork 新版本', `/api/projects/${id}/fork`, {
    id: $('#t-fork-id').value.trim(),
    outline: $('#t-fork-outline').value.trim(),
  });
};

// 投稿审核
function compliancePayload(action) {
  return {
    action,
    platform: $('#t-comp-platform').value.trim(),
    reason: $('#t-comp-reason').value.trim(),
  };
}
$('#t-comp-check').onclick = () => {
  const id = selectedID(); if (id) toolCall('投稿合规自检', `/api/projects/${id}/compliance`, compliancePayload('check'));
};
$('#t-comp-recheck').onclick = () => {
  const id = selectedID(); if (!id) return;
  toolCall('投稿失败复检', `/api/projects/${id}/compliance`, compliancePayload('recheck'));
};
$('#t-comp-history').onclick = () => {
  const id = selectedID(); if (id) toolCall('失败记录', `/api/projects/${id}/compliance`, { action: 'history' });
};

// 阶段共创
let coHistory = [];
$('#t-co-pause').onclick = () => { const id = selectedID(); if (id) toolCall('进入共创', `/api/projects/${id}/cocreate`, { action: 'pause' }); };
$('#t-co-cancel').onclick = () => { const id = selectedID(); if (id) { coHistory = []; toolCall('退出共创', `/api/projects/${id}/cocreate`, { action: 'cancel' }); } };
$('#t-co-resume').onclick = () => { const id = selectedID(); if (id) toolCall('带草稿恢复', `/api/projects/${id}/cocreate`, { action: 'resume', draft: $('#t-co-text').value.trim() }); };
$('#t-co-chat').onclick = async () => {
  const id = selectedID(); if (!id) return;
  const text = $('#t-co-text').value.trim();
  if (!text) { toast('请填写讨论内容'); return; }
  showTool('共创助手思考中...');
  try {
    const r = await api(`/api/projects/${id}/cocreate`, { action: 'chat', history: coHistory, text });
    const d = r.data || {};
    coHistory.push({ role: 'user', content: text });
    if (d.raw || d.message) coHistory.push({ role: 'assistant', content: d.raw || d.message });
    showTool({ message: d.message, prompt: d.prompt, ready: d.ready, suggestions: d.suggestions });
  } catch (e) { showTool('共创失败：' + e.message); toast(e.message); }
};

// 模型 / Provider 配置
let modelData = null;
let editingProvider = null;

function fillTypeOptions(value) {
  const sel = $('#cfg-type');
  if (value && ![...sel.options].some(o => o.value === value)) {
    const o = el('option', null, value);
    o.value = value;
    sel.appendChild(o);
  }
  sel.value = value || '';
}

function renderPresets() {
  const sel = $('#cfg-preset');
  const prev = sel.value;
  sel.textContent = '';
  for (const p of modelData.presets || []) {
    const o = el('option', null, `${p.label}（${p.name}）`);
    o.value = p.name;
    sel.appendChild(o);
  }
  if (prev && [...sel.options].some(o => o.value === prev)) sel.value = prev;
}

function renderProviders() {
  const box = $('#cfg-provider-list');
  box.textContent = '';
  const list = modelData.providers || [];
  if (!list.length) {
    box.appendChild(el('div', 'hint', '还没有配置 Provider。'));
    return;
  }
  for (const p of list) {
    const item = el('div', 'provider-item' + (editingProvider === p.name ? ' sel' : ''));
    const head = el('div', 'pname');
    head.appendChild(el('span', null, p.name));
    if (p.name === modelData.default_provider) head.appendChild(el('span', 'badge', '默认'));
    head.appendChild(el('span', 'badge quiet', `${(p.models || []).length} 个模型`));
    if (p.type) head.appendChild(el('span', 'badge quiet', p.type));
    item.appendChild(head);
    const key = p.requires_api_key
      ? (p.has_api_key ? `Key ${p.api_key_hint || '已配置'}` : 'Key 未配置')
      : '免 Key';
    const addr = p.base_url || '默认地址';
    const names = (p.models || []).map(m => m.name).join(', ');
    item.appendChild(el('div', 'pmeta', `${key} · ${addr}` + (names ? ` · ${names}` : '')));
    item.onclick = () => editProvider(p.name);
    box.appendChild(item);
  }
}

function resetProviderForm() {
  editingProvider = null;
  $('#cfg-provider').readOnly = false;
  $('#cfg-provider').value = '';
  $('#cfg-provider').placeholder = 'provider key，如 openrouter / deepseek / 自定义名称';
  fillTypeOptions('');
  $('#cfg-base').value = '';
  $('#cfg-key').value = '';
  $('#cfg-key-action').value = 'replace';
  $('#cfg-models').value = '';
  $('#cfg-form-title').textContent = '新增 Provider：先选预设或直接填写';
  if (modelData) renderProviders();
}

function editProvider(name) {
  if (!modelData) return;
  const p = (modelData.providers || []).find(x => x.name === name);
  if (!p) { resetProviderForm(); return; }
  editingProvider = p.name;
  $('#cfg-provider').value = p.name;
  $('#cfg-provider').readOnly = true;
  fillTypeOptions(p.type || '');
  $('#cfg-base').value = p.base_url || '';
  $('#cfg-key').value = '';
  $('#cfg-key-action').value = p.has_api_key ? 'keep' : 'replace';
  const models = (p.models || []).map(m => {
    const row = { name: m.name };
    if (m.context_window) row.context_window = m.context_window;
    if (typeof m.json_schema === 'boolean') row.json_schema = m.json_schema;
    return row;
  });
  $('#cfg-models').value = JSON.stringify(models, null, 2);
  $('#cfg-form-title').textContent = `编辑 Provider：${p.name}`;
  renderProviders();
}

function applyPreset(name) {
  const preset = (modelData.presets || []).find(p => p.name === name);
  if (!preset) return;
  resetProviderForm();
  const existing = (modelData.providers || []).find(p => p.name === preset.name);
  if (existing && !preset.need_type) {
    editProvider(existing.name);
    return;
  }
  $('#cfg-provider').value = preset.need_type ? '' : preset.name;
  $('#cfg-provider').placeholder = preset.need_type ? '自定义 Provider 名称，如 my-proxy' : 'provider key';
  fillTypeOptions(preset.need_type ? 'openai' : '');
  $('#cfg-base').value = preset.base_url || '';
  $('#cfg-key-action').value = preset.api_key_optional ? 'keep' : 'replace';
  $('#cfg-models').value = '';
  $('#cfg-form-title').textContent = preset.need_type
    ? '新增 Custom Proxy：填写名称、协议、base_url 与模型'
    : `新增 Provider：${preset.label}${existing ? '（同名配置已存在，保存将覆盖）' : ''}`;
  if (preset.need_type) $('#cfg-provider').focus();
}

function syncRoleHint() {
  if (!modelData) return;
  const role = (modelData.roles || []).find(r => r.role === $('#m-role').value);
  const hint = $('#m-current');
  if (!role) { hint.textContent = ''; return; }
  const prov = $('#m-provider').value;
  const model = $('#m-model').value;
  const same = prov === role.provider && model === role.model;
  hint.textContent = `当前生效：${role.provider}/${role.model}` +
    (role.inherited_from ? `（继承自 ${role.inherited_from}）` : '（显式配置）') +
    (same ? '' : `；已选择 ${prov}/${model}，点「切换模型」后生效`);
}

function syncModelsForProvider(wantModel) {
  if (!modelData) return;
  const prov = (modelData.providers || []).find(p => p.name === $('#m-provider').value);
  const sel = $('#m-model');
  sel.textContent = '';
  const names = ((prov && prov.models) || []).map(m => m.name);
  if (wantModel && !names.includes(wantModel)) names.unshift(wantModel);
  for (const name of names) {
    const o = el('option', null, name);
    o.value = name;
    sel.appendChild(o);
  }
  if (wantModel && names.includes(wantModel)) sel.value = wantModel;
  else if (names.length) sel.value = names[0];
  syncRoleHint();
}

function syncModelSelectors() {
  if (!modelData) return;
  const roleSel = $('#m-role');
  const provSel = $('#m-provider');
  const prevRole = roleSel.value;
  roleSel.textContent = '';
  for (const r of modelData.roles || []) {
    const o = el('option', null, `${r.role} · ${r.provider}/${r.model}${r.inherited_from ? '（继承 ' + r.inherited_from + '）' : ''}`);
    o.value = r.role;
    roleSel.appendChild(o);
  }
  if (prevRole && [...roleSel.options].some(o => o.value === prevRole)) roleSel.value = prevRole;
  else if ((modelData.roles || []).some(r => r.role === 'default')) roleSel.value = 'default';
  else if ((modelData.roles || []).length) roleSel.value = modelData.roles[0].role;

  const selectedRole = (modelData.roles || []).find(r => r.role === roleSel.value) || null;
  provSel.textContent = '';
  for (const p of modelData.providers || []) {
    const o = el('option', null, p.name);
    o.value = p.name;
    provSel.appendChild(o);
  }
  let wantProv = selectedRole ? selectedRole.provider : modelData.default_provider;
  if (!wantProv || ![...provSel.options].some(o => o.value === wantProv)) wantProv = modelData.default_provider;
  if (!wantProv || ![...provSel.options].some(o => o.value === wantProv)) {
    wantProv = provSel.options[0] ? provSel.options[0].value : '';
  }
  provSel.value = wantProv;
  syncModelsForProvider(selectedRole ? selectedRole.model : '');
  $('#m-thinking').value = selectedRole ? (selectedRole.thinking || '') : '';
}

async function loadModels() {
  const id = state.selected;
  if (!id) { $('#model-result').textContent = '先选择一个项目'; return; }
  try {
    const r = await api(`/api/projects/${id}/models`);
    modelData = r.data;
    renderPresets();
    if (editingProvider && !(modelData.providers || []).some(p => p.name === editingProvider)) {
      editingProvider = null;
    }
    renderProviders();
    syncModelSelectors();
    $('#model-result').textContent = JSON.stringify(modelData, null, 2);
  } catch (e) { $('#model-result').textContent = '加载模型配置失败：' + e.message; }
}

$('#m-role').onchange = () => {
  if (!modelData) return;
  const role = (modelData.roles || []).find(r => r.role === $('#m-role').value);
  if (!role) return;
  const provSel = $('#m-provider');
  if ([...provSel.options].some(o => o.value === role.provider)) provSel.value = role.provider;
  syncModelsForProvider(role.model);
  $('#m-thinking').value = role.thinking || '';
};
$('#m-provider').onchange = () => syncModelsForProvider('');
$('#m-model').onchange = () => syncRoleHint();
$('#m-refresh').onclick = () => loadModels();
$('#m-switch').onclick = async () => {
  const id = selectedID(); if (!id) return;
  const provider = $('#m-provider').value;
  const model = $('#m-model').value;
  if (!provider || !model) { toast('没有可用模型，请先在下方配置 Provider'); return; }
  const role = $('#m-role').value || 'default';
  try {
    await api(`/api/projects/${id}/model`, { role, provider, model });
    toast(`模型已切换：${role} → ${provider}/${model}`);
    await loadModels();
  } catch (e) { toast(e.message); }
};
$('#m-thinking-btn').onclick = async () => {
  const id = selectedID(); if (!id) return;
  const role = $('#m-role').value || 'default';
  const thinking = $('#m-thinking').value.trim();
  try {
    await api(`/api/projects/${id}/model`, { role, thinking });
    toast(`推理强度已设置：${role} → ${thinking || '默认'}`);
    await loadModels();
  } catch (e) { toast(e.message); }
};

function parseModelsJSON() {
  const raw = $('#cfg-models').value.trim();
  if (!raw) throw new Error('请至少配置一个模型（models JSON）');
  let models;
  try { models = JSON.parse(raw); } catch (_) { throw new Error('models JSON 格式错误'); }
  if (!Array.isArray(models) || models.length === 0) throw new Error('models 必须是非空 JSON 数组');
  return models;
}

function buildProviderPayload(test) {
  const provider = $('#cfg-provider').value.trim();
  if (!provider) throw new Error('请填写 provider key');
  const models = parseModelsJSON();
  const apiKey = $('#cfg-key').value.trim();
  let action = $('#cfg-key-action').value;
  if (apiKey && action === 'keep') action = 'replace';
  const payload = {
    provider,
    type: $('#cfg-type').value.trim(),
    base_url: $('#cfg-base').value.trim(),
    api_key: apiKey,
    api_key_action: action,
    models,
  };
  if (test) {
    const first = models[0] && models[0].name;
    if (!first) throw new Error('models 第一项缺少 name');
    payload.test_model = first;
    payload.test_only = true;
  }
  return payload;
}

$('#cfg-save').onclick = async () => {
  const id = selectedID(); if (!id) return;
  let payload;
  try { payload = buildProviderPayload(false); } catch (e) { toast(e.message); return; }
  try {
    await api(`/api/projects/${id}/configure-model`, payload);
    toast(`Provider 已保存：${payload.provider}`);
    await loadModels();
    editProvider(payload.provider);
  } catch (e) { toast(e.message); }
};
$('#cfg-test').onclick = async () => {
  const id = selectedID(); if (!id) return;
  let payload;
  try { payload = buildProviderPayload(true); } catch (e) { toast(e.message); return; }
  const btn = $('#cfg-test');
  btn.disabled = true; btn.textContent = '测试中…';
  try {
    const r = await api(`/api/projects/${id}/configure-model`, payload);
    const model = (r.data && r.data.model) || payload.test_model;
    toast(`连接成功：${payload.provider}/${model}`);
  } catch (e) { toast('连接失败：' + e.message); }
  finally { btn.disabled = false; btn.textContent = '测试连接'; }
};
$('#cfg-reset').onclick = resetProviderForm;
$('#cfg-preset-add').onclick = () => applyPreset($('#cfg-preset').value);
$('#cfg-preset').onchange = () => applyPreset($('#cfg-preset').value);
$('#cfg-key').oninput = () => {
  if ($('#cfg-key').value.trim()) {
    $('#cfg-key-action').value = 'replace';
  } else if (editingProvider) {
    const p = (modelData.providers || []).find(x => x.name === editingProvider);
    if (p && p.has_api_key) $('#cfg-key-action').value = 'keep';
  }
};

// token 初始化：URL/localStorage -> 输入框
(function initToken() {
  const tok = authToken();
  $('#token').value = tok;
  $('#token').onchange = () => {
    localStorage.setItem('ainovel_token', $('#token').value.trim());
    toast('token 已更新，正在重连事件流');
    connectGlobal();
    if (state.selected) select(state.selected);
  };
})();

(async function init() {
  try {
    const list = await api('/api/projects');
    for (const p of list) state.projects.set(p.id, p);
    renderList();
    if (list.length) select(list[0].id);
  } catch (e) { toast(e.message); }
  connectGlobal();
  // 真正的轮询：locked 的项目从不被打开，publishState 不会为它触发，
  // 光靠 SSE 永远等不到"占用解除"这个变化（页面会一直灰着并说谎）。
  setInterval(refreshProjects, 5000);
})();
