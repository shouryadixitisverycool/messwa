// Run with node --test internal/dashboard/url_state_test.cjs.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');

function readStatic(name) {
  return fs.readFileSync(path.join(__dirname, 'static', name), 'utf8');
}

function makeBrowser(initialUrl = '/buy.html', storageInit = {}) {
  const listeners = new Map();
  const store = new Map(Object.entries(storageInit));
  const calls = [];
  const u0 = new URL(initialUrl, 'https://messwa.test');
  const location = {
    pathname: u0.pathname,
    search: u0.search,
    hash: u0.hash,
    href: u0.pathname + u0.search + u0.hash,
  };
  function applyUrl(url) {
    const u = new URL(url, 'https://messwa.test' + location.pathname);
    location.pathname = u.pathname;
    location.search = u.search;
    location.hash = u.hash;
    location.href = u.pathname + u.search + u.hash;
  }
  const history = {
    pushState(_s, _t, url) {
      calls.push({ op: 'push', url });
      applyUrl(url);
    },
    replaceState(_s, _t, url) {
      calls.push({ op: 'replace', url });
      applyUrl(url);
    },
  };
  const localStorage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
    removeItem: (k) => { store.delete(k); },
  };
  const addEventListener = (type, fn) => {
    if (!listeners.has(type)) listeners.set(type, []);
    listeners.get(type).push(fn);
  };
  function popTo(url) {
    applyUrl(url);
    for (const fn of listeners.get('popstate') || []) fn({ type: 'popstate' });
  }
  return { location, history, localStorage, addEventListener, listeners, calls, store, popTo };
}

