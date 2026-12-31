const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const accountSrc = fs.readFileSync(path.join(__dirname, 'static/account.js'), 'utf8');

class MockClassList {
  constructor(owner) {
    this.owner = owner;
  }
  _set() {
    return new Set((this.owner.className || '').split(/\s+/).filter(Boolean));
  }
  _write(set) {
    this.owner.className = [...set].join(' ');
  }
  add(...names) {
    const s = this._set();
    for (const n of names) s.add(n);
    this._write(s);
  }
  remove(...names) {
    const s = this._set();
    for (const n of names) s.delete(n);
    this._write(s);
  }
  contains(name) {
    return this._set().has(name);
  }
  toggle(name, force) {
    const s = this._set();
    const next = force === undefined ? !s.has(name) : !!force;
    if (next) s.add(name); else s.delete(name);
    this._write(s);
    return next;
  }
}

class MockElement {
  constructor(doc, tag = 'div', cls = '') {
    this.doc = doc;
    this.tagName = tag.toUpperCase();
    this.tag = tag.toLowerCase();
    this.className = cls;
    this.classList = new MockClassList(this);
    this.children = [];
    this.parentElement = null;
    this.listeners = new Map();
    this.attrs = new Map();
    this.textContent = '';
    this.value = '';
    this.hidden = false;
    this.disabled = false;
    this.type = '';
    this.colSpan = 1;
    this.onclick = null;
  }
  get isConnected() {
    let cur = this;
    while (cur) {
      if (cur === this.doc.body) return true;
      cur = cur.parentElement;
    }
    return false;
  }
  append(...items) {
    for (const item of items) {
      if (item && typeof item === 'object') {
        if (item.parentElement) item.remove();
        item.parentElement = this;
        this.children.push(item);
      }
    }
  }
  replaceChildren(...items) {
    for (const c of this.children) c.parentElement = null;
    this.children = [];
    this.append(...items);
  }
  after(...items) {
    if (!this.parentElement) throw new Error('cannot insert after detached element');
    const siblings = this.parentElement.children;
    const idx = siblings.indexOf(this);
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item.parentElement) item.remove();
      item.parentElement = this.parentElement;
      siblings.splice(idx + 1 + i, 0, item);
    }
  }
  remove() {
    if (!this.parentElement) return;
    const siblings = this.parentElement.children;
    const idx = siblings.indexOf(this);
    if (idx >= 0) siblings.splice(idx, 1);
    this.parentElement = null;
  }
  contains(node) {
    if (node === this) return true;
    for (const c of this.children) {
      if (c.contains(node)) return true;
    }
    return false;
  }
  addEventListener(name, fn) {
    if (!this.listeners.has(name)) this.listeners.set(name, []);
    this.listeners.get(name).push(fn);
  }
  removeEventListener(name, fn) {
    const list = this.listeners.get(name);
    if (!list) return;
    const idx = list.indexOf(fn);
    if (idx >= 0) list.splice(idx, 1);
  }
  dispatch(name, event = {}) {
    const e = { preventDefault() {}, ...event };
    if (name === 'click' && typeof this.onclick === 'function') this.onclick(e);
    for (const fn of [...(this.listeners.get(name) || [])]) fn(e);
  }
  click() {
    if (this.disabled) return;
    this.dispatch('click');
  }
  setAttribute(k, v) {
    this.attrs.set(k, String(v));
  }
  getAttribute(k) {
    return this.attrs.has(k) ? this.attrs.get(k) : null;
  }
  removeAttribute(k) {
    this.attrs.delete(k);
  }
  focus() {
    this.doc.activeElement = this;
  }
  findAll(pred, out = []) {
    for (const c of this.children) {
      if (pred(c)) out.push(c);
      c.findAll(pred, out);
    }
    return out;
  }
}

