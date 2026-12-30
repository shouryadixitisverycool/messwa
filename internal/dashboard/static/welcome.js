'use strict';

// The welcome page is a chat with the bot. A new account saves its mess
// API key, links its WhatsApp, picks the groups to post in and how it
// sells, saves its UPI ID, and asks the admins for approval, each as an
// answer to the bot. chatPlan (welcome-plan.js) decides what the chat
// says from the server's state; this file loads that state, draws the
// chat and sends the answers. The server sends approved accounts on to
// the board.

const reduced = matchMedia('(prefers-reduced-motion: reduce)');

$('logo').append(svgEl(icon('coin')));
$('send').append(svgEl(pix([
  'x......',
  'xxx....',
  'xxxxx..',
  'xxxxxxx',
  'xxxxx..',
  'xxx....',
  'x......',
], { x: '#241703' })));
$('pick').append(svgEl(pix([
  '..xxx...',
  'xxxxxxxx',
  'xx...xxx',
  'x..o..xx',
  'x.ooo.xx',
  'x..o..xx',
  'xx...xxx',
  'xxxxxxxx',
], { x: '#e8ecf3', o: '#e8ecf3' })));

// S is what chatPlan reads. See welcome-plan.js.
const S = {
  name: '', status: 'pending', canStoreKeys: true, keySet: false,
  wa: null, qrMode: false, phone: '', codeLoading: false, codeRefreshing: false, codeSeen: false,
  sell: null, upi: null, acks: {}, edit: null, errors: {},
};

// The answers the server can't tell from its defaults live in this
// browser. Without storage the chat asks them again, with the saved
// answer picked.
const ackKey = () => `messwa.welcome.${S.name}`;
function loadAcks() {
  try { S.acks = JSON.parse(localStorage.getItem(ackKey())) || {}; } catch { S.acks = {}; }
}
function ack(step, on = true) {
  if (on) S.acks[step] = true;
  else delete S.acks[step];
  try { localStorage.setItem(ackKey(), JSON.stringify(S.acks)); } catch { /* asks again next time */ }
}

function setErr(step, e) {
  if (e) {
    const err = typeof plainError === 'function' ? plainError(e) : e;
    S.errors[step] = err.message || String(err);
  } else delete S.errors[step];
}

// ---------- drawing the chat ----------

const nodes = new Map(); // item key to its row in the log
let plan = { items: [], ask: null, step: 'key' };
let queue = []; // keys waiting to type in, in order
let typingTimer = null; // the queued row being typed now
let typingKey = '';
let drawn = false;
let ready = false; // set once the first answers are all in
let replay = false; // the next draw brings back rows already seen

// text draws a line, with `backticks` as code.
function text(s) {
  const p = el('p', 'b-text');
  s.split('`').forEach((part, i) => p.append(i % 2 ? el('code', '', part) : part));
  return p;
}

function typingDots() {
  const d = el('span', 'dots');
  d.setAttribute('aria-hidden', 'true');
  d.append(el('i'), el('i'), el('i'));
  return d;
}

const EDITS = { key: 'Change mess key', handoff: 'Change who talks to buyers', buyers: 'Change who can buy', upi: 'Change UPI ID' };

function bubble(it) {
  const b = el('div', 'bubble');
  if (it.tone) b.classList.add(it.tone);
  if (it.tone === 'err') b.setAttribute('role', 'alert');
  if (it.typing && !it.text) { b.classList.add('typing'); b.append(typingDots()); return b; }
  if (it.secret) {
    b.classList.add('secret');
    const t = text(it.text);
    t.setAttribute('aria-hidden', 'true');
    b.append(t, el('span', 'sr', it.secret));
  } else if (it.text) b.append(text(it.text));
  if ('qr' in it) b.append(qrBox(it.qr));
  if (it.code) b.append(pairCode(it.code));
  if (it.groups) { b.classList.add('wide'); b.append(groupPicker(it)); }
  if (it.demo) { b.classList.add('wide', 'demo-wrap'); b.append(demo(it.demo)); }
  if (it.waiting) b.append(el('span', 'waiting', 'waiting for an admin'));
  if (it.typing) b.append(typingDots());
  if (it.edit) {
    const e = el('button', 'b-edit', 'Change');
    e.type = 'button';
    e.setAttribute('aria-label', EDITS[it.edit] || 'Change');
    e.addEventListener('click', () => {
      // Start from the saved answer, not a draft left from last time.
      $('sayInput').value = '';
      S.edit = it.edit;
      setErr(it.edit);
      render();
    });
    b.append(e);
  }
  if (it.from === 'sys') {
    const t = el('span', 'tick', '✓');
    t.setAttribute('aria-hidden', 'true');
    b.prepend(t);
  }
  return b;
}

