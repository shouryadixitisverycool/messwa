const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const vm = require('vm');

// common.js touches the DOM as it loads, so extract the pure error helpers.
const src = fs.readFileSync(require.resolve('./static/common.js'), 'utf8');
const body = src.slice(src.indexOf('// ERRHELPERS-START'), src.indexOf('// ERRHELPERS-END'));
const ctx = vm.createContext({});
vm.runInContext(body + '\nthis.httpError = httpError; this.plainError = plainError;', ctx);
const { httpError, plainError } = ctx;

test('httpError translates HTTP status codes into plain words', () => {
  assert.equal(httpError(429), 'Too many requests. Wait a moment and try again.');
  assert.equal(httpError(500), 'The server hit an error. Try again in a moment.');
  assert.equal(httpError(502, 'Custom fallback.'), 'The server hit an error. Try again in a moment.');
  assert.equal(httpError(400, "Couldn't load settings."), "Couldn't load settings.");
  assert.equal(httpError(404), "Couldn't complete that request. Try again.");
});

test('plainError translates browser fetch failures across engines', () => {
  const expected = "Couldn't reach the server. Check your connection and try again.";
  assert.equal(plainError(new TypeError('Failed to fetch')).message, expected);
  assert.equal(plainError(new TypeError('Load failed')).message, expected);
  assert.equal(plainError(new Error('NetworkError when attempting to fetch resource.')).message, expected);
  assert.equal(plainError(new Error('Failed to fetch')).message, expected);
  assert.equal(plainError(new Error('Load failed')).message, expected);
});

test('plainError keeps server messages and uses fallback when empty', () => {
  assert.equal(plainError(new Error('That name is already taken.')).message, 'That name is already taken.');
  assert.equal(plainError(new Error(''), "Couldn't load settings.").message, "Couldn't load settings.");
  assert.equal(plainError(null).message, "Couldn't complete that request. Try again.");
});