class FakeElement {
  constructor(tag = 'div', cls = '') {
    this.tag = tag;
    this.tagName = tag.toUpperCase();
    this.className = cls;
    this.children = [];
    this.attrs = {};
    this.dataset = {};
    this.listeners = {};
    this.hidden = false;
    this.disabled = false;
    this.textContent = '';
    this.value = '';
    this.clientWidth = 900;
    this.scrollLeft = 0;
    this.offsetLeft = 0;
    this.offsetHeight = 120;
    this.isConnected = true;
    this.style = { setProperty() {} };
    this.classList = {
      _set: new Set(cls ? cls.split(/\s+/).filter(Boolean) : []),
      add(...xs) { for (const x of xs) this._set.add(x); },
      remove(...xs) { for (const x of xs) this._set.delete(x); },
      toggle(x, force) { if (force === undefined) { if (this._set.has(x)) this._set.delete(x); else this._set.add(x); } else if (force) this._set.add(x); else this._set.delete(x); },
      contains(x) { return this._set.has(x); },
    };
  }
  append(...xs) {
    for (const x of xs) {
      if (x && typeof x === 'object') x.parentNode = this;
      this.children.push(x);
    }
  }
  prepend(...xs) {
    for (const x of xs.reverse()) {
      if (x && typeof x === 'object') x.parentNode = this;
      this.children.unshift(x);
    }
  }
  replaceChildren(...xs) {
    this.children = [];
    this.append(...xs);
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  removeAttribute(k) { delete this.attrs[k]; }
  addEventListener(type, fn) {
    if (!this.listeners[type]) this.listeners[type] = [];
    this.listeners[type].push(fn);
  }
  click() {
    if (this.onclick) this.onclick();
    for (const fn of this.listeners.click || []) fn({ target: this, preventDefault() {} });
  }
  focus() {}
  remove() {}
  scrollIntoView() {}
  scrollTo() {}
  closest() { return this; }
  querySelector() { return new FakeElement(); }
  querySelectorAll() { return []; }
  get firstChild() { return this.children[0] || null; }
  get childNodes() { return this.children; }
}

function makeDom(existingIds = null) {
  const nodes = new Map();
  const $ = (id) => {
    if (existingIds && !existingIds.has(id)) return null;
    if (!nodes.has(id)) {
      const e = new FakeElement('div');
      e.id = id;
      nodes.set(id, e);
    }
    return nodes.get(id);
  };
  const el = (tag, cls, text) => {
    const e = new FakeElement(tag, cls);
    if (text != null) e.textContent = String(text);
    return e;
  };
  const document = {
    visibilityState: 'visible',
    activeElement: null,
    documentElement: { clientWidth: 1200, style: { setProperty() {} } },
    body: { classList: { contains: () => false }, contains: () => true, append() {} },
    getElementById: $,
    createElement: (tag) => new FakeElement(tag),
    createElementNS: (_ns, tag) => new FakeElement(tag),
    createTextNode: (t) => String(t),
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener() {},
  };
  return { $, el, document, nodes };
}

// ---------- Buy (app.js) ----------

function makeBuyFixture({ url = '/buy.html', storage = {}, board = true, stateData, fetchImpl } = {}) {
  const b = makeBrowser(url, storage);
  const existing = board ? null : new Set(['modal', 'sheet', 'toast', 'nudge', 'live', 'liveText', 'track', 'tip']);
  const dom = makeDom(existing);
  dom.$('modal').hidden = true;
  const defaultState = {
    now: 1794816000,
    tz: 'Asia/Kolkata',
    messes: [
      { name: 'kadamba', veg_only: false },
      { name: 'yuktahar', veg_only: true },
      { name: 'palash', veg_only: true },
      { name: 'bakul', veg_only: false },
    ],
    meals: ['breakfast', 'lunch', 'snacks', 'dinner'],
    today: [{ meal: 'lunch', start: 1794812400, end: 1794823200 }],
    listings: [],
    market: { posts: [], sales: [] },
    sales: [],
    mine: [],
  };
  const payload = stateData || defaultState;
  const ctx = vm.createContext({
    ...b,
    URLSearchParams,
    Intl,
    Date,
    Math,
    Set,
    Map,
    JSON,
    Number,
    String,
    Array,
    Object,
    Promise,
    parseInt,
    parseFloat,
    setTimeout: () => 0,
    clearTimeout() {},
    setInterval: () => 0,
    clearInterval() {},
    requestAnimationFrame: () => 0,
    getComputedStyle: () => ({ paddingLeft: '0', paddingRight: '0' }),
    matchMedia: () => ({ matches: false }),
    window: { innerWidth: 1200 },
    innerWidth: 1200,
    sessionStorage: { getItem: () => null, setItem() {} },
    document: dom.document,
    $: dom.$,
    el: dom.el,
    svgEl: () => new FakeElement('svg'),
    uiIcon: () => new FakeElement('svg'),
    icon: () => '',
    extraIcon: () => '',
    dietMark: () => '',
    mealsAllIcon: () => '',
    beeperIcon: '',
    waIcon: '',
    ART: { breakfast: 1, lunch: 1, snacks: 1, dinner: 1 },
    MESS: { kadamba: { color: '#f7c548' }, yuktahar: { color: '#36c9b0' }, palash: { color: '#ff6a45' }, bakul: { color: '#b89cff' }, all: { color: '#e8ecf3' } },
    MEALS: ['breakfast', 'lunch', 'snacks', 'dinner'],
    DIETS: ['all', 'veg', 'nonveg', 'egg'],
    DIET_LABEL: { all: 'All', veg: 'Veg', nonveg: 'Non-veg', egg: 'Egg', extra: 'Extra' },
    DIET_COLOR: { veg: 'ca', nonveg: 'cc', egg: 'c6', extra: 'c6' },
    messColor: () => '#f7c548',
    messIcon: () => '',
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    rupees: (v) => `₹${v}`,
    keepScroll: (fn) => fn(),
    tip() {},
    showTip() {},
    hideTip() {},
    fillTip() {},
    placeTip() {},
    tipFor: null,
    tipFn: null,
    tipEl: { hidden: true },
    lastMouse: { x: 0, y: 0 },
    renderSales() {},
    saleClosed() {},
    ledgerCell: () => null,
    sellSheet: () => ({ open() {}, isSold: () => false, friendCell: (f) => f }),
    toLogin() {},
    fetch: fetchImpl
      ? (u) => fetchImpl(u, payload)
      : async (u) => {
        if (u === 'api/state') return { status: 200, ok: true, json: async () => payload };
        return { status: 200, ok: false, json: async () => ({}) };
      },
  });
  vm.runInContext(readStatic('app.js'), ctx);
  return {
    ...b,
    dom,
    ctx,
    run: (code) => vm.runInContext(code, ctx),
    flush: () => new Promise((r) => setImmediate(r)),
  };
}

test('buy.html shared links override localStorage, preserve via, and omit defaults', async () => {
  const f = makeBuyFixture({
    url: '/buy.html?tab=bakul&mode=buy&sort=price&dir=desc&diet=nonveg&meal=dinner&sold=1&win=60&page=2&via=whatsapp#top',
    storage: { mah: JSON.stringify({ tab: 'palash', mode: 'sell', diet: 'veg', via: 'beeper' }) },
    stateData: {
      now: 1794816000, tz: 'Asia/Kolkata',
      messes: [{ name: 'kadamba', veg_only: false }, { name: 'bakul', veg_only: false }],
      meals: ['breakfast', 'lunch', 'snacks', 'dinner'],
      today: [],
      listings: Array.from({ length: 80 }, (_, i) => ({
        id: i + 1, kind: 'buy', mess: 'bakul', meal: 'dinner', diet: 'nonveg', status: 'available',
        price: 40 + i, last_seen_at: 1794815000 + i, first_seen_at: 1794815000, meal_date: '2026-11-16',
        meal_ends_at: 1794823200, text: 'want', seller: { name: 'A' }, groups: ['g'],
      })),
      market: { posts: [], sales: [] }, sales: [], mine: [],
    },
  });
  await f.flush();
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(S)')), {
    tab: 'bakul', mode: 'buy', sort: 'price', recentDir: 'desc', priceDir: 'desc',
    diet: 'nonveg', meal: 'dinner', sold: true, win: 60, page: 1, via: 'beeper',
  });
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);
  // via is never written into the URL (unknown params outside BUY_URL_KEYS are not touched unless ours)
  assert.equal(f.run('buyUrlNext("")'), '?tab=bakul&mode=buy&sort=price&dir=desc&diet=nonveg&meal=dinner&sold=1&win=60&page=2');

  // A shared link with only ?diet=veg resets other board params to defaults rather than leaking localStorage.
  const f2 = makeBuyFixture({
    url: '/buy.html?diet=veg',
    storage: { mah: JSON.stringify({ tab: 'palash', mode: 'buy', sort: 'price', sold: true, win: 120, via: 'beeper' }) },
  });
  await f2.flush();
  assert.deepEqual(JSON.parse(f2.run('JSON.stringify(S)')), {
    tab: 'kadamba', mode: 'sell', sort: 'recent', recentDir: 'desc', priceDir: 'asc',
    diet: 'veg', meal: 'all', sold: false, win: 30, page: 0, via: 'beeper',
  });
});

test('bare buy.html syncs saved localStorage prefs via replaceState and preserves them across Back', async () => {
  // Default localStorage keeps a clean bare URL with no history calls.
  const def = makeBuyFixture({ url: '/buy.html' });
  await def.flush();
  assert.equal(def.location.href, '/buy.html');
  assert.equal(def.calls.length, 0);

  // Non-default localStorage syncs once via replaceState (never writing via).
  const f = makeBuyFixture({
    url: '/buy.html#top',
    storage: { mah: JSON.stringify({ tab: 'palash', diet: 'veg', win: 60, via: 'beeper' }) },
  });
  await f.flush();
  assert.equal(f.run('S.tab'), 'palash');
  assert.equal(f.run('S.diet'), 'veg');
  assert.equal(f.run('S.win'), 60);
  assert.equal(f.run('S.via'), 'beeper');
  assert.equal(f.location.href, '/buy.html?tab=palash&diet=veg&win=60#top');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);
  assert.equal(f.calls.filter((c) => c.op === 'replace').length, 1);

  // Returning to default tab pushes a history entry.
  f.run("setTab('kadamba')");
  assert.equal(f.location.href, '/buy.html?diet=veg&win=60#top');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 1);

  // Clicking the already-selected tab does not push a duplicate entry.
  f.run("setTab('kadamba')");
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 1);

  // Back restores the initial replaced entry (saved prefs), not factory defaults.
  f.popTo('/buy.html?tab=palash&diet=veg&win=60#top');
  assert.equal(f.run('S.tab'), 'palash');
  assert.equal(f.run('S.diet'), 'veg');
  assert.equal(f.run('S.win'), 60);
  assert.equal(f.run('S.via'), 'beeper');
  assert.equal(JSON.parse(f.store.get('mah')).tab, 'palash');
  assert.equal(JSON.parse(f.store.get('mah')).via, 'beeper');
});

