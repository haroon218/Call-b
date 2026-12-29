// Answers while somebody types, films on a click, and the language. The pages work without all of it.
(function () {
  var D = document;
  D.querySelectorAll('select[data-go]').forEach(function (s) { s.onchange = function () { s.form.submit(); }; });
  D.addEventListener('click', function (e) { var f = e.target.closest && e.target.closest('.video[data-frame] a'); if (!f || e.ctrlKey || e.metaKey) return; e.preventDefault(); var b = f.parentNode, i = D.createElement('iframe'); i.src = b.dataset.frame; i.allow = 'autoplay; fullscreen; picture-in-picture'; i.allowFullscreen = true; i.title = f.querySelector('b').textContent; b.replaceChild(i, f); i.focus(); });
  function text(tag, t) { var e = D.createElement(tag); e.textContent = t; return e; }
  // Under a search field, and in the form for a request, where the answer may save the writing.
  function suggest(input, box, url, head) {
    var t, u, last = '', at = -1, no = 0;
    function close() { box.hidden = true; at = -1; input.setAttribute('aria-expanded', 'false'); }
    function show(l) { at = -1; box.textContent = ''; if (!l.length) return close(); if (head) box.appendChild(text('strong', head)); l.forEach(function (x) { var a = text('a', ''); a.href = x.url; if (head) a.target = '_blank'; a.appendChild(text('b', x.name)); if (x.summary) a.appendChild(text('span', x.summary)); box.appendChild(a); }); if (head) { var s = text('button', box.dataset.solved); s.type = 'button'; s.className = 'second'; s.onclick = function () { fetch(url + '?solved=1', { method: 'POST' }); box.textContent = ''; box.appendChild(text('strong', box.dataset.thanks)); }; box.appendChild(s); } box.hidden = false; input.setAttribute('aria-expanded', 'true'); }
    function ask() { var q = input.value.trim(); if (q === last) return; last = q; if (q.length < 3) return close(); var n = ++no; fetch(url + (url.indexOf('?') < 0 ? '?q=' : '&q=') + encodeURIComponent(q)).then(function (r) { return r.json(); }).then(function (r) { if (n === no) show(r.articles || []); }).catch(close); }
    input.addEventListener('input', function () { clearTimeout(t); t = setTimeout(ask, 180); clearTimeout(u); if (input.value.trim().length > 2) u = setTimeout(function () { fetch(url + (url.indexOf('?') < 0 ? '?q=' : '&q=') + encodeURIComponent(input.value.trim()), { method: 'POST' }); }, 2500); });
    if (head) return;
    input.addEventListener('keydown', function (e) { var a = box.querySelectorAll('a'); if (e.key === 'Escape') close(); else if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && !box.hidden && a.length) { e.preventDefault(); at = (at + (e.key === 'ArrowDown' ? 1 : -1) + a.length) % a.length; a.forEach(function (x, i) { x.className = i === at ? 'on' : ''; }); } else if (e.key === 'Enter' && at > -1 && a[at]) { e.preventDefault(); location.href = a[at].href; } });
    D.addEventListener('click', function (e) { if (!input.form.contains(e.target)) close(); });
  }
  D.querySelectorAll('.find').forEach(function (f) { if (f.dataset.find) suggest(f.querySelector('[type=search]'), f.querySelector('.hits'), f.dataset.find); });
  var m = D.getElementById('maybe'); if (m) suggest(D.getElementById('s'), m, m.dataset.find, m.dataset.head);
})();
