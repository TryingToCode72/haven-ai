// Haven web UI: chat, sidebar, composer and streaming.
import { $, $$, api, esc, icon, toast, fmtBytes, fmtDuration, groupLabel, initTooltips, showMenu, closeMenu,
  confirmDialog, promptDialog, copyText, anyDialogOpen, closeTopDialog, token } from './util.js';
import { renderMarkdown } from './md.js';
import { openSettings, openModels, openSearch, openShortcuts, renderOnboarding, modelMeter } from './panels.js';
import { openImport, importBusy } from './importer.js';
import { STYLES, styleOf, canSpeak, speak, speakingNow, stopSpeaking, previewable, openPreview, printChat } from './extras.js';

export const S = {
  settings: null, engine: { state: 'off' }, models: [], system: {}, version: '',
  chats: [], chatId: null, chat: null,
  streams: {},            // chatId -> live generation
  att: [],                // attachments waiting in the composer
  uploading: 0,
  think: false,
  editing: null,          // message id being edited
  narrow: false,
  draft: '',
  temp: false,            // the next new chat is temporary
  import: null,           // a model file import in progress
};
window.__haven = S; // handy for debugging

// ---------- state & polling ----------
export async function refreshState() {
  try {
    const st = await api('state');
    const prevEngine = S.engine.state;
    Object.assign(S, { settings: st.settings, engine: st.engine, models: st.models, system: st.system, version: st.version, import: st.import || null });
    applyTheme();
    if (S.view === 'onboarding' || needsOnboarding()) renderOnboardingIfNeeded();
    else { renderModelCard(); renderTopbar(); if (prevEngine !== S.engine.state) renderBanner(); }
    window.dispatchEvent(new CustomEvent('haven:state'));
  } catch (e) { /* server restarting: try again on next tick */ }
}
function pollLoop() {
  const busy = importBusy() || S.engine.state === 'loading' || S.engine.state === 'extracting' || S.models.some(m => m.download && ['downloading', 'verifying', 'queued'].includes(m.download.phase));
  setTimeout(async () => { await refreshState(); pollLoop(); }, busy ? 700 : 3000);
}

export const currentModel = () => S.models.find(m => m.id === S.settings?.modelId);
export const installedModels = () => S.models.filter(m => m.installed);
export function needsOnboarding() { return !S.settings?.onboarded && installedModels().length === 0; }

export async function saveSettings(patch) {
  S.settings = await api('settings', { method: 'PUT', body: patch });
  applyTheme();
  return S.settings;
}

