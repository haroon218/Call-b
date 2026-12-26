/* Reviews on your website: <div data-sy-reviews></div> shows those of the product on this page, data-sy-reviews="shop" those of the shop, "all" all of them, anything else is the number of a product. <span data-sy-stars></span> shows only the stars. */
(function () {
  'use strict';
  var W = window, D = document, C = W.__syreviews;
  if (!C || C.on) return; C.on = 1;
  var css = ':host{all:initial;display:block;font:15px/1.55 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;color:#16203a}*{box-sizing:border-box}.sum{display:flex;flex-wrap:wrap;gap:14px 34px;align-items:center;margin:0 0 18px}.big{font-size:40px;font-weight:680;line-height:1}.st{color:#b45309;letter-spacing:1px;white-space:nowrap}.st i{color:#c7cedb;font-style:normal}small{color:#526079;font-size:13px}.bars{display:grid;gap:3px;min-width:210px}.bars div{display:grid;grid-template-columns:28px 1fr 34px;gap:8px;align-items:center;font-size:13px}.bars span{height:7px;border-radius:4px;background:#e4e8f0;overflow:hidden}.bars b{display:block;height:100%;background:#b45309;border-radius:4px}article{padding:16px 0;border-top:1px solid #dfe4ee}article p{margin:5px 0 0;white-space:pre-wrap;overflow-wrap:anywhere}article b{font-weight:640}.who{display:flex;flex-wrap:wrap;gap:4px 10px;align-items:center}.pics{display:flex;gap:8px;margin-top:10px;flex-wrap:wrap}.pics img{width:84px;height:84px;object-fit:cover;border-radius:8px;display:block}.us{margin:10px 0 0;padding:10px 14px;border-left:3px solid ' + C.accent + ';background:#f3f5fa;border-radius:0 8px 8px 0}.us p{margin:2px 0 0}button{font:inherit;font-weight:600;color:' + C.accent + ';background:#fff;border:1px solid ' + C.accent + ';border-radius:8px;padding:9px 18px;cursor:pointer;margin-top:12px}button:focus-visible,a:focus-visible{outline:3px solid #93b4ff;outline-offset:2px}';
  function el(tag, cls, text) { var n = D.createElement(tag); if (cls) n.className = cls; if (text != null) n.textContent = text; return n; }
  function stars(n) { var s = el('span', 'st'), full = Math.round(n); s.setAttribute('role', 'img'); s.setAttribute('aria-label', n + ' of 5 stars'); s.appendChild(D.createTextNode('★★★★★'.slice(0, full))); if (full < 5) s.appendChild(el('i', '', '★★★★★'.slice(full))); return s; }
  function ask(what, from) {
    var g = C.product() || {}, own = what && what !== 'all' && what !== 'shop';
    return fetch(C.url + '/reviews?p=' + encodeURIComponent(what || g.id || '') + '&n=' + encodeURIComponent(own ? '' : g.name || '') + '&u=' + encodeURIComponent(own ? '' : W.location.href.split('#')[0]) + '&from=' + (from || 0), { credentials: 'omit' }).then(function (r) { if (!r.ok) throw 0; return r.json(); });
  }
  function one(x, company, many) {
    var a = el('article'), w = el('div', 'who'); w.appendChild(stars(x.stars)); w.appendChild(el('b', '', x.name || C.words.somebody)); if (x.bought) w.appendChild(el('small', '', C.words.bought));
    w.appendChild(el('small', '', new Date(x.at).toLocaleDateString(D.documentElement.lang || undefined, { year: 'numeric', month: 'long', day: 'numeric' }))); a.appendChild(w);
    if (many && x.product) a.appendChild(el('small', '', x.product)); if (x.text) a.appendChild(el('p', '', x.text));
    if (x.pictures.length) { var p = el('div', 'pics'); x.pictures.forEach(function (u) { var l = el('a'), i = el('img'); l.href = u; l.target = '_blank'; l.rel = 'noopener'; i.src = u; i.alt = C.words.picture; i.loading = 'lazy'; l.appendChild(i); p.appendChild(l); }); a.appendChild(p); }
    if (x.reply) { var u = el('div', 'us'); u.appendChild(el('b', '', company)); u.appendChild(el('p', '', x.reply)); a.appendChild(u); }
    return a;
  }
  function fill(host, what) {
    ask(what).then(function (d) {
      if (!d.totals.n) { host.hidden = true; return; }
      host.hidden = false; var root = host.shadowRoot || host.attachShadow({ mode: 'open' }), box = el('div'), sum = el('div', 'sum'), s = el('style'); s.textContent = css; root.textContent = ''; root.appendChild(s);
      sum.appendChild(el('span', 'big', String(d.totals.stars))); var m = el('div'); m.appendChild(stars(d.totals.stars)); m.appendChild(el('br')); m.appendChild(el('small', '', C.words.count.replace('{n}', d.totals.n))); sum.appendChild(m);
      var bars = el('div', 'bars'); for (var i = 5; i > 0; i--) { var r = el('div'), t = el('span'), f = el('b'), n = d.totals.spread[i - 1]; f.style.width = n / d.totals.n * 100 + '%'; t.appendChild(f); r.appendChild(el('small', '', i + ' ★')); r.appendChild(t); r.appendChild(el('small', '', String(n))); bars.appendChild(r); } sum.appendChild(bars);
      box.appendChild(sum); var list = el('div'); box.appendChild(list); var many = what === 'all', have = 0, more = el('button', '', C.words.more); more.type = 'button';
      function add(l) { l.forEach(function (x) { list.appendChild(one(x, d.company, many)); }); have += l.length; more.hidden = have >= d.totals.n || !l.length; more.style.display = more.hidden ? 'none' : ''; }
      more.onclick = function () { more.disabled = true; ask(what, have).then(function (x) { more.disabled = false; add(x.rows); }).catch(function () { more.disabled = false; }); }; add(d.rows); box.appendChild(more); root.appendChild(box);
    }).catch(function () { /* the page of the shop goes on without them */ });
  }
  function little(host, what) { ask(what).then(function (d) { if (!d.totals.n) return; var root = host.shadowRoot || host.attachShadow({ mode: 'open' }), s = el('style'), a = el('span'); s.textContent = css + ':host{display:inline-block}'; a.appendChild(stars(d.totals.stars)); a.appendChild(D.createTextNode(' ')); a.appendChild(el('small', '', d.totals.stars + ' (' + d.totals.n + ')')); root.textContent = ''; root.appendChild(s); root.appendChild(a); }).catch(function () {}); }
  C.fill = function () {
    [].forEach.call(D.querySelectorAll('[data-sy-reviews],[data-sy-stars]'), function (n) {
      var big = n.hasAttribute('data-sy-reviews'), what = n.getAttribute(big ? 'data-sy-reviews' : 'data-sy-stars'), key = what + '|' + W.location.pathname; if (n.__sy === key) return; n.__sy = key; (big ? fill : little)(n, what);
    });
  };
  C.fill();
})();