// pairCode shows the WhatsApp linking code with a copy button inside it
// and, on a phone, a WhatsApp button beside it to go type it in.
function pairCode(code) {
  const row = el('div', 'pair');
  const box = el('div', 'pair-code');
  // whatsmeow sends the code as ABCD-1234; WhatsApp's boxes take the 8
  // characters without the dash.
  const raw = code.replace(/[^0-9a-z]/gi, '');
  // CSS draws the dash, so selecting the code by hand copies no dash.
  const text = el('span', 'pair-text');
  if (raw.length === 8) text.append(el('span', '', raw.slice(0, 4)), el('span', 'pair-b', raw.slice(4)));
  else text.textContent = code;
  box.append(text);
  const said = el('span', 'sr');
  said.setAttribute('role', 'status');
  const copy = el('button', 'pair-copy');
  copy.type = 'button';
  copy.title = 'Copy code';
  copy.setAttribute('aria-label', 'Copy code');
  copy.append(svgEl(COPY_ICON));
  let reset = null;
  copy.addEventListener('click', async () => {
    const ok = await copyText(raw);
    copy.replaceChildren(svgEl(ok ? DONE_ICON : COPY_ICON));
    // Cleared first so a second copy is announced again.
    said.textContent = '';
    requestAnimationFrame(() => { said.textContent = ok ? 'Copied' : 'Couldn\'t copy. The code is selected, copy it from there.'; });
    // Without a clipboard, select the code so a long press copies it.
    if (!ok) getSelection().selectAllChildren(text);
    clearTimeout(reset);
    reset = setTimeout(() => {
      copy.replaceChildren(svgEl(COPY_ICON));
      said.textContent = '';
    }, 2000);
  });
  box.append(copy);
  row.append(box, said);
  // On a computer the code goes into the phone, so there's nothing to open.
  if (matchMedia('(pointer: coarse)').matches) {
    const open = el('a', 'pair-wa');
    open.href = 'whatsapp://send';
    open.title = 'Open WhatsApp';
    open.setAttribute('aria-label', 'Open WhatsApp');
    // The arrow badge says it leaves for the app.
    const go = el('span', 'pair-go');
    go.append(svgEl(GO_ICON));
    open.append(svgEl(WA_ICON), go);
    row.append(open);
  }
  return row;
}

// Material's content_copy and check icons (Apache 2.0).
const COPY_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><path fill="currentColor" d="M16 1H4c-1.1 0-2 .9-2 2v14h2V3h12V1zm3 4H8c-1.1 0-2 .9-2 2v14c0 1.1.9 2 2 2h11c1.1 0 2-.9 2-2V7c0-1.1-.9-2-2-2zm0 16H8V7h11v14z"/></svg>';
const DONE_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><path fill="#5be37a" d="M9 16.17 4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41z"/></svg>';

// An arrow out to the top right: this opens another app.
const GO_ICON = '<svg viewBox="0 0 12 12" aria-hidden="true"><path d="M4 2.5h5.5V8M9.5 2.5 3 9" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>';

// WhatsApp's logo, white on its green (path from Simple Icons).
const WA_ICON = `<svg viewBox="0 0 24 24" aria-hidden="true"><path fill="#fff" d="M17.472 14.382c-.297-.149-1.758-.867-2.03-.967-.273-.099-.471-.148-.67.15-.197.297-.767.966-.94 1.164-.173.199-.347.223-.644.075-.297-.15-1.255-.463-2.39-1.475-.883-.788-1.48-1.761-1.653-2.059-.173-.297-.018-.458.13-.606.134-.133.298-.347.446-.52.149-.174.198-.298.298-.497.099-.198.05-.371-.025-.52-.075-.149-.669-1.612-.916-2.207-.242-.579-.487-.5-.669-.51-.173-.008-.371-.01-.57-.01-.198 0-.52.074-.792.372-.272.297-1.04 1.016-1.04 2.479 0 1.462 1.065 2.875 1.213 3.074.149.198 2.096 3.2 5.077 4.487.709.306 1.262.489 1.694.625.712.227 1.36.195 1.871.118.571-.085 1.758-.719 2.006-1.413.248-.694.248-1.289.173-1.413-.074-.124-.272-.198-.57-.347m-5.421 7.403h-.004a9.87 9.87 0 01-5.031-1.378l-.361-.214-3.741.982.998-3.648-.235-.374a9.86 9.86 0 01-1.51-5.26c.001-5.45 4.436-9.884 9.888-9.884 2.64 0 5.122 1.03 6.988 2.898a9.825 9.825 0 012.893 6.994c-.003 5.45-4.437 9.884-9.885 9.884m8.413-18.297A11.815 11.815 0 0012.05 0C5.495 0 .16 5.335.157 11.892c0 2.096.547 4.142 1.588 5.945L.057 24l6.305-1.654a11.882 11.882 0 005.683 1.448h.005c6.554 0 11.89-5.335 11.893-11.893a11.821 11.821 0 00-3.48-8.413Z"/></svg>`;