// ---------- theme ----------
const mq = matchMedia('(prefers-color-scheme: dark)');
let lastDark = null;
export function applyTheme() {
  const st = S.settings || {};
  const dark = st.theme === 'dark' || (st.theme !== 'light' && mq.matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
  document.documentElement.style.setProperty('--fs', st.fontScale || 1);
  document.documentElement.classList.toggle('reduce-motion', !!st.reduceMotion);
  try { localStorage.setItem('haven-theme', dark ? 'dark' : 'light'); } catch { }
  if (dark !== lastDark) { lastDark = dark; api('theme', { method: 'POST', body: { dark } }).catch(() => { }); }
}
mq.addEventListener('change', applyTheme);

// ---------- layout ----------
const app = $('#app');
export function renderApp() {
  if (needsOnboarding()) { S.view = 'onboarding'; renderOnboarding(app); return; }
  S.view = 'chat';
  app.className = S.settings.sidebarClosed ? 'app-closed' : '';
  app.innerHTML = `
    <aside class="sidebar" aria-label="Chats">
      <div class="side-top">
        <div class="brand"><img src="mark.svg" alt="">Haven</div>
        <button class="icon-btn" data-act="toggle-side" data-tip="Close sidebar" data-key="Ctrl+B" aria-label="Close sidebar">${icon('sidebar')}</button>
      </div>
      <div class="side-actions">
        <button class="side-item new" data-act="new-chat">${icon('edit')}<span class="grow">New chat</span><kbd>Ctrl+N</kbd></button>
        <button class="side-item" data-act="search">${icon('search')}<span class="grow">Search chats</span><kbd>Ctrl+K</kbd></button>
      </div>
      <nav class="chat-list" aria-label="Chat history"></nav>
      <div class="side-foot">
        <div class="model-slot"></div>
        <div class="foot-row">
          <button class="who" data-act="settings" data-section="personal" aria-label="Your profile and settings"></button>
          <button class="icon-btn" data-act="settings" data-tip="Settings" data-key="Ctrl+," aria-label="Settings">${icon('settings')}</button>
        </div>
      </div>
    </aside>
    <div class="side-scrim" data-act="toggle-side" hidden></div>
    <main class="main">
      <header class="topbar"></header>
      <div class="banner-slot"></div>
      <div class="content"></div>
    </main>`;
  renderSidebar();
  renderModelCard();
  renderTopbar();
  renderBanner();
  renderContent();
  updateSideScrim();
}

function updateSideScrim() {
  const sc = $('.side-scrim');
  if (sc) sc.hidden = !(S.narrow && !S.settings.sidebarClosed);
}

export function toggleSidebar(force) {
  const closed = force !== undefined ? !force : !S.settings.sidebarClosed;
  S.settings.sidebarClosed = closed;
  app.classList.toggle('app-closed', closed);
  updateSideScrim();
  renderTopbar();
  if (!S.narrow) saveSettings({ sidebarClosed: closed }).catch(() => { });
}

// ---------- sidebar ----------
export async function loadChats() {
  S.chats = await api('chats');
  renderSidebar();
}

export function renderSidebar() {
  const list = $('.chat-list');
  if (!list) return;
  const who = $('.foot-row .who');
  if (who) {
    const name = S.settings.name?.trim();
    who.innerHTML = `<span class="avatar">${esc((name || 'You').slice(0, 1).toUpperCase())}</span><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(name || 'Your profile')}</span>`;
  }
  if (!S.chats.length) {
    list.innerHTML = `<div class="side-empty">Your chats will appear here. They're saved on this PC only.</div>`;
    return;
  }
  const pinned = S.chats.filter(c => c.pinned);
  const rest = S.chats.filter(c => !c.pinned);
  let html = '';
  const row = c => `
    <div class="chat-row${c.id === S.chatId ? ' active' : ''}" data-id="${c.id}" role="link" tabindex="0" aria-current="${c.id === S.chatId}">
      ${S.streams[c.id] ? '<span class="live" title="Answering"></span>' : ''}
      <span class="t">${esc(c.title || 'New chat')}</span>
      <button class="icon-btn sm row-menu" data-act="chat-menu" aria-label="Options for ${esc(c.title)}" aria-haspopup="menu">${icon('more', 16)}</button>
    </div>`;
  if (pinned.length) html += `<div class="group-label">Pinned</div>` + pinned.map(row).join('');
  let last = '';
  for (const c of rest) {
    const g = groupLabel(c.updated);
    if (g !== last) { html += `<div class="group-label">${esc(g)}</div>`; last = g; }
    html += row(c);
  }
  list.innerHTML = html;
}

export function renderModelCard() {
  const slot = $('.model-slot');
  if (!slot) return;
  const m = currentModel(), e = S.engine;
  const dl = S.models.find(x => x.download && ['downloading', 'verifying', 'queued'].includes(x.download.phase));
  let dot = 'off', sub = 'Not loaded', bar = '';
  if (dl) {
    const p = dl.download.total ? dl.download.done / dl.download.total : 0;
    dot = 'loading'; sub = `Downloading ${dl.name} · ${Math.floor(p * 100)}%`;
    bar = `<div class="mini-bar"><i style="width:${(p * 100).toFixed(1)}%"></i></div>`;
  } else if (!m || !m.installed) { dot = 'error'; sub = 'No model downloaded'; }
  else if (e.state === 'ready' && e.modelId === m.id) { dot = 'ready'; sub = `Ready${e.rssBytes ? ' · ' + fmtBytes(e.rssBytes) + ' in use' : ''}`; }
  else if (e.state === 'loading' || e.state === 'extracting') {
    dot = 'loading';
    const el = (Date.now() - e.since) / 1000, p = Math.min(.95, el / Math.max(3, e.expectSecs));
    sub = e.state === 'extracting' ? 'Preparing the engine…' : 'Loading into memory…';
    bar = `<div class="mini-bar"><i style="width:${(p * 100).toFixed(0)}%"></i></div>`;
  } else if (e.state === 'error') { dot = 'error'; sub = 'Engine stopped · click for help'; }
  else if (m) { sub = 'Loads when you send a message'; }
  slot.innerHTML = `<button class="model-card" data-act="models" aria-label="Models: ${esc(m?.name || 'none')}, ${esc(sub)}">
      <span class="chip-ico">${icon('cpu', 17)}</span>
      <span class="meta"><span class="name">${esc(m?.name || 'Choose a model')}</span>
      <span class="sub"><span class="dot ${dot}"></span><span style="overflow:hidden;text-overflow:ellipsis">${esc(sub)}</span></span>${bar}</span>
    </button>`;
}

// ---------- top bar ----------
export function renderTopbar() {
  const bar = $('.topbar');
  if (!bar) return;
  const m = currentModel();
  const closed = S.settings.sidebarClosed;
  const title = S.chat?.messages?.length ? S.chat.title : '';
  const temp = S.chat ? S.chat.temp : S.temp;
  bar.innerHTML = `
    ${closed ? `<button class="icon-btn" data-act="toggle-side" data-tip="Open sidebar" data-key="Ctrl+B" aria-label="Open sidebar">${icon('sidebar')}</button>
      <button class="icon-btn" data-act="new-chat" data-tip="New chat" data-key="Ctrl+N" aria-label="New chat">${icon('edit')}</button>` : ''}
    <div class="title-wrap">
      <button class="model-picker" data-act="model-picker" aria-haspopup="menu" aria-label="Model: ${esc(m?.name || 'none')}">
        <span>${esc(m?.name || 'Choose a model')}</span>${icon('chevronDown', 16)}</button>
      ${temp ? `<span class="temp-badge">${icon('ghost', 14)}Temporary</span>` : title ? `<button class="chat-title" data-act="rename" data-tip="Rename">${esc(title)}</button>` : ''}
    </div>
    ${!title ? `<button class="icon-btn temp-toggle" data-act="temp" aria-pressed="${!!temp}" data-tip="${temp ? 'Turn off temporary chat' : 'Temporary chat: not saved to your history'}" aria-label="Temporary chat">${icon('ghost')}</button>` : ''}
    ${title && temp ? `<button class="icon-btn" data-act="print" data-tip="Print or save as PDF" data-key="Ctrl+P" aria-label="Print or save as PDF">${icon('printer')}</button>` : ''}
    ${title && !temp ? `<button class="icon-btn" data-act="export" data-tip="Export as Markdown" aria-label="Export chat">${icon('share')}</button>
      <button class="icon-btn" data-act="top-menu" data-tip="More" aria-label="More options" aria-haspopup="menu">${icon('more')}</button>` : ''}`;
}

function modelPicker(anchor) {
  const items = [{ header: true, label: 'Model' }];
  for (const m of S.models) {
    const on = m.id === S.settings.modelId;
    const status = m.installed ? '' : (m.download ? `<span class="badge warm">${m.download.phase === 'paused' ? 'Paused' : 'Downloading'}</span>` : `<span class="badge plain">${fmtBytes(m.downloadBytes)}</span>`);
    items.push({
      html: `<span class="tick">${on ? icon('check', 18) : ''}</span><span style="flex:1;min-width:0"><span class="nm">${esc(m.name)} ${m.badge ? `<span class="badge">${esc(m.badge)}</span>` : ''} ${status}</span><span class="ds">${esc(m.tagline)}</span></span>`,
      cls: 'model-opt' + (m.installed ? '' : ' disabled'),
      act: () => m.installed ? useModel(m.id) : openModels(m.id),
    });
  }
  items.push({ sep: true }, { label: 'Manage models…', icon: 'box', act: () => openModels() });
  showMenu(anchor, items, { cls: 'model-menu' });
}

export async function useModel(id) {
  if (id === S.settings.modelId) return;
  try {
    await api(`models/${encodeURIComponent(id)}/use`, { method: 'POST' });
    S.settings.modelId = id;
    const m = currentModel();
    toast(`Switched to ${m?.name}`);
    if (m && !m.think) S.think = false;
    await refreshState();
    renderComposerRow();
  } catch (e) { toast(e.message, 'alert'); }
}

// ---------- banner ----------
export function renderBanner() {
  const slot = $('.banner-slot');
  if (!slot) return;
  const e = S.engine, m = currentModel();
  let html = '';
  if (e.state === 'error') {
    html = `<div class="banner" role="alert">${icon('alert', 18)}<span class="grow">${esc(e.error || 'The AI engine stopped.')}</span>
      <button class="btn btn-sm btn-outline" data-act="restart-engine">${icon('rotate', 14)}Try again</button></div>`;
  } else if (!installedModels().length) {
    html = `<div class="banner warn">${icon('download', 18)}<span class="grow">No model is downloaded yet. Haven needs one to answer.</span>
      <button class="btn btn-sm btn-outline" data-act="models">Get a model</button></div>`;
  } else if (m && !m.installed) {
    html = `<div class="banner warn">${icon('alert', 18)}<span class="grow">${esc(m.name)} isn't downloaded. Pick another model or download it.</span>
      <button class="btn btn-sm btn-outline" data-act="models">Models</button></div>`;
  }
  slot.innerHTML = html ? `<div style="padding:0 24px">${html}</div>` : '';
}

// ---------- content: hero or thread ----------
const SUGGESTIONS = [
  { icon: 'bookOpen', label: 'Explain something', text: 'Explain how compound interest works, with a simple example.' },
  { icon: 'mail', label: 'Write an email', text: 'Write a short, friendly email to a customer letting them know their order is ready for pickup.' },
  { icon: 'fileUp', label: 'Summarise a file', text: 'Summarise the attached document in five bullet points.', attach: true },
  { icon: 'code', label: 'Help with code', text: 'Write a Python function that removes duplicate lines from a text file, keeping the order.' },
];

function greeting() {
  const h = new Date().getHours();
  const part = h < 5 ? 'Good evening' : h < 12 ? 'Good morning' : h < 18 ? 'Good afternoon' : 'Good evening';
  const n = S.settings.name?.trim().split(/\s+/)[0];
  return n ? `${part}, ${n}` : part;
}

export function renderContent() {
  const c = $('.content');
  if (!c) return;
  const empty = !S.chat || !S.chat.messages.length;
  const streaming = S.chatId && S.streams[S.chatId];
  $('.main')?.classList.toggle('home', empty && !streaming);
  $('.main')?.classList.toggle('is-temp', !!(S.chat ? S.chat.temp : S.temp));
  if (empty && !streaming) {
    c.style.cssText = 'flex:1;display:flex;flex-direction:column;min-height:0';
    c.innerHTML = `<div class="hero${S.temp ? ' temp' : ''}">
        <img class="mark-lg" src="mark.svg" alt="">
        ${S.temp ? `<h1>Temporary chat</h1>
        <p class="sub">${icon('ghost', 16)}Not saved to your history. Haven forgets it when you leave.</p>` : `<h1>${esc(greeting())}</h1>
        <p class="sub">What can I help you with?</p>`}
        ${composerHTML()}
        <div class="suggests">${SUGGESTIONS.map((s, i) => `<button class="suggest" data-act="suggest" data-i="${i}">${icon(s.icon, 16)}${esc(s.label)}</button>`).join('')}</div>
        <div class="privacy-note">${icon('lock', 14)}Private: everything stays on this PC, even without internet.</div>
      </div>`;
  } else {
    c.style.cssText = 'flex:1;display:flex;flex-direction:column;min-height:0';
    c.innerHTML = `<div class="scroller"><div class="thread" role="log" aria-live="off"></div></div>${composerHTML(true)}`;
    renderThread();
    const sc = $('.scroller');
    sc.addEventListener('scroll', onScroll, { passive: true });
    requestAnimationFrame(() => { sc.scrollTop = sc.scrollHeight; });
  }
  wireComposer();
}

function composerHTML(withHint) {
  return `<div class="composer-wrap">
    ${withHint ? `<button class="jump-btn" data-act="jump" aria-label="Jump to latest">${icon('arrowDown', 18)}</button>` : ''}
    <div class="composer">
      <div class="att-row" ${S.att.length ? '' : 'hidden'}></div>
      <label class="sr" for="prompt">Message Haven</label>
      <textarea id="prompt" rows="1" placeholder="Message Haven" spellcheck="true"></textarea>
      <div class="row"></div>
    </div>
    ${withHint ? `<div class="composer-hint">Haven runs on this PC and can make mistakes. Check important information.</div>` : ''}
    <input type="file" id="file-in" multiple hidden>
  </div>`;
}

function wireComposer() {
  const ta = $('#prompt');
  if (!ta) return;
  ta.value = S.draft;
  autosize(ta);
  ta.addEventListener('input', () => { S.draft = ta.value; autosize(ta); renderComposerRow(); });
  ta.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && (S.settings.enterToSend || e.ctrlKey)) { e.preventDefault(); send(); }
    if (e.key === 'ArrowUp' && !ta.value && S.chat?.messages?.length) {
      const lastUser = [...S.chat.messages].reverse().find(m => m.role === 'user');
      if (lastUser && !S.streams[S.chatId]) { e.preventDefault(); startEdit(lastUser.id); }
    }
  });
  ta.addEventListener('paste', e => {
    const files = [...(e.clipboardData?.files || [])];
    if (files.length) { e.preventDefault(); files.forEach(upload); }
  });
  $('#file-in').addEventListener('change', e => { [...e.target.files].forEach(upload); e.target.value = ''; });
  renderAttachments();
  renderComposerRow();
  if (!anyDialogOpen()) ta.focus({ preventScroll: true });
}

