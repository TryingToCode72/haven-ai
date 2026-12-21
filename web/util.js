// Small helpers shared by the app.
import { icon } from './icons.js';
import { esc } from './md.js';

export { esc, icon };
export const $ = (sel, root = document) => root.querySelector(sel);
export const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

const TOKEN = document.querySelector('meta[name="haven-token"]').content;

export async function api(path, { method = 'GET', body, raw = false, signal } = {}) {
  const opts = { method, headers: { 'X-Haven-Token': TOKEN }, signal };
  if (body instanceof FormData) opts.body = body;
  else if (body !== undefined) { opts.body = JSON.stringify(body); opts.headers['Content-Type'] = 'application/json'; }
  const r = await fetch('/api/' + path, opts);
  if (raw) return r;
  let data = null;
  try { data = await r.json(); } catch { /* empty */ }
  if (!r.ok) throw new Error((data && data.error) || `Request failed (${r.status})`);
  return data;
}
export const token = TOKEN;

export function fmtBytes(n) {
  if (!n) return '0 GB';
  if (n >= 1e9) return (n / 1e9).toFixed(n >= 1e10 ? 0 : 1) + ' GB';
  if (n >= 1e6) return Math.round(n / 1e6) + ' MB';
  return Math.max(1, Math.round(n / 1e3)) + ' KB';
}
export function fmtDuration(s) {
  s = Math.max(0, Math.round(s));
  if (s < 60) return s + 's';
  const m = Math.floor(s / 60);
  if (m < 60) return m + ' min' + (s % 60 && m < 10 ? ' ' + (s % 60) + 's' : '');
  return Math.floor(m / 60) + ' h ' + (m % 60) + ' min';
}
export function fmtWhen(ms) {
  const d = new Date(ms), now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  if (sameDay) return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  return d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' });
}
export function groupLabel(ms) {
  const d = new Date(ms); const now = new Date();
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (ms >= start) return 'Today';
  if (ms >= start - 864e5) return 'Yesterday';
  if (ms >= start - 7 * 864e5) return 'Previous 7 days';
  if (ms >= start - 30 * 864e5) return 'Previous 30 days';
  return d.toLocaleDateString([], { month: 'long', year: 'numeric' });
}

// ---------- toasts ----------
export function toast(msg, ico = 'check') {
  let box = $('.toasts');
  if (!box) { box = document.createElement('div'); box.className = 'toasts'; box.setAttribute('role', 'status'); document.body.append(box); }
  const t = document.createElement('div');
  t.className = 'toast';
  t.innerHTML = icon(ico, 16) + '<span>' + esc(msg) + '</span>';
  box.append(t);
  setTimeout(() => { t.classList.add('out'); setTimeout(() => t.remove(), 260); }, 2200);
}

// ---------- tooltips (for any element with data-tip) ----------
let tipEl, tipTimer;
export function initTooltips() {
  tipEl = document.createElement('div');
  tipEl.className = 'tip';
  tipEl.setAttribute('role', 'tooltip');
  document.body.append(tipEl);
  const hide = () => { clearTimeout(tipTimer); tipEl.classList.remove('show'); };
  document.addEventListener('pointerover', e => {
    const t = e.target.closest('[data-tip]');
    if (!t) return hide();
    clearTimeout(tipTimer);
    tipTimer = setTimeout(() => {
      if (!t.isConnected) return;
      const k = t.dataset.key ? `<kbd>${esc(t.dataset.key)}</kbd>` : '';
      tipEl.innerHTML = esc(t.dataset.tip) + k;
      const r = t.getBoundingClientRect();
      tipEl.style.left = '0px'; tipEl.style.top = '0px';
      tipEl.classList.add('show');
      const tr = tipEl.getBoundingClientRect();
      let x = r.left + r.width / 2 - tr.width / 2;
      x = Math.max(8, Math.min(window.innerWidth - tr.width - 8, x));
      let y = t.dataset.tipPos === 'top' || r.bottom + tr.height + 10 > window.innerHeight ? r.top - tr.height - 8 : r.bottom + 8;
      tipEl.style.left = x + 'px'; tipEl.style.top = y + 'px';
    }, 450);
  });
  document.addEventListener('pointerdown', hide, true);
  document.addEventListener('keydown', hide, true);
  window.addEventListener('blur', hide);
}

// ---------- popup menus ----------
let openMenu = null;
export function closeMenu() {
  if (!openMenu) return;
  openMenu.el.remove();
  openMenu.anchor?.setAttribute('aria-expanded', 'false');
  const a = openMenu.anchor; openMenu = null;
  if (a && document.activeElement === document.body) a.focus();
}
// items: [{label, icon, act, danger, sep, html}]
export function showMenu(anchor, items, { cls = '', align = 'left', above = false } = {}) {
  if (openMenu && openMenu.anchor === anchor) return closeMenu();
  closeMenu();
  const el = document.createElement('div');
  el.className = 'menu ' + cls;
  el.setAttribute('role', 'menu');
  for (const it of items) {
    if (it.sep) { el.insertAdjacentHTML('beforeend', '<div class="menu-sep"></div>'); continue; }
    if (it.label && it.header) { el.insertAdjacentHTML('beforeend', `<div class="menu-label">${esc(it.label)}</div>`); continue; }
    const b = document.createElement('button');
    b.className = it.html ? (it.cls || 'model-opt') : 'menu-item' + (it.danger ? ' danger' : '');
    b.setAttribute('role', 'menuitem');
    b.innerHTML = it.html || ((it.icon ? icon(it.icon, 16) : '') + `<span>${esc(it.label)}</span>`);
    b.onclick = e => { e.stopPropagation(); closeMenu(); it.act?.(); };
    el.append(b);
  }
  document.body.append(el);
  const r = anchor.getBoundingClientRect(), mr = el.getBoundingClientRect();
  let x = align === 'right' ? r.right - mr.width : r.left;
  x = Math.max(8, Math.min(window.innerWidth - mr.width - 8, x));
  let y = above || r.bottom + mr.height + 8 > window.innerHeight ? r.top - mr.height - 6 : r.bottom + 6;
  el.style.left = x + 'px'; el.style.top = Math.max(8, y) + 'px';
  if (above || y < r.top) el.style.transformOrigin = 'bottom left';
  anchor.setAttribute('aria-expanded', 'true');
  openMenu = { el, anchor };
  el.querySelector('button')?.focus({ preventScroll: true });
  el.addEventListener('keydown', e => {
    const btns = [...el.querySelectorAll('button')];
    const i = btns.indexOf(document.activeElement);
    if (e.key === 'ArrowDown') { e.preventDefault(); btns[(i + 1) % btns.length]?.focus(); }
    if (e.key === 'ArrowUp') { e.preventDefault(); btns[(i - 1 + btns.length) % btns.length]?.focus(); }
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeMenu(); }
    if (e.key === 'Tab') closeMenu();
  });
}
document.addEventListener('pointerdown', e => { if (openMenu && !openMenu.el.contains(e.target) && !openMenu.anchor.contains(e.target)) closeMenu(); });
window.addEventListener('resize', closeMenu);

