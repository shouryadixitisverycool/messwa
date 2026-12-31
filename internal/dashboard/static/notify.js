'use strict';

// The Notifications card. It mounts into <div id="notifyHost"> on any page
// that loads common.js, badge.js, notify.js and notify.css, and controls
// both alert channels: WhatsApp messages to yourself, and Web Push on this
// device. A phone at the top previews the alert each channel would send.
// The card saves on its own; it fires "notify-saved" with the new settings
// so a page with its own save bar can catch up.

// Settings keys the card edits. A key the server doesn't send hides its row.
const NOTIFY_KEYS = {
  whatsapp: 'alerts.whatsapp',
  kinds: 'alerts.kinds',
  quietFrom: 'alerts.quiet_start',
  quietTo: 'alerts.quiet_end',
};

// The alert kinds, with the colour the alerts list gives them. The green
// ones are news rather than attention items, and go by push only.
const NOTIFY_KINDS = [
  ['refund', 'Refunds', 'red'],
  ['blocked', 'Blocked sales', 'red'],
  ['schedule', 'Schedules', 'red'],
  ['whatsapp', 'WhatsApp offline', 'red'],
  ['delivery', 'QR and payment checks', 'egg'],
  ['post', 'Not posted', 'egg'],
  ['rule', 'Rules', 'egg'],
  ['sell_reminder', 'Sell reminders', 'green'],
  ['sold', 'Sales', 'green'],
];

// pushState says what the push switch can do on this device.
function pushState({ supported, ios, standalone, permission, subscribed }) {
  if (!supported) return ios && !standalone ? 'install' : 'unsupported';
  if (permission === 'denied') return 'blocked';
  return subscribed && permission === 'granted' ? 'on' : 'off';
}

// b64urlBytes decodes the server's VAPID key for pushManager.subscribe.
function b64urlBytes(s) {
  const b = String(s).replace(/-/g, '+').replace(/_/g, '/');
  const raw = atob(b + '='.repeat((4 - b.length % 4) % 4));
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}

