const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const vm = require('vm');

// common.js touches the DOM as it loads, so extract the pure error helpers.
const src = fs.readFileSync(require.resolve('./static/common.js'), 'utf8');
const body = src.slice(src.indexOf('// ERRHELPERS-START'), src.indexOf('// ERRHELPERS-END'));
const ctx = vm.createContext({});
vm.runInContext(body + '\nthis.httpError = httpError; this.plainError = plainError; this.parseJSON = parseJSON;', ctx);
const { httpError, plainError, parseJSON } = ctx;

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
  assert.equal(plainError(new TypeError('fetch failed')).message, expected);
  assert.equal(plainError(new TypeError('NetworkError when attempting to fetch resource.')).message, expected);
  assert.equal(plainError(new TypeError('The Internet connection appears to be offline.')).message, expected);
  assert.equal(plainError(new Error('Failed to fetch')).message, expected);
  assert.equal(plainError(new Error('Load failed')).message, expected);
});

test('plainError leaves programming TypeErrors, server messages, and AbortErrors intact', () => {
  const typeErr = new TypeError("Cannot read properties of undefined (reading 'filter')");
  assert.equal(plainError(typeErr).message, typeErr.message);

  const serverNetErr = new Error("the mess portal didn't accept that key: network error 503");
  assert.equal(plainError(serverNetErr).message, serverNetErr.message);

  const abortErr = Object.assign(new Error('The operation was aborted.'), { name: 'AbortError' });
  const out = plainError(abortErr);
  assert.equal(out, abortErr);
  assert.equal(out.name, 'AbortError');
});

test('plainError keeps server messages and uses fallback when empty', () => {
  assert.equal(plainError(new Error('That name is already taken.')).message, 'That name is already taken.');
  assert.equal(plainError(new Error(''), "Couldn't load settings.").message, "Couldn't load settings.");
  assert.equal(plainError(null).message, "Couldn't complete that request. Try again.");
});

test('parseJSON parses valid replies and turns bad JSON or dropped bodies into plain errors', async () => {
  assert.deepEqual(await parseJSON({ json: async () => ({ ok: true }) }), { ok: true });
  await assert.rejects(
    () => parseJSON({ json: async () => { throw new SyntaxError('Unexpected token <'); } }),
    { message: "Couldn't read the server's reply. Try again." },
  );
  await assert.rejects(
    () => parseJSON({ json: async () => { throw new SyntaxError('Unexpected end of JSON input'); } }, "Couldn't load settings."),
    { message: "Couldn't load settings." },
  );
  await assert.rejects(
    () => parseJSON({ json: async () => { throw new TypeError('Failed to fetch'); } }),
    { message: "Couldn't reach the server. Check your connection and try again." },
  );
});
