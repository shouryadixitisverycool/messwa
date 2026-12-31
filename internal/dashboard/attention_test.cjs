const { test } = require('node:test');
const assert = require('node:assert/strict');
const A = require('./static/attention.js');

const makeTarget = (matched) => ({
  closest: (sel) => (matched && sel.includes(matched) ? {} : null),
});

const makeGo = (href, hasHandler = false) => ({
  href,
  onclick: hasHandler ? () => {} : null,
  clicks: 0,
  click() { this.clicks++; },
});

test('attnRowClick triggers primary action on plain row body click', () => {
  const go = makeGo('sales.html#recurring-rule=4');
  assert.equal(A.attnRowClick({ button: 0, target: makeTarget(null) }, go, { getSelection: () => '' }), true);
  assert.equal(go.clicks, 1);
});

test('attnRowClick ignores interactive descendants so links and DONE stay independent', () => {
  const go = makeGo('sales.html#recurring-rule=4');
  for (const tag of ['a', 'button', 'input', 'select', 'textarea', 'summary', 'label']) {
    assert.equal(A.attnRowClick({ button: 0, target: makeTarget(tag) }, go, { getSelection: () => '' }), false);
  }
  assert.equal(go.clicks, 0);
});

test('attnRowClick ignores non-primary buttons, defaultPrevented, and selected text', () => {
  const go = makeGo('account.html');
  assert.equal(A.attnRowClick({ button: 1, target: makeTarget(null) }, go, { getSelection: () => '' }), false);
  assert.equal(A.attnRowClick({ button: 2, target: makeTarget(null) }, go, { getSelection: () => '' }), false);
  assert.equal(A.attnRowClick({ button: 0, defaultPrevented: true, target: makeTarget(null) }, go, { getSelection: () => '' }), false);
  assert.equal(A.attnRowClick({ button: 0, target: makeTarget(null) }, go, { getSelection: () => 'selected text' }), false);
  assert.equal(go.clicks, 0);
});

test('attnRowClick respects modifier keys on plain href links and skips modified JS handlers', () => {
  const plain = makeGo('sales.html#attention-meal=2026-12-30%7Clunch', false);
  const opened = [];
  const opts = { getSelection: () => '', open: (u) => opened.push(u) };

  assert.equal(A.attnRowClick({ button: 0, ctrlKey: true, target: makeTarget(null) }, plain, opts), true);
  assert.equal(A.attnRowClick({ button: 0, metaKey: true, target: makeTarget(null) }, plain, opts), true);
  assert.equal(A.attnRowClick({ button: 0, shiftKey: true, target: makeTarget(null) }, plain, opts), true);
  assert.equal(opened.length, 3);
  assert.equal(plain.clicks, 0);

  // Alt-click is ignored.
  assert.equal(A.attnRowClick({ button: 0, altKey: true, target: makeTarget(null) }, plain, opts), false);
  assert.equal(opened.length, 3);

  // In-page JS handler (OPEN SALE) ignores modified clicks and runs on plain click.
  const handled = makeGo('./#attention-sale=42', true);
  assert.equal(A.attnRowClick({ button: 0, ctrlKey: true, target: makeTarget(null) }, handled, opts), false);
  assert.equal(handled.clicks, 0);
  assert.equal(A.attnRowClick({ button: 0, target: makeTarget(null) }, handled, opts), true);
  assert.equal(handled.clicks, 1);
});
