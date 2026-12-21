// Importing a model file downloaded somewhere else, plus the direct download
// links for doing that. Haven checks every known file against its pinned SHA-256.
import { $, api, esc, icon, toast, fmtBytes, fmtDuration, openDialog, copyText, token } from './util.js';
import { S, refreshState } from './app.js';

const active = st => st && (st.phase === 'copying' || st.phase === 'verifying');
export const importBusy = () => active(S.import);

// The download links, for a computer that has internet.
function linksHTML() {
  const ms = S.models.filter(m => !m.custom && m.main?.url);
  return `<div class="dl-links">${ms.map(m => `
    <div class="dl-link">
      <div class="dl-meta"><b>${esc(m.name)}</b>${m.badge ? ` <span class="badge">${esc(m.badge)}</span>` : ''}
        <small>${esc(m.main.name)} · ${fmtBytes(m.main.size)}</small></div>
      <button class="btn btn-outline btn-sm" data-copy-link="${esc(m.main.url)}" data-tip="Copy the download link">${icon('link', 14)}Copy link</button>
      <button class="icon-btn sm" data-open-link="${esc(m.main.url)}" data-tip="Open in your browser" aria-label="Download ${esc(m.name)} in your browser">${icon('external', 16)}</button>
      ${m.vision?.url ? `<div class="dl-extra">${icon('image', 14)}<span>Picture reading add-on (optional): ${fmtBytes(m.vision.size)}</span>
        <button class="link-btn" data-copy-link="${esc(m.vision.url)}">Copy link</button></div>` : ''}
    </div>`).join('')}</div>`;
}

