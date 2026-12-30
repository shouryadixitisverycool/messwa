'use strict';

// The settings page: how messwa sells from this user's own WhatsApp. The
// main settings read as one sentence whose blanks open pickers; the rest
// sit under Advanced. Admins change the settings shared by everyone on
// admin-settings.html. Edits collect in a draft until Save sends them to
// /api/settings (see settings-kit.js).

const SVG = 'http://www.w3.org/2000/svg';
const svgNode = (tag, attrs) => {
  const n = document.createElementNS(SVG, tag);
  for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, v);
  return n;
};

bindToggles();

// ---------- pickers ----------

// Each blank opens its picker under it. On a phone CSS turns the picker
// into a sheet at the bottom, so place() leaves it alone there.
// Each picker remembers the blank that opened it (pop.from), so closing
// one picker while another opens can't mix them up.
const narrow = () => matchMedia('(max-width: 560px)').matches;
function place(pop) {
  const blank = pop.from;
  if (narrow() || !blank) { pop.style.left = pop.style.top = ''; return; }
  const r = blank.getBoundingClientRect();
  const w = pop.offsetWidth;
  const h = pop.offsetHeight;
  pop.style.left = `${Math.max(12, Math.min(innerWidth - w - 12, r.left + r.width / 2 - w / 2))}px`;
  const below = r.bottom + 8;
  const top = below + h <= innerHeight - 12 ? below : r.top - h - 8;
  pop.style.top = `${Math.max(12, Math.min(innerHeight - h - 12, top))}px`;
}
// The control a picker focuses when it opens: the picked choice, else
// the first control that is showing.
function firstControl(pop, blank) {
  if (blank.id === 'bTrust') return $('trustR');
  return pop.querySelector('[aria-checked="true"]')
    || [...pop.querySelectorAll('[role=slider], input, button')].find((x) => x.getClientRects().length);
}
const sizes = new ResizeObserver((es) => { for (const e of es) if (e.target.matches(':popover-open')) place(e.target); });
for (const b of document.querySelectorAll('.blank[data-pick]')) {
  const pop = $(`pop-${b.dataset.pick}`);
  b.setAttribute('aria-haspopup', 'dialog');
  b.setAttribute('aria-expanded', 'false');
  // A click on the blank of the open picker closes it: light dismiss
  // already did on pointerdown, so remember that and don't reopen.
  let wasOpen = false;
  b.addEventListener('pointerdown', () => { wasOpen = pop.matches(':popover-open') && pop.from === b; });
  b.addEventListener('pointercancel', () => { wasOpen = false; });
  b.addEventListener('click', (e) => {
    // A key press has no pointerdown, and the picker is still open then.
    const open = e.detail > 0 ? wasOpen : pop.matches(':popover-open') && pop.from === b;
    wasOpen = false;
    if (open) { if (pop.matches(':popover-open')) pop.hidePopover(); return; }
    // Two blanks share the payment picker; the browser can merge its
    // close and reopen into one toggle, so let the other blank go here.
    if (pop.from && pop.from !== b) pop.from.setAttribute('aria-expanded', 'false');
    pop.from = b;
    pop.setAttribute('aria-label', b.getAttribute('aria-label') || pop.querySelector('.pop-h')?.firstChild?.textContent || b.textContent);
    pop.showPopover();
    place(pop);
    b.setAttribute('aria-expanded', 'true');
    firstControl(pop, b)?.focus({ preventScroll: true });
  });
}
for (const pop of document.querySelectorAll('.pop')) {
  pop.setAttribute('role', 'dialog');
  sizes.observe(pop);
  pop.addEventListener('toggle', (e) => {
    if (e.newState === 'open' || !pop.from) return;
    const b = pop.from;
    pop.from = null;
    b.setAttribute('aria-expanded', 'false');
    // Give focus back only when it was in the picker; a click elsewhere
    // keeps the focus it moved to.
    const a = document.activeElement;
    if (!a || a === document.body || pop.contains(a)) b.focus({ preventScroll: true });
  });
}
const replace = () => { const p = document.querySelector('.pop:popover-open'); if (p) place(p); };
addEventListener('resize', replace);
addEventListener('scroll', replace, { passive: true });

// fillBlank sets a blank's words and marks it changed since the last save.
function fillBlank(id, text, keys) {
  const b = $(id);
  b.textContent = text;
  b.classList.toggle('dirty', keys.some((k) => !same(draft[k], D.values[k])));
}