test('buy.html pushes URL changes, preserves hash, normalizes bad/clamped params with replaceState, and restores on popstate', async () => {
  const f = makeBuyFixture({
    url: '/buy.html?tab=bogus&mode=nope&sort=bad&dir=sideways&diet=vegan&meal=snacks&sold=yes&win=999&page=9#pulse',
    storage: { mah: JSON.stringify({ via: 'beeper' }) },
    stateData: {
      now: 1794816000, tz: 'Asia/Kolkata',
      messes: [{ name: 'kadamba', veg_only: false }, { name: 'bakul', veg_only: false }],
      meals: ['breakfast', 'lunch', 'dinner'], // snacks hidden
      today: [], listings: [], market: { posts: [], sales: [] }, sales: [], mine: [],
    },
  });
  await f.flush();
  assert.equal(f.location.search, '');
  assert.equal(f.location.hash, '#pulse');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);
  assert.equal(f.calls.filter((c) => c.op === 'replace').length, 1);

  f.run("setTab('bakul')");
  assert.equal(f.location.href, '/buy.html?tab=bakul#pulse');
  assert.equal(f.calls.at(-1).op, 'push');

  // Calling setTab('bakul') again does not push a duplicate entry.
  const nBefore = f.calls.length;
  f.run("setTab('bakul')");
  assert.equal(f.calls.length, nBefore);

  f.run('sortRecent()'); // flips recentDir to asc
  assert.equal(f.location.href, '/buy.html?tab=bakul&dir=asc#pulse');
  f.run('sortPrice()'); // sort=price, default priceDir=asc -> dir omitted
  assert.equal(f.location.href, '/buy.html?tab=bakul&sort=price#pulse');
  f.run('sortPrice()'); // flips priceDir to desc
  assert.equal(f.location.href, '/buy.html?tab=bakul&sort=price&dir=desc#pulse');
  f.run('toggleMode()');
  f.run('toggleSold()');
  f.run('update(() => { S.win = 15; })');
  assert.equal(f.location.href, '/buy.html?tab=bakul&sort=price&dir=desc&mode=buy&sold=1&win=15#pulse');

  // Back to bare URL resets omitted params to defaults while keeping S.via.
  f.popTo('/buy.html#pulse');
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(S)')), {
    tab: 'kadamba', mode: 'sell', sort: 'recent', recentDir: 'desc', priceDir: 'asc',
    diet: 'all', meal: 'all', sold: false, win: 30, page: 0, via: 'beeper',
  });
  assert.equal(JSON.parse(f.store.get('mah')).tab, 'kadamba');
  assert.equal(JSON.parse(f.store.get('mah')).via, 'beeper');

  // Forward restores the linked state.
  f.popTo('/buy.html?tab=bakul&sort=price&dir=desc&win=15#pulse');
  assert.equal(f.run('S.tab'), 'bakul');
  assert.equal(f.run('S.sort'), 'price');
  assert.equal(f.run('S.priceDir'), 'desc');
  assert.equal(f.run('S.win'), 15);
});

test('buy.html omits custom first mess as default tab and clamps out-of-range page via replaceState', async () => {
  const f = makeBuyFixture({
    url: '/buy.html?tab=palash&page=9',
    stateData: {
      now: 1794816000, tz: 'Asia/Kolkata',
      messes: [{ name: 'palash', veg_only: true }, { name: 'bakul', veg_only: false }],
      meals: ['breakfast', 'lunch', 'snacks', 'dinner'],
      today: [],
      listings: Array.from({ length: 51 }, (_, i) => ({
        id: i + 1, kind: 'sell', mess: 'palash', meal: 'lunch', diet: 'veg', status: 'available',
        price: 30, last_seen_at: 1794815000 + i, first_seen_at: 1794815000, meal_date: '2026-11-16',
        meal_ends_at: 1794823200, text: 'sell', seller: { name: 'A' }, groups: ['g'],
      })),
      market: { posts: [], sales: [] }, sales: [], mine: [],
    },
  });
  await f.flush();
  assert.equal(f.run('S.tab'), 'palash');
  assert.equal(f.run('pages'), 2);
  assert.equal(f.run('S.page'), 1);
  assert.equal(f.location.href, '/buy.html?page=2');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);

  // Omitted tab on a deployment where palash is first (and kadamba second) resolves to palash without adding tab=kadamba.
  const f2 = makeBuyFixture({
    url: '/buy.html?diet=veg',
    stateData: {
      now: 1794816000, tz: 'Asia/Kolkata',
      messes: [{ name: 'palash', veg_only: true }, { name: 'kadamba', veg_only: false }],
      meals: ['breakfast', 'lunch', 'snacks', 'dinner'],
      today: [], listings: [], market: { posts: [], sales: [] }, sales: [], mine: [],
    },
  });
  await f2.flush();
  assert.equal(f2.run('S.tab'), 'palash');
  assert.equal(f2.run('S.diet'), 'veg');
  assert.equal(f2.location.href, '/buy.html?diet=veg');
  assert.equal(f2.calls.length, 0);
});