// copyText puts s on the clipboard. Plain http has no clipboard API, so it
// falls back to copying a selected field.
async function copyText(s) {
  try {
    await navigator.clipboard.writeText(s);
    return true;
  } catch {
    const t = el('textarea');
    t.value = s;
    t.setAttribute('readonly', '');
    t.style.cssText = 'position:fixed;opacity:0;top:0;left:0';
    const was = document.activeElement;
    document.body.append(t);
    t.focus({ preventScroll: true }); // else iOS scrolls to the field
    t.select();
    t.setSelectionRange(0, s.length); // iOS ignores select() alone
    let ok = false;
    try { ok = document.execCommand('copy'); } catch { /* not allowed */ }
    t.remove();
    was?.focus?.({ preventScroll: true });
    return ok;
  }
}

function qrBox(src) {
  const box = el('div', 'qr');
  if (!src) { box.classList.add('loading'); box.append(typingDots()); return box; }
  const img = el('img');
  img.src = src;
  img.alt = 'QR code to scan in WhatsApp, Linked devices';
  box.append(img);
  return box;
}

function groupPicker(it) {
  const list = el('div', 'g-pick');
  list.setAttribute('role', 'group');
  list.setAttribute('aria-label', 'Groups to post in, in order');
  for (const g of it.groups) {
    const b = el('button', 'g-chip');
    b.type = 'button';
    b.dataset.jid = g.jid;
    b.append(el('span', 'g-n'), el('span', 'g-name', g.name || g.jid));
    if (!g.joined) b.append(el('span', 'g-tag', 'not in it'));
    b.addEventListener('click', () => toggleGroup(g.jid));
    list.append(b);
  }
  markGroups(list, it);
  return list;
}

// markGroups shows the picked groups and their order on the chips already
// drawn, so a tap doesn't redraw the picker under the finger.
function markGroups(list, it) {
  for (const b of list.children) {
    const g = it.groups.find((x) => x.jid === b.dataset.jid);
    const n = it.order.indexOf(b.dataset.jid) + 1;
    b.setAttribute('aria-pressed', String(n > 0));
    b.disabled = !g.joined && !n;
    b.firstChild.textContent = n ? String(n) : '';
  }
}

// demo is the sample buyer chat for upi: the buyer asks, the bot answers
// for you with a QR for the price.
function demo(upi) {
  const phone = el('figure', 'demo-phone');
  phone.setAttribute('aria-label', 'What a buyer sees');
  const head = el('div', 'demo-head');
  const who = el('div');
  who.append(el('b', '', 'Asha'), el('small', '', 'buyer'));
  const av = el('span', 'demo-av', 'A');
  av.setAttribute('aria-hidden', 'true');
  head.append(av, who);
  const log = el('div', 'demo-log');
  const qr = el('div', 'demo-b out demo-img');
  const img = el('img');
  img.src = `api/upi-qr-preview?upi=${encodeURIComponent(upi)}`;
  img.alt = `UPI QR paying ₹50 to ${upi}`;
  qr.append(img, el('span', '', `₹50 to ${upi}`));
  log.append(
    el('div', 'demo-b in', 'kadamba lunch?'),
    el('div', 'demo-b out', 'ok 50'),
    el('div', 'demo-b out', 'pay on this qr and send the screenshot, ill send the meal qr after'),
    qr,
    el('div', 'demo-b in', 'sent ✅'),
    el('div', 'demo-b out', 'here is your meal qr'),
  );
  phone.append(head, log);
  return phone;
}

function row(it) {
  const r = el('div', `msg ${it.from}`);
  r.dataset.key = it.key;
  if (it.from === 'bot') {
    const av = el('span', 'msg-av');
    av.setAttribute('aria-hidden', 'true');
    av.append(svgEl(icon('coin')));
    r.append(av);
  }
  r.append(bubble(it));
  r.dataset.sig = JSON.stringify(it);
  return r;
}

