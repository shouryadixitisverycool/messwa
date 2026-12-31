'use strict';

// The "needs you" banner: problems the seller has to act on, from
// /api/attention. On the home page home.js draws them as cards instead
// (homeAttention); elsewhere the banner sits under the page head. It stays
// hidden while there are none, and says how many there are with an
// "attention" event on document, and badge.js shows the count on the tab
// and app icon. Alerts reach you as Web Push (sw.js), which opens Home at
// #attn-<id>; the bell links to the Notifications card on the settings page
// while this device doesn't get them.

// Each kind's tag and colour. Red needs money or a fix now; egg needs a look.
const ATTN_KIND = {
  refund: ['REFUND', 'red'],
  blocked: ['BLOCKED', 'red'],
  schedule: ['SCHEDULE', 'red'],
  whatsapp: ['OFFLINE', 'red'],
  delivery: ['CHECK QR', 'egg'],
  payment: ['CHECK PAY', 'egg'],
  post: ['NOT POSTED', 'egg'],
  rule: ['RULE', 'egg'],
};
const ATTN_SHOWN = 3; // rows before the rest fold away
const ATTN_INTERACTIVE = 'a, button, input, select, textarea, summary, label';

// attnRowClick triggers a banner row's primary link or action when clicking
// anywhere outside interactive controls. Ignores non-primary mouse buttons
// and active text selections, and opens plain links in a new tab on modifier
// clicks.
function attnRowClick(e, go, opts = {}) {
  if (!go || e.defaultPrevented) return false;
  if (typeof e.button === 'number' && e.button !== 0) return false;
  if (e.target && typeof e.target.closest === 'function' && e.target.closest(ATTN_INTERACTIVE)) return false;
  const getSelection = opts.getSelection || (typeof window !== 'undefined' && window.getSelection ? () => window.getSelection() : null);
  const sel = getSelection ? getSelection() : null;
  if (sel && String(sel)) return false;
  const hasHandler = typeof opts.hasHandler === 'boolean' ? opts.hasHandler : typeof go.onclick === 'function';
  if (e.altKey) return false;
  if (e.metaKey || e.ctrlKey || e.shiftKey) {
    if (hasHandler) return false;
    const open = opts.open || (typeof window !== 'undefined' ? (u) => window.open(u, '_blank', 'noopener') : null);
    if (open && go.href) open(go.href);
    return true;
  }
  go.click();
  return true;
}

if (typeof module !== 'undefined') {
  module.exports = { ATTN_KIND, ATTN_INTERACTIVE, attnRowClick };
}

