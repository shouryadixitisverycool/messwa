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
const texts = (n) => [n.textContent, ...n.children.flatMap(texts)].filter(Boolean);

test('a payment draws as a card with its amount and note', () => {
  const card = payCtx.payCard({ text: 'Paid INR 1200.00\nNote: table 3\nby the door', from_me: false, at: 1 });
  assert.deepEqual(texts(card), ['₹1,200', 'table 3\nby the door', '₹', 'Sent to you', 'WhatsApp Pay', '19:44']);
  assert.equal(payCtx.payCard({ text: 'Paid INR 65.50', at: 1 }).children[0].children[0].textContent, '₹65.50');
});

test('a payment with no readable amount stays plain text', () => {
  assert.equal(payCtx.payCard({ text: 'Amount unavailable.\nNote: lunch', at: 1 }), null);
});

test('saleActionForm uses specific verb-object submit labels instead of CONFIRM', () => {
  const mkNode = (tag, cls = '', text) => ({
    tag, className: cls, textContent: text ?? '', children: [], attrs: {},
    classList: { add(c) { this.className = `${this.className} ${c}`.trim(); } },
    append(...c) { this.children.push(...c); },
    replaceChildren(...c) { this.children = c; },
    setAttribute(k, v) { this.attrs[k] = v; },
    addEventListener() {},
    querySelectorAll() { return []; },
  });
  const sheet = mkNode('div', 'sheet');
  const modal = { hidden: true };
  const formCtx = vm.createContext({
    setInterval() {},
    el: mkNode,
    hideTip() {},
    closeModal() {},
    sheet,
    modal,
    Option: function Option(text, value) { return { text, value }; },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.saleActionForm = saleActionForm;', formCtx);
  const all = (n) => [n, ...(n.children || []).flatMap((c) => (c && typeof c === 'object' ? all(c) : []))];
  const v = { id: 1, meal: 'lunch', base_meal: 'lunch', state: 'active', buyers: [{ key: 'b1', name: 'Rohan', agreed: 55, events: [] }] };
  const b = v.buyers[0];

  const submitLabel = (action) => {
    formCtx.saleActionForm(v, action, b);
    const btn = all(sheet).find((n) => n.tag === 'button' && n.type === 'submit');
    return btn.children.find((c) => c.tag === 'span').textContent;
  };
  assert.equal(submitLabel('sold'), 'MARK SOLD + SEND QR');
  assert.equal(submitLabel('mute'), 'MUTE BUYER');
  assert.equal(submitLabel('unmute'), 'UNMUTE BUYER');
  assert.equal(submitLabel('add'), 'ADD BUYER');
  assert.equal(submitLabel('stop'), 'STOP SELLING');

  formCtx.saleActionForm(v, 'sold', b);
  const note = all(sheet).find((n) => n.tag === 'p' && n.className === 'sb-note' && n.textContent.includes('mark sold'));
  assert.ok(note && note.textContent.startsWith('Only mark sold after you sold the meal.'));
});