// patch updates a live bubble without redrawing it where it can: a new QR
// or a new group pick. Redrawing would make screen readers read it again.
function patch(r, was, it) {
  const same = (k) => JSON.stringify(was[k]) === JSON.stringify(it[k]);
  const only = (...ks) => Object.keys({ ...was, ...it }).every((k) => ks.includes(k) || same(k));
  if (only('qr') && was.qr && it.qr) {
    r.querySelector('.qr img').src = it.qr;
    return true;
  }
  if (only('groups', 'order') && was.groups && it.groups.length === was.groups.length
    && it.groups.every((g, i) => g.jid === was.groups[i].jid && g.name === was.groups[i].name && g.joined === was.groups[i].joined)) {
    markGroups(r.querySelector('.g-pick'), it);
    return true;
  }
  return false;
}

// place puts a new row where its item sits in the plan: before the next
// item already drawn.
function place(r, key) {
  const at = plan.items.findIndex((x) => x.key === key);
  const next = plan.items.slice(at + 1).map((x) => nodes.get(x.key)).find(Boolean);
  $('log').insertBefore(r, next || $('typing') || null);
  return !next;
}

// runs marks the first row of each run of bot rows, which shows the avatar.
function runs() {
  let prev = '';
  for (const r of $('log').children) {
    const from = r.classList.contains('bot') ? 'bot' : r.classList.contains('me') ? 'me' : 'sys';
    r.classList.toggle('first', from !== prev);
    prev = from;
  }
}

function toBottom() {
  requestAnimationFrame(() => window.scrollTo({ top: document.documentElement.scrollHeight, behavior: reduced.matches ? 'auto' : 'smooth' }));
}

function add(it, animate) {
  const r = row(it);
  if (animate) r.classList.add('in');
  if (animate && it.demo) r.classList.add('play');
  nodes.set(it.key, r);
  const last = place(r, it.key);
  runs();
  return last;
}

// render draws the plan for S. Items already on screen change in place;
// new ones type in one by one, unless it's the first draw of answers given
// before, or motion is reduced.
function render() {
  if (!ready) return;
  plan = chatPlan(S);
  const keys = new Set(plan.items.map((x) => x.key));
  for (const [k, r] of nodes) if (!keys.has(k)) { r.remove(); nodes.delete(k); }
  queue = queue.filter((k) => keys.has(k));
  // A row that was typing in has gone: stop typing it.
  if (typingKey && !keys.has(typingKey)) stopTyping();
  // On the first draw, everything up to the last answer is history.
  let history = -1;
  if (!drawn) plan.items.forEach((x, i) => { if (x.from !== 'bot') history = i; });
  // Rows coming back after a change come back whole.
  if (replay) history = plan.items.length - 1;
  replay = false;
  let appended = false;
  plan.items.forEach((it, i) => {
    const r = nodes.get(it.key);
    if (r) {
      const sig = JSON.stringify(it);
      if (r.dataset.sig === sig) return;
      const was = JSON.parse(r.dataset.sig);
      r.dataset.sig = sig;
      if (patch(r, was, it)) return;
      // Keep keyboard focus on the same button when a live bubble redraws.
      const old = [...r.lastChild.querySelectorAll('button, a[href]')];
      const f = old.indexOf(document.activeElement);
      const b = bubble(it);
      r.lastChild.replaceWith(b);
      if (f >= 0) b.querySelectorAll('button, a[href]')[f]?.focus({ preventScroll: true });
      return;
    }
    if (queue.includes(it.key) || typingKey === it.key) return;
    const idle = !queue.length && !typingKey;
    if (reduced.matches || i <= history || (it.typing && idle)) appended = add(it, drawn && !reduced.matches && i > history) || appended;
    else queue.push(it.key);
  });
  if (!drawn) {
    toBottom();
    // Announce new lines from here on, not the history.
    $('log').setAttribute('aria-live', 'polite');
  } else if (appended) toBottom();
  drawn = true;
  $('progress').style.width = `${Math.round(chatProgress(plan.step) * 100)}%`;
  pump();
  paintAsk();
}

function stopTyping() {
  clearTimeout(typingTimer);
  typingTimer = null;
  typingKey = '';
  $('typing')?.remove();
  $('state').textContent = 'online';
}

