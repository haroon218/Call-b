/* Pop-ups, slide-ins and bars. Loaded only on pages that show one. Texts are always text, never code. */
(function () {
  'use strict';
  var W = window, D = document;
  if (W.__sybox) return;
  var CSS = ':host{all:initial}*{box-sizing:border-box;margin:0}' +
    '.b{font:16px/1.5 var(--f);color:var(--ink);background:var(--bg);-webkit-font-smoothing:antialiased}' +
    '.back{position:fixed;inset:0;background:rgba(9,16,34,.55);display:grid;place-items:center;padding:16px;overflow:auto;animation:in .18s ease-out}' +
    '.middle{position:relative;width:min(480px,100%);border-radius:14px;box-shadow:0 24px 80px rgba(5,10,30,.35);overflow:hidden;animation:up .24s cubic-bezier(.2,.8,.3,1)}' +
    '.middle.pic{width:min(760px,100%);display:grid;grid-template-columns:1fr 1.15fr}' +
    '.corner{position:fixed;right:20px;bottom:20px;width:min(360px,calc(100vw - 32px));max-height:calc(100vh - 40px);overflow:auto;border-radius:12px;border:1px solid var(--line);box-shadow:0 16px 50px rgba(5,10,30,.22);animation:up .28s cubic-bezier(.2,.8,.3,1)}.corner.left{right:auto;left:20px}' +
    '.top,.bottom{position:fixed;left:0;right:0;display:flex;gap:10px 18px;align-items:center;justify-content:center;flex-wrap:wrap;padding:11px 56px 11px 20px;background:var(--a);color:var(--on);animation:in .2s}.top{top:0}.bottom{bottom:0}' +
    '.in{padding:30px 28px 26px;display:grid;gap:12px;align-content:center}.corner .in{padding:22px 20px 20px}' +
    'h2{font:650 24px/1.25 var(--f);letter-spacing:-.01em;padding-right:26px}.corner h2{font-size:18px}p{white-space:pre-line;color:var(--soft)}.top p,.bottom p,.top b,.bottom b{color:inherit}' +
    'img{display:block;width:100%;height:100%;object-fit:cover;min-height:160px;max-height:520px}.corner img,.middle.stack img{height:auto;max-height:200px}' +
    'form{display:grid;gap:10px;margin-top:4px}label{display:grid;gap:4px;font:500 13.5px/1.4 var(--f)}input,textarea{font:16px/1.4 var(--f);padding:11px 12px;border:1px solid var(--edge);border-radius:8px;width:100%;background:var(--field);color:var(--ink);min-height:44px}' +
    'input:focus-visible,textarea:focus-visible,button:focus-visible,a:focus-visible{outline:3px solid var(--a);outline-offset:2px}.top :focus-visible,.bottom :focus-visible{outline-color:var(--on)}' +
    '.yes{display:flex;gap:9px;align-items:flex-start;font-weight:400;color:var(--soft)}.yes input{width:18px;height:18px;min-height:0;flex:none;margin-top:1px;accent-color:var(--a)}' +
    '.go{font:600 16px/1.2 var(--f);min-height:46px;padding:12px 20px;border:0;border-radius:8px;background:var(--a);color:var(--on);cursor:pointer;text-decoration:none;display:inline-grid;place-items:center;text-align:center}.go:disabled{opacity:.6}.top .go,.bottom .go{background:var(--on);color:var(--a);min-height:36px;padding:8px 16px;font-size:14.5px}' +
    '.no{font:14px/1.4 var(--f);border:0;background:none;color:var(--soft);text-decoration:underline;cursor:pointer;padding:6px;justify-self:center}' +
    '.x{position:absolute;top:10px;right:10px;width:36px;height:36px;border:0;border-radius:50%;background:var(--bg);color:var(--soft);cursor:pointer;display:grid;place-items:center;font:22px/1 var(--f)}.top .x,.bottom .x{top:50%;transform:translateY(-50%);background:none;color:inherit}' +
    '.bad{color:var(--bad);font-size:14px}.code{font:700 22px/1.2 ui-monospace,Menlo,Consolas,monospace;letter-spacing:.06em;border:2px dashed var(--a);border-radius:9px;padding:13px;text-align:center;background:none;color:var(--ink);cursor:pointer;width:100%}.top .code,.bottom .code{width:auto;font-size:15px;padding:5px 11px;color:inherit;border-color:currentColor}' +
    '.t{display:flex;gap:8px;font-variant-numeric:tabular-nums}.t span{background:var(--field);border:1px solid var(--line);border-radius:7px;padding:7px 9px;font:650 18px/1 var(--f);min-width:46px;text-align:center}.t small{display:block;font:11px/1.2 var(--f);color:var(--soft);margin-top:4px}.top .t span,.bottom .t span{background:none;border:0;padding:0;min-width:0;font-size:15px}.top .t small,.bottom .t small{display:inline;color:inherit;margin-left:2px}' +
    '@keyframes in{from{opacity:0}}@keyframes up{from{opacity:0;transform:translateY(18px)}}@media(prefers-reduced-motion:reduce){*{animation:none!important}}' +
    '@media(max-width:560px){.middle.pic{grid-template-columns:1fr}.middle.pic img{height:170px}.back{place-items:end center;padding:0}.middle{border-radius:16px 16px 0 0;max-height:92vh;overflow:auto}.corner,.corner.left{left:12px;right:12px;bottom:12px;width:auto}.in{padding:24px 20px 22px}h2{font-size:21px}}';

  function el(tag, cls, text) { var e = D.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function money(n, cur) { return (cur ? cur + ' ' : '') + n.toLocaleString(undefined, { maximumFractionDigits: 2 }); }

  /* b: the box; o: {preview, cart, say(act), send(values, ok, no)} */
  function show(b, o) {
    var c = b.content, host = el('div'), root = host.attachShadow({ mode: 'open' }), bar = b.kind === 'top' || b.kind === 'bottom', box = el('div', 'b ' + b.kind + (c.left ? ' left' : '')), before = D.activeElement, clock = 0, over = false, back;
    try { var s = new CSSStyleSheet(); s.replaceSync(CSS); root.adoptedStyleSheets = [s]; } catch (e) { root.appendChild(el('style', '', CSS)); }
    var dark = c.look === 'dark' || c.look === 'auto' && matchMedia('(prefers-color-scheme:dark)').matches, v = { a: dark && !c.accent ? b.light : c.accent || b.accent, f: c.font === 'page' ? getComputedStyle(D.body).fontFamily : 'system-ui,-apple-system,"Segoe UI",Roboto,sans-serif', bg: dark ? '#141c30' : '#fff', ink: dark ? '#eef2fb' : '#131c33', soft: dark ? '#b4bfd6' : '#4b5670', line: dark ? '#2b3650' : '#dfe4ee', edge: dark ? '#4b587a' : '#aab4c8', field: dark ? '#1c2640' : '#fff', bad: dark ? '#ff9c9c' : '#b3261e' };
    v.on = lum(v.a) > .4 ? '#0d1526' : '#fff';
    for (var k in v) box.style.setProperty('--' + k, v[k]);
    host.style.cssText = 'position:fixed;z-index:2147482000;top:0;left:0;width:0;height:0';
    host.id = 'sy-box';

    function shut(why) { if (over) return; over = true; clearInterval(clock); D.removeEventListener('keydown', keys, true); host.remove(); if (b.kind === 'middle' && before && before.focus) before.focus({ preventScroll: true }); if (why) o.say(why); if (o.gone) o.gone(); }
    function keys(e) {
      if (e.key === 'Escape') { if (b.kind === 'middle' || root.activeElement) shut('closed'); return; }
      if (e.key !== 'Tab' || b.kind !== 'middle') return; // the focus stays inside
      var l = [].slice.call(box.querySelectorAll('button,a[href],input,textarea')).filter(function (x) { return !x.disabled && x.offsetParent; }), at = l.indexOf(root.activeElement);
      if (!l.length) return;
      if (e.shiftKey ? at <= 0 : at === l.length - 1 || at < 0) { e.preventDefault(); l[e.shiftKey ? l.length - 1 : 0].focus(); }
    }
    function words(t) { return String(t || '').replace(/\{\{missing\}\}/g, function () { return money(Math.max(0, (c.free_from || 0) - (o.cart || 0)), b.currency); }); }
    function put(to, title, text) { // the words, the clock and the code
      var full = c.free_from && (o.cart || 0) >= c.free_from;
      if (full && c.reached) { title = ''; text = c.reached; }
      if (title) { var h = el(bar ? 'b' : 'h2', '', words(title)); h.id = 'sy-t'; to.appendChild(h); }
      if (text) to.appendChild(el('p', '', words(text)));
      if (c.countdown && b.ends) { var t = el('div', 't'); t.setAttribute('role', 'timer'); tick(t); clearInterval(clock); clock = setInterval(function () { tick(t); }, 1000); to.appendChild(t); }
    }
    function tick(t) {
      var left = Math.max(0, Math.floor((Date.parse(b.ends) - Date.now()) / 1000)), p = [[Math.floor(left / 86400), c.days || 'days'], [Math.floor(left / 3600) % 24, c.hours || 'hours'], [Math.floor(left / 60) % 60, c.mins || 'min'], [left % 60, c.secs || 'sec']];
      if (!p[0][0]) p.shift();
      t.textContent = ''; p.forEach(function (x) { var e = el('span', '', String(x[0]).padStart(2, '0')); e.appendChild(el('small', '', x[1])); t.appendChild(e); });
      if (!left && !o.preview) shut();
    }
    function code(to, text) { if (!text) return; var g = el('button', 'code', text); g.type = 'button'; g.title = c.copy || 'Copy'; g.onclick = function () { if (c.goal === 'code' && !g.told) { g.told = 1; o.say('clicked'); } if (navigator.clipboard) navigator.clipboard.writeText(text).then(function () { g.textContent = c.copied || '✓ ' + text; setTimeout(function () { g.textContent = text; }, 1600); }, function () {}); }; to.appendChild(g); }
    function thanks(got, until) { var to = inner, day = function (t) { return (t || '').replace(/\{\{\s*coupon_until\s*\}\}/g, until || ''); }; to.textContent = ''; put(to, day(c.done_title), day(c.done_text) || (c.done_title ? '' : '✓')); code(to, got || c.code); to.setAttribute('role', 'status'); }

    var inner = bar ? box : el('div', 'in');
    if (b.kind === 'middle') { box.setAttribute('role', 'dialog'); box.setAttribute('aria-modal', 'true'); } else box.setAttribute('role', 'region');
    if (c.title) box.setAttribute('aria-labelledby', 'sy-t'); else box.setAttribute('aria-label', String(c.text || b.name).slice(0, 80));
    if (c.image && !bar) { var i = el('img'); i.src = c.image; i.alt = c.image_alt || ''; i.referrerPolicy = 'no-referrer'; i.onerror = function () { i.remove(); box.classList.remove('pic'); }; box.classList.add(b.kind === 'middle' ? (c.picture === 'top' ? 'stack' : 'pic') : 'stack'); box.appendChild(i); }
    put(inner, c.title, c.text);
    if (c.goal === 'form') {
      var f = el('form'), bad = el('p', 'bad'); f.noValidate = false; bad.setAttribute('role', 'alert');
      if (bar) f.style.cssText = 'display:flex;flex-wrap:wrap;gap:8px;margin:0;align-items:center';
      (b.fields || []).forEach(function (x) {
        var l = el('label', '', bar ? null : x.label), n = el(x.long ? 'textarea' : 'input'); n.name = x.name; n.required = !!x.need; n.maxLength = 500; if (!x.long) n.type = x.type || 'text'; if (x.auto) n.autocomplete = x.auto;
        if (bar) { n.placeholder = x.label; n.setAttribute('aria-label', x.label); n.style.cssText = 'min-height:36px;padding:7px 10px;width:210px'; } l.appendChild(n); f.appendChild(l);
      });
      if (b.ask) { var y = el('label', 'yes'), q = el('input'); q.type = 'checkbox'; q.name = '_offers'; if (bar) y.style.color = 'inherit'; y.appendChild(q); y.appendChild(el('span', '', b.ask)); f.appendChild(y); }
      var trap = el('input'); trap.name = '_website'; trap.tabIndex = -1; trap.autocomplete = 'off'; trap.setAttribute('aria-hidden', 'true'); trap.style.cssText = 'position:absolute;left:-9999px;width:1px;height:1px;min-height:0;padding:0'; f.appendChild(trap);
      var g = el('button', 'go', c.button || '→'); g.type = 'submit'; f.appendChild(g); f.appendChild(bad);
      f.onsubmit = function (e) {
        e.preventDefault(); bad.textContent = ''; var vals = {}; [].forEach.call(f.elements, function (n) { if (n.name && (n.type !== 'checkbox' || n.checked)) vals[n.name] = n.type === 'checkbox' ? '1' : n.value.trim(); });
        g.disabled = true; o.send(vals, function (r) { thanks(r && r.code, r && r.until); if (r && r.next) W.location.href = r.next; }, function (m) { g.disabled = false; bad.textContent = m; });
      };
      inner.appendChild(f);
    } else if (c.goal === 'push') {
      var ask = el('button', 'go', c.button || '→'), why = el('p', 'bad'); ask.type = 'button'; why.setAttribute('role', 'alert');
      ask.onclick = function () {
        if (o.preview) return thanks();
        ask.disabled = true; why.textContent = '';
        o.push(function () { o.say('clicked'); thanks(); }, function (m) { ask.disabled = false; if (m) why.textContent = m; else shut('closed'); });
      };
      inner.appendChild(ask); inner.appendChild(why);
    } else {
      code(inner, c.goal === 'code' ? c.code : '');
      if (c.button && c.url) { var a = el('a', 'go', c.button); a.href = c.url; if (/^https?:/.test(c.url) && c.url.indexOf(W.location.origin) !== 0) { a.target = '_blank'; a.rel = 'noopener'; } a.onclick = function (e) { if (o.preview) return e.preventDefault(); o.say('clicked'); setTimeout(shut, 50); }; inner.appendChild(a); }
    }
    if (c.no && !bar) { var no = el('button', 'no', c.no); no.type = 'button'; no.onclick = function () { shut('closed'); }; inner.appendChild(no); }
    var x = el('button', 'x', '×'); x.type = 'button'; x.setAttribute('aria-label', c.close || 'Close'); x.onclick = function () { shut('closed'); };
    if (!bar) box.appendChild(inner);
    box.appendChild(x);
    if (b.kind === 'middle') { back = el('div', 'back'); back.onclick = function (e) { if (e.target === back) shut('closed'); }; back.appendChild(box); root.appendChild(back); } else root.appendChild(box);
    D.addEventListener('keydown', keys, true); D.body.appendChild(host);
    if (b.kind === 'middle' && !o.preview) { x.focus({ preventScroll: true }); }
    if (o.done) thanks();
    o.say('shown');
    return shut;
  }
  function lum(h) { var n = parseInt(String(h).slice(1), 16), l = [n >> 16 & 255, n >> 8 & 255, n & 255].map(function (x) { x /= 255; return x <= .03928 ? x / 12.92 : Math.pow((x + .055) / 1.055, 2.4); }); return .2126 * l[0] + .7152 * l[1] + .0722 * l[2]; }
  W.__sybox = show;

  if (D.documentElement.getAttribute('data-preview')) { // the picture beside the editor in the panel
    var shut;
    W.addEventListener('message', function (e) { if (e.origin !== W.location.origin || !e.data || !e.data.box) return; if (shut) shut(); shut = show(e.data.box, { preview: true, done: e.data.done, cart: e.data.cart, say: function () {}, send: function (v, ok) { ok({}); } }); });
    W.parent.postMessage({ ready: true }, W.location.origin);
  }
})();