async function createFixture(overrides = {}) {
  const docListeners = new Map();
  const doc = {
    activeElement: null,
    body: null,
    addEventListener(name, fn) {
      if (!docListeners.has(name)) docListeners.set(name, []);
      docListeners.get(name).push(fn);
    },
    removeEventListener(name, fn) {
      const list = docListeners.get(name);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatch(name, event = {}) {
      const e = { preventDefault() {}, ...event };
      for (const fn of [...(docListeners.get(name) || [])]) fn(e);
    },
    querySelectorAll() { return []; },
    listenerCount(name) { return (docListeners.get(name) || []).length; },
  };
  doc.body = new MockElement(doc, 'body');

  const byId = new Map();
  const make = (tag, id, cls = '') => {
    const node = new MockElement(doc, tag, cls);
    if (id) {
      node.id = id;
      byId.set(id, node);
    }
    return node;
  };

  // Mirror the account.html structure for all 5 sections with confirmations.
  for (const id of ['keyIcon', 'tokIcon', 'pwIcon', 'suIcon', 'rsIcon', 'waIcon', 'who', 'pwUser', 'noSecret', 'keyMeta', 'scopeAdminOpt', 'tokMeta', 'tokens', 'fresh', 'freshTok', 'freshCmd', 'tokErr', 'suMeta', 'suErr', 'signupsBox', 'resetBox', 'rsFresh', 'rsMsg', 'rsPw', 'rsErr', 'pwForm', 'pwOld', 'pwNew', 'pwAgain', 'pwErr', 'pwOk', 'logout', 'tokForm', 'label', 'waStatus', 'waMeta', 'waQR', 'waErr']) {
    doc.body.append(make('div', id));
  }

  const keyCard = make('div', '', 'form');
  const keyForm = make('form', 'keyForm', 'row');
  keyForm.append(make('input', 'key'), make('button', 'keyClear', 'btn'));
  keyCard.append(keyForm, make('p', 'keyErr', 'err'));
  doc.body.append(keyCard);

  const rsCard = make('div', '', 'form');
  const rsForm = make('form', 'rsForm', 'row');
  rsForm.append(make('input', 'rsName'), make('button', 'rsGo', 'btn primary'));
  rsCard.append(rsForm);
  doc.body.append(rsCard);

  const waCard = make('div', '', 'form');
  const waActions = make('div', '', 'actions');
  waActions.append(make('button', 'waLink', 'btn primary'), make('button', 'waUnlink', 'btn'));
  waCard.append(waActions);
  doc.body.append(waCard);

  const tokTable = make('table');
  const tokBody = make('tbody', 'tokBody');
  tokTable.append(tokBody);
  doc.body.append(tokTable);

  const suTable = make('table');
  const suBody = make('tbody', 'suBody');
  suTable.append(suBody);
  doc.body.append(suTable);

  const state = {
    me: { name: 'asha', role: 'admin', can_store_keys: true, mess_key_set: true, mcp_url: 'https://messwa.example/mcp' },
    tokens: [
      { id: 1, label: 'laptop', prefix: 'msw_8a3f', scopes: ['read', 'sell'], created_at: '2026-12-20T09:15:00Z', last_used: '2026-12-29T18:40:00Z', revoked: false },
      { id: 2, label: '<img src=x>', prefix: 'msw_2b4d', scopes: ['read'], created_at: '2026-12-21T09:15:00Z', last_used: '', revoked: false },
    ],
    signups: [
      { name: 'kabir', status: 'requested', since: '2026-12-29T20:10:00Z', mess_key_set: false },
    ],
    wa: { linked: true, connected: true, pairing: false, qr: '' },
    sent: [],
    fetched: [],
    eventSources: [],
  };

  class MockEventSource {
    constructor(url) {
      this.url = url;
      this.listeners = new Map();
      state.eventSources.push(this);
    }
    addEventListener(name, fn) {
      if (!this.listeners.has(name)) this.listeners.set(name, []);
      this.listeners.get(name).push(fn);
    }
    emit(name, event = {}) {
      for (const fn of [...(this.listeners.get(name) || [])]) fn(event);
    }
  }

  const defaultSend = async (method, url, body) => {
    state.sent.push({ method, url, body });
    if (method === 'DELETE' && url === 'api/mess-key') state.me.mess_key_set = false;
    if (method === 'DELETE' && url === 'api/whatsapp') state.wa = { linked: false, connected: false, pairing: false, qr: '' };
    if (method === 'POST' && url.endsWith('/reset-password')) return { name: 'kabir', password: 'temp-password-123' };
    return {};
  };

  const defaultFetch = async (url) => {
    state.fetched.push(url);
    if (url === 'api/mcp-tokens') return { ok: true, status: 200, json: async () => state.tokens.map((t) => ({ ...t })) };
    if (url === 'api/signups') return { ok: true, status: 200, json: async () => state.signups.map((u) => ({ ...u })) };
    if (url === 'api/whatsapp') return { ok: true, status: 200, json: async () => ({ ...state.wa }) };
    return { ok: true, status: 200, json: async () => ({}) };
  };

  const ctx = vm.createContext({
    document: doc,
    EventSource: MockEventSource,
    $: (id) => {
      if (!byId.has(id)) doc.body.append(make('div', id));
      return byId.get(id);
    },
    el: (tag, cls, text) => {
      const node = new MockElement(doc, tag, cls);
      if (text != null) node.textContent = text;
      return node;
    },
    svgEl: () => new MockElement(doc, 'svg'),
    icon: () => '',
    mePromise: null,
    me: async () => ({ ...state.me }),
    toLogin: () => {},
    signOut: () => {},
    httpError: (status, fallback) => fallback || `HTTP ${status}`,
    plainError: (err, fallback) => (err instanceof Error ? err : new Error(String(err || fallback || 'error'))),
    parseJSON: async (r) => r.json(),
    send: overrides.send ? (...args) => overrides.send(...args, state) : defaultSend,
    fetch: overrides.fetch ? (...args) => overrides.fetch(...args, state, defaultFetch) : defaultFetch,
    setInterval,
    clearInterval,
    confirm: () => { throw new Error('window.confirm must never be called'); },
  });

  vm.runInContext(accountSrc, ctx);
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  const findPanels = () => doc.body.findAll((n) => n.classList.contains('inline-confirm'));
  const findButtons = (panel) => panel.findAll((n) => n.tag === 'button');
  return { doc, byId, state, ctx, findPanels, findButtons };
}

test('account.js does not call window.confirm()', () => {
  assert.doesNotMatch(accountSrc, /\bconfirm\s*\(/);
});

test('key removal confirms inline, supports Cancel and Confirm, and restores focus', async () => {
  const f = await createFixture();
  const trigger = f.byId.get('keyClear');

  trigger.click();
  const panels = f.findPanels();
  assert.equal(panels.length, 1);
  assert.equal(trigger.getAttribute('aria-expanded'), 'true');
  assert.equal(
    panels[0].children[0].textContent,
    'Remove your saved mess API key? Your meals page and the portal MCP tools stop working until you add one again.'
  );
  const [confirmBtn, cancelBtn] = f.findButtons(panels[0]);
  assert.equal(confirmBtn.textContent, 'Remove key');
  assert.equal(cancelBtn.textContent, 'Cancel');
  assert.equal(f.doc.activeElement, cancelBtn);

  // Cancel closes the panel and restores focus without sending DELETE.
  cancelBtn.click();
  assert.equal(f.findPanels().length, 0);
  assert.equal(trigger.getAttribute('aria-expanded'), null);
  assert.equal(f.doc.activeElement, trigger);
  assert.equal(f.state.sent.length, 0);
  assert.equal(f.doc.listenerCount('keydown'), 0);

  // Re-open and confirm executes DELETE api/mess-key.
  trigger.click();
  const [confirmBtn2] = f.findButtons(f.findPanels()[0]);
  confirmBtn2.click();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(f.state.sent.length, 1);
  assert.deepEqual(f.state.sent[0], { method: 'DELETE', url: 'api/mess-key', body: undefined });
  assert.equal(f.findPanels().length, 0);
});

test('Escape dismisses the open inline confirmation and returns focus to trigger', async () => {
  const f = await createFixture();
  const trigger = f.byId.get('waUnlink');

  trigger.click();
  assert.equal(f.findPanels().length, 1);
  assert.equal(f.findPanels()[0].children[0].textContent, 'Unlink your WhatsApp? Your running sales will stop.');

  f.doc.dispatch('keydown', { key: 'Escape' });
  assert.equal(f.findPanels().length, 0);
  assert.equal(f.doc.activeElement, trigger);
  assert.equal(f.doc.listenerCount('keydown'), 0);
  assert.equal(f.state.sent.length, 0);
});

test('opening a second inline confirmation closes the first cleanly', async () => {
  const f = await createFixture();
  const keyClear = f.byId.get('keyClear');
  const waUnlink = f.byId.get('waUnlink');

  keyClear.click();
  assert.equal(f.findPanels().length, 1);
  assert.equal(keyClear.getAttribute('aria-expanded'), 'true');

  waUnlink.click();
  const panels = f.findPanels();
  assert.equal(panels.length, 1);
  assert.equal(keyClear.getAttribute('aria-expanded'), null);
  assert.equal(waUnlink.getAttribute('aria-expanded'), 'true');
  assert.equal(panels[0].children[0].textContent, 'Unlink your WhatsApp? Your running sales will stop.');
  assert.equal(f.doc.listenerCount('keydown'), 1);
});

test('table rows insert a full-width confirm-row and clean up on re-render', async () => {
  const f = await createFixture();
  const tokBody = f.byId.get('tokBody');
  const revokeButtons = tokBody.findAll((n) => n.tag === 'button' && n.textContent === 'Revoke');
  assert.equal(revokeButtons.length, 2);

  // Trigger the second token whose label contains HTML characters to verify plain text rendering.
  revokeButtons[1].click();
  assert.equal(tokBody.children.length, 3);
  assert.equal(tokBody.children[1].classList.contains('confirm-open'), true);
  const confirmRow = tokBody.children[2];
  assert.equal(confirmRow.tag, 'tr');
  assert.equal(confirmRow.classList.contains('confirm-row'), true);
  assert.equal(confirmRow.children[0].colSpan, 5);
  assert.equal(
    confirmRow.children[0].children[0].children[0].textContent,
    'Revoke "<img src=x>"? Agents using it lose access right away.'
  );

  // Re-rendering tokens clears the stale confirmation and keydown listener.
  await vm.runInContext('loadTokens()', f.ctx);
  assert.equal(f.findPanels().length, 0);
  assert.equal(f.doc.listenerCount('keydown'), 0);

  // Sign-up decline inserts a 3-column confirm-row and posts on confirm.
  const suBody = f.byId.get('suBody');
  const declineBtn = suBody.findAll((n) => n.tag === 'button' && n.textContent === 'Decline')[0];
  declineBtn.click();
  assert.equal(suBody.children.length, 2);
  assert.equal(suBody.children[1].classList.contains('confirm-row'), true);
  assert.equal(suBody.children[1].children[0].colSpan, 3);
  assert.equal(
    suBody.children[1].children[0].children[0].children[0].textContent,
    "Decline kabir? They won't be able to ask again."
  );
  const [confirmDecline] = f.findButtons(f.findPanels()[0]);
  confirmDecline.click();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(f.state.sent[0], { method: 'POST', url: 'api/signups/kabir/decline', body: undefined });
});

test('confirm and cancel buttons disable while request is running to prevent double submit', async () => {
  let resolveSend;
  const calls = [];
  const f = await createFixture({
    send: (method, url) => {
      calls.push({ method, url });
      return new Promise((resolve) => { resolveSend = resolve; });
    },
  });

  const rsName = f.byId.get('rsName');
  rsName.value = 'kabir';
  f.byId.get('rsForm').dispatch('submit');
  const panel = f.findPanels()[0];
  assert.equal(panel.children[0].textContent, 'Reset the password for kabir? Their old one stops working right away.');

  const [confirmBtn, cancelBtn] = f.findButtons(panel);
  confirmBtn.click();
  assert.equal(confirmBtn.disabled, true);
  assert.equal(cancelBtn.disabled, true);

  // Clicking again or pressing Escape while busy does nothing.
  confirmBtn.dispatch('click');
  f.doc.dispatch('keydown', { key: 'Escape' });
  assert.equal(calls.length, 1);
  assert.equal(f.findPanels().length, 1);

  resolveSend({ name: 'kabir', password: 'temp-password-123' });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(f.findPanels().length, 0);
  assert.equal(f.byId.get('rsPw').textContent, 'temp-password-123');
});

test('editing reset password username closes stale confirmation', async () => {
  const f = await createFixture();
  const rsName = f.byId.get('rsName');
  rsName.value = 'kabir';
  f.byId.get('rsForm').dispatch('submit');
  assert.equal(f.findPanels().length, 1);

  rsName.value = 'rohan';
  rsName.dispatch('input');
  assert.equal(f.findPanels().length, 0);
});

test('inline confirmation links its warning text via aria-labelledby', async () => {
  const f = await createFixture();
  f.byId.get('keyClear').click();
  const panel = f.findPanels()[0];
  const msg = panel.children[0];
  assert.equal(msg.classList.contains('inline-confirm-msg'), true);
  assert.ok(msg.id, 'warning message should have an id');
  assert.equal(panel.getAttribute('role'), 'group');
  assert.equal(panel.getAttribute('aria-labelledby'), msg.id);
  assert.equal(panel.getAttribute('aria-label'), null);
});

test('failed confirmed action restores focus to the triggering button', async () => {
  const f = await createFixture({
    send: async () => { throw new Error('network down'); },
  });
  const trigger = f.byId.get('keyClear');
  trigger.click();
  const [confirmBtn] = f.findButtons(f.findPanels()[0]);
  // Focus moves to the confirm button (or falls back to document.body once disabled).
  confirmBtn.focus();
  confirmBtn.click();
  f.doc.activeElement = f.doc.body;
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  assert.equal(f.findPanels().length, 0);
  assert.equal(f.byId.get('keyErr').textContent, 'network down');
  assert.equal(f.doc.activeElement, trigger);
});

test('sibling Approve button is disabled while Decline confirmation is open and restored on Cancel', async () => {
  const f = await createFixture();
  const suBody = f.byId.get('suBody');
  const approveBtn = suBody.findAll((n) => n.tag === 'button' && n.textContent === 'Approve')[0];
  const declineBtn = suBody.findAll((n) => n.tag === 'button' && n.textContent === 'Decline')[0];

  assert.equal(approveBtn.disabled, false);
  declineBtn.click();
  assert.equal(approveBtn.disabled, true);

  // Clicking disabled Approve sends nothing.
  approveBtn.click();
  assert.equal(f.state.sent.length, 0);

  // Cancelling re-enables Approve and restores focus to Decline.
  const [, cancelBtn] = f.findButtons(f.findPanels()[0]);
  cancelBtn.click();
  assert.equal(approveBtn.disabled, false);
  assert.equal(f.doc.activeElement, declineBtn);
});

test('editing rsName or submitting keyForm does not dismiss an in-flight busy confirmation', async () => {
  let resolveReset;
  let resolveKeyDelete;
  const calls = [];
  const f = await createFixture({
    send: (method, url) => {
      calls.push({ method, url });
      if (url.endsWith('/reset-password')) {
        return new Promise((resolve) => { resolveReset = resolve; });
      }
      if (method === 'DELETE' && url === 'api/mess-key') {
        return new Promise((resolve) => { resolveKeyDelete = resolve; });
      }
      return Promise.resolve({});
    },
  });

  // 1. Busy reset-password confirmation survives #rsName input and #rsForm resubmit.
  const rsName = f.byId.get('rsName');
  rsName.value = 'kabir';
  f.byId.get('rsForm').dispatch('submit');
  const [rsConfirm] = f.findButtons(f.findPanels()[0]);
  rsConfirm.click();

  rsName.value = 'rohan';
  rsName.dispatch('input');
  f.byId.get('rsForm').dispatch('submit');
  assert.equal(f.findPanels().length, 1);
  assert.equal(calls.length, 1);

  resolveReset({ name: 'kabir', password: 'temp-password-123' });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(f.findPanels().length, 0);

  // 2. Busy key-removal confirmation blocks overlapping #keyForm PUT submit.
  f.byId.get('keyClear').click();
  const [keyConfirm] = f.findButtons(f.findPanels()[0]);
  keyConfirm.click();

  f.byId.get('key').value = 'new-key-value';
  f.byId.get('keyForm').dispatch('submit');
  assert.equal(f.findPanels().length, 1);
  assert.equal(calls.filter((c) => c.method === 'PUT' && c.url === 'api/mess-key').length, 0);

  resolveKeyDelete({});
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(f.findPanels().length, 0);
});

test('external loadSignups during busy Decline defers reload until settled', async () => {
  let rejectDecline;
  const calls = [];
  const f = await createFixture({
    send: (method, url) => {
      calls.push({ method, url });
      return new Promise((_, reject) => { rejectDecline = reject; });
    },
  });

  const suBody = f.byId.get('suBody');
  const approveBtn = suBody.findAll((n) => n.tag === 'button' && n.textContent === 'Approve')[0];
  const declineBtn = suBody.findAll((n) => n.tag === 'button' && n.textContent === 'Decline')[0];

  declineBtn.click();
  const [confirmBtn, cancelBtn] = f.findButtons(f.findPanels()[0]);
  confirmBtn.click();
  assert.equal(approveBtn.disabled, true);
  assert.equal(confirmBtn.disabled, true);
  assert.equal(cancelBtn.disabled, true);

  // An SSE account event arrives while the Decline POST is still in flight.
  const fetchedBefore = f.state.fetched.filter((u) => u === 'api/signups').length;
  f.state.signups = [
    { name: 'kabir', status: 'requested', since: '2026-12-29T20:10:00Z', mess_key_set: false },
    { name: 'mira', status: 'requested', since: '2026-12-30T08:00:00Z', mess_key_set: false },
  ];
  f.state.eventSources[0].emit('account');
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  // Panel must stay intact, buttons stay locked, and no mid-flight fetch or rebuild occurred.
  assert.equal(f.findPanels().length, 1);
  assert.equal(approveBtn.disabled, true);
  assert.equal(confirmBtn.disabled, true);
  assert.equal(f.state.fetched.filter((u) => u === 'api/signups').length, fetchedBefore);
  assert.equal(calls.length, 1);

  // Once the Decline settles (even on error), the deferred reload runs and refreshes the table.
  rejectDecline(new Error('temporary error'));
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  assert.equal(f.findPanels().length, 0);
  assert.equal(f.byId.get('suErr').textContent, 'temporary error');
  assert.equal(f.state.fetched.filter((u) => u === 'api/signups').length, fetchedBefore + 1);
  assert.equal(suBody.children.length, 2);
  assert.equal(suBody.children[1].children[0].textContent, 'mira');
});

test('external loadTokens during busy Revoke defers reload and prevents second DELETE', async () => {
  let resolveRevoke;
  let resolveEarlyFetch;
  let interceptNextTokensFetch = false;
  const calls = [];
  const f = await createFixture({
    send: (method, url) => {
      calls.push({ method, url });
      return new Promise((resolve) => { resolveRevoke = resolve; });
    },
    fetch: (url, opts, state, fallback) => {
      if (url === 'api/mcp-tokens' && interceptNextTokensFetch) {
        interceptNextTokensFetch = false;
        state.fetched.push(url);
        return new Promise((resolve) => {
          resolveEarlyFetch = () => resolve({
            ok: true,
            status: 200,
            json: async () => state.tokens.map((t) => ({ ...t })),
          });
        });
      }
      return fallback(url);
    },
  });

  const tokBody = f.byId.get('tokBody');

  // Start an external loadTokens() before clicking confirm so its fetch resolves mid-flight.
  interceptNextTokensFetch = true;
  const earlyReload = vm.runInContext('loadTokens()', f.ctx);

  const revokeBtn = tokBody.findAll((n) => n.tag === 'button' && n.textContent === 'Revoke')[0];
  revokeBtn.click();
  const [confirmBtn, cancelBtn] = f.findButtons(f.findPanels()[0]);
  confirmBtn.click();

  // Both the earlier fetch resolving AND a new external loadTokens() must not tear down the busy panel.
  resolveEarlyFetch();
  await earlyReload;
  await vm.runInContext('loadTokens()', f.ctx);

  assert.equal(f.findPanels().length, 1);
  assert.equal(confirmBtn.disabled, true);
  assert.equal(cancelBtn.disabled, true);
  confirmBtn.dispatch('click');
  assert.equal(calls.length, 1);

  // Settle the DELETE and verify the table refreshes cleanly with the revoked token.
  f.state.tokens[0].revoked = true;
  resolveRevoke({});
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  assert.equal(f.findPanels().length, 0);
  assert.equal(f.doc.listenerCount('keydown'), 0);
  assert.equal(tokBody.children[0].classList.contains('revoked'), true);
});
