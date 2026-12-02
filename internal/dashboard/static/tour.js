'use strict';

// The walkthroughs: a dimmed page with one spotlit spot and a card that
// explains it. tour-plan.js says which stops each tour makes; this file
// draws them.
//
// A page loads it after common.js, shell.js and tour-plan.js. It wires the
// ? button shell.js puts in the top bar to the page's help tour, and on
// Home it starts the welcome tour for an account that hasn't finished it
// (api/me's tour_done) or that came from the menu's Welcome tour (#tour).
// Finishing or closing the welcome tour tells the server, so it doesn't
// start again on another device. A tour that moves to another page leaves
// where it was in sessionStorage, and that page picks it up.
//
// The overlay sits over the page and swallows clicks, so a tour can't start
// a sale. It sits above the tab bar and sheets (z 65) and below toasts.

(() => {
  const page = document.body.dataset.page || '';
  const RESUME = 'messwa.tour';
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');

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
  // waitFor resolves once sel is on screen or ms has passed.
  async function waitFor(sel, ms) {
    const until = Date.now() + ms;
    while (!shown(sel) && Date.now() < until) await wait(100);
  }

  let T = null; // the running tour: {name, stops, at, root, hole, card, ...}

  // ---------- drawing ----------

  function build() {
    const root = el('div', 'tour');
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
    const title = el('h2', 'tour-title');
    title.id = 'tourTitle';
    const body = el('p', 'tour-body');
    body.id = 'tourBody';
    const foot = el('div', 'tour-foot');
    const dots = el('div', 'tour-dots');
    dots.setAttribute('role', 'group');
    dots.setAttribute('aria-label', 'Stops');
    const back = el('button', 'btn small tour-back', 'Back');
    back.type = 'button';
    back.addEventListener('click', () => go(T.at - 1, -1));
    const next = el('button', 'btn primary small tour-next', 'Next');
    next.type = 'button';
    next.addEventListener('click', () => (T.at === T.stops.length - 1 ? end(true) : go(T.at + 1, 1)));
    foot.append(dots, back, next);
    card.append(top, title, body, foot);
    root.append(hole, card);
    // Clicks on the page under the overlay do nothing.
    root.addEventListener('click', (e) => { if (!card.contains(e.target)) e.preventDefault(); });
    return { root, hole, card, count, title, body, dots, back, next };
  }

  // view is the space the card may use: phones keep it above the tab bar.
  function view() {
    const tabs = document.querySelector('.shell-tabs');
    let bottom = innerHeight;
    if (tabs) {
      const r = tabs.getBoundingClientRect();
      if (getComputedStyle(tabs).position === 'fixed' && r.top > innerHeight / 2) bottom = r.top;
    }
    return { w: document.documentElement.clientWidth, h: innerHeight, top: 0, bottom };
  }

  // place moves the spotlight onto the stop's target and the card beside
  // it. It runs every frame while a tour is open, so the spotlight follows
  // scrolling and redraws that replace the target.
  function place() {
    if (!T) return;
    const s = T.stops[T.at];
    const n = T.target === false ? null : shown(s.target);
    const pad = 6;
    let hole = null;
    if (n) {
      const r = n.getBoundingClientRect();
      hole = { left: r.left - pad, top: r.top - pad, width: r.width + pad * 2, height: r.height + pad * 2 };
      Object.assign(T.hole.style, { left: hole.left + 'px', top: hole.top + 'px', width: hole.width + 'px', height: hole.height + 'px' });
    }
    T.root.classList.toggle('no-hole', !hole);
    // Clip the spotlight to the screen, so a tall target still leaves the
    // card a place to sit.
    const v = view();
    const vis = hole && {
      left: hole.left, width: hole.width,
      top: Math.max(hole.top, v.top), height: Math.min(hole.top + hole.height, v.bottom) - Math.max(hole.top, v.top),
    };
    // A target scrolled off screen gets a centred card until it's back.
    const at = placeCard(vis && vis.height > 0 ? vis : null, { w: 360, h: T.card.offsetHeight }, v);
    Object.assign(T.card.style, { left: at.left + 'px', top: at.top + 'px', width: at.width + 'px' });
    T.card.dataset.side = at.side;
    T.frame = requestAnimationFrame(place);
  }

  function draw() {
    const s = T.stops[T.at];
    const n = shown(s.target);
    T.target = !!n;
    T.count.textContent = `${T.at + 1} of ${T.stops.length}`;
    T.title.textContent = s.title;
    T.body.textContent = stopText(s, !!n, !s.needs || !!document.querySelector(s.needs));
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
    if (n) {
      const r = n.getBoundingClientRect();
      const v = view();
      if (r.top < 0 || r.bottom > v.bottom) {
        n.scrollIntoView({ block: r.height < v.bottom * 0.5 ? 'center' : 'start', behavior: reduced.matches ? 'auto' : 'smooth' });
      }
    }
    T.next.focus({ preventScroll: true });
  }

  // ---------- moving ----------

  // go shows stop i, moving to its page first. dir is the way the tour is
  // going, so a stop whose target has gone since the plan can be passed.
  function go(i, dir) {
    if (!T || i < 0 || i >= T.stops.length) return;
    const s = T.stops[i];
    if (s.page !== page) {
      try { sessionStorage.setItem(RESUME, JSON.stringify({ name: T.name, at: i })); } catch { /* starts over there */ }
      location.href = TOUR_HREF[s.page];
      return;
    }
    if (!s.empty && !shown(s.target)) {
      const j = i + dir;
      if (j >= 0 && j < T.stops.length) return go(j, dir);
    }
    T.at = i;
    draw();
  }

  function onKey(e) {
    if (!T) return;
    if (e.key === 'Escape') { e.preventDefault(); e.stopImmediatePropagation(); end(false); return; }
    if (e.key === 'ArrowRight') { e.stopImmediatePropagation(); if (T.at < T.stops.length - 1) go(T.at + 1, 1); return; }
    if (e.key === 'ArrowLeft') { e.stopImmediatePropagation(); go(T.at - 1, -1); return; }
    // Keep Tab inside the card.
    if (e.key === 'Tab') {
      const stops = [...T.card.querySelectorAll('button')].filter((b) => !b.hidden);
      const i = stops.indexOf(document.activeElement);
      e.preventDefault();
      stops[(i + (e.shiftKey ? -1 : 1) + stops.length) % stops.length].focus();
      return;
    }
    // Page shortcuts (the board's 1-5, R, P...) wait until the tour ends.
    e.stopImmediatePropagation();
  }

  // start runs tour name from stop at, once the page's first stop has had
  // a moment to load.
  async function start(name, at = 0) {
    if (T || !TOURS[name]) return;
    T = { name, starting: true };
    // An open avatar menu would sit under the overlay.
    if (document.body.classList.contains('shell-menu-open')) document.querySelector('.shell-avatar')?.click();
    const all = TOURS[name];
    const first = all.slice(at).find((s) => s.page === page);
    if (first) await waitFor(first.target, at === 0 ? 4000 : 2500);
    const keep = planStops(all, page, (sel) => !!shown(sel));
    if (!keep.length) { T = null; return; }
    // at counts in the full list; carry on from the first planned stop at
    // or after it.
    let i = keep.findIndex((s) => all.indexOf(s) >= at);
    if (i < 0) i = keep.length - 1;
    Object.assign(T, build(), { stops: keep, at: i, back0: document.activeElement, starting: false });
    document.body.append(T.root);
    document.body.classList.add('touring');
    addEventListener('keydown', onKey, true);
    go(i, 1);
    place();
  }

  // end closes the tour. The welcome tour tells the server it's done
  // whether it was finished or closed early: it isn't forced on anyone.
  function end(finished) {
    if (!T || T.starting) return;
    cancelAnimationFrame(T.frame);
    removeEventListener('keydown', onKey, true);
    T.root.remove();
    document.body.classList.remove('touring');
    const { name, back0 } = T;
    T = null;
    if (name === 'welcome') {
      send('POST', 'api/tour', { done: true }).catch(() => {});
      if (finished && typeof toast === 'function') toast('Tap ? any time for help on a page');
    }
    if (back0 && back0.focus) back0.focus({ preventScroll: true });
  }

  // ---------- starting ----------

  const help = document.querySelector('.shell-help');
  if (help && hasHelp(page)) {
    help.hidden = false;
    help.addEventListener('click', () => start(page));
  }

  let resume = null;
  try {
    resume = JSON.parse(sessionStorage.getItem(RESUME) || 'null');
    sessionStorage.removeItem(RESUME);
  } catch { resume = null; }
  if (resume && TOURS[resume.name] && TOURS[resume.name][resume.at]?.page === page) {
    start(resume.name, resume.at);
  } else if (page === 'home') {
    if (!fromHash()) me().then((m) => { if (m.tour_done === false) start('welcome'); }).catch(() => {});
  }
  // The menu's Welcome tour links to ./#tour, which only changes the hash
  // when Home is already open.
  function fromHash() {
    if (page !== 'home' || location.hash !== '#tour') return false;
    history.replaceState(null, '', location.pathname + location.search);
    start('welcome');
    return true;
  }
  addEventListener('hashchange', fromHash);
})();