// ---------- dialogs ----------
const dialogStack = [];
export function openDialog(html, { cls = '', onClose, label = 'Dialog' } = {}) {
  closeMenu();
  const scrim = document.createElement('div');
  scrim.className = 'scrim';
  scrim.innerHTML = `<div class="dialog ${cls}" role="dialog" aria-modal="true" aria-label="${esc(label)}">${html}</div>`;
  const prevFocus = document.activeElement;
  document.body.append(scrim);
  const dlg = scrim.firstElementChild;
  const close = () => {
    const i = dialogStack.indexOf(entry);
    if (i < 0) return;
    dialogStack.splice(i, 1);
    scrim.remove();
    onClose?.();
    prevFocus?.focus?.({ preventScroll: true });
  };
  const entry = { scrim, dlg, close };
  dialogStack.push(entry);
  scrim.addEventListener('pointerdown', e => { if (e.target === scrim) close(); });
  dlg.addEventListener('click', e => { if (e.target.closest('[data-close]')) close(); });
  dlg.addEventListener('keydown', e => {
    if (e.key === 'Escape') { e.stopPropagation(); close(); }
    if (e.key === 'Tab') {
      const f = [...dlg.querySelectorAll('button:not(:disabled), input, textarea, select, [tabindex="0"]')].filter(x => x.offsetParent);
      if (!f.length) return;
      if (e.shiftKey && document.activeElement === f[0]) { e.preventDefault(); f[f.length - 1].focus(); }
      else if (!e.shiftKey && document.activeElement === f[f.length - 1]) { e.preventDefault(); f[0].focus(); }
    }
  });
  setTimeout(() => (dlg.querySelector('[autofocus]') || dlg.querySelector('input, textarea, button:not([data-close])'))?.focus({ preventScroll: true }), 30);
  return { dlg, close };
}
export const anyDialogOpen = () => dialogStack.length > 0;
export function closeTopDialog() { dialogStack[dialogStack.length - 1]?.close(); }

export function confirmDialog({ title, body, ok = 'Delete', danger = true }) {
  return new Promise(res => {
    let done = false;
    const { dlg, close } = openDialog(`
      <div class="dialog-head"><h2>${esc(title)}</h2></div>
      <div class="dialog-body"><p>${esc(body)}</p></div>
      <div class="dialog-foot"><button class="btn btn-ghost" data-close>Cancel</button>
      <button class="btn ${danger ? 'btn-danger' : 'btn-primary'}" data-ok autofocus>${esc(ok)}</button></div>`,
      { label: title, onClose: () => { if (!done) res(false); } });
    dlg.querySelector('[data-ok]').onclick = () => { done = true; res(true); close(); };
  });
}

export function promptDialog({ title, label, value = '', ok = 'Save', multiline = false, hint = '' }) {
  return new Promise(res => {
    let done = false;
    const field = multiline
      ? `<textarea class="field" rows="4" autofocus>${esc(value)}</textarea>`
      : `<input class="field" value="${esc(value)}" autofocus>`;
    const { dlg, close } = openDialog(`
      <div class="dialog-head"><h2>${esc(title)}</h2></div>
      <div class="dialog-body"><label class="sr">${esc(label)}</label>${field}${hint ? `<p style="margin-top:10px;font-size:.9em">${esc(hint)}</p>` : ''}</div>
      <div class="dialog-foot"><button class="btn btn-ghost" data-close>Cancel</button><button class="btn btn-primary" data-ok>${esc(ok)}</button></div>`,
      { label: title, onClose: () => { if (!done) res(null); } });
    const inp = dlg.querySelector('input, textarea');
    const submit = () => { const v = inp.value.trim(); if (!v) return inp.focus(); done = true; res(v); close(); };
    dlg.querySelector('[data-ok]').onclick = submit;
    inp.addEventListener('keydown', e => { if (e.key === 'Enter' && (!multiline || e.ctrlKey)) { e.preventDefault(); submit(); } });
    setTimeout(() => { inp.focus(); if (!multiline) inp.select(); }, 40);
  });
}

export async function copyText(t) {
  try { await navigator.clipboard.writeText(t); }
  catch {
    const ta = document.createElement('textarea'); ta.value = t; document.body.append(ta); ta.select();
    document.execCommand('copy'); ta.remove();
  }
}

export const isMac = false;
export const modKey = 'Ctrl';
