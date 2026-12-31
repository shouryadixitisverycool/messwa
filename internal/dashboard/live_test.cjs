const { test } = require('node:test');
const assert = require('node:assert/strict');
const L = require('./static/live.js');

const buyer = (key, state, extra = {}) => ({ key, name: key, state, joined: 100, events: [], ...extra });
const sale = (id, extra = {}) => ({ id, state: 'active', meal: 'dinner', base_meal: 'dinner', min: 55, max: 70, buyers: [], ...extra });

test('a buyer reads by state, and parked buyers say why', () => {
  const v = sale(1);
  assert.deepEqual(
    [L.liveBuyer(buyer('a', 'parked', { note: 'they says they paid by gpay' }), v).word, L.liveBuyer(buyer('a', 'parked', { note: 'below the lowest price' }), v).word],
    ['Says they paid', 'Below your lowest']);
  const pay = L.liveBuyer(buyer('b', 'offered', { asked: 65, pay_until: 1300 }), v);
  assert.equal(pay.tone, 'pay');
  assert.equal(pay.word, 'Paying ₹65');
  assert.deepEqual(pay.timer, [1000, 1300]);
  const talk = L.liveBuyer(buyer('c', 'negotiating', { offer: 48, quiet_until: 900, events: [{ at: 700, kind: 'bot_said', n: 62 }] }), v);
  assert.deepEqual([talk.tone, talk.price, talk.timer], ['talk', 48, [700, 900]]);
  assert.equal(L.liveBuyer(buyer('d', 'negotiating', { muted: true }), v).tone, 'gone');
  assert.equal(L.liveBuyer(buyer('e', 'parked', { refund: 60 }), v).word, 'Refund ₹60 due');
  assert.equal(L.liveBuyer(buyer('e2', 'parked', { refund: 1200 }), v).word, 'Refund ₹1,200 due');
  assert.equal(L.liveBuyer(buyer('e3', 'parked', { refund: 65.5 }), v).word, 'Refund ₹65.50 due');
  assert.equal(L.liveBuyer(buyer('f', 'agreed', { agreed: 57, events: [{ at: 1, kind: 'image' }] }), v).word, 'Sent a picture');
  const payPic = L.liveBuyer(buyer('g', 'offered', { asked: 60, pay_until: 1300, events: [{ at: 1, kind: 'image' }] }), v);
  assert.deepEqual([payPic.tone, payPic.timer], ['pay', [1000, 1300]]);
});

test('rows put who needs you first, then who came first, and fold the finished', () => {
  const v = sale(1, { buyers: [
    buyer('talk-old', 'negotiating', { joined: 10 }),
    buyer('gone', 'passed'),
    buyer('talk-new', 'negotiating', { joined: 50 }),
    buyer('need', 'parked'),
    buyer('pay', 'offered', { asked: 60 }),
  ] });
  const { active, done } = L.liveRows(v);
  assert.deepEqual(active.map((r) => r.b.key), ['need', 'pay', 'talk-old', 'talk-new']);
  assert.deepEqual(done.map((r) => r.b.key), ['gone']);
});

test('sales list yours, then extras, then friends, soonest end first, only while active', () => {
  const D = { sales: [
    sale(4, { for_friend: true, friend: 'Ravi', ends: 500 }),
    sale(3, { extra: 'Egg', meal: 'dinner#e1' }),
    sale(2, { state: 'sold' }),
    sale(5, { for_friend: true, friend: 'Ana', ends: 400, buyers: [buyer('x', 'parked')] }),
    sale(1),
  ] };
  assert.deepEqual(L.liveSales(D).map((v) => v.id), [1, 3, 5, 4]);
  assert.deepEqual(L.liveSales(null), []);
});

test('the verdict names what sells and the line under it who needs you', () => {
  assert.equal(L.liveVerdict([]), '');
  assert.equal(L.liveVerdict([sale(1)]), 'Selling dinner');
  assert.equal(L.liveVerdict([sale(1), sale(2, { for_friend: true, friend: 'Ravi' })]), 'Selling 2 dinners');
  assert.equal(L.liveVerdict([sale(1), sale(2, { meal: 'lunch', base_meal: 'lunch' })]), 'Selling 2 meals');
  assert.equal(L.liveVerdict([sale(1, { extra: 'Egg', meal: 'dinner#e1' })]), 'Selling dinner egg');
  const lunch = { meal: 'lunch', base_meal: 'lunch' }, snacks = { meal: 'snacks', base_meal: 'snacks' };
  assert.equal(L.liveVerdict([sale(1, lunch), sale(2, lunch)]), 'Selling 2 lunches');
  assert.equal(L.liveVerdict([sale(1, snacks), sale(2, snacks)]), 'Selling 2 snacks');

  const mine = sale(1, { buyers: [buyer('a', 'parked'), buyer('b', 'negotiating')] });
  const ravi = sale(2, { for_friend: true, friend: 'Ravi', buyers: [buyer('c', 'agreed')] });
  assert.equal(L.liveSub([mine, ravi]), "Yours and Ravi's · 1 buyer needs you");
  assert.equal(L.liveSub([sale(1, { buyers: [buyer('b', 'negotiating')] })]), '1 buyer active');
  assert.equal(L.liveSub([sale(2, { for_friend: true })]), "A friend's · Waiting for buyers");
});