function autosize(ta) {
  ta.style.height = 'auto';
  ta.style.height = Math.min(ta.scrollHeight, innerHeight * .4) + 'px';
}

export function renderComposerRow() {
  const row = $('.composer .row');
  if (!row) return;
  const m = currentModel();
  const live = S.chatId && S.streams[S.chatId];
  const canSend = (S.draft.trim() || S.att.length) && !S.uploading && m?.installed;
  row.innerHTML = `
    <button class="round-btn" data-act="attach" data-tip="Attach files or pictures" aria-label="Attach files">${icon('plus', 18)}</button>
    ${m?.think ? `<button class="pill" data-act="think" aria-pressed="${S.think}" data-tip="Think step by step before answering. Better for maths, logic and code, but slower.">${icon('bulb', 16)}Think</button>` : ''}
    <button class="pill" data-act="style" aria-haspopup="menu" aria-pressed="${!!S.settings.style}" data-tip="Answer style">${icon(styleOf(S.settings.style).icon, 16)}${S.settings.style ? esc(styleOf(S.settings.style).label) : 'Style'}</button>
    <span class="grow"></span>
    ${live ? `<button class="send-btn stop" data-act="stop" data-tip="Stop" data-key="Esc" aria-label="Stop answering">${icon('stop', 14)}</button>`
      : `<button class="send-btn" data-act="send" ${canSend ? '' : 'disabled'} aria-label="Send message" data-tip="Send" data-key="Enter">${icon('arrowUp', 18)}</button>`}`;
}

// ---------- attachments ----------
const KIND = n => {
  const e = (n.split('.').pop() || '').toLowerCase();
  if (e === 'pdf') return ['pdf', 'PDF'];
  if (['doc', 'docx', 'rtf', 'odt'].includes(e)) return ['doc', 'Document'];
  if (['xlsx', 'csv', 'tsv'].includes(e)) return ['sheet', 'Spreadsheet'];
  if (['pptx'].includes(e)) return ['doc', 'Slides'];
  if (['txt', 'md'].includes(e)) return ['', 'Text'];
  return ['code', e.toUpperCase() || 'File'];
};

