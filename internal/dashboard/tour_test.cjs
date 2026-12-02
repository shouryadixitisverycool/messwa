const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// tour-plan.js is a browser script, so it runs in a bare context here.
const ctx = vm.createContext({});
vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/tour-plan.js'), 'utf8') +
  '\nthis.TOURS = TOURS; this.TOUR_HREF = TOUR_HREF; this.AUTO_TOURS = AUTO_TOURS; this.hasHelp = hasHelp; this.planStops = planStops; this.stopText = stopText; this.placeCard = placeCard;', ctx);
const { TOURS, TOUR_HREF, AUTO_TOURS, hasHelp, planStops, stopText, placeCard } = ctx;

test('the welcome tour has five stops and ends on the ? button', () => {
  const w = TOURS.welcome;
  assert.equal(w.length, 5);
  assert.equal(w[0].page, 'home');
  assert.equal(w.at(-1).target, '.shell-help');
});

test('the welcome tour starts on Home and the Buy tour on Buy, by themselves', () => {
  assert.deepEqual({ ...AUTO_TOURS }, { home: 'welcome', buy: 'buy' });
  for (const [page, name] of Object.entries(AUTO_TOURS)) assert.equal(TOURS[name][0].page, page);
  // The Buy tour opens on the board itself, the part a new user came for.
  assert.equal(TOURS.buy[0].target, '#grid');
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
  const rail = TOURS.welcome[0];
  assert.match(stopText(rail, true, true), /^Tap one of today's meals/);
  assert.match(stopText(rail, true, false), /register on the mess site/);
  assert.match(stopText(rail, false, false), /register on the mess site/);
  const live = TOURS.welcome[1];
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