// sameKey reports whether a subscription was made with this VAPID key.
function sameKey(buf, key) {
  if (!buf) return false;
  const a = new Uint8Array(buf);
  const b = b64urlBytes(key);
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

// minutes turns "23:30" into minutes after midnight, or null.
function minutes(t) {
  const m = /^(\d{1,2}):(\d{2})$/.exec(t || '');
  if (!m || +m[1] > 23 || +m[2] > 59) return null;
  return +m[1] * 60 + +m[2];
}

// quietSpans is where the quiet hours sit on a 24-hour bar, as
// [left%, width%] pairs. Hours that cross midnight make two.
function quietSpans(from, to) {
  const a = minutes(from), b = minutes(to);
  if (a === null || b === null || a === b) return [];
  const pct = (m) => +(m / 14.4).toFixed(2);
  if (a < b) return [[pct(a), pct(b - a)]];
  return [[0, pct(b)], [pct(a), +(100 - pct(a)).toFixed(2)]].filter(([, w]) => w > 0);
}

// within rejects with msg when p takes longer than ms. Some browsers never
// answer a subscribe when their push service is unreachable.
function within(p, ms, msg) {
  let t;
  return Promise.race([p, new Promise((_, no) => { t = setTimeout(() => no(new Error(msg)), ms); })]).finally(() => clearTimeout(t));
}

// pushError turns a failed subscribe into words for the card.
function pushError(e) {
  if (e && e.name === 'NotAllowedError') return 'This browser won\'t allow push here. Private windows block it.';
  if (e && e.name === 'AbortError') return 'This browser\'s push service didn\'t answer. Try again later.';
  return (e && e.message) || 'Couldn\'t turn on push here.';
}

// changedValues is what PUT /api/settings needs to change only `edits`:
// every value that differs from its default, with the edits applied.
function changedValues(state, edits) {
  const all = { ...state.values, ...edits };
  const out = {};
  for (const k of Object.keys(all)) {
    if (JSON.stringify(all[k]) !== JSON.stringify(state.defaults[k])) out[k] = all[k];
  }
  return out;
}

if (typeof module !== 'undefined') module.exports = { pushState, b64urlBytes, sameKey, minutes, quietSpans, changedValues, within, pushError, NOTIFY_KINDS };

if (typeof document !== 'undefined') document.addEventListener('DOMContentLoaded', () => {
  const host = document.getElementById('notifyHost');
  if (!host) return;

  const SAMPLE = { kind: 'refund', title: 'Refund ₹40 to Asha', detail: 'She paid twice for lunch' };
  const bellSVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path fill="currentColor" d="M12 22a2.5 2.5 0 0 0 2.4-2h-4.8a2.5 2.5 0 0 0 2.4 2Zm7-6V11a7 7 0 0 0-5.5-6.8V3.5a1.5 1.5 0 0 0-3 0v.7A7 7 0 0 0 5 11v5l-2 2v1h18v-1Z"/></svg>';
  const moonSVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path fill="currentColor" d="M20.7 14.6A8.5 8.5 0 0 1 9.4 3.3a8.5 8.5 0 1 0 11.3 11.3Z"/></svg>';

  // ---------- markup ----------
  const card = el('section', 'box ntf');
  card.id = 'notifyCard';
  card.setAttribute('aria-labelledby', 'ntfTitle');
  const head = el('div', 'h');
  const title = el('span', '', 'Notifications');
  title.id = 'ntfTitle';
  head.append(title);

  // The phone: a lock screen with one alert per channel.
  const phone = el('div', 'ntf-phone');
  phone.setAttribute('aria-hidden', 'true');
  const screen = el('div', 'ntf-screen');
  const clock = el('div', 'ntf-clock');
  const pushN = el('div', 'ntf-n push');
  const pushIcon = el('img', 'ntf-app');
  pushIcon.src = 'favicon.svg';
  pushIcon.alt = '';
  const pushBody = el('div', 'ntf-nb');
  pushN.append(pushIcon, pushBody);
  const waN = el('div', 'ntf-n wa');
  const waApp = el('span', 'ntf-app wa');
  waApp.innerHTML = waIcon;
  const waBody = el('div', 'ntf-nb');
  waN.append(waApp, waBody);
  const quietVeil = el('div', 'ntf-veil');
  quietVeil.innerHTML = moonSVG;
  screen.append(clock, pushN, waN, quietVeil);
  phone.append(screen);

  // The two channels.
  const chans = el('div', 'ntf-chans');
  const waRow = el('div', 'ntf-chan');
  const waIc = el('span', 'ntf-ic wa');
  waIc.innerHTML = waIcon;
  const waLbl = el('div', 'lbl', 'WhatsApp');
  const waSub = el('small', '', 'A message to yourself');
  waLbl.append(waSub);
  const waTg = el('button', 'tg');
  waTg.type = 'button';
  waTg.setAttribute('role', 'switch');
  waTg.setAttribute('aria-label', 'WhatsApp alerts');
  waRow.append(waIc, waLbl, waTg);

  const pushRow = el('div', 'ntf-chan');
  const pushIc = el('span', 'ntf-ic');
  pushIc.innerHTML = bellSVG;
  const pushLbl = el('div', 'lbl', 'This device');
  const pushSub = el('small');
  pushLbl.append(pushSub);
  const pushTg = el('button', 'tg');
  pushTg.type = 'button';
  pushTg.setAttribute('role', 'switch');
  pushTg.setAttribute('aria-label', 'Push alerts on this device');
  pushRow.append(pushIc, pushLbl, pushTg);

  const test = el('button', 'btn small ntf-test', 'Send a test');
  test.type = 'button';
  test.hidden = true;
  chans.append(waRow, pushRow, test);

  const top = el('div', 'ntf-top');
  top.append(phone, chans);

  // Which kinds alert.
  const kindsH = el('div', 'h', 'Alert me about');
  const kinds = el('div', 'chips ntf-kinds');
  kinds.setAttribute('role', 'group');
  kinds.setAttribute('aria-label', 'Alert me about');
  const kindBtns = NOTIFY_KINDS.map(([k, label, tone]) => {
    const b = el('button', 'chip ntf-kind ' + tone, label);
    b.type = 'button';
    b.dataset.kind = k;
    if (k === 'whatsapp') b.title = 'Sent by push only, since WhatsApp is down';
    if (k === 'sell_reminder') b.title = 'Push only: 30 minutes before a meal nobody is selling';
    if (k === 'sold') b.title = 'Push only: when the bot sells a meal';
    kinds.append(b);
    return b;
  });

  // Quiet hours, drawn on a day bar.
  const quietH = el('div', 'h');
  const quietTitle = el('span', '', 'Quiet hours');
  const quietTg = el('button', 'tg');
  quietTg.type = 'button';
  quietTg.setAttribute('role', 'switch');
  quietTg.setAttribute('aria-label', 'Quiet hours');
  quietH.append(quietTitle, el('span', 'sp'), quietTg);
  const quiet = el('div', 'ntf-quiet');
  const bar = el('div', 'ntf-bar');
  const ticks = el('div', 'ntf-ticks');
  for (const t of ['00', '06', '12', '18', '24']) ticks.append(el('span', '', t));
  const times = el('div', 'ntf-times');
  const timeIn = (label) => {
    const i = el('input', 'ntf-time');
    i.type = 'time';
    i.step = 900;
    i.setAttribute('aria-label', label);
    return i;
  };
  const fromIn = timeIn('Quiet from');
  const toIn = timeIn('Quiet until');
  const moon = el('span', 'ntf-moon');
  moon.innerHTML = moonSVG;
  times.append(moon, fromIn, el('span', 'ntf-dash', 'to'), toIn);
  quiet.append(bar, ticks, times, el('small', 'ntf-hint', 'Refunds still alert.'));

  const note = el('p', 'ntf-note');
  note.setAttribute('role', 'status');

  card.append(head, top, kindsH, kinds, quietH, quiet, note);
  host.append(card);
  // Nothing works until settings and push state have loaded; draw() turns
  // the controls on.
  for (const c of [waTg, pushTg, quietTg, fromIn, toIn, ...kindBtns]) c.disabled = true;

  // ---------- state ----------
  let S = null;       // last /api/settings
  let push = 'off';   // see pushState
  let devices = 0;    // this user's subscribed devices, from /api/push
  let key = '';       // VAPID public key
  let busy = false;
  let pushReady = false; // loadPush has run
  let lastQuiet = ['00:00', '07:00']; // brought back when quiet hours turn on
  let preview = SAMPLE;

  const has = (k) => !!S && Object.prototype.hasOwnProperty.call(S.values, NOTIFY_KEYS[k]);
  const val = (k) => (has(k) ? S.values[NOTIFY_KEYS[k]] : undefined);
  const quietOn = () => !!(val('quietFrom') && val('quietTo'));
  const ios = /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  const standalone = matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
  const supported = 'serviceWorker' in navigator && typeof PushManager !== 'undefined' && typeof Notification !== 'undefined';

  function draw() {
    const now = new Date();
    clock.textContent = now.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
    const kind = NOTIFY_KINDS.find(([k]) => k === preview.kind) || NOTIFY_KINDS[0];
    pushBody.replaceChildren(
      el('span', 'ntf-meta', 'messwa · now'),
      el('b', '', preview.title),
      el('span', '', preview.detail || kind[1]),
    );
    waBody.replaceChildren(
      el('span', 'ntf-meta', 'WhatsApp · You'),
      el('b', '', '⚠ ' + preview.title),
      el('span', '', preview.detail || kind[1]),
    );
    const waOn = !!val('whatsapp');
    pushN.classList.toggle('off', push !== 'on');
    waN.classList.toggle('off', !waOn);
    waN.hidden = !has('whatsapp');

    waRow.hidden = !has('whatsapp');
    waTg.setAttribute('aria-checked', String(waOn));
    waTg.disabled = busy || !S;

    pushTg.setAttribute('aria-checked', String(push === 'on'));
    pushTg.disabled = busy || !pushReady || push === 'blocked' || push === 'unsupported' || push === 'install';
    pushTg.setAttribute('aria-busy', String(busy));
    pushRow.dataset.state = push;
    pushSub.textContent = {
      on: devices > 1 ? `On · ${devices} devices` : 'On',
      off: devices ? `Off here · ${devices} other device${devices > 1 ? 's' : ''}` : 'Off',
      blocked: 'Blocked in browser settings',
      unsupported: 'Not available in this browser',
      install: 'Add to Home Screen first',
    }[push];
    test.hidden = push !== 'on';

    const kindsOn = val('kinds');
    kindsH.hidden = kinds.hidden = !has('kinds');
    for (const b of kindBtns) {
      const on = !Array.isArray(kindsOn) || kindsOn.includes(b.dataset.kind);
      b.setAttribute('aria-pressed', String(on));
      b.disabled = busy || !S;
    }

    const showQuiet = has('quietFrom') && has('quietTo');
    quietH.hidden = quiet.hidden = !showQuiet;
    const q = quietOn();
    quietTg.setAttribute('aria-checked', String(q));
    quietTg.disabled = busy || !S;
    quiet.classList.toggle('off', !q);
    fromIn.disabled = toIn.disabled = !q || busy || !S;
    const from = q ? val('quietFrom') : lastQuiet[0];
    const to = q ? val('quietTo') : lastQuiet[1];
    if (document.activeElement !== fromIn) fromIn.value = from;
    if (document.activeElement !== toIn) toIn.value = to;
    bar.replaceChildren(...quietSpans(from, to).map(([l, w]) => {
      const s = el('span', 'ntf-span');
      s.style.left = l + '%';
      s.style.width = w + '%';
      return s;
    }));
    const nowPct = ((now.getHours() * 60 + now.getMinutes()) / 14.4).toFixed(2) + '%';
    const dot = el('i', 'ntf-now');
    dot.style.left = nowPct;
    bar.append(dot);
    const nowMin = now.getHours() * 60 + now.getMinutes();
    const a = minutes(from), b = minutes(to);
    const hush = q && a !== null && b !== null && a !== b && (a < b ? nowMin >= a && nowMin < b : nowMin >= a || nowMin < b);
    screen.classList.toggle('hush', hush);
  }

  function buzz() {
    phone.classList.remove('buzz');
    void phone.offsetWidth;
    phone.classList.add('buzz');
  }

  const say = (t, bad) => { note.textContent = t || ''; note.classList.toggle('bad', !!bad); };

  // ---------- settings ----------
  async function save(edits) {
    if (busy) return;
    busy = true;
    draw();
    try {
      await saveSettings(async () => {
        const r = await fetch('api/settings', { cache: 'no-store' });
        if (!r.ok) throw new Error("Couldn't load settings.");
        const fresh = await parseJSON(r, "Couldn't load settings.");
        S = await send('PUT', 'api/settings', { values: changedValues(fresh, edits) });
        document.dispatchEvent(new CustomEvent('notify-saved', { detail: { state: S, keys: Object.keys(edits) } }));
      });
      say('');
    } catch (e) {
      say(plainError(e).message, true);
    } finally {
      busy = false;
      draw();
    }
  }

  waTg.onclick = async () => {
    const on = !val('whatsapp');
    await save({ [NOTIFY_KEYS.whatsapp]: on });
    if (on && val('whatsapp')) buzz();
  };
  for (const b of kindBtns) {
    b.onclick = () => {
      const cur = Array.isArray(val('kinds')) ? val('kinds') : NOTIFY_KINDS.map(([k]) => k);
      const k = b.dataset.kind;
      const next = cur.includes(k) ? cur.filter((x) => x !== k) : NOTIFY_KINDS.map(([x]) => x).filter((x) => x === k || cur.includes(x));
      save({ [NOTIFY_KEYS.kinds]: next });
    };
  }
  quietTg.onclick = () => {
    if (quietOn()) {
      lastQuiet = [val('quietFrom'), val('quietTo')];
      save({ [NOTIFY_KEYS.quietFrom]: '', [NOTIFY_KEYS.quietTo]: '' });
    } else {
      save({ [NOTIFY_KEYS.quietFrom]: lastQuiet[0], [NOTIFY_KEYS.quietTo]: lastQuiet[1] });
    }
  };
  for (const [input, k] of [[fromIn, 'quietFrom'], [toIn, 'quietTo']]) {
    input.addEventListener('input', () => {
      // Redraw the bar while the time is being picked, before it's saved.
      if (minutes(input.value) === null) return;
      lastQuiet = [fromIn.value, toIn.value];
      const spans = quietSpans(fromIn.value, toIn.value);
      for (const s of bar.querySelectorAll('.ntf-span')) s.remove();
      bar.prepend(...spans.map(([l, w]) => { const s = el('span', 'ntf-span'); s.style.left = l + '%'; s.style.width = w + '%'; return s; }));
    });
    input.addEventListener('change', () => {
      if (minutes(input.value) !== null && input.value !== val(k)) save({ [NOTIFY_KEYS[k]]: input.value });
    });
  }

  // ---------- push ----------
  async function registration() {
    return navigator.serviceWorker.register('sw.js', { scope: './' });
  }

  let pushLoaded = false; // the first load shares the page's checkPush
  async function loadPush() {
    let subscribed = false;
    if (supported) {
      try {
        const kr = await fetch('api/push', { cache: 'no-store' });
        if (!kr.ok) throw new Error();
        const k = await kr.json();
        key = k.key || '';
        devices = k.devices || 0;
        // checkPush (common.js) drops a subscription that isn't this
        // account's, or that the server no longer has, so the switch never
        // shows another account's alerts as on. It never claims one.
        const c = await checkPush(pushLoaded);
        pushLoaded = true;
        let sub = c.sub;
        if (c.mine) devices = c.devices || devices;
        // A key change on the server orphans old subscriptions. Drop this
        // one and, if alerts were already allowed, sign up again quietly.
        if (sub && key && !sameKey(sub.options && sub.options.applicationServerKey, key)) {
          await send('DELETE', 'api/push', { endpoint: sub.endpoint }).catch(() => {});
          await sub.unsubscribe().catch(() => {});
          sub = null;
          if (Notification.permission === 'granted') {
            const reg = await ownRegistration();
            const fresh = await within(reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: b64urlBytes(key) }), 15000, '');
            const r = await send('POST', 'api/push', fresh.toJSON());
            devices = r.devices || devices;
            sub = fresh;
          }
        }
        subscribed = !!sub && Notification.permission === 'granted';
      } catch { /* the switch stays off */ }
    }
    push = pushState({ supported, ios, standalone, permission: supported ? Notification.permission : 'default', subscribed });
    pushReady = true;
    draw();
  }

  pushTg.onclick = async () => {
    if (busy) return;
    say('');
    if (push === 'on') {
      busy = true;
      draw();
      try {
        const reg = await ownRegistration();
        const sub = reg && await reg.pushManager.getSubscription();
        if (sub) {
          const r = await send('DELETE', 'api/push', { endpoint: sub.endpoint });
          devices = r.devices || 0;
          await sub.unsubscribe();
        }
        push = 'off';
      } catch (e) { say(plainError(e).message, true); }
      busy = false;
      draw();
      return;
    }
    // Ask first, inside the tap: Safari only asks from a user gesture.
    let perm;
    try { perm = await Notification.requestPermission(); } catch { perm = 'denied'; }
    if (perm !== 'granted') {
      push = perm === 'denied' ? 'blocked' : 'off';
      draw();
      return;
    }
    busy = true;
    draw();
    try {
      if (!key) throw new Error('Push isn\'t set up on the server.');
      const reg = await registration();
      await within(navigator.serviceWorker.ready, 10000, 'The alert helper didn\'t start. Reload and try again.');
      const sub = await within(reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: b64urlBytes(key) }), 15000,
        'This browser\'s push service didn\'t answer. Try again later.');
      let r;
      try {
        r = await send('POST', 'api/push', sub.toJSON());
      } catch (e) {
        // The server said no, so don't leave a subscription it doesn't know.
        await sub.unsubscribe().catch(() => {});
        throw e;
      }
      devices = r.devices || devices + 1;
      push = 'on';
      buzz();
    } catch (e) {
      say(pushError(e), true);
    }
    busy = false;
    draw();
  };

  test.onclick = async () => {
    test.disabled = true;
    try {
      const r = await send('POST', 'api/push/test');
      if (r && r.sent > 0) {
        buzz();
        say('Sent. It should show up in a few seconds.');
      } else {
        // Every device was gone or failed. A gone one was pruned; drop it
        // here too so the switch reads Off and turning it on gets a new one.
        say('No device got it. Turn this device off and on again.', true);
        if (r && r.pruned > 0) {
          const reg = await ownRegistration();
          const sub = reg && await reg.pushManager.getSubscription();
          if (sub) {
            await send('DELETE', 'api/push', { endpoint: sub.endpoint }).catch(() => {});
            await sub.unsubscribe().catch(() => {});
          }
        }
        await loadPush();
      }
    } catch (e) { say(plainError(e).message, true); }
    test.disabled = false;
  };

  // ---------- start ----------
  (async () => {
    try {
      const r = await fetch('api/settings', { cache: 'no-store' });
      if (r.ok) S = await r.json();
      const d = S && S.defaults;
      if (d && d[NOTIFY_KEYS.quietFrom] && d[NOTIFY_KEYS.quietTo]) lastQuiet = [d[NOTIFY_KEYS.quietFrom], d[NOTIFY_KEYS.quietTo]];
    } catch {}
    try {
      const r = await fetch('api/attention', { cache: 'no-store' });
      if (r.ok) {
        const items = await r.json();
        if (items.length) preview = items[0];
        if (typeof markAttention === 'function') markAttention(items.length);
      }
    } catch {}
    draw();
    await loadPush();
    if (location.hash === '#notify') {
      card.scrollIntoView({ block: 'center' });
      card.classList.add('flash');
    }
  })();
  setInterval(draw, 60000);
});
