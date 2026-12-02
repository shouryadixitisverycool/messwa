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
//
// The welcome tour's first two steps are a practice sale on Home. The
// stops marked interact let clicks through to their target, and this file
// catches every one that would act for real: a meal on the rail opens the
// sell sheet on a made-up copy of that meal, its buttons start a practice
// sale (live.js's liveDemo) instead of posting, and the practice card's
// buttons change only the practice sale. Nothing reaches api/sell-action.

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

  // rectOf is where stop s's target sits: the first visible match, or with
  // s.union every visible match together. n is the element (the first).
  function rectOf(s) {
    const ns = [];
    for (const n of document.querySelectorAll(s.target)) {
      if (n.closest('[hidden]')) continue;
      const r = n.getBoundingClientRect();
      if (r.width > 0 && r.height > 0) { ns.push([n, r]); if (!s.union) break; }
    }
    if (!ns.length) return null;
    const r = ns.reduce((a, [, b]) => ({ left: Math.min(a.left, b.left), top: Math.min(a.top, b.top), right: Math.max(a.right, b.right), bottom: Math.max(a.bottom, b.bottom) }),
      { left: Infinity, top: Infinity, right: -Infinity, bottom: -Infinity });
    return { n: ns[0][0], left: r.left, top: r.top, width: r.right - r.left, height: r.bottom - r.top, bottom: r.bottom };
  }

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
    back.addEventListener('click', () => goBack());
    const next = el('button', 'btn primary tour-next', 'Next');
    next.type = 'button';
    next.addEventListener('click', () => goNext());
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
    const r = rectOf(s);
    const n = r && r.n;
    // A target that turned up (or went) since the card was drawn, or meals
    // that loaded late, change what the card says.
    if (lit(s, n) !== T.lit) say(s, n);
    const v = view();
    // The top bar is the one thing above the line view() draws under it,
    // and a sheet the one thing over the tab bar below it.
    if (n && n.closest('.shell')) v.top = 0;
    if (n && n.closest('#modal')) v.bottom = innerHeight;
    const pad = 6;
    let vis = null;
    if (r) {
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
    T.body.textContent = s.sold && T.sold ? s.sold.replace('{amount}', `₹${T.sold}`) : stopText(s, !!n, met(s));
  }

  function draw() {
    const s = T.stops[T.at];
    // Open the buyer's row first, so the stop measures and scrolls to it.
    if (s.show === 'open') demoOpen();
    const rr = rectOf(s);
    const n = rr && rr.n;
    say(s, n);
    const count = stopCount(T.stops, T.at);
    T.count.textContent = count.text;
    T.foot.hidden = false;
    T.back.hidden = T.at === 0 || !!s.noBack;
    T.next.textContent = s.button && s.act ? s.button : T.at === T.stops.length - 1 ? 'Done' : 'Next';
    // Steps of the welcome tour are marks; a help tour's dots jump to a stop.
    const stepped = !!s.step;
    T.dots.replaceChildren(...Array.from({ length: count.dots }, (_, i) => {
      const d = el(stepped ? 'span' : 'button', 'tour-dot' + (i === count.on ? ' on' : ''));
      if (stepped) { d.setAttribute('aria-hidden', 'true'); return d; }
      d.type = 'button';
      d.setAttribute('aria-label', T.stops[i].title);
      if (i === T.at) d.setAttribute('aria-current', 'step');
      d.addEventListener('click', () => go(i, i < T.at ? -1 : 1));
      return d;
    }));
    // An interact stop lets clicks reach the page, which can't be inert then.
    T.root.classList.toggle('interact', !!s.interact);
    hush(!s.interact);
    // The spotlight glides from one stop to the next, but not while it
    // follows a scroll.
    T.root.classList.add('moving');
    clearTimeout(T.glide);
    T.glide = setTimeout(() => T && T.root.classList.remove('moving'), 300);
    // A target in the sell sheet is scrolled to within the sheet.
    if (n && n.closest('#sheet')) n.scrollIntoView({ block: 'nearest', behavior: 'auto' });
    else if (n) {
      const v = view();
      // The top bar sits above view()'s top on wide screens, where it
      // sticks; on phones it scrolls away and has to come back.
      if (n.closest('.shell')) v.top = 0;
      if (rr.top < v.top || rr.bottom > v.bottom) {
        n.scrollIntoView({ block: rr.height < (v.bottom - v.top) * 0.5 ? 'center' : 'start', behavior: reduced.matches ? 'auto' : 'smooth' });
      }
    }
    place();
    T.next.focus({ preventScroll: true });
    // The practice sale's money lands in the jar once the spotlight is on it.
    if (s.show === 'jar' && T.sold && typeof jarPractice === 'function') after(reduced.matches ? 0 : 450, () => jarPractice(T.sold));
  }

  // ---------- moving ----------

  // goNext is the card's Next (and ArrowRight): a practice stop does its
  // action, the last stop ends the tour. goBack is Back (and ArrowLeft),
  // which some practice stops don't have. Neither does anything while a
  // practice action is still moving the tour on.
  function goNext() {
    if (!T || !T.stops || T.busy) return;
    const s = T.stops[T.at];
    if (s.act) return act(s, null);
    return T.at === T.stops.length - 1 ? end(true) : step(1);
  }
  function goBack() {
    if (!T || !T.stops || T.busy) return;
    if (T.at === 0 || T.stops[T.at].noBack) return;
    step(-1);
  }

  // step moves one stop along a fresh plan, so a part that loaded while
  // this stop was up (the weekly recap after the jar) is the next one.
  function step(dir) {
    const cur = T.stops[T.at];
    T.stops = planStops(TOURS[T.name], page, (sel) => sel === cur.target || !!shown(sel), T.demo);
    T.at = T.stops.indexOf(cur);
    go(T.at + dir, dir);
  }

  // go shows stop i, moving to its page first. dir is the way the tour is
  // going, so a stop whose target has gone since the plan is passed over.
  function go(i, dir) {
    if (!T || !T.stops || i < 0 || i >= T.stops.length) return;
    const s = T.stops[i];
    if (s.page !== page) {
      try { sessionStorage.setItem(RESUME, JSON.stringify({ name: T.name, at: TOURS[T.name].indexOf(s), sold: T.sold || 0 })); } catch { /* starts over there */ }
      // Take the overlay down first, so going Back in the browser doesn't
      // bring it back from the page cache.
      teardown();
      location.href = TOUR_HREF[s.page];
      return;
    }
    // Back to picking a meal closes the practice sell sheet it opened.
    if (s.act === 'pick') demoCloseSheet();
    // A stop that opens a buyer's row does so before its target is checked.
    if (s.show === 'open') demoOpen();
    if (!s.empty && !s.act && !shown(s.target)) {
      const j = i + dir;
      if (j >= 0 && j < T.stops.length) return go(j, dir);
    }
    // Plan again around this stop: parts that loaded late (the weekly
    // recap, Home's cards) join, and ones that went leave.
    T.stops = planStops(TOURS[T.name], page, (sel) => sel === s.target || !!shown(sel), T.demo);
    T.at = T.stops.indexOf(s);
    draw();
  }

  function onKey(e) {
    if (!T) return;
    const plain = !e.altKey && !e.ctrlKey && !e.metaKey;
    if (e.key === 'Escape') { e.stopImmediatePropagation(); e.preventDefault(); end(false); return; }
    // Keys in an interact stop's target, like the price slider's arrows,
    // work as usual.
    const s = T.stops && T.stops[T.at];
    // Tab stays within the card and, on an interact stop, its target.
    if (e.key === 'Tab') {
      e.stopImmediatePropagation();
      e.preventDefault();
      const pool = [...T.card.querySelectorAll('button')];
      if (s && s.interact) {
        for (const n of document.querySelectorAll(s.target + (s.allow ? ', ' + s.allow : ''))) {
          pool.push(...n.querySelectorAll('button, input, select, textarea, a[href], [tabindex]:not([tabindex="-1"])'));
        }
      }
      // Not what's hidden, disabled or inert, like a shut buyer row's buttons.
      const stops = pool.filter((b) => !b.closest('[hidden], [inert]') && !b.disabled && b.getClientRects().length);
      if (!stops.length) return;
      let i = stops.indexOf(document.activeElement);
      if (i < 0) i = e.shiftKey ? 0 : -1;
      stops[(i + (e.shiftKey ? -1 : 1) + stops.length) % stops.length].focus();
      return;
    }
    if (s && s.interact && allowed(s, e.target) && !T.card.contains(e.target)) return;
    e.stopImmediatePropagation();
    if (plain && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
      e.preventDefault();
      if (e.key === 'ArrowRight' && T.stops && T.at < T.stops.length - 1) goNext();
      if (e.key === 'ArrowLeft') goBack();
      return;
    }
    // Other keys, like the board's 1-5 or R, wait until the tour ends.
  }

  // The page behind the overlay: inert while a tour runs, so neither a
  // screen reader nor a stray key reaches it.
  function hush(on) {
    if (on) {
      for (const n of document.body.children) {
        if (n === T.root || n.inert) continue;
        n.inert = true;
        T.inerted.push(n);
      }
    } else {
      for (const n of T.inerted) n.inert = false;
      T.inerted = [];
    }
  }

  // ---------- the practice sale ----------

  // allowed reports whether a click or key on el may reach the page during
  // interact stop s: it is in s's target, or in the card.
  function allowed(s, el_) {
    if (!el_ || !el_.closest) return false;
    if (T.card.contains(el_)) return true;
    return [...document.querySelectorAll(s.target + (s.allow ? ', ' + s.allow : ''))].some((n) => n.contains(el_));
  }

  // canDemo reports whether Home can run the practice sale: the sell sheet,
  // the live cards and both api answers it builds on.
  const canDemo = () => page === 'home' && typeof SELL !== 'undefined' && typeof window.liveDemo === 'function'
    && typeof N !== 'undefined' && !!N && N.owner !== false && typeof D !== 'undefined' && !!D;

  const tzName = () => (N && N.tz) || 'Asia/Kolkata';
  const isoDay = (u) => new Intl.DateTimeFormat('en-CA', { timeZone: tzName() }).format(u * 1000);

  // demoMeal is the practice copy of meal (or of the next meal still to
  // come when meal is ''): its date and a ledger cell for the sell sheet.
  // It is the next time that meal hasn't started yet, today or tomorrow, so
  // the sheet offers both Start now and Schedule. Nothing about it is real
  // except the meal's name, times and mess.
  function demoMeal(meal) {
    const t = now();
    const today = (D && D.today) || [];
    let seg = today.find((x) => x.meal === meal) || today.find((x) => x.start > t + 60) || today[today.length - 1];
    let start = seg ? seg.start : t + 3600, end = seg ? seg.end : t + 7200;
    const name = seg ? seg.meal : meal || 'dinner';
    // The sheet offers Start now and Schedule only before the offer's own
    // time, list_at around the meal's start (15 minutes before, by default).
    const lead = Math.min(0, (N && N.list_at) || 0);
    if (start + lead <= t + 60) { start += 86400; end += 86400; }
    const date = isoDay(start);
    const real = typeof ledgerCell === 'function' ? ledgerCell(date, name) : null;
    const anyMess = (N.days || []).flatMap((d) => d.cells || []).find((c) => c.mess);
    const c = { ...(real || {}), meal: name, start, end, mess: (real && real.mess) || (anyMess && anyMess.mess) || 'kadamba' };
    for (const k of ['task', 'schedule', 'sale', 'state', 'friend', 'extra', 'slot', 'opens', 'opens_after']) delete c[k];
    return { date, c };
  }

  function demoOpenSheet(meal) {
    const { date, c } = demoMeal(meal);
    T.demoCell = c;
    sheet.className = 'sheet sell-sheet';
    SELL.open(date, c);
    // An account with sell tasks off gets its buttons greyed out; the
    // practice works either way.
    for (const b of document.querySelectorAll('#sheet button')) b.disabled = false;
    const err = document.querySelector('#sheet .sell-err');
    if (err) err.textContent = '';
    T.sheet = true;
  }
  function demoCloseSheet() {
    if (T && T.sheet) { T.sheet = false; if (!$('modal').hidden) closeModal(); }
  }

  // demoSale is the practice sale: four made-up buyers at different stages,
  // with the chats the bot would have had with them.
  function demoSale(c, lo, hi) {
    const t = now();
    const r5 = (x) => Math.max(lo, Math.min(hi, Math.round(x / 5) * 5));
    const mid = r5((lo + hi) / 2), riya = r5(lo + 5), kabir = r5(hi - 5);
    const msg = (id, mine, ago, text) => ({ id, from_me: mine, at: t - ago, kind: 'text', text });
    return {
      id: 'tour-demo', demo: true, state: 'active', meal: c.meal, mess: c.mess, diet: c.diet || '',
      min: lo, max: hi, started: t - 300, ends: c.end, autopilot: false,
      buyers: [
        { key: 'riya', name: 'Riya', state: 'parked', note: 'paid other than WhatsApp Pay', offer: riya, joined: t - 280,
          events: [{ kind: 'read', text: 'offer', n: riya, at: t - 270 }, { kind: 'agreed', n: riya, at: t - 250 }] },
        { key: 'kabir', name: 'Kabir', state: 'offered', asked: kabir, pay_until: t + 240, joined: t - 200,
          events: [{ kind: 'read', text: 'offer', n: mid, at: t - 190 }, { kind: 'bot_said', n: hi, at: t - 180 }, { kind: 'agreed', n: kabir, at: t - 60 }] },
        { key: 'aarav', name: 'Aarav', state: 'negotiating', offer: lo, joined: t - 120, quiet_until: t + 420,
          events: [{ kind: 'read', text: 'offer', n: lo, at: t - 110 }, { kind: 'bot_said', n: hi, at: t - 100 }] },
        { key: 'meera', name: 'Meera', state: 'queued', joined: t - 40 },
      ],
      chats: {
        riya: [
          msg('r1', false, 280, `hi, is the ${c.meal} still there?`),
          msg('r2', true, 275, `Yes! It's ₹${hi}. Pay with WhatsApp Pay and I'll send you the QR right away.`),
          msg('r3', false, 270, `can you do ${riya}?`),
          msg('r4', true, 250, `Okay, ₹${riya} works. Pay with WhatsApp Pay and I'll send the QR.`),
          msg('r5', false, 240, 'sent on gpay'),
        ],
        kabir: [
          msg('k1', false, 200, `${mid}?`),
          msg('k2', true, 180, `Can't go that low. ₹${hi}?`),
          msg('k3', false, 70, `${kabir} final`),
          msg('k4', true, 60, `Deal, ₹${kabir}. Pay with WhatsApp Pay in the next 5 minutes and the QR is yours.`),
        ],
        aarav: [
          msg('a1', false, 120, `${lo}?`),
          msg('a2', true, 100, `It's ₹${hi} right now. The price drops as the meal gets closer.`),
        ],
        meera: [msg('m1', false, 40, 'still available?')],
      },
    };
  }

  function demoStart() {
    if (T.busy) return;
    const c = T.demoCell || demoMeal('').c;
    const vals = [...document.querySelectorAll('#sheet .pr-num')].map((i) => Math.round(+i.value)).filter((x) => x > 0);
    let [lo, hi] = vals.length >= 2 ? [Math.min(...vals), Math.max(...vals)] : [40, 80];
    if (hi === lo) hi = lo + 20;
    demoCloseSheet();
    T.demoSale = demoSale(c, lo, hi);
    window.liveDemo(T.demoSale);
    if (typeof toast === 'function') toast('Practice sale started. Nothing was posted.');
    nextSoon();
  }

  // demoOpen opens a buyer's row if none is, Riya's first: she needs you.
  function demoOpen() {
    if (document.querySelector('.live-sale.is-demo .live-buyer.open')) return;
    const row = document.querySelector('.live-sale.is-demo .live-buyer.t-need .live-row') || document.querySelector('.live-sale.is-demo .live-row');
    if (!row) return;
    // The tour's own click, not the user's: the guard lets it through.
    T.pass = true;
    try { row.click(); } finally { T.pass = false; }
  }

  function demoEdit() {
    if (T.busy) return;
    const v = T.demoSale;
    if (!v) return nextSoon();
    v.max = Math.max(v.min + 5, v.max - 10);
    window.liveDemo({ ...v });
    if (typeof toast === 'function') toast(`Practice: opening price now ₹${v.max}`);
    nextSoon(900);
  }

  // demoSell is the practice sale selling: Kabir's payment arrives, the
  // bot sends his QR and tells the others it's gone, and a coin flies from
  // his row to the Money tab, where the tour goes next with the amount.
  function demoSell() {
    if (T.busy) return;
    const v = T.demoSale;
    const k = v && v.buyers.find((b) => b.key === 'kabir');
    if (!k) return nextSoon();
    T.busy = true;
    const amt = k.asked || k.agreed || v.max;
    const t = now();
    k.state = 'bought';
    delete k.pay_until;
    k.events = [...(k.events || []), { kind: 'image', at: t }, { kind: 'qr_sent', at: t + 1 }];
    for (const b of v.buyers) if (b.key === 'aarav' || b.key === 'meera') b.state = 'told_sold';
    v.chats.kabir = [...v.chats.kabir,
      { id: 'k5', from_me: false, at: t, kind: 'payment', text: `Paid INR ${amt}.00` },
      { id: 'k6', from_me: true, at: t + 1, kind: 'text', text: `Got your ₹${amt}, thanks! Here's the QR for your ${v.meal}. Show it at the mess counter.` }];
    window.liveDemo({ ...v });
    const row = document.querySelector('.live-sale.is-demo .live-buyer[data-key="kabir"]');
    if (row && !row.classList.contains('open')) {
      T.pass = true;
      try { row.querySelector('.live-row').click(); } finally { T.pass = false; }
    }
    if (typeof toast === 'function') toast(`Practice: sold to Kabir for ₹${amt}`);
    T.sold = amt;
    // A beat to see Kabir's row say Bought it, motion or not.
    after(1600, () => flyCoin(document.querySelector('.live-sale.is-demo .live-buyer[data-key="kabir"] .live-amt'), () => {
      T.busy = false;
      step(1);
    }));
  }

  // flyCoin flies a coin from el to the Money tab, the way Home marks a
  // real sale, above the tour's dimming, then calls done.
  function flyCoin(from, done) {
    const tab = document.querySelector('.shell-tab[data-tab="money"]');
    if (reduced.matches || !from || !tab || !tab.animate) { done(); return; }
    const a = from.getBoundingClientRect(), b = tab.getBoundingClientRect();
    const x0 = a.left + a.width / 2, y0 = a.top + a.height / 2;
    const x1 = b.left + b.width / 2, y1 = b.top + b.height / 2;
    const cx = (x0 + x1) / 2, cy = Math.min(y0, y1) - 140;
    const coin = el('div', 'fly-coin tour-coin');
    coin.append(svgEl(icon('coin')));
    document.body.append(coin);
    const frames = [];
    for (let i = 0; i <= 16; i++) {
      const k = i / 16, u = 1 - k;
      const x = u * u * x0 + 2 * u * k * cx + k * k * x1;
      const y = u * u * y0 + 2 * u * k * cy + k * k * y1;
      frames.push({ transform: `translate(${x - 14}px, ${y - 14}px) scale(${1.3 - k * 0.6}) rotate(${k * 540}deg)`, opacity: k > 0.9 ? (1 - k) * 10 : 1 });
    }
    const t = T;
    coin.animate(frames, { duration: 1100, easing: 'cubic-bezier(.45,0,.25,1)' }).finished
      .catch(() => {})
      .then(() => {
        coin.remove();
        if (T !== t) return;
        tab.animate([{ transform: 'scale(1)' }, { transform: 'scale(1.15)' }, { transform: 'scale(1)' }], { duration: 300, easing: 'ease-out' });
        after(320, done);
      });
  }

  // after runs fn after ms for this tour only: teardown clears it, and a
  // tour started since never sees it.
  function after(ms, fn) {
    const t = T;
    const id = setTimeout(() => { if (T === t) { T.timers.delete(id); fn(); } }, ms);
    T.timers.add(id);
  }
  // nextSoon moves on once the page has drawn what the next stop points at.
  // Until then the tour is busy, so a second tap can't skip a stop.
  function nextSoon(ms = 120) { T.busy = true; after(ms, () => { T.busy = false; step(1); }); }

  // act does what stop s's button, or a tap on its target, stands for.
  function act(s, node) {
    if (T.busy) return;
    if (s.act === 'pick') {
      const name = node ? (node.querySelector('.rail-meal')?.textContent || '').toLowerCase() : '';
      demoOpenSheet(name);
      nextSoon();
    } else if (s.act === 'start') demoStart();
    else if (s.act === 'edit') demoEdit();
    else if (s.act === 'sell') demoSell();
  }

  // PRACTICE says what a practice card's other buttons would do for real.
  const PRACTICE = {
    'Sold · send QR': (b) => `In a real sale this sends ${b} the meal QR and records the sale.`,
    Mute: (b) => `In a real sale the bot stops replying to ${b}.`,
    Details: () => 'In a real sale this opens everything about this buyer.',
    'Edit prices': () => 'In a real sale this opens the price slider.',
    'Stop selling': () => 'In a real sale this takes the offer down.',
  };

  // guard sits in front of every click while a tour runs. Clicks outside an
  // interact stop's target do nothing; clicks that would act for real (a
  // meal on the rail, the sheet's buttons, the practice card's) do the
  // practice version instead.
  function guard(e) {
    if (!T || T.pass) return;
    const tgt = e.target;
    if (!tgt || !tgt.closest || T.card.contains(tgt)) return;
    const stop = () => { e.preventDefault(); e.stopImmediatePropagation(); };
    const s = T.stops && T.stops[T.at];
    if (!s || !s.interact || !allowed(s, tgt)) return stop();
    if (e.type !== 'click') return;
    const rail = tgt.closest('#rail .rail-node');
    if (rail) { stop(); if (s.act === 'pick') act(s, rail); return; }
    const sb = tgt.closest('#sheet button');
    if (sb && !sb.closest('.pr-in')) {
      stop();
      if (/CANCEL/.test(sb.textContent)) { if (!T.busy) { demoCloseSheet(); step(-2); } return; }
      if (sb.closest('.sell-acts') && s.act === 'start') demoStart();
      return;
    }
    const pill = tgt.closest('.live-sale.is-demo .live-pill, .live-sale.is-demo a');
    if (pill) {
      stop();
      if (s.act === 'edit' && !pill.classList.contains('stop') && pill.closest('.live-foot')) return demoEdit();
      const li = pill.closest('.live-buyer');
      const who = li ? li.querySelector('.live-name')?.textContent || 'them' : '';
      const say_ = PRACTICE[pill.textContent.trim()];
      if (say_ && typeof toast === 'function') toast(say_(who));
    }
  }

  // start puts the overlay up at once, waits for the page to draw what the
  // tour points at, then runs tour name from stop at (an index into the
  // full list).
  async function start(name, at = 0, sold = 0) {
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
    const t = T = Object.assign(build(), { name, inerted: [], lit: null, back0, timers: new Set(), busy: false, sold: +sold || 0 });
    document.body.append(T.root);
    hush(true);
    addEventListener('keydown', onKey, true);
    // Not touchstart: cancelling that would stop a phone scrolling the page.
    for (const ev of ['click', 'pointerdown', 'mousedown']) addEventListener(ev, guard, true);
    addEventListener('transitionend', later, true);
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
    // A sheet the page opened meanwhile (a link to a sale) is real: step
    // aside rather than run over it. An auto tour tries again next visit.
    if (document.querySelector('.modal:not([hidden])')) { teardown(); return; }
    const all = TOURS[name];
    T.demo = canDemo();
    const keep = planStops(all, page, (sel) => !!shown(sel), T.demo);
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
    if (T.demoSale) window.liveDemo(null);
    // The practice money comes back out of the jar.
    if (T.sold && typeof jarPractice === 'function') jarPractice(0);
    demoCloseSheet();
    removeEventListener('keydown', onKey, true);
    for (const ev of ['click', 'pointerdown', 'mousedown']) removeEventListener(ev, guard, true);
    removeEventListener('transitionend', later, true);
    for (const id of T.timers) clearTimeout(id);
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
    start(resume.name, resume.at, resume.sold);
  } else if (!fromHash() && AUTO_TOURS[page]) {
    const name = AUTO_TOURS[page];
    me().then((m) => { if (Array.isArray(m.tours_done) && !m.tours_done.includes(name)) start(name); }).catch(() => {});
  }
})();