test('buy.html ignores board keyboard shortcuts until /api/state resolves', async () => {
  let resolveState;
  const f = makeBuyFixture({
    url: '/buy.html?diet=veg',
    storage: { mah: JSON.stringify({ tab: 'bakul', win: 60, via: 'beeper' }) },
    stateData: {
      now: 1794816000, tz: 'Asia/Kolkata',
      messes: [{ name: 'palash', veg_only: true }, { name: 'kadamba', veg_only: false }],
      meals: ['breakfast', 'lunch', 'snacks', 'dinner'],
      today: [], listings: [], market: { posts: [], sales: [] }, sales: [], mine: [],
    },
    fetchImpl: (u, payload) => {
      if (u === 'api/state') return new Promise((resolve) => { resolveState = () => resolve({ status: 200, ok: true, json: async () => payload }); });
      return Promise.resolve({ status: 200, ok: false, json: async () => ({}) });
    },
  });
  const keydown = f.listeners.get('keydown') || [];
  assert.ok(keydown.length > 0);
  // Press filter/sort/mode/page shortcuts before /api/state resolves.
  for (const key of ['p', 'r', 's', 'w', 'm', 'ArrowRight']) {
    for (const fn of keydown) fn({ key, target: {} });
  }
  assert.equal(f.calls.length, 0);
  assert.equal(f.run('S.sort'), 'recent');
  assert.equal(f.run('S.mode'), 'sell');
  assert.equal(f.run('S.sold'), false);
  assert.equal(f.run('buyPendingDefaultTab'), true);
  assert.equal(JSON.parse(f.store.get('mah')).tab, 'bakul');

  // Once /api/state resolves, omitted tab resolves to custom first mess palash cleanly.
  resolveState();
  await f.flush();
  assert.equal(f.run('S.tab'), 'palash');
  assert.equal(f.location.href, '/buy.html?diet=veg');
  assert.equal(f.calls.length, 0);

  // After load, keyboard shortcuts work and push history entries.
  for (const fn of keydown) fn({ key: 'p', target: {} });
  assert.equal(f.run('S.sort'), 'price');
  assert.equal(f.location.href, '/buy.html?diet=veg&sort=price');
  assert.equal(f.calls.at(-1).op, 'push');
});

test('index.html (BOARD=false) never reads or writes buy URL params', async () => {
  const f = makeBuyFixture({
    url: '/index.html?tab=bakul&mode=buy&sold=1',
    storage: { mah: JSON.stringify({ tab: 'palash', via: 'beeper' }) },
    board: false,
  });
  await f.flush();
  assert.equal(f.run('BOARD'), false);
  assert.equal(f.run('S.tab'), 'palash');
  assert.equal(f.run('S.mode'), 'sell');
  assert.equal(f.calls.length, 0);
  assert.equal((f.listeners.get('popstate') || []).length, 0);
  f.run("setTab('bakul')");
  assert.equal(f.calls.length, 0);
});

// ---------- Insights (insights.js) ----------

function makeInsightsFixture({ url = '/insights.html', storage = {}, fetchImpl } = {}) {
  const b = makeBrowser(url, storage);
  const dom = makeDom();
  const fetches = [];
  const dataFor = (season) => ({
    tz: 'Asia/Kolkata',
    today: '2026-11-16',
    from: '2026-10-20',
    to: '2026-11-16',
    first: '2026-10-20',
    current: 'monsoon-2026',
    season: season === 'all' ? 'all' : season === 'spring-2026' ? 'spring-2026' : 'monsoon-2026',
    next: { key: 'winter-2026', name: 'Winter break', from: '2026-12-01', to: '2026-12-31', term: false, days: 0 },
    seasons: [
      { key: 'spring-2026', name: 'Spring term', from: '2026-01-01', to: '2026-04-30', term: true, days: 10 },
      { key: 'monsoon-2026', name: 'Monsoon term', from: '2026-08-01', to: '2026-11-30', term: true, days: 20 },
    ],
    messes: [{ name: 'kadamba', veg_only: false }, { name: 'bakul', veg_only: false }],
    windows: [{ meal: 'lunch', starts: '12:00', ends: '14:00' }],
    facts: { date: [], end: [], first: [], last: [], sold: [], meal: [], mess: [], diet: [], kind: [], price: [], qty: [], posts: [], groups: [], seller: [], closed: [], others: [], deleted: [] },
    gala_facts: { date: [] },
    gala: [],
    total_cols: ['season', 'mess', 'diet', 'offers', 'sold', 'wanted', 'ask_sum', 'asks'],
    totals: [],
    sellers: [],
  });
  const ctx = vm.createContext({
    ...b,
    URLSearchParams,
    Intl, Date, Math, Set, Map, JSON, Number, String, Array, Object, Promise, parseInt,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0,
    document: dom.document,
    $: dom.$,
    el: dom.el,
    svgEl: () => new FakeElement('svg'),
    pix: () => '<svg></svg>',
    icon: () => '<svg></svg>',
    messIcon: () => '<svg></svg>',
    dietMark: () => '<svg></svg>',
    messColor: () => '#f7c548',
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    rupees: (v) => `₹${v}`,
    MESS: { kadamba: {}, yuktahar: {}, palash: {}, bakul: {}, all: {} },
    DIET_LABEL: { all: 'All', veg: 'Veg', nonveg: 'Non-veg', egg: 'Egg' },
    DIET_COLOR: { veg: 'ca', nonveg: 'cc', egg: 'c6' },
    tip() {},
    fillLines() {},
    keyPop: () => new FakeElement('div'),
    send: async () => ({}),
    toLogin() {},
    httpError: (status, fallback) => fallback || `HTTP ${status}`,
    plainError: (err, fallback) => (err instanceof Error ? err : new Error(String(err || fallback || 'error'))),
    parseJSON: async (r) => r.json(),
    fetch: fetchImpl
      ? (u) => { fetches.push(u); return fetchImpl(u, dataFor); }
      : async (u) => {
        fetches.push(u);
        const season = new URLSearchParams(u.split('?')[1] || '').get('season') || '';
        return { status: 200, ok: true, json: async () => dataFor(season) };
      },
  });
  vm.runInContext(readStatic('insights.js'), ctx);
  return {
    ...b, dom, ctx, fetches,
    run: (code) => vm.runInContext(code, ctx),
    flush: () => new Promise((r) => setImmediate(r)),
  };
}

