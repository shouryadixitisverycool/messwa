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

function makeActionFixture() {
  class Elem {
    constructor(tag = 'div', cls = '', text = '') {
      this.tag = tag;
      this.className = cls;
      this.textContent = text;
      this.children = [];
      this.listeners = {};
      this.attrs = {};
      this._value = '';
      this.classList = { add() {}, remove() {}, toggle() {} };
    }
    get value() { return this._value; }
    set value(v) { this._value = v == null ? '' : String(v); }
    append(...c) { this.children.push(...c); }
    replaceChildren(...c) { this.children = c; }
    setAttribute(k, v) { this.attrs[k] = v; }
    addEventListener(name, fn) { this.listeners[name] = fn; }
    querySelectorAll() { return []; }
  }
  const sheet = new Elem('div', 'sheet');
  const modal = { hidden: true };
  const toasts = [];
  const sent = [];
  const ctx = vm.createContext({
    setInterval() {},
    sheet,
    modal,
    hideTip() {},
    closeModal() { modal.hidden = true; },
    toast: (m) => { toasts.push(m); },
    send: async (_m, _u, body) => { sent.push(body); return {}; },
    load: async () => {},
    el: (tag, cls, text) => new Elem(tag, cls || '', text ?? ''),
    Option: function Option(text, value) { this.text = text; this.value = value; },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.saleActionForm = saleActionForm;', ctx);
  return { saleActionForm: ctx.saleActionForm, sheet, toasts, sent };
}

test('saleActionForm drops the generic toast for mute, unmute and add, but keeps stop and sold', async () => {
  const v = { id: 7, meal: 'lunch', base_meal: 'lunch', state: 'active', buyers: [{ key: 'b1', name: 'Aarav', agreed: 60 }] };
  const b = v.buyers[0];

  for (const action of ['mute', 'unmute', 'add']) {
    const f = makeActionFixture();
    f.saleActionForm(v, action, action === 'add' ? null : b);
    const form = f.sheet.children.find((c) => c.tag === 'form');
    if (action === 'add') {
      const inp = form.children.flatMap((c) => c.children).find((c) => c.name === 'buyer');
      inp.value = '+910000000001';
    }
    await form.listeners.submit({ preventDefault() {} });
    assert.deepEqual(f.toasts, [], `${action} should not toast`);
  }

  {
    const f = makeActionFixture();
    f.saleActionForm(v, 'stop');
    const form = f.sheet.children.find((c) => c.tag === 'form');
    await form.listeners.submit({ preventDefault() {} });
    assert.deepEqual(f.toasts, ['Stopped. The offer posts are being deleted.']);
  }

  {
    const f = makeActionFixture();
    f.saleActionForm(v, 'sold', b);
    const form = f.sheet.children.find((c) => c.tag === 'form');
    await form.listeners.submit({ preventDefault() {} });
    assert.deepEqual(f.toasts, ['Sold. The QR is on its way.']);
  }
});
