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
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => {
        for (const c of n.children) {
          if (!c || typeof c !== 'object') continue;
          if (matches(c, sel)) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    }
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
    const m = /^\[data-setting="([^"]+)"\]$/.exec(sel);
    if (m) return n.dataset.setting === m[1];
    if (sel.startsWith('.')) return n.className.split(/\s+/).includes(sel.slice(1));
    return n.tag === sel;
  };
  const nodes = new Map();
  const $ = (id) => {
    if (!nodes.has(id)) nodes.set(id, new Element('div', ''));
    return nodes.get(id);
  };
  const calls = [];
  const toasts = [];
  let reloaded = 0;
  const ctx = vm.createContext({
    $,
    el: (tag, cls, text) => {
      const e = new Element(tag, cls || '');
      if (text != null) e.textContent = text;
      return e;
    },
    uiIcon: (name, cls) => {
      const e = new Element('svg', cls ? `ui-ic ${cls}` : 'ui-ic');
      e.dataset.icon = name;
      return e;
    },
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    rupees: (n) => '₹' + (Number.isInteger(n) ? n.toLocaleString('en-IN') : n.toFixed(2)),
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
    toast: (m) => { toasts.push(m); },
    reload: () => { reloaded++; },
  });
  return { sell, sheet: $('sheet'), calls, toasts, reloaded: () => reloaded };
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
  assert.equal(f.sheet.querySelector('[data-setting="ignore-unregistered"]'), null);
  assert.ok(f.sheet.querySelector('[data-setting="autopilot"]'));

  f.sell.open('2026-11-16', { ...base, friend: 'Ravi' });
  assert.equal(f.sheet.querySelector('[data-setting="ignore-unregistered"]'), null);
  assert.ok(f.sheet.querySelector('[data-setting="autopilot"]'));
});

test('scheduleView renders autopilot as a switch row and saves action autopilot', async () => {
  const f = makeSellFixture();
  const cell = {
    meal: 'lunch',
    mess: 'kadamba',
    diet: 'veg',
    start: 1794810000,
    end: 1794817200,
    state: 'scheduled',
    schedule: { id: 42, revision: 2, at: 1794809100, min: 45, max: 70, autopilot: false, ignore_unregistered: true },
  };
  f.sell.open('2026-11-16', cell);
  const tools = f.sheet.querySelector('.sell-tools');
  assert.ok(tools);
  assert.equal(tools.className.split(/\s+/).includes('pairs'), false);
  assert.equal(tools.children.length, 3);

  const switches = f.sheet.querySelector('.sell-switches');
  assert.ok(switches);
  const sw = switches.querySelector('[data-setting="autopilot"]');
  assert.ok(sw);
  assert.ok(sw.className.split(/\s+/).includes('sell-sw'));
  assert.equal(sw.attrs.role, 'switch');
  assert.equal(sw.attrs['aria-label'], 'Autopilot');
  assert.equal(sw.attrs['aria-describedby'], 'sell-sw-sub-autopilot');
  assert.equal(sw.attrs['aria-checked'], 'false');

  await sw.listeners.click();
  assert.equal(f.calls.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(f.calls[0].body)), {
    action: 'autopilot',
    id: 42,
    autopilot: true,
  });
  assert.equal(cell.schedule.autopilot, true);
  assert.equal(cell.schedule.revision, 3);
  assert.equal(f.reloaded(), 1);
  const swAfter = f.sheet.querySelector('[data-setting="autopilot"]');
  assert.equal(swAfter.attrs['aria-checked'], 'true');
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
  const switches = f.sheet.querySelector('.sell-switches');
  assert.ok(switches);
  assert.ok(switches.querySelector('[data-setting="autopilot"]'));
  const sw = switches.querySelector('[data-setting="ignore-unregistered"]');
  assert.ok(sw);
  assert.ok(sw.className.split(/\s+/).includes('sell-sw'));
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
  const swAfter = f.sheet.querySelector('[data-setting="ignore-unregistered"]');
  assert.equal(swAfter.attrs['aria-checked'], 'false');
});

test('priceText uses one rupee sign with an en dash and listWord omits zero minutes', () => {
  const f = makeSellFixture();
  assert.equal(f.sell.priceText({ min: 40, max: 80 }), '₹40–80');
  assert.equal(f.sell.priceText({ min: 1000, max: 1500 }), '₹1,000–1,500');
  assert.equal(f.sell.priceText({ min: 45, max: 45 }), '₹45');
  assert.equal(f.sell.priceText({ min: 40, max: 80.5 }), '₹40–80.50');
  const cell = {
    meal: 'lunch',
    mess: 'kadamba',
    diet: 'veg',
    start: 1794803600,
    end: 1794810800,
    state: 'scheduled',
    schedule: { id: 1, revision: 1, at: 1794802700, min: 40, max: 80 },
  };
  f.sell.open('2026-11-16', cell);
  const sub = f.sheet.querySelector('.sub');
  assert.match(sub.children[0].textContent, /\d{2}:\d{2}–\d{2}:\d{2}$/);
  assert.equal(sub.children[1].textContent, 'starts in 1h');
  assert.equal(f.sell.listWord('lunch'), '15m before lunch starts');
});