test('insights.js validates URL params, pushes filter/metric/reset changes, preserves hash, and handles popstate', async () => {
  const f = makeInsightsFixture({
    url: '/insights.html?mess=bakul&metric=ask&weeks=bad&diet=nope#boards',
    storage: { 'messwa.insights': JSON.stringify({ weeks: 12, diet: 'veg', mess: 'kadamba', metric: 'listed' }) },
  });
  await f.flush();
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(F)')), {
    season: '', weeks: 4, mess: 'bakul', diet: 'all', metric: 'ask',
  });
  assert.equal(f.location.href, '/insights.html?mess=bakul&metric=ask#boards');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);

  // Clicking metric button pushes non-default metric and omits default rate.
  f.dom.$('fMetric').children[1].click(); // listed
  assert.equal(f.location.href, '/insights.html?mess=bakul&metric=listed#boards');
  assert.equal(f.calls.at(-1).op, 'push');

  // Open filter menu -> Range -> All weeks (weeks=0 is valid and non-default).
  f.run("showMenu(true); fView = 'range'; renderMenu()");
  const allWeeksBtn = f.dom.$('fMenu').children.find((c) => c.children.some((x) => x.children?.some((y) => y.textContent === 'All weeks')));
  allWeeksBtn.click();
  await f.flush();
  assert.equal(f.run('F.weeks'), 0);
  assert.equal(f.location.href, '/insights.html?mess=bakul&metric=listed&weeks=0#boards');

  // Reset clears FDEF (mess, weeks) while keeping non-default metric.
  f.run('showMenu(true)');
  const resetBtn = f.dom.$('fMenu').children[0].children.find((c) => c.className === 'freset');
  resetBtn.click();
  await f.flush();
  assert.equal(f.location.href, '/insights.html?metric=listed#boards');

  // popstate changing only mess/metric re-renders without calling fetch.
  const fetchCount = f.fetches.length;
  f.popTo('/insights.html?mess=bakul&diet=veg#boards');
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(F)')), {
    season: '', weeks: 4, mess: 'bakul', diet: 'veg', metric: 'rate',
  });
  assert.equal(f.fetches.length, fetchCount);

  // popstate changing weeks or season triggers load() and resets omitted keys to defaults.
  f.popTo('/insights.html?season=spring-2026&weeks=8#boards');
  await f.flush();
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(F)')), {
    season: 'spring-2026', weeks: 8, mess: 'all', diet: 'all', metric: 'rate',
  });
  assert.equal(f.fetches.length, fetchCount + 1);
  assert.match(f.fetches.at(-1), /weeks=8&season=spring-2026/);
});

test('bare insights.html syncs saved localStorage via replaceState, handles Back, and unknown season normalizes', async () => {
  const def = makeInsightsFixture({ url: '/insights.html' });
  await def.flush();
  assert.equal(def.location.href, '/insights.html');
  assert.equal(def.calls.length, 0);

  const bare = makeInsightsFixture({
    url: '/insights.html#top',
    storage: { 'messwa.insights': JSON.stringify({ weeks: 12, mess: 'bakul', diet: 'veg', metric: 'ask' }) },
  });
  await bare.flush();
  assert.deepEqual(JSON.parse(bare.run('JSON.stringify(F)')), {
    season: '', weeks: 12, mess: 'bakul', diet: 'veg', metric: 'ask',
  });
  assert.equal(bare.location.href, '/insights.html?weeks=12&mess=bakul&diet=veg&metric=ask#top');
  assert.equal(bare.calls.filter((c) => c.op === 'push').length, 0);
  assert.equal(bare.calls.filter((c) => c.op === 'replace').length, 1);

  // Switching from saved non-default metric back to default rate pushes a history entry.
  bare.dom.$('fMetric').children[0].click();
  assert.equal(bare.location.href, '/insights.html?weeks=12&mess=bakul&diet=veg#top');
  assert.equal(bare.calls.filter((c) => c.op === 'push').length, 1);

  // Back restores saved prefs without clobbering localStorage.
  bare.popTo('/insights.html?weeks=12&mess=bakul&diet=veg&metric=ask#top');
  assert.deepEqual(JSON.parse(bare.run('JSON.stringify(F)')), {
    season: '', weeks: 12, mess: 'bakul', diet: 'veg', metric: 'ask',
  });
  assert.equal(JSON.parse(bare.store.get('messwa.insights')).metric, 'ask');

  const badSeason = makeInsightsFixture({ url: '/insights.html?season=unknown-2020&mess=bakul#s' });
  await badSeason.flush();
  assert.equal(badSeason.run('F.season'), '');
  assert.equal(badSeason.location.href, '/insights.html?mess=bakul#s');
  assert.equal(badSeason.calls.filter((c) => c.op === 'push').length, 0);
});

test('insights.js ignores out-of-order load responses so stale data cannot clear F.season or strip ?season=', async () => {
  const pending = [];
  const f = makeInsightsFixture({
    url: '/insights.html',
    fetchImpl: (u, dataFor) => new Promise((resolve) => {
      const season = new URLSearchParams(u.split('?')[1] || '').get('season') || '';
      pending.push({ season, resolve: () => resolve({ status: 200, ok: true, json: async () => dataFor(season) }) });
    }),
  });
  // First boot request (season='') is still in flight; switch to spring-2026 via popstate.
  assert.equal(pending.length, 1);
  f.popTo('/insights.html?season=spring-2026');
  assert.equal(pending.length, 2);

  // Resolve the newer spring-2026 request first.
  pending[1].resolve();
  await f.flush();
  assert.equal(f.run('F.season'), 'spring-2026');
  assert.equal(f.location.href, '/insights.html?season=spring-2026');

  // Now resolve the stale older request (season=''); it must be ignored.
  pending[0].resolve();
  await f.flush();
  assert.equal(f.run('F.season'), 'spring-2026');
  assert.equal(f.run('D.season'), 'spring-2026');
  assert.equal(f.location.href, '/insights.html?season=spring-2026');
});