export function attHTML(a, chatId, removable) {
  if (a.kind === 'image' && a.id && !a.uploading) {
    const src = `/api/attachments/${chatId || 'pending'}/${a.id}?token=${token}`;
    return `<div class="att img-only" title="${esc(a.name)}"><div class="kind"><img src="${src}" alt="${esc(a.name)}"></div>
      ${removable ? `<button class="rm" data-act="rm-att" data-id="${a.id}" aria-label="Remove ${esc(a.name)}">${icon('x', 13)}</button>` : ''}</div>`;
  }
  const [k, label] = KIND(a.name);
  return `<div class="att${a.uploading ? ' uploading' : ''}" title="${esc(a.name)}">
      <div class="kind ${k}">${a.uploading ? '<span class="spinner"></span>' : icon(a.kind === 'image' ? 'image' : 'file', 18)}</div>
      <div class="info"><div class="nm">${esc(a.name)}</div><div class="sz">${a.uploading ? 'Reading…' : esc(label) + (a.chars ? ` · ${(a.chars / 1000).toFixed(a.chars < 10000 ? 1 : 0)}k chars` : '')}${a.note ? ' · ' + esc(a.note) : ''}</div></div>
      ${removable && !a.uploading ? `<button class="rm" data-act="rm-att" data-id="${a.id}" aria-label="Remove ${esc(a.name)}">${icon('x', 13)}</button>` : ''}
    </div>`;
}

function renderAttachments() {
  const row = $('.att-row');
  if (!row) return;
  row.hidden = !S.att.length;
  row.innerHTML = S.att.map(a => attHTML(a, null, true)).join('');
}

export async function upload(file) {
  const tmp = { id: 'u' + Math.random().toString(36).slice(2), name: file.name, kind: file.type.startsWith('image/') ? 'image' : 'text', uploading: true };
  S.att.push(tmp); S.uploading++;
  renderAttachments(); renderComposerRow();
  try {
    const fd = new FormData();
    fd.append('file', file, file.name || 'pasted.png');
    const a = await api('attachments', { method: 'POST', body: fd });
    const i = S.att.indexOf(tmp);
    if (i >= 0) S.att[i] = a;
    const m = currentModel();
    if (a.kind === 'image' && m && !m.vision?.name) toast(`${m.name} can't see pictures. Switch to another model to use them.`, 'info');
    else if (a.kind === 'image' && m && !m.visionReady) toast(`Picture reading isn't downloaded for ${m.name}. Get it in Models.`, 'info');
  } catch (e) {
    S.att = S.att.filter(x => x !== tmp);
    toast(e.message, 'alert');
  } finally {
    S.uploading--;
    renderAttachments(); renderComposerRow();
  }
}

// ---------- thread ----------
function userMsgHTML(m) {
  const key = msgKey(m);
  const atts = (m.attachments || []).length ? `<div class="atts">${m.attachments.map(a => attHTML(a, S.chatId)).join('')}</div>` : '';
  if (S.editing === m.id) {
    return `<div class="msg user" data-id="${m.id}" data-key="${key}">${atts}<div class="edit-box"><textarea aria-label="Edit message">${esc(m.content)}</textarea>
      <div class="row"><button class="btn btn-ghost btn-sm" data-act="edit-cancel">Cancel</button><button class="btn btn-primary btn-sm" data-act="edit-save">Send</button></div></div></div>`;
  }
  const busy = !!S.streams[S.chatId];
  return `<div class="msg user" data-id="${m.id}" data-key="${key}">${atts}
    ${m.content ? `<div class="bubble" dir="auto">${esc(m.content)}</div>` : ''}
    <div class="tools">
      <button class="icon-btn sm" data-act="copy-msg" data-tip="Copy" aria-label="Copy message">${icon('copy', 15)}</button>
      ${busy ? '' : `<button class="icon-btn sm" data-act="edit" data-tip="Edit" aria-label="Edit message">${icon('pencil', 15)}</button>`}
      <button class="icon-btn sm" data-act="remember" data-tip="Save to memory" aria-label="Save to memory">${icon('memory', 15)}</button>
    </div></div>`;
}

// msgKey changes whenever a message's HTML would change, so the thread can be patched in place.
function msgKey(m, isLast) {
  if (m.role === 'user') return `${m.id}|u|${S.editing === m.id ? 'e' : ''}|${S.streams[S.chatId] ? 'b' : ''}`;
  return `${m.id}|a|${isLast ? 'l' : ''}|${m.cur || 0}|${(m.versions || []).length}|${canSpeak() ? 's' : ''}|${m.error || ''}`.slice(0, 200);
}

function thinkHTML(m, live) {
  if (!m.reasoning && !live) return '';
  const secs = m.stats?.thinkMs ? Math.max(1, Math.round(m.stats.thinkMs / 1000)) : 0;
  const label = live ? '<span class="shimmer">Thinking…</span>' : `Thought for ${secs ? fmtDuration(secs) : 'a moment'}`;
  return `<div class="think${live ? ' live' : ''}"><button class="think-head" data-act="toggle-think" aria-expanded="false">${icon('chevronRight', 15, 'chev')}${icon('bulb', 15)}<span>${label}</span></button>
    <div class="think-body">${esc(m.reasoning || '')}</div></div>`;
}

function aiMsgHTML(m, isLast) {
  const st = m.stats || {};
  const stats = st.tokens ? `${st.tps ? st.tps.toFixed(1) + ' tokens/s · ' : ''}${st.tokens} tokens${st.model ? ' · ' + esc(st.model) : ''}` : (st.model ? esc(st.model) : '');
  const note = m.error && m.content && isLast && /length limit/.test(m.error) ? `<div class="msg-note info">${icon('info', 16)}<span style="flex:1">The answer reached its length limit.</span><button class="btn btn-sm btn-outline" data-act="continue">Continue</button></div>`
    : m.error ? `<div class="msg-note error" role="alert">${icon('alert', 16)}<span>${esc(m.error)}</span></div>`
    : m.stopped ? `<div class="msg-note info">${icon('stop', 14)}<span>Stopped.</span></div>` : '';
  const nv = (m.versions || []).length, cur = (m.cur || 0) + 1;
  const pager = nv > 1 ? `<span class="pager" role="group" aria-label="Answer versions">
      <button class="icon-btn sm" data-act="ver" data-to="${cur - 2}" ${cur <= 1 ? 'disabled' : ''} aria-label="Previous version">${icon('chevronLeft', 15)}</button>
      <span class="pg-n">${cur} / ${nv}</span>
      <button class="icon-btn sm" data-act="ver" data-to="${cur}" ${cur >= nv ? 'disabled' : ''} aria-label="Next version">${icon('chevronRight', 15)}</button></span>` : '';
  const speakingThis = speakingNow() === m.id;
  return `<div class="msg ai${isLast ? ' last' : ''}" data-id="${m.id}" data-key="${msgKey(m, isLast)}">
    <div class="ai-mark"><img src="mark.svg" alt=""><span class="glow"></span></div>
    <div class="ai-body">${thinkHTML(m)}<div class="md">${renderMarkdown(m.content)}</div>${note}
      <div class="msg-actions">
        ${pager}
        ${m.content ? `<button class="icon-btn sm" data-act="copy-msg" data-tip="Copy" aria-label="Copy answer">${icon('copy', 15)}</button>` : ''}
        ${m.content && canSpeak() ? `<button class="icon-btn sm speak-btn${speakingThis ? ' on' : ''}" data-act="speak" data-tip="${speakingThis ? 'Stop reading' : 'Read aloud'}" aria-pressed="${speakingThis}" aria-label="Read aloud">${icon(speakingThis ? 'stop' : 'volume', 15)}</button>` : ''}
        ${isLast ? `<button class="icon-btn sm" data-act="regen" data-tip="Try again${nv ? ' (keeps this version)' : ''}" aria-label="Regenerate answer">${icon('refresh', 15)}</button>` : ''}
        ${m.content && !S.chat?.temp ? `<button class="icon-btn sm" data-act="branch" data-tip="Branch into a new chat from here" aria-label="Branch into a new chat">${icon('branch', 15)}</button>` : ''}
        ${stats ? `<span class="stats">${stats}</span>` : ''}
      </div></div></div>`;
}

