const { test } = require('node:test');
const assert = require('node:assert/strict');
const H = require('./static/home.js');

const TZ = 'Asia/Kolkata';
const at = (s) => Math.floor(Date.parse(s) / 1000);
const win = (meal, a, b) => ({ meal, start: at(`2026-11-26T${a}:00+05:30`), end: at(`2026-11-26T${b}:00+05:30`) });
const WINS = [win('breakfast', '07:15', '10:30'), win('lunch', '12:15', '14:45'), win('dinner', '19:15', '21:45')];

test('the verdict counts what needs you, else says the week', () => {
  assert.equal(H.verdictText(1, 340), '1 thing needs you.');
  assert.equal(H.verdictText(3, 0), '3 things need you.');
  assert.equal(H.verdictText(0, 340), 'All good. ₹340 this week.');
  assert.equal(H.verdictText(0, 1250.5), 'All good. ₹1,251 this week.');
  assert.equal(H.verdictText(0, 0), 'All good.');
});

test('the since line says when, and only what happened', () => {
  const now = at('2026-11-26T13:00:00+05:30');
  assert.equal(H.sinceText({ since: at('2026-11-24T20:00:00+05:30'), sold: 4, earned: 180, refunds: 1 }, now, TZ), 'Since Tuesday: 4 sold, ₹180, 1 refund cleared.');
  assert.equal(H.sinceText({ since: at('2026-11-25T20:00:00+05:30'), sold: 1, earned: 60, refunds: 2 }, now, TZ), 'Since yesterday: 1 sold, ₹60, 2 refunds cleared.');
  assert.equal(H.sinceText({ since: at('2026-11-26T09:40:00+05:30'), sold: 0, earned: 0, refunds: 0 }, now, TZ), 'Nothing new since 09:40.');
  assert.equal(H.sinceText({ since: at('2026-11-12T09:40:00+05:30'), sold: 2, earned: 90 }, now, TZ), 'Since 12 Nov: 2 sold, ₹90.');
  assert.equal(H.sinceText({ since: 0, sold: 3 }, now, TZ), '');
  assert.equal(H.sinceText(null, now, TZ), '');
});

test('the week runs Monday to today and skips unsold', () => {
  const N = { today: '2026-11-26', sales: [
    { date: '2026-11-23', state: 'sold', amount: 50 },
    { date: '2026-11-26', state: 'sending', amount: 40 },
    { date: '2026-11-25', state: 'armed', amount: 99 },
    { date: '2026-11-22', state: 'sold', amount: 70 },
  ] };
  assert.equal(H.weekTotal(N), 90);
  assert.equal(H.weekTotal(null), null);
});

test('rail nodes follow the windows and map states to icons', () => {
  const cells = [{ meal: 'breakfast', state: 'ate' }, { meal: 'lunch', state: 'selling' }, { meal: 'dinner', state: 'scheduled' }];
  const N = { today: '2026-11-26', windows: WINS, days: [{ date: '2026-11-26', cells }], upcoming: [] };
  const nodes = H.railNodes(N, null);
  assert.deepEqual(nodes.map((n) => n.icon), ['fork', 'live', 'clock']);
  assert.deepEqual(nodes.map((n) => n.tap), [false, true, true]);
  // Armed or handed off outside a sale, the sheet has nothing to show.
  const one = (cell) => H.railNodes({ ...N, days: [{ date: '2026-11-26', cells: [{ meal: 'breakfast', ...cell }] }] }, null)[0].tap;
  assert.equal(one({ state: 'armed' }), false);
  assert.equal(one({ state: 'handoff', task: { id: 4 } }), true);
  const icons = (state) => H.railNodes({ ...N, days: [{ date: '2026-11-26', cells: [{ meal: 'breakfast', state }] }] }, null)[0].icon;
  assert.equal(icons('open'), 'ticket');
  assert.equal(icons('sold'), 'coin');
  assert.equal(icons('wasted'), 'crumpled');
  assert.equal(icons('none'), 'empty');
  // A meal missing from the day reads as not registered.
  assert.equal(H.railNodes(N, null).length, 3);
  assert.equal(H.railNodes({ ...N, days: [] }, null)[0].icon, 'empty');
  // Before api/sales loads, api/state's windows draw unknown nodes.
  const D = { today: WINS.map((w) => ({ ...w, date: '2026-11-26' })) };
  assert.deepEqual(H.railNodes(null, D).map((n) => n.icon), ['unknown', 'unknown', 'unknown']);
});

