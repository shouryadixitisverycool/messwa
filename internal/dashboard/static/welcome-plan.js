'use strict';

// The welcome chat's script. chatPlan turns what the server knows about a
// new account into the conversation so far and the question it's on, so a
// user who comes back halfway sees their earlier answers and lands on the
// next question. It touches no DOM, so welcome_test.cjs runs it in node.
//
// s holds:
//   name, status ('pending', 'requested', 'declined', 'active')
//   canStoreKeys, keySet
//   wa: the last /api/whatsapp answer, or null before it arrives
//   qrMode, phone: linking by QR instead of the default phone code, and
//     the number typed for the code
//   codeLoading: a code request is on its way
//   codeRefreshing: true while auto-refreshing an expired code
//   codeSeen: a code came back on this page, so a missing one ran out
//   sell: the last /api/setup-sell answer, or null
//   upi: the saved UPI ID, or null before it loads
//   acks: the questions answered on this browser that the server can't
//     tell apart from its defaults (groups, handoff, buyers)
//   edit: the answer the user asked to change (key, handoff, buyers, upi)
//   errors: step to message, shown as the bot's reply under that step
//     (key, wa, code, groups, handoff, buyers, upi, ask)
//
// Each item is {key, from: 'bot' | 'me' | 'sys', text, ...}; the key stays
// the same while the item means the same thing, so the page can update it
// in place. ask is what the composer offers: {input, chips}.

const HANDOFF = {
  never: ['You handle it', 'You ask them to pay and send the QR'],
  on_reply: ['Hand them to me', 'You stop, I chat with them'],
};
const BUYERS = {
  anyone: ['Anyone', 'Whoever replies to the offer'],
  unsaved_only: ['Not my contacts', 'Friends stay with me'],
};

// postingOrder lists the picked groups in the order offers go out: by the
// server's order when it sends one, else as listed.
function postingOrder(groups) {
  const picked = groups.filter((g) => g.picked);
  if (picked.every((g) => g.order)) picked.sort((a, b) => a.order - b.order);
  return picked;
}