function liveHTML(s) {
  return `<div class="msg ai live" data-id="${s.asst.id}" data-key="live" id="live">
    <div class="ai-mark"><img src="mark.svg" alt=""><span class="glow"></span></div>
    <div class="ai-body"><div class="live-think"></div><div class="status-line"></div><div class="md"></div></div></div>`;
}

// threadItems lists what the thread should show, each with a key and a way to draw it.
function threadItems() {
  const msgs = S.chat.messages;
  const s = S.streams[S.chatId];
  let lastAi = -1;
  msgs.forEach((m, i) => { if (m.role === 'assistant') lastAi = i; });
  const items = msgs.map((m, i) => {
    const last = i === lastAi && i === msgs.length - 1 && !s;
    return m.role === 'user' ? { id: m.id, key: msgKey(m), html: () => userMsgHTML(m) } : { id: m.id, key: msgKey(m, last), html: () => aiMsgHTML(m, last) };
  });
  if (s) {
    if (!msgs.find(m => m.id === s.user.id)) items.push({ id: s.user.id, key: msgKey(s.user), html: () => userMsgHTML(s.user) });
    items.push({ id: s.asst.id, key: 'live', html: () => liveHTML(s) });
  }
  return items;
}

// renderThread draws the whole thread (opening a chat). Later changes go through
// patchThread, which only touches messages that changed, so the view never jumps.
export function renderThread() {
  const th = $('.thread');
  if (!th || !S.chat) return;
  th.innerHTML = threadItems().map(x => x.html()).join('');
  afterThreadDraw(th);
}

export function patchThread() {
  const th = $('.thread');
  if (!th || !S.chat) return;
  const sc = $('.scroller'), top = sc?.scrollTop;
  const items = threadItems();
  const nodes = [...th.children];
  const known = new Set(nodes.map(n => n.dataset.id));
  const make = it => {
    const t = document.createElement('template');
    t.innerHTML = it.html().trim();
    const n = t.content.firstElementChild;
    if (known.has(it.id) || it.key === 'live' && known.has('live')) n.classList.add('quiet'); // no entrance animation for a redraw
    return n;
  };
  let i = 0;
  for (; i < items.length; i++) {
    const n = nodes[i], it = items[i];
    if (!n) break;
    if (n.dataset.id === it.id || (it.key === 'live' && n.id === 'live')) {
      if (n.dataset.key !== it.key) {
        const open = n.querySelector('.think.open');
        const nn = make(it);
        n.replaceWith(nn);
        if (open) nn.querySelector('.think')?.classList.add('open');
      }
    } else break;
  }
  nodes.slice(i).forEach(n => n.remove());
  for (; i < items.length; i++) th.append(make(items[i]));
  if (sc && !stick) sc.scrollTop = top;
  afterThreadDraw(th);
}

function afterThreadDraw(th) {
  // pictures load after layout: keep the view pinned to the newest message
  $$('img', th).forEach(img => { if (!img.complete) img.addEventListener('load', () => scrollToEnd(), { once: true }); });
  if (S.streams[S.chatId]) updateLive(true);
  const ed = $('.edit-box textarea', th);
  if (ed && document.activeElement !== ed) { autosize(ed); ed.focus({ preventScroll: true }); ed.setSelectionRange(ed.value.length, ed.value.length); ed.closest('.msg').scrollIntoView({ block: 'nearest' }); }
}

// ---------- scrolling ----------
let stick = true;
function onScroll() {
  const sc = $('.scroller');
  if (!sc) return;
  stick = sc.scrollHeight - sc.scrollTop - sc.clientHeight < 80;
  $('.jump-btn')?.classList.toggle('show', !stick);
}
function scrollToEnd(force) {
  const sc = $('.scroller');
  if (sc && (stick || force)) sc.scrollTop = sc.scrollHeight;
}

// ---------- streaming ----------
let rafPending = false;
function scheduleLive() {
  if (rafPending) return;
  rafPending = true;
  requestAnimationFrame(() => { rafPending = false; updateLive(); });
}

function statusText(s) {
  const m = currentModel();
  switch (s.status?.s) {
    case 'queued': return { t: 'Waiting for the other chat to finish…' };
    case 'loading': {
      const e = S.engine; const el = (Date.now() - (e.since || Date.now())) / 1000;
      return { t: `Loading ${m?.name || 'the model'} into memory…`, p: Math.min(.95, el / Math.max(3, e.expectSecs || 10)) };
    }
    case 'vision': return { t: 'Turning on picture reading…', p: Math.min(.95, ((Date.now() - s.status.at) / 1000) / 14) };
    case 'reading': {
      const p = s.status.total ? s.status.done / s.status.total : 0;
      return { t: s.hasImage ? 'Looking at your picture…' : 'Reading…', p };
    }
    default: return { t: s.hasImage ? 'Looking at your picture…' : 'Thinking…' };
  }
}

function updateLive(full) {
  const s = S.streams[S.chatId];
  const el = $('#live');
  if (!s || !el) return;
  const thinkSlot = $('.live-think', el), statusSlot = $('.status-line', el), md = $('.md', el);
  const answering = !!s.asst.content;
  if (s.asst.reasoning) {
    if (!thinkSlot.firstChild || full) thinkSlot.innerHTML = thinkHTML(s.asst, !answering);
    const tb = $('.think-body', thinkSlot);
    if (tb) {
      if (answering && thinkSlot.firstChild.classList.contains('live')) thinkSlot.innerHTML = thinkHTML({ ...s.asst, stats: { thinkMs: Date.now() - s.thinkStart } }, false);
      else { tb.textContent = s.asst.reasoning; tb.scrollTop = tb.scrollHeight; }
    }
  }
  if (!answering && !s.asst.reasoning) {
    const st = statusText(s);
    statusSlot.hidden = false;
    statusSlot.innerHTML = `<span class="shimmer">${esc(st.t)}</span>${st.p !== undefined ? `<span class="bar"><i style="width:${(st.p * 100).toFixed(0)}%"></i></span>` : ''}`;
  } else statusSlot.hidden = true;
  if (answering) {
    md.innerHTML = renderMarkdown(s.asst.content, { streaming: true });
    md.lastElementChild?.classList.add('caret');
  }
  scrollToEnd();
}
setInterval(() => { const s = S.streams[S.chatId]; if (s && !s.asst.content && !s.asst.reasoning) updateLive(); }, 500);

