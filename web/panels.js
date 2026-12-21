// Onboarding, Models, Settings, Search and Shortcuts.
import { $, $$, api, esc, icon, toast, fmtBytes, fmtDuration, fmtWhen, openDialog, confirmDialog, closeTopDialog, token } from './util.js';
import { STYLES, voices } from './extras.js';
import { openImport, importStripHTML, importBusy } from './importer.js';
import { S, refreshState, saveSettings, renderApp, renderSidebar, renderModelCard, renderTopbar, renderComposerRow, openChat,
  loadChats, newChat, useModel, installedModels, currentModel, renderContent } from './app.js';

// Windows reports memory in binary units: 16 GB of RAM is 17.2e9 bytes.
const ramGB = () => (S.system.ramTotal || 0) / 1073741824;

export function modelMeter(n, cls = '') {
  return `<span class="meter ${cls}" aria-hidden="true">${[1, 2, 3, 4, 5].map(i => `<i class="${i <= n ? 'on' : ''}"></i>`).join('')}</span>`;
}

function recommendedId() {
  const r = ramGB();
  if (r && r < 11) return 'qwen3.5-4b';
  return 'qwen3.5-9b';
}

function dlInfo(m) {
  const d = m.download;
  if (!d) return null;
  const p = d.total ? d.done / d.total : 0;
  const left = d.bytesPerSec > 0 ? (d.total - d.done) / d.bytesPerSec : 0;
  let label;
  switch (d.phase) {
    case 'queued': label = 'Starting…'; break;
    case 'verifying': label = 'Checking the file…'; break;
    case 'paused': label = 'Paused'; break;
    case 'error': label = d.error || 'Download failed'; break;
    default: label = `${fmtBytes(d.done)} of ${fmtBytes(d.total)}${d.bytesPerSec ? ` · ${fmtBytes(d.bytesPerSec)}/s` : ''}`;
  }
  return { p, left, label, phase: d.phase, active: ['downloading', 'verifying', 'queued'].includes(d.phase) };
}

function factsHTML(m) {
  return `<div class="facts">
    <span>Quality ${modelMeter(m.quality)}</span>
    <span>Speed ${modelMeter(m.speedScore, 'speed')}</span>
    <span>${icon('gauge', 14)}${m.ramGB ? `about ${m.ramGB.toFixed(1)} GB of memory` : ''}</span>
    <span>${icon('download', 14)}${fmtBytes(m.downloadBytes)} download</span>
    ${m.vision?.name ? `<span>${icon('image', 14)}Reads pictures</span>` : ''}
  </div>`;
}

