// The page where people read and sign a document.
const $ = (id) => document.getElementById(id), D = JSON.parse($('data').textContent), T = D.t;
const el = (tag, o = {}, ...kids) => { const e = Object.assign(document.createElement(tag), o); e.append(...kids); return e; };
const post = (path, v) => fetch(D.base + path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(v), keepalive: path === '/seen' });

// ── the pages ──
const pages = [], box = $('pages'); let zoom = 1;
const wide = () => { box.style.width = zoom * 100 + '%'; };
$('plus').onclick = () => { zoom = Math.min(3, zoom + .25); wide(); draw(); };
$('less').onclick = () => { zoom = Math.max(.5, zoom - .25); wide(); draw(); };
const paint = async (p) => {
  const w = Math.min(3000, Math.round(p.box.clientWidth * Math.min(2, devicePixelRatio || 1)));
  if (!w || p.w === w || p.busy) return;
  p.busy = true;
  try {
    const v = p.page.getViewport({ scale: w / p.size.width }), c = el('canvas', { width: Math.round(v.width), height: Math.round(v.height) });
    await p.page.render({ canvas: c, viewport: v }).promise;
    p.box.querySelector('canvas')?.remove(); p.box.prepend(c); p.w = w;
  } finally { p.busy = false; }
};
const draw = () => { for (const p of pages) if (p.near) paint(p); };
addEventListener('resize', () => { clearTimeout(draw.t); draw.t = setTimeout(draw, 200); });
const near = new IntersectionObserver((l) => { for (const x of l) { const p = pages[x.target.dataset.n - 1]; p.near = x.isIntersecting; if (p.near) paint(p); else if (p.w) { p.box.querySelector('canvas')?.remove(); p.w = 0; } } }, { rootMargin: '900px 0px' });
const seen = new IntersectionObserver((l) => { for (const x of l) pages[x.target.dataset.n - 1].part = x.intersectionRect.height; }, { threshold: [0, .1, .25, .5, .75, 1] });

async function load() { try {
  const lib = await import('/pdfjs/pdf.min.mjs');
  lib.GlobalWorkerOptions.workerSrc = '/pdfjs/pdf.worker.min.mjs';
  const pdf = await lib.getDocument({ url: D.file, isEvalSupported: false, cMapUrl: '/pdfjs/cmaps/', cMapPacked: true, standardFontDataUrl: '/pdfjs/standard_fonts/', wasmUrl: '/pdfjs/wasm/', iccUrl: '/pdfjs/iccs/' }).promise;
  for (let n = 1; n <= pdf.numPages; n++) {
    const page = await pdf.getPage(n), size = page.getViewport({ scale: 1 }), b = el('section', { className: 'page' });
    b.dataset.n = n; b.style.aspectRatio = size.width + '/' + size.height; b.style.containerType = 'inline-size'; b.setAttribute('aria-label', `${T.page} ${n} ${T.of} ${pdf.numPages}`);
    pages.push({ page, size, box: b, near: false, part: 0, w: 0, time: 0 }); box.append(b);
    near.observe(b); seen.observe(b);
    page.getTextContent().then((c) => b.append(el('div', { className: 'words', textContent: c.items.map((i) => i.str + (i.hasEOL ? '\n' : '')).join('') }))).catch(() => 0); // for people who listen to the page
  }
  $('load').remove();
  places();
} catch (e) {
  console.warn(e); if ($('load')) $('load').textContent = T.broken;
} }
document.head.append(el('style', { textContent: '.words{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%);white-space:pre-wrap}' }));

// ── how long somebody reads ──
{
  const key = crypto.getRandomValues(new Uint8Array(12)).reduce((a, x) => a + x.toString(16).padStart(2, '0'), '');
  let secs = 0, told = false, by = {};
  const tell = (more = {}) => { post('/seen', { key, s: secs, pages: by, ...more }).catch(() => 0); secs = 0; by = {}; told = true; };
  setInterval(() => {
    if (document.visibilityState !== 'visible' || !pages.length) return;
    secs++; const p = pages.reduce((a, x) => x.part > a.part ? x : a); if (p.part) { const n = p.box.dataset.n; by[n] = (by[n] || 0) + 1; }
    if (!told && secs >= 2 || secs >= 15) tell();
  }, 1000);
  addEventListener('pagehide', () => { if (told && secs) tell(); });
  $('save')?.addEventListener('click', () => tell({ got: true }));
}

// ── the places ──
const val = {}, item = {}; let sign = '', short = '';
const mine = [...D.marks].sort((a, b) => a.page - b.page || a.y - b.y || a.x - b.x);
const filled = (m) => m.kind === 'sign' ? !!sign : m.kind === 'initials' ? !!short : m.kind === 'date' ? true : !!(val[m.id] || '').trim();
const left = () => mine.filter((m) => (m.need || m.kind === 'sign' || m.kind === 'initials') && !filled(m));
let info, next, end;