export async function send(opts = {}) {
  if (S.uploading) return;
  const m = currentModel();
  if (!m?.installed) { openModels(); return; }
  let content = opts.content ?? S.draft.trim();
  const atts = opts.regenerate || opts.editId ? [] : S.att.filter(a => !a.uploading);
  if (!opts.regenerate && !opts.editId && !content && !atts.length) return;
  if (S.chatId && S.streams[S.chatId]) return;

  if (!S.chat) {
    S.chat = await api('chats' + (S.temp ? '?temp=1' : ''), { method: 'POST' });
    S.chatId = S.chat.id;
  }
  const chatId = S.chatId;
  if (!opts.regenerate && !opts.editId) {
    S.draft = ''; S.att = [];
  }
  const ctrl = new AbortController();
  const stream = {
    ctrl, chatId,
    user: { id: 'pending', role: 'user', content, attachments: atts },
    asst: { id: 'live', role: 'assistant', content: '', reasoning: '' },
    status: { s: 'start' },
    temp: !!S.chat.temp,
    hasImage: atts.some(a => a.kind === 'image') || (S.chat.messages || []).some(x => (x.attachments || []).some(a => a.kind === 'image')),
  };
  // local optimistic view
  if (opts.regenerate) {
    while (S.chat.messages.length && S.chat.messages.at(-1).role !== 'user') S.chat.messages.pop();
    stream.user = S.chat.messages.at(-1);
  } else if (opts.editId) {
    const i = S.chat.messages.findIndex(x => x.id === opts.editId);
    if (i >= 0) { stream.user = { ...S.chat.messages[i], content }; S.chat.messages = S.chat.messages.slice(0, i); }
  }
  S.streams[chatId] = stream;
  S.editing = null;
  stick = true;
  if ($('.thread')) {
    patchThread();
    const ta = $('#prompt'); if (ta) { ta.value = ''; autosize(ta); }
    renderAttachments(); renderComposerRow();
    scrollToEnd(true);
  } else renderContent();
  renderSidebar();

  const body = { content, attachments: atts, think: S.think && !!m.think, regenerate: !!opts.regenerate, editId: opts.editId || '' };
  try {
    const r = await api(`chats/${chatId}/generate`, { method: 'POST', body, raw: true, signal: ctrl.signal });
    const reader = r.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    for (; ;) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      let i;
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const line = buf.slice(0, i); buf = buf.slice(i + 2);
        if (!line.startsWith('data: ')) continue;
        let ev; try { ev = JSON.parse(line.slice(6)); } catch { continue; }
        handleEvent(stream, ev);
      }
    }
  } catch (e) {
    if (e.name !== 'AbortError') finishStream(stream, { ...stream.asst, error: 'Lost contact with the engine: ' + e.message });
  }
  if (S.streams[chatId] === stream) finishStream(stream, { ...stream.asst, id: stream.asst.id === 'live' ? 'x' + Date.now() : stream.asst.id, stopped: true });
}

function handleEvent(s, ev) {
  switch (ev.t) {
    case 'start':
      s.user = ev.user; s.asst = { ...ev.assistant, content: '', reasoning: '' };
      if (S.chatId === s.chatId) {
        if (!S.chat.messages.find(m => m.id === ev.user.id)) S.chat.messages.push(ev.user);
        S.chat.title = ev.title;
        const live = $('#live'); if (live) live.dataset.id = s.asst.id;
        renderTopbar();
        const pend = $('.msg.user[data-id="pending"]'); if (pend) { pend.dataset.id = ev.user.id; pend.dataset.key = msgKey(ev.user); }
      }
      if (!s.temp) upsertChatSummary(s.chatId, ev.title);
      break;
    case 'status':
      s.status = { ...ev, at: Date.now() };
      if (S.chatId === s.chatId) scheduleLive();
      break;
    case 'r':
      if (!s.thinkStart) s.thinkStart = Date.now();
      s.asst.reasoning += ev.d; s.status = {};
      if (S.chatId === s.chatId) scheduleLive();
      break;
    case 'c':
      s.asst.content += ev.d; s.status = {};
      if (S.chatId === s.chatId) scheduleLive();
      break;
    case 'error':
      finishStream(s, { ...s.asst, id: 'e' + Date.now(), error: ev.error });
      break;
    case 'done':
      finishStream(s, ev.message);
      break;
  }
}

function upsertChatSummary(id, title) {
  const c = S.chats.find(x => x.id === id);
  if (c) { c.title = title; c.updated = Date.now(); S.chats = [c, ...S.chats.filter(x => x !== c)]; }
  else S.chats.unshift({ id, title, updated: Date.now(), created: Date.now(), count: 1 });
  renderSidebar();
}

function finishStream(s, msg) {
  if (S.streams[s.chatId] !== s) return;
  delete S.streams[s.chatId];
  if (S.chatId === s.chatId && S.chat) {
    if (msg && (msg.content || msg.error || msg.reasoning || msg.stopped)) {
      if (!S.chat.messages.find(m => m.id === s.user.id) && s.user.id !== 'pending') S.chat.messages.push(s.user);
      S.chat.messages.push(msg);
    }
    const keep = stick;
    patchThread();
    renderComposerRow();
    if (keep) scrollToEnd(true);
    $('#prompt')?.focus({ preventScroll: true });
  }
  renderSidebar();
  if (!S.chat?.temp || S.chatId !== s.chatId) loadChats().catch(() => { });
}

export function stop() {
  const s = S.streams[S.chatId];
  if (!s) return;
  api(`chats/${s.chatId}/stop`, { method: 'POST' }).catch(() => { });
}

// ---------- chat navigation ----------
// A temporary chat is deleted as soon as you leave it.
function leaveTemp() {
  const c = S.chat;
  if (!c?.temp) return;
  if (S.streams[c.id]) { stop(); S.streams[c.id].ctrl.abort(); delete S.streams[c.id]; }
  api('chats/' + c.id, { method: 'DELETE' }).catch(() => { });
}

export async function openChat(id) {
  if (id === S.chatId && S.chat) return;
  leaveTemp(); S.temp = false;
  try {
    S.chat = await api('chats/' + id);
    S.chatId = id; S.editing = null;
    if (!S.streams[id]) { S.draft = ''; S.att = []; }
    renderTopbar(); renderSidebar(); renderContent();
    if (S.narrow) toggleSidebar(false);
  } catch (e) { toast(e.message, 'alert'); loadChats(); }
}

