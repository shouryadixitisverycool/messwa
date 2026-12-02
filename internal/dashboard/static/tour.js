'use strict';

// The walkthroughs: a dimmed page with one spotlit spot and a card that
// explains it. tour-plan.js says which stops each tour makes; this file
// draws them.
//
// A page loads it after common.js, shell.js and tour-plan.js. It wires the
// ? button shell.js puts in the top bar to the page's help tour. On Home it
// starts the welcome tour, and on Buy the Buy tour, for an account that
// hasn't finished it (AUTO_TOURS, api/me's tours_done); the menu's Welcome
// tour (#tour) runs it again. Finishing or closing one of those tells the
// server, so it doesn't start again on another device. A tour that moves to another page leaves
// where it was in sessionStorage, and that page picks it up.
//
// The overlay goes up the moment a tour starts, before the page's data has
// loaded. It swallows clicks and keys and makes the page inert, so a tour
// can't start a sale. It sits above the tab bar and sheets (z 65) and below
// toasts.

(() => {
  const page = document.body.dataset.page || '';
  const RESUME = 'messwa.tour';
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');

  // READY says when a page has drawn what its stops point at: the globals
  // its scripts fill from the API (D, N and failed are app.js's or
  // sales.js's). A tour waits for it, up to READY_MS. Home needs both
  // api/state and api/sales; api/sales can fail (no mess key yet), which
  // leaves N null, so Home counts it as in once app.js has passed the
  // answer on either way.
  const loaded = () => (typeof D !== 'undefined' && D !== null) || (typeof failed !== 'undefined' && failed);
  let salesSeen = false;
  if (typeof window.homeSalesLoaded === 'function') {
    const drew = window.homeSalesLoaded;
    window.homeSalesLoaded = (...a) => { salesSeen = true; return drew(...a); };
  }
  const READY = {
    // A failed api/state never asks for api/sales, so that alone is ready.
    home: () => (typeof failed !== 'undefined' && failed) || (loaded() && (salesSeen || (typeof N !== 'undefined' && N !== null))),
    money: loaded,
    buy: loaded,
    settings: () => !document.getElementById('main')?.hidden || !document.getElementById('err')?.hidden,
    account: () => true,
  };
  const READY_MS = 6000;

  // shown is the first visible element matching sel, or null.
  function shown(sel) {
    if (!sel) return null;
    for (const n of document.querySelectorAll(sel)) {
      if (n.closest('[hidden]')) continue;
      const r = n.getBoundingClientRect();
      if (r.width > 0 && r.height > 0) return n;
    }
    return null;
  }
  const wait = (ms) => new Promise((ok) => setTimeout(ok, ms));

  let T = null; // the running tour

  // ---------- drawing ----------

  function build() {
    const root = el('div', 'tour no-hole');
    const hole = el('div', 'tour-hole');
    hole.setAttribute('aria-hidden', 'true');
    const card = el('div', 'tour-card');
    card.setAttribute('role', 'dialog');
    card.setAttribute('aria-modal', 'true');
    card.setAttribute('aria-labelledby', 'tourTitle');
    card.setAttribute('aria-describedby', 'tourBody');
    const top = el('div', 'tour-top');
    const count = el('span', 'tour-count');
    const x = el('button', 'tour-x', '✕');
    x.type = 'button';
    x.setAttribute('aria-label', 'End tour');
    x.addEventListener('click', () => end(false));
    top.append(count, x);
    const title = el('h2', 'tour-title', 'One moment');
    title.id = 'tourTitle';
    const body = el('p', 'tour-body', 'Loading this page.');
    body.id = 'tourBody';
    body.setAttribute('aria-live', 'polite');
    const foot = el('div', 'tour-foot');
    const dots = el('div', 'tour-dots');
    dots.setAttribute('role', 'group');
    dots.setAttribute('aria-label', 'Stops');
    const back = el('button', 'btn tour-back', 'Back');
    back.type = 'button';
    back.addEventListener('click', () => step(-1));
    const next = el('button', 'btn primary tour-next', 'Next');
    next.type = 'button';
    next.addEventListener('click', () => (T.at === T.stops.length - 1 ? end(true) : step(1)));
    foot.append(dots, back, next);
    foot.hidden = true;
    card.append(top, title, body, foot);
    root.append(hole, card);
    // Clicks on the page under the overlay do nothing.
    root.addEventListener('click', (e) => { if (!card.contains(e.target)) e.preventDefault(); });
    return { root, hole, card, count, title, body, foot, dots, back, next, x };
  }

  // view is the space the card and spotlight may use: below the sticky top
  // bar on wide screens, above the tab bar on phones.
  function view() {
    let top = 0, bottom = innerHeight;
    const bar = document.querySelector('.shell');
    if (bar && getComputedStyle(bar).position === 'sticky') top = bar.getBoundingClientRect().bottom;
    const tabs = document.querySelector('.shell-tabs');
    if (tabs && getComputedStyle(tabs).position === 'fixed') {
      const r = tabs.getBoundingClientRect();
      if (r.top > innerHeight / 2) bottom = r.top;
    }
    return { w: document.documentElement.clientWidth, h: innerHeight, top, bottom };
  }

  // place moves the spotlight onto the stop's target and the card beside
  // it. Scrolling, resizing and changes to the page call it, so it follows
  // a target that moves, appears late or is redrawn.
  function place() {
    if (!T || !T.stops) return;
    const s = T.stops[T.at];
    const n = shown(s.target);
    // A target that turned up (or went) since the card was drawn, or meals
    // that loaded late, change what the card says.
    if (lit(s, n) !== T.lit) say(s, n);
    const v = view();
    // The top bar is the one thing above the line view() draws under it.
    if (n && n.closest('.shell')) v.top = 0;
    const pad = 6;
    let vis = null;
    if (n) {
      const r = n.getBoundingClientRect();
      const hole = { left: r.left - pad, top: r.top - pad, width: r.width + pad * 2, height: r.height + pad * 2 };
      Object.assign(T.hole.style, { left: hole.left + 'px', top: hole.top + 'px', width: hole.width + 'px', height: hole.height + 'px' });
      // Clip to the screen, so a tall target still leaves the card a place.
      const top = Math.max(hole.top, v.top), bottom = Math.min(hole.top + hole.height, v.bottom);
      if (bottom > top) vis = { left: hole.left, width: hole.width, top, height: bottom - top };
    }
    // A target scrolled off screen gets a fully dimmed page and a centred
    // card until it's back.
    T.root.classList.toggle('no-hole', !vis);
    const at = placeCard(vis, { w: 360, h: T.card.offsetHeight }, v);
    Object.assign(T.card.style, { left: at.left + 'px', top: at.top + 'px', width: at.width + 'px' });
    T.card.dataset.side = at.side;
  }
  let queued = 0;
  function later() { if (!queued) queued = requestAnimationFrame(() => { queued = 0; place(); }); }

  const met = (s) => !s.needs || !!document.querySelector(s.needs);
  const lit = (s, n) => `${!!n}${met(s)}`;
  // say fills in the card's text for stop s, whose target is n (or null).
  function say(s, n) {
    T.lit = lit(s, n);
    T.title.textContent = s.title;
    T.body.textContent = stopText(s, !!n, met(s));
  }

  function draw() {
    const s = T.stops[T.at];
    const n = shown(s.target);
    say(s, n);
    T.count.textContent = `${T.at + 1} of ${T.stops.length}`;
    T.foot.hidden = false;
    T.back.hidden = T.at === 0;
    T.next.textContent = T.at === T.stops.length - 1 ? 'Done' : 'Next';
    T.dots.replaceChildren(...T.stops.map((x, i) => {
      const d = el('button', 'tour-dot' + (i === T.at ? ' on' : ''));
      d.type = 'button';
      d.setAttribute('aria-label', x.title);
      if (i === T.at) d.setAttribute('aria-current', 'step');
      d.addEventListener('click', () => go(i, i < T.at ? -1 : 1));
      return d;
    }));
    // The spotlight glides from one stop to the next, but not while it
    // follows a scroll.
    T.root.classList.add('moving');
    clearTimeout(T.glide);
    T.glide = setTimeout(() => T && T.root.classList.remove('moving'), 300);
    if (n) {
      const r = n.getBoundingClientRect();
      const v = view();
      // The top bar sits above view()'s top on wide screens, where it
      // sticks; on phones it scrolls away and has to come back.
      if (n.closest('.shell')) v.top = 0;
      if (r.top < v.top || r.bottom > v.bottom) {
        n.scrollIntoView({ block: r.height < (v.bottom - v.top) * 0.5 ? 'center' : 'start', behavior: reduced.matches ? 'auto' : 'smooth' });
      }
    }
    place();
    T.next.focus({ preventScroll: true });
  }

  // ---------- moving ----------

  // step moves one stop along a fresh plan, so a part that loaded while
  // this stop was up (the weekly recap after the jar) is the next one.
  function step(dir) {
    const cur = T.stops[T.at];
    T.stops = planStops(TOURS[T.name], page, (sel) => sel === cur.target || !!shown(sel));
    T.at = T.stops.indexOf(cur);
    go(T.at + dir, dir);
  }

  // go shows stop i, moving to its page first. dir is the way the tour is
  // going, so a stop whose target has gone since the plan is passed over.
  function go(i, dir) {
    if (!T || !T.stops || i < 0 || i >= T.stops.length) return;
    const s = T.stops[i];
    if (s.page !== page) {
      try { sessionStorage.setItem(RESUME, JSON.stringify({ name: T.name, at: TOURS[T.name].indexOf(s) })); } catch { /* starts over there */ }
      // Take the overlay down first, so going Back in the browser doesn't
      // bring it back from the page cache.
      teardown();
      location.href = TOUR_HREF[s.page];
      return;
    }
    if (!s.empty && !shown(s.target)) {
      const j = i + dir;
      if (j >= 0 && j < T.stops.length) return go(j, dir);
    }
    // Plan again around this stop: parts that loaded late (the weekly
    // recap, Home's cards) join, and ones that went leave.
    T.stops = planStops(TOURS[T.name], page, (sel) => sel === s.target || !!shown(sel));
    T.at = T.stops.indexOf(s);
    draw();
  }

  function onKey(e) {
    if (!T) return;
    const plain = !e.altKey && !e.ctrlKey && !e.metaKey;
    e.stopImmediatePropagation();
    if (e.key === 'Escape') { e.preventDefault(); end(false); return; }
    if (plain && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
      e.preventDefault();
      if (!T.stops) return;
      if (e.key === 'ArrowRight' && T.at < T.stops.length - 1) step(1);
      if (e.key === 'ArrowLeft' && T.at > 0) step(-1);
      return;
    }
    // Keep Tab inside the card.
    if (e.key === 'Tab') {
      const stops = [...T.card.querySelectorAll('button')].filter((b) => !b.closest('[hidden]'));
      let i = stops.indexOf(document.activeElement);
      if (i < 0) i = e.shiftKey ? 0 : -1;
      e.preventDefault();
      stops[(i + (e.shiftKey ? -1 : 1) + stops.length) % stops.length].focus();
    }
    // Other keys, like the board's 1-5 or R, wait until the tour ends.
  }

  // The page behind the overlay: inert while a tour runs, so neither a
  // screen reader nor a stray key reaches it.
  function hush(on) {
    for (const n of document.body.children) {
      if (n === T.root) continue;
      if (on && !n.inert) { n.inert = true; T.inerted.push(n); }
    }
    if (!on) for (const n of T.inerted) n.inert = false;
  }

  // start puts the overlay up at once, waits for the page to draw what the
  // tour points at, then runs tour name from stop at (an index into the
  // full list).
  async function start(name, at = 0) {
    if (T || !TOURS[name]) return;
    // A sheet already open would sit under the overlay with its own keys.
    if (document.querySelector('.modal:not([hidden])')) return;
    // Focus goes back where it was, unless that was nowhere or in a menu or
    // popover that's about to close.
    const a = document.activeElement;
    const back0 = a && a !== document.body && a !== document.documentElement && !a.closest('.shell-menu, [popover]')
      ? a : document.querySelector('.shell-help:not([hidden])') || document.querySelector('.shell-avatar');
    if (document.body.classList.contains('shell-menu-open')) document.querySelector('.shell-avatar')?.click();
    try { for (const p of document.querySelectorAll(':popover-open')) p.hidePopover(); } catch { /* no popovers here */ }
    const t = T = Object.assign(build(), { name, inerted: [], lit: null, back0 });
    document.body.append(T.root);
    hush(true);
    addEventListener('keydown', onKey, true);
    addEventListener('scroll', later, { capture: true, passive: true });
    addEventListener('resize', later);
    // Changes to the page, but not the overlay's own, move the spotlight.
    T.watch = new MutationObserver((recs) => { if (T && recs.some((r) => !T.root.contains(r.target))) later(); });
    T.watch.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['hidden', 'class', 'style'] });
    place0();
    T.x.focus({ preventScroll: true });

    const ready = READY[page] || (() => true);
    const until = Date.now() + READY_MS;
    let waited = false;
    while (T === t && !ready() && Date.now() < until) { waited = true; await wait(100); }
    // One more beat for what the page draws from that data.
    if (waited) await wait(150);
    // Closed, or replaced by another tour, while it waited.
    if (T !== t) return;
    const all = TOURS[name];
    const keep = planStops(all, page, (sel) => !!shown(sel));
    if (!keep.length) { end(false); return; }
    // Carry on from the first planned stop at or after at.
    let i = keep.findIndex((s) => all.indexOf(s) >= at);
    if (i < 0) i = keep.length - 1;
    T.stops = keep;
    go(i, 1);
  }
  // place0 centres the loading card before there are stops to place.
  function place0() {
    const at = placeCard(null, { w: 360, h: T.card.offsetHeight }, view());
    Object.assign(T.card.style, { left: at.left + 'px', top: at.top + 'px', width: at.width + 'px' });
  }

  // teardown takes the overlay down without telling the server anything.
  function teardown() {
    if (!T) return;
    T.watch.disconnect();
    removeEventListener('keydown', onKey, true);
    removeEventListener('scroll', later, { capture: true });
    removeEventListener('resize', later);
    clearTimeout(T.glide);
    hush(false);
    T.root.remove();
    const t = T;
    T = null;
    return t;
  }

  // end closes the tour. A tour that starts on its own tells the server it's
  // done whether it was finished or closed early: it isn't forced on anyone.
  // On Buy that's also true of the same tour started from ?.
  function end(finished) {
    const t = teardown();
    if (!t) return;
    if (Object.values(AUTO_TOURS).includes(t.name)) {
      send('POST', 'api/tour', { name: t.name, done: true }).catch(() => {});
    }
    if (t.name === 'welcome') {
      if (finished && typeof toast === 'function') toast('Tap ? any time for help on a page');
    }
    if (t.back0 && t.back0.isConnected) t.back0.focus({ preventScroll: true });
  }

  // ---------- starting ----------

  const help = document.querySelector('.shell-help');
  if (help && hasHelp(page)) {
    help.hidden = false;
    help.addEventListener('click', () => start(page));
  }

  // The menu's Welcome tour links to ./#tour, which only changes the hash
  // when Home is already open.
  function fromHash() {
    if (page !== 'home' || location.hash !== '#tour') return false;
    history.replaceState(null, '', location.pathname + location.search);
    if (T && T.name !== 'welcome') teardown();
    start('welcome');
    return true;
  }
  addEventListener('hashchange', fromHash);
  // Leaving the page another way (the browser's Back) takes the overlay
  // down, so the page cache can't bring it back.
  addEventListener('pagehide', () => teardown());

  let resume = null;
  try {
    resume = JSON.parse(sessionStorage.getItem(RESUME) || 'null');
    sessionStorage.removeItem(RESUME);
  } catch { resume = null; }
  if (resume && TOURS[resume.name] && TOURS[resume.name][resume.at]?.page === page) {
    start(resume.name, resume.at);
  } else if (!fromHash() && AUTO_TOURS[page]) {
    const name = AUTO_TOURS[page];
    me().then((m) => { if (Array.isArray(m.tours_done) && !m.tours_done.includes(name)) start(name); }).catch(() => {});
  }
})();