// ---------- Usage (usage.js + usage-live.js) ----------

function makeUsageFixture({ url = '/usage.html', storage = {} } = {}) {
  const b = makeBrowser(url, storage);
  const dom = makeDom();
  const usageData = {
    now: 1794816000, tz: 'Asia/Kolkata', today: '2026-11-16', month: '2026-11-01', recent: '2026-10-20',
    users: [], listings: {}, waiting: 0, oldest_wait: 0,
  };
  const liveData = {
    now: 1794816000,
    meals: [{ date: '2026-11-16', meal: 'lunch', start: '2026-11-16T06:00:00Z', end: '2026-11-16T08:00:00Z' }],
    tasks: [
      { user: 'asha', date: '2026-11-16', meal: 'lunch', mess: 'kadamba', diet: 'veg', min: 40, max: 60, linked: true, connected: true, groups: 1, failed: 0, created: 1794810000, ends: 1794820000 },
    ],
  };
  const ctx = vm.createContext({
    ...b,
    URLSearchParams,
    Intl, Date, Math, Set, Map, JSON, Number, String, Array, Object, Promise,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0,
    document: dom.document,
    $: dom.$,
    el: dom.el,
    svgEl: () => new FakeElement('svg'),
    icon: () => '<svg></svg>',
    dietMark: () => '<svg></svg>',
    messColor: () => '#f7c548',
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    rupees: (v) => `₹${v}`,
    MEALS: ['breakfast', 'lunch', 'snacks', 'dinner'],
    keepScroll: (fn) => fn(),
    tip() {},
    toLogin() {},
    httpError: (status, fallback) => fallback || `HTTP ${status}`,
    plainError: (err, fallback) => (err instanceof Error ? err : new Error(String(err || fallback || 'error'))),
    parseJSON: async (r) => r.json(),
    fetch: async (u) => {
      if (u === 'api/usage') return { status: 200, ok: true, json: async () => usageData };
      if (u === 'api/usage/live') return { status: 200, ok: true, json: async () => liveData };
      return { status: 404, ok: false, text: async () => 'nope' };
    },
  });
  vm.runInContext(readStatic('usage.js'), ctx);
  vm.runInContext(readStatic('usage-live.js'), ctx);
  return {
    ...b, dom, ctx,
    run: (code) => vm.runInContext(code, ctx),
    flush: () => new Promise((r) => setImmediate(r)),
  };
}

test('usage.js and usage-live.js preserve each other\'s params, hash, validate bad inputs, and restore on popstate', async () => {
  const f = makeUsageFixture({
    url: '/usage.html?who=stuck&live=lunch&range=bad#live',
    storage: { 'messwa.usage': JSON.stringify({ range: '7d', who: 'active' }) },
  });
  await f.flush();
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(F)')), { range: '28d', who: 'stuck' });
  assert.equal(f.run('LV.filter'), 'lunch');
  assert.equal(f.location.href, '/usage.html?who=stuck&live=lunch#live');

  // Change range -> preserves live and hash.
  f.dom.$('fRange').children[0].click(); // 7d
  assert.equal(f.location.href, '/usage.html?who=stuck&live=lunch&range=7d#live');
  assert.equal(f.calls.at(-1).op, 'push');

  // Change live filter -> preserves range, who, and hash.
  const probBtn = f.dom.$('lvWins').children.find((b) => b.textContent === 'PROBLEMS');
  probBtn.click();
  assert.equal(f.location.href, '/usage.html?who=stuck&live=problems&range=7d#live');
  assert.equal(f.calls.at(-1).op, 'push');

  // Resetting live back to ALL omits live while keeping range and who.
  f.dom.$('lvWins').children[0].click();
  assert.equal(f.location.href, '/usage.html?who=stuck&range=7d#live');

  // popstate restores both usage.js and usage-live.js, resetting omitted params.
  f.popTo('/usage.html?live=lunch#live');
  assert.deepEqual(JSON.parse(f.run('JSON.stringify(F)')), { range: '28d', who: 'all' });
  assert.equal(f.run('LV.filter'), 'lunch');
});

test('usage-live.js drops unavailable meal filters via replaceState and bare usage.html syncs saved prefs for Back', async () => {
  const f = makeUsageFixture({ url: '/usage.html?live=dinner&range=month' });
  await f.flush();
  assert.equal(f.run('LV.filter'), 'all');
  assert.equal(f.location.href, '/usage.html?range=month');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);

  // Bare URL with default localStorage stays bare with no history calls.
  const def = makeUsageFixture({ url: '/usage.html' });
  await def.flush();
  assert.equal(def.location.href, '/usage.html');
  assert.equal(def.calls.length, 0);

  // Bare URL with saved range/who syncs via replaceState so toggling live and hitting Back keeps range/who.
  const bare = makeUsageFixture({
    url: '/usage.html#top',
    storage: { 'messwa.usage': JSON.stringify({ range: '7d', who: 'active' }) },
  });
  await bare.flush();
  assert.deepEqual(JSON.parse(bare.run('JSON.stringify(F)')), { range: '7d', who: 'active' });
  assert.equal(bare.location.href, '/usage.html?range=7d&who=active#top');
  assert.equal(bare.calls.filter((c) => c.op === 'push').length, 0);
  assert.equal(bare.calls.filter((c) => c.op === 'replace').length, 1);

  // Clicking already-selected 7d does not push a duplicate history entry.
  bare.dom.$('fRange').children[0].click();
  assert.equal(bare.calls.filter((c) => c.op === 'push').length, 0);

  // Toggling only live pushes a new entry; Back restores saved range/who without clobbering localStorage.
  const probBtn = bare.dom.$('lvWins').children.find((b) => b.textContent === 'PROBLEMS');
  probBtn.click();
  assert.equal(bare.location.href, '/usage.html?range=7d&who=active&live=problems#top');
  assert.equal(bare.calls.filter((c) => c.op === 'push').length, 1);

  bare.popTo('/usage.html?range=7d&who=active#top');
  assert.deepEqual(JSON.parse(bare.run('JSON.stringify(F)')), { range: '7d', who: 'active' });
  assert.equal(bare.run('LV.filter'), 'all');
  assert.deepEqual(JSON.parse(bare.store.get('messwa.usage')), { range: '7d', who: 'active' });

  // Switching saved range back to default 28d pushes a history entry.
  bare.dom.$('fRange').children[1].click();
  assert.equal(bare.location.href, '/usage.html?who=active#top');
  assert.equal(bare.calls.filter((c) => c.op === 'push').length, 2);
});