function chatPlan(s) {
  const items = [];
  const bot = (key, text, more) => items.push({ key, from: 'bot', text, ...more });
  const me = (key, text, more) => items.push({ key, from: 'me', text, ...more });
  const sys = (key, text, more) => items.push({ key, from: 'sys', text, ...more });
  const err = (step) => {
    const e = s.errors && s.errors[step];
    if (e) bot(`${step}-err`, e[0].toUpperCase() + e.slice(1), { tone: 'err' });
  };
  const done = (step, ask) => ({ items, ask, step });
  const acks = s.acks || {};

  bot('hi', `Hi ${s.name}! I sell your spare mess meals on WhatsApp and ping you when I need you.`);
  if (s.status === 'declined') {
    bot('declined', 'An admin declined this account. Talk to them if that\'s a mistake.', { tone: 'err' });
    return done('declined', null);
  }

  // 1. Mess API key. Without MESSWA_SECRET_KEY nobody can save one, so the
  // chat says so and carries on; the approval step lists it as missing.
  bot('key-q', 'First, your mess API key. I use it to read your meals and QR.');
  if (!s.canStoreKeys && !s.keySet) {
    bot('key-nosecret', 'The server has no `MESSWA_SECRET_KEY`, so I can\'t store keys yet. Ask an admin to set it.', { tone: 'warn' });
  } else if (!s.keySet || s.edit === 'key') {
    bot('key-net', 'Make one in the mess portal under Settings › Auth Keys. I check it there, so be on the IIIT network.', { tone: 'dim' });
    err('key');
    return done('key', { input: 'key', chips: s.keySet ? [KEEP] : [] });
  } else {
    me('key-a', '••••••••••••', { secret: 'Mess key saved', edit: 'key' });
  }

  // 2. WhatsApp. Errors from polling (wa) and from asking for a code (code)
  // are kept apart, so the next poll doesn't wipe a rejected number.
  const asked = s.status === 'requested' || s.status === 'active';
  bot('wa-q', 'Now link your WhatsApp. Linking sends no messages.');
  if (!s.wa) {
    if (!(s.errors && s.errors.wa)) bot('wa-wait', '', { typing: true });
    err('wa');
    return done('wa', null);
  }
  if (!s.wa.linked) {
    bot('wa-risk', 'WhatsApp\'s terms don\'t allow automated messages, so it could restrict or ban your number. Link it only if you\'re OK with that.', { tone: 'warn' });
    // A code is the default: it works when the phone with WhatsApp is the
    // one reading this page, where a QR can't be scanned.
    if (s.qrMode) {
      me('wa-mode', 'Scan a QR instead');
      bot('wa-qr', 'WhatsApp › Settings › Linked devices › Link a device. Then scan:', { qr: s.wa.qr || '' });
      err('wa');
      return done('wa', { chips: [{ id: 'phone', label: 'Use phone number instead' }] });
    }
    bot('wa-phone-q', 'What\'s your WhatsApp number? I\'ll give you a code to type in WhatsApp.');
    if (s.phone) me('wa-phone-a', s.phone);
    if (s.wa.code) {
      bot('wa-code', 'In WhatsApp open Settings › Linked devices › Link a device, tap Link with phone number instead, then type:', { code: s.wa.code });
    } else if (s.codeLoading) {
      bot('wa-code-wait', s.codeRefreshing ? 'That code ran out. Getting a new one…' : '', { typing: true, ...(s.codeRefreshing ? { tone: 'dim' } : {}) });
    } else if (s.codeSeen && !(s.errors && s.errors.code)) {
      // A code lasts as long as its linking session, about 160 seconds.
      // Auto-refresh covers normal expiry; this shows once auto-refresh pauses
      // or when the page doesn't have the number to refresh with.
      bot('wa-code-gone', s.phone
        ? 'That code ran out. Tap New code for another, or send a different number.'
        : 'That code ran out. Send your number again for a new one.', { tone: 'dim' });
    }
    err('wa');
    err('code');
    const chips = [];
    if (s.phone && s.codeSeen && !s.wa.code && !s.codeLoading) {
      chips.push({ id: 'new-code', label: 'New code' });
    }
    chips.push({ id: 'qr', label: 'Scan a QR instead' });
    return done('wa', { input: 'phone', chips });
  }
  sys('wa-ok', 'WhatsApp linked', { tone: 'ok' });

  // 3. Groups. The picker stays live, so changing it later saves at once.
  // Later answers (a saved UPI ID, a request) mean the user got past this
  // on another browser, but only a saved pick counts as an answer.
  const later = !!s.upi || asked;
  // A question is open until answered, while being changed, and when its
  // answer failed to save.
  const open = (k) => !(acks[k] || later) || s.edit === k || !!(s.errors && s.errors[k]);
  bot('groups-q', 'Where should I post your offers? Tap them in the order I should try.');
  const g = s.sell;
  if (!g || !g.checked) {
    bot('groups-wait', g && !g.connecting ? 'I couldn\'t check your groups yet. Trying again…' : '', { typing: !g || g.connecting });
    err('groups');
    return done('groups', null);
  }
  bot('groups-pick', '', { groups: g.groups, order: postingOrder(g.groups).map((x) => x.jid) });
  if (!g.groups.some((x) => x.joined)) {
    bot('groups-none', 'You\'re not in any of these yet. Join one on your phone and I\'ll notice.', { tone: 'warn' });
    err('groups');
    return done('groups', null);
  }
  err('groups');
  const picked = postingOrder(g.groups);
  const groupsSaved = g.saved && picked.length > 0;
  if (!groupsSaved || !(acks.groups || later)) {
    return done('groups', { chips: [{ id: 'groups', label: picked.length > 1 ? 'Post in these' : 'Post there', disabled: !groupsSaved }] });
  }
  me('groups-a', picked.map((x) => x.name || x.jid).join(', '));

  // 4. How you sell. A failed save takes the answer back, so the question
  // comes back with the error under it.
  bot('handoff-q', 'A buyer replies to your offer. Who talks to them?');
  if (open('handoff')) {
    err('handoff');
    return done('handoff', { chips: choices('handoff', HANDOFF, g.handoff, s.edit === 'handoff') });
  }
  me('handoff-a', (HANDOFF[g.handoff] || HANDOFF.never)[0], { edit: 'handoff' });
  bot('buyers-q', 'Who can buy?');
  if (open('buyers')) {
    err('buyers');
    return done('buyers', { chips: choices('buyers', BUYERS, g.buyers, s.edit === 'buyers') });
  }
  me('buyers-a', (BUYERS[g.buyers] || BUYERS.anyone)[0], { edit: 'buyers' });

  // 5. UPI, then what a buyer sees with it.
  bot('upi-q', 'Buyers pay you on UPI. What\'s your UPI ID?');
  if (s.upi == null) {
    bot('upi-wait', '', { typing: true });
    return done('upi', null);
  }
  if (!s.upi || s.edit === 'upi') {
    err('upi');
    return done('upi', { input: 'upi', value: s.upi || '', chips: s.upi ? [KEEP] : [] });
  }
  me('upi-a', s.upi, { edit: 'upi' });
  err('upi');
  bot('demo-q', 'Here\'s what a buyer gets:');
  bot('demo', '', { demo: s.upi });

  // 6. Approval.
  const missing = [
    !s.keySet && 'your mess key',
  ].filter(Boolean);
  if (asked) {
    me('ask-a', 'Ask the admins');
    if (s.status === 'active') {
      bot('in', 'You\'re in. Opening messwa…', { tone: 'ok' });
      return done('in', null);
    }
    bot('ask-wait', 'Sent. I\'ll take you in as soon as one says yes.', { waiting: true });
    return done('waiting', null);
  }
  bot('ask-q', missing.length
    ? `Almost there. I still need ${missing.join(' and ')}.`
    : 'That\'s everything. Shall I ask the admins to let you in?');
  err('ask');
  // A group pick still saving can't be asked with.
  return done('ask', { chips: [{ id: 'ask', label: 'Ask the admins', primary: true, disabled: missing.length > 0 || !!g.pending }] });
}

// KEEP backs out of changing an answer.
const KEEP = { id: 'keep', label: 'Keep it' };

// choices lists a question's quick replies. When changing an answer the
// current one is marked and there's a way back.
function choices(key, opts, now, editing) {
  const out = Object.entries(opts).map(([id, [label, sub]]) => ({ id: `${key}:${id}`, label, sub, on: editing && id === now }));
  return editing ? [...out, KEEP] : out;
}

// The steps, in order, for the progress bar.
const STEPS = ['key', 'wa', 'groups', 'handoff', 'buyers', 'upi', 'ask', 'waiting'];
function chatProgress(step) {
  const i = STEPS.indexOf(step);
  return i < 0 ? 1 : i / (STEPS.length - 1);
}

// shouldAutoRefreshCode reports whether an expired phone linking code should
// be refreshed automatically for the same number.
function shouldAutoRefreshCode(s, { hidden = false, refreshes = 0, max = 5 } = {}) {
  if (hidden || refreshes >= max) return false;
  if (!s.wa || s.wa.linked || s.wa.code || s.wa.error) return false;
  if (s.qrMode || !s.phone || !s.codeSeen || s.codeLoading) return false;
  if (s.errors && s.errors.code) return false;
  return chatPlan(s).step === 'wa';
}