// pump types in the queued rows: a bot row gets a moment of typing dots,
// longer for longer lines; your own rows and waiting dots appear at once.
function pump() {
  if (typingKey) return;
  while (queue.length) {
    const key = queue.shift();
    const it = plan.items.find((x) => x.key === key);
    if (!it || nodes.has(key)) continue;
    if (it.from !== 'bot' || it.typing) {
      add(it, true);
      toBottom();
      continue;
    }
    typingKey = key;
    const t = row({ key: 'typing', from: 'bot', typing: true });
    t.id = 'typing';
    t.classList.add('in');
    $('log').append(t);
    runs();
    $('state').textContent = 'typing…';
    toBottom();
    typingTimer = setTimeout(() => {
      stopTyping();
      const now = plan.items.find((x) => x.key === key);
      if (now && !nodes.has(key)) add(now, true);
      toBottom();
      pump();
      paintAsk();
    }, Math.min(350 + (it.text || '').length * 9, 900));
    return;
  }
  runs();
}

// ---------- the composer ----------

const INPUTS = {
  key: { type: 'password', placeholder: 'Paste your mess API key', label: 'Mess API key' },
  phone: { type: 'tel', placeholder: '+91 98765 43210', autocomplete: 'tel', label: 'WhatsApp number' },
  upi: { type: 'text', placeholder: 'name@okaxis', label: 'UPI ID' },
};
let askSig = 'null';
let inputMode = ''; // the input shown last, kept while the bot types
let sending = false; // an answer is on its way to the server

// paintAsk shows the replies for the question the chat is on. While the
// bot is still typing, the last replies stay up but can't be sent.
function paintAsk() {
  const typing = queue.length > 0 || !!typingKey;
  const ask = typing ? null : plan.ask;
  const hold = typing && askSig !== 'null';
  $('composer').classList.toggle('empty', !ask && !hold);
  const off = typing || sending;
  $('send').disabled = off;
  $('pick').disabled = off;
  if (hold) {
    // Rebuilt when typing ends, even if the question hasn't changed.
    for (const b of $('chips').children) b.disabled = true;
    askSig = 'held';
    return;
  }
  const sig = JSON.stringify(ask) + sending;
  if (sig === askSig) return;
  const inComposer = $('composer').contains(document.activeElement) || document.activeElement === document.body;
  askSig = ask ? sig : 'null';
  const chips = (ask && ask.chips) || [];
  $('chips').replaceChildren(...chips.map((c) => {
    const b = el('button', `chip${c.primary ? ' primary' : ''}${c.sub ? ' two' : ''}`);
    b.type = 'button';
    b.disabled = !!c.disabled || sending;
    if (c.on) b.setAttribute('aria-current', 'true');
    b.append(el('b', '', c.label));
    if (c.sub) b.append(el('small', '', c.sub));
    b.addEventListener('click', () => chip(c.id));
    return b;
  }));
  $('chips').classList.toggle('in', !!chips.length && !reduced.matches);
  // New replies grow the composer; keep the question above them in view.
  if (ask) toBottom();
  const mode = (ask && ask.input) || '';
  const wasHidden = $('say').hidden;
  $('say').hidden = !mode;
  if (mode) {
    const input = $('sayInput');
    if (mode !== inputMode || (wasHidden && !input.value)) {
      const o = INPUTS[mode];
      input.type = o.type;
      input.placeholder = o.placeholder;
      input.autocomplete = o.autocomplete || 'off';
      input.setAttribute('aria-label', o.label);
      input.value = ask.value || '';
      $('pick').hidden = mode !== 'upi';
    }
    inputMode = mode;
  }
  // Move focus to the new replies when it was in the composer or nowhere,
  // so a keyboard user lands on the next answer. Touch screens don't get
  // the input focused, which would pop the keyboard up.
  if (ask && inComposer && !sending) {
    const first = [...$('chips').children].find((b) => !b.disabled);
    if (mode && matchMedia('(pointer: fine)').matches) $('sayInput').focus({ preventScroll: true });
    else if (first && !mode) first.focus({ preventScroll: true });
  }
}

$('say').addEventListener('submit', async (e) => {
  e.preventDefault();
  const mode = plan.ask && plan.ask.input;
  const v = $('sayInput').value.trim();
  if (!mode || !v || sending || queue.length || typingKey) return;
  sending = true;
  paintAsk();
  try {
    if (mode === 'key') await saveKey(v);
    if (mode === 'phone') await getCode(v);
    if (mode === 'upi') await saveUPI(v);
  } finally {
    sending = false;
    paintAsk();
  }
});

async function saveKey(key) {
  setErr('key');
  try {
    await send('PUT', 'api/mess-key', { key });
    $('sayInput').value = '';
    if (S.edit === 'key') { S.edit = null; replay = true; }
    await paint();
  } catch (x) { setErr('key', x); render(); }
}