// radio builds a picker's choices for key. Each is [value, label, sub, icon].
function radio(box, choices, get, pick) {
  const bs = choices.map(([v, label, sub, ic]) => {
    const b = opt(ic || '', label, sub, () => pick(v));
    b.dataset.v = String(v);
    box.append(b);
    return b;
  });
  paint(() => {
    for (const b of bs) {
      const on = b.dataset.v === String(get());
      b.setAttribute('aria-checked', String(on));
      b.tabIndex = on ? 0 : -1;
    }
  });
  // Arrow keys move between the choices and pick, as in a radio group.
  box.addEventListener('keydown', (e) => {
    const d = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    const i = bs.indexOf(e.target.closest('.opt'));
    if (!d || i < 0) return;
    e.preventDefault();
    const n = bs[(i + d + bs.length) % bs.length];
    n.click();
    n.focus();
  });
  return bs;
}

// ---------- groups ----------

const groupName = (g) => {
  const known = D.groups.find((x) => x.jid === g || x.name === g);
  return known ? known.name || known.jid : g;
};
const byCount = () => draft['sell.group_count'] > 0;

paint(() => fillBlank('bGroups', groupsWords(draft, byCount() ? D.groups.map((g) => g.name || g.jid) : draft['sell.groups'].map(groupName)),
  ['sell.groups', 'sell.group_count']));
paint(() => $('bGroups').classList.toggle('warn', !draft['sell.group_count'] && !draft['sell.groups'].length));

// Picked groups are named in posting order; "first N" takes the top of
// config.toml's groups.
const modes = [
  opt('', 'Pick', '', () => { if (byCount()) { draft['sell.groups'] = D.groups.slice(0, draft['sell.group_count']).map((g) => g.jid); set('sell.group_count', 0); } }),
  opt('', 'First N', '', () => { if (!byCount() && D.groups.length) { draft['sell.groups'] = []; set('sell.group_count', 1); } }),
];
$('groupMode').append(...modes);
paint(() => {
  modes[0].setAttribute('aria-checked', String(!byCount()));
  modes[1].setAttribute('aria-checked', String(byCount()));
  modes[1].disabled = !D.groups.length;
});

paint(() => {
  const box = $('groups');
  if (byCount()) {
    const n = draft['sell.group_count'];
    box.replaceChildren(...D.groups.map((g, i) => {
      const c = el('button', 'chip' + (i < n ? '' : ' off'));
      c.type = 'button';
      c.setAttribute('aria-pressed', String(i < n));
      if (i < n) c.append(el('span', 'n', String(i + 1)));
      c.append(g.name || g.jid);
      c.addEventListener('click', () => set('sell.group_count', i + 1));
      return c;
    }));
    return;
  }
  const picked = draft['sell.groups'];
  const chips = picked.map((g, i) => {
    const c = el('span', 'chip drag');
    c.dataset.i = i;
    const x = el('button', 'x', '✕');
    x.type = 'button';
    x.setAttribute('aria-label', `Remove ${groupName(g)}`);
    x.addEventListener('click', () => set('sell.groups', picked.filter((_, j) => j !== i)));
    c.append(el('span', 'grip', '⋮⋮'), el('span', 'n', String(i + 1)), groupName(g), x);
    dragToReorder(c, i);
    return c;
  });
  const left = D.groups.filter((g) => !picked.some((p) => p === g.jid || p === g.name));
  if (left.length) {
    const add = el('label', 'chip add');
    const sel = el('select');
    sel.setAttribute('aria-label', 'Add a group');
    sel.append(new Option('＋ group', ''), ...left.map((g) => new Option(g.name || g.jid, g.jid)));
    sel.addEventListener('change', () => { if (sel.value) set('sell.groups', [...picked, sel.value]); });
    add.append(sel);
    chips.push(add);
  }
  box.replaceChildren(...chips);
});

// drag follows one primary press on node, with a mouse or a finger:
// start(e) on the press (return false to ignore it), move(e) as it moves,
// end(cancelled) once when it ends however it ends.
function drag(node, { start, move, end }) {
  node.addEventListener('pointerdown', (e) => {
    if (!e.isPrimary || (e.pointerType === 'mouse' && e.button !== 0)) return;
    if (start(e) === false) return;
    e.preventDefault();
    node.setPointerCapture(e.pointerId);
    node.classList.add('dragging');
    const onMove = (ev) => { if (ev.pointerId === e.pointerId) move(ev); };
    const done = (ev) => {
      if (ev.pointerId !== e.pointerId) return;
      for (const [t, f] of [['pointermove', onMove], ['pointerup', done], ['pointercancel', done], ['lostpointercapture', done]]) node.removeEventListener(t, f);
      node.classList.remove('dragging');
      end(ev.type === 'pointercancel');
    };
    node.addEventListener('pointermove', onMove);
    for (const t of ['pointerup', 'pointercancel', 'lostpointercapture']) node.addEventListener(t, done);
  });
}

