/* Stays in the browser and shows the notifications of this company. */
'use strict';
var C = __CONFIG__;
function tell(act, x) { return fetch(C.url + '/' + act, { method: 'POST', body: JSON.stringify(x), credentials: 'omit' }).catch(function () { /* later */ }); }
self.addEventListener('install', function () { self.skipWaiting(); });
self.addEventListener('push', function (e) {
  var d = {}; try { d = e.data.json(); } catch (x) { /* empty */ }
  var o = { body: d.body || '', data: { c: d.c }, requireInteraction: !!d.stay };
  if (d.icon) { o.icon = d.icon; } if (d.image) { o.image = d.image; } if (d.tag) { o.tag = d.tag; o.renotify = true; } if (d.lang) { o.lang = d.lang; }
  e.waitUntil(Promise.all([self.registration.showNotification(d.title || C.name, o), d.c ? tell('shown', { c: d.c }) : 0]));
});
self.addEventListener('notificationclick', function (e) {
  var c = e.notification.data && e.notification.data.c; e.notification.close();
  if (c) e.waitUntil(self.clients.openWindow(C.url + '/to/' + c));
});
self.addEventListener('pushsubscriptionchange', function (e) {
  var old = e.oldSubscription && e.oldSubscription.endpoint;
  e.waitUntil(Promise.resolve(e.newSubscription || self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: C.key })).then(function (s) { if (!old || !s) return; var x = s.toJSON(); x.old = old; return tell('moved', x); }));
});