test('scheduleView uses play and clock line icons on primary tools', () => {
  const f = makeSellFixture();
  const base = {
    meal: 'dinner',
    mess: 'palash',
    diet: 'veg',
    start: 1794835200,
    end: 1794842400,
    state: 'scheduled',
    schedule: { id: 45, revision: 1, at: 1794834300, min: 45, max: 65, autopilot: true, ignore_unregistered: true },
  };
  const collectIcons = (root) => {
    const out = [];
    const walk = (n) => {
      if (!n || typeof n !== 'object') return;
      if (n.tag === 'svg' && n.dataset.icon) out.push(n.dataset.icon);
      for (const c of n.children || []) walk(c);
    };
    walk(root);
    return out;
  };

  f.sell.open('2026-11-16', base);
  assert.deepEqual(collectIcons(f.sheet), ['play']);

  f.sell.open('2026-11-16', { ...base, opens: 1794828000, opens_after: 'snacks' });
  assert.deepEqual(collectIcons(f.sheet), ['clock']);
});

test('sell sheet uses specific action labels across schedule, price and sold views', () => {
  const f = makeSellFixture();
  const all = (n) => [n, ...(n.children || []).flatMap((c) => (c && typeof c === 'object' ? all(c) : []))];
  const btnTexts = () => all(f.sheet).filter((n) => n.tag === 'button').map((n) => n.textContent || n.querySelector('span')?.textContent);

  const scheduled = {
    meal: 'dinner', mess: 'kadamba', diet: 'veg', start: 1794835200, end: 1794842400, state: 'scheduled',
    schedule: { id: 44, revision: 1, at: 1794834300, min: 45, max: 70, autopilot: false, ignore_unregistered: true },
  };
  f.sell.open('2026-11-16', scheduled);
  const drop = all(f.sheet).find((n) => n.tag === 'button' && n.querySelector('span')?.textContent === 'UNSCHEDULE');
  drop.listeners.click();
  assert.equal(drop.querySelector('span').textContent, 'SURE? UNSCHEDULE');

  f.sell.open('2026-11-16', scheduled, 'prices');
  assert.ok(btnTexts().includes('SAVE PRICES'));

  const live = { meal: 'lunch', mess: 'kadamba', diet: 'veg', start: 1794799000, end: 1794806200, state: 'open' };
  f.sell.open('2026-11-16', live);
  assert.ok(btnTexts().includes('START SELLING'));

  const running = {
    ...live, state: 'selling',
    task: { id: 99, min: 45, max: 70, buyers: [{ key: 'b1', name: 'Rohan', state: 'agreed', price: 60 }] },
  };
  f.sell.open('2026-11-16', running, 'sold');
  assert.ok(btnTexts().includes('MARK SOLD + SEND QR'));
  assert.ok(all(f.sheet).some((n) => typeof n.textContent === 'string' && n.textContent.startsWith('Only mark sold once the meal')));
});

test('SAVE PRICES on a running task updates silently without a toast', async () => {
  const f = makeSellFixture();
  const cell = {
    meal: 'lunch',
    mess: 'palash',
    diet: 'veg',
    start: 1794800000,
    end: 1794807200,
    state: 'selling',
    task: { id: 91, min: 45, max: 70, buyers: [] },
  };
  f.sell.open('2026-11-16', cell, 'prices');
  const save = f.sheet.find((n) => n.tag === 'button' && n.textContent === 'SAVE PRICES');
  assert.ok(save);
  save.listeners.click();
  await new Promise((r) => setImmediate(r));
  assert.equal(f.calls.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(f.calls[0].body)), { action: 'prices', id: 91, min: 45, max: 70 });
  assert.deepEqual(f.toasts, []);
  assert.equal(f.reloaded(), 1);
});

test('STOP SELLING still fires its out-of-sight toast', async () => {
  const f = makeSellFixture();
  const cell = {
    meal: 'lunch',
    mess: 'palash',
    diet: 'veg',
    start: 1794800000,
    end: 1794807200,
    state: 'selling',
    task: { id: 91, min: 45, max: 70, buyers: [] },
  };
  f.sell.open('2026-11-16', cell, 'menu');
  const stop = f.sheet.find((n) => n.tag === 'button' && n.children.some((c) => c.textContent === 'STOP SELLING'));
  assert.ok(stop);
  stop.listeners.click();
  stop.listeners.click();
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(f.toasts, ['Stopped. The offer posts are being deleted.']);
});

test('menuView omits empty tool hint for SOLD + SEND QR while keeping hints on other tools', () => {
  const f = makeSellFixture();
  const cell = {
    meal: 'lunch',
    mess: 'kadamba',
    diet: 'veg',
    start: 1794799400,
    end: 1794803600,
    state: 'selling',
    task: {
      id: 7,
      min: 45,
      max: 65,
      autopilot: false,
      buyers: [],
    },
  };
  f.sell.open('2026-11-16', cell, 'menu');
  const tools = f.sheet.querySelector('.sell-tools');
  assert.ok(tools);
  assert.equal(tools.children.length, 3);
  const [sold, edit, stop] = tools.children;
  assert.equal(sold.querySelector('span').textContent, 'SOLD + SEND QR');
  assert.equal(sold.querySelector('small'), null);
  assert.equal(edit.querySelector('span').textContent, 'EDIT PRICES');
  assert.equal(edit.querySelector('small').textContent, '₹45–65');
  assert.equal(stop.querySelector('span').textContent, 'STOP SELLING');
  assert.equal(stop.querySelector('small').textContent, 'Deletes the offer posts');
});