// dragToReorder lets a picked group's chip be dragged along the row.
function dragToReorder(chip, from) {
  let to = from;
  drag(chip, {
    start: (e) => { if (e.target.closest('.x')) return false; to = from; return true; },
    move: (ev) => {
      const over = document.elementFromPoint(ev.clientX, ev.clientY);
      const target = over && over.closest('#groups .chip.drag');
      if (target) to = Number(target.dataset.i);
    },
    end: (cancelled) => {
      if (cancelled || to === from) return;
      const g = [...draft['sell.groups']];
      g.splice(to, 0, ...g.splice(from, 1));
      set('sell.groups', g);
    },
  });
}

// ---------- offer goes up: a knob on a time strip ----------

// The strip runs from 45 minutes before a meal to 15 minutes after a 2
// hour one. The green bar is when the offer is up: from the knob to the
// meal's end.
const pct = (s) => `${(stripFrac(s) * 100).toFixed(2)}%`;
{
  const axis = $('stripAxis');
  for (const [s, t] of [[-30 * 60, '-30m'], [0, 'start'], [60 * 60, '+1h'], [MEAL_LEN, 'end']]) {
    const tk = el('span', '', t);
    tk.style.left = pct(s);
    axis.append(tk);
  }
  const meal = document.querySelector('.strip-meal');
  meal.style.left = pct(0);
  meal.style.width = `${((MEAL_LEN / (STRIP_TO - STRIP_FROM)) * 100).toFixed(2)}%`;
}
paint(() => {
  const v = draft['sell.list_at'];
  $('stripKnob').style.left = pct(v);
  $('stripLive').style.left = pct(v);
  $('stripLive').style.width = `calc(${pct(MEAL_LEN)} - ${pct(v)})`;
  $('listAtV').textContent = listAtWords(v);
  $('strip').setAttribute('aria-valuemin', String(LIST_AT_MIN / 60));
  $('strip').setAttribute('aria-valuemax', String(LIST_AT_MAX / 60));
  $('strip').setAttribute('aria-valuenow', String(v / 60));
  $('strip').setAttribute('aria-valuetext', listAtWords(v));
  fillBlank('bListAt', listAtWords(v), ['sell.list_at']);
});
{
  const strip = $('strip');
  const at = (e) => {
    const r = strip.getBoundingClientRect();
    set('sell.list_at', listAtFromFrac((e.clientX - r.left) / r.width));
  };
  drag(strip, { start: (e) => { strip.focus({ preventScroll: true }); at(e); }, move: at, end: () => {} });
  strip.addEventListener('keydown', (e) => {
    const d = { ArrowLeft: -300, ArrowDown: -300, ArrowRight: 300, ArrowUp: 300 }[e.key];
    if (e.key === 'Home') set('sell.list_at', LIST_AT_MIN);
    else if (e.key === 'End') set('sell.list_at', LIST_AT_MAX);
    else if (d) set('sell.list_at', Math.min(LIST_AT_MAX, Math.max(LIST_AT_MIN, draft['sell.list_at'] + d)));
    else return;
    e.preventDefault();
  });
}

// ---------- who buys, who closes ----------

const WORDS = {
  'sell.buyers': [['anyone', 'anyone', 'Everyone who replies'], ['unsaved_only', 'strangers only', 'Saved contacts get nothing']],
  'sell.handoff': [['never', 'the bot closes the deal', 'It takes payment and sends the QR'], ['on_reply', 'I answer the first DM', 'Then the bot stays out']],
};
for (const [key, id] of [['sell.buyers', 'bBuyers'], ['sell.handoff', 'bHandoff']]) {
  radio(document.querySelector(`.opts[data-key="${key}"]`), WORDS[key].map(([v, w, sub]) => [v, cap(w), sub]),
    () => draft[key], (v) => set(key, v));
  paint(() => fillBlank(id, (WORDS[key].find(([v]) => v === draft[key]) || [, draft[key]])[1], [key]));
}

// ---------- haggle: a sparkline of the price ----------