// ---------- onboarding ----------
let obChoice = null, lastObHTML = '';
export function renderOnboarding(root) {
  root.className = '';
  const dl = S.models.find(m => m.download && m.download.phase !== 'done');
  const ready = installedModels()[0];
  const free = S.system.diskFree || 0;
  obChoice = obChoice || recommendedId();
  const choice = S.models.find(m => m.id === obChoice) || S.models[0];
  const existing = $('.onboard', root);
  const state = ready ? 'ready' : dl ? 'downloading' : 'choose';
  if (existing && existing.dataset.state === state && state === 'downloading') { updateObProgress(dl); return; }
  if (existing && existing.dataset.state === state && state === 'ready') { updateObVision(ready); return; }
  if (existing && existing.dataset.state === state && state !== 'choose') return;

  let body;
  if (state === 'choose') {
    body = `
      ${importStripHTML()}
      <p class="step-title">Choose the AI model to download</p>
      <div class="models" role="radiogroup" aria-label="Model">
        ${S.models.filter(m => !m.custom).map(m => `
          <button class="mcard selectable ${m.id === obChoice ? 'selected' : ''}" role="radio" aria-checked="${m.id === obChoice}" data-ob-pick="${m.id}">
            <div><div class="top"><span class="nm">${esc(m.name)}</span>${m.id === recommendedId() ? '<span class="badge">Best for this PC</span>' : ''}</div>
            <div class="fam">${esc(m.family)} · ${esc(m.license)}</div></div>
            <div class="actions">${m.id === obChoice ? `<span style="color:var(--accent-text)">${icon('checkCircle', 22)}</span>` : ''}</div>
            <div class="tag">${esc(m.description)}</div>
            ${factsHTML(m)}
          </button>`).join('')}
      </div>
      <div class="ob-import">${icon('usb', 18)}<span class="grow"><b>No internet on this PC?</b> Download the model on another computer, then import the file.</span>
        <button class="btn btn-outline btn-sm" data-ob-import>${icon('hardDrive', 15)}Import a model file</button></div>
      ${free && choice && free < choice.downloadBytes + 3e8 ? `<div class="callout warn" style="margin-top:14px">${icon('alert', 18)}<span>This PC has ${fmtBytes(free)} free, and ${esc(choice.name)} needs ${fmtBytes(choice.downloadBytes)}. Free up some space or pick a smaller model.</span></div>` : ''}
      <div class="cta">
        <button class="btn btn-primary btn-lg" data-ob-download>${icon('download', 18)}Download ${esc(choice?.name || '')}</button>
        <small>One-time download of ${fmtBytes(choice?.downloadBytes)}. After that Haven works offline.</small>
      </div>`;
  } else if (state === 'downloading') {
    body = `
      <div class="big-progress" aria-live="polite">
        <div class="head">${icon('download', 22)}<div class="t"><b>Downloading ${esc(dl.name)}</b><small class="ob-sub"></small></div>
          <button class="btn btn-outline btn-sm" data-ob-pause></button></div>
        <div class="progress live"><i style="width:0%"></i></div>
        <div class="prog-meta"><span class="ob-l"></span><span class="ob-r"></span></div>
      </div>
      <p class="step-title" style="margin-top:28px">While you wait</p>
      <div class="setting col" style="border:0;padding-top:0">
        <label class="lbl" for="ob-name"><b>What should Haven call you?</b><small>Optional. Used for greetings and to personalise answers.</small></label>
        <input id="ob-name" class="field" placeholder="Your name" value="${esc(S.settings.name || '')}" maxlength="60">
      </div>
      <div class="callout">${icon('info', 18)}<span>You can keep using your PC. Closing Haven pauses the download, and it picks up where it stopped next time.</span></div>`;
  } else {
    body = `
      <div class="big-progress">
        <div class="head" style="margin:0">${icon('checkCircle', 26)}<div class="t"><b>${esc(ready.name)} is ready</b><small>Downloaded and checked. Everything from here runs on this PC.</small></div></div>
        <p class="ob-vision" hidden></p>
      </div>
      <div class="cta"><button class="btn btn-primary btn-lg" data-ob-start autofocus>${icon('sparkles', 18)}Start chatting</button></div>`;
  }
  const html = `<main class="onboard" data-state="${state}"><div class="onboard-inner">
      <img class="mark-lg" src="mark.svg" alt="">
      <h1>${state === 'ready' ? 'All set' : 'Welcome to Haven'}</h1>
      <p class="lead">A private AI assistant that runs entirely on your computer. It reads your files, writes, explains and codes, and nothing you type ever leaves this PC.</p>
      <div class="promises"><span>${icon('check', 16)}Works offline</span><span>${icon('check', 16)}No account</span><span>${icon('check', 16)}Free, open models</span><span>${icon('check', 16)}Your chats stay on this PC</span></div>
      ${body}
    </div></main>`;
  // Polling calls this every few seconds: only redraw when something changed, and keep the
  // scroll position (redrawing used to throw the page back to the top).
  if (existing && html === lastObHTML) return;
  const top = existing && existing.dataset.state === state ? existing.scrollTop : 0;
  const focusSel = document.activeElement?.dataset?.obPick ? `[data-ob-pick="${document.activeElement.dataset.obPick}"]` : null;
  root.innerHTML = html;
  lastObHTML = html;
  const ob = $('.onboard', root);
  if (top) ob.scrollTop = top;
  if (focusSel) $(focusSel, root)?.focus({ preventScroll: true });
  if (state === 'downloading') updateObProgress(dl);
  if (state === 'ready') updateObVision(ready);
  wireOnboarding(root);
}

function updateObVision(m) {
  const el = $('.ob-vision'); if (!el) return;
  const d = m.download;
  const busy = d && !m.visionReady && d.phase !== 'error';
  el.hidden = !busy;
  if (busy) el.textContent = `Picture reading is still downloading in the background (${Math.max(0, Math.floor(100 * (d.done - (m.main?.size || 0)) / Math.max(1, m.vision?.size || d.total)))}%). You can start chatting now.`;
}
function updateObProgress(dl) {
  const i = dlInfo(dl); if (!i) return;
  const bar = $('.onboard .progress');
  if (!bar) return;
  bar.firstElementChild.style.width = (i.p * 100).toFixed(1) + '%';
  bar.classList.toggle('live', i.active);
  $('.ob-l').textContent = i.label;
  $('.ob-r').textContent = i.phase === 'downloading' && i.left ? `about ${fmtDuration(i.left)} left` : `${Math.floor(i.p * 100)}%`;
  $('.ob-sub').textContent = i.phase === 'error' ? 'Something went wrong. You can try again.' : 'Haven needs this once. It is checked for damage when it finishes.';
  const pb = $('[data-ob-pause]');
  pb.innerHTML = i.active ? icon('pause', 15) + 'Pause' : icon('play', 15) + (i.phase === 'error' ? 'Try again' : 'Resume');
  pb.dataset.mode = i.active ? 'pause' : 'resume';
  pb.dataset.id = dl.id;
}