test('hide snacks: the rail shows only the meals api/sales lists', () => {
  const four = [WINS[0], WINS[1], win('snacks', '16:30', '18:00'), WINS[2]];
  assert.equal(H.railNodes({ today: '2026-11-26', windows: four, days: [] }, null).length, 4);
  assert.equal(H.railNodes({ today: '2026-11-26', windows: WINS, days: [] }, null).length, 3);
});

test('rail progress fills to the meal being served and creeps between meals', () => {
  const p = (t) => H.railProgress(WINS, at(`2026-11-26T${t}:00+05:30`));
  assert.equal(p('06:00'), 0);
  assert.equal(p('08:00'), 0);
  assert.equal(p('13:00'), 0.5);
  assert.ok(p('11:00') > 0 && p('11:00') < 0.5);
  assert.equal(p('23:00'), 1);
});

test('a sale is new only against a previous load', () => {
  const a = H.soldKeys({ sales: [{ date: 'd', meal: 'lunch', state: 'sold', buyer: 'x' }] });
  const b = H.soldKeys({ sales: [{ date: 'd', meal: 'lunch', state: 'sold', buyer: 'x' }, { date: 'd', meal: 'dinner', state: 'sending', buyer: 'y' }, { date: 'd', meal: 'snacks', state: 'armed', buyer: 'z' }] });
  assert.equal(H.newSales(null, b), 0);
  assert.equal(H.newSales(a, b), 1);
  assert.equal(H.newSales(b, b), 0);
});

test('the orb: off beats live beats idle; attention tints it', () => {
  assert.deepEqual(H.orbState({ connected: false, live: true, needs: 0 }), { mode: 'off', attn: false });
  assert.deepEqual(H.orbState({ connected: true, live: true, needs: 2 }), { mode: 'live', attn: true });
  assert.deepEqual(H.orbState({ connected: null, live: false, needs: 0 }), { mode: 'idle', attn: false });
});

test('each kind of item gets its one fix', () => {
  const refund = H.cardSpec({ kind: 'refund', detail: 'Send ₹60 back to Kabir, unless they got the meal.', amount: 60, phone: '+91 90000 00103' }, 'Lunch · yesterday');
  assert.equal(refund.title, 'Refund ₹60');
  assert.equal(refund.sub, 'to Kabir · Lunch · yesterday');
  assert.equal(refund.action.href, 'upi://pay?am=60.00&cu=INR&tn=messwa%20refund');
  assert.equal(refund.alt.href, 'https://wa.me/919000000103');
  // With a sale, its buyer sheet sits beside the UPI link.
  assert.equal(H.cardSpec({ kind: 'refund', amount: 60, task: 7 }).alt.kind, 'sale');
  // Paise stay, so the label matches the link.
  const odd = H.cardSpec({ kind: 'refund', amount: 52.5, task: 7 });
  assert.equal(odd.action.label, 'Pay ₹52.50');
  assert.equal(odd.action.href, 'upi://pay?am=52.50&cu=INR&tn=messwa%20refund');
  assert.equal(H.cardSpec({ kind: 'refund', detail: 'x', task: 7 }).action.kind, 'sale');
  assert.equal(H.cardSpec({ kind: 'whatsapp' }).action.kind, 'relink');
  const owed = H.cardSpec({ kind: 'refund', detail: "Send what they paid back to Kabir, unless they got the meal. WhatsApp didn't show the amount; check your UPI app.", task: 7, phone: '+91 90000 00103' }, 'Dinner · today');
  assert.equal(owed.title, 'Refund due');
  assert.equal(owed.sub, 'to Kabir · Dinner · today');
  assert.equal(owed.action.kind, 'sale');
  assert.equal(owed.alt.href, 'https://wa.me/919000000103');
  const pay = H.cardSpec({ kind: 'payment', detail: "Kabir got the QR for ₹60, but WhatsApp didn't show how much they paid. Check your UPI app.", amount: 60, task: 7, phone: '+91 90000 00103' }, 'Dinner · today');
  assert.equal(pay.title, 'Check you got ₹60');
  assert.equal(pay.sub, 'from Kabir · Dinner · today');
  assert.equal(pay.action.kind, 'sale');
  assert.equal(pay.alt.href, 'https://wa.me/919000000103');
  assert.equal(H.cardSpec({ kind: 'post', task: 3, group: 'g@g.us' }).action.kind, 'retry');
  assert.equal(H.cardSpec({ kind: 'post', task: 3 }).action.kind, 'sale');
  assert.equal(H.cardSpec({ kind: 'delivery', task: 3 }).action.kind, 'sale');
  // No sale to open: the meal on Sales instead.
  assert.equal(H.cardSpec({ kind: 'delivery', date: '2026-11-26', meal: 'lunch' }).action.href, 'sales.html#attention-meal=2026-11-26%7Clunch');
  assert.equal(H.cardSpec({ kind: 'blocked' }).action.href, 'sales.html');
  // A blocked sale often ended before anyone answered: always the meal.
  assert.equal(H.cardSpec({ kind: 'blocked', task: 9, date: '2026-11-26', meal: 'lunch' }).action.href, 'sales.html#attention-meal=2026-11-26%7Clunch');
  assert.equal(H.cardSpec({ kind: 'rule', rule: 4 }).action.href, 'sales.html#recurring-rule=4');
  assert.equal(H.cardSpec({ kind: 'schedule', date: '2026-11-26', meal: 'lunch' }).action.href, 'sales.html#attention-meal=2026-11-26%7Clunch');
  assert.equal(H.cardSpec({ kind: 'setup-groups' }).action.label, 'Pick groups');
  assert.equal(H.cardSpec({ kind: 'setup-upi' }).action.label, 'Add UPI');
  assert.equal(H.cardSpec({ kind: 'mystery', title: 'Huh' }).title, 'Huh');
});