function spark(smart) {
  const svg = svgNode('svg', { viewBox: '0 0 120 36', class: 'hspark' + (smart ? ' smart' : '') });
  svg.append(svgNode('line', { x1: 0, x2: 120, y1: 33, y2: 33, class: 'floor' }));
  if (smart) svg.append(svgNode('rect', { x: 80, y: 0, width: 40, height: 36, class: 'late' }));
  svg.append(svgNode('path', { d: sparkPath(haggleLine(smart), 120, 34), class: 'line', pathLength: 100 }));
  return svg;
}
{
  const box = $('haggleOpts');
  const bs = radio(box, [[true, 'Smart', 'Hold the usual price, drop to my floor in the last 2 hours'], [false, 'Anywhere in my range', 'Take any offer between my floor and my price']],
    () => !!draft['sell.smart_haggle'], (v) => set('sell.smart_haggle', v));
  bs[0].prepend(spark(true));
  bs[1].prepend(spark(false));
  for (const b of bs) b.classList.add('has-art');
  paint(() => fillBlank('bHaggle', draft['sell.smart_haggle'] ? 'smart' : 'anywhere in my range', ['sell.smart_haggle']));
}

// ---------- payment ----------

// WhatsApp Pay and UPI screenshots both count unless config.toml turns
// accept_payment_images off; the picker holds your UPI ID and how far a
// screenshot is trusted.
const imagesOn = () => D.accepts_payment_images !== false;
paint(() => {
  const on = imagesOn();
  fillBlank('bPaid', on ? 'WhatsApp Pay or UPI' : 'WhatsApp Pay', on ? ['sell.upi'] : []);
  $('bPaid').classList.toggle('warn', on && !draft['sell.upi']);
  $('bTrust').hidden = !on;
  $('paidHead').textContent = on ? 'Your UPI ID' : 'Payment';
  $('payOffNote').hidden = on;
  $('upiRow').hidden = !on;
  $('trust').hidden = !on;
});

// Your UPI ID: typed, or read from a picture of your UPI QR. The server
// checks it on save. The QR under it is what a buyer would get for ₹50, so
// you can scan it with your own UPI app. The checks match config.ParseUPI.
const upi = document.querySelector('[data-key="sell.upi"]');
upi.addEventListener('input', () => set('sell.upi', upi.value.trim()));
paint(() => { if (document.activeElement !== upi) upi.value = draft['sell.upi'] || ''; });
const UPI_ID = /^[a-zA-Z0-9._-]{2,256}@[a-zA-Z][a-zA-Z0-9.-]{1,64}$/;
let upiQRFor = null;
let upiQRTimer;
function paintUPIQR() {
  const id = upi.value.trim().toLowerCase();
  const qr = $('upiQR');
  const ok = UPI_ID.test(id);
  qr.hidden = !ok;
  $('upiCap').textContent = !id || ok ? '' : 'Type a full UPI ID, like name@okaxis.';
  if (!ok) { upiQRFor = null; return; }
  if (id === upiQRFor) return;
  upiQRFor = id;
  // Fade the last QR so nobody scans it for the new ID.
  qr.classList.add('stale');
  const img = new Image();
  img.onload = () => {
    if (upiQRFor !== id) return;
    qr.src = img.src;
    qr.alt = `Test UPI QR paying ₹50 to ${id}`;
    qr.classList.remove('stale');
  };
  img.onerror = () => {
    if (upiQRFor !== id) return;
    upiQRFor = null;
    qr.classList.add('stale');
    $('upiCap').textContent = "Couldn't draw a QR for that UPI ID.";
  };
  img.src = `api/upi-qr-preview?upi=${encodeURIComponent(id)}&amount=50`;
}
const queueUPIQR = () => {
  clearTimeout(upiQRTimer);
  if (imagesOn()) upiQRTimer = setTimeout(paintUPIQR, 250);
};
upi.addEventListener('input', queueUPIQR);
paint(queueUPIQR);
$('upiPick').addEventListener('click', () => $('upiFile').click());
$('upiFile').addEventListener('change', async () => {
  const file = $('upiFile').files[0];
  $('upiFile').value = '';
  if (!file) return;
  const body = new FormData();
  body.append('qr', file);
  $('upiPick').disabled = true;
  try {
    const m = await me();
    const r = await fetch('api/upi-qr', { method: 'POST', cache: 'no-store', headers: { 'X-CSRF-Token': m.csrf }, body });
    if (r.status === 401) return toLogin();
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(data.error || (typeof httpError === 'function' ? httpError(r.status, "Couldn't read that QR image.") : "Couldn't read that QR image."));
    set('sell.upi', data.upi);
    $('upiCap').textContent = '';
  } catch (e) {
    // Shown next to the field: #err sits behind the open picker.
    $('upiCap').textContent = (typeof plainError === 'function' ? plainError(e, "Couldn't read that QR image.") : e).message || String(e);
  } finally {
    $('upiPick').disabled = false;
  }
});

