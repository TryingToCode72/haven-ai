// Markdown rendering: marked + KaTeX maths + highlight.js, sanitised with DOMPurify.
import { icon } from './icons.js';

const { marked, DOMPurify, hljs, katex } = window;

export function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

const hlCache = new Map();
function highlight(code, lang) {
  const key = lang + '\u0000' + code;
  if (hlCache.has(key)) return hlCache.get(key);
  let html;
  try {
    html = lang && hljs.getLanguage(lang) ? hljs.highlight(code, { language: lang, ignoreIllegals: true }).value
      : code.length < 20000 ? hljs.highlightAuto(code).value : esc(code);
  } catch { html = esc(code); }
  if (hlCache.size > 300) hlCache.clear();
  hlCache.set(key, html);
  return html;
}

function renderMath(tex, display) {
  try {
    return katex.renderToString(tex, { displayMode: display, throwOnError: false, output: 'html', strict: false });
  } catch { return esc(tex); }
}

// $$...$$, \[...\] (block) and $...$, \(...\) (inline) maths
const mathBlock = {
  name: 'mathBlock', level: 'block',
  start(src) { const m = src.match(/\$\$|\\\[/); return m ? m.index : undefined; },
  tokenizer(src) {
    const m = /^\$\$([\s\S]+?)\$\$/.exec(src) || /^\\\[([\s\S]+?)\\\]/.exec(src);
    if (m) return { type: 'mathBlock', raw: m[0], text: m[1].trim() };
  },
  renderer(t) { return `<div class="math-block">${renderMath(t.text, true)}</div>`; },
};
const mathInline = {
  name: 'mathInline', level: 'inline',
  start(src) { const m = src.match(/\$|\\\(/); return m ? m.index : undefined; },
  tokenizer(src) {
    let m = /^\$\$([^$]+?)\$\$/.exec(src);
    if (m) return { type: 'mathInline', raw: m[0], text: m[1].trim(), display: true };
    m = /^\\\(([\s\S]+?)\\\)/.exec(src);
    if (m) return { type: 'mathInline', raw: m[0], text: m[1].trim() };
    // $x$ but not prices like $5 or $5 and $6
    m = /^\$(?!\s)((?:\\\$|[^$\n])+?)(?<!\s)\$(?![0-9A-Za-z])/.exec(src);
    if (m && !/[-,–]\s*$/.test(m[1])) return { type: 'mathInline', raw: m[0], text: m[1] };
  },
  renderer(t) { return renderMath(t.text, !!t.display); },
};

const renderer = {
  code({ text, lang }) {
    const l = (lang || '').trim().split(/\s+/)[0].toLowerCase();
    return `<div class="code-block"><div class="code-head"><span class="lang">${esc(l || 'text')}</span>` +
      `<span class="code-acts">${['html', 'svg', 'xml'].includes(l) ? `<button class="btn btn-ghost btn-sm" data-act="preview-code">${icon('eye', 14)}<span>Preview</span></button>` : ''}` +
      `<button class="btn btn-ghost btn-sm" data-act="copy-code">${icon('copy', 14)}<span>Copy</span></button></span></div>` +
      `<pre><code class="hljs">${highlight(text, l)}</code></pre></div>`;
  },
  table(token) {
    // default rendering wrapped in a scroll box
    return '<div class="table-wrap">' + marked.Renderer.prototype.table.call(this, token) + '</div>';
  },
  // Raw HTML from the model is shown as text, never run.
  html({ text }) { return esc(text); },
  link({ href, title, tokens }) {
    const text = this.parser.parseInline(tokens);
    return `<a href="${esc(href)}"${title ? ` title="${esc(title)}"` : ''} data-ext="1">${text}</a>`;
  },
};

marked.use({ gfm: true, breaks: false, extensions: [mathBlock, mathInline], renderer });

const purifyCfg = {
  ADD_ATTR: ['data-act', 'data-ext', 'aria-hidden', 'target'],
  FORBID_TAGS: ['style', 'form', 'input', 'button', 'iframe', 'object', 'embed'],
};
const RTL = /[\u0590-\u08FF]/;

// The model may still be typing: close an unfinished code fence so it renders.
function closeOpenFence(src) {
  const fences = src.match(/^\s*(```|~~~)/gm);
  if (fences && fences.length % 2 === 1) src += '\n```';
  return src;
}

export function renderMarkdown(src, { streaming = false } = {}) {
  if (!src) return '';
  let text = streaming ? closeOpenFence(src) : src;
  let html = marked.parse(text);
  html = DOMPurify.sanitize(html, { ...purifyCfg, ADD_TAGS: ['button'], FORBID_TAGS: purifyCfg.FORBID_TAGS.filter(t => t !== 'button') });
  if (RTL.test(src)) {
    html = html.replace(/<(p|li|h[1-6]|blockquote|td|th)>/g, '<$1 dir="auto">');
  }
  return html;
}

export function plainToHtml(s) {
  return esc(s);
}