// codeSeq changes when a code request starts and ends. A status poll that
// overlapped one may carry the code from before it, so its code is ignored.
// codeReq identifies the latest code request so an aborted or superseded
// auto-refresh can't overwrite a newer manual request.
const MAX_CODE_REFRESHES = 5;
let codeSeq = 0;
let codeReq = 0;
let codeAbort = null;
let codeRefreshes = 0;

function cancelCode() {
  if (!codeAbort && !S.codeLoading) return;
  codeAbort?.abort();
  codeAbort = null;
  codeReq++;
  codeSeq++;
  S.codeLoading = false;
  S.codeRefreshing = false;
}

async function getCode(phone, { auto = false } = {}) {
  codeAbort?.abort();
  const ac = new AbortController();
  codeAbort = ac;
  const req = ++codeReq;
  setErr('code');
  if (!auto) {
    if (S.phone !== phone) S.codeSeen = false;
    S.phone = phone;
    codeRefreshes = 0;
  }
  S.wa = { ...S.wa, code: '' };
  S.codeLoading = true;
  S.codeRefreshing = auto;
  codeSeq++;
  render();
  try {
    const d = await send('POST', 'api/whatsapp/code', { phone }, { signal: ac.signal });
    if (req !== codeReq) return;
    if (d.code) {
      S.wa = { ...S.wa, code: d.code };
      S.codeSeen = true;
    }
  } catch (x) {
    if (req !== codeReq || ac.signal.aborted) return;
    setErr('code', x);
  } finally {
    if (req === codeReq) {
      S.codeLoading = false;
      S.codeRefreshing = false;
      codeAbort = null;
      codeSeq++;
      render();
    }
  }
}

async function chip(id) {
  if (sending) return;
  if (id === 'keep') {
    $('sayInput').value = '';
    setErr(S.edit);
    S.edit = null;
    replay = true;
    return render();
  }
  if (id === 'new-code') {
    if (!S.phone) return;
    sending = true;
    paintAsk();
    try { await getCode(S.phone); } finally { sending = false; paintAsk(); }
    return;
  }
  if (id === 'phone' || id === 'qr') {
    if (id === 'qr') cancelCode();
    S.qrMode = id === 'qr';
    setErr('code');
    render();
    return paintWhatsApp();
  }
  if (id === 'groups') { ack('groups'); return render(); }
  const [k, v] = id.split(':');
  if (k === 'handoff' || k === 'buyers') {
    // Picked straight away, so the chat moves on while it saves. A failed
    // save takes the answer back and asks again (see saveSell).
    if (S.edit === k || S.errors[k]) replay = true;
    // Until it saves, the admins can't be asked.
    S.sell = { ...S.sell, [k]: v, pending: true };
    ack(k);
    S.edit = null;
    setErr(k);
    render();
    return saveSell(null, k);
  }
  if (id === 'ask') {
    setErr('ask');
    sending = true;
    paintAsk();
    try {
      await send('POST', 'api/approval');
      await paint();
    } catch (x) { setErr('ask', x); } finally { sending = false; }
    render();
  }
}

// ---------- WhatsApp ----------

// The chat starts linking as soon as the page opens and starts a new
// session whenever the last one runs out (they last about 160 seconds), so
// a fresh QR is always up. It checks every 3 seconds, since the QR rotates.
// The QR shows only when asked for; the default is a phone code.
let waTimer = null;
let waRetry = null;
let restarting = false;

async function startLink() {
  if (restarting || document.hidden) return;
  restarting = true;
  try { await send('POST', 'api/whatsapp', {}); } catch (x) { setErr('wa', x); } finally { restarting = false; }
}

const done = () => S.status === 'declined' || S.status === 'active';

async function paintWhatsApp() {
  clearTimeout(waRetry);
  if (done()) return;
  const seq = codeSeq;
  try {
    const r = await fetch('api/whatsapp', { cache: 'no-store' });
    if (r.status === 401) return toLogin();
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || (typeof httpError === 'function' ? httpError(r.status, "Couldn't check WhatsApp status.") : "Couldn't check WhatsApp status."));
    const was = !!(S.wa && S.wa.linked);
    if (done()) return;
    // A poll that overlapped a code request, or follows a rejected number
    // (errors.code), keeps the code the page left so an older server code
    // doesn't snap back above the error.
    const keepCode = S.codeLoading || seq !== codeSeq || !!(S.errors && S.errors.code);
    S.wa = keepCode ? { ...d, code: (S.wa && S.wa.code) || '' } : d;
    if (S.wa.code) {
      S.codeSeen = true;
      if (!keepCode && d.phone) S.phone = d.phone;
    }
    if (d.linked) {
      cancelCode();
      setErr('code');
    }
    setErr('wa', d.error && !d.linked ? new Error(d.error) : null);
    // Auto-refresh an expired linking code for the same number while the page
    // is visible on the WhatsApp step, up to a cap to avoid push spam.
    if (shouldAutoRefreshCode(S, { hidden: document.hidden, refreshes: codeRefreshes, max: MAX_CODE_REFRESHES })) {
      codeRefreshes++;
      getCode(S.phone, { auto: true });
    }
    if (!d.linked && !d.pairing && !S.codeLoading) startLink();
    if (!d.linked && !waTimer) waTimer = setInterval(() => { if (!document.hidden) paintWhatsApp(); }, 3000);
    if (d.linked && waTimer) { clearInterval(waTimer); waTimer = null; }
    if (was !== !!d.linked) await loadSell();
  } catch (x) {
    setErr('wa', x);
    // Not polling yet: try again soon.
    if (!waTimer) waRetry = setTimeout(paintWhatsApp, 3000);
  }
  render();
}

