// Run with node --test internal/dashboard/format_test.cjs.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function dummyEl(tag = 'div', cls = '', text = '') {
  const node = {
    tag,
    className: cls,
    textContent: text ?? '',
    children: [],
    attrs: {},
    dataset: {},
    append(...xs) { this.children.push(...xs); },
    replaceChildren(...xs) { this.children = xs; },
    addEventListener() {},
    setAttribute(k, v) { this.attrs[k] = v; },
    classList: { toggle() {}, add() {}, remove() {} },
    style: { setProperty() {} },
  };
  return node;
}

const collectText = (n) => {
  if (n == null) return '';
  if (typeof n === 'string') return n;
  return [n.textContent || '', ...(n.children || []).map(collectText)].join('');
};

function loadSnippet(file, exportNames, extra = {}) {
  const src = fs.readFileSync(path.join(__dirname, 'static', file), 'utf8');
  const nodes = new Map();
  const $ = (id) => {
    if (!nodes.has(id)) nodes.set(id, dummyEl('div', '', ''));
    return nodes.get(id);
  };
  const ctx = vm.createContext({
    $,
    el: (tag, cls, text) => dummyEl(tag, cls || '', text ?? ''),
    svgEl: () => dummyEl('svg'),
    icon: () => '',
    dietMark: () => '',
    messColor: () => '#ffc53d',
    document: {
      getElementById: () => null,
      querySelector: () => null,
      querySelectorAll: () => [],
      createElementNS: (_ns, tag) => dummyEl(tag),
      addEventListener() {},
      visibilityState: 'hidden',
      body: dummyEl(),
    },
    window: {},
    localStorage: { getItem: () => null, setItem() {} },
    location: { hash: '', pathname: '/', search: '' },
    history: { replaceState() {} },
    addEventListener() {},
    setInterval() {},
    setTimeout() {},
    clearTimeout() {},
    signOut() {},
    hideTip() {},
    tip() {},
    tipFor: null,
    pix: () => '',
    sellSheet: () => ({}),
    keepScroll: (fn) => fn(),
    ResizeObserver: class { observe() {} },
    fetch: () => new Promise(() => {}),
    URLSearchParams,
    Intl,
    Date,
    Math,
    Number,
    String,
    Array,
    Object,
    Set,
    Map,
    ...extra,
  });
  const suffix = '\n' + exportNames.map((n) => `this.${n} = ${n};`).join(' ');
  vm.runInContext(src + suffix, ctx);
  ctx.$nodes = nodes;
  return ctx;
}

test('usage-live lvClock uses 24-hour HH:MM including midnight and lvDur omits zero minutes', () => {
  const ctx = loadSnippet('usage-live.js', ['lvClock', 'lvDur', 'lvCard', 'lvRender', 'LV'], {
    D: { tz: 'Asia/Kolkata', today: '2026-11-08' },
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : s),
    fmtShort: (d) => d,
  });
  const midnight = Math.floor(Date.parse('2026-11-08T00:00:00+05:30') / 1000);
  const afternoon = Math.floor(Date.parse('2026-11-08T14:30:00+05:30') / 1000);
  const morning = Math.floor(Date.parse('2026-11-08T06:05:00+05:30') / 1000);
  assert.equal(ctx.lvClock(midnight), '00:00');
  assert.equal(ctx.lvClock(afternoon), '14:30');
  assert.equal(ctx.lvClock(morning), '06:05');
  assert.equal(ctx.lvDur(3600), '1h');
  assert.equal(ctx.lvDur(3900), '1h 5m');
  assert.equal(ctx.lvDur(900), '15m');

  ctx.LV.data = { now: afternoon, meals: [], tasks: [] };
  ctx.LV.at = Date.now();
  const baseTask = {
    user: 'Asha', date: '2026-11-08', meal: 'lunch', mess: 'kadamba', diet: 'veg',
    groups: 2, failed: 0, reposts: 0, in_line: 0, paying: 0, linked: true, connected: true,
    created: afternoon - 600, first_post: afternoon - 600, ends: afternoon + 3600, st: ['', 'Waiting for buyers'],
  };
  const cheap = collectText(ctx.lvCard({ ...baseTask, min: 45, max: 65, market: 75 }, 0.5));
  assert.match(cheap, /ask ₹45–65\s*market ₹75 \(−₹10\)/);
  const pricey = collectText(ctx.lvCard({ ...baseTask, min: 1000, max: 1500, market: 1400 }, 0.5));
  assert.match(pricey, /ask ₹1,000–1,500\s*market ₹1,400 \(\+₹100\)/);
  const same = collectText(ctx.lvCard({ ...baseTask, min: 75, max: 75, market: 75 }, 0.5));
  assert.match(same, /ask ₹75\s*market ₹75 \(same\)/);
});