function wireOnboarding(root) {
  root.onclick = async e => {
    const pick = e.target.closest('[data-ob-pick]');
    if (pick) { obChoice = pick.dataset.obPick; renderOnboarding(root); $(`[data-ob-pick="${obChoice}"]`)?.focus({ preventScroll: true }); return; }
    if (e.target.closest('[data-ob-import]') || e.target.closest('[data-show-import]')) { openImport(); return; }
    if (e.target.closest('[data-ob-download]')) {
      try { await api(`models/${obChoice}/download`, { method: 'POST' }); await saveSettings({ modelId: obChoice }); await refreshState(); }
      catch (err) { toast(err.message, 'alert'); }
      return;
    }
    const pb = e.target.closest('[data-ob-pause]');
    if (pb) {
      await api(`models/${pb.dataset.id}/${pb.dataset.mode === 'pause' ? 'pause' : 'download'}`, { method: 'POST' });
      setTimeout(refreshState, 250);
      return;
    }
    if (e.target.closest('[data-ob-start]')) {
      await saveSettings({ onboarded: true, modelId: S.settings.modelId || installedModels()[0]?.id });
      renderApp();
    }
  };
  const name = $('#ob-name', root);
  if (name) name.onchange = () => saveSettings({ name: name.value.trim() });
  root.onkeydown = e => {
    const r = e.target.closest('[role="radio"]');
    if (r && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault();
      const all = $$('[role="radio"]', root); const i = all.indexOf(r);
      const n = all[(i + (e.key === 'ArrowDown' ? 1 : all.length - 1)) % all.length];
      obChoice = n.dataset.obPick; renderOnboarding(root); $(`[data-ob-pick="${obChoice}"]`)?.focus({ preventScroll: true });
    }
  };
}

// ---------- models dialog ----------
export function openModels(focusId) {
  const { dlg, close } = openDialog(`
    <div class="dialog-head"><h2>Models</h2><button class="icon-btn" data-close aria-label="Close">${icon('x')}</button></div>
    <div class="dialog-body"><div class="models-body"></div></div>`, { cls: 'wide', label: 'Models', onClose: () => window.removeEventListener('haven:state', draw) });
  let lastHTML = '';
  const draw = () => {
    const box = $('.models-body', dlg);
    if (!box) return;
    const e = S.engine;
    const free = S.system.diskFree;
    const cur = currentModel();
    const html = `
      ${importStripHTML()}
      <p>Models are the AI "brains" Haven runs. Bigger ones answer better but slower. Only the selected model uses memory.
      ${ramGB() ? `This PC has ${ramGB().toFixed(0)} GB of memory${free ? ` and ${fmtBytes(free)} of free disk space` : ''}.` : ''}</p>
      <div class="models">${S.models.map(m => card(m, e, cur)).join('')}</div>
      <div class="offline-card">
        <span class="oc-ico">${icon('usb', 20)}</span>
        <div class="grow"><b>Install without internet</b><small>Download a model file on any computer, copy it here (a USB stick works), and import it. Haven checks it against the official file. Other GGUF models can be imported too.</small></div>
        <div class="oc-actions"><button class="btn btn-primary btn-sm" data-import ${importBusy() ? 'disabled' : ''}>${icon('hardDrive', 15)}Import a model file</button>
        <button class="btn btn-ghost btn-sm" data-import-links>${icon('link', 15)}Download links</button>
        <button class="icon-btn sm" data-open-models data-tip="Open the models folder" aria-label="Open the models folder">${icon('folder', 16)}</button></div>
      </div>`;
    // redrawn on every state poll: skip when nothing changed and keep the scroll position
    if (html === lastHTML) return;
    lastHTML = html;
    const sc = box.closest('.dialog-body'), top = sc.scrollTop;
    const fk = document.activeElement && dlg.contains(document.activeElement) ? focusKey(document.activeElement) : null;
    box.innerHTML = html;
    sc.scrollTop = top;
    if (fk) box.querySelector(fk)?.focus({ preventScroll: true });
    if (focusId) { box.querySelector(`[data-mid="${focusId}"]`)?.scrollIntoView({ block: 'center' }); focusId = null; }
  };
  const card = (m, e, cur) => {
    const i = dlInfo(m);
    const using = cur?.id === m.id;
    let status = '';
    if (using && m.installed) {
      status = e.state === 'ready' && e.modelId === m.id ? `<span class="badge ok">In use${e.rssBytes ? ' · ' + fmtBytes(e.rssBytes) : ''}</span>`
        : e.state === 'loading' ? '<span class="badge warm">Loading…</span>' : '<span class="badge ok">Selected</span>';
    } else if (m.installed) status = '<span class="badge plain">Downloaded</span>';
    let actions = '';
    if (i && i.phase !== 'done') {
      actions = i.active ? `<button class="btn btn-outline btn-sm" data-dl-pause="${m.id}">${icon('pause', 14)}Pause</button>`
        : `<button class="btn btn-primary btn-sm" data-dl="${m.id}">${icon('play', 14)}${i.phase === 'error' ? 'Retry' : 'Resume'}</button>`;
      actions += `<button class="icon-btn sm" data-rm="${m.id}" data-tip="Cancel and delete" aria-label="Cancel download">${icon('x', 16)}</button>`;
    } else if (m.installed) {
      actions = (using ? '' : `<button class="btn btn-primary btn-sm" data-use="${m.id}">Use</button>`) +
        (m.custom ? '' : `<button class="icon-btn sm" data-rm="${m.id}" data-tip="Delete from this PC" aria-label="Delete ${esc(m.name)}">${icon('trash', 16)}</button>`);
    } else {
      actions = `<button class="btn btn-outline btn-sm" data-dl="${m.id}">${icon('download', 14)}Download</button>`;
    }
    return `<div class="mcard" data-mid="${m.id}">
      <div><div class="top"><span class="nm">${esc(m.name)}</span>${m.badge ? `<span class="badge">${esc(m.badge)}</span>` : ''}${status}</div>
      <div class="fam">${esc(m.family)}${m.license ? ' · ' + esc(m.license) : ''}</div></div>
      <div class="actions">${actions}</div>
      <div class="tag">${esc(m.description)}</div>
      ${m.custom ? '' : factsHTML(m)}
      ${m.installed && m.vision?.name && !m.visionReady && !i ? `<div class="callout" style="grid-column:1/-1;margin-top:8px">${icon('image', 18)}<span style="flex:1">Picture reading isn't downloaded for this model yet (${fmtBytes(m.vision.size)}).</span>
        <button class="btn btn-sm btn-outline" data-dl="${m.id}">${icon('download', 14)}Download</button></div>` : ''}
      ${i && i.phase !== 'done' ? `<div class="prog"><div class="progress ${i.active ? 'live' : ''}"><i style="width:${(i.p * 100).toFixed(1)}%"></i></div>
        <div class="prog-meta"><span>${esc(i.label)}</span><span>${i.phase === 'downloading' && i.left ? `about ${fmtDuration(i.left)} left` : Math.floor(i.p * 100) + '%'}</span></div></div>` : ''}
    </div>`;
  };
  draw();
  window.addEventListener('haven:state', draw);
  dlg.addEventListener('click', async ev => {
    const b = ev.target.closest('button'); if (!b) return;
    try {
      if (b.dataset.dl) { await api(`models/${b.dataset.dl}/download`, { method: 'POST' }); }
      else if (b.dataset.dlPause) { await api(`models/${b.dataset.dlPause}/pause`, { method: 'POST' }); }
      else if (b.dataset.use) { await useModel(b.dataset.use); }
      else if (b.dataset.rm) {
        const m = S.models.find(x => x.id === b.dataset.rm);
        const ok = await confirmDialog({ title: `Delete ${m.name}?`, body: `This frees ${fmtBytes(m.diskBytes || m.download?.done || 0)} on this PC. You can download it again later.`, ok: 'Delete' });
        if (!ok) return;
        await api(`models/${encodeURIComponent(b.dataset.rm)}`, { method: 'DELETE' });
        toast(`${m.name} deleted`, 'trash');
      } else if (b.hasAttribute('data-open-models')) { await api('open', { method: 'POST', body: { what: 'models' } }); }
      else if (b.hasAttribute('data-import') || b.hasAttribute('data-import-links') || b.hasAttribute('data-show-import')) { openImport(); return; }
      else return;
      setTimeout(refreshState, 200);
    } catch (err) { toast(err.message, 'alert'); }
  });
}

