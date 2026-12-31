// Run with node --test internal/dashboard/usage_test.cjs.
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
    this.dataset = {};
    this.listeners = {};
    this.style = { setProperty() {} };
    this.classList = { toggle() {}, add() {}, remove() {} };
  }
  append(...xs) { this.children.push(...xs); }
  replaceChildren(...xs) { this.children = xs; }
  setAttribute(k, v) { this.attrs[k] = v; }
  addEventListener(k, fn) { this.listeners[k] = fn; }
  querySelector() { return null; }
  querySelectorAll() { return []; }
}

const el = (tag, cls, text) => {
  const e = new Element(tag, cls);
  if (text != null) e.textContent = text;
  return e;
};

const text = (n) => (typeof n === 'string' ? n : [n.textContent || '', ...(n.children || []).map(text)].join(''));

function loadUsage() {
  const nodes = new Map();
  const $ = (id) => { if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id); };
  const ctx = vm.createContext({
    $, el, svgEl: () => new Element('svg'), icon: () => '', cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    rupees: (v) => `₹${v}`, fmtShort: (d) => d, tip() {}, hideTip() {},
    document: { createElementNS: (ns, tag) => new Element(tag), visibilityState: 'hidden', querySelectorAll: () => [], addEventListener() {} },
    addEventListener() {}, setInterval() {}, clearTimeout() {}, setTimeout() {},
    api: () => new Promise(() => {}),
    fetch: () => new Promise(() => {}),
    Promise,
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/usage.js'), 'utf8'), ctx);
  return { $, ctx, run: (code) => vm.runInContext(code, ctx) };
}

function loadUsageLive() {
  const nodes = new Map();
  const $ = (id) => { if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id); };
  const ctx = vm.createContext({
    $, el, svgEl: () => new Element('svg'), icon: () => '', cap: (s) => (s ? s[0].toUpperCase() + s.slice(1) : ''),
    mealBadge: () => new Element('span', 'badge'), messColor: () => '#ffc53d', dietMark: () => '',
    tip() {}, hideTip() {},
    document: { createElementNS: (ns, tag) => new Element(tag), visibilityState: 'hidden', querySelectorAll: () => [], addEventListener() {} },
    addEventListener() {}, setInterval() {}, clearTimeout() {}, setTimeout() {},
    api: () => new Promise(() => {}),
    Promise,
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/usage-live.js'), 'utf8'), ctx);
  return { $, ctx, run: (code) => vm.runInContext(code, ctx) };
}

test('renderUsers omits visible badge on healthy rows while exposing screen-reader status, and badges exceptions', () => {
  const u = loadUsage();
  u.run(`D = { now: 10000, today: '2026-12-30', recent: '2026-12-03', users: [] }; DAYS = 28;`);
  const users = [
    { name: 'Asha', role: 'admin', status: 'active', mess_key: true, linked: true, connected: true, last_active: 9900, days: [], sales: [], tasks: [] },
    { name: 'Kabir', role: 'member', status: 'active', mess_key: true, linked: true, connected: false, last_active: 9900, days: [], sales: [], tasks: [] },
    { name: 'Neha', role: 'member', status: 'active', mess_key: true, linked: false, connected: false, last_active: 9900, days: [], sales: [], tasks: [] },
  ];
  u.ctx.testUsers = users;
  u.run('renderUsers(testUsers)');
  const rows = u.$('users').children.slice(1);
  assert.equal(rows.length, 3);

  // Healthy row: visually empty STATUS cell with .sr-only label, no .st badge.
  const ashaRow = rows.find((r) => text(r.children[0]).includes('Asha'));
  const ashaStatus = ashaRow.children[1];
  assert.equal(ashaStatus.children.length, 1);
  assert.equal(ashaStatus.children[0].className, 'sr-only');
  assert.equal(ashaStatus.children[0].textContent, 'WhatsApp linked');

  // Exception rows: .st badge with aria-hidden dot and visible exception text.
  const kabirRow = rows.find((r) => text(r.children[0]).includes('Kabir'));
  const kabirBadge = kabirRow.children[1].children[0];
  assert.equal(kabirBadge.className, 'st mid');
  assert.equal(kabirBadge.children[0].attrs['aria-hidden'], 'true');
  assert.equal(text(kabirBadge), 'WhatsApp offline');

  const nehaRow = rows.find((r) => text(r.children[0]).includes('Neha'));
  const nehaBadge = nehaRow.children[1].children[0];
  assert.equal(nehaBadge.className, 'st bad');
  assert.equal(nehaBadge.children[0].attrs['aria-hidden'], 'true');
  assert.equal(text(nehaBadge), 'WhatsApp not linked');
});

test('lvCard renders quiet text for idle waiting cards and status badges only for active or exception states', () => {
  const ul = loadUsageLive();
  ul.run('LV.data = { now: 10000 }; LV.at = Date.now();');
  const base = {
    user: 'Meera', mess: 'kadamba', meal: 'lunch', diet: 'veg',
    min: 40, max: 48, market: 45, groups: 2, failed: 0, reposts: 0,
    first_post: 9000, handoff: '', queue: null,
  };
  ul.ctx.idleTask = { ...base, st: ['', 'Waiting for buyers'] };
  ul.ctx.payTask = { ...base, st: ['pay', 'Buyer paying · 4m left'] };
  ul.ctx.badTask = { ...base, st: ['bad', 'WhatsApp offline'] };

  const findSt = (card) => card.children[1].children[2];

  const idleSt = findSt(ul.run('lvCard(idleTask, 0.5)'));
  assert.equal(idleSt.className, 'lv-l2 lv-st-quiet');
  assert.equal(idleSt.textContent, 'Waiting for buyers');
  assert.equal(idleSt.children.length, 0);

  const paySt = findSt(ul.run('lvCard(payTask, 0.5)'));
  assert.equal(paySt.className, 'lv-st pay');
  assert.equal(paySt.children[0].attrs['aria-hidden'], 'true');
  assert.equal(text(paySt), 'Buyer paying · 4m left');

  const badSt = findSt(ul.run('lvCard(badTask, 0.5)'));
  assert.equal(badSt.className, 'lv-st bad');
  assert.equal(badSt.children[0].attrs['aria-hidden'], 'true');
  assert.equal(text(badSt), 'WhatsApp offline');
});
