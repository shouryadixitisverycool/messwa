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

test('rup uses Indian integer grouping and attachment fallback uses MB', () => {
  const rCtx = vm.createContext({ setInterval() {}, el: node, hm: () => '19:44' });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.rup = rup; this.chatBubble = chatBubble;', rCtx);
  assert.equal(rCtx.rup(1200), '₹1,200');
  assert.equal(rCtx.rup(100000), '₹1,00,000');
  assert.equal(rCtx.rup(65.5), '₹65.50');
  const row = rCtx.chatBubble({ id: '1', kind: 'image', from_me: false, at: 1, media: false }, { name: 'Rohan' }, 'api/chat?x=1');
  assert.ok(texts(row).some((t) => t.includes('over 10 MB')));
  assert.ok(!texts(row).some((t) => t.includes('MiB')));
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

test('saleActionForm uses specific verb + object submit labels', () => {
  const mk = (tag, cls, text) => ({
    tag, cls, textContent: text ?? '', children: [], attrs: {},
    classList: { add() {} },
    append(...c) { this.children.push(...c); },
    replaceChildren(...c) { this.children = c; },
    setAttribute(k, v) { this.attrs[k] = v; },
    addEventListener() {},
    querySelectorAll() { return []; },
  });
  const sheet = mk('div', 'sheet');
  const modal = { hidden: true };
  const formCtx = vm.createContext({
    setInterval() {},
    el: mk,
    sheet,
    modal,
    hideTip() {},
    closeModal() {},
    Option: function Option(text, value) { return { text, value }; },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.saleActionForm = saleActionForm;', formCtx);
  const all = (n) => [n, ...(n.children || []).flatMap((c) => (c && typeof c === 'object' ? all(c) : []))];
  const submitLabel = (action) => {
    const b = { key: 'b1', name: 'Rohan', phone: '+91 98765 00001', agreed: 60 };
    formCtx.saleActionForm({ id: 1, meal: 'lunch', base_meal: 'lunch', buyers: [b] }, action, b);
    const btn = all(sheet).find((n) => n.tag === 'button' && n.type === 'submit');
    return btn.children[1].textContent;
  };
  assert.equal(submitLabel('sold'), 'MARK SOLD + SEND QR');
  assert.ok(all(sheet).some((n) => typeof n.textContent === 'string' && n.textContent.startsWith('Only mark sold after you sold the meal.')));
  assert.equal(submitLabel('mute'), 'MUTE BUYER');
  assert.equal(submitLabel('unmute'), 'UNMUTE BUYER');
  assert.equal(submitLabel('add'), 'ADD BUYER');
  assert.equal(submitLabel('stop'), 'STOP SELLING');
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

// ---------- saleActionForm button order and emphasis ----------

test('saleActionForm places CANCEL on the left and primary/destructive submit on the right', () => {
  const mk = (tag, cls = '', text = '') => {
    const classes = new Set(cls.split(/\s+/).filter(Boolean));
    return {
      tag,
      textContent: text ?? '',
      children: [],
      attrs: {},
      classList: {
        add(...xs) { for (const x of xs) classes.add(x); },
        contains(x) { return classes.has(x); },
      },
      append(...c) { this.children.push(...c); },
      replaceChildren(...c) { this.children = [...c]; },
      querySelectorAll() { return []; },
      setAttribute(k, v) { this.attrs[k] = v; },
      addEventListener() {},
    };
  };
  const sheet = mk('div', 'sheet');
  const modal = { hidden: true };
  const formCtx = vm.createContext({
    setInterval() {},
    el: mk,
    hideTip() {},
    closeModal() {},
    sheet,
    modal,
    Option: function Option(text, value) { return { text, value }; },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/sale.js'), 'utf8') + '\nthis.saleActionForm = saleActionForm;', formCtx);

  const v = { id: 1, meal: 'dinner', base_meal: 'dinner', state: 'active', buyers: [buyer('b1', 'offered', 10, { name: 'Asha', agreed: 55 })] };

  formCtx.saleActionForm(v, 'sold', v.buyers[0]);
  const soldForm = sheet.children.find((c) => c.tag === 'form');
  const soldActs = soldForm.children.find((c) => c.classList.contains('sb-acts')).children;
  assert.equal(soldActs.length, 2);
  assert.deepEqual(texts(soldActs[0]), ['CANCEL']);
  assert.equal(soldActs[0].type, 'button');
  assert.ok(!soldActs[0].classList.contains('primary'));
  assert.deepEqual(texts(soldActs[1]), ['✓', 'MARK SOLD + SEND QR']);
  assert.equal(soldActs[1].type, 'submit');
  assert.ok(soldActs[1].classList.contains('primary'));

  formCtx.saleActionForm(v, 'stop');
  const stopForm = sheet.children.find((c) => c.tag === 'form');
  const stopActs = stopForm.children.find((c) => c.classList.contains('sb-acts')).children;
  assert.equal(stopActs.length, 2);
  assert.deepEqual(texts(stopActs[0]), ['CANCEL']);
  assert.equal(stopActs[0].type, 'button');
  assert.deepEqual(texts(stopActs[1]), ['✕', 'STOP SELLING']);
  assert.equal(stopActs[1].type, 'submit');
  assert.ok(stopActs[1].classList.contains('red'));
  assert.ok(!stopActs[1].classList.contains('primary'));

  for (const act of ['add', 'mute', 'unmute']) {
    formCtx.saleActionForm(v, act, act === 'add' ? null : v.buyers[0]);
    const f = sheet.children.find((c) => c.tag === 'form');
    const btns = f.children.find((c) => c.classList.contains('sb-acts')).children;
    assert.deepEqual(texts(btns[0]), ['CANCEL']);
    assert.equal(btns[1].type, 'submit');
    assert.ok(btns[1].classList.contains('primary'), `${act} submit button should be primary`);
  }
});
