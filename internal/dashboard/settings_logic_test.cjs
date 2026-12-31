// Run with node --test internal/dashboard/settings_logic_test.cjs.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const L = require('./static/settings-logic.js');

const flags = (blank, name) => ({ 'sell.accept_unreadable_payments': blank, 'sell.payee_name': name });

test('trust stop reads the flags', () => {
  assert.equal(L.trustStop(flags(true, '')), 0);
  assert.equal(L.trustStop(flags(false, '')), 1);
  assert.equal(L.trustStop(flags(false, 'Asha Rao')), 2);
  assert.equal(L.trustStop(flags(false, '   ')), 1);
  // A blank notice counting with a name set is no stop; the page keeps it.
  assert.equal(L.trustStop(flags(true, 'Asha Rao')), null);
});

test('trust patch round-trips every stop', () => {
  for (const stop of [0, 1, 2]) {
    const v = L.trustPatch(stop, ' Asha Rao ');
    assert.equal(L.trustStop(v), stop);
  }
  assert.deepEqual(L.trustPatch(0, 'Asha'), flags(true, ''));
  assert.deepEqual(L.trustPatch(1, 'Asha'), flags(false, ''));
  assert.deepEqual(L.trustPatch(2, ' Asha '), flags(false, 'Asha'));
  // Stop 2 without a name falls back to stop 1 until one is typed.
  assert.equal(L.trustStop(L.trustPatch(2, '')), 1);
  // The slider never touches WhatsApp Pay notices with no amount.
  assert.ok(!('sell.accept_truncated_payments' in L.trustPatch(0, 'x')));
});

test('list_at snaps to 5 minutes inside its range', () => {
  assert.equal(L.listAtFromFrac(0), L.LIST_AT_MIN);
  assert.equal(L.listAtFromFrac(1), L.LIST_AT_MAX);
  assert.equal(L.listAtFromFrac(L.stripFrac(0)), 0);
  assert.equal(L.listAtFromFrac(L.stripFrac(-15 * 60 + 100)), -15 * 60);
  for (let f = 0; f <= 1; f += 0.013) assert.equal(Math.abs(L.listAtFromFrac(f) % 300), 0);
});

test('list_at words', () => {
  assert.equal(L.listAtWords(0), 'as it starts');
  assert.equal(L.listAtWords(-900), '15 min before it starts');
  assert.equal(L.listAtWords(5400), '1h 30m after it starts');
  assert.equal(L.listAtWords(3600), '1h after it starts');
});

test('smart haggle line falls to the floor at the end', () => {
  const pts = L.haggleLine(true);
  assert.equal(pts[0][1], pts[10][1]);
  assert.ok(pts.at(-1)[1] < 0.15);
  for (let i = 1; i < pts.length; i++) assert.ok(pts[i][1] <= pts[i - 1][1]);
  assert.match(L.sparkPath(pts, 100, 20), /^M0\.0 /);
});

test('groups blank', () => {
  assert.equal(L.groupsWords({ 'sell.group_count': 0, 'sell.groups': [] }, []), 'no group yet');
  assert.equal(L.groupsWords({ 'sell.group_count': 0, 'sell.groups': ['a'] }, ['Hostel 5']), 'Hostel 5');
  assert.equal(L.groupsWords({ 'sell.group_count': 0, 'sell.groups': ['a', 'b', 'c'] }, ['A', 'B', 'C']), '3 groups');
  assert.equal(L.groupsWords({ 'sell.group_count': 2, 'sell.groups': [] }, ['A', 'B', 'C']), '2 groups');
  assert.equal(L.groupsWords({ 'sell.group_count': 1, 'sell.groups': [] }, ['A', 'B']), '1 group');
});

test('insert token and wrap optional', () => {
  assert.deepEqual(L.insertToken('its ', 4, 4, '{price}'), { text: 'its {price}', caret: 11 });
  assert.deepEqual(L.insertToken('ab', 1, 2, '{x}'), { text: 'a{x}', caret: 4 });
  assert.deepEqual(L.wrapOptional('its 35, for tmrw', 6, 16), { text: 'its 35[, for tmrw]', caret: 18 });
  assert.deepEqual(L.wrapOptional('its', 3, 3), { text: 'its[]', caret: 4 });
  // Inside an open [ it does nothing, so [ ] never nests.
  assert.equal(L.wrapOptional('a [b c', 4, 5).text, 'a [b c');
  // Nor around text that already has a bracket.
  assert.equal(L.wrapOptional('its {price}[, for {day}]', 0, 24).text, 'its {price}[, for {day}]');
});

