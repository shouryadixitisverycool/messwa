const { test } = require('node:test');
const assert = require('node:assert/strict');
const { pushState, b64urlBytes, sameKey, minutes, quietSpans, changedValues, NOTIFY_KINDS } = require('./static/notify.js');
const { attentionTitle, dotFavicon } = require('./static/badge.js');
const { pushView } = require('./static/sw.js');

test('the push switch follows support, permission and subscription', () => {
  const base = { supported: true, ios: false, standalone: false, permission: 'default', subscribed: false };
  assert.equal(pushState(base), 'off');
  assert.equal(pushState({ ...base, permission: 'granted', subscribed: true }), 'on');
  assert.equal(pushState({ ...base, permission: 'default', subscribed: true }), 'off');
  assert.equal(pushState({ ...base, permission: 'denied', subscribed: true }), 'blocked');
  assert.equal(pushState({ ...base, supported: false }), 'unsupported');
  assert.equal(pushState({ ...base, supported: false, ios: true }), 'install');
  assert.equal(pushState({ ...base, supported: false, ios: true, standalone: true }), 'unsupported');
});

test('VAPID keys decode from base64url and compare to a subscription', () => {
  const key = Buffer.from([251, 255, 0, 1, 2, 62, 63]).toString('base64url');
  assert.deepEqual([...b64urlBytes(key)], [251, 255, 0, 1, 2, 62, 63]);
  assert.ok(sameKey(new Uint8Array([251, 255, 0, 1, 2, 62, 63]).buffer, key));
  assert.ok(!sameKey(new Uint8Array([251, 255, 0, 1, 2, 62]).buffer, key));
  assert.ok(!sameKey(null, key));
});

test('quiet hours draw on a day bar, split at midnight', () => {
  assert.equal(minutes('07:30'), 450);
  assert.equal(minutes('24:00'), null);
  assert.equal(minutes(''), null);
  assert.deepEqual(quietSpans('13:00', '14:00'), [[54.17, 4.17]]);
  assert.deepEqual(quietSpans('23:00', '07:00'), [[0, 29.17], [95.83, 4.17]]);
  assert.deepEqual(quietSpans('22:00', '00:00'), [[91.67, 8.33]]);
  assert.deepEqual(quietSpans('08:00', '08:00'), []);
  assert.deepEqual(quietSpans('', '07:00'), []);
});

test('a card save keeps every other saved value', () => {
  const state = { values: { a: 1, b: [1, 2], 'alerts.whatsapp': false }, defaults: { a: 1, b: [1], 'alerts.whatsapp': false } };
  assert.deepEqual(changedValues(state, { 'alerts.whatsapp': true }), { b: [1, 2], 'alerts.whatsapp': true });
  assert.deepEqual(changedValues(state, { b: [1] }), {});
});

test('every alert kind has a label and a colour', () => {
  for (const [k, label, tone] of NOTIFY_KINDS) {
    assert.ok(k && label);
    assert.ok(tone === 'red' || tone === 'egg' || tone === 'green');
  }
  const kinds = NOTIFY_KINDS.map(([k]) => k);
  assert.ok(kinds.includes('sell_reminder') && kinds.includes('sold'));
});

test('the tab title counts open items', () => {
  assert.equal(attentionTitle('Settings', 1), '(1) Settings');
  assert.equal(attentionTitle('(1) Settings', 3), '(3) Settings');
  assert.equal(attentionTitle('(3) Settings', 0), 'Settings');
  assert.equal(attentionTitle('(99+) Settings', 140), '(99+) Settings');
  assert.equal(attentionTitle('Settings', undefined), 'Settings');
});

test('the favicon gets a red dot', () => {
  const out = dotFavicon('<svg viewBox="0 0 12 12"><path d="M0 0"/></svg>\n');
  assert.match(out, /<path d="M0 0"\/><circle [^>]+fill="#ff4d3d"[^>]*\/><\/svg>$/);
});

test('a silent push redraws its card without a sound', () => {
  const o = 'https://messwa.test/';
  const loud = pushView({ title: 'Lunch sold!', tag: 'sale:7' }, o).options;
  assert.equal(loud.renotify, true);
  assert.equal(loud.silent, false);
  const quiet = pushView({ title: 'Bidding war', tag: 'sale:7', silent: true }, o).options;
  assert.equal(quiet.tag, 'sale:7');
  assert.equal(quiet.renotify, false);
  assert.equal(quiet.silent, true);
  assert.equal(pushView({ silent: 'yes' }, o).options.silent, false);
});

test('a push opens only this dashboard', () => {
  const o = 'https://messwa.test/';
  const v = pushView({ title: 'Refund', body: 'Lunch', tag: 'refund-1', url: '#attn-refund-1', badge: 2, id: 'refund-1' }, o);
  assert.equal(v.title, 'Refund');
  assert.equal(v.options.data.url, o + '#attn-refund-1');
  assert.equal(pushView({ url: 'settings.html#notify' }, o).options.data.url, o + 'settings.html#notify');
  // Behind a path, links stay under it.
  const sub = 'https://host.test/messwa/';
  assert.equal(pushView({ url: '#attn-x' }, sub).options.data.url, sub + '#attn-x');
  assert.equal(pushView({ url: './' }, sub).options.data.url, sub);
  assert.equal(pushView({ url: '/other/' }, sub).options.data.url, sub);
  assert.equal(pushView({ url: '../x' }, sub).options.data.url, sub);
  assert.equal(v.options.tag, 'refund-1');
  assert.equal(v.badge, 2);
  assert.equal(pushView({ url: 'https://evil.test/x' }, o).options.data.url, o);
  assert.equal(pushView({ url: 'javascript:alert(1)' }, o).options.data.url, o);
  assert.equal(pushView({ url: '//evil.test/' }, o).options.data.url, o);
  const empty = pushView(null, o);
  assert.equal(empty.title, 'messwa');
  assert.equal(empty.badge, null);
  assert.equal(pushView({ badge: -1 }, o).badge, null);
  assert.equal(pushView({ badge: 0 }, o).badge, 0);
});

test('a stuck subscribe gives up with words, and errors read plainly', async () => {
  const { within, pushError } = require('./static/notify.js');
  await assert.rejects(within(new Promise(() => {}), 20, 'No answer.'), /No answer\./);
  assert.equal(await within(Promise.resolve(7), 20, 'x'), 7);
  assert.match(pushError({ name: 'NotAllowedError', message: 'Registration failed - permission denied' }), /Private windows/);
  assert.match(pushError({ name: 'AbortError' }), /didn't answer/);
  assert.equal(pushError(new Error('Push isn\'t set up on the server.')), 'Push isn\'t set up on the server.');
  assert.equal(pushError(null), 'Couldn\'t turn on push here.');
});