if (typeof document !== 'undefined') document.addEventListener('DOMContentLoaded', async () => {
  let user;
  try { user = await me(); } catch { return; }
  if (!user) return;

  const box = el('section', 'attn');
  box.hidden = true;
  box.setAttribute('aria-label', 'Needs your attention');
  const head = el('div', 'attn-head');
  const mark = el('span', 'attn-mark', '!');
  mark.setAttribute('aria-hidden', 'true');
  const text = el('div', 'attn-text');
  const line = el('span', 'attn-line');
  line.setAttribute('role', 'status');
  text.append(line);
  const bell = el('a', 'attn-bell');
  bell.href = 'settings.html#notify';
  bell.title = 'Get alerts on this device, even with the dashboard closed';
  bell.hidden = true;
  head.append(mark, text, bell);
  const list = el('div', 'attn-list');
  const more = el('button', 'attn-more');
  more.type = 'button';
  const note = el('p', 'attn-note');
  note.setAttribute('role', 'status');
  box.append(head, list, more, note);
  const host = document.getElementById('attnHost');
  if (host) host.append(box);
  else {
    const pageHead = document.querySelector('.app .page-head');
    // After the page's heading, so screen readers meet the title first.
    const heading = pageHead || document.querySelector('.app > h1');
    if (heading) heading.after(box); else document.querySelector('.app')?.prepend(box);
  }

  // Home hides the banner and draws cards, so its errors and the alert
  // opt-in show under them.
  const home = document.getElementById('home');
  if (home) home.append(note, bell);

  let open = false; // the folded rows are showing
  more.onclick = () => { open = !open; draw(); };

  // The bell shows only where push works and this device isn't getting it.
  bell.textContent = home ? 'Alert me on this device' : 'ALERT ME';
  if ('serviceWorker' in navigator && typeof PushManager !== 'undefined') {
    // checkPush (common.js) first drops a subscription that isn't this
    // account's, so the bell reflects this user.
    checkPush().then((c) => { bell.hidden = !!c.sub; });
  }

  const target = (item) => item.account ? 'account.html'
    : item.task ? './#attention-sale=' + item.task + (item.buyer ? '&buyer=' + encodeURIComponent(item.buyer) : '')
    : item.rule ? 'sales.html#recurring-rule=' + item.rule
    : 'sales.html#attention-meal=' + encodeURIComponent(item.date + '|' + item.meal);

  // openSale opens the buyer an item is about, or the one who most likely
  // needs you. A sale nobody answered has no buyer sheet; a running one
  // opens its sell menu, which needs the sales ledger loaded.
  async function openSale(id, buyer) {
    const r = await fetch('api/attention-sale?id=' + id, { cache: 'no-store' });
    if (!r.ok) throw new Error('Could not open that sale.');
    const v = await parseJSON(r, 'Could not open that sale.');
    if (openSaleBuyer(v, buyer)) return;
    if (v.state === 'active') {
      // The ledger may be missing or stale (Buy never refreshes it), so
      // fetch it again when the sale isn't in it.
      if (openTaskMenu(v)) return;
      await loadNudge(true);
      if (openTaskMenu(v)) return;
    }
    throw new Error(v.state === 'active' ? 'Nobody has answered this sale yet.' : 'Nobody answered this sale before it ended.');
  }

  // "Lunch · Fri 13 Nov", or today/tomorrow/yesterday when it is close.
  function when(item) {
    if (!item.date) return '';
    const day = (d) => new Date(d + 'T12:00:00Z');
    const today = new Date().toLocaleDateString('en-CA');
    const diff = Math.round((day(item.date) - day(today)) / 86400000);
    const word = { 0: 'today', 1: 'tomorrow', '-1': 'yesterday' }[diff]
      || new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' }).format(day(item.date));
    return [cap(item.meal || ''), word].filter(Boolean).join(' · ');
  }

  function row(item) {
    const [tag, tone] = ATTN_KIND[item.kind] || ['CHECK', 'egg'];
    const r = el('div', 'attn-row ' + tone);
    const t = el('span', 'attn-tag', tag);
    const copy = el('div', 'attn-copy');
    const title = el('b', '', item.title);
    const w = when(item);
    if (w) title.append(el('small', '', ' · ' + w));
    copy.append(title);
    if (item.detail) copy.append(el('p', '', item.detail));
    const acts = el('div', 'attn-acts');
    const go = el('a', 'attn-btn go', item.account ? 'RECONNECT' : item.task ? 'OPEN SALE' : item.rule ? 'OPEN RULE' : 'VIEW MEAL');
    go.href = target(item);
    const hasHandler = !!(item.task && typeof openSaleBuyer === 'function');
    if (hasHandler) {
      go.onclick = async (e) => {
        e.preventDefault();
        note.textContent = '';
        try { await openSale(item.task, item.buyer); } catch (err) { note.textContent = plainError(err).message; }
      };
    }
    acts.append(go);
    if (item.resolvable) {
      const done = el('button', 'attn-btn', 'DONE');
      done.type = 'button';
      done.title = 'Hide this until it changes';
      done.onclick = async () => {
        done.disabled = true;
        try { await resolve(item.id); } catch (err) { note.textContent = plainError(err).message; done.disabled = false; }
      };
      acts.append(done);
    }
    r.classList.add('is-clickable');
    r.addEventListener('click', (e) => attnRowClick(e, go, { hasHandler }));
    r.append(t, copy, acts);
    return r;
  }

  // resolvedAt keeps when each item was marked done, so a refresh that
  // was already on its way doesn't bring it back.
  const resolvedAt = new Map();
  async function resolve(id) {
    await send('POST', 'api/attention', { id });
    resolvedAt.set(id, Date.now());
    items = items.filter((x) => x.id !== id);
    draw();
  }

  let items = [];
  function draw() {
    document.dispatchEvent(new CustomEvent('attention', { detail: items.length }));
    if (typeof markAttention === 'function') markAttention(items.length);
    // Home draws each item as its own card (home.js).
    if (typeof homeAttention === 'function') {
      box.hidden = true;
      homeAttention(items, { when, resolve, refresh, openSale });
      return;
    }
    box.hidden = !items.length;
    if (!items.length) return;
    box.classList.toggle('red', items.some((x) => (ATTN_KIND[x.kind] || [])[1] === 'red'));
    line.textContent = items.length === 1 ? '1 THING NEEDS YOU' : `${items.length} THINGS NEED YOU`;
    const shown = open ? items : items.slice(0, ATTN_SHOWN);
    list.replaceChildren(...shown.map(row));
    const hidden = items.length - ATTN_SHOWN;
    more.hidden = hidden <= 0;
    more.textContent = open ? 'Show fewer' : `${hidden} more`;
  }

  let busy = false;
  async function refresh() {
    if (busy) return;
    busy = true;
    try {
      const asked = Date.now();
      const r = await fetch('api/attention', { cache: 'no-store' });
      if (r.status === 401 || r.status === 403) { items = []; draw(); return; }
      if (!r.ok) throw new Error("Couldn't refresh this list.");
      items = (await parseJSON(r, "Couldn't refresh this list.")).filter((x) => !(resolvedAt.get(x.id) >= asked));
      for (const [id, at] of resolvedAt) if (at < asked) resolvedAt.delete(id);
      note.textContent = '';
      keepScroll(draw);
      const m = /^#attention-sale=(\d+)(?:&buyer=([^&]*))?$/.exec(location.hash);
      if (m && typeof openSaleBuyer === 'function' && typeof D !== 'undefined' && D) {
        history.replaceState(null, '', location.pathname + location.search);
        // Its own catch, so a sale with nothing to open doesn't read as a
        // failed refresh.
        try { await openSale(Number(m[1]), m[2] && decodeURIComponent(m[2])); } catch (err) { note.textContent = plainError(err).message; }
      }
    } catch (e) {
      const msg = plainError(e, "Couldn't refresh this list.").message.trim();
      const ended = /[.!?]$/.test(msg) ? msg : `${msg}.`;
      note.textContent = `${ended} Showing what loaded last.`;
    } finally { busy = false; }
  }

  await refresh();
  setInterval(() => { if (document.visibilityState === 'visible') refresh(); }, 15000);
  window.addEventListener('hashchange', refresh);
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') refresh(); });
});