// The screenshot trust slider: three stops over accept_unreadable_payments and
// payee_name (see trustStop). A saved mix that is no stop shows stop 0,
// with a note, and stays as it is until the slider moves.
let lastName = '';
function shield() {
  const svg = svgNode('svg', { viewBox: '0 0 24 24', 'aria-hidden': 'true' });
  const body = svgNode('path', {
    d: 'M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z',
    class: 'sh-body',
  });
  const warn = svgNode('g', { class: 'sh-warn' });
  warn.append(
    svgNode('path', { d: 'M12 8.2v4.3', class: 'sh-mark' }),
    svgNode('circle', { cx: 12, cy: 15.8, r: 1, class: 'sh-dot' }),
  );
  const tick = svgNode('path', { d: 'M9 12.2 11.1 14.3 15.4 9.8', class: 'sh-tick' });
  svg.append(body, warn, tick);
  return svg;
}
$('shield').append(shield());
$('bTrust').append(shield());
for (const [i, t] of TRUST_STOPS.entries()) {
  const b = el('button', '', t);
  b.type = 'button';
  b.tabIndex = -1;
  b.addEventListener('click', () => pickTrust(i, true));
  $('trustStops').append(b);
}
// wantName keeps stop 2 on screen while its name box is still empty. Save
// refuses that state, and Undo or another stop clears it. A save that
// finishes keeps it: Save refused it unless a name was set, so if it is
// set now it was picked while the save was on its way.
let wantName = false;
onReset = (afterSave) => {
  if (!afterSave) wantName = false;
  lastName = D.values['sell.payee_name'] || lastName;
};
const needsName = () => imagesOn() && wantName && !(draft['sell.payee_name'] || '').trim();
pending = needsName;
// focusName moves to the name box. Only a tap on a stop's label does
// that: arrows and drags on the slider keep focus where it is.
function pickTrust(stop, focusName) {
  wantName = stop === 2;
  const name = (draft['sell.payee_name'] || '').trim() || lastName;
  patch(trustPatch(stop, name));
  if (focusName && stop === 2 && !name) requestAnimationFrame(() => $('payee').focus());
}
$('trustR').addEventListener('input', (e) => pickTrust(Number(e.target.value)));
$('payee').addEventListener('input', () => {
  lastName = $('payee').value.trim();
  set('sell.payee_name', lastName);
});
paint(() => {
  const s = trustStop(draft);
  if (s === 2) wantName = true;
  else if (s === 0) wantName = false;
  // A mix that is no stop shows the lowest, and the note says what it does.
  const shown = s === null ? 0 : wantName ? 2 : s;
  if (draft['sell.payee_name']) lastName = draft['sell.payee_name'];
  $('trustR').value = String(shown);
  $('trustR').setAttribute('aria-valuetext', TRUST_STOPS[shown]);
  [...$('trustStops').children].forEach((b, i) => b.classList.toggle('on', i === shown));
  $('payee').hidden = shown !== 2;
  if (document.activeElement !== $('payee')) $('payee').value = draft['sell.payee_name'] || '';
  for (const s2 of document.querySelectorAll('.shield, .shield-b')) s2.dataset.level = String(shown);
  $('bTrust').setAttribute('aria-label', `Screenshot checks: ${s === null ? 'custom' : TRUST_STOPS[shown]}`);
  $('bTrust').classList.toggle('dirty', ['sell.accept_unreadable_payments', 'sell.payee_name'].some((k) => !same(draft[k], D.values[k])));
  $('bTrust').classList.toggle('warn', needsName());
  let note = '';
  if (needsName()) note = 'Type the name your UPI app shows for you.';
  else if (!D.reads_screenshots) note = "This server can't read screenshots yet, so any image counts.";
  else if (s === null) note = "Screenshots the bot can't read count, and readable ones must show your name.";
  else if (shown === 0) note = "A screenshot the bot can't read counts. Check your UPI app after each sale.";
  else if (shown === 1) note = 'The bot reads each screenshot. It has to show a finished payment for the price.';
  else if (shown === 2) note = 'The bot reads each screenshot. It has to show a finished payment for the price, and your banking name or UPI ID.';
  $('trustNote').textContent = note;
});

// ---------- repost ----------