function places() {
  if (!D.open) return;
  for (const m of mine) {
    const p = pages[m.page - 1]; if (!p) continue;
    const name = m.label || T['k_' + m.kind]; let e;
    if (m.kind === 'sign' || m.kind === 'initials') { e = el('button', { type: 'button', className: 'm', textContent: T['k_' + m.kind] }); e.onclick = () => pen(m.kind); }
    else if (m.kind === 'check') { const i = el('input', { type: 'checkbox' }); i.setAttribute('aria-label', name); i.onchange = () => { val[m.id] = i.checked ? 'yes' : ''; look(); }; e = el('span', { className: 'm tick' }, i); }
    else if (m.kind === 'choice') { e = el('select', { className: 'm' }, el('option', { value: '', textContent: T.choose }), ...m.options.map((o) => el('option', { value: o, textContent: o }))); e.onchange = () => { val[m.id] = e.value; look(); }; }
    else if (m.kind === 'date') { e = el('span', { className: 'm in', textContent: D.today }); }
    else { e = el(m.kind === 'text' && m.h > .03 ? 'textarea' : 'input', { className: 'm', maxLength: 1000, placeholder: name }); if (m.kind === 'name') { e.value = val[m.id] = D.name; e.autocomplete = 'name'; } e.oninput = () => { val[m.id] = e.value; look(); }; }
    if (!e.getAttribute('aria-label') && m.kind !== 'check') e.setAttribute('aria-label', name);
    e.title = name; Object.assign(e.style, { left: m.x * 100 + '%', top: m.y * 100 + '%', width: m.w * 100 + '%', height: m.h * 100 + '%' });
    p.box.append(e); item[m.id] = e;
  }
  info = el('p'); info.setAttribute('role', 'status');
  next = el('button', { type: 'button', className: 'b', textContent: T.start }); end = el('button', { type: 'button', className: 'b go', textContent: D.does === 'approve' ? T.approve : T.finish });
  const no = el('button', { type: 'button', className: 'b', textContent: T.decline });
  next.onclick = () => { next.textContent = T.next; jump(); }; end.onclick = finish; no.onclick = refuse;
  document.body.append(el('div', { className: 'bar' }, el('div', {}, info, no, next, end)));
  look();
}
function look() {
  const l = left();
  for (const m of mine) { const e = item[m.id]; if (e) { e.classList.toggle('in', filled(m)); if (filled(m)) e.classList.remove('miss'); } }
  info.textContent = !mine.length ? '' : l.length ? `${l.length} ${T.left}` : T.all_in; next.hidden = !l.length;
}
function jump() {
  const m = left()[0]; if (!m) return;
  const e = item[m.id]; e.scrollIntoView({ block: 'center', inline: 'center', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
  (m.kind === 'check' ? e.firstChild : e).focus({ preventScroll: true });
}

function dialog(title, ...kids) {
  const d = el('dialog', {}, el('h2', { textContent: title }), ...kids);
  d.setAttribute('aria-label', title); d.onclose = () => d.remove(); document.body.append(d); d.showModal(); return d;
}
const btn = (t, f, c = 'b') => { const b = el('button', { type: 'button', className: c, textContent: t }); b.onclick = f; return b; };

// The picture is cut to what was drawn, so that it fills its place.
function cut(c) {
  const g = c.getContext('2d'), { data, width: w, height: h } = g.getImageData(0, 0, c.width, c.height); let a = w, b = h, x = -1, y = -1;
  for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) if (data[(j * w + i) * 4 + 3] > 8) { if (i < a) a = i; if (i > x) x = i; if (j < b) b = j; if (j > y) y = j; }
  if (x < 0) return '';
  a = Math.max(0, a - 6); b = Math.max(0, b - 6); x = Math.min(w, x + 7); y = Math.min(h, y + 7);
  const o = el('canvas', { width: x - a, height: y - b }); o.getContext('2d').drawImage(c, -a, -b); return o.toDataURL('image/png');
}
const written = (t, w, h, font, size) => {
  const c = el('canvas', { width: w, height: h }), g = c.getContext('2d'); g.fillStyle = '#0f172a'; g.textBaseline = 'middle';
  do { g.font = font.replace('$', size); size -= 4; } while (g.measureText(t).width > w - 40 && size > 12);
  g.fillText(t, 20, h / 2); return c;
};
const script = 'italic $px "Segoe Script","Bradley Hand","Snell Roundhand","Brush Script MT","Dancing Script",cursive';

function pen(kind) {
  const small = kind === 'initials', c = el('canvas', { className: 'pad', width: 1200, height: 400 }), g = c.getContext('2d'); let on = false, any = false, last;
  c.setAttribute('aria-label', T[small ? 'initials_h' : 'sign_h']); g.lineWidth = 7; g.lineCap = g.lineJoin = 'round'; g.strokeStyle = g.fillStyle = '#0f172a';
  const at = (e) => { const r = c.getBoundingClientRect(); return [(e.clientX - r.left) * c.width / r.width, (e.clientY - r.top) * c.height / r.height]; };
  c.onpointerdown = (e) => { if (how() !== 'draw') return; on = any = true; last = at(e); c.setPointerCapture(e.pointerId); g.beginPath(); g.arc(...last, 3.5, 0, 7); g.fill(); };
  c.onpointermove = (e) => { if (!on) return; const p = at(e); g.beginPath(); g.moveTo(...last); g.lineTo(...p); g.stroke(); last = p; };
  c.onpointerup = c.onpointercancel = () => { on = false; };
  const clear = () => { g.clearRect(0, 0, c.width, c.height); any = false; };
  const pick = (v, on) => { const i = el('input', { type: 'radio', name: 'how', value: v, checked: on }); i.onchange = () => show(); return el('label', {}, i, T[v]); };
  const ways = el('div', { className: 'how' }, pick('draw', true), pick('type', false)), how = () => ways.querySelector(':checked').value;
  const name = el('input', { value: small ? D.name.split(/\s+/).map((x) => x[0] || '').join('').slice(0, 4) : D.name, maxLength: 80 }), line = el('label', { className: 'l', hidden: true }, T.type_help, name), help = el('p', { textContent: T.draw_help });
  const typed = () => { clear(); if (name.value.trim()) { g.drawImage(written(name.value.trim(), 1200, 400, script, 170), 0, 0); any = true; } };
  const show = () => { const t = how() === 'type'; line.hidden = !t; help.hidden = t; if (t) typed(); else clear(); };
  name.oninput = typed;
  const wrong = el('p', { className: 'bad', hidden: true, textContent: T[small ? 'need_initials' : 'need_sign'] }); wrong.setAttribute('role', 'alert');
  const wipe = btn(T.clear, () => { clear(); name.value = ''; }); wipe.classList.add('l1');
  const d = dialog(T[small ? 'initials_h' : 'sign_h'], ways, help, line, c, wrong, el('div', { className: 'acts' }, wipe, btn(T.cancel, () => d.close()), btn(T.save, () => {
    const v = any ? cut(c) : ''; if (!v) { wrong.hidden = false; return; }
    if (small) short = v; else sign = v;
    for (const m of mine) if (m.kind === kind && item[m.id]) { const i = el('img', { src: v, alt: T['k_' + kind] }); item[m.id].replaceChildren(i); }
    d.close(); look(); d.after?.();
  }, 'b go')));
  return d;
}

async function send(path, v, wrong, b) {
  b.disabled = true; wrong.hidden = true;
  try {
    const r = await post(path, v), j = await r.json().catch(() => ({}));
    if (r.ok) { location.replace(D.base); return; }
    wrong.textContent = j.error?.message || T.net; const e = item[j.error?.field]; if (e) e.classList.add('miss');
  } catch { wrong.textContent = T.net; }
  wrong.hidden = false; b.disabled = false;
}

function finish() {
  const l = left();
  if (l.length) { for (const m of l) item[m.id]?.classList.add('miss'); info.textContent = T.need_all; jump(); return; }
  if (D.does === 'sign' && !sign) { pen('sign').after = finish; return; } // a document without a place for it
  const yes = el('input', { type: 'checkbox' }), wrong = el('p', { className: 'bad', hidden: true }); wrong.setAttribute('role', 'alert');
  const kids = [el('label', { className: 'agree' }, yes, el('span', { textContent: D.does === 'sign' ? T.agree : T.agree_approve }))];
  if (sign && D.does === 'sign') kids.unshift(el('img', { src: sign, alt: T.sign_h, style: 'display:block;max-width:240px;max-height:90px;margin:0 0 16px' }));
  const go = btn(D.does === 'sign' ? T.finish : T.approve, () => {
    if (!yes.checked) { wrong.textContent = T.need_agree; wrong.hidden = false; return; }
    const pics = {};
    for (const m of mine) { // letters that the file cannot hold are sent as a picture too
      const v = val[m.id] || '';
      if ((m.kind === 'text' || m.kind === 'name' || m.kind === 'choice') && [...v].some((c) => { const n = c.codePointAt(0); return n >= 0x590 && n < 0x1E00 || n >= 0x2E80; })) pics[m.id] = cut(written(v.replace(/\s+/g, ' '), 1800, 160, '$px system-ui,"Noto Sans Arabic","Noto Naskh Arabic",sans-serif', 90));
    }
    send('/done', { hash: D.hash, values: val, pics, signature: sign, initials: short, agree: true }, wrong, go);
  }, 'b go');
  const d = dialog(D.does === 'sign' ? T.agree_h : T.approve, ...kids, wrong, el('div', { className: 'acts' }, btn(T.cancel, () => d.close()), go));
}
function refuse() {
  const why = el('textarea', { rows: 3, maxLength: 1000 }), wrong = el('p', { className: 'bad', hidden: true }); wrong.setAttribute('role', 'alert');
  const go = btn(T.decline, () => send('/decline', { reason: why.value }, wrong, go), 'b go');
  const d = dialog(T.decline_h, el('p', { textContent: T.decline_t }), el('label', { className: 'l' }, `${T.reason} (${T.optional})`, why), wrong, el('div', { className: 'acts' }, btn(T.cancel, () => d.close()), go));
}

load();
