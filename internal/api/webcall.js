/* Calls from this website. A button, and a window with the call inside. */
(function () {
  'use strict';
  var C = __CONFIG__, W = window, D = document, L = location;
  if (W.SwitchyardCall || !C) return;
  // Only the websites from the settings may show it. The window itself would stay empty anywhere else.
  function ours(d) { d = d.replace(/^www\./, ''); var h = (d.indexOf(':') > 0 ? L.host : L.hostname).toLowerCase().replace(/^www\./, ''); return d.indexOf('*.') === 0 ? h === d.slice(2) || h.slice(1 - d.length) === d.slice(1) : h === d; }
  if (L.origin !== new URL(C.url).origin && !(C.sites || []).some(ours)) { if (W.console) console.info('Switchyard: add ' + L.host + ' to the websites of this call button.'); return; }
  var home = new URL(C.url).origin, box, root, launch, words, win, frame, ready = false, live = null, ticker, about = {}, who = W.SwitchyardCallUser || null, back;
  function el(tag, cls, text) { var e = D.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function icon(d) { var n = 'http://www.w3.org/2000/svg', s = D.createElementNS(n, 'svg'), p = D.createElementNS(n, 'path'); s.setAttribute('viewBox', '0 0 24 24'); s.setAttribute('width', 21); s.setAttribute('height', 21); s.setAttribute('aria-hidden', 'true'); p.setAttribute('d', d); s.appendChild(p); return s; }
  function lum(c) { var l = 0; [.2126, .7152, .0722].forEach(function (w, i) { var x = parseInt(c.substr(1 + 2 * i, 2), 16) / 255; l += w * (x <= .04045 ? x / 12.92 : Math.pow((x + .055) / 1.055, 2.4)); }); return l; }
  function fits(list) { return (list || []).some(function (p) { return new RegExp('^' + p.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*') + '/?$').test(L.pathname); }); }
  function shown() { return C.button && !(C.only && C.only.length && !fits(C.only)) && !fits(C.not) && (C.phones || W.innerWidth > 700); }
  function clock() { var s = Math.max(0, Math.floor((Date.now() - live.since) / 1000)); return Math.floor(s / 60) + ':' + ('0' + s % 60).slice(-2); }
  function paint() {
    launch.hidden = !win.hidden || !live && !shown();
    launch.classList.toggle('on', !!live);
    words.textContent = live ? (live.since ? 'On a call ' + clock() : 'Calling') : C.label;
    launch.setAttribute('aria-label', words.textContent || C.title); launch.setAttribute('aria-expanded', String(!win.hidden));
  }
  function build() {
    if (box) return;
    box = el('div'); root = box.attachShadow({ mode: 'open' });
    var css = new CSSStyleSheet(), dark = C.look === 'dark' || C.look !== 'light' && W.matchMedia('(prefers-color-scheme: dark)').matches, a = dark ? C.dark : C.light;
    css.replaceSync(':host{all:initial}*{box-sizing:border-box}[hidden]{display:none!important}button{font:600 15px/1.2 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}' +
      '.l{position:fixed;bottom:' + C.gy + 'px;' + C.side + ':' + C.gx + 'px;z-index:2147482000;display:flex;align-items:center;gap:10px;min-height:52px;min-width:52px;justify-content:center;padding:0 20px 0 16px;border:0;border-radius:12px;background:' + a + ';color:' + (lum(a) > .36 ? '#0b1220' : '#fff') + ';cursor:pointer;box-shadow:0 8px 26px rgba(8,18,45,.28)}.l.bare{padding:0}.l:hover{filter:brightness(1.07)}.l:focus-visible{outline:3px solid ' + a + ';outline-offset:3px}.l svg{fill:none;stroke:currentColor;stroke-width:1.9;stroke-linecap:round;stroke-linejoin:round}.l span:empty{display:none}.l span{font-variant-numeric:tabular-nums}' +
      '.w{position:fixed;bottom:' + C.gy + 'px;' + C.side + ':' + C.gx + 'px;z-index:2147482001;width:360px;height:min(580px,calc(100vh - 40px));max-width:calc(100vw - 24px);border:1px solid ' + (dark ? '#33415c' : '#d5dce8') + ';border-radius:14px;overflow:hidden;background:' + (dark ? '#172033' : '#fff') + ';box-shadow:0 18px 60px rgba(8,18,45,.3);animation:u .18s ease-out}iframe{border:0;width:100%;height:100%;display:block;color-scheme:normal}@keyframes u{from{opacity:0;transform:translateY(10px)}}@media(prefers-reduced-motion:reduce){.w{animation:none}}@media(max-width:520px){.w{inset:0;width:auto;height:auto;max-width:none;border:0;border-radius:0}}');
    root.adoptedStyleSheets = [css];
    launch = el('button', 'l' + (C.label ? '' : ' bare')); launch.type = 'button'; launch.appendChild(icon('M6.500 3.500h3l1.500 4-2 1.500a11 11 0 0 0 6 6l1.500-2 4 1.500v3a2 2 0 0 1-2 2A15.500 15.500 0 0 1 4.500 5.500a2 2 0 0 1 2-2z')); words = el('span'); launch.appendChild(words);
    launch.onclick = function () { open(); };
    win = el('div', 'w'); win.hidden = true; win.setAttribute('role', 'dialog'); win.setAttribute('aria-label', C.title);
    root.appendChild(launch); root.appendChild(win); D.body.appendChild(box); paint();
  }
  function tell() { if (ready && frame) frame.contentWindow.postMessage({ sycall: { page: L.origin + L.pathname, title: D.title, who: who, about: about } }, home); }
  function open(o) {
    build(); about = o || {}; back = D.activeElement;
    if (!frame) { frame = el('iframe'); frame.title = C.title; frame.allow = 'microphone; autoplay'; frame.src = C.url + '?in=1'; win.appendChild(frame); }
    win.hidden = false; tell(); paint(); frame.focus();
  }
  function close() { if (!win) return; win.hidden = true; paint(); if (!live && frame) { frame.remove(); frame = null; ready = false; } if (back && back.focus) back.focus(); }
  W.addEventListener('message', function (e) {
    if (e.origin !== home || !frame || e.source !== frame.contentWindow || !e.data || !e.data.sycall) return;
    var m = e.data.sycall; if (m === 'ready') { ready = true; tell(); }
    if (m === 'close') close();
    if (m.state) {
      clearInterval(ticker);
      if (m.state === 'ended') { live = null; if (win.hidden) { frame.remove(); frame = null; ready = false; } } else { live = { since: m.since || 0 }; ticker = setInterval(paint, 1000); }
      paint(); try { W.dispatchEvent(new CustomEvent('switchyard-call', { detail: { state: m.state } })); } catch (x) { /* old browser */ }
    }
  });
  W.addEventListener('beforeunload', function (e) { if (live) e.preventDefault(); }); // leaving the page ends the call
  D.addEventListener('click', function (e) { var t = e.target && e.target.closest && e.target.closest('[data-switchyard-call]'); if (t) { e.preventDefault(); open({ topic: t.getAttribute('data-switchyard-call') || '' }); } });
  W.SwitchyardCall = { open: open, close: close, user: function (u) { who = u; tell(); }, forget: function () { who = null; tell(); } };
  function start() { build(); var at = L.href; setInterval(function () { if (L.href !== at) { at = L.href; tell(); paint(); } }, 1000); W.addEventListener('resize', paint); }
  D.body ? start() : D.addEventListener('DOMContentLoaded', start);
})();
