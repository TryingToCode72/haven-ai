// Answer styles, reading answers aloud, HTML previews and printing.
import { $, api, esc, icon, toast, openDialog } from './util.js';
import { S } from './app.js';

export const STYLES = [
  { id: '', label: 'Normal', icon: 'message', desc: 'Balanced answers, the default.' },
  { id: 'concise', label: 'Concise', icon: 'zap', desc: 'Short and to the point.' },
  { id: 'explanatory', label: 'Explanatory', icon: 'bookOpen', desc: 'Step by step, like a teacher.' },
  { id: 'formal', label: 'Formal', icon: 'feather', desc: 'Polished, for business writing.' },
  { id: 'simple', label: 'Simple', icon: 'languages', desc: 'Plain words and short sentences.' },
];
export const styleOf = id => STYLES.find(s => s.id === (id || '')) || STYLES[0];

// ---------- read aloud (Windows voices, offline) ----------
const synth = window.speechSynthesis;
export const canSpeak = () => !!synth && voices().length > 0;
let voiceList = [];
export function voices() {
  if (!synth) return [];
  if (!voiceList.length) voiceList = synth.getVoices().filter(v => v.localService !== false || !/online/i.test(v.name));
  return voiceList;
}
synth?.addEventListener?.('voiceschanged', () => { voiceList = []; window.dispatchEvent(new CustomEvent('haven:voices')); });

// Markdown to something that sounds right when read out.
function speakable(md) {
  return md
    .replace(/```[\s\S]*?```/g, ' (code block) ')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\$\$[\s\S]*?\$\$/g, ' (formula) ')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s*[-*+]\s+/gm, '')
    .replace(/^\s*#+\s*/gm, '')
    .replace(/^\s*\|?[-:| ]+\|?\s*$/gm, '')
    .replace(/\|/g, ', ')
    .replace(/[*_~>#]+/g, '')
    .replace(/\n{2,}/g, '.\n')
    .trim();
}
function guessLang(text) {
  if (/[\u0590-\u05FF]/.test(text)) return 'he';
  if (/[\u0600-\u06FF]/.test(text)) return 'ar';
  if (/[\u0400-\u04FF]/.test(text)) return 'ru';
  if (/[\u4E00-\u9FFF]/.test(text)) return 'zh';
  return (navigator.language || 'en').slice(0, 2);
}
function pickVoice(text) {
  const vs = voices();
  if (S.settings.voice) { const v = vs.find(x => x.name === S.settings.voice); if (v) return v; }
  const lang = guessLang(text);
  return vs.find(v => v.lang?.toLowerCase().startsWith(lang) && v.default) || vs.find(v => v.lang?.toLowerCase().startsWith(lang))
    || vs.find(v => v.default) || vs[0];
}

let speakingId = null;
export const speakingNow = () => speakingId;
export function stopSpeaking() {
  if (!synth) return;
  speakingId = null;
  synth.cancel();
  window.dispatchEvent(new CustomEvent('haven:speech'));
}
// speak reads a message; calling it again for the same message stops.
export function speak(id, md) {
  if (!synth) return;
  if (speakingId === id) return stopSpeaking();
  synth.cancel();
  const text = speakable(md);
  if (!text) return;
  const v = pickVoice(text);
  if (!v) { toast('No voices are installed. Add one in Windows Settings > Time & language > Speech.', 'alert'); return; }
  // long answers are read sentence by sentence: some voices stop after a few thousand characters
  const parts = text.match(/[^.!?。\n]+[.!?。]?\s*/g) || [text];
  const chunks = [];
  let cur = '';
  for (const p of parts) { if ((cur + p).length > 220 && cur) { chunks.push(cur); cur = ''; } cur += p; }
  if (cur.trim()) chunks.push(cur);
  speakingId = id;
  chunks.forEach((c, i) => {
    const u = new SpeechSynthesisUtterance(c);
    u.voice = v; u.lang = v.lang; u.rate = S.settings.voiceRate || 1;
    if (i === chunks.length - 1) u.onend = () => { if (speakingId === id) { speakingId = null; window.dispatchEvent(new CustomEvent('haven:speech')); } };
    u.onerror = () => { if (speakingId === id && i === chunks.length - 1) stopSpeaking(); };
    synth.speak(u);
  });
  window.dispatchEvent(new CustomEvent('haven:speech'));
}

// ---------- previews of HTML and SVG from answers ----------
export const previewable = lang => ['html', 'svg', 'xml'].includes(lang);
export async function openPreview(code, lang) {
  let id;
  try { ({ id } = await api('preview', { method: 'POST', body: { html: code, lang } })); }
  catch (e) { toast(e.message, 'alert'); return; }
  const { dlg } = openDialog(`
    <div class="dialog-head"><h2>Preview</h2>
      <div class="seg pv-size" role="radiogroup" aria-label="Preview width">
        <button role="radio" aria-checked="true" data-w="100%">${icon('monitor', 15)}Desktop</button>
        <button role="radio" aria-checked="false" data-w="390px">${icon('phone', 15)}Phone</button></div>
      <button class="icon-btn" data-reload data-tip="Run again" aria-label="Run again">${icon('refresh')}</button>
      <button class="icon-btn" data-close aria-label="Close">${icon('x')}</button></div>
    <div class="pv-stage"><iframe class="pv-frame" sandbox="allow-scripts allow-forms" src="/preview/${esc(id)}" title="Preview of the code"></iframe></div>
    <div class="pv-note">${icon('shield', 14)}Runs in a sealed box: it can't reach your files, your chats or the internet.</div>`,
    { cls: 'preview-dlg', label: 'Preview' });
  dlg.addEventListener('click', e => {
    const b = e.target.closest('button'); if (!b) return;
    if (b.dataset.w) {
      dlg.querySelectorAll('[data-w]').forEach(x => x.setAttribute('aria-checked', x === b));
      $('.pv-frame', dlg).style.width = b.dataset.w;
    }
    if (b.hasAttribute('data-reload')) { const f = $('.pv-frame', dlg); f.src = f.src; }
  });
}

// ---------- print or save a chat as PDF ----------
export function printChat() {
  const sc = $('.scroller');
  if (sc && S.chat) {
    let h = $('.print-head', sc);
    if (!h) { h = document.createElement('div'); h.className = 'print-head'; sc.prepend(h); }
    h.innerHTML = `<b>${esc(S.chat.title || 'Chat')}</b><small>Haven · ${esc(new Date().toLocaleString([], { dateStyle: 'long', timeStyle: 'short' }))}</small>`;
  }
  document.body.classList.add('printing');
  const done = () => { document.body.classList.remove('printing'); window.removeEventListener('afterprint', done); };
  window.addEventListener('afterprint', done);
  // let the print layout settle before the dialog takes a snapshot
  requestAnimationFrame(() => requestAnimationFrame(() => { window.print(); setTimeout(done, 1500); }));
}