export function newChat(temp = false) {
  if (S.chat?.messages?.length || S.chat?.temp) leaveTemp();
  S.temp = temp;
  stopSpeaking();
  S.chat = null; S.chatId = null; S.editing = null; S.att = []; S.draft = '';
  S.think = !!S.settings.thinkDefault && !!currentModel()?.think;
  renderTopbar(); renderSidebar(); renderContent();
  if (S.narrow) toggleSidebar(false);
  $('#prompt')?.focus();
}

async function renameChat(id) {
  const c = S.chats.find(x => x.id === id) || S.chat;
  const t = await promptDialog({ title: 'Rename chat', label: 'Title', value: c?.title || '' });
  if (!t) return;
  await api('chats/' + id, { method: 'PATCH', body: { title: t } });
  if (S.chat?.id === id) S.chat.title = t;
  await loadChats(); renderTopbar();
}
async function pinChat(id, pinned) {
  await api('chats/' + id, { method: 'PATCH', body: { pinned } });
  await loadChats();
  toast(pinned ? 'Pinned' : 'Unpinned', pinned ? 'pin' : 'pinOff');
}
async function deleteChat(id) {
  const c = S.chats.find(x => x.id === id);
  if (!await confirmDialog({ title: 'Delete chat?', body: `"${c?.title || 'This chat'}" and its attachments will be deleted from this PC. This can't be undone.` })) return;
  if (S.streams[id]) { S.streams[id].ctrl.abort(); delete S.streams[id]; }
  await api('chats/' + id, { method: 'DELETE' });
  if (S.chatId === id) newChat();
  await loadChats();
  toast('Chat deleted', 'trash');
}
function exportChat(id) {
  const a = document.createElement('a');
  a.href = `/api/chats/${id}/export?token=${token}`;
  a.download = '';
  document.body.append(a); a.click(); a.remove();
  toast('Exported as Markdown', 'download');
}
function chatMenu(anchor, id) {
  const c = S.chats.find(x => x.id === id);
  showMenu(anchor, [
    { label: 'Rename', icon: 'pencil', act: () => renameChat(id) },
    { label: c?.pinned ? 'Unpin' : 'Pin to top', icon: c?.pinned ? 'pinOff' : 'pin', act: () => pinChat(id, !c?.pinned) },
    { label: 'Export as Markdown', icon: 'share', act: () => exportChat(id) },
    ...(id === S.chatId ? [{ label: 'Print or save as PDF', icon: 'printer', act: printChat }] : []),
    { sep: true },
    { label: 'Delete', icon: 'trash', danger: true, act: () => deleteChat(id) },
  ], { align: 'left' });
}

function startEdit(id) { S.editing = id; patchThread(); }

async function showVersion(msg, to) {
  try {
    const m = await api(`chats/${S.chatId}/messages/${msg.id}`, { method: 'PATCH', body: { version: to } });
    const i = S.chat.messages.findIndex(x => x.id === msg.id);
    if (i >= 0) S.chat.messages[i] = m;
    if (speakingNow() === msg.id) stopSpeaking();
    patchThread();
  } catch (e) { toast(e.message, 'alert'); }
}

async function branchFrom(msg) {
  try {
    const c = await api(`chats/${S.chatId}/branch`, { method: 'POST', body: { messageId: msg.id } });
    await loadChats();
    await openChat(c.id);
    toast('Branched into a new chat. The original is unchanged.', 'branch');
  } catch (e) { toast(e.message, 'alert'); }
}

function styleMenu(anchor) {
  const cur = S.settings.style || '';
  showMenu(anchor, [{ header: true, label: 'Answer style' }, ...STYLES.map(st => ({
    html: `<span class="tick">${st.id === cur ? icon('check', 18) : ''}</span><span style="flex:1;min-width:0"><span class="nm">${icon(st.icon, 15)}${esc(st.label)}</span><span class="ds">${esc(st.desc)}</span></span>`,
    act: async () => { await saveSettings({ style: st.id }); renderComposerRow(); if (st.id !== cur) toast(st.id ? `Answers will be ${st.label.toLowerCase()}` : 'Back to normal answers', st.icon); },
  }))], { cls: 'style-menu', above: true });
}

// read-aloud buttons follow the speech state; voices arrive a moment after start
window.addEventListener('haven:speech', () => {
  const id = speakingNow();
  $$('.speak-btn').forEach(b => {
    const on = b.closest('.msg')?.dataset.id === id;
    if (b.classList.contains('on') === on) return;
    b.classList.toggle('on', on); b.setAttribute('aria-pressed', on);
    b.dataset.tip = on ? 'Stop reading' : 'Read aloud';
    b.innerHTML = icon(on ? 'stop' : 'volume', 15);
  });
});
window.addEventListener('haven:voices', () => patchThread());