paint(() => {
  fillBlank('bRepost', draft['sell.repost'] ? 'when my post gets buried' : 'never', ['sell.repost', 'sell.repost_messages', 'sell.repost_listings', 'sell.max_reposts']);
  $('repostBody').classList.toggle('dimmed', !draft['sell.repost']);
  $('repostBody').inert = !draft['sell.repost'];
  $('sink').classList.toggle('still', !draft['sell.repost']);
});

function ring(color) {
  const svg = svgNode('svg', { viewBox: '0 0 36 36' });
  const mk = (stroke) => svgNode('circle', { cx: 18, cy: 18, r: 15, fill: 'none', stroke, 'stroke-width': 3.5, 'stroke-linecap': 'round', pathLength: 100 });
  const arc = mk(color);
  svg.append(mk('var(--line, #252c3a)'), arc);
  return { svg, arc };
}
const TRIGGERS = [
  { key: 'sell.repost_messages', cap: 'new messages', color: '#5aa9ff', step: 1, min: 1, max: 30, zero: true, fmt: (v) => (v ? String(v) : 'Off') },
  { key: 'sell.repost_listings', cap: 'rival posts', color: '#e2553f', step: 1, min: 1, max: 10, zero: true, fmt: (v) => (v ? String(v) : 'Off') },
];
for (const t of TRIGGERS) {
  const card = el('div', 'tcard');
  const r = el('div', 'ring');
  const { svg, arc } = ring(t.color);
  const num = el('span', 'num');
  r.append(svg, num);
  const box = el('div', 'step');
  card.append(r, el('span', 'cap', t.cap), box);
  $('triggers').append(card);
  stepper(box, t.key, t);
  paint(() => {
    const v = draft[t.key];
    num.textContent = t.fmt(v);
    arc.setAttribute('stroke-dasharray', `${Math.min(100, (v / t.max) * 100)} 100`);
    card.classList.toggle('off', !v);
  });
}
// One pip per allowed repost, up to config.MaxRepostsLimit.
const pips = Array.from({ length: 20 }, (_, i) => {
  const p = el('button', 'pip');
  p.type = 'button';
  p.setAttribute('aria-label', `${i + 1}`);
  p.addEventListener('click', () => set('sell.max_reposts', draft['sell.max_reposts'] === i + 1 ? i : i + 1));
  $('pips').append(p);
  return p;
});
paint(() => {
  const n = draft['sell.max_reposts'];
  pips.forEach((p, i) => { p.classList.toggle('on', i < n); p.setAttribute('aria-pressed', String(i < n)); });
  $('maxV').textContent = String(n);
});

// ---------- advanced ----------

paint(() => {
  const text = ['sell kadamba veg lunch'];
  if (draft['sell.show_price']) text.push('₹45');
  $('preview').textContent = text.join(' ') + (draft['sell.mention_extras'] ? ' + extras: Omelette' : '');
});

$('postGap').addEventListener('input', (e) => set('sell.post_gap', Number(e.target.value)));
paint(() => {
  const v = draft['sell.post_gap'];
  $('postGap').max = String(Math.max(60, v));
  $('postGap').value = String(v);
  $('postGapV').textContent = `${v}s`;
});

for (const box of document.querySelectorAll('.step[data-key]')) hoursStepper(box);

const fee = document.querySelector('[data-key="sales.monthly_fee"]');
fee.addEventListener('input', () => set('sales.monthly_fee', Math.max(0, Math.floor(Number(fee.value) || 0))));
paint(() => { if (document.activeElement !== fee) fee.value = String(draft['sales.monthly_fee']); });

// Beeper is kept in this browser under "mah", next to the board's view.
// It isn't part of the draft: it applies at once.
{
  const b = $('beeper');
  b.setAttribute('role', 'switch');
  const on = () => (store.get('mah') || {}).via === 'beeper';
  const show = () => b.setAttribute('aria-checked', String(on()));
  b.addEventListener('click', () => { store.set('mah', Object.assign(store.get('mah') || {}, { via: on() ? 'whatsapp' : 'beeper' })); show(); });
  show();
}

// Advanced stays open once opened.
$('adv').open = !!store.get('mah-settings-adv');
$('adv').addEventListener('toggle', () => store.set('mah-settings-adv', $('adv').open));

// ---------- wording: what the bot says to buyers ----------

// draft['sell.messages'] holds only the messages this account rewrote, as
// variants of one or more parts. A message left out keeps the built-in
// lines from D.wording. The server checks them again on save.

let msgCur = null;       // the slot open in the editor
let msgShown = 0;        // which variant the preview shows
let msgView = null;      // what the editor last drew, so typing doesn't redraw it
let msgLastInput = null; // where a chip inserts