// ---------- Sell (ledger.js + money.js) ----------

function makeSellFixture({ url = '/sales.html', owner = true, fetchRecap, initRecap = true } = {}) {
  const b = makeBrowser(url);
  const dom = makeDom();
  const addDays = (date, n) => { const d = new Date(date + 'T12:00:00Z'); d.setUTCDate(d.getUTCDate() + n); return d.toISOString().slice(0, 10); };
  const NOW = 1794800000;
  const lunch = (date, extra = {}) => ({ meal: 'lunch', state: 'open', mess: 'palash', start: NOW + 3600, end: NOW + 7200, ask: 60, ...extra });
  const D = {
    owner,
    today: '2026-11-16',
    recent: '2026-10-20',
    list_at: -900,
    sales: [],
    days: [
      { date: '2026-11-09', cells: [lunch('2026-11-09', { state: 'ate', end: NOW - 10 })] },
      { date: '2026-11-16', cells: [lunch('2026-11-16')] },
    ],
    upcoming: [
      { date: '2026-11-16', cells: [lunch('2026-11-16')] },
      { date: '2026-11-23', cells: [lunch('2026-11-23')] },
    ],
    month: { start: '2026-11-01', earned: 0, potential: 0, fee: 0, wasted: 0 },
    friends: [],
  };
  const recapWeeks = [
    { start: '2026-11-09', end: '2026-11-15', sold: 2, spare: 3, earned: 100, by_meal: [] },
    { start: '2026-11-02', end: '2026-11-08', sold: 1, spare: 2, earned: 50, by_meal: [] },
    { start: '2026-10-26', end: '2026-11-01', sold: 0, spare: 1, earned: 0, by_meal: [] },
  ];
  const ctx = vm.createContext({
    ...b,
    URLSearchParams,
    Intl, Date, Math, Set, Map, JSON, Number, String, Array, Object, Promise,
    requestAnimationFrame: () => 0, cancelAnimationFrame() {},
    matchMedia: () => ({ matches: true }),
    document: dom.document,
    D,
    $: dom.$,
    el: dom.el,
    addDays,
    dayOf: (d) => new Date(d + 'T12:00:00Z'),
    fmt: (s) => s,
    fmtDay: (s) => s,
    fmtShort: (s) => s,
    sum: (xs) => xs.reduce((a, b) => a + b, 0),
    rupees: (v) => `₹${v}`,
    isSold: () => false,
    meals: () => ['lunch'],
    cellNode: () => new FakeElement('div'),
    cellLines: () => [],
    tip() {},
    tipFor: null,
    hideTip() {},
    fillLines(box) { box.replaceChildren(); },
    svgEl: () => new FakeElement('svg'),
    uiIcon: () => new FakeElement('svg'),
    icon: () => '',
    face: () => '',
    cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    hm: () => '12:00',
    now: () => NOW,
    messName: (s) => s,
    messColor: () => '',
    DIET_LABEL: { veg: 'Veg' },
    signedPct: (v) => `${v}%`,
    sellDefaults: () => [40, 80],
    sellBounds: () => ({ lo: 1, hi: 150 }),
    priceText: () => '',
    priceSlider: () => ({ nodes: [], get: () => [40, 80] }),
    send: async () => ({}),
    load: async () => {},
    toast() {},
    openSell() {},
    SELL: { isSold: () => false },
    extraIcon: () => '',
    extraWord: (n, c) => `${c} ${n}`,
    extraCell: () => ({}),
    listAt: () => 0,
    toLogin() {},
    fmtPhone: (p) => p,
    renderPrices() {},
    buyers: () => [],
    tierOf: () => ({ color: '#fff' }),
    buyerLines: () => [],
    recentSales: () => [],
    saleWhat: (s) => s.meal,
    savedTip: () => [],
    recurringRules: [],
    recurringBusy: false,
    ruleListPrice: () => '',
    editRecurringRule() {},
    openFriendForm() {},
    friendCell: (f) => f,
    dayWord: (d) => d,
    fetch: fetchRecap || (async () => ({ status: 200, ok: true, json: async () => ({ owner: true, weeks: recapWeeks }) })),
  });
  vm.runInContext(readStatic('ledger.js'), ctx);
  vm.runInContext(readStatic('money.js'), ctx);
  if (initRecap) vm.runInContext('recapWeeks = ' + JSON.stringify(recapWeeks) + '; renderCalendar(); renderRecap();', ctx);
  else vm.runInContext('renderCalendar();', ctx);
  return {
    ...b, dom, ctx, recapWeeks,
    run: (code) => vm.runInContext(code, ctx),
  };
}