// ---------- events ----------
document.addEventListener('click', async e => {
  const a = e.target.closest('[data-act]');
  // links inside answers open in the real browser
  const link = e.target.closest('a[data-ext]');
  if (link) {
    e.preventDefault();
    const href = link.getAttribute('href') || '';
    if (/^https?:\/\//i.test(href)) api('open', { method: 'POST', body: { url: href } }).catch(err => toast(err.message, 'alert'));
    return;
  }
  const row = e.target.closest('.chat-row');
  if (row && !a) { openChat(row.dataset.id); return; }
  if (!a) return;
  const act = a.dataset.act;
  const msgEl = a.closest('.msg');
  const msg = msgEl && S.chat?.messages.find(m => m.id === msgEl.dataset.id);
  switch (act) {
    case 'new-chat': newChat(); break;
    case 'search': openSearch(); break;
    case 'toggle-side': toggleSidebar(); break;
    case 'settings': openSettings(a.dataset.section); break;
    case 'models': openModels(); break;
    case 'restart-engine': await api('engine/restart', { method: 'POST' }); refreshState(); break;
    case 'model-picker': modelPicker(a); break;
    case 'chat-menu': e.stopPropagation(); chatMenu(a, a.closest('.chat-row').dataset.id); break;
    case 'rename': if (S.chatId) renameChat(S.chatId); break;
    case 'export': if (S.chatId) exportChat(S.chatId); break;
    case 'top-menu': chatMenu(a, S.chatId); break;
    case 'send': send(); break;
    case 'stop': stop(); break;
    case 'attach': $('#file-in').click(); break;
    case 'think': S.think = !S.think; renderComposerRow(); $('#prompt')?.focus(); break;
    case 'rm-att': S.att = S.att.filter(x => x.id !== a.dataset.id); renderAttachments(); renderComposerRow(); break;
    case 'suggest': {
      const sg = SUGGESTIONS[+a.dataset.i];
      S.draft = sg.text;
      const ta = $('#prompt'); ta.value = sg.text; autosize(ta); renderComposerRow(); ta.focus();
      if (sg.attach) $('#file-in').click();
      break;
    }
    case 'jump': stick = true; scrollToEnd(true); $('.jump-btn')?.classList.remove('show'); break;
    case 'copy-msg': if (msg) { await copyText(msg.content); toast('Copied'); } break;
    case 'copy-code': {
      const code = a.closest('.code-block').querySelector('code').innerText;
      await copyText(code);
      a.innerHTML = icon('check', 14) + '<span>Copied</span>';
      setTimeout(() => { a.innerHTML = icon('copy', 14) + '<span>Copy</span>'; }, 1600);
      break;
    }
    case 'regen': send({ regenerate: true }); break;
    case 'continue': send({ content: 'Continue exactly where you stopped.' }); break;
    case 'edit': if (msg) startEdit(msg.id); break;
    case 'edit-cancel': S.editing = null; patchThread(); break;
    case 'ver': if (msg) showVersion(msg, +a.dataset.to); break;
    case 'branch': if (msg) branchFrom(msg); break;
    case 'speak': if (msg) speak(msg.id, msg.content); break;
    case 'style': styleMenu(a); break;
    case 'temp': newChat(!S.temp); break;
    case 'print': printChat(); break;
    case 'preview-code': {
      const cb = a.closest('.code-block');
      openPreview(cb.querySelector('code').innerText, cb.querySelector('.lang')?.textContent || 'html');
      break;
    }
    case 'edit-save': {
      const v = a.closest('.edit-box').querySelector('textarea').value.trim();
      if (v && msg) send({ editId: msg.id, content: v });
      break;
    }
    case 'remember': if (msg) rememberDialog(msg.content); break;
    case 'toggle-think': {
      const t = a.closest('.think'); t.classList.toggle('open');
      a.setAttribute('aria-expanded', t.classList.contains('open'));
      break;
    }
  }
});

document.addEventListener('keydown', e => {
  const t = e.target;
  if (t.closest?.('.chat-row') && (e.key === 'Enter' || e.key === ' ') && t.classList.contains('chat-row')) { e.preventDefault(); openChat(t.dataset.id); }
  if (t.closest?.('.edit-box') && e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); t.closest('.edit-box').querySelector('[data-act="edit-save"]').click(); }
  if (t.closest?.('.edit-box') && e.key === 'Escape') { e.preventDefault(); S.editing = null; patchThread(); return; }
  const ctrl = e.ctrlKey || e.metaKey;
  if (ctrl && e.key.toLowerCase() === 'n' && !e.shiftKey) { e.preventDefault(); if (!anyDialogOpen()) newChat(); }
  else if (ctrl && e.key.toLowerCase() === 'k') { e.preventDefault(); if (!anyDialogOpen()) openSearch(); }
  else if (ctrl && e.key.toLowerCase() === 'b') { e.preventDefault(); toggleSidebar(); }
  else if (ctrl && e.key === ',') { e.preventDefault(); if (!anyDialogOpen()) openSettings(); }
  else if (ctrl && e.key === '/') { e.preventDefault(); if (!anyDialogOpen()) openShortcuts(); }
  else if (ctrl && e.shiftKey && e.key.toLowerCase() === 'o') { e.preventDefault(); if (!anyDialogOpen()) newChat(true); }
  else if (ctrl && e.key.toLowerCase() === 'p') { e.preventDefault(); if (!anyDialogOpen() && S.chat?.messages?.length) printChat(); }
  else if (ctrl && e.shiftKey && e.key.toLowerCase() === 'c') {
    e.preventDefault();
    const last = [...(S.chat?.messages || [])].reverse().find(m => m.role === 'assistant' && m.content);
    if (last) copyText(last.content).then(() => toast('Copied the last answer'));
  }
  else if (e.key === 'Escape' && !anyDialogOpen() && S.streams[S.chatId]) { e.preventDefault(); stop(); }
  else if (!ctrl && !e.altKey && e.key.length === 1 && !anyDialogOpen() && !/INPUT|TEXTAREA|SELECT/.test(t.tagName) && !t.isContentEditable) {
    $('#prompt')?.focus(); // start typing anywhere
  }
});

// drag & drop files
let dragDepth = 0, dropEl = null;
window.addEventListener('dragenter', e => {
  if (S.view !== 'chat' || anyDialogOpen() || !e.dataTransfer?.types?.includes('Files')) return;
  dragDepth++;
  if (!dropEl) {
    dropEl = document.createElement('div');
    dropEl.className = 'drop';
    dropEl.innerHTML = `<div class="box">${icon('fileUp', 34)}<b>Drop files to attach</b><small>Pictures, PDF, Word, Excel, PowerPoint, text and code. Drop a .gguf model file to import it.</small></div>`;
    document.body.append(dropEl);
  }
});
window.addEventListener('dragleave', () => { if (--dragDepth <= 0) { dragDepth = 0; dropEl?.remove(); dropEl = null; } });
window.addEventListener('dragover', e => e.preventDefault());
window.addEventListener('drop', e => {
  e.preventDefault(); dragDepth = 0; dropEl?.remove(); dropEl = null;
  const files = [...(e.dataTransfer?.files || [])];
  const model = files.find(f => /\.gguf$/i.test(f.name));
  if (model) { if (!anyDialogOpen()) openImport(model); return; } // a model file: import it
  if (S.view !== 'chat' || anyDialogOpen()) return;
  files.forEach(upload);
});

async function rememberDialog(text) {
  const t = await promptDialog({ title: 'Save to memory', label: 'Memory', value: text.slice(0, 300), ok: 'Save', multiline: true,
    hint: 'Haven will keep this in mind in every chat. Write it as a fact about you, for example "I run a dry-cleaning shop in Jerusalem."' });
  if (!t) return;
  S.settings = await api('memories', { method: 'POST', body: { text: t } });
  toast('Saved to memory', 'bookmark');
}

// responsive
const narrowMq = matchMedia('(max-width: 900px)');
function onNarrow() {
  S.narrow = narrowMq.matches;
  if (S.narrow && S.settings && !S.settings.sidebarClosed) { S.settings.sidebarClosed = true; app.classList.add('app-closed'); renderTopbar(); }
  updateSideScrim();
}
narrowMq.addEventListener('change', onNarrow);

// browser mode: tell the app we're still here
setInterval(() => api('heartbeat', { method: 'POST' }).catch(() => { }), 60000);

function renderOnboardingIfNeeded() {
  if (needsOnboarding() || S.view === 'onboarding') {
    if (S.view !== 'onboarding') renderApp();
    else renderOnboarding(app);
  }
}

// ---------- boot ----------
(async function boot() {
  initTooltips();
  for (let i = 0; ; i++) {
    try { await refreshState(); if (S.settings) break; } catch { }
    await new Promise(r => setTimeout(r, 400));
  }
  S.think = !!S.settings.thinkDefault;
  S.narrow = narrowMq.matches;
  if (S.narrow) S.settings.sidebarClosed = true;
  try { S.chats = await api('chats'); } catch { }
  renderApp();
  api('heartbeat', { method: 'POST' }).catch(() => { });
  pollLoop();
})();

export { renderAttachments, attHTML as _attHTML, closeMenu, closeTopDialog };