test('setup gaps become cards that cannot be swiped away', () => {
  assert.deepEqual(H.setupItems({ no_groups: true, no_upi: true }).map((x) => [x.id, x.resolvable]), [['setup-groups', false], ['setup-upi', false]]);
  assert.deepEqual(H.setupItems(null), []);
});

test('a swipe dismisses past a third of the card', () => {
  assert.equal(H.swipeDone(100, 300), false);
  assert.equal(H.swipeDone(-110, 300), true);
});

test('buyers waiting on you in a running sale become cards', () => {
  const task = (id, buyers) => ({ id, min: 50, max: 80, buyers });
  const N = {
    days: [{ date: '2026-11-26', cells: [
      { meal: 'lunch', state: 'selling', task: task(7, [
        { key: 'a', name: 'Meera', phone: '+91 98111 11111', state: 'parked', price: 60 },
        { key: 'b', state: 'negotiating' },
        { key: 'c', state: 'parked', muted: true },
      ]) },
      { meal: 'dinner', state: 'open', extras: [{ name: 'Egg', slots: [{ slot: 'dinner#e1', state: 'selling', task: task(9, [{ key: 'd', state: 'parked' }]) }, { slot: 'dinner#e2', state: 'scheduled' }] }] },
    ] }],
    upcoming: [{ date: '2026-11-26', cells: [{ meal: 'lunch', task: task(7, [{ key: 'a', state: 'parked' }]) }] }],
    friends: [{ date: '2026-11-26', meal: 'breakfast', task: task(11, [{ key: 'e', state: 'parked' }]) }],
  };
  const got = H.parkedItems(N);
  assert.deepEqual(got.map((x) => x.id), ['parked-7-a', 'parked-9-d', 'parked-11-e']);
  assert.equal(got[0].resolvable, false);
  assert.deepEqual(H.parkedItems(null), []);

  const spec = H.cardSpec(got[0], 'Lunch · today');
  assert.equal(spec.title, 'Meera needs you');
  assert.equal(spec.sub, 'offered ₹60 · Lunch · today');
  assert.deepEqual(spec.action, { kind: 'sale', label: 'Open sale' });
  assert.equal(spec.alt.href, 'https://wa.me/919811111111');
  assert.equal(H.cardSpec(got[1]).title, 'A buyer needs you');
  assert.equal(H.cardSpec(got[1]).alt, null);
});