// A hidden tab doesn't start sessions; catch up when it comes back.
document.addEventListener('visibilitychange', () => { if (!document.hidden && !(S.wa && S.wa.linked)) paintWhatsApp(); });

// ---------- groups and how you sell ----------

let sellTimer = null;
let writes = Promise.resolve(); // settings saves, one at a time
let sellSeq = 0; // bumped by each save, so older answers don't win
let sellSaved = null; // the selling answers as the server last had them

async function loadSell() {
  clearTimeout(sellTimer);
  if (done()) return;
  const seq = sellSeq;
  try {
    const r = await fetch('api/setup-sell', { cache: 'no-store' });
    if (r.status === 401) return toLogin();
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || (typeof httpError === 'function' ? httpError(r.status, "Couldn't load your WhatsApp groups.") : "Couldn't load your WhatsApp groups."));
    // A save went out meanwhile: its answer is newer than this one.
    if (seq !== sellSeq || done()) return;
    S.sell = d;
    sellSaved = d;
    // A fresh account gets every group it's in, so it can sell at once.
    const joined = d.groups.filter((g) => g.joined).map((g) => g.jid);
    if (d.checked && !d.saved && joined.length) { saveSell(joined); return; }
    setErr('groups', d.error ? new Error(d.error) : null);
    // Not in any group yet: keep looking until they join one.
    if (d.checked && !joined.length) sellTimer = setTimeout(loadSell, 10000);
  } catch (x) { setErr('groups', x); }
  // Still connecting, or not linked yet: look again soon.
  if (S.wa && S.wa.linked && (!S.sell || !S.sell.checked)) sellTimer = setTimeout(loadSell, 3000);
  render();
}

// write queues a settings save behind the others, since each one sends
// the whole set and the last to land wins.
function write(fn) {
  const p = writes.then(fn);
  writes = p.catch(() => {});
  return p;
}

// saveSell sends the groups and selling answers as the chat has them now.
// A save that fails while a newer one waits does nothing: the newer one
// carries the same answers. The newest one failing puts back what the
// server has, and asks again whatever didn't save.
function saveSell(groups, step = 'groups') {
  const seq = ++sellSeq;
  return write(async () => {
    const g = S.sell;
    const body = {
      groups: groups || postingOrder(g.groups).map((x) => x.jid),
      handoff: g.handoff,
      buyers: g.buyers,
    };
    try {
      const d = await send('PUT', 'api/setup-sell', body);
      sellSaved = d;
      if (seq === sellSeq) {
        S.sell = d;
        for (const k of ['groups', 'handoff', 'buyers']) setErr(k);
        // WhatsApp was reconnecting: look at the groups again soon.
        if (!d.checked) { clearTimeout(sellTimer); sellTimer = setTimeout(loadSell, 3000); }
      }
    } catch (x) {
      if (seq !== sellSeq) return;
      const was = sellSaved || g;
      const lost = ['handoff', 'buyers'].filter((k) => S.sell[k] !== was[k]);
      const groupsLost = JSON.stringify(postingOrder(S.sell.groups).map((y) => y.jid)) !== JSON.stringify(postingOrder(was.groups).map((y) => y.jid));
      S.sell = { ...S.sell, groups: was.groups, handoff: was.handoff, buyers: was.buyers, pending: false };
      for (const k of lost) { ack(k, false); setErr(k, x); }
      if (groupsLost) setErr('groups', x);
      // Nothing changed on screen: say so where it was asked.
      if (!groupsLost && !lost.length) { if (step !== 'groups') ack(step, false); setErr(step, x); }
    }
    render();
  });
}