// a selector that finds the same button after a redraw
function focusKey(el) {
  for (const k of ['dl', 'dlPause', 'use', 'rm']) if (el.dataset?.[k]) return `[data-${k.replace(/[A-Z]/g, c => '-' + c.toLowerCase())}="${CSS.escape(el.dataset[k])}"]`;
  for (const a of ['data-import', 'data-import-links', 'data-open-models', 'data-show-import']) if (el.hasAttribute?.(a)) return `[${a}]`;
  return null;
}

function voiceOptions() {
  return voices().map(v => `<option value="${esc(v.name)}" ${S.settings.voice === v.name ? 'selected' : ''}>${esc(v.name.replace(/^Microsoft\s+/, '').replace(/\s+-\s+/, ' · '))} (${esc(v.lang)})</option>`).join('');
}

// ---------- settings ----------
const SECTIONS = [
  ['general', 'General', 'sliders'], ['personal', 'Personalisation', 'user'], ['memory', 'Memory', 'bookmark'],
  ['model', 'Model & speed', 'cpu'], ['data', 'Data & privacy', 'shield'], ['about', 'About', 'info'],
];
export function openSettings(section = 'general') {
  let cur = section;
  const { dlg } = openDialog(`
    <div class="dialog-head"><h2>Settings</h2><button class="icon-btn" data-close aria-label="Close">${icon('x')}</button></div>
    <div class="settings"><nav role="tablist" aria-label="Settings sections">${SECTIONS.map(([id, l, ic]) =>
      `<button role="tab" data-sec="${id}" aria-selected="${id === cur}">${icon(ic, 17)}${l}</button>`).join('')}</nav>
    <div class="pane" role="tabpanel"></div></div>`, { cls: 'wide', label: 'Settings' });
  const pane = $('.pane', dlg);
  const seg = (key, opts) => `<div class="seg" role="radiogroup">${opts.map(([v, l, ic]) =>
    `<button role="radio" data-set="${key}" data-val='${JSON.stringify(v)}' aria-checked="${S.settings[key] === v}">${ic ? icon(ic, 15) : ''}${l}</button>`).join('')}</div>`;
  const sw = key => `<button class="switch" role="switch" data-toggle="${key}" aria-checked="${!!S.settings[key]}" aria-label="${key}"></button>`;

  const views = {
    general: () => `
      <h3>Appearance</h3>
      <div class="setting"><div class="lbl"><b>Theme</b></div>${seg('theme', [['system', 'System', 'monitor'], ['light', 'Light', 'sun'], ['dark', 'Dark', 'moon']])}</div>
      <div class="setting"><div class="lbl"><b>Text size</b><small>Makes everything in Haven bigger or smaller.</small></div>${seg('fontScale', [[0.9, 'Small'], [1, 'Default'], [1.12, 'Large'], [1.25, 'Larger']])}</div>
      <div class="setting"><div class="lbl"><b>Reduce motion</b><small>Turns off animations. Haven also follows the Windows setting.</small></div>${sw('reduceMotion')}</div>
      <h3>Read aloud</h3>
      <div class="setting"><div class="lbl"><b>Voice</b><small>Used by the speaker button under answers. Voices come from Windows and work offline. Automatic picks one that matches the answer's language.</small></div>
        <select class="field" style="width:auto;max-width:260px" id="s-voice" aria-label="Voice"><option value="">Automatic</option>${voiceOptions()}</select></div>
      <div class="setting"><div class="lbl"><b>Reading speed</b></div>${seg('voiceRate', [[0.85, 'Slower'], [1, 'Normal'], [1.2, 'Faster'], [1.45, 'Fast']])}</div>
      <h3>Typing</h3>
      <div class="setting"><div class="lbl"><b>Enter sends the message</b><small>When off, use Ctrl+Enter to send and Enter for a new line. Shift+Enter always adds a new line.</small></div>${sw('enterToSend')}</div>`,
    personal: () => `
      <div class="setting col"><label class="lbl" for="s-name"><b>Your name</b><small>Haven greets you with it and can use it in answers.</small></label>
        <input id="s-name" class="field" maxlength="60" value="${esc(S.settings.name || '')}" placeholder="Your name"></div>
      <div class="setting col"><label class="lbl" for="s-ins"><b>Custom instructions</b><small>How should Haven answer? For example: "Keep answers short. I write in Hebrew and English. Prices are in shekels."</small></label>
        <textarea id="s-ins" class="field" maxlength="3000" placeholder="Anything Haven should always keep in mind">${esc(S.settings.instructions || '')}</textarea>
        <div style="display:flex;justify-content:flex-end"><span class="save-state" style="color:var(--muted);font-size:.86em"></span></div></div>
      <div class="setting col"><div class="lbl"><b>Answer style</b><small>How answers are written. You can also change it from the Style button next to the message box.</small></div>
        <div class="style-grid" role="radiogroup" aria-label="Answer style">${STYLES.map(st => `<button role="radio" class="style-opt" data-set="style" data-val='${JSON.stringify(st.id)}' aria-checked="${(S.settings.style || '') === st.id}">
          ${icon(st.icon, 18)}<span><b>${esc(st.label)}</b><small>${esc(st.desc)}</small></span></button>`).join('')}</div></div>`,
    memory: () => `
      <div class="setting"><div class="lbl"><b>Use memory</b><small>Haven remembers the facts below in every chat. Save new ones from any of your messages with the bookmark button.</small></div>${sw('memoryOn')}</div>
      <div class="setting col"><div class="mem-add"><input class="field" id="mem-new" maxlength="500" placeholder="Add a memory, e.g. I prefer metric units"><button class="btn btn-primary" data-mem-add>Add</button></div>
      <div class="mem-list">${(S.settings.memories || []).length ? S.settings.memories.map(m => `<div class="mem"><span>${esc(m.text)}</span>
        <button class="icon-btn sm" data-mem-del="${m.id}" aria-label="Forget this">${icon('trash', 15)}</button></div>`).join('')
        : `<p style="color:var(--muted);margin:6px 0">No memories yet.</p>`}</div>
      ${(S.settings.memories || []).length > 1 ? `<div><button class="btn btn-sm btn-text-danger" data-mem-del="all">Forget everything</button></div>` : ''}</div>`,
    model: () => {
      const cores = S.system.cores, perf = S.system.perfCores;
      const ctxOpts = [[8192, '8K'], [16384, '16K'], [32768, '32K']];
      return `
      <div class="setting"><div class="lbl"><b>Model</b><small>${esc(currentModel()?.name || 'None selected')}. Download or switch models in Models.</small></div><button class="btn btn-outline btn-sm" data-open-models-dlg>${icon('box', 15)}Models</button></div>
      <div class="setting"><div class="lbl"><b>Conversation memory</b><small>How much of a chat (and attached files) the model can keep in mind at once. 16K is about 12,000 words. 32K uses about 0.5 GB more memory.</small></div>${seg('contextSize', ctxOpts)}</div>
      <div class="setting"><div class="lbl"><b>Think by default</b><small>Start new chats with Think on. Slower, but better for maths, logic and code.</small></div>${sw('thinkDefault')}</div>
      <div class="setting"><div class="lbl"><b>Creativity</b><small>Lower is more focused and repeatable, higher is more varied. "Auto" uses the model maker's recommended value.</small></div>
        <div style="display:flex;align-items:center;gap:10px"><input type="range" min="-0.1" max="1.5" step="0.1" id="s-temp" value="${S.settings.temperature < 0 ? -0.1 : S.settings.temperature}" aria-label="Creativity"><span id="s-temp-v" style="width:38px;color:var(--muted);font-variant-numeric:tabular-nums">${S.settings.temperature < 0 ? 'Auto' : S.settings.temperature.toFixed(1)}</span></div></div>
      <div class="setting"><div class="lbl"><b>Processor cores</b><small>Auto uses the ${perf && perf !== cores ? `${perf} performance cores` : 'fast cores'} for writing and all ${cores || ''} cores for reading, which is fastest on most PCs.</small></div>
        <select class="field" style="width:auto" id="s-thr" aria-label="Processor cores"><option value="0">Auto</option>${Array.from({ length: Math.max(1, S.system.logical || 8) }, (_, i) => `<option value="${i + 1}" ${S.settings.threads === i + 1 ? 'selected' : ''}>${i + 1}</option>`).join('')}</select></div>
      <div class="setting"><div class="lbl"><b>Engine</b><small>${esc(engineLine())}</small></div><button class="btn btn-outline btn-sm" data-restart>${icon('rotate', 15)}Restart engine</button></div>`;
    },
    data: () => `
      <div class="callout">${icon('shield', 18)}<span>Haven never sends your chats, files or memories anywhere. The only time it goes online is to download a model you choose.</span></div>
      <div class="setting"><div class="lbl"><b>Data folder</b><small>${esc(S.system.dataDir || '')}</small></div><button class="btn btn-outline btn-sm" data-open-data>${icon('folder', 15)}Open</button></div>
      <div class="setting"><div class="lbl"><b>Models folder</b><small>${esc(S.system.modelsDir || '')}</small></div><button class="btn btn-outline btn-sm" data-open-models>${icon('folder', 15)}Open</button></div>
      <h3>Backup</h3>
      <div class="setting"><div class="lbl"><b>Back up your chats</b><small>Saves every chat, its attachments and your memories in one .zip file. Keep it safe, or use it to move Haven to another PC.</small></div><button class="btn btn-outline btn-sm" data-backup>${icon('archive', 15)}Back up</button></div>
      <div class="setting"><div class="lbl"><b>Restore from a backup</b><small>Adds the chats and memories from a Haven backup. Chats you already have are left as they are.</small></div><button class="btn btn-outline btn-sm" data-restore>${icon('archiveRestore', 15)}Restore…</button></div>
      <h3>Danger zone</h3>
      <div class="setting"><div class="lbl"><b>Delete all chats</b><small>Removes every chat and attachment from this PC. Memories and settings stay.</small></div><button class="btn btn-sm btn-text-danger" data-del-all>Delete all</button></div>`,
    about: () => `
      <div style="display:flex;align-items:center;gap:14px;margin:6px 0 16px"><img src="mark.svg" alt="" style="width:48px;height:48px;border-radius:13px">
        <div><b style="font-size:1.15em">Haven</b><div style="color:var(--muted)">Version ${esc(S.version)}</div></div></div>
      <p>Haven runs open-weight models with <a href="https://github.com/ggml-org/llama.cpp" data-ext="1">llama.cpp</a> (MIT). Models: Qwen3.5 by Alibaba (Apache 2.0) and Gemma 4 by Google (Apache 2.0), as converted by Unsloth. Icons by Lucide (ISC). Maths by KaTeX (MIT).</p>
      <div class="setting"><div class="lbl"><b>Keyboard shortcuts</b></div><button class="btn btn-outline btn-sm" data-shortcuts>${icon('keyboard', 15)}Show</button></div>
      <div class="setting col"><div class="lbl"><b>Engine log</b><small>Useful if something goes wrong.</small></div><pre class="log" id="eng-log">Loading…</pre></div>`,
  };
  function engineLine() {
    const e = S.engine;
    const st = { ready: 'Running', loading: 'Loading the model', extracting: 'Preparing', error: 'Stopped with an error', off: 'Not running' }[e.state] || e.state;
    return `${st}${e.threads ? ` · ${e.threads} writing threads` : ''}${e.ctx ? ` · ${Math.round(e.ctx / 1024)}K memory` : ''}${e.rssBytes ? ` · ${fmtBytes(e.rssBytes)} in use` : ''}${e.vision ? ' · pictures on' : ''}`;
  }
  let drawn = '';
  const draw = () => {
    const top = drawn === cur ? pane.scrollTop : 0;
    pane.innerHTML = views[cur]();
    pane.scrollTop = top; drawn = cur;
    $$('nav [data-sec]', dlg).forEach(b => b.setAttribute('aria-selected', b.dataset.sec === cur));
    if (cur === 'about') api('engine/log', { raw: true }).then(r => r.text()).then(t => { const l = $('#eng-log'); if (l) { l.textContent = t.trim().split('\n').slice(-60).join('\n') || 'The engine has not started yet.'; l.scrollTop = l.scrollHeight; } });
    wire();
  };
  let saveT;
  const wire = () => {
    const nm = $('#s-name', pane), ins = $('#s-ins', pane), temp = $('#s-temp', pane), thr = $('#s-thr', pane), memNew = $('#mem-new', pane);
    if (nm) nm.oninput = () => { clearTimeout(saveT); saveT = setTimeout(async () => { await saveSettings({ name: nm.value.trim() }); renderSidebar(); }, 400); };
    if (ins) ins.oninput = () => {
      const s = $('.save-state', pane); s.textContent = 'Saving…';
      clearTimeout(saveT); saveT = setTimeout(async () => { await saveSettings({ instructions: ins.value }); s.textContent = 'Saved'; }, 500);
    };
    if (temp) temp.oninput = () => { const v = +temp.value; $('#s-temp-v').textContent = v < 0 ? 'Auto' : v.toFixed(1); clearTimeout(saveT); saveT = setTimeout(() => saveSettings({ temperature: v < 0 ? -1 : v }), 300); };
    if (thr) thr.onchange = async () => { await saveSettings({ threads: +thr.value }); toast('The engine will restart with the new setting'); };
    const voice = $('#s-voice', pane);
    if (voice) voice.onchange = () => saveSettings({ voice: voice.value });
    if (memNew) memNew.onkeydown = e => { if (e.key === 'Enter') { e.preventDefault(); $('[data-mem-add]', pane).click(); } };
  };
  dlg.addEventListener('click', async e => {
    const b = e.target.closest('button'); if (!b) return;
    if (b.dataset.sec) { cur = b.dataset.sec; draw(); return; }
    if (b.dataset.set) {
      const v = JSON.parse(b.dataset.val);
      await saveSettings({ [b.dataset.set]: v });
      if (b.dataset.set === 'contextSize') toast('The model will reload with the new memory size');
      draw(); return;
    }
    if (b.dataset.toggle) {
      const k = b.dataset.toggle; await saveSettings({ [k]: !S.settings[k] });
      if (k === 'thinkDefault') S.think = S.settings.thinkDefault && !!currentModel()?.think, renderComposerRow();
      draw(); return;
    }
    if (b.hasAttribute('data-mem-add')) {
      const inp = $('#mem-new', pane); const t = inp.value.trim(); if (!t) return inp.focus();
      S.settings = await api('memories', { method: 'POST', body: { text: t } }); draw(); $('#mem-new', pane)?.focus(); return;
    }
    if (b.dataset.memDel) {
      if (b.dataset.memDel === 'all' && !await confirmDialog({ title: 'Forget everything?', body: 'All memories will be deleted.', ok: 'Forget all' })) return;
      S.settings = await api('memories/' + b.dataset.memDel, { method: 'DELETE' }); draw(); return;
    }
    if (b.hasAttribute('data-open-models-dlg')) { openModels(); return; }
    if (b.hasAttribute('data-restart')) { await api('engine/restart', { method: 'POST' }); toast('Restarting the engine'); setTimeout(() => { refreshState().then(draw); }, 400); return; }
    if (b.hasAttribute('data-open-data')) { api('open', { method: 'POST', body: { what: 'data' } }).catch(err => toast(err.message, 'alert')); return; }
    if (b.hasAttribute('data-open-models')) { api('open', { method: 'POST', body: { what: 'models' } }).catch(err => toast(err.message, 'alert')); return; }
    if (b.hasAttribute('data-shortcuts')) { openShortcuts(); return; }
    if (b.hasAttribute('data-backup')) {
      const a = document.createElement('a'); a.href = `/api/backup?token=${token}`; a.download = '';
      document.body.append(a); a.click(); a.remove(); toast('Backup saved to your Downloads folder', 'archive'); return;
    }
    if (b.hasAttribute('data-restore')) {
      const inp = document.createElement('input'); inp.type = 'file'; inp.accept = '.zip';
      inp.onchange = async () => {
        const f = inp.files[0]; if (!f) return;
        b.disabled = true; b.innerHTML = '<span class="spinner"></span>Restoring…';
        try {
          const r = await fetch('/api/restore', { method: 'POST', headers: { 'X-Haven-Token': token }, body: f });
          const d = await r.json().catch(() => ({}));
          if (!r.ok) throw new Error(d.error || 'The restore failed.');
          await loadChats(); await refreshState();
          toast(d.chats || d.memories ? `Restored ${d.chats} chat${d.chats === 1 ? '' : 's'}${d.memories ? ` and ${d.memories} memor${d.memories === 1 ? 'y' : 'ies'}` : ''}` : 'Nothing new: those chats are already here', 'archiveRestore');
        } catch (err) { toast(err.message, 'alert'); }
        draw();
      };
      inp.click(); return;
    }
    if (b.hasAttribute('data-del-all')) {
      if (!await confirmDialog({ title: 'Delete all chats?', body: `All ${S.chats.length} chats and their attachments will be deleted from this PC. This can't be undone.`, ok: 'Delete all' })) return;
      await api('chats/all', { method: 'DELETE' }); await loadChats(); newChat(); toast('All chats deleted', 'trash');
    }
  });
  dlg.addEventListener('keydown', e => {
    const t = e.target.closest('[role="tab"]');
    if (t && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault(); const all = $$('[role="tab"]', dlg); const i = all.indexOf(t);
      const n = all[(i + (e.key === 'ArrowDown' ? 1 : all.length - 1)) % all.length]; cur = n.dataset.sec; draw(); n.focus();
    }
  });
  draw();
}