// openImport shows the import dialog. With a File (dropped on the window) it goes straight to the check.
export function openImport(file) {
  let view = 'start', picked = null, move = false, uploading = false;
  const { dlg, close } = openDialog(`
    <div class="dialog-head"><h2>Import a model file</h2><button class="icon-btn" data-close aria-label="Close">${icon('x')}</button></div>
    <div class="dialog-body imp-body"></div><div class="dialog-foot imp-foot"></div>`,
    { cls: 'import-dlg', label: 'Import a model file', onClose: () => window.removeEventListener('haven:state', onState) });
  const body = $('.imp-body', dlg), foot = $('.imp-foot', dlg);
  let lastHTML = '';
  const put = (b, f) => {
    const html = b + '\u0000' + f;
    if (html === lastHTML) return;
    lastHTML = html;
    const top = body.scrollTop;
    body.innerHTML = b; foot.innerHTML = f; foot.hidden = !f;
    body.scrollTop = top;
  };

  const draw = () => {
    const st = S.import;
    if (active(st) || (st && view === 'progress')) view = 'progress';
    if (view === 'start') {
      put(`
        <div class="dropzone" tabindex="0" role="button" data-pick aria-label="Choose a model file">
          <span class="dz-ico">${icon('hardDrive', 26)}</span>
          <b>Choose the model file</b>
          <small>A .gguf file you downloaded, for example on a USB stick or in Downloads. You can also drop it here.</small>
          <span class="btn btn-primary btn-sm" aria-hidden="true">${icon('folder', 15)}Choose file…</span>
        </div>
        <div class="imp-safe">${icon('shield', 16)}<span>Haven checks the file against the official copy before using it, so a damaged or swapped file is never loaded.</span></div>
        <h3 class="imp-h">No file yet? Download it on any computer</h3>
        <ol class="imp-steps"><li>On a computer with internet, copy a link below and open it in a browser. The model downloads as one file.</li>
          <li>Copy the file to this PC, for example with a USB stick.</li><li>Come back here and choose it.</li></ol>
        ${linksHTML()}`, '');
    } else if (view === 'check') {
      const p = picked, m = p.match || {};
      const known = m.part === 'main' || m.part === 'vision';
      const lowSpace = !(move && p.sameDrive) && p.diskFree && p.diskFree < p.size + 2e8;
      let card, ok = true, okLabel = 'Import';
      if (!p.gguf) {
        card = `<div class="callout err">${icon('alert', 18)}<span><b>${esc(p.name)}</b> isn't a GGUF model file. Haven's models end in .gguf.</span></div>`;
        ok = false;
      } else if (p.installed) {
        card = `<div class="imp-file">${fileIco('ok')}<div><b>${esc(m.modelName)}</b><small>This ${m.part === 'vision' ? 'picture add-on' : 'model'} is already in Haven.</small></div></div>`;
        ok = false;
      } else if (known) {
        card = `<div class="imp-file">${fileIco('ok')}<div><b>${esc(m.modelName)}${m.part === 'vision' ? ' · picture reading add-on' : ''}</b>
          <small>${esc(p.name)} · ${fmtBytes(p.size)}</small>
          <span class="imp-tag ok">${icon('checkCircle', 14)}Recognised. Haven will check it as it imports.</span></div></div>`;
        if (m.part === 'vision' && !S.models.find(x => x.id === m.modelId)?.installed)
          card += `<div class="callout">${icon('info', 18)}<span>This is only the picture add-on. Import the ${esc(m.modelName)} model file as well to chat with it.</span></div>`;
      } else {
        card = `<div class="imp-file">${fileIco('warn')}<div><b>${esc(p.name)}</b><small>${fmtBytes(p.size)}</small>
          <span class="imp-tag warn">${icon('alert', 14)}Not one of Haven's models</span></div></div>
          <div class="callout warn">${icon('alert', 18)}<span>Haven will add it as your own model. It can't check this file, and the model may need different settings. If you meant to import one of Haven's models, the file is a different version: use a link below.</span></div>`;
        okLabel = 'Add as my own model';
      }
      if (ok && p.path && p.sameDrive) {
        card += `<label class="imp-move"><button class="switch" role="switch" aria-checked="${move}" data-move aria-label="Move instead of copying"></button>
          <span><b>Move the file instead of copying it</b><small>Instant, and saves ${fmtBytes(p.size)} of disk space. The file leaves its current folder.</small></span></label>`;
      }
      if (ok && lowSpace) card += `<div class="callout warn">${icon('alert', 18)}<span>This PC has ${fmtBytes(p.diskFree)} free and the file needs ${fmtBytes(p.size)}. Free up some space first.</span></div>`;
      put(card + (known || !p.gguf ? '' : `<h3 class="imp-h">Official download links</h3>${linksHTML()}`),
        `<button class="btn btn-ghost" data-back>Choose another file</button>` +
        (p.installed ? `<button class="btn btn-primary" data-close>Done</button>` : `<button class="btn btn-primary" data-go ${ok && !lowSpace ? '' : 'disabled'}>${icon('download', 16)}${okLabel}</button>`));
    } else {
      const st = S.import || {};
      const m = st.match || {};
      const nm = esc(m.modelName || st.source || 'model') + (m.part === 'vision' ? ' picture add-on' : '');
      if (st.phase === 'done') {
        const ready = S.models.find(x => x.id === m.modelId)?.installed;
        put(`<div class="imp-done">${icon('checkCircle', 40)}<b>${nm} is ready</b>
          <small>${st.moved ? 'Moved into Haven' : 'Copied into Haven'}${m.verified ? ' and checked against the official file' : ''}. It works fully offline.</small></div>`,
          `<button class="btn btn-ghost" data-again>Import another file</button>` +
          (ready ? `<button class="btn btn-primary" data-use="${esc(m.modelId)}">${icon('sparkles', 16)}${S.settings.modelId === m.modelId ? 'Start chatting' : 'Use this model'}</button>` : `<button class="btn btn-primary" data-close>Done</button>`));
      } else if (st.phase === 'error') {
        put(`<div class="imp-done err">${icon('alert', 40)}<b>The import didn't finish</b><small>${esc(st.error || 'Something went wrong.')}</small></div>
          <h3 class="imp-h">Official download links</h3>${linksHTML()}`,
          `<button class="btn btn-ghost" data-close>Close</button><button class="btn btn-primary" data-again>${icon('rotate', 16)}Try another file</button>`);
      } else {
        const p = st.total ? st.done / st.total : 0;
        const left = st.bytesPerSec > 0 ? (st.total - st.done) / st.bytesPerSec : 0;
        const verb = st.phase === 'verifying' ? 'Checking' : uploading || !st.moved ? 'Copying' : 'Moving';
        put(`<div class="big-progress imp-prog" aria-live="polite">
            <div class="head">${icon(st.phase === 'verifying' ? 'shield' : 'hardDrive', 22)}<div class="t"><b>${verb} ${nm}…</b>
              <small>${st.phase === 'verifying' ? 'Making sure the file is the official one.' : m.verified ? 'Haven checks the file while it copies.' : 'Your own model file.'}</small></div></div>
            <div class="progress live"><i style="width:${(p * 100).toFixed(1)}%"></i></div>
            <div class="prog-meta"><span>${fmtBytes(st.done)} of ${fmtBytes(st.total)}${st.bytesPerSec ? ` · ${fmtBytes(st.bytesPerSec)}/s` : ''}</span>
              <span>${left > 2 ? `about ${fmtDuration(left)} left` : Math.floor(p * 100) + '%'}</span></div>
          </div>
          <p class="imp-note">You can close this window. The import carries on, and you'll see it in Models.</p>`,
          `<button class="btn btn-ghost btn-text-danger" data-cancel>Cancel import</button><button class="btn btn-outline" data-close>Hide</button>`);
      }
    }
  };
  const fileIco = kind => `<span class="imp-fico ${kind}">${icon('box', 22)}</span>`;
  const onState = () => draw();
  window.addEventListener('haven:state', onState);

  async function pick() {
    try {
      const r = await api('models/import/pick', { method: 'POST' });
      if (r.cancelled) return;
      picked = r; move = false; view = 'check'; draw();
    } catch (e) {
      if (/no file dialog|501/.test(e.message)) return browserPick();
      toast(e.message, 'alert');
    }
  }
  function browserPick() {
    const inp = document.createElement('input');
    inp.type = 'file'; inp.accept = '.gguf';
    inp.onchange = () => inp.files[0] && checkFile(inp.files[0]);
    inp.click();
  }
  async function checkFile(f) {
    try {
      const r = await api('models/import/check', { method: 'POST', body: { name: f.name, size: f.size } });
      // the page can read the first bytes itself
      const head = new Uint8Array(await f.slice(0, 4).arrayBuffer());
      r.gguf = String.fromCharCode(...head) === 'GGUF';
      picked = { ...r, file: f, path: '' }; move = false; view = 'check'; draw();
    } catch (e) { toast(e.message, 'alert'); }
  }
  async function go() {
    const p = picked; const custom = p.match?.part === 'custom';
    view = 'progress';
    try {
      if (p.path) {
        S.import = await api('models/import', { method: 'POST', body: { path: p.path, move: move && p.sameDrive, allowCustom: custom } });
        draw(); refreshState();
      } else {
        uploading = true;
        S.import = { phase: 'copying', done: 0, total: p.size, match: p.match, source: p.name };
        draw();
        const r = await fetch(`/api/models/import/upload?name=${encodeURIComponent(p.name)}${custom ? '&custom=1' : ''}`,
          { method: 'PUT', headers: { 'X-Haven-Token': token }, body: p.file });
        uploading = false;
        if (!r.ok) { const e = await r.json().catch(() => ({})); throw new Error(e.error || 'The import failed.'); }
        await refreshState();
      }
    } catch (e) {
      uploading = false;
      await refreshState();
      if (!S.import) { view = 'check'; toast(e.message, 'alert'); }
      draw();
    }
  }

  dlg.addEventListener('click', async e => {
    const b = e.target.closest('button, [data-pick]'); if (!b) return;
    if (b.hasAttribute('data-pick')) return pick();
    if (b.dataset.copyLink) { await copyText(b.dataset.copyLink); toast('Link copied. Paste it into a browser on a computer with internet.', 'link'); return; }
    if (b.dataset.openLink) { api('open', { method: 'POST', body: { url: b.dataset.openLink } }).catch(err => toast(err.message, 'alert')); return; }
    if (b.hasAttribute('data-move')) { move = !move; draw(); return; }
    if (b.hasAttribute('data-back')) { view = 'start'; picked = null; draw(); return pick(); }
    if (b.hasAttribute('data-go')) return go();
    if (b.hasAttribute('data-cancel')) { await api('models/import/cancel', { method: 'POST' }); await refreshState(); view = 'start'; draw(); return; }
    if (b.hasAttribute('data-again')) { await api('models/import/dismiss', { method: 'POST' }); S.import = null; view = 'start'; picked = null; draw(); return; }
    if (b.dataset.use) {
      const { useModel, renderApp } = await import('./app.js');
      await api('models/import/dismiss', { method: 'POST' }).catch(() => { });
      if (S.settings.modelId !== b.dataset.use) await useModel(b.dataset.use);
      close();
      if (S.view === 'onboarding') { await api('settings', { method: 'PUT', body: { onboarded: true } }); await refreshState(); renderApp(); }
    }
  });
  dlg.addEventListener('keydown', e => { if ((e.key === 'Enter' || e.key === ' ') && e.target.matches('[data-pick]')) { e.preventDefault(); pick(); } });
  // dropping a file onto the dialog
  dlg.addEventListener('dragover', e => { e.preventDefault(); $('.dropzone', dlg)?.classList.add('over'); });
  dlg.addEventListener('dragleave', e => { if (!dlg.contains(e.relatedTarget)) $('.dropzone', dlg)?.classList.remove('over'); });
  dlg.addEventListener('drop', e => {
    e.preventDefault(); e.stopPropagation();
    const f = e.dataTransfer?.files?.[0];
    if (f && !importBusy()) checkFile(f);
  });

  if (file) checkFile(file);
  draw();
  return { close };
}

// A compact status line for an import running in the background (Models, onboarding).
export function importStripHTML() {
  const st = S.import;
  if (!st) return '';
  const m = st.match || {};
  const nm = esc(m.modelName || st.source || 'model');
  if (active(st)) {
    const p = st.total ? st.done / st.total : 0;
    return `<div class="imp-strip">${icon('hardDrive', 18)}<span class="grow">${st.phase === 'verifying' ? 'Checking' : 'Importing'} ${nm}… ${Math.floor(p * 100)}%</span>
      <button class="btn btn-sm btn-outline" data-show-import>Show</button></div>`;
  }
  if (st.phase === 'error') return `<div class="imp-strip err">${icon('alert', 18)}<span class="grow">Import of ${nm} failed: ${esc(st.error || '')}</span>
      <button class="btn btn-sm btn-outline" data-show-import>Details</button></div>`;
  return '';
}
