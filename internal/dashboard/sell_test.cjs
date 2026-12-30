const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function makeSellFixture() {
  class Element {
    constructor(tag = 'div', cls = '') {
      this.tag = tag;
      this.className = cls;
      this.children = [];
      this.listeners = {};
      this.attrs = {};
      this.dataset = {};
      this.style = { setProperty() {} };
      this.classList = {
        add: (...names) => {
          const cur = new Set(this.className.split(/\s+/).filter(Boolean));
          for (const n of names) cur.add(n);
          this.className = [...cur].join(' ');
        },
        toggle: (n, on) => {
          const cur = new Set(this.className.split(/\s+/).filter(Boolean));
          if (on) cur.add(n); else cur.delete(n);
          this.className = [...cur].join(' ');
        },
      };
    }
    append(...items) { this.children.push(...items); }
    replaceChildren(...items) { this.children = items; }
    addEventListener(name, fn) { this.listeners[name] = fn; }
    setAttribute(k, v) { this.attrs[k] = v; }
    focus() {}
    querySelector(sel) { return this.find((n) => matches(n, sel)); }
    find(pred) {
      for (const c of this.children) {
        if (!c || typeof c !== 'object') continue;
        if (pred(c)) return c;
        const hit = c.find(pred);
        if (hit) return hit;
      }
      return null;
    }
  }
  const matches = (n, sel) => {
    if (sel === '[data-focus]') return !!n.dataset.focus;
    if (sel.startsWith('.')) return n.className.split(/\s+/).includes(sel.slice(1));
    return n.tag === sel;
  };
  const nodes = new Map();
  const $ = (id) => {
    if (!nodes.has(id)) nodes.set(id, new Element('div', ''));
    return nodes.get(id);
  };
  const calls = [];
  let reloaded = 0;
  const ctx = vm.createContext({
    $,
    el: (tag, cls, text) => {
      const e = new Element(tag, cls || '');
      if (text != null) e.textContent = text;
      return e;
    },
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    rupees: (n) => `₹${Math.round(n)}`,
    hideTip: () => {},
    messColor: () => '#ffc53d',
    Option: function Option(text, value) { return { text, value }; },
    priceRange: ({ lo, hi }) => ({ nodes: [], focus: new Element('input', ''), get: () => [lo, hi] }),
    send: async (method, url, body) => {
      calls.push({ method, url, body });
      return {};
    },
    Intl,
    Date,
    Math,
    Number,
    String,
    Array,
    Object,
    Set,
  });
  vm.runInContext(
    fs.readFileSync(path.join(__dirname, 'static/sell.js'), 'utf8') + '\nthis.sellSheet = sellSheet;',
    ctx,
  );
  const data = { tz: 'Asia/Kolkata', list_at: -900, sell_off: false, sales: [] };
  const sell = ctx.sellSheet({
    data: () => data,
    now: () => 1794800000,
    close: () => {},
    toast: () => {},
    reload: () => { reloaded++; },
  });
  return { sell, sheet: $('sheet'), calls, reloaded: () => reloaded };
}

test('scheduleView omits ignore-unregistered toggle for regular meals and friend meals', () => {
  const f = makeSellFixture();
  const base = {
    meal: 'lunch',
    mess: 'kadamba',
    diet: 'veg',
    start: 1794810000,
    end: 1794817200,
    state: 'scheduled',
    schedule: { id: 42, revision: 2, at: 1794809100, min: 45, max: 70, autopilot: false, ignore_unregistered: true },
  };
  f.sell.open('2026-11-16', base);
  assert.equal(f.sheet.querySelector('.sell-sw'), null);

  f.sell.open('2026-11-16', { ...base, friend: 'Ravi' });
  assert.equal(f.sheet.querySelector('.sell-sw'), null);
});

test('scheduleView shows ignore-unregistered toggle for scheduled extras and bumps revision', async () => {
  const f = makeSellFixture();
  const cell = {
    meal: 'dinner',
    slot: 'dinner#e1',
    extra: 'Egg',
    mess: 'kadamba',
    diet: 'nonveg',
    start: 1794835200,
    end: 1794842400,
    state: 'scheduled',
    schedule: { id: 44, revision: 1, at: 1794834300, min: 8, max: 12, autopilot: false, ignore_unregistered: true },
  };
  f.sell.open('2026-11-16', cell);
  const sw = f.sheet.querySelector('.sell-sw');
  assert.ok(sw);
  assert.equal(sw.attrs.role, 'switch');
  assert.equal(sw.attrs['aria-checked'], 'true');

  await sw.listeners.click();
  assert.equal(f.calls.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(f.calls[0].body)), {
    action: 'ignore-unregistered',
    id: 44,
    ignore_unregistered: false,
  });
  assert.equal(cell.schedule.ignore_unregistered, false);
  assert.equal(cell.schedule.revision, 2);
  assert.equal(f.reloaded(), 1);
  const swAfter = f.sheet.querySelector('.sell-sw');
  assert.equal(swAfter.attrs['aria-checked'], 'false');
});

test('sell sheet uses specific action button labels', () => {
  const f = makeSellFixture();
  const all = (n) => [n, ...(n.children || []).flatMap((c) => (c && typeof c === 'object' ? all(c) : []))];
  const texts = (n) => all(n).map((c) => c.textContent).filter(Boolean);

  // scheduleView unschedule confirmation
  const sched = {
    meal: 'lunch', mess: 'kadamba', diet: 'veg', start: 1794810000, end: 1794817200, state: 'scheduled',
    schedule: { id: 42, revision: 2, at: 1794809100, min: 45, max: 70, autopilot: false, ignore_unregistered: true },
  };
  f.sell.open('2026-11-16', sched);
  const drop = all(f.sheet).find((n) => n.tag === 'button' && texts(n).includes('UNSCHEDULE'));
  drop.listeners.click();
  assert.equal(drop.querySelector('span').textContent, 'SURE? UNSCHEDULE');

  // priceView for editing a schedule
  f.sell.open('2026-11-16', sched, 'prices');
  assert.ok(texts(f.sheet).includes('SAVE PRICES'));

  // priceView for starting a sale immediately (already serving)
  f.sell.open('2026-11-16', { meal: 'lunch', mess: 'kadamba', diet: 'veg', start: 1794799000, end: 1794807200, state: 'open' });
  assert.ok(texts(f.sheet).includes('START SELLING'));

  // soldView submit label and note
  f.sell.open('2026-11-16', {
    meal: 'lunch', mess: 'kadamba', diet: 'veg', start: 1794799000, end: 1794807200, state: 'selling',
    task: { id: 7, min: 45, max: 65, buyers: [{ key: 'b1', name: 'Rohan', state: 'agreed', price: 55 }] },
  }, 'sold');
  assert.ok(texts(f.sheet).includes('MARK SOLD + SEND QR'));
  assert.ok(texts(f.sheet).some((t) => t.startsWith('Only mark sold once the meal is sold and paid for.')));
});