test('variant checks keep required and optional rules', () => {
  const W = { max_parts: 3, max_len: 300 };
  const slot = { uses: ['price', 'day'], required: ['price'] };
  assert.deepEqual(L.checkVariant(slot, ['its {price}[, for {day}]'], W), []);
  assert.ok(L.checkVariant(slot, ['its [cheap'], W).includes('has a [ without its ]'));
  assert.ok(L.checkVariant(slot, ['hello'], W).includes('needs {price} so the buyer sees it'));
  assert.ok(L.checkVariant(slot, ['{nope} {price}'], W).includes("{nope} isn't available here"));
  assert.equal(L.fill('its {price}[, for {day}]', { price: '35', day: '' }), 'its 35');
  assert.equal(L.fill('its {price}[, for {day}]', { price: '35', day: 'tmrw' }), 'its 35, for tmrw');
});

test('showErr docks save errors inside the sticky save bar when main is visible and uses #err on load errors', () => {
  const fs = require('node:fs');
  const path = require('node:path');
  const vm = require('node:vm');
  const mk = (hidden = false) => {
    const classes = new Set();
    return {
      hidden,
      textContent: '',
      classList: {
        toggle(c, on) { if (on) classes.add(c); else classes.delete(c); },
        contains(c) { return classes.has(c); },
      },
    };
  };
  const nodes = { main: mk(true), save: mk(false), saveErr: mk(true), err: mk(true), saveTxt: { replaceChildren() {} }, undo: { disabled: false }, saveBtn: { disabled: false } };
  const ctx = vm.createContext({ $: (id) => nodes[id], el: (t, c, txt) => ({ t, c, txt }), matchMedia: () => ({ matches: false }) });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'static/settings-kit.js'), 'utf8') + '\nthis.showErr = showErr; this.paintSave = paintSave; this.setD = (v) => { D = v; draft = clone(v.values); }; this.setDraft = (k, v) => { draft[k] = v; };', ctx);

  // Page load error while #main is hidden goes to #err, not #saveErr.
  ctx.showErr(new Error('load failed'));
  assert.equal(nodes.err.hidden, false);
  assert.equal(nodes.err.textContent, 'load failed');
  assert.equal(nodes.saveErr.hidden, true);
  assert.equal(nodes.save.classList.contains('has-err'), false);

  // Once #main is visible, save errors dock inside the sticky .save bar.
  nodes.main.hidden = false;
  ctx.showErr(new Error('Fix opening quote first'));
  assert.equal(nodes.saveErr.hidden, false);
  assert.equal(nodes.saveErr.textContent, 'Fix opening quote first');
  assert.equal(nodes.save.classList.contains('has-err'), true);
  assert.equal(nodes.err.hidden, true);
  assert.equal(nodes.err.textContent, '');

  // Manually reverting edits back to clean clears the docked error via paintSave().
  ctx.setD({ values: { a: 'ok' }, defaults: { a: 'ok' } });
  ctx.setDraft('a', 'bad');
  ctx.paintSave();
  assert.equal(nodes.saveErr.hidden, false);
  ctx.setDraft('a', 'ok');
  ctx.paintSave();
  assert.equal(nodes.saveErr.hidden, true);
  assert.equal(nodes.saveErr.textContent, '');
  assert.equal(nodes.save.classList.contains('has-err'), false);

  // Clearing explicitly with null resets both error containers.
  ctx.showErr(new Error('still dirty'));
  ctx.showErr(null);
  assert.equal(nodes.saveErr.hidden, true);
  assert.equal(nodes.saveErr.textContent, '');
  assert.equal(nodes.save.classList.contains('has-err'), false);
  assert.equal(nodes.err.hidden, true);
  assert.equal(nodes.err.textContent, '');
});