test('the track fits the range and every pin, and stacks pins that touch', () => {
  const v = sale(1, { buyers: [buyer('a', 'agreed', { agreed: 60 }), buyer('b', 'parked', { offer: 61 }), buyer('c', 'negotiating', { offer: 30 })] });
  const tr = L.liveTrack(v, L.liveRows(v).active);
  assert.ok(tr.lo <= 25 && tr.hi >= 75, `${tr.lo}..${tr.hi}`);
  assert.ok(tr.min > 0 && tr.max < 100);
  const lifts = Object.fromEntries(tr.pins.map((p) => [p.key, p.lift]));
  assert.equal(lifts.c, 0);
  assert.notEqual(lifts.a, lifts.b);
  const crowd = sale(2, { buyers: ['a', 'b', 'c', 'd'].map((k) => buyer(k, 'agreed', { agreed: 70 })) });
  assert.ok(L.liveTrack(crowd, L.liveRows(crowd).active).pins.every((p) => p.lift <= 1), 'pins never lift past one step');
});

test('steps keep the haggle prices and drop repeats', () => {
  const b = buyer('a', 'agreed', { events: [
    { kind: 'bot_said', n: 70 }, { kind: 'read', text: 'offer', n: 50 }, { kind: 'read', text: 'question' },
    { kind: 'bot_said', n: 62 }, { kind: 'bot_said', n: 62 }, { kind: 'agreed', n: 60 },
  ] });
  assert.deepEqual(L.liveSteps(b).map((s) => [s.who, s.n]), [['bot', 70], ['them', 50], ['bot', 62], ['bot', 60]]);
});

test('a face shows the first letter, or # for none', () => {
  assert.equal(L.liveInitial({ name: 'riya' }), 'R');
  assert.equal(L.liveInitial({ name: '' }), '#');
  assert.equal(L.liveInitial({ name: '🙂 Sam' }), '#');
  assert.equal(L.liveInitial({ name: 'Ånne' }), 'Å');
});

test('titles tag a friend', () => {
  assert.deepEqual(L.liveTitle(sale(1, { for_friend: true, friend: 'Ravi' })), { title: 'Dinner', tag: "Ravi's" });
  assert.deepEqual(L.liveTitle(sale(1, { for_friend: true })), { title: 'Dinner', tag: "A friend's" });
  assert.deepEqual(L.liveTitle(sale(1, { extra: 'Egg' })), { title: 'Dinner · Egg', tag: '' });
});

test('queued sales show their slot position and time until posted', () => {
  const fmt = () => '07:19';
  const q1 = sale(1, { posts: [], queue: { position: 2, total: 5, wait_pos: 1, next_at: 1000 } });
  const q2 = sale(2, { posts: [], queue: { position: 3, total: 5, wait_pos: 2, next_at: 1000 } });
  // The server drops queue once a post lands; a failed attempt keeps it.
  const posted = sale(3, { posts: [{ group: 'g1', state: 'posted' }] });
  const failed = sale(5, { posts: [{ group: 'g1', state: 'failed' }], queue: { position: 2, total: 5, wait_pos: 1, next_at: 1000 } });

  assert.equal(L.liveQueued(q1), true);
  assert.equal(L.liveQueued(posted), false);
  assert.equal(L.liveQueued(failed), true);
  assert.equal(L.liveQueued(sale(4)), false);
  assert.equal(L.liveQueueText(q1, fmt), 'Queued · #2 of 5 · posting by 07:19');
  assert.equal(L.liveQueueText(q2, fmt), 'Queued · #3 of 5 · next slot 07:19');
  assert.equal(L.liveSub([q1]), 'Queued #2 of 5');
  assert.equal(L.liveSub([q1, q2]), 'Queued for a group slot');
  assert.equal(L.liveSub([q1, posted]), 'Waiting for buyers');
});