const W = () => D.wording;
const slotOf = (id) => W().slots.find((s) => s.id === id);
const ownMsgs = () => draft['sell.messages'] || {};
const variantsOf = (id) => ownMsgs()[id] || slotOf(id).default;
const varOf = (name) => W().vars.find((v) => v.name === name);
const sample = () => Object.fromEntries(W().vars.map((v) => [v.name, v.example]));

function setVariants(id, vs) {
  const next = clone(ownMsgs());
  if (vs === null || same(vs, slotOf(id).default)) delete next[id]; else next[id] = vs;
  set('sell.messages', next);
}
const check = (slot, parts) => checkVariant(slot, parts, W());
function slotErrors(id) {
  const vs = ownMsgs()[id];
  if (!vs) return [];
  if (!vs.length) return ['needs at least one variant'];
  return vs.flatMap((parts) => check(slotOf(id), parts));
}
beforeSave = () => {
  if (needsName()) return 'Type your banking name for "Check name too", or pick another check.';
  const bad = W() ? W().slots.filter((s) => slotErrors(s.id).length).map((s) => s.name) : [];
  return bad.length ? `Fix the messages marked in red first: ${bad.join(', ')}` : '';
};

function paintMsgList() {
  const out = [];
  let group = '';
  for (const s of W().slots) {
    if (s.group !== group) { group = s.group; out.push(el('div', 'msg-grp', group)); }
    const b = el('button', 'msg-item');
    b.type = 'button';
    b.setAttribute('aria-current', String(s.id === msgCur));
    const dot = el('span', 'dot');
    if (slotErrors(s.id).length) dot.classList.add('bad'); else if (ownMsgs()[s.id]) dot.classList.add('on');
    b.append(dot, s.name, el('span', 'n', String(variantsOf(s.id).length)));
    b.addEventListener('click', () => {
      msgCur = s.id; msgShown = 0; msgView = null; repaint();
      if (matchMedia('(max-width: 700px)').matches) $('msgEd').scrollIntoView({ behavior: reducedMotion() ? 'auto' : 'smooth', block: 'start' });
    });
    out.push(b);
  }
  $('msgList').replaceChildren(...out);
  const n = Object.keys(ownMsgs()).length;
  $('msgEdited').hidden = !n;
  $('msgEdited').textContent = `${n} edited`;
  $('msgCols').classList.toggle('off', !draft['sell.own_wording']);
}

function paintChecks() {
  const slot = slotOf(msgCur);
  const vs = variantsOf(msgCur);
  document.querySelectorAll('#msgEd .variant').forEach((box, i) => {
    const errs = vs[i] ? check(slot, vs[i]) : [];
    box.classList.toggle('bad', errs.length > 0);
    box.classList.toggle('shown', i === msgShown);
    box.querySelector('.v-errs').replaceChildren(...errs.map((e) => el('div', 'v-err', e)));
  });
  const parts = vs[Math.min(msgShown, vs.length - 1)] || [];
  const vals = sample();
  const bubs = parts.map((p) => fill(p, vals)).filter(Boolean).map((t) => {
    const b = el('div', 'bub me', t);
    b.append(el('span', 't', '12:04 ✓✓'));
    return b;
  });
  $('msgPreview').replaceChildren(...(bubs.length ? bubs : [el('div', 'bub me ghost', '(nothing)')]));
  if ($('msgReset')) $('msgReset').hidden = !ownMsgs()[msgCur];
  paintMsgList();
}

// typeInto edits the input the chips last pointed at.
function typeInto(fn) {
  const inp = msgLastInput && document.body.contains(msgLastInput) ? msgLastInput : document.querySelector('#msgEd .part input');
  if (!inp) return;
  const { text, caret } = fn(inp.value, inp.selectionStart, inp.selectionEnd);
  if (text === inp.value) { inp.focus(); return; }
  inp.value = text;
  inp.focus();
  inp.setSelectionRange(caret, caret);
  inp.dispatchEvent(new Event('input'));
}