// ---------- search ----------
export function openSearch() {
  const { dlg, close } = openDialog(`
    <div class="search-in">${icon('search', 18)}<input placeholder="Search your chats" aria-label="Search chats" autofocus><kbd>Esc</kbd></div>
    <div class="results" role="listbox"></div>`, { cls: 'palette', label: 'Search chats' });
  const inp = $('input', dlg), res = $('.results', dlg);
  let sel = 0, items = [], q = '', t;
  const hl = (s, q) => {
    if (!q) return esc(s);
    const i = s.toLowerCase().indexOf(q.toLowerCase());
    if (i < 0) return esc(s);
    return esc(s.slice(0, i)) + '<mark>' + esc(s.slice(i, i + q.length)) + '</mark>' + esc(s.slice(i + q.length));
  };
  const draw = () => {
    if (!items.length) { res.innerHTML = `<div class="empty">${q ? 'No chats match.' : 'No chats yet.'}</div>`; return; }
    res.innerHTML = items.map((c, i) => `<button class="result ${i === sel ? 'sel' : ''}" role="option" aria-selected="${i === sel}" data-id="${c.id}">
      <div class="rt"><span>${hl(c.title || 'New chat', q)}</span><small>${fmtWhen(c.updated)}</small></div>
      ${c.snippet ? `<div class="rs">${hl(c.snippet, q)}</div>` : ''}</button>`).join('');
    res.querySelector('.sel')?.scrollIntoView({ block: 'nearest' });
  };
  const run = async () => {
    q = inp.value.trim();
    items = q ? await api('search?q=' + encodeURIComponent(q)) : S.chats.slice(0, 12);
    sel = 0; draw();
  };
  inp.oninput = () => { clearTimeout(t); t = setTimeout(run, 120); };
  inp.onkeydown = e => {
    if (e.key === 'ArrowDown') { e.preventDefault(); sel = Math.min(items.length - 1, sel + 1); draw(); }
    if (e.key === 'ArrowUp') { e.preventDefault(); sel = Math.max(0, sel - 1); draw(); }
    if (e.key === 'Enter' && items[sel]) { e.preventDefault(); close(); openChat(items[sel].id); }
  };
  res.onclick = e => { const b = e.target.closest('[data-id]'); if (b) { close(); openChat(b.dataset.id); } };
  run();
}

// ---------- shortcuts ----------
export function openShortcuts() {
  const rows = [['New chat', 'Ctrl+N'], ['Search chats', 'Ctrl+K'], ['Show or hide the sidebar', 'Ctrl+B'], ['Settings', 'Ctrl+,'],
    ['Send', 'Enter'], ['New line', 'Shift+Enter'], ['Stop answering', 'Esc'], ['Edit your last message', '↑ in an empty box'],
    ['Copy the last answer', 'Ctrl+Shift+C'], ['Temporary chat', 'Ctrl+Shift+O'], ['Print or save as PDF', 'Ctrl+P'], ['Keyboard shortcuts', 'Ctrl+/']];
  openDialog(`<div class="dialog-head"><h2>Keyboard shortcuts</h2><button class="icon-btn" data-close aria-label="Close">${icon('x')}</button></div>
    <div class="dialog-body">${rows.map(([l, k]) => `<div class="setting" style="padding:10px 0"><span class="lbl">${esc(l)}</span>
      <span>${k.split('+').map(x => `<kbd>${esc(x)}</kbd>`).join(' + ')}</span></div>`).join('')}</div>`, { label: 'Keyboard shortcuts' });
}
