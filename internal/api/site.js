/* Switchyard on your website: counts visits, products and carts. */
(function () {
  'use strict';
  var C = __CONFIG__, W = window, D = document, L = location, N = navigator;
  if (W.__switchyard) return;
  W.__switchyard = C.id;
  var me = D.currentScript && D.currentScript.src; // the same name as the script, a company may use its own
  if (me) { C.origin = new URL(me).origin; C.url = C.origin + '/w/' + C.id; }
  var KEY = 'sy_v', OK = 'sy_ok', OFF = 'sy_off', queue = [], timer = 0, path = '', seen = 0, since = 0, hooks = [];

  // ── what the browser remembers ──
  function parent() { // the widest name on which a cookie holds, so that shop. and www. are one
    var p = L.hostname.split('.'), n = p.length - 1;
    if (/^[\d.]+$/.test(L.hostname) || n < 1) return '';
    for (; n > 0; n--) {
      var d = p.slice(n - 1).join('.');
      D.cookie = 'sy_t=1;domain=' + d + ';path=/;SameSite=Lax';
      if (/(^|; )sy_t=1/.test(D.cookie)) { D.cookie = 'sy_t=;domain=' + d + ';path=/;max-age=0'; return ';domain=' + d; }
    }
    return '';
  }
  var wide;
  function put(k, v, days) {
    if (wide === undefined) wide = parent();
    D.cookie = k + '=' + v + ';path=/;SameSite=Lax' + (L.protocol === 'https:' ? ';Secure' : '') + ';max-age=' + (v ? days * 86400 : 0) + wide;
    try { v ? localStorage.setItem(k, v) : localStorage.removeItem(k); } catch (e) { /* storage may be closed */ }
  }
  function get(k) {
    var m = D.cookie.match(new RegExp('(?:^|; )' + k + '=([^;]*)'));
    if (m && m[1]) return m[1];
    try { return localStorage.getItem(k) || ''; } catch (e) { return ''; }
  }
  function temp(k, v) { try { if (v === undefined) return JSON.parse(sessionStorage.getItem(k) || 'null'); sessionStorage.setItem(k, JSON.stringify(v)); } catch (e) { return null; } }
  function fresh() {
    var a = new Uint8Array(12), s = '';
    crypto.getRandomValues(a);
    for (var i = 0; i < a.length; i++) s += ('0' + a[i].toString(16)).slice(-2);
    put(KEY, s, C.days);
    return s;
  }
  function may() { // may this person be remembered
    if (get(OFF)) return false;
    var said = get(OK);
    if (said) return said === 'yes';
    if (C.respect && (N.globalPrivacyControl || N.doNotTrack === '1')) return false;
    return !C.ask;
  }
  function key() { return may() ? get(KEY) || fresh() : ''; }

  // ── sending ──
  function add(kind, x) { x = x || {}; x.k = kind; queue.push(x); clearTimeout(timer); timer = setTimeout(send, 300); }
  function pack(more) {
    var b = { v: key(), u: L.origin + L.pathname, q: marks(), r: D.referrer && D.referrer.indexOf(L.origin) !== 0 ? D.referrer.slice(0, 500) : '', w: W.innerWidth, l: N.language || '', e: queue };
    for (var i in more || {}) b[i] = more[i];
    queue = [];
    return b;
  }
  function send(more) {
    clearTimeout(timer);
    if (get(OFF)) { queue = []; return; }
    if (!queue.length && !more) return;
    var b = pack(more);
    fetch(C.url + '/e', { method: 'POST', body: JSON.stringify(b), keepalive: true, credentials: 'omit' }).then(function (r) { return r.status === 200 ? r.json() : null; }).then(function (a) {
      if (!a) return;
      if (a.other) { fresh(); if (b.who || b.c) send({ who: b.who, c: b.c }); } // somebody else uses this browser now
      if (a.boxes) arm(a.boxes);
      hooks.forEach(function (f) { f(a); });
    }).catch(function () { /* the shop goes on without us */ });
  }
  function bye() {
    if (since) { seen += Date.now() - since; since = 0; }
    if (get(OFF) || !may() || seen < 1000 && !queue.length) return;
    N.sendBeacon(C.url + '/e', JSON.stringify(pack({ s: Math.round(seen / 1000) })));
    seen = 0;
  }
  var arrived = L.search;
  function marks() { // where somebody comes from: campaign words and click numbers, nothing else of the address
    var o = {};
    arrived.slice(1).split('&').forEach(function (x) {
      var i = x.indexOf('='), k = x.slice(0, i).toLowerCase();
      if (/^(utm_(source|medium|campaign|term|content)|gclid|gbraid|wbraid|fbclid|ttclid|msclkid|li_fat_id|twclid|sclid|epik)$/.test(k)) try { o[k] = decodeURIComponent(x.slice(i + 1).replace(/\+/g, ' ')).slice(0, 300); } catch (e) { /* not text */ }
    });
    return o;
  }

  // ── pages ──
  function page() {
    if (L.pathname === path) return;
    disarm();
    path = L.pathname;
    add('page', { n: D.title.slice(0, 200), p: path });
    var m = L.search.match(/[?&](?:q|s|query|search|keyword)=([^&]+)/);
    if (m) try { add('search', { n: decodeURIComponent(m[1].replace(/\+/g, ' ')).slice(0, 200) }); } catch (e) { /* not text */ }
    setTimeout(look, 700);
  }
  function look() {
    var p = product();
    if (p) add('product', p);
    if (/\/checkouts?(\/|$)/.test(L.pathname) && !/order-received|thank/.test(L.pathname)) add('checkout');
    var o = L.pathname.match(/\/order-received\/(\d+)/); // WooCommerce
    if (o) sold({ number: o[1] });
    carts();
  }
  function num(v) { v = typeof v === 'number' ? v : parseFloat(String(v == null ? '' : v).replace(/[^\d.,-]/g, '').replace(/,(?=\d{3}(\D|$))/g, '').replace(',', '.')); return isFinite(v) ? v : undefined; }
  function list(v) { return v == null ? [] : Array.isArray(v) ? v : [v]; }
  function product() { // the page says it itself: schema.org or Open Graph
    var found = [];
    D.querySelectorAll('script[type="application/ld+json"]').forEach(function (s) {
      var j; try { j = JSON.parse(s.textContent); } catch (e) { return; }
      list(j).forEach(function (x) { list(x && x['@graph'] || x).forEach(function (y) { if (y && list(y['@type']).some(function (t) { return t === 'Product' || t === 'ProductGroup'; })) found.push(y); }); });
    });
    if (found.length === 1) {
      var x = found[0], v = list(x.hasVariant)[0] || {}, o = list(x.offers)[0] || list(v.offers)[0] || {}, img = list(x.image)[0];
      return { n: String(x.name || '').slice(0, 200), id: String(x.sku || x.productGroupID || x.productID || x['@id'] || L.pathname).slice(0, 200), price: num(o.price != null ? o.price : o.lowPrice), cur: o.priceCurrency, img: String(img && img.url || img || '').slice(0, 1000), stock: !/OutOfStock|SoldOut/.test(o.availability || '') };
    }
    var g = function (k) { var e = D.querySelector('meta[property="' + k + '"]'); return e ? e.content : ''; };
    if (!found.length && /^product/.test(g('og:type'))) return { n: g('og:title').slice(0, 200), id: (g('product:retailer_item_id') || L.pathname).slice(0, 200), price: num(g('product:price:amount') || g('og:price:amount')), cur: g('product:price:currency') || g('og:price:currency'), img: g('og:image').slice(0, 1000), stock: !/oos|out/.test(g('product:availability')) };
  }

  // ── carts ──
  var shopify = function () { return !!(W.Shopify && W.Shopify.shop); }, woo = function () { return !!(D.body && /(^| )woocommerce/.test(D.body.className) || /woocommerce_items_in_cart/.test(D.cookie)); };
  function cart(c) { // only when it changed
    if (!C.carts) return;
    var x = { items: list(c.items).slice(0, 60).map(function (i) { return { id: String(i.id || i.sku || ''), variant: i.variant ? String(i.variant) : '', name: String(i.name || '').slice(0, 200), qty: Math.max(1, Math.round(num(i.qty || i.quantity) || 1)), price: num(i.price), url: i.url ? new URL(i.url, L.href).href : '', img: i.img || i.image || '' }; }), total: num(c.total), cur: c.currency, url: c.url ? new URL(c.url, L.href).href : '' };
    if (x.total === undefined) x.total = x.items.reduce(function (a, i) { return a + (i.price || 0) * i.qty; }, 0);
    var s = JSON.stringify(x);
    if (JSON.stringify(temp('sy_c')) === s || !x.items.length && !temp('sy_c')) return;
    temp('sy_c', x);
    add('cart', x);
    bought();
  }
  function carts() {
    if (!C.carts || !may()) return;
    if (shopify()) fetch((W.Shopify.routes && W.Shopify.routes.root || '/') + 'cart.js', { headers: { Accept: 'application/json' } }).then(function (r) { return r.json(); }).then(function (c) {
      cart({ currency: c.currency, total: c.total_price / 100, url: c.items.length ? '/cart/' + c.items.map(function (i) { return i.variant_id + ':' + i.quantity; }).join(',') : '', items: c.items.map(function (i) { return { id: i.product_id, variant: i.variant_id, name: i.title, qty: i.quantity, price: i.final_price / 100, url: i.url, img: i.image }; }) });
    }).catch(function () { /* no cart */ });
    else if (woo()) fetch('/wp-json/wc/store/v1/cart', { credentials: 'same-origin' }).then(function (r) { return r.ok ? r.json() : null; }).then(function (c) {
      if (!c || !c.totals) return;
      var d = Math.pow(10, c.totals.currency_minor_unit || 0);
      cart({ currency: c.totals.currency_code, total: c.totals.total_price / d, items: c.items.map(function (i) { return { id: i.id, name: i.name, qty: i.quantity, price: i.prices.price / d, url: i.permalink, img: i.images && i.images[0] && i.images[0].src }; }) });
    }).catch(function () { /* no cart */ });
  }
  function sold(o) {
    var n = String(o.number || o.id || '').slice(0, 100);
    if (!n || temp('sy_o') === n) return;
    temp('sy_o', n); temp('sy_c', '');
    add('order', { id: n, price: num(o.total), cur: o.currency, codes: list(o.coupons || o.coupon).map(String).join(',').split(',').filter(Boolean).slice(0, 10), items: list(o.items).slice(0, 60).map(function (i) { return { id: String(i.id || i.sku || ''), name: String(i.name || '').slice(0, 200), qty: num(i.qty || i.quantity) || 1, price: num(i.price) }; }) });
  }

  // What shops tell Google already is enough for us too.
  function ga(a) {
    var n, x;
    if (a && a[0] === 'event') { n = a[1]; x = a[2] || {}; } else if (a && (a.ecommerce || a.event)) { n = a.event; x = a.ecommerce || a; } else return;
    var old = x.purchase && x.purchase.actionField;
    if (old) return sold({ number: old.id, total: old.revenue, currency: x.currencyCode, items: x.purchase.products });
    var it = list(x.items).map(function (i) { return { id: i.item_id, name: i.item_name, qty: i.quantity || 1, price: num(i.price), url: '' }; });
    if (n === 'purchase' && x.transaction_id) return sold({ number: x.transaction_id, total: x.value, currency: x.currency, items: it, coupon: x.coupon });
    if (n === 'begin_checkout') { add('checkout'); }
    if (shopify() || woo() || !it.length) return;
    if (n === 'view_item' && !product()) add('product', { n: String(it[0].name || '').slice(0, 200), id: String(it[0].id || L.pathname), price: it[0].price, cur: x.currency });
    if (n === 'view_cart' || n === 'begin_checkout') { temp('sy_g', it); cart({ items: it, currency: x.currency, total: x.value }); }
    if (n === 'add_to_cart' || n === 'remove_from_cart') {
      var now = temp('sy_g') || [];
      it.forEach(function (i) { var h = now.filter(function (o) { return o.id === i.id; })[0]; if (h) h.qty += n === 'add_to_cart' ? i.qty : -i.qty; else if (n === 'add_to_cart') { i.url = L.href.split(/[?#]/)[0]; now.push(i); } });
      now = now.filter(function (o) { return o.qty > 0; });
      temp('sy_g', now); cart({ items: now, currency: x.currency });
    }
  }
  function listen() {
    var q = W.dataLayer = W.dataLayer || [], push = q.push;
    q.slice(0).forEach(function (a) { try { ga(a); } catch (e) { /* theirs */ } });
    q.push = function () { var r = push.apply(q, arguments); for (var i = 0; i < arguments.length; i++) try { ga(arguments[i]); } catch (e) { /* theirs */ } return r; };
    var f = W.fetch; // Shopify changes the cart without a new page
    if (shopify()) W.fetch = function (a) { var r = f.apply(this, arguments); if (/\/cart\/(add|change|update|clear)/.test(String(a && a.url || a))) r.then(function () { setTimeout(carts, 400); }, function () {}); return r; };
    if (woo() && W.jQuery) W.jQuery(D.body).on('added_to_cart removed_from_cart updated_cart_totals', function () { setTimeout(carts, 400); });
    ['pushState', 'replaceState'].forEach(function (m) { var h = history[m]; history[m] = function () { var r = h.apply(this, arguments); setTimeout(page, 60); setTimeout(reviews, 300); return r; }; });
    W.addEventListener('popstate', function () { setTimeout(page, 60); });
    D.addEventListener('submit', function (e) { // our own forms say which visitor wrote them
      var f = e.target; if (!f || !f.action || String(f.action).indexOf(C.origin + '/') !== 0 || !may()) return;
      var i = f.querySelector('input[name=_visitor]') || f.appendChild(D.createElement('input')); i.type = 'hidden'; i.name = '_visitor'; i.value = C.id + '.' + key();
    }, true);
    D.addEventListener('visibilitychange', function () { if (D.visibilityState === 'hidden') bye(); else since = Date.now(); });
    W.addEventListener('pagehide', bye);
  }

  // ── asking first ──
  function bar() {
    if (!C.ask || get(OK) || get(OFF) || C.respect && (N.globalPrivacyControl || N.doNotTrack === '1')) return;
    var b = D.createElement('div'), t = D.createElement('p'), r = D.createElement('div');
    b.id = 'sy-ask'; b.setAttribute('role', 'region'); b.setAttribute('aria-label', C.yes);
    b.style.cssText = 'position:fixed;z-index:2147483000;left:16px;right:16px;bottom:16px;max-width:560px;margin:auto;background:#fff;color:#16203a;border:1px solid #d5dbe7;border-radius:12px;box-shadow:0 12px 40px rgba(10,20,50,.18);padding:16px 18px;font:15px/1.5 system-ui,sans-serif;display:flex;flex-wrap:wrap;gap:12px;align-items:center';
    t.style.cssText = 'margin:0;flex:1 1 260px;color:inherit;font:inherit'; t.textContent = C.text + ' ';
    if (C.more) { var a = D.createElement('a'); a.href = C.more; a.textContent = C.moreText; a.style.color = C.accent; t.appendChild(a); }
    r.style.cssText = 'display:flex;gap:8px';
    [[C.no, 'no'], [C.yes, 'yes']].forEach(function (x) {
      var g = D.createElement('button'); g.type = 'button'; g.textContent = x[0];
      g.style.cssText = 'font:600 14px system-ui,sans-serif;min-height:42px;padding:0 16px;border-radius:8px;cursor:pointer;border:1px solid ' + C.accent + ';background:' + (x[1] === 'yes' ? C.accent : '#fff') + ';color:' + (x[1] === 'yes' ? C.on : C.accent);
      g.onclick = function () { b.remove(); agree(x[1] === 'yes'); }; r.appendChild(g);
    });
    b.appendChild(t); b.appendChild(r); D.body.appendChild(b);
  }
  function agree(yes) {
    var had = may(); put(OK, yes ? 'yes' : 'no', 180);
    if (!yes) { put(KEY, '', 0); try { sessionStorage.removeItem('sy_c'); } catch (e) { /* closed */ } } else if (!had) { path = ''; page(); }
  }

  // ── what a page can tell us ──
  // ── pop-ups, slide-ins and bars ──
  var round = 0, boxes = [], big = null, bars = {}, loading = null;
  function disarm() { round++; boxes = []; if (big) big(); for (var i in bars) bars[i](); bars = {}; }
  function memory(v) { // what was seen before. After a "no" only until the browser closes
    var keep = may();
    if (v) { if (keep) try { localStorage.setItem('sy_b', JSON.stringify(v)); return; } catch (e) { /* closed */ } temp('sy_b', v); return; }
    if (keep) try { return JSON.parse(localStorage.getItem('sy_b') || '{}'); } catch (e) { return {}; }
    return temp('sy_b') || {};
  }
  function wants(list, any) { // "/sofas" is found anywhere in the address, "/" is only the first page
    return !(list || []).length ? any : list.some(function (x) { return x === '/' ? L.pathname === '/' : L.pathname.toLowerCase().indexOf(x.toLowerCase()) >= 0; });
  }
  function worth() { var c = temp('sy_c'); return c && c.items && c.items.length ? c.total || 0 : -1; }
  function fits(b) {
    var r = b.rules, m = memory()[b.id] || {}, day = 86400000, w = worth();
    if ((half(b) === 2 ? b.other : b.content).goal === 'push' && !askable()) return false;
    if (m.d || !wants(r.pages, true) || wants(r.not_pages, false)) return false;
    if (r.device && r.device !== (W.innerWidth < 700 ? 'phone' : 'computer')) return false;
    if (r.product) { var g = product(); if (!g || r.product === 'out' && g.stock !== false || r.product === 'in' && g.stock === false) return false; }
    if (r.cart === 'has' && w < 0 || r.cart === 'empty' && w >= 0 || r.cart_min && w < r.cart_min) return false;
    return !(m.t && (r.again ? Date.now() - m.t < r.again * day : (temp('sy_s') || []).indexOf(b.id) >= 0));
  }
  function arm(list) {
    var mine = ++round;
    boxes = list;
    list.forEach(function (b) {
      if (bars[b.id] || !fits(b)) return;
      var r = b.rules, fired = false, go = function () {
        if (fired || mine !== round) return;
        if (D.getElementById('sy-ask') || big && !flat(b)) return setTimeout(go, 1000); // one thing after the other
        if (!fits(b)) return;
        fired = true; off(); open(b);
      }, scroll = function () { var h = D.documentElement.scrollHeight - W.innerHeight; if (h < 80 || (W.scrollY || 0) / h * 100 >= r.scroll) go(); }, out = function (e) { if (!e.relatedTarget && e.clientY <= 0) go(); };
      function off() { W.removeEventListener('scroll', scroll); D.removeEventListener('mouseout', out); }
      if (r.after != null) setTimeout(go, r.after * 1000);
      if (r.scroll) W.addEventListener('scroll', scroll, { passive: true });
      if (r.leaving) {
        D.addEventListener('mouseout', out);
        if (W.innerWidth < 700) { var top = 0; W.addEventListener('scroll', function () { var y = W.scrollY; top = Math.max(top, y); if (top > 600 && top - y > 350) go(); }, { passive: true }); } // phones have no mouse: quickly back up
      }
      if (r.after == null && !r.scroll && !r.leaving) setTimeout(go, 200);
    });
  }
  function flat(b) { return b.kind === 'top' || b.kind === 'bottom'; }
  function half(b) { // the same person always sees the same version
    if (!b.other) return 1;
    var s = (may() ? key() : temp('sy_h') || (temp('sy_h', String(Math.random())), temp('sy_h'))) + b.id, h = 0;
    for (var i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0;
    return h & 4 ? 2 : 1;
  }
  function open(b, again) {
    loading = loading || new Promise(function (ok, no) { var s = D.createElement('script'); s.src = C.origin + '/w/box.js'; s.onload = ok; s.onerror = no; D.head.appendChild(s); });
    var mine = round;
    loading.then(function () {
      if (mine !== round || !flat(b) && big) return;
      var n = half(b), x = {}, m;
      for (var i in b) x[i] = b[i];
      if (n === 2) { x.content = b.other; }
      if (!again) { m = memory(); m[b.id] = { t: Date.now(), d: m[b.id] && m[b.id].d }; memory(m); temp('sy_s', (temp('sy_s') || []).concat(b.id)); }
      var post = function (o) { o.box = b.id; o.n = n; o.v = key(); o.p = L.pathname; return fetch(C.url + '/b', { method: 'POST', body: JSON.stringify(o), keepalive: true, credentials: 'omit' }); };
      var finish = function () { var m = memory(); m[b.id] = { t: Date.now(), d: 1 }; memory(m); };
      var shut = W.__sybox(x, { cart: Math.max(0, worth()), gone: function () { if (flat(b)) delete bars[b.id]; else big = null; },
        say: function (a) { if (again && a === 'shown') return; if (a === 'clicked') finish(); post({ a: a }).catch(function () {}); },
        push: function (ok, no) { allow(ok, no); },
        send: function (v, ok, no) { post({ a: 'done', f: v, r: (product() || {}).id }).then(function (r) { return r.json().then(function (j) { if (r.ok) { finish(); ok(j); } else no(j.error && j.error.message || 'Please try again.'); }); }).catch(function () { no('Please try again.'); }); } });
      if (flat(b)) bars[b.id] = shut; else big = shut;
    }).catch(function () { loading = null; });
  }
  function bought() { // the cart changed: bars count again, others may fit now
    var l = boxes; if (!l.length) return;
    arm(l);
    l.forEach(function (b) { if (bars[b.id] && /\{\{missing\}\}/.test(JSON.stringify([b.content, b.other]))) { bars[b.id](); open(b, true); } });
  }

  // ── notifications ──
  function told() { try { return JSON.parse(localStorage.getItem('sy_p') || 'null'); } catch (e) { return null; } }
  function keep(x) { try { x ? localStorage.setItem('sy_p', JSON.stringify(x)) : localStorage.removeItem('sy_p'); } catch (e) { /* closed */ } }
  function ours() { return new URL(C.push.url).origin === L.origin; } // a page on our own address needs no window
  function direct() { return C.push.file || ours(); }
  function askable() { // can this browser show notifications, and was nothing decided yet
    return !!(C.push && W.isSecureContext && N.serviceWorker && W.PushManager && W.Notification) && !told() && !(direct() && Notification.permission === 'denied');
  }
  function tellPush(act, x) { return fetch(C.push.url + (act ? '/' + act : ''), { method: 'POST', body: JSON.stringify(x), keepalive: true, credentials: 'omit' }); }
  function allow(ok, no) { // only after a click, browsers want it so
    ok = ok || function () {}; no = no || function () {};
    var had = told();
    if (had && had.c) return ok();
    if (!C.push || !W.isSecureContext || !N.serviceWorker || !W.PushManager || !W.Notification) return no('');
    var v = key();
    if (!direct()) {
      var w = W.open(C.push.url + '?v=' + v + '&p=' + encodeURIComponent(L.pathname) + '&o=' + encodeURIComponent(L.origin), 'sy_push', 'width=460,height=560');
      if (!w) return no('');
      var hear = function (e) {
        if (e.origin !== new URL(C.push.url).origin || !e.data || e.data.sy !== 'push') return;
        W.removeEventListener('message', hear); clearInterval(watch);
        if (e.data.code) { keep({ c: e.data.code, v: v }); ok(); } else { keep({ no: 1 }); no(''); }
      }, watch = setInterval(function () { if (w.closed) { clearInterval(watch); setTimeout(function () { W.removeEventListener('message', hear); if (!told()) no(''); }, 500); } }, 700);
      W.addEventListener('message', hear);
      return;
    }
    Notification.requestPermission().then(function (p) {
      if (p !== 'granted') return no('');
      var at = new URL(C.push.url).pathname;
      return (ours() ? N.serviceWorker.register(at + '/sw.js', { scope: at + '/' }) : N.serviceWorker.register(C.push.file, { scope: '/sy-push/' })).then(function (r) { // a scope of its own: the shop may have such a program already
        return new Promise(function (go) { var x = r.active || r.waiting || r.installing; if (x.state === 'activated') return go(r); x.addEventListener('statechange', function () { if (x.state === 'activated') go(r); }); });
      }).then(function (r) { return r.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: C.push.key }); }).then(function (x) {
        var j = x.toJSON(); j.v = v; j.p = L.pathname; j.l = N.language; j.own = !ours();
        return tellPush('', j);
      }).then(function (r) { return r.json().then(function (j) { if (!r.ok) throw new Error(j.error && j.error.message); keep({ c: j.code, v: v, d: 1 }); ok(); }); });
    }).catch(function (e) { no(e && e.message || ''); });
  }
  function same() { // tell when somebody else uses this browser now, or when the permission was taken back
    var x = told(), v = key();
    if (!C.push || !x || !x.c) return;
    if (x.d && W.Notification && Notification.permission !== 'granted') { keep(null); tellPush('off', { c: x.c }).catch(function () {}); return; }
    if (v && x.v !== v) tellPush('who', { c: x.c, v: v }).then(function () { x.v = v; keep(x); }).catch(function () {});
  }

  function api(what, a, b) {
    if (what === 'who') { if (may() && a) { clearTimeout(timer); send({ who: a }); } }
    else if (what === 'product') add('product', { n: String(a.name || '').slice(0, 200), id: String(a.id || a.sku || L.pathname), price: num(a.price), cur: a.currency, img: a.image, stock: a.available !== false });
    else if (what === 'cart') cart(a || { items: [] });
    else if (what === 'order') sold(a || {});
    else if (what === 'event') add('own', { n: String(a || '').slice(0, 100), d: b });
    else if (what === 'agree') { var x = D.getElementById('sy-ask'); if (x) x.remove(); agree(a !== false); }
    else if (what === 'forget') { put(KEY, '', 0); if (may()) fresh(); }
    else if (what === 'push') { if (a === 'off') { var p = told(); keep(null); if (p && p.c) tellPush('off', { c: p.c }).catch(function () {}); } else allow(typeof a === 'function' ? a : null, typeof b === 'function' ? b : null); }
    else if (what === 'on') hooks.push(a);
  }
  function reviews() { // the reviews of the shop, where its page has a place for them
    if (!D.querySelector('[data-sy-reviews],[data-sy-stars]')) return;
    if (W.__syreviews) { W.__syreviews.fill && W.__syreviews.fill(); return; }
    var words = { somebody: 'A customer', bought: 'Bought it', picture: 'Picture of a customer', count: '{n} reviews', more: 'More reviews' }, own = D.querySelector('[data-sy-words]');
    try { var x = JSON.parse(own.getAttribute('data-sy-words')); for (var i in x) words[i] = String(x[i]); } catch (e) { /* English */ }
    W.__syreviews = { url: C.url, accent: C.accent, product: product, words: words };
    var s = D.createElement('script'); s.src = C.origin + '/w/reviews.js'; s.async = true; D.head.appendChild(s);
  }
  function start() {
    var m = L.search.match(/[?&]sy=([\w-]+)/), h = L.hash;
    if (h === '#sy-off' || h === '#sy-on') { put(OFF, h === '#sy-off' ? '1' : '', 3650); alert(h === '#sy-off' ? C.offText : C.onText); }
    if (m) { var u = new URL(L.href); u.searchParams.delete('sy'); history.replaceState(history.state, '', u.pathname + u.search + u.hash); }
    if (D.visibilityState !== 'hidden') since = Date.now();
    page(); listen(); bar(); reviews(); same();
    if (m && may()) send({ c: m[1] });
    var old = W.switchyard && W.switchyard.q || [];
    W.switchyard = api; for (var i = 0; i < old.length; i++) api.apply(null, old[i]);
  }
  if (D.readyState === 'loading') D.addEventListener('DOMContentLoaded', start); else start();
})();