test('ledger.js and money.js sync week, filter, and recap while preserving each other and location.hash', () => {
  const f = makeSellFixture({ url: '/sales.html?week=2026-11-11&filter=wasted&recap=2026-11-02#week' });
  // Mid-week date snapped to Monday 2026-11-09 via replaceState; recap and hash preserved.
  assert.equal(f.run('calWeek'), '2026-11-09');
  assert.equal(f.run('calFilter'), 'wasted');
  assert.equal(f.run('recapStart'), '2026-11-02');
  assert.equal(f.location.href, '/sales.html?week=2026-11-09&filter=wasted&recap=2026-11-02#week');
  assert.equal(f.calls.filter((c) => c.op === 'push').length, 0);

  // Step calendar forward to current week -> omits default week, keeps filter/recap/hash.
  f.dom.$('pgNext').click();
  assert.equal(f.run('calWeek'), '2026-11-16');
  assert.equal(f.location.href, '/sales.html?filter=wasted&recap=2026-11-02#week');
  assert.equal(f.calls.at(-1).op, 'push');

  // Step calendar forward to next week.
  f.dom.$('pgNext').click();
  assert.equal(f.run('calWeek'), '2026-11-23');
  assert.equal(f.location.href, '/sales.html?filter=wasted&recap=2026-11-02&week=2026-11-23#week');

  // Toggle filter off.
  const wastedChip = f.dom.$('lfilter').children.find((b) => b.dataset.f === 'wasted');
  wastedChip.click();
  assert.equal(f.location.href, '/sales.html?recap=2026-11-02&week=2026-11-23#week');

  // Step recap to older week -> keeps week and hash.
  f.dom.$('recapOlder').click();
  assert.equal(f.run('recapStart'), '2026-10-26');
  assert.equal(f.location.href, '/sales.html?recap=2026-10-26&week=2026-11-23#week');
  assert.equal(f.calls.at(-1).op, 'push');

  // Step recap back to latest week (two steps) -> omits default recap.
  f.dom.$('recapNewer').click();
  f.dom.$('recapNewer').click();
  assert.equal(f.run('recapStart'), null);
  assert.equal(f.location.href, '/sales.html?week=2026-11-23#week');

  // popstate restores all three (omitted params reset to defaults).
  f.popTo('/sales.html?recap=2026-11-02&filter=sold#week');
  assert.equal(f.run('calWeek'), '2026-11-16');
  assert.equal(f.run('calFilter'), 'sold');
  assert.equal(f.run('recapStart'), '2026-11-02');
});

test('ledger.js clamps out-of-range week, rejects bad dates/filters, and keeps query params across hash deep links', () => {
  const f = makeSellFixture({ url: '/sales.html?week=2020-02-30&filter=bogus&recap=2020-01-06#sell=2026-11-23%7Clunch' });
  // Impossible date 2020-02-30 falls back to current week; invalid filter & unknown recap dropped; hash preserved!
  assert.equal(f.run('calWeek'), '2026-11-16');
  assert.equal(f.run('calFilter'), '');
  assert.equal(f.run('recapStart'), null);
  assert.equal(f.location.href, '/sales.html#sell=2026-11-23%7Clunch');

  // Out-of-bounds valid week clamps between calFirst() and calLast().
  const f2 = makeSellFixture({ url: '/sales.html?week=2020-01-06&recap=2026-11-02' });
  assert.equal(f2.run('calWeek'), '2026-11-09');
  assert.equal(f2.location.href, '/sales.html?week=2026-11-09&recap=2026-11-02');

  // Simulate openFromHash() clearing the hash and calling calGoto(): preserves recap and sets week with replaceState.
  f2.location.hash = '#sell=2026-11-23%7Clunch';
  f2.history.replaceState(null, '', f2.location.pathname + f2.location.search);
  const pushesBefore = f2.calls.filter((c) => c.op === 'push').length;
  f2.run("calGoto('2026-11-23', 'lunch')");
  assert.equal(f2.location.href, '/sales.html?week=2026-11-23&recap=2026-11-02');
  assert.equal(f2.calls.filter((c) => c.op === 'push').length, pushesBefore);

  // Non-owner drops owner-only filter and dead recap param via replaceState.
  const member = makeSellFixture({ url: '/sales.html?filter=sold&recap=2026-11-02#top', owner: false });
  assert.equal(member.run('calFilter'), '');
  assert.equal(member.run('recapStart'), null);
  assert.equal(member.location.href, '/sales.html#top');
  assert.equal(member.calls.filter((c) => c.op === 'push').length, 0);

  // Non-owner with recapWeeks still null also strips dead recap param through renderMoney().
  const memberFresh = makeSellFixture({ url: '/sales.html?recap=2026-11-02&week=2026-11-09', owner: false });
  memberFresh.run('recapWeeks = null; recapStart = "2026-11-02"');
  memberFresh.location.search = '?recap=2026-11-02&week=2026-11-09';
  memberFresh.location.href = '/sales.html?recap=2026-11-02&week=2026-11-09';
  memberFresh.run('renderMoney()');
  assert.equal(memberFresh.run('recapStart'), null);
  assert.equal(memberFresh.location.href, '/sales.html?week=2026-11-09');
});

test('money.js keeps ?recap= across a transient api/recap 503 failure and restores it on retry', async () => {
  let attempt = 0;
  const weeks = [
    { start: '2026-11-09', end: '2026-11-15', sold: 2, spare: 3, earned: 100, by_meal: [] },
    { start: '2026-11-02', end: '2026-11-08', sold: 1, spare: 2, earned: 50, by_meal: [] },
  ];
  const f = makeSellFixture({
    url: '/sales.html?recap=2026-11-02#top',
    owner: true,
    initRecap: false,
    fetchRecap: async () => {
      attempt++;
      if (attempt === 1) return { status: 503, ok: false, json: async () => ({}) };
      return { status: 200, ok: true, json: async () => ({ owner: true, weeks }) };
    },
  });

  // First load fails with 503: card stays hidden, ?recap= is NOT stripped.
  await f.run('loadRecap()');
  assert.equal(attempt, 1);
  assert.equal(f.dom.$('recap').hidden, true);
  assert.equal(f.run('recapWeeks'), null);
  assert.equal(f.run('recapStart'), '2026-11-02');
  assert.equal(f.location.href, '/sales.html?recap=2026-11-02#top');
  assert.equal(f.calls.length, 0);

  // Subsequent successful retry restores the linked 2026-11-02 week.
  await f.run('loadRecap()');
  assert.equal(attempt, 2);
  assert.equal(f.dom.$('recap').hidden, false);
  assert.equal(f.run('recapStart'), '2026-11-02');
  assert.equal(f.run('recapIndex(recapWeeks)'), 1);
  assert.equal(f.location.href, '/sales.html?recap=2026-11-02#top');
});
