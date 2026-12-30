// Run with node --test internal/dashboard/format_test.cjs.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function dummyEl() {
  return {
    append() {},
    replaceChildren() {},
    addEventListener() {},
    setAttribute() {},
    classList: { toggle() {}, add() {}, remove() {} },
    style: { setProperty() {} },
  };
}

function loadSnippet(file, exportNames, extra = {}) {
  const src = fs.readFileSync(path.join(__dirname, 'static', file), 'utf8');
  const ctx = vm.createContext({
    $: () => dummyEl(),
    el: () => dummyEl(),
    svgEl: () => dummyEl(),
    icon: () => '',
    document: {
      getElementById: () => null,
      querySelector: () => null,
      querySelectorAll: () => [],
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
  return ctx;
}

test('usage-live lvClock uses 24-hour HH:MM and lvDur omits zero minutes', () => {
  const ctx = loadSnippet('usage-live.js', ['lvClock', 'lvDur'], {
    D: { tz: 'Asia/Kolkata' },
    keepScroll: (fn) => fn(),
  });
  const afternoon = Math.floor(Date.parse('2026-11-08T14:30:00+05:30') / 1000);
  const morning = Math.floor(Date.parse('2026-11-08T06:05:00+05:30') / 1000);
  assert.equal(ctx.lvClock(afternoon), '14:30');
  assert.equal(ctx.lvClock(morning), '06:05');
  assert.equal(ctx.lvDur(3600), '1h');
  assert.equal(ctx.lvDur(3900), '1h 5m');
  assert.equal(ctx.lvDur(900), '15m');
});

test('account when uses 24-hour HH:MM', () => {
  const ctx = loadSnippet('account.js', ['when'], {
    me: async () => ({ name: 'Asha', role: 'member' }),
    send: async () => ({}),
    toLogin() {},
  });
  assert.equal(ctx.when(''), 'never');
  const out = ctx.when('2026-11-08T09:30:00Z');
  assert.doesNotMatch(out, /\b[ap]m\b/i);
  assert.match(out, /\b\d{2}:\d{2}\b/);
});

test('app dayWord formats older dates cleanly and dur omits zero minutes and leading zeros', () => {
  const ctx = loadSnippet('app.js', ['dayWord', 'dur'], {
    D: { tz: 'Asia/Kolkata' },
    cap: (s) => s,
    rupees: (v) => `₹${v}`,
    me: async () => ({ name: 'Asha' }),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
  });
  assert.equal(ctx.dayWord('2026-12-28'), 'Mon 28 Dec');
  assert.equal(ctx.dur(3600), '1h');
  assert.equal(ctx.dur(3900), '1h 5m');
  assert.equal(ctx.dur(600), '10m');
});

test('usage, insights and sales dur omit zero trailing minutes', () => {
  for (const file of ['usage.js', 'insights.js', 'sales.js']) {
    const ctx = loadSnippet(file, ['dur'], {
      D: { tz: 'Asia/Kolkata' },
      cap: (s) => s,
      rupees: (v) => `₹${v}`,
      load: async () => {},
      sellSheet: () => ({}),
    });
    assert.equal(ctx.dur(3600), '1h', file);
    assert.equal(ctx.dur(5400), '1h 30m', file);
    assert.equal(ctx.dur(900), '15 min', file);
  }
});