// toggleGroup adds a group to the end of the posting order, or takes it out.
function toggleGroup(jid) {
  const order = postingOrder(S.sell.groups).map((x) => x.jid);
  const next = order.includes(jid) ? order.filter((x) => x !== jid) : [...order, jid];
  if (!next.length) {
    setErr('groups', new Error('Keep at least one group, or your offers go nowhere.'));
    return render();
  }
  // Draw the new order now; the save confirms it. Until then the admins
  // can't be asked.
  S.sell = { ...S.sell, pending: true, groups: S.sell.groups.map((x) => ({ ...x, picked: next.includes(x.jid), order: next.indexOf(x.jid) + 1 })) };
  setErr('groups');
  render();
  saveSell(next);
}

// ---------- UPI ----------

async function loadUPI() {
  try {
    const r = await fetch('api/setup-upi', { cache: 'no-store' });
    if (r.status === 401) return toLogin();
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || (typeof httpError === 'function' ? httpError(r.status, "Couldn't load your UPI ID.") : "Couldn't load your UPI ID."));
    S.upi = d.upi;
  } catch (x) { S.upi = ''; setErr('upi', x); }
  render();
}

async function saveUPI(upi) {
  setErr('upi');
  try {
    const d = await write(() => send('PUT', 'api/setup-upi', { upi }));
    S.upi = d.upi;
    if (S.edit === 'upi') { S.edit = null; replay = true; }
    $('sayInput').value = '';
  } catch (x) { setErr('upi', x); }
  render();
}

$('pick').addEventListener('click', () => $('upiFile').click());
// A UPI QR image fills the UPI ID in and saves it.
$('upiFile').addEventListener('change', async () => {
  const file = $('upiFile').files[0];
  $('upiFile').value = '';
  if (!file) return;
  if (sending) return;
  setErr('upi');
  sending = true;
  paintAsk();
  try {
    const m = await me();
    const body = new FormData();
    body.append('qr', file);
    const r = await fetch('api/upi-qr', { method: 'POST', cache: 'no-store', headers: { 'X-CSRF-Token': m.csrf }, body });
    if (r.status === 401) return toLogin();
    const d = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(d.error || (typeof httpError === 'function' ? httpError(r.status, "Couldn't read that QR image.") : "Couldn't read that QR image."));
    await saveUPI(d.upi);
  } catch (x) { setErr('upi', x); render(); } finally { sending = false; paintAsk(); }
});

// ---------- the account ----------

let polling = null;

// stop ends all checking once there's nothing left to set up.
function stop() {
  cancelCode();
  clearInterval(waTimer); waTimer = null;
  clearTimeout(waRetry);
  clearTimeout(sellTimer);
  clearInterval(polling); polling = null;
}

// paint loads the account. It resolves to false when the page is leaving.
async function paint() {
  mePromise = null;
  const m = await me();
  if (m.status === 'active') {
    // Approved while watching: say so, then go.
    const watching = S.status === 'requested' && drawn;
    S.status = 'active';
    stop();
    if (watching) render();
    setTimeout(() => { location.href = './'; }, watching ? 1400 : 0);
    return false;
  }
  if (S.name !== m.name) { S.name = m.name; loadAcks(); }
  S.status = m.status;
  S.canStoreKeys = m.can_store_keys;
  S.keySet = m.mess_key_set;
  if (m.status === 'declined') stop();
  render();

  // The server pushes decisions (see listen below). A decision made with
  // the CLI, in another process, only shows up through this slower check.
  const asked = m.status === 'requested';
  if (asked && !polling) polling = setInterval(() => paint().catch(() => {}), 60000);
  if (!asked && polling) { clearInterval(polling); polling = null; }
  return true;
}

$('logout').addEventListener('click', signOut);

// listen repaints as soon as an admin approves or declines this account.
// A reconnect repaints too, in case a decision landed while it was down.
function listen() {
  if (typeof EventSource === 'undefined') return;
  const es = new EventSource('api/account-events');
  es.addEventListener('account', () => paint().catch(() => {}));
  es.addEventListener('open', () => paint().catch(() => {}));
}

// Draw nothing until the first answers are in, so a returning user's
// history comes in as one piece instead of typing out again.
Promise.all([paint(), loadUPI()])
  .then(async ([go]) => {
    if (!go || !S.name) return;
    if (S.status !== 'declined') await paintWhatsApp();
    ready = true;
    render();
    listen();
  })
  .catch(() => {
    $('log').append(row({ key: 'boot', from: 'bot', text: 'I couldn\'t load your account. Reload the page to try again.', tone: 'err' }));
    $('composer').classList.add('empty');
  });