function paintMsgEditor() {
  const slot = slotOf(msgCur);
  const vs = variantsOf(msgCur);
  const own = !!ownMsgs()[msgCur];
  const view = JSON.stringify([msgCur, vs, own]);
  if (view === msgView) { paintChecks(); return; }
  msgView = view;

  const head = el('div', 'msg-head');
  head.append(el('div', 'msg-title', slot.name), el('span', 'sp'));
  const reset = el('button', 'btn small tiny', 'Reset');
  reset.type = 'button';
  reset.id = 'msgReset';
  reset.hidden = !own;
  reset.addEventListener('click', () => { msgShown = 0; setVariants(msgCur, null); });
  head.append(reset);

  // Chips: tap one to put it where the caret is. A star means the message
  // needs it. [ ] wraps the picked text so it drops out when it's empty.
  const chips = el('div', 'vars');
  for (const name of slot.uses || []) {
    const v = varOf(name);
    const c = el('button', 'var');
    c.type = 'button';
    c.append(`{${name}}`, el('i', '', v?.example || ''));
    if ((slot.required || []).includes(name)) c.classList.add('req');
    c.title = v?.about || '';
    c.addEventListener('mousedown', (e) => e.preventDefault());
    c.addEventListener('click', () => typeInto((t, a, b) => insertToken(t, a, b, `{${name}}`)));
    chips.append(c);
  }
  const wrap = el('button', 'var optional');
  wrap.type = 'button';
  wrap.append('[ ]', el('i', '', 'optional'));
  wrap.title = 'Wrap the picked text so it drops out when a value in it is empty';
  wrap.addEventListener('mousedown', (e) => e.preventDefault());
  wrap.addEventListener('click', () => typeInto(wrapOptional));
  chips.append(wrap);

  const edit = (fn) => { const next = clone(variantsOf(msgCur)); fn(next); setVariants(msgCur, next); };
  const boxes = vs.map((parts, i) => {
    const box = el('div', 'variant');
    box.addEventListener('click', (e) => { if (!e.target.closest('button, input')) { msgShown = i; paintChecks(); } });
    if (vs.length > 1) {
      const del = el('button', 'icon-btn v-del', '✕');
      del.type = 'button';
      del.setAttribute('aria-label', `Delete variant ${i + 1}`);
      del.addEventListener('click', () => { msgShown = 0; edit((n) => n.splice(i, 1)); });
      box.append(del);
    }
    parts.forEach((p, j) => {
      const row = el('div', 'part');
      const inp = el('input');
      inp.type = 'text';
      inp.value = p;
      inp.maxLength = W().max_len;
      inp.spellcheck = false;
      inp.setAttribute('aria-label', `Variant ${i + 1}, message ${j + 1}`);
      inp.addEventListener('focus', () => { msgLastInput = inp; msgShown = i; paintChecks(); });
      inp.addEventListener('input', () => {
        const next = clone(variantsOf(msgCur));
        next[i][j] = inp.value;
        msgView = JSON.stringify([msgCur, next, !same(next, slot.default)]);
        msgShown = i;
        setVariants(msgCur, next);
      });
      row.append(inp);
      if (parts.length > 1) {
        const x = el('button', 'icon-btn', '✕');
        x.type = 'button';
        x.setAttribute('aria-label', 'Remove this message');
        x.addEventListener('click', () => edit((n) => n[i].splice(j, 1)));
        row.append(x);
      }
      box.append(row);
    });
    if (!slot.single && parts.length < W().max_parts) {
      const add = el('button', 'add-part', '+ follow-up');
      add.type = 'button';
      add.addEventListener('click', () => edit((n) => n[i].push('')));
      box.append(add);
    }
    box.append(el('div', 'v-errs'));
    return box;
  });

  const addV = el('button', 'add-variant', '🎲 Add a variant');
  addV.type = 'button';
  addV.title = 'The bot picks one at random each time';
  addV.disabled = vs.length >= W().max_variants;
  addV.addEventListener('click', () => {
    msgShown = vs.length;
    edit((n) => n.push([(slot.required || []).map((r) => `{${r}}`).join(' ')]));
  });

  const chat = el('div', 'chat');
  chat.id = 'msgPreview';

  $('msgEd').replaceChildren(head, el('div', 'msg-when', slot.when), chips, ...boxes, addV, chat);
  paintChecks();
}

paint(() => {
  if (!W()) return;
  if (!msgCur || !slotOf(msgCur)) msgCur = W().slots[0].id;
  if (msgShown >= variantsOf(msgCur).length) msgShown = 0;
  paintMsgEditor();
});

// ---------- start ----------

(async () => {
  if (!(await startSettings('api/settings'))) return;
  $('main').hidden = false;
  repaint();
  // Old links like settings.html#offer open the matching picker.
  const h = location.hash.slice(1);
  const pick = { offer: 'groups', buyers: 'paid', repost: 'repost' }[h] || h;
  const b = [...document.querySelectorAll('.blank[data-pick]')].find((x) => x.dataset.pick === pick);
  if (b) b.click();
  else if (location.hash === '#messages') { $('adv').open = true; $('msgCols').scrollIntoView(); }
})();
