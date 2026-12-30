const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// tour-plan.js is a browser script, so it runs in a bare context here.
const ctx = vm.createContext({});
vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/tour-plan.js'), 'utf8') +
  '\nthis.TOURS = TOURS; this.TOUR_HREF = TOUR_HREF; this.AUTO_TOURS = AUTO_TOURS; this.hasHelp = hasHelp; this.planStops = planStops; this.stopText = stopText; this.placeCard = placeCard; this.stopCount = stopCount;', ctx);
const { TOURS, TOUR_HREF, AUTO_TOURS, hasHelp, planStops, stopText, placeCard, stopCount } = ctx;

test('the welcome tour has six steps and ends on the ? button', () => {
  const w = TOURS.welcome;
  assert.deepEqual([...new Set(w.map((s) => s.step))], [1, 2, 3, 4, 5, 6]);
  assert.equal(w[0].page, 'home');
  assert.equal(w.at(-1).target, '.shell-help');
  // Step 1 asks for a tap and no more; the calendar is a step of its own.
  assert.equal(w[0].body, "Tap one of today's meals.");
  assert.equal(w.find((s) => s.step === 3).body, "The jar fills with what you've earned this month, measured against your mess bill.");
  assert.equal(w.find((s) => s.step === 4).target, '.week');
});

test('the practice sale covers picking, pricing, starting, buyers, editing and selling', () => {
  const demo = TOURS.welcome.filter((s) => s.demo);
  assert.deepEqual([...demo.map((s) => s.act || '')], ['pick', '', 'start', '', '', '', '', 'edit', 'sell']);
  // It ends by selling, and the money lands in the jar on the Money tab.
  const jar = TOURS.welcome.find((s) => s.step === 3);
  assert.equal(jar.show, 'jar');
  assert.match(jar.sold, /\{amount\} just went in/);
  // Every step the practice sale makes has a told stand-in without it.
  for (const n of new Set(demo.map((s) => s.step))) assert.ok(TOURS.welcome.some((s) => s.nodemo && s.step === n), `step ${n}`);
  const plan = (demo_) => planStops(TOURS.welcome, 'home', () => false, demo_).filter((s) => s.page === 'home');
  assert.ok(plan(true).every((s) => s.demo));
  assert.ok(plan(false).every((s) => s.nodemo));
});

test('the welcome tour counts steps, a help tour counts stops', () => {
  const w = planStops(TOURS.welcome, 'home', () => true, true);
  const live = w.findIndex((s) => s.title === 'Talk to buyers');
  assert.deepEqual({ ...stopCount(w, live) }, { text: 'Step 2 of 6', dots: 6, on: 1 });
  assert.deepEqual({ ...stopCount(TOURS.money, 2) }, { text: '3 of 7', dots: 7, on: 2 });
});

test('the welcome tour starts on Home and the Buy tour on Buy, by themselves', () => {
  assert.deepEqual({ ...AUTO_TOURS }, { home: 'welcome', buy: 'buy' });
  for (const [page, name] of Object.entries(AUTO_TOURS)) assert.equal(TOURS[name][0].page, page);
  // The Buy tour opens on the board itself, the part a new user came for.
  assert.equal(TOURS.buy[0].target, '#grid');
  assert.match(TOURS.buy.find((s) => s.target === '#day').body, /06:00 to midnight/);
});

test('every stop names a page the tour can go to', () => {
  for (const [name, stops] of Object.entries(TOURS)) {
    for (const s of stops) {
      assert.ok(TOUR_HREF[s.page], `${name}: ${s.title} is on ${s.page}`);
      assert.ok(s.target && s.title && s.body, `${name}: ${s.title}`);
      if (name !== 'welcome') assert.equal(s.page, name, `${name}'s help stays on its page`);
    }
  }
});

test('the pages with a ? tour, and only those', () => {
  for (const p of ['home', 'buy', 'money', 'settings', 'account']) assert.ok(hasHelp(p), p);
  for (const p of ['welcome', 'insights', 'usage', 'admin-settings', '']) assert.ok(!hasHelp(p), p);
});

test('a stop whose target is missing is left out unless it has something to say', () => {
  const stops = [
    { page: 'home', target: '#a', title: 'a', body: 'a' },
    { page: 'home', target: '#b', title: 'b', body: 'b' },
    { page: 'home', target: '#c', title: 'c', body: 'c', empty: 'no c' },
    { page: 'money', target: '#d', title: 'd', body: 'd' },
  ];
  const kept = planStops(stops, 'home', (sel) => sel === '#a');
  assert.deepEqual(kept.map((s) => s.title), ['a', 'c', 'd']);
});

test('what a stop says follows what is on screen', () => {
  const rail = TOURS.welcome.find((s) => s.nodemo && s.step === 1);
  assert.match(stopText(rail, true, true), /^Tap one of today's meals/);
  assert.match(stopText(rail, true, false), /register on the mess site/);
  assert.match(stopText(rail, false, false), /register on the mess site/);
  const live = TOURS.welcome.find((s) => s.nodemo && s.step === 2);
  assert.match(stopText(live, true, true), /Edit prices/);
  assert.match(stopText(live, false, true), /When a meal is on sale/);
});

const desk = { w: 1280, h: 800, top: 0, bottom: 800 };
const phone = { w: 390, h: 844, top: 0, bottom: 784 };
const card = { w: 360, h: 180 };

test('the card sits below its target when there is room, above when not', () => {
  const low = placeCard({ left: 100, top: 100, width: 200, height: 40 }, card, desk);
  assert.equal(low.side, 'below');
  assert.equal(low.top, 152);
  const high = placeCard({ left: 100, top: 650, width: 200, height: 40 }, card, desk);
  assert.equal(high.side, 'above');
  assert.equal(high.top, 650 - 12 - 180);
});

test('the card stays on screen and keeps clear of the tab bar', () => {
  const right = placeCard({ left: 1200, top: 10, width: 60, height: 40 }, card, desk);
  assert.equal(right.left, 1280 - 16 - 360);
  const p = placeCard({ left: 20, top: 640, width: 100, height: 40 }, card, phone);
  assert.equal(p.width, 390 - 32);
  assert.equal(p.left, 16);
  assert.equal(p.side, 'above');
  assert.ok(p.top + card.h <= phone.bottom);
});

test('a target taller than the screen gets the card over its bottom edge', () => {
  const p = placeCard({ left: 0, top: 10, width: 390, height: 770 }, card, phone);
  assert.equal(p.side, 'over');
  assert.equal(p.top, 784 - 180 - 16);
});

test('no target centres the card', () => {
  const p = placeCard(null, card, desk);
  assert.equal(p.side, 'centre');
  assert.equal(p.left, (1280 - 360) / 2);
  assert.equal(p.top, (800 - 180) / 2);
});
