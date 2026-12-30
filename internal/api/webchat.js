/* The chat window of a website. All words of people are text, never code. It keeps nothing until somebody writes. */
(function () {
  'use strict';
  var C = __CONFIG__, W = window, D = document, L = location, N = navigator, shown = C && D.currentScript && D.currentScript.src;
  if (C && W.__sychat) return;
  if (C) W.__sychat = C.id;
  if (shown) C.url = new URL(shown).origin + '/c/' + C.id; // a company may use its own name

  var WORDS = {
    en: { help: 'Find an answer', none: 'We found nothing for this. Write to us.', helped: 'Did this help?', yes: 'Yes', no: 'No', page: 'Open as a page', back: 'Back', ask: 'Write to us', check: 'Please check: ', button: 'Chat with us', close: 'Close', write: 'Write a message', send: 'Send', file: 'Send a file', here: 'We are here', gone: 'We are away at the moment', typing: 'is writing', name: 'Your name', email: 'Email address', phone: 'Phone number', start: 'Start the chat', skip: 'Skip', who: 'Who are we talking to?', reach: 'Where can we reach you?', save: 'Save', saved: 'Thank you. We answer you there too.', end: 'End the chat', ended: 'You ended the chat. Write again whenever you like.', rate: 'How was our help?', rated: 'Thank you for your answer.', failed: 'Not sent.', again: 'Try again', big: 'Choose a file of at most 10 MB.', robot: 'Assistant', team: 'Team', by: 'Chat by', open: 'Open', offline: 'No connection. We keep trying.', stars: 'of 5 stars', news: 'New messages' },
    ur: { help: 'جواب تلاش کریں', none: 'اس بارے میں کچھ نہیں ملا۔ ہمیں لکھیں۔', helped: 'کیا اس سے مدد ملی؟', yes: 'جی ہاں', no: 'نہیں', page: 'صفحے پر کھولیں', back: 'واپس', ask: 'ہمیں لکھیں', check: 'براہ کرم درست کریں: ', button: 'ہم سے بات کریں', close: 'بند کریں', write: 'پیغام لکھیں', send: 'بھیجیں', file: 'فائل بھیجیں', here: 'ہم موجود ہیں', gone: 'ہم اس وقت موجود نہیں', typing: 'لکھ رہے ہیں', name: 'آپ کا نام', email: 'ای میل', phone: 'فون نمبر', start: 'بات شروع کریں', skip: 'رہنے دیں', who: 'آپ کا تعارف؟', reach: 'ہم آپ سے کہاں رابطہ کریں؟', save: 'محفوظ کریں', saved: 'شکریہ۔ ہم وہاں بھی جواب دیں گے۔', end: 'بات ختم کریں', ended: 'آپ نے بات ختم کر دی۔ جب چاہیں دوبارہ لکھیں۔', rate: 'ہماری مدد کیسی رہی؟', rated: 'جواب کا شکریہ۔', failed: 'نہیں بھیجا جا سکا۔', again: 'دوبارہ کوشش کریں', big: 'زیادہ سے زیادہ 10 MB کی فائل چنیں۔', robot: 'معاون', team: 'ٹیم', by: 'چیٹ بذریعہ', open: 'کھولیں', offline: 'رابطہ نہیں۔ ہم کوشش کر رہے ہیں۔', stars: '/ 5', news: 'نئے پیغامات' },
    ar: { help: 'ابحث عن إجابة', none: 'لم نجد شيئًا عن هذا. اكتب لنا.', helped: 'هل أفادك هذا؟', yes: 'نعم', no: 'لا', page: 'افتحه كصفحة', back: 'رجوع', ask: 'اكتب لنا', check: 'يرجى التحقق: ', button: 'تحدث معنا', close: 'إغلاق', write: 'اكتب رسالة', send: 'إرسال', file: 'إرسال ملف', here: 'نحن هنا', gone: 'لسنا متاحين الآن', typing: 'يكتب', name: 'اسمك', email: 'البريد الإلكتروني', phone: 'رقم الهاتف', start: 'ابدأ المحادثة', skip: 'تخطٍ', who: 'مع من نتحدث؟', reach: 'أين يمكننا الوصول إليك؟', save: 'حفظ', saved: 'شكرًا. سنجيبك هناك أيضًا.', end: 'إنهاء المحادثة', ended: 'أنهيت المحادثة. اكتب لنا متى شئت.', rate: 'كيف كانت مساعدتنا؟', rated: 'شكرًا على إجابتك.', failed: 'لم تُرسل.', again: 'حاول مرة أخرى', big: 'اختر ملفًا لا يزيد عن 10 ميغابايت.', robot: 'مساعد', team: 'الفريق', by: 'الدردشة من', open: 'فتح', offline: 'لا يوجد اتصال. نواصل المحاولة.', stars: 'من 5', news: 'رسائل جديدة' },
    es: { help: 'Buscar una respuesta', none: 'No hemos encontrado nada. Escríbenos.', helped: '¿Te ha servido?', yes: 'Sí', no: 'No', page: 'Abrir como página', back: 'Volver', ask: 'Escríbenos', check: 'Revisa: ', button: 'Habla con nosotros', close: 'Cerrar', write: 'Escribe un mensaje', send: 'Enviar', file: 'Enviar un archivo', here: 'Estamos aquí', gone: 'Ahora no estamos', typing: 'está escribiendo', name: 'Tu nombre', email: 'Correo electrónico', phone: 'Teléfono', start: 'Empezar', skip: 'Omitir', who: '¿Con quién hablamos?', reach: '¿Dónde podemos responderte?', save: 'Guardar', saved: 'Gracias. También te respondemos ahí.', end: 'Terminar el chat', ended: 'Has terminado el chat. Escribe de nuevo cuando quieras.', rate: '¿Qué tal nuestra ayuda?', rated: 'Gracias por tu respuesta.', failed: 'No se envió.', again: 'Intentar de nuevo', big: 'Elige un archivo de 10 MB como máximo.', robot: 'Asistente', team: 'Equipo', by: 'Chat de', open: 'Abrir', offline: 'Sin conexión. Seguimos intentando.', stars: 'de 5 estrellas', news: 'Mensajes nuevos' },
    fr: { help: 'Trouver une réponse', none: 'Nous n’avons rien trouvé. Écrivez-nous.', helped: 'Cela vous a aidé ?', yes: 'Oui', no: 'Non', page: 'Ouvrir la page', back: 'Retour', ask: 'Écrivez-nous', check: 'À vérifier : ', button: 'Écrivez-nous', close: 'Fermer', write: 'Écrivez un message', send: 'Envoyer', file: 'Envoyer un fichier', here: 'Nous sommes là', gone: 'Nous sommes absents', typing: 'écrit', name: 'Votre nom', email: 'Adresse e-mail', phone: 'Téléphone', start: 'Commencer', skip: 'Passer', who: 'À qui parlons-nous ?', reach: 'Où pouvons-nous vous répondre ?', save: 'Enregistrer', saved: 'Merci. Nous vous répondons aussi là-bas.', end: 'Terminer', ended: 'Vous avez terminé la discussion. Écrivez de nouveau quand vous voulez.', rate: 'Comment était notre aide ?', rated: 'Merci pour votre réponse.', failed: 'Non envoyé.', again: 'Réessayer', big: 'Choisissez un fichier de 10 Mo au maximum.', robot: 'Assistant', team: 'Équipe', by: 'Chat par', open: 'Ouvrir', offline: 'Pas de connexion. Nous réessayons.', stars: 'sur 5 étoiles', news: 'Nouveaux messages' }
  };
  var CSS = ':host{all:initial}*{box-sizing:border-box;margin:0}[hidden]{display:none!important}' +
    '.r{--f:system-ui,-apple-system,"Segoe UI",Roboto,"Noto Sans","Noto Sans Arabic",sans-serif;font:15px/1.5 var(--f);color:var(--ink);-webkit-font-smoothing:antialiased;text-align:start}' +
    'button,input,textarea{font:inherit;color:inherit}button{cursor:pointer}svg{display:block;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}' +
    ':focus-visible{outline:3px solid var(--a);outline-offset:2px}.l:focus-visible,.h :focus-visible{outline-color:var(--on);outline-offset:-5px}' +
    '.l{position:fixed;bottom:var(--gy);height:56px;min-width:56px;border:0;border-radius:28px;background:var(--a);color:var(--on);display:flex;align-items:center;justify-content:center;gap:10px;padding:0 15px;font-weight:600;box-shadow:0 6px 22px rgba(8,18,45,.28);transition:transform .16s}.l:hover{transform:translateY(-2px)}.l span{padding-inline-end:6px}' +
    '.l i{position:absolute;top:-3px;inset-inline-end:-3px;min-width:21px;height:21px;border-radius:11px;background:#c8322b;color:#fff;font:700 12px/21px var(--f);text-align:center;padding:0 6px;font-style:normal;box-shadow:0 0 0 2px var(--bg)}' +
    '.right .l,.right .w,.right .t{right:var(--gx)}.left .l,.left .w,.left .t{left:var(--gx)}' +
    '.w{position:fixed;bottom:calc(var(--gy) + 70px);width:384px;max-width:calc(100vw - 24px);height:min(640px,calc(100vh - var(--gy) - 92px));background:var(--bg);border:1px solid var(--line);border-radius:14px;box-shadow:0 18px 60px rgba(8,18,45,.26);display:flex;flex-direction:column;overflow:hidden;animation:up .2s cubic-bezier(.2,.8,.3,1)}' +
    '.full .w{position:fixed;inset:0;width:auto;max-width:none;height:auto;border:0;border-radius:0;animation:none;box-shadow:none}.full .h,.full .m,.full .c,.full .f{padding-inline:max(16px,calc(50vw - 360px))}' +
    '.h{background:var(--a);color:var(--on);padding:15px 16px;display:flex;align-items:center;gap:10px;flex:none}.h div{flex:1;min-width:0}.h b{display:block;font-size:16.5px;line-height:1.3;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.h small{font-size:13px;opacity:.92;display:flex;align-items:center;gap:6px}.h small::before{content:"";width:8px;height:8px;border-radius:50%;background:var(--on);opacity:.95}.away .h small::before{background:none;box-shadow:inset 0 0 0 1.6px var(--on)}' +
    '.h button{border:0;background:none;color:var(--on);height:36px;border-radius:8px;display:grid;place-items:center;padding:0 9px;font-size:13px;white-space:nowrap}.h button:hover{background:color-mix(in srgb,var(--on) 16%,transparent)}' +
    '.m{flex:1;overflow:auto;padding:16px;display:flex;flex-direction:column;gap:3px;overscroll-behavior:contain;background:var(--bg)}' +
    '.g{align-self:flex-start;max-width:86%;margin-top:9px;font-size:12.5px;color:var(--soft)}' +
    '.b{align-self:flex-start;max-width:86%;padding:9px 13px;border-radius:4px 14px 14px 14px;background:var(--field);white-space:pre-wrap;overflow-wrap:anywhere;margin-top:3px}[dir=rtl] .b{border-radius:14px 4px 14px 14px}.b.me{align-self:flex-end;background:var(--a);color:var(--on);border-radius:14px 14px 4px 14px;margin-top:7px}[dir=rtl] .b.me{border-radius:14px 14px 14px 4px}.b a{color:inherit;text-decoration:underline;text-underline-offset:2px}.b.wait{opacity:.6}' +
    '.b.pic{padding:0;background:none;border-radius:12px;overflow:hidden}.b.pic img,.b.pic video{display:block;max-width:100%;max-height:260px;border-radius:12px}.b audio{display:block;max-width:240px}.doc{display:flex;gap:9px;align-items:center;font-weight:500}.doc svg{flex:none}' +
    '.at{font-size:11.5px;color:var(--soft);margin-top:4px}.at.me{align-self:flex-end}.no{align-self:flex-end;font-size:13px;color:var(--bad)}.no button{border:0;background:none;color:inherit;text-decoration:underline;padding:3px}' +
    '.q{display:flex;flex-wrap:wrap;gap:7px;margin-top:9px}.q button,.q a{border:1px solid var(--a);background:var(--bg);color:var(--at);border-radius:18px;padding:7px 14px;font-weight:550;text-decoration:none;font-size:14.5px}.q button:hover,.q a:hover{background:var(--field)}' +
    '.k{display:flex;gap:10px;overflow-x:auto;padding:8px 2px 6px;scroll-snap-type:x mandatory;flex:none}.k>*{flex:0 0 190px;border:1px solid var(--line);border-radius:12px;overflow:hidden;scroll-snap-align:start;color:var(--ink);text-decoration:none;display:flex;flex-direction:column;background:var(--bg)}.k img{width:100%;height:120px;object-fit:cover;background:var(--field)}.k p{padding:9px 11px;font-size:14px}.k b{display:block;font-weight:600}.k u{margin-top:auto;padding:8px 11px;border-top:1px solid var(--line);color:var(--at);text-decoration:none;font-weight:600;font-size:14px}' +
    '.d{align-self:flex-start;display:flex;gap:4px;padding:13px;background:var(--field);border-radius:4px 14px 14px;margin-top:6px}.d i{width:7px;height:7px;border-radius:50%;background:var(--soft);animation:dot 1.1s infinite}.d i:nth-child(2){animation-delay:.16s}.d i:nth-child(3){animation-delay:.32s}' +
    '.p{border:1px solid var(--line);border-radius:12px;padding:14px;display:grid;gap:10px;margin-top:12px;background:var(--bg)}.p h2{font:650 15.5px/1.35 var(--f)}.p label{display:grid;gap:3px;font-size:13.5px;font-weight:500}.p input{border:1px solid var(--edge);border-radius:8px;background:var(--bg);padding:9px 11px;min-height:42px;font-size:16px;font-weight:400;width:100%}.p .go{border:0;border-radius:8px;background:var(--a);color:var(--on);font-weight:600;min-height:42px;padding:8px 16px}.p .sk{border:0;background:none;color:var(--soft);padding:6px;text-decoration:underline}.p em{font-style:normal;color:var(--bad);font-size:13.5px}' +
    '.s{display:flex;gap:4px;direction:ltr}.s button{border:0;background:none;padding:5px;color:var(--at);border-radius:8px}.s button.on svg{fill:currentColor}' +
    '.i{align-self:center;color:var(--soft);font-size:13.5px;margin-top:12px;text-align:center}' +
    '.c{display:flex;align-items:flex-end;gap:6px;padding:10px;border-top:1px solid var(--line);flex:none;background:var(--bg)}.c textarea{flex:1;border:1px solid var(--edge);border-radius:10px;background:var(--bg);padding:9px 12px;font-size:16px;line-height:1.4;max-height:120px;min-height:42px;resize:none;display:block}.c button,.c label{border:0;background:none;width:42px;height:42px;border-radius:10px;display:grid;place-items:center;color:var(--soft);cursor:pointer;flex:none}.c .go{background:var(--a);color:var(--on)}.c .go:disabled{opacity:.45;cursor:default}[dir=rtl] .c .go svg{transform:scaleX(-1)}.c label:focus-within{outline:3px solid var(--a)}.c input{position:absolute;width:1px;height:1px;opacity:0}' +
    '.f{padding:0 12px 9px;display:flex;justify-content:space-between;gap:12px;font-size:12px;color:var(--soft);flex:none;background:var(--bg)}.f a{color:inherit}.f:empty{display:none}' +
    '.t{position:fixed;bottom:calc(var(--gy) + 68px);width:300px;max-width:calc(100vw - 32px);background:var(--bg);border:1px solid var(--line);border-radius:12px;box-shadow:0 12px 40px rgba(8,18,45,.2);padding:14px 16px;animation:up .22s}.t p{white-space:pre-wrap;overflow-wrap:anywhere;padding-inline-end:24px;cursor:pointer;display:-webkit-box;-webkit-line-clamp:6;-webkit-box-orient:vertical;overflow:hidden}.t .x{position:absolute;top:7px;inset-inline-end:7px;border:0;background:none;width:32px;height:32px;border-radius:50%;display:grid;place-items:center;color:var(--soft)}.t small{color:var(--soft);display:block}' +
    '.hb{border:1px solid var(--line);border-radius:12px;margin-top:14px;overflow:hidden;flex:none}.hs{display:flex;align-items:center;gap:9px;padding:0 13px;color:var(--soft)}.hs input{border:0;background:none;outline:0;flex:1;min-width:0;min-height:46px;font-size:16px;color:var(--ink)}.hb:focus-within,.ah .hs:focus-within{border-color:var(--a);box-shadow:0 0 0 1px var(--a)}.hl{display:grid}.hl button{border:0;border-top:1px solid var(--line);background:none;color:var(--ink);text-align:start;padding:11px 14px;font-weight:550;font-size:14.5px}.hl button:hover{background:var(--field)}.hl small{display:block;font-weight:400;color:var(--soft);font-size:13px;margin-top:2px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.hl p{padding:12px 14px;border-top:1px solid var(--line);color:var(--soft);font-size:14px}' +
    '.a{flex:1;overflow:auto;background:var(--bg);display:flex;flex-direction:column}.ab{position:sticky;top:0;background:var(--bg);border-bottom:1px solid var(--line);padding:6px 8px;display:flex;justify-content:space-between;gap:8px;z-index:1}.ab button,.ab a{border:0;background:none;color:var(--at);font-weight:600;font-size:14px;min-height:36px;padding:0 9px;border-radius:8px;display:flex;align-items:center;gap:5px;text-decoration:none}.ab button:hover,.ab a:hover{background:var(--field)}[dir=rtl] .ab svg{transform:scaleX(-1)}.ah{padding:14px 16px}.ah .hs,.ah .hl{border:1px solid var(--line);border-radius:12px}.ah .hl{margin-top:12px;overflow:hidden}.ah .hl>:first-child{border-top:0}.ah .hl:empty{display:none}' +
    '.x{padding:16px 18px 22px;overflow-wrap:anywhere;font-size:15px;line-height:1.6}.x h1{font:680 20px/1.3 var(--f);margin:0 0 8px}.x .su{color:var(--soft);margin-bottom:12px}.x h2{font:650 17px/1.35 var(--f);margin:20px 0 6px}.x h3,.x h4{font:650 15.5px/1.4 var(--f);margin:16px 0 4px}.x p{margin:0 0 11px}.x ul,.x ol{margin:0 0 12px;padding-inline-start:21px}.x li{margin-bottom:5px}.x img{max-width:100%;height:auto;border-radius:9px;display:block;margin:10px 0}.x a{color:var(--at)}.x blockquote{margin:12px 0;padding:10px 14px;border-inline-start:3px solid var(--a);background:var(--field);border-radius:4px}.x table{border-collapse:collapse;width:100%;font-size:14px;margin:0 0 12px}.x td,.x th{border:1px solid var(--line);padding:6px 9px;text-align:start}.x pre{overflow:auto;background:var(--field);padding:10px;border-radius:8px}.vo{border-top:1px solid var(--line);margin:4px 18px 0;padding:14px 0 18px;display:flex;flex-wrap:wrap;gap:8px 10px;align-items:center;font-weight:600;font-size:14.5px}.vo button{border:1px solid var(--edge);background:var(--bg);color:var(--ink);border-radius:18px;padding:6px 18px;font-weight:600}.vo button:hover{background:var(--field)}.vo .as{border-color:var(--a);color:var(--at)}' +
    '.cb{position:absolute;inset:0;z-index:5;background:var(--bg)}.cb iframe{border:0;width:100%;height:100%;display:block;color-scheme:normal}.live{background:rgba(255,255,255,.28)!important}' +
    '.trap{position:absolute;left:-9999px;width:1px;height:1px;overflow:hidden}.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}' +
    '@keyframes up{from{opacity:0;transform:translateY(12px)}}@keyframes dot{30%{transform:translateY(-4px)}60%{transform:none}}@media(prefers-reduced-motion:reduce){*{animation:none!important;transition:none!important}}' +
    '@media(max-width:520px){.r:not(.full):not(.pre) .w{inset:0;width:auto;max-width:none;height:auto;border:0;border-radius:0}.r.isopen .l{display:none}}';

  function el(tag, cls, text) { var e = D.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function icon(d, size) { var n = 'http://www.w3.org/2000/svg', s = D.createElementNS(n, 'svg'), p = D.createElementNS(n, 'path'); s.setAttribute('viewBox', '0 0 24 24'); s.setAttribute('width', size || 22); s.setAttribute('height', size || 22); s.setAttribute('aria-hidden', 'true'); p.setAttribute('d', d); s.appendChild(p); return s; }
  var I = { phone: 'M6.500 3.500h3l1.500 4-2 1.500a11 11 0 0 0 6 6l1.500-2 4 1.500v3a2 2 0 0 1-2 2A15.500 15.500 0 0 1 4.500 5.500a2 2 0 0 1 2-2z', chat: 'M21 12a8 8 0 0 1-8 8H4l1.8-3.2A8 8 0 1 1 21 12ZM9 11h8M9 14.5h5', x: 'M6 6l12 12M18 6L6 18', down: 'M6 9l6 6 6-6', send: 'M4 12l16-8-5 16-3.5-6.5L4 12Zm7.5 1.5L20 4', clip: 'M20 11.5l-8.2 8.2a5 5 0 0 1-7.1-7.1l8.6-8.6a3.4 3.4 0 0 1 4.8 4.8l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8', file: 'M7 3h7l5 5v13H7zM14 3v5h5', book: 'M5 4h13a1 1 0 0 1 1 1v15H7a2 2 0 0 1-2-2zM5 18a2 2 0 0 1 2-2h12', find: 'M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM20 20l-4-4', back: 'M15 5l-7 7 7 7', star: 'M12 3.5l2.6 5.5 6 .8-4.4 4.2 1.1 6-5.3-3-5.3 3 1.1-6l-4.400-4.200 6-.8z' };
  function lum(c) { var l = 0; [.2126, .7152, .0722].forEach(function (w, i) { var x = parseInt(c.substr(1 + 2 * i, 2), 16) / 255; l += w * (x <= .04045 ? x / 12.92 : Math.pow((x + .055) / 1.055, 2.4)); }); return l; }
  function mem(k, v) { try { if (v === undefined) return localStorage.getItem(k) || ''; v ? localStorage.setItem(k, v) : localStorage.removeItem(k); } catch (e) { return mem.x[k] = v === undefined ? mem.x[k] || '' : v; } }
  mem.x = {};
  function rid() { var a = new Uint8Array(12), s = ''; crypto.getRandomValues(a); for (var i = 0; i < 12; i++) s += ('0' + a[i].toString(16)).slice(-2); return s; }
  function fits(list, path) { return list.some(function (p) { return new RegExp('^' + p.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*') + '/?$').test(path); }); }

  function chat(C, pre) { // pre: only for looking, nothing is sent
    var T = {}, lang = C.lang === 'auto' ? (D.documentElement.lang || N.language || 'en').slice(0, 2).toLowerCase() : C.lang, K = 'sy_chat_' + C.id;
    if (C.lang === 'auto' && !WORDS[lang]) lang = (N.language || 'en').slice(0, 2).toLowerCase();
    if (!WORDS[lang]) lang = 'en';
    for (var k in WORDS.en) T[k] = (C.words || {})[k] || WORDS[lang][k] || WORDS.en[k];
    var rtl = lang === 'ur' || lang === 'ar', token = pre ? '' : mem(K), who = W.SwitchyardChatUser || null, link = '';
    var list = [], ids = {}, waiting = [], seen = 0, open = pre ? C.isOpen !== false : true, ready = !!pre, known = {}, given = {}, passed = false, ended = false, rated = 0, invite = null, askNow = false, typing = 0, lost = false, up = false, line = null, tries = 0, lastPath = '';
    if (C.page && /^#c=/.test(L.hash)) { link = L.hash.slice(3); history.replaceState(null, '', L.pathname); }

    var host = el('div'), root = host.attachShadow({ mode: 'open' }), box = el('div', 'r ' + (C.side || 'right') + (C.page ? ' full' : '') + (pre ? ' pre' : ''));
    try { var sheet = new CSSStyleSheet(); sheet.replaceSync(CSS); root.adoptedStyleSheets = [sheet]; } catch (e) { root.appendChild(el('style', '', CSS)); }
    host.id = 'sy-chat';
    host.style.cssText = 'position:fixed;z-index:2147481000;top:0;left:0;width:0;height:0';
    box.dir = rtl ? 'rtl' : 'ltr'; box.lang = lang;
    var wide = matchMedia('(prefers-color-scheme:dark)');
    function paint() {
      var dark = C.look === 'dark' || C.look === 'auto' && wide.matches, a = dark ? C.dark : C.light;
      var v = dark ? { bg: '#172033', ink: '#e9eef9', soft: '#a7b3cb', line: '#2c3853', edge: '#4d5c7d', field: '#24304a', bad: '#ff9a92' } : { bg: '#ffffff', ink: '#111a2e', soft: '#586682', line: '#dde3ee', edge: '#a3afc6', field: '#eff2f8', bad: '#b3261e' };
      v.a = a; v.at = a; v.on = lum(a) > .19 ? '#0d1526' : '#ffffff'; v.gx = (C.gx || 0) + 'px'; v.gy = (C.gy || 0) + 'px';
      for (var i in v) box.style.setProperty('--' + i, v[i]);
    }
    paint(); if (wide.addEventListener) wide.addEventListener('change', paint);

    // ── the parts ──
    var launch = el('button', 'l'), badge = el('i'), win = el('section', 'w'), head = el('header', 'h'), room = el('div', 'm'), bar = el('form', 'c'), text = el('textarea'), go = el('button', 'go'), foot = el('footer', 'f'), tease = null, quiet = el('div', 'sr'), state = el('small'), stop = el('button', '', T.end);
    launch.type = 'button'; launch.appendChild(icon(I.chat, 26)); launch.setAttribute('aria-label', C.label || T.button); launch.setAttribute('aria-expanded', 'false'); badge.hidden = true;
    if (C.label) launch.appendChild(el('span', '', C.label));
    launch.appendChild(badge);
    win.setAttribute('role', C.page ? 'main' : 'dialog'); win.setAttribute('aria-label', C.title || T.button); win.hidden = true;
    var names = el('div'); names.appendChild(el('b', '', C.title)); names.appendChild(state); head.appendChild(names);
    var desk = el('div', 'a'), helpBtn = null; desk.hidden = true;
    if (C.help) { helpBtn = el('button'); helpBtn.type = 'button'; helpBtn.title = T.help; helpBtn.setAttribute('aria-label', T.help); helpBtn.appendChild(icon(I.book, 20)); helpBtn.onclick = function () { if (desk.hidden) answers(''); else chatBack(); }; head.appendChild(helpBtn); }
    if (C.call) { // the call runs in a window of its own inside this one, and goes on while people write
      var callBtn = el('button'), callBox = el('div', 'cb'), callFrame = null, calling = false, callHome = new URL(C.call.url).origin; callBox.hidden = true; callBtn.type = 'button'; callBtn.appendChild(icon(I.phone, 20)); win.appendChild(callBox);
      var callSay = function () { var t = calling ? 'Back to the call' : C.call.label; callBtn.title = t; callBtn.setAttribute('aria-label', t); callBtn.classList.toggle('live', calling); }; callSay();
      callBtn.onclick = function () { if (pre) return; if (!callFrame) { callFrame = el('iframe'); callFrame.title = C.call.label; callFrame.allow = 'microphone; autoplay'; callFrame.src = C.call.url; callBox.appendChild(callFrame); } callBox.hidden = false; };
      W.addEventListener('message', function (e) {
        if (!callFrame || e.origin !== callHome || e.source !== callFrame.contentWindow || !e.data || !e.data.sycall) return; var m = e.data.sycall;
        if (m === 'ready') callFrame.contentWindow.postMessage({ sycall: { page: L.origin + L.pathname, title: D.title, chat: token ? { id: C.id, t: token, name: known.name === true ? '' : known.name, email: known.email === true ? '' : known.email } : null } }, callHome);
        if (m.state) { calling = m.state !== 'ended'; callSay(); if (!calling && callBox.hidden) { callFrame.remove(); callFrame = null; } }
        if (m === 'close') { callBox.hidden = true; if (!calling) { callFrame.remove(); callFrame = null; } callBtn.focus(); }
      });
      head.appendChild(callBtn);
    }
    stop.type = 'button'; stop.hidden = true; head.appendChild(stop);
    if (!C.page) { var shut = el('button'); shut.type = 'button'; shut.appendChild(icon(I.down)); shut.setAttribute('aria-label', T.close); shut.onclick = function () { show(false); launch.focus(); }; head.appendChild(shut); }
    room.setAttribute('role', 'log'); room.setAttribute('aria-label', C.title); room.tabIndex = 0;
    text.rows = 1; text.placeholder = T.write; text.setAttribute('aria-label', T.write); text.maxLength = 4000; text.dir = 'auto';
    if (C.files) { var pick = el('label'), fi = el('input'); fi.type = 'file'; fi.accept = 'image/*,video/mp4,audio/*,application/pdf,.doc,.docx,.xls,.xlsx,.pptx,.txt'; pick.title = T.file; pick.appendChild(icon(I.clip)); pick.appendChild(el('span', 'sr', T.file)); pick.appendChild(fi); fi.onchange = function () { if (fi.files[0]) sendFile(fi.files[0]); fi.value = ''; }; bar.appendChild(pick); }
    go.type = 'submit'; go.disabled = true; go.setAttribute('aria-label', T.send); go.appendChild(icon(I.send));
    bar.appendChild(text); bar.appendChild(go);
    if (C.linkText && C.linkUrl) { var fl = el('a', '', C.linkText); fl.href = C.linkUrl; fl.target = '_blank'; fl.rel = 'noopener'; foot.appendChild(fl); }
    if (C.by) foot.appendChild(el('span', '', T.by + ' ' + C.by));
    quiet.setAttribute('aria-live', 'polite');
    [head, room, desk, bar, foot].forEach(function (e) { win.appendChild(e); });
    if (!C.page) box.appendChild(launch);
    box.appendChild(win); box.appendChild(quiet); root.appendChild(box);

    launch.onclick = function () { show(win.hidden); };
    text.oninput = function () { go.disabled = !text.value.trim(); text.style.height = 'auto'; text.style.height = Math.min(120, text.scrollHeight + 2) + 'px'; if (token && list.length && Date.now() - typing > 4000) { typing = Date.now(); ask('typing', {}).catch(no); } };
    text.onkeydown = function (e) { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); say(text.value); } };
    bar.onsubmit = function (e) { e.preventDefault(); say(text.value); };
    box.addEventListener('keydown', function (e) { if (e.key === 'Escape' && !desk.hidden) chatBack(); else if (e.key === 'Escape' && !C.page && !win.hidden) { show(false); launch.focus(); } });
    stop.onclick = function () { ended = true; draw(); ask('end', {}).catch(no); };
    function no() { /* the page goes on without us */ }

    // ── drawing ──
    function rich(to, t) { // addresses become links, everything else stays text
      String(t).split(/(https?:\/\/[^\s<>"]+[^\s<>"'.,;:!?)\]])/).forEach(function (x, i) { if (i % 2) { var a = el('a', '', x); a.href = x; a.target = '_blank'; a.rel = 'noopener nofollow'; to.appendChild(a); } else if (x) to.appendChild(D.createTextNode(x)); });
    }
    function safe(u) { return /^https?:\/\//.test(u || '') ? u : ''; }
    function bubble(m) {
      var b = el('div', 'b' + (m.me ? ' me' : '') + (m.wait ? ' wait' : '')), f = m.file; b.dir = 'auto';
      if (f && /^image\//.test(f.mime)) { b.className += ' pic'; var a = el('a'), g = el('img'); a.href = f.url; a.target = '_blank'; a.rel = 'noopener'; g.src = f.url; g.alt = f.name || ''; g.onload = function () { if (near) bottom(); }; a.appendChild(g); b.appendChild(a); }
      else if (f && /^video\//.test(f.mime)) { b.className += ' pic'; var v = el('video'); v.controls = true; v.preload = 'metadata'; v.src = f.url; b.appendChild(v); }
      else if (f && /^audio\//.test(f.mime)) { var s = el('audio'); s.controls = true; s.preload = 'none'; s.src = f.url; b.appendChild(s); }
      else if (f) { var d = el('a', 'doc'); d.href = f.url || '#'; d.target = '_blank'; d.rel = 'noopener'; d.appendChild(icon(I.file, 20)); d.appendChild(el('span', '', f.name)); b.appendChild(d); }
      if (m.text && !(m.cards && m.cards.length && m.text.length < 3)) { if (/pic/.test(b.className)) { room.appendChild(b); b = el('div', 'b' + (m.me ? ' me' : '')); b.dir = 'auto'; } rich(b, m.text); }
      if (b.childNodes.length) room.appendChild(b);
      if (m.cards && m.cards.length) { var k = el('div', 'k'); m.cards.forEach(function (c) { var u = safe(c.u), e = el(u ? 'a' : 'div'), p = el('p'); if (u) { e.href = u; e.target = '_blank'; e.rel = 'noopener'; } if (safe(c.image)) { var i = el('img'); i.src = c.image; i.alt = ''; i.loading = 'lazy'; e.appendChild(i); } p.appendChild(el('b', '', c.title)); if (c.text) p.appendChild(D.createTextNode(c.text)); e.appendChild(p); if (u) e.appendChild(el('u', '', T.open)); k.appendChild(e); }); room.appendChild(k); }
    }
    function choices(l, extra) { var q = el('div', 'q'); l.forEach(function (x) { var u = safe(x.u), b = el(u ? 'a' : 'button', '', x.t); if (u) { b.href = u; b.target = '_blank'; b.rel = 'noopener'; } else { b.type = 'button'; b.onclick = function () { say(x.t, x.p); }; } q.appendChild(b); }); if (l.length) room.appendChild(q); }
    function group(by, ai) { room.appendChild(el('div', 'g', ai ? (by ? by + ', ' : '') + T.robot : by || C.title)); }
    function when(t) { var d = new Date(t), now = new Date(), o = { hour: '2-digit', minute: '2-digit' }; if (d.toDateString() !== now.toDateString()) { o.day = 'numeric'; o.month = 'short'; } return d.toLocaleString(lang === 'en' ? N.language : lang, o); }
    function form(title, more, done, skip) {
      var f = el('form', 'p'), err = el('em'), first = null; f.noValidate = true; f.appendChild(el('h2', '', title)); err.setAttribute('role', 'alert');
      C.fields.forEach(function (k) { if (more && known[k]) return; var l = el('label', '', T[k]), i = el('input'); i.name = k; i.type = { email: 'email', phone: 'tel' }[k] || 'text'; i.autocomplete = { name: 'name', email: 'email', phone: 'tel' }[k]; i.value = given[k] || known[k] || ''; i.dir = 'auto'; i.oninput = function () { given[k] = i.value; }; l.appendChild(i); f.appendChild(l); first = first || i; });
      var b = el('button', 'go', more ? T.save : T.start); b.type = 'submit'; f.appendChild(err); f.appendChild(b);
      if (skip) { var s = el('button', 'sk', T.skip); s.type = 'button'; s.onclick = skip; f.appendChild(s); }
      f.onsubmit = function (e) { e.preventDefault(); for (var n = 0; n < f.elements.length; n++) { var x = f.elements[n]; if (!x.name) continue; var v = x.value.trim(); given[x.name] = v; if (!v && C.ask === 'must' && !more || v && (x.name === 'email' && !/^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/.test(v) || x.name === 'phone' && v.replace(/\D/g, '').length < 7)) { err.textContent = T.check + T[x.name]; x.setAttribute('aria-invalid', 'true'); x.focus(); return; } x.removeAttribute('aria-invalid'); } err.textContent = ''; done(err, b); };
      room.appendChild(f); return first;
    }
    var near = true, drawn = '';
    room.onscroll = function () { near = room.scrollHeight - room.scrollTop - room.clientHeight < 60; };
    function bottom() { room.scrollTop = room.scrollHeight; near = true; }
    function need() { return !list.length && !waiting.length && !passed && !who && (C.ask === 'must' || C.ask === 'may') && !C.fields.every(function (k) { return known[k]; }); }
    function draw() {
      var focus = root.activeElement, on = focus && focus.name, all = list.concat(waiting), last = null;
      room.textContent = ''; box.className = box.className.replace(/ away| isopen/g, '') + (open ? '' : ' away') + (win.hidden ? '' : ' isopen');
      state.textContent = lost ? T.offline : open ? T.here : T.gone;
      group('', false);
      room.lastChild.textContent = C.title;
      bubble({ text: invite ? invite.text : open || !C.away ? C.welcome : C.away });
      if (!all.length) { if (invite && invite.buttons.length) choices(invite.buttons.map(function (t) { return { t: t }; })); else if (!need() || C.ask === 'may') choices((C.starters || []).concat(C.items || [])); if (C.help && !invite) room.appendChild(helpBox || (helpBox = finder(true))); }
      all.forEach(function (m, i) {
        if (!m.me && (!last || last.me || last.by !== m.by || last.ai !== m.ai)) group(m.by, m.ai);
        bubble(m);
        var next = all[i + 1];
        if (m.bad) { var e = el('div', 'no', T.failed + ' '), r = el('button', '', T.again); if (m.bad !== true) e.textContent = m.bad + ' '; r.type = 'button'; r.onclick = function () { m.bad = false; m.wait = true; draw(); push(m); }; e.appendChild(r); room.appendChild(e); }
        else if (!m.wait && (!next || next.me !== m.me || next.wait || Date.parse(next.at) - Date.parse(m.at) > 300000)) room.appendChild(el('div', 'at' + (m.me ? ' me' : ''), when(m.at)));
        if (m.buttons && (i === all.length - 1 || m.buttons.some(function (b) { return b.u; }))) choices(i === all.length - 1 ? m.buttons : m.buttons.filter(function (b) { return b.u; }));
        last = m;
      });
      if (Date.now() < typingUntil) { var d = el('div', 'd'); d.setAttribute('role', 'img'); d.setAttribute('aria-label', C.title + ' ' + T.typing); for (var i = 0; i < 3; i++) d.appendChild(el('i')); room.appendChild(d); }
      var f = null;
      if (need()) f = form(T.who, false, function () { passed = true; draw(); text.focus(); }, C.ask === 'may' ? function () { passed = true; given = {}; draw(); text.focus(); } : null);
      else if (askNow && list.length && !known.email && !known.phone && !who && C.ask !== 'no') f = form(T.reach, true, function (err, b) { b.disabled = true; ask('me', given).then(function (a) { known = a.me; askNow = false; note = T.saved; draw(); }, function (e) { b.disabled = false; err.textContent = e.message; }); });
      if (note) room.appendChild(el('p', 'i', note));
      if (ended) { room.appendChild(el('p', 'i', T.ended)); if (C.rate) stars(); }
      bar.hidden = !desk.hidden || need() && C.ask === 'must'; stop.hidden = !list.length || ended || !!pre;
      var n = list.filter(function (m) { return !m.me && m.id > seen; }).length; badge.hidden = !n || !win.hidden; badge.textContent = n > 9 ? '9+' : n;
      if (near || list.length + waiting.length !== drawn) bottom(); drawn = list.length + waiting.length;
      if (on) { var again = room.querySelector('[name=' + on + ']'); if (again) { again.focus(); try { again.setSelectionRange(again.value.length, again.value.length); } catch (e) { /* not for every kind */ } } }
    }
    var note = '', typingUntil = 0;
    function stars() { var p = el('div', 'p'), s = el('div', 's'); p.appendChild(el('h2', '', rated ? T.rated : T.rate)); for (var i = 1; i <= 5; i++) (function (i) { var b = el('button', i <= rated ? 'on' : ''); b.type = 'button'; b.setAttribute('aria-label', i + ' ' + T.stars); b.appendChild(icon(I.star, 26)); b.onclick = function () { rated = i; draw(); room.querySelectorAll('.s button')[i - 1].focus(); ask('rate', { rating: i }).catch(no); }; s.appendChild(b); })(i); p.appendChild(s); room.appendChild(p); }

    // ── answers from the help pages ──
    var helpBox = null, asked = '';
    /** A field with what it finds below. The start of a chat shows what is read most. */
    function finder(top) {
      var b = el('div', top ? 'hb' : 'ah'), f = el('form', 'hs'), i = el('input'), l = el('div', 'hl'), wait = 0, turn = 0; f.setAttribute('role', 'search');
      f.appendChild(icon(I.find, 18)); i.type = 'search'; i.placeholder = T.help; i.setAttribute('aria-label', T.help); i.dir = 'auto'; i.maxLength = 200; f.appendChild(i); b.appendChild(f); b.appendChild(l); l.setAttribute('aria-live', 'polite');
      function find(done) { // counted once, when somebody means it
        var q = i.value.trim(), n = ++turn; clearTimeout(wait);
        ask('help', { text: q, l: lang, k: done && q && q !== asked ? 'asked' : '' }).then(function (a) {
          if (n !== turn || !a.articles) return; if (done && q) asked = q; l.textContent = '';
          a.articles.slice(0, top ? 4 : 8).forEach(function (x) { var c = el('button', '', x.name); c.type = 'button'; c.dir = 'auto'; if (x.summary && !top) c.appendChild(el('small', '', x.summary)); c.onclick = function () { if (q && q !== asked) { asked = q; ask('help', { text: q, l: lang, k: 'asked' }).catch(no); } article(x.id, top ? '' : q); }; l.appendChild(c); });
          if (q && !a.articles.length) l.appendChild(el('p', '', T.none));
          if (top && near) bottom();
        }).catch(no);
      }
      i.oninput = function () { clearTimeout(wait); wait = setTimeout(function () { find(false); clearTimeout(rest); rest = setTimeout(function () { if (i.value.trim().length > 2 && i.value.trim() !== asked) find(true); }, 2500); }, 250); };
      f.onsubmit = function (e) { e.preventDefault(); find(true); }; var rest = 0;
      b.start = function (q) { i.value = q; find(false); }; b.field = i; find(false); return b;
    }
    function chatBack() { desk.hidden = true; room.hidden = false; draw(); text.focus(); }
    function desktop(back) { room.hidden = true; desk.hidden = false; bar.hidden = true; desk.textContent = ''; desk.scrollTop = 0; var h = el('div', 'ab'), b = el('button', '', ''); b.type = 'button'; b.appendChild(icon(I.back, 17)); b.appendChild(el('span', '', T.back)); b.onclick = back; h.appendChild(b); desk.appendChild(h); return h; }
    function answers(q) { desktop(chatBack); var f = finder(false); if (q) f.start(q); desk.appendChild(f); f.field.focus({ preventScroll: true }); }
    /** Only these marks of a text are drawn, everything else becomes plain text. */
    var MARKS = /^(P|H[2-4]|UL|OL|LI|STRONG|B|EM|I|U|S|CODE|PRE|BLOCKQUOTE|FIGURE|FIGCAPTION|TABLE|THEAD|TBODY|TR|TH|TD|BR|HR|A|IMG)$/;
    function lay(from, to) {
      from.childNodes.forEach(function (n) {
        if (n.nodeType === 3) { to.appendChild(D.createTextNode(n.data)); return; }
        if (n.nodeType !== 1 || /^(SCRIPT|STYLE|TEMPLATE|IFRAME|NAV|SVG)$/i.test(n.tagName)) return;
        if (!MARKS.test(n.tagName)) { lay(n, to); return; }
        var e = el(n.tagName), u;
        if (n.tagName === 'A') { u = safe(n.href); if (!u) { lay(n, to); return; } e.href = u; e.target = '_blank'; e.rel = 'noopener'; }
        if (n.tagName === 'IMG') { u = safe(n.src); if (!u) return; e.src = u; e.alt = n.alt || ''; e.loading = 'lazy'; }
        lay(n, e); to.appendChild(e);
      });
    }
    function article(id, q) {
      var from = room.hidden;
      ask('help', { m: id, l: lang }).then(function (a) {
        if (!a.html && !a.name) return;
        var h = desktop(from ? function () { answers(q); } : chatBack), x = el('article', 'x'), doc = new DOMParser().parseFromString(a.html, 'text/html'), base = doc.createElement('base'), v = el('div', 'vo'); base.href = a.url; doc.head.appendChild(base);
        var o = el('a', '', T.page); o.href = safe(a.url) || '#'; o.target = '_blank'; o.rel = 'noopener'; h.appendChild(o);
        x.lang = a.lang || lang; x.dir = /^(ur|ar)$/.test(a.lang) ? 'rtl' : 'ltr'; x.tabIndex = -1; x.appendChild(el('h1', '', a.name)); if (a.summary) x.appendChild(el('p', 'su', a.summary)); lay(doc.body, x); desk.appendChild(x);
        function write() { var w = el('button', 'as', T.ask); w.type = 'button'; w.onclick = chatBack; v.appendChild(w); }
        if (a.votes) { v.setAttribute('role', 'group'); v.appendChild(el('span', '', T.helped)); [[1, T.yes], [-1, T.no]].forEach(function (z) { var c = el('button', '', z[1]); c.type = 'button'; c.onclick = function () { ask('help', { m: id, rating: z[0] }).catch(no); v.textContent = ''; var s = el('span', '', T.rated); s.setAttribute('role', 'status'); s.tabIndex = -1; v.appendChild(s); if (z[0] < 0) write(); s.focus({ preventScroll: true }); }; v.appendChild(c); }); } else write();
        desk.appendChild(v); x.focus({ preventScroll: true });
      }, function (e) { note = e.message; chatBack(); });
    }

    // ── talking to the server ──
    function visitor() { var m = D.cookie.match(/(?:^|; )sy_v=([a-f0-9]{16,40})/); return m ? m[1] : ''; }
    function pack(o) { var b = { t: token, after: list.length ? list[list.length - 1].id : 0, u: L.origin + L.pathname, ti: D.title, r: D.referrer && D.referrer.indexOf(L.origin) !== 0 ? D.referrer.split(/[?#]/)[0].slice(0, 300) : '', l: N.language || '', z: Intl.DateTimeFormat().resolvedOptions().timeZone || '', w: W.innerWidth, v: visitor(), who: who }; for (var k in o) b[k] = o[k]; return b; }
    function reply(r) { if (r.status === 204) return {}; return r.json().then(function (a) { if (!r.ok) { var e = new Error(a.error && a.error.message || T.failed); e.field = a.error && a.error.field; e.code = r.status; throw e; } return a; }); }
    function ask(act, o) { return pre ? Promise.resolve({}) : fetch(C.url + '/' + act, { method: 'POST', body: JSON.stringify(pack(o)), credentials: 'omit' }).then(reply); }
    function take(a) {
      if (a.t !== undefined && a.t !== token) { if (!a.t || token) { list = []; ids = {}; seen = 0; } token = a.t; mem(K, token); }
      if (a.me) known = a.me;
      if (a.open !== undefined) open = a.open;
      if (a.seen) seen = Math.max(seen, a.seen);
      var fresh = 0;
      (a.messages || []).forEach(function (m) {
        if (ids[m.id]) return;
        ids[m.id] = 1; list.push(m);
        if (m.cid) waiting = waiting.filter(function (w) { return w.cid !== m.cid; });
        if (!m.me && m.id > seen) { fresh++; typingUntil = 0; ended = false; }
      });
      list.sort(function (x, y) { return x.id - y.id; });
      return fresh;
    }
    function got(a) {
      var n = take(a), last = list[list.length - 1]; draw(); read();
      if (n && last && !last.me) { quiet.textContent = T.news + ': ' + last.text; if (win.hidden && !C.page && ready && tries) peek({ text: last.text || T.news, by: last.by || C.title }); }
      return n;
    }
    function read() { var last = list[list.length - 1]; if (!last || pre || win.hidden || D.visibilityState !== 'visible') return; var top = 0; list.forEach(function (m) { if (!m.me) top = m.id; }); if (top > seen) { seen = top; ask('read', { m: top }).catch(no); draw(); } }

    function say(t, p) {
      t = (t || '').trim(); if (!t) return;
      if (need() && C.ask === 'must') return;
      if (pre) { list.push({ id: list.length + 1, me: true, text: t, at: new Date() }); text.value = ''; draw(); return; }
      var m = { me: true, text: t, at: new Date(), wait: true, cid: rid(), p: p || '' };
      passed = true; ended = false; note = ''; waiting.push(m); if (!p) { text.value = ''; text.style.height = 'auto'; go.disabled = true; } near = true; draw(); push(m); if (!C.page) text.focus();
    }
    function sendFile(f) {
      if (f.size > 10 << 20) { note = T.big; draw(); return; }
      var m = { me: true, text: '', at: new Date(), wait: true, cid: rid(), raw: f, file: { name: f.name, mime: '' } };
      note = ''; passed = true; ended = false; waiting.push(m); near = true; draw(); push(m);
    }
    var chain = Promise.resolve();
    function push(m) { // one after the other, so the first one makes the conversation
      chain = chain.then(function () {
        var o = { id: m.cid, text: m.text, p: m.p, inv: invite && !list.length ? invite.id : 0, name: given.name || '', email: given.email || '', phone: given.phone || '', company: trap.value }, was = token;
        var q;
        if (m.raw) { q = new FormData(); q.append('in', JSON.stringify(pack(o))); q.append('file', m.raw); q = fetch(C.url + '/file', { method: 'POST', body: q, credentials: 'omit' }).then(reply); } else q = ask('say', o);
        return q.then(function (a) { m.wait = false; waiting = waiting.filter(function (w) { return w !== m; }); if (a.t && !was) token = a.t, mem(K, token); if (!open && C.ask !== 'no') askNow = true; got(a); listen(); tell('message', { text: m.text }); }, function (e) {
          m.wait = false; m.bad = e.field || e.code === 429 || e.code === 400 ? e.message : true;
          if (e.field === 'name' || e.field === 'email' || e.field === 'phone') { waiting = waiting.filter(function (w) { return w !== m; }); text.value = m.text; go.disabled = false; passed = false; note = e.message; } else if (e.code === 404 || e.code === 410) note = e.message;
          draw();
        });
      });
    }
    var trap = el('input', 'trap'); trap.tabIndex = -1; trap.name = 'company'; trap.autocomplete = 'off'; trap.setAttribute('aria-hidden', 'true'); win.appendChild(trap);

    // ── the open line ──
    function listen() {
      if (pre || line || !token || !list.length || D.visibilityState !== 'visible') return;
      var stopper = line = new AbortController(), began = Date.now();
      fetch(C.url + '/live', { method: 'POST', body: JSON.stringify(pack({})), credentials: 'omit', signal: stopper.signal }).then(function (r) {
        if (!r.ok) { var e = new Error(); e.code = r.status; throw e; }
        if (!r.body || !r.body.getReader) throw new Error();
        var read = r.body.getReader(), dec = new TextDecoder(), rest = '';
        tries = 1; if (lost) { lost = false; draw(); }
        return (function more() { return read.read().then(function (x) { if (x.done) return; rest += dec.decode(x.value, { stream: true }); var l = rest.split('\n\n'); rest = l.pop(); l.forEach(function (d) { heard(JSON.parse(d.slice(6))); }); return more(); }); })();
      }).then(function () { over(began); }, function (e) { if (e.code === 404) { token = ''; mem(K, ''); line = null; return; } over(began); });
    }
    function over(began) { if (!line) return; line = null; if (D.visibilityState !== 'visible') return; if (Date.now() - began > 5000) tries = 1; setTimeout(function () { if (line || !token) return; if (tries > 2) { ask('new', {}).then(function (a) { lost = false; got(a); }, function () { lost = true; draw(); }); } listen(); }, Math.min(30000, 800 * Math.pow(2, tries++))); }
    function heard(a) { if (a.typing) { typingUntil = Date.now() + 9000; draw(); setTimeout(draw, 9100); return; } if (a.open !== undefined && a.open !== open) { open = a.open; draw(); } if (a.messages) { got(a); tell('answer', {}); } }
    var away = 0;
    D.addEventListener('visibilitychange', function () { clearTimeout(away); if (D.visibilityState === 'visible') { listen(); read(); } else away = setTimeout(function () { if (line) { var l = line; line = null; l.abort(); } }, 90000); });
    W.addEventListener('pagehide', function () { if (line) { var l = line; line = null; l.abort(); } });
    W.addEventListener('pageshow', function (e) { if (e.persisted) listen(); });

    // ── opening, invitations ──
    function show(on) {
      if (win.hidden === !on) return;
      win.hidden = !on; launch.setAttribute('aria-expanded', on ? 'true' : 'false'); if (tease) { tease.remove(); tease = null; }
      launch.replaceChild(icon(on ? I.x : I.chat, 26), launch.firstChild);
      near = true; draw(); if (on) { read(); listen(); if (!C.page || N.maxTouchPoints === 0) { var f = room.querySelector('.p input'); (f && need() ? f : text).focus({ preventScroll: true }); } }
      tell(on ? 'open' : 'close', {});
    }
    function peek(x) {
      if (tease) tease.remove();
      if (!win.hidden) return;
      tease = el('div', 't'); var p = el('p', '', x.text), c = el('button', 'x'); c.type = 'button'; c.setAttribute('aria-label', T.close); c.appendChild(icon(I.x, 16)); p.dir = 'auto';
      if (x.by) tease.appendChild(el('small', '', x.by));
      tease.appendChild(p); tease.appendChild(c); c.onclick = function () { tease.remove(); tease = null; };
      function in_() { if (x.inv && !pre) ask('invite', { k: 'opened', inv: x.inv.id }).catch(no); show(true); }
      p.onclick = in_;
      if (x.inv && x.inv.buttons.length) { var q = el('div', 'q'); x.inv.buttons.forEach(function (t) { var b = el('button', '', t); b.type = 'button'; b.onclick = function () { in_(); say(t); }; q.appendChild(b); }); tease.appendChild(q); }
      box.insertBefore(tease, win);
    }
    var timers = [], months = 'sy_chat_i';
    function look() { // on every page: may we be here, and is there something to say
      timers.forEach(clearTimeout); timers = []; if (onscroll_) { W.removeEventListener('scroll', onscroll_); onscroll_ = null; }
      var path = L.pathname, small = W.innerWidth < 560, there = !(C.only.length && !fits(C.only, path)) && !fits(C.not, path) && (C.phones || !small) && !(C.hide && !open) && !gone;
      host.style.display = there || list.length && !gone ? '' : 'none';
      if (!there || !C.invites.length || C.page) return;
      var said = {}; try { said = JSON.parse(mem(months) || '{}'); } catch (e) { said = {}; }
      if (!said.first) { said.first = Date.now(); mem(months, JSON.stringify(said)); }
      if (list.length && Date.now() - Date.parse(list[list.length - 1].at) < 864e5) return;
      var back = Date.now() - said.first > 18e5, l = C.invites.filter(function (i) { return (!i.pages.length || fits(i.pages, path)) && !fits(i.not, path) && (i.device === 'all' || i.device === 'phone' === small) && (i.people === 'all' || i.people === 'back' === back) && !(said[i.id] && Date.now() - said[i.id] < Math.max(i.rest * 864e5, 6e4)) && (open || !i.open); });
      l.slice(0, 5).forEach(function (i) {
        function now() { if (!win.hidden || tease || invite && invite.id === i.id) return; if (i.scroll && deep() < i.scroll) { onscroll_ = function () { if (deep() >= i.scroll) { W.removeEventListener('scroll', onscroll_); onscroll_ = null; now(); } }; W.addEventListener('scroll', onscroll_, { passive: true }); return; } said[i.id] = Date.now(); mem(months, JSON.stringify(said)); invite = i; peek({ text: i.text, inv: i }); draw(); ask('invite', { k: 'shown', inv: i.id }).catch(no); }
        timers.push(setTimeout(now, i.after * 1000));
      });
    }
    var onscroll_ = null, gone = false;
    function deep() { var h = D.documentElement.scrollHeight - W.innerHeight; return h <= 0 ? 100 : 100 * W.scrollY / h; }
    var ears = [];
    function tell(what, x) { ears.forEach(function (f) { try { f(what, x); } catch (e) { setTimeout(function () { throw e; }); } }); }

    function hello() {
      return ask('hi', link ? { c: link } : {}).then(function (a) { link = ''; ready = true; got(a); look(); listen(); }, function (e) { if (e.code === 403 || e.code === 410) { gone = true; host.remove(); if (W.console) console.warn('Chat: ' + e.message); } else { ready = true; look(); } });
    }
    function begin() {
      D.body.appendChild(host); draw();
      if (pre) { host.style.display = ''; if (C.view === 'open') { win.hidden = false; launch.replaceChild(icon(I.x, 26), launch.firstChild); draw(); } if (C.peek) { peek({ text: C.peek.text, inv: { buttons: C.peek.buttons || [] } }); } return; }
      host.style.display = 'none';
      if (C.page) { host.style.display = ''; show(true); }
      hello(); lastPath = L.pathname;
      setInterval(function () { if (L.pathname !== lastPath) { lastPath = L.pathname; look(); if (token && list.length) ask('page', {}).catch(no); } }, 1000);
    }
    if (D.body) begin(); else D.addEventListener('DOMContentLoaded', begin);
    return { host: host, api: {
      open: function (t) { show(true); if (t) { text.value = String(t); text.oninput(); } }, close: function () { show(false); }, say: say, on: function (f) { ears.push(f); },
      user: function (u) { who = u; hello(); }, forget: function () { who = null; token = ''; mem(K, ''); list = []; ids = {}; waiting = []; known = {}; given = {}; seen = 0; passed = false; if (line) { var l = line; line = null; l.abort(); } draw(); },
      hide: function () { gone = true; host.style.display = 'none'; }, show: function () { gone = false; look(); } } };
  }

  if (C) { var made = chat(C); W.SwitchyardChat = made.api; return; }
  // The panel shows how it will look.
  var now = null;
  W.addEventListener('message', function (e) { if (e.origin !== L.origin || !e.data || !e.data.sychat) return; if (now) now.host.remove(); now = chat(e.data.sychat, true); });
  if (W.parent !== W) W.parent.postMessage({ sychat: 'ready' }, L.origin);
})();
