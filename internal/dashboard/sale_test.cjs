const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// sale.js is a browser script, so it runs in a bare context here.
const ctx = vm.createContext({ setInterval() {} });
vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.mainBuyer = mainBuyer; this.mealLabel = mealLabel;', ctx);
const { mainBuyer, mealLabel } = ctx;

const buyer = (key, state, at, extra = {}) => ({ key, state, joined: at, events: [], ...extra });
const sale = (buyers, extra = {}) => ({ state: 'active', buyers, ...extra });

test('a buyer who needs you comes first', () => {
  const v = sale([buyer('a', 'offered', 50), buyer('b', 'parked', 10), buyer('c', 'negotiating', 90)]);
  assert.equal(mainBuyer(v).key, 'b');
});

test('then the buyer paying or who bought', () => {
  assert.equal(mainBuyer(sale([buyer('a', 'negotiating', 90), buyer('b', 'offered', 10)])).key, 'b');
  assert.equal(mainBuyer(sale([buyer('a', 'passed', 90), buyer('b', 'bought', 10, { asked: 60 })], { state: 'sold' })).key, 'b');
});

test('otherwise whoever did something last', () => {
  const v = sale([
    buyer('a', 'negotiating', 10, { events: [{ kind: 'read', at: 200 }] }),
    buyer('b', 'queued', 100),
  ]);
  assert.equal(mainBuyer(v).key, 'a');
});

test('a refund due beats a buyer who bought, even when muted, after the sale ends', () => {
  const v = sale([buyer('a', 'bought', 90, { asked: 60 }), buyer('b', 'passed', 10, { refund: 60, muted: true })], { state: 'sold' });
  assert.equal(mainBuyer(v).key, 'b');
});

test('a handed-off buyer needs you only while the sale runs', () => {
  const bs = [buyer('a', 'bought', 10, { asked: 60 }), buyer('b', 'handed_off', 90)];
  assert.equal(mainBuyer(sale(bs)).key, 'b');
  assert.equal(mainBuyer(sale(bs, { state: 'sold' })).key, 'a');
});

test('no buyers, no pick', () => {
  assert.equal(mainBuyer(sale([])), null);
});

// ---------- extras sold apart from their meal ----------

test('labels name the extra after its meal', () => {
  assert.equal(mealLabel({ meal: 'dinner#e1', base_meal: 'dinner', extra: 'Egg' }), 'dinner · Egg');
  assert.equal(mealLabel({ meal: 'dinner', base_meal: 'dinner' }), 'dinner');
  assert.equal(mealLabel({ meal: 'dinner#f1', base_meal: 'dinner', for_friend: true, friend: 'Ravi' }), 'dinner · for Ravi');
});

// payCard parses the text Go stores for a WhatsApp Pay message, so this
// pins that format. el and hm come from other scripts; stub just enough.
const node = (tag, cls, text) => ({
  tag, cls, textContent: text ?? '', children: [], attrs: {},
  append(...c) { this.children.push(...c); },
  setAttribute(k, v) { this.attrs[k] = v; },
  get firstChild() { return this.children[0]; },
});
const payCtx = vm.createContext({ setInterval() {}, el: node, hm: () => '19:44' });
vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.payCard = payCard;', payCtx);
const texts = (n) => (typeof n === 'string' ? [n] : [n.textContent, ...n.children.flatMap(texts)].filter(Boolean));

test('a payment draws as a card with its amount and note', () => {
  const card = payCtx.payCard({ text: 'Paid INR 1200.00\nNote: table 3\nby the door', from_me: false, at: 1 });
  assert.deepEqual(texts(card), ['₹1,200', 'table 3\nby the door', '₹', 'Sent to you', 'WhatsApp Pay', '19:44']);
  assert.equal(payCtx.payCard({ text: 'Paid INR 65.50', at: 1 }).children[0].children[0].textContent, '₹65.50');
});

test('a payment with no readable amount stays plain text', () => {
  assert.equal(payCtx.payCard({ text: 'Amount unavailable.\nNote: lunch', at: 1 }), null);
});

test('uiIcon builds consistent line SVG markup with aria-hidden and SVG namespace', () => {
  const src = fs.readFileSync(path.join(__dirname, 'static/common.js'), 'utf8');
  const slice = src.slice(src.indexOf('// UIICON-START'), src.indexOf('// UIICON-END'));
  const iconCtx = vm.createContext({ svgEl: (markup) => markup });
  vm.runInContext(slice + '\nthis.UI_ICONS = UI_ICONS; this.lineSvg = lineSvg; this.uiIcon = uiIcon;', iconCtx);
  const names = Object.keys(iconCtx.UI_ICONS);
  assert.ok(names.length >= 14);
  assert.ok(names.includes('play'));
  for (const name of names) {
    const svg = iconCtx.uiIcon(name);
    assert.match(svg, /^<svg xmlns="http:\/\/www\.w3\.org\/2000\/svg" class="ui-ic" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1\.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">.+<\/svg>$/);
  }
  assert.match(iconCtx.uiIcon('clock', 'extra'), /class="ui-ic extra"/);
  assert.match(iconCtx.lineSvg('<path d="M0 0"/>', 'shell-ic'), /class="shell-ic"/);
  assert.throws(() => iconCtx.uiIcon('does-not-exist'), /unknown uiIcon/);
  assert.throws(() => iconCtx.uiIcon('toString'), /unknown uiIcon/);
});

test('sale buyer status, haggle rounds, and payment pips use line SVG icons', () => {
  const icons = [];
  const saleCtx = vm.createContext({
    setInterval() {},
    el: node,
    hm: () => '19:44',
    uiIcon: (name) => {
      icons.push(name);
      return node('svg', 'ui-ic', '');
    },
  });
  vm.runInContext(
    fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8')
      + '\nthis.look = look; this.stateWord = stateWord; this.buyerStatus = buyerStatus; this.haggleRounds = haggleRounds; this.payPips = payPips;',
    saleCtx,
  );
  const b = buyer('k1', 'parked', 100, {
    note: 'Buyer says they paid already',
    events: [
      { kind: 'read', text: 'offer', n: 40, at: 101 },
      { kind: 'bot_said', text: 'lowest', n: 50, at: 102 },
      { kind: 'prompt', at: 103 },
    ],
  });
  const v = sale([b], { negotiates: true, ticked: true });
  const l = saleCtx.look(b, v);
  assert.equal(l.cls, 'need');
  assert.equal(l.chip, undefined);
  assert.equal(l.badge, undefined);
  assert.equal(saleCtx.stateWord(b, l), 'says paid');
  const status = saleCtx.buyerStatus(b, v, l);
  assert.ok(texts(status).some((t) => t.includes('SAYS PAID')));
  assert.ok(saleCtx.haggleRounds(b, v));
  assert.ok(saleCtx.payPips(b, v));
  assert.deepEqual(icons, ['banknote', 'lock', 'lock', 'eye', 'check-circle']);
});
