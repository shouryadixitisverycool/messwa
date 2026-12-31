// Run with node --test internal/dashboard/account_primary_test.cjs.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');

class Element {
  constructor(tag = 'div', cls = '') {
    this.tag = tag;
    this.className = cls;
    this.children = [];
    this.attrs = {};
    this.hidden = false;
    this.disabled = false;
    this.value = '';
    this.placeholder = '';
    this.textContent = '';
    const classes = new Set(cls.split(/\s+/).filter(Boolean));
    this.classList = {
      toggle: (c, on) => {
        const next = on === undefined ? !classes.has(c) : !!on;
        if (next) classes.add(c); else classes.delete(c);
        this.className = [...classes].join(' ');
      },
      contains: (c) => classes.has(c),
    };
  }
  append(...xs) { this.children.push(...xs); }
  replaceChildren(...xs) { this.children = xs; }
  setAttribute(k, v) { this.attrs[k] = v; }
  addEventListener() {}
  querySelectorAll() { return []; }
}

function loadAccount({ meData, waResp, waFail = false, delayMe = false, delayWa = false } = {}) {
  const nodes = new Map();
  const $ = (id) => {
    if (!nodes.has(id)) nodes.set(id, new Element('button', 'btn'));
    return nodes.get(id);
  };
  let resolveMe, resolveWa;
  const mePromiseObj = delayMe ? new Promise((r) => { resolveMe = r; }) : Promise.resolve(meData);
  const waFetch = delayWa
    ? () => new Promise((r, rej) => { resolveWa = { r, rej }; })
    : (waFail ? () => Promise.reject(new Error('network error')) : () => Promise.resolve({ ok: true, json: async () => waResp }));

  const ctx = vm.createContext({
    $,
    el: (tag, cls, text) => { const e = new Element(tag, cls); if (text != null) e.textContent = text; return e; },
    svgEl: () => new Element('svg'),
    icon: () => '',
    me: () => mePromiseObj,
    api: async () => ({ tokens: [], signups: [] }),
    send: async () => ({}),
    toLogin: () => {},
    signOut: () => {},
    httpError: (status, fallback) => fallback || `HTTP ${status}`,
    plainError: (err, fallback) => (err instanceof Error ? err : new Error(String(err || fallback || 'error'))),
    parseJSON: async (r) => r.json(),
    fetch: waFetch,
    setInterval: () => 1,
    clearInterval: () => {},
    navigator: { clipboard: { writeText: async () => {} } },
    document: { querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} },
    Promise,
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/account.js'), 'utf8'), ctx);
  return { $, ctx, resolveMe, resolveWa };
}

const flush = () => new Promise((r) => setImmediate(r));

test('syncPrimaryAction starts quiet while loading, then promotes Link WhatsApp when unlinked', async () => {
  const a = loadAccount({ delayMe: true, delayWa: true });
  assert.equal(a.$('waLink').classList.contains('primary'), false);
  assert.equal(a.$('keySave').classList.contains('primary'), false);

  a.resolveMe({ name: 'asha', role: 'member', mess_key_set: false, can_store_keys: true });
  await flush();
  assert.equal(a.$('waLink').classList.contains('primary'), false);
  assert.equal(a.$('keySave').classList.contains('primary'), false);

  a.resolveWa.r({ ok: true, json: async () => ({ linked: false, connected: false, pairing: false }) });
  await flush();
  assert.equal(a.$('waLink').classList.contains('primary'), true);
  assert.equal(a.$('keySave').classList.contains('primary'), false);
});

test('syncPrimaryAction promotes Save key only when WhatsApp is linked, key is unset, and server can store keys', async () => {
  const a = loadAccount({
    meData: { name: 'asha', role: 'member', mess_key_set: false, can_store_keys: true },
    waResp: { linked: true, connected: true, pairing: false },
  });
  await flush();
  assert.equal(a.$('waLink').classList.contains('primary'), false);
  assert.equal(a.$('keySave').classList.contains('primary'), true);

  const b = loadAccount({
    meData: { name: 'asha', role: 'member', mess_key_set: false, can_store_keys: false },
    waResp: { linked: true, connected: true, pairing: false },
  });
  await flush();
  assert.equal(b.$('waLink').classList.contains('primary'), false);
  assert.equal(b.$('keySave').classList.contains('primary'), false);
});

test('syncPrimaryAction keeps all actions quiet when both setup steps are complete', async () => {
  const a = loadAccount({
    meData: { name: 'asha', role: 'admin', mess_key_set: true, can_store_keys: true },
    waResp: { linked: true, connected: true, pairing: false },
  });
  await flush();
  assert.equal(a.$('waLink').classList.contains('primary'), false);
  assert.equal(a.$('keySave').classList.contains('primary'), false);
});

test('syncPrimaryAction falls back to Save key if WhatsApp status fails and key is unset', async () => {
  const a = loadAccount({
    meData: { name: 'asha', role: 'member', mess_key_set: false, can_store_keys: true },
    waFail: true,
  });
  await flush();
  assert.equal(a.$('waLink').classList.contains('primary'), false);
  assert.equal(a.$('keySave').classList.contains('primary'), true);
});
