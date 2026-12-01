'use strict';

// The service worker. It shows pushes and opens the dashboard when one is
// tapped. It has no fetch handler and caches nothing, so pages, sign-in
// and the static cache headers work exactly as they do without it.

// pushView turns a push payload into what showNotification takes. The
// server sends {title, body, tag, url, badge, id, silent}. url is relative
// to the dashboard (base, the worker's scope) and must stay inside it;
// anything else opens the home page. silent redraws the notification on
// the same tag without a sound, as a sale's live card does between steps.
function pushView(m, base) {
  m = m && typeof m === 'object' ? m : {};
  const home = new URL('./', base);
  let url = home.href;
  try {
    const u = new URL(typeof m.url === 'string' && m.url ? m.url : './', home);
    if (u.origin === home.origin && u.pathname.startsWith(home.pathname)) url = u.href;
  } catch {}
  const badge = Number.isInteger(m.badge) && m.badge >= 0 ? m.badge : null;
  return {
    title: String(m.title || 'messwa'),
    options: {
      body: String(m.body || ''),
      tag: String(m.tag || m.id || 'messwa'),
      icon: 'icon-192.png',
      badge: 'badge-96.png',
      renotify: m.silent !== true,
      silent: m.silent === true,
      data: { url },
    },
    badge,
  };
}
if (typeof module !== 'undefined') module.exports = { pushView };

if (typeof self !== 'undefined' && typeof ServiceWorkerGlobalScope !== 'undefined' && self instanceof ServiceWorkerGlobalScope) {
  const base = self.registration.scope;
  self.addEventListener('install', () => self.skipWaiting());
  self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));

  self.addEventListener('push', (e) => {
    let m = {};
    try { m = e.data ? e.data.json() : {}; } catch { m = { body: e.data ? e.data.text() : '' }; }
    const v = pushView(m, base);
    const jobs = [self.registration.showNotification(v.title, v.options)];
    if (v.badge !== null && 'setAppBadge' in navigator) {
      jobs.push((v.badge ? navigator.setAppBadge(v.badge) : navigator.clearAppBadge()).catch(() => {}));
    }
    e.waitUntil(Promise.all(jobs));
  });

  // A tap focuses a dashboard tab and takes it to the item, or opens one.
  self.addEventListener('notificationclick', (e) => {
    e.notification.close();
    const url = (e.notification.data && e.notification.data.url) || base;
    e.waitUntil((async () => {
      const tabs = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
      const tab = tabs.find((c) => c.url === url) || tabs.find((c) => c.url.startsWith(base));
      if (tab) {
        try {
          const t = await tab.focus();
          if (t.url !== url && 'navigate' in t) await t.navigate(url);
          return;
        } catch { /* some browsers refuse focus or navigate; open a window */ }
      }
      await self.clients.openWindow(url);
    })());
  });

  // The browser can swap a subscription out. Hand the new one to the server
  // so pushes keep coming without a visit to the settings page.
  self.addEventListener('pushsubscriptionchange', (e) => {
    e.waitUntil((async () => {
      const k = await fetch('api/push', { cache: 'no-store' }).then((r) => r.ok ? r.json() : null).catch(() => null);
      const me = await fetch('api/me', { cache: 'no-store' }).then((r) => r.ok ? r.json() : null).catch(() => null);
      if (!k || !k.key || !me) return;
      const raw = atob(k.key.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - k.key.length % 4) % 4));
      const sub = await self.registration.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: Uint8Array.from(raw, (c) => c.charCodeAt(0)),
      });
      await fetch('api/push', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': me.csrf },
        body: JSON.stringify(sub.toJSON()),
      });
    })().catch(() => {}));
  });
}