test('account when uses 24-hour HH:MM including midnight', () => {
  const ctx = loadSnippet('account.js', ['when'], {
    me: async () => ({ name: 'Asha', role: 'member' }),
    send: async () => ({}),
    toLogin() {},
  });
  assert.equal(ctx.when(''), 'never');
  const out = ctx.when('2026-11-08T09:30:00Z');
  assert.doesNotMatch(out, /\b[ap]m\b/i);
  assert.match(out, /\b\d{2}:\d{2}\b/);
  const mid = ctx.when('2026-11-08T00:00:00Z');
  assert.doesNotMatch(mid, /\b24:00\b/);
  assert.match(mid, /\b\d{2}:\d{2}\b/);
});

test('app dayWord handles historical, empty and invalid dates, and formats dur and rupees', () => {
  const ctx = loadSnippet('app.js', ['dayWord', 'dur', 'priceText'], {
    D: { tz: 'Asia/Kolkata' },
    DIETS: ['all', 'veg', 'nonveg', 'egg'],
    URLSearchParams,
    cap: (s) => s,
    rupees: (v) => '₹' + (Number.isInteger(v) ? v.toLocaleString('en-IN') : v.toFixed(2)),
    me: async () => ({ name: 'Asha' }),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
  });
  assert.equal(ctx.dayWord('2025-01-06'), 'Mon 6 Jan');
  assert.equal(ctx.dayWord(''), '');
  assert.equal(ctx.dayWord(null), '');
  assert.equal(ctx.dayWord('not-a-date'), 'not-a-date');
  assert.equal(ctx.dur(3600), '1h');
  assert.equal(ctx.dur(3900), '1h 5m');
  assert.equal(ctx.dur(600), '10m');
  assert.equal(ctx.priceText({ price: 1500 }), '₹1,500');
});

test('usage, insights and sales dur use compact m and omit zero trailing minutes', () => {
  for (const file of ['usage.js', 'insights.js', 'sales.js']) {
    const ctx = loadSnippet(file, ['dur'], {
      D: { tz: 'Asia/Kolkata' },
      cap: (s) => s,
      rupees: (v) => '₹' + (Number.isInteger(v) ? v.toLocaleString('en-IN') : v.toFixed(2)),
      load: async () => {},
    });
    assert.equal(ctx.dur(3600), '1h', file);
    assert.equal(ctx.dur(5400), '1h 30m', file);
    assert.equal(ctx.dur(900), '15m', file);
  }
});

test('usage renderUsers and renderPrice format signed deltas with rupee symbol and true minus', () => {
  const tips = [];
  const ctx = loadSnippet('usage.js', ['renderUsers', 'renderPrice'], {
    cap: (s) => s,
    rupees: (v) => '₹' + (Number.isInteger(v) ? v.toLocaleString('en-IN') : v.toFixed(2)),
    tip: (_el, fn) => tips.push(fn),
    load: async () => {},
  });
  const mkUser = (name, amount, ask) => ({
    name, role: 'member', status: 'active', disabled: false,
    mess_key: true, linked: true, connected: true, ever_task: true, ever_sold: true,
    last_active: 1700000000, created: 1690000000, fee: 0, bill: false,
    days: [{ date: '2026-11-02', sold: 1, handoff: 0, lapsed: 0, wasted: 0, missed: 0 }],
    tasks: [{ date: '2026-11-02' }],
    sales: [{ date: '2026-11-02', state: 'sold', amount, ask, paid_by: '', wait: 60 }],
  });
  vm.runInContext(`D = ${JSON.stringify({
    now: 1700000600, today: '2026-11-08', month: '2026-11-01', recent: '2026-10-12', tz: 'Asia/Kolkata',
    users: [mkUser('Asha', 80, 70), mkUser('Rohan', 60, 70), mkUser('Kabir', 70, 70)],
  })};`, ctx);
  ctx.$('price').clientWidth = 400;
  vm.runInContext('renderUsers(D.users); renderPrice(D.users);', ctx);
  const rows = ctx.$('users').children.slice(1).map((tr) => collectText(tr.children[5]));
  assert.deepEqual(rows, ['+₹10', '₹0', '−₹10']);
  const svgTexts = ctx.$('price').children[0].children
    .filter((n) => n.tag === 'text')
    .map((n) => n.textContent);
  assert.ok(svgTexts.includes('+₹10'));
  assert.ok(svgTexts.includes('−₹10'));
  assert.ok(svgTexts.includes('₹0'));
  const priceTips = tips.slice(-3).map((fn) => fn()[1][1].t);
  assert.deepEqual(priceTips, ['−₹10', '₹0', '+₹10']);
});