test('only view and navigation fix cards are full-card clickable', () => {
  // Safe view/navigation actions.
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'payment', task: 7 }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'delivery', task: 7 }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'whatsapp' }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'rule', rule: 4 }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'schedule', date: '2026-11-26', meal: 'lunch' }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'blocked', date: '2026-11-26', meal: 'lunch' }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'setup-groups' }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'setup-upi' }).action), true);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'refund', task: 7 }).action), true); // no amount: opens sale

  // Unsafe POST or payment/external actions must not be full-card clickable.
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'refund', amount: 60, task: 7 }).action), false);
  assert.equal(H.cardClickable(H.cardSpec({ kind: 'post', task: 3, group: 'g@g.us' }).action), false);
  assert.equal(H.cardClickable({ kind: 'href', href: 'https://wa.me/919000000001' }), false);
  assert.equal(H.cardClickable({ kind: 'href', href: '//example.com/x' }), false);
  assert.equal(H.cardClickable({ kind: 'href', href: '' }), false);
  assert.equal(H.cardClickable(null), false);
});

test('fixCardClick opens primary action and respects inner controls, selection, swipe, and modifiers', () => {
  const makeCard = (leaving = false) => ({
    _swiped: false,
    _swipeReset: 0,
    classList: { contains: (cls) => cls === 'leaving' && leaving },
  });
  const makeTarget = (matched) => ({
    closest: (sel) => (matched && sel.includes(matched) ? {} : null),
  });
  const makeGo = (href = '') => {
    const go = { href, disabled: false, clicks: 0, click() { this.clicks++; } };
    return go;
  };

  // Plain click on card body triggers primary action.
  const c1 = makeCard();
  const g1 = makeGo();
  const saleAct = { kind: 'sale', label: 'Open sale' };
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, g1, saleAct, { getSelection: () => '' }), true);
  assert.equal(g1.clicks, 1);

  // Inner buttons, links, images, and relink panel do not double-fire.
  for (const tag of ['button', 'a', 'img', '.fix-panel']) {
    assert.equal(H.fixCardClick({ button: 0, target: makeTarget(tag) }, c1, g1, saleAct, { getSelection: () => '' }), false);
  }
  assert.equal(g1.clicks, 1);

  // Non-primary mouse button and active text selection are ignored.
  assert.equal(H.fixCardClick({ button: 2, target: makeTarget(null) }, c1, g1, saleAct, { getSelection: () => '' }), false);
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, g1, saleAct, { getSelection: () => 'Kabir' }), false);
  assert.equal(g1.clicks, 1);

  // Swipe drag suppresses the ensuing click and clears the flag for later taps.
  c1._swiped = true;
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, g1, saleAct, { getSelection: () => '' }), false);
  assert.equal(c1._swiped, false);
  assert.equal(g1.clicks, 1);
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, g1, saleAct, { getSelection: () => '' }), true);
  assert.equal(g1.clicks, 2);

  // Non-clickable actions (refund upi:// and retry) never fire from the card body.
  const gBad = makeGo('upi://pay?am=60.00');
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, gBad, { kind: 'href', href: 'upi://pay?am=60.00' }, { getSelection: () => '' }), false);
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, gBad, { kind: 'retry', label: 'Retry' }, { getSelection: () => '' }), false);
  assert.equal(gBad.clicks, 0);

  // Modifier click on an internal href opens in a new tab instead of calling click().
  const gHref = makeGo('sales.html#recurring-rule=7');
  const opened = [];
  const hrefAct = { kind: 'href', label: 'Fix rule', href: 'sales.html#recurring-rule=7' };
  assert.equal(H.fixCardClick({ button: 0, ctrlKey: true, target: makeTarget(null) }, c1, gHref, hrefAct, { getSelection: () => '', open: (u) => opened.push(u) }), true);
  assert.deepEqual(opened, ['sales.html#recurring-rule=7']);
  assert.equal(gHref.clicks, 0);
  // Plain click on internal href calls click().
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, gHref, hrefAct, { getSelection: () => '' }), true);
  assert.equal(gHref.clicks, 1);

  // Leaving card, open relink panel, or disabled primary button is ignored.
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, makeCard(true), g1, saleAct, { getSelection: () => '' }), false);
  const cRelink = makeCard();
  const gRelink = makeGo();
  const relinkAct = { kind: 'relink', label: 'Relink' };
  cRelink._panel = {};
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, cRelink, gRelink, relinkAct, { getSelection: () => '' }), false);
  assert.equal(gRelink.clicks, 0);
  cRelink._panel = null;
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, cRelink, gRelink, relinkAct, { getSelection: () => '' }), true);
  assert.equal(gRelink.clicks, 1);
  g1.disabled = true;
  assert.equal(H.fixCardClick({ button: 0, target: makeTarget(null) }, c1, g1, saleAct, { getSelection: () => '' }), false);
  assert.equal(g1.clicks, 2);
});
