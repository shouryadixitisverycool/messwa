'use strict';

// Home's live sales (live.js): a card per running sale, yours first, then
// friends'. Each card has its price range with every buyer's offer pinned
// on it, a row per buyer sorted by who needs you, and the chat under a row
// once you open it.
//
// app.js loads api/state (D); home.js calls liveRender after each one.
// sale.js gives the buyer sheet and the action forms (openBuyerSheet,
// saleActionForm, openTaskMenu, chatLink). Buyer names and messages are
// untrusted and only reach the page through textContent.
//
// The welcome tour (tour.js) puts up one practice sale with liveDemo(v):
// a sale only this page knows about, drawn first, whose chats come from
// v.chats instead of the server. tour.js catches its buttons, so nothing
// it does reaches api/sell-action.
//
// The pure helpers come first so live_test.cjs can load them in node.

const liveRup = (x) => '₹' + (Number.isInteger(x) ? x.toLocaleString('en-IN') : Number(x).toFixed(2));
const liveMeal = (v) => v.base_meal || String(v.meal || '').split('#')[0];
const liveCap = (s) => (s ? s[0].toUpperCase() + s.slice(1) : s);

// PAY_SECS is a buyer's turn to pay, payTurn in buyer_text.go.
const LIVE_PAY_SECS = 300;

// Why the bot parked a buyer, from the note negotiate.go writes.
function liveReason(b) {
  const n = b.note || '';
  if (b.refund) return `Refund ${liveRup(b.refund)} due`;
  if (b.refund_unknown) return 'Refund due, check UPI';
  if (/lowest/.test(n)) return 'Below your lowest';
  if (/couldn't read|could not read/.test(n)) return "Payment couldn't be read";
  if (/other than WhatsApp Pay/.test(n)) return 'Paid another way';
  if (/says they paid/.test(n)) return 'Says they paid';
  if (/limit of/.test(n)) return 'Hit the message limit';
  if (/matches no price/.test(n)) return 'Paid the wrong amount';
  return 'Needs you';
}

const liveHas = (b, kind) => (b.events || []).some((e) => e.kind === kind);

// liveBuyer is how a row reads: tone (need, pay, check, wait, talk, gone),
// the words under the name, the price on the right and the price pinned on
// the track, a countdown [from, until] when one runs, and rank to sort by.
function liveBuyer(b, v) {
  const price = b.refund || b.agreed || b.asked || b.offer || b.ask || 0;
  const pin = b.agreed || b.asked || b.offer || 0;
  const out = (tone, word, rank, extra) => ({ tone, word, rank, price, pin, timer: null, ...extra });
  if (b.muted) return out('gone', 'Muted', 9);
  if (b.refund || b.refund_unknown || b.state === 'parked') return out('need', liveReason(b), 0);
  // A buyer still in their pay window keeps the countdown, picture or not,
  // like look() in sale.js.
  if (b.state === 'offered') {
    const amt = b.asked || b.agreed;
    return out('pay', amt ? `Paying ${liveRup(amt)}` : 'Asked to pay', 2,
      b.pay_until ? { timer: [b.pay_until - LIVE_PAY_SECS, b.pay_until] } : {});
  }
  if (liveHas(b, 'image') && !liveHas(b, 'qr_sent') && b.state !== 'bought') return out('check', 'Sent a picture', 1);
  if (b.state === 'handed_off') return out('check', 'Handed to you', 1);
  if (b.state === 'agreed') return out('wait', 'Agreed, next in line', 3);
  if (b.state === 'negotiating') {
    let from = b.joined || 0;
    for (const e of b.events || []) if ((e.kind === 'bot_said' || e.kind === 'revived') && e.at > from) from = e.at;
    return out('talk', 'Haggling', 4, b.quiet_until ? { timer: [from, b.quiet_until] } : {});
  }
  if (b.state === 'queued') return out('talk', 'Waiting their turn', 5);
  if (b.state === 'bought') return out('pay', 'Bought it', 2, { pin: b.asked || b.agreed || 0 });
  const word = { passed: 'Passed', timed_out: 'Timed out', skipped: 'Skipped', told_sold: 'Told sold' }[b.state] || liveCap(String(b.state || '').replace(/_/g, ' '));
  return out('gone', word, 9);
}

// liveRows splits a sale's buyers into the rows to show, most urgent first
// and then in the order they arrived, and the finished ones folded at the
// bottom. Only a change of rank moves a row, so a row you are reading (or
// about to tap Sold on) doesn't jump when another buyer speaks.
function liveRows(v) {
  const rows = (v.buyers || []).map((b) => ({ b, l: liveBuyer(b, v) }));
  rows.sort((x, y) => x.l.rank - y.l.rank || (x.b.joined || 0) - (y.b.joined || 0) || (x.b.key < y.b.key ? -1 : x.b.key > y.b.key ? 1 : 0));
  return { active: rows.filter((r) => r.l.tone !== 'gone'), done: rows.filter((r) => r.l.tone === 'gone') };
}

// liveSales are the running sales Home shows: your meals, then extras sold
// on their own, then friends', each soonest to end first. The order never
// depends on buyers, so cards stay put while you use them.
function liveSales(D) {
  const list = ((D && D.sales) || []).filter((v) => v.state === 'active');
  const group = (v) => (v.for_friend ? 2 : v.extra ? 1 : 0);
  return list.slice().sort((a, b) => group(a) - group(b) || (a.ends || 0) - (b.ends || 0) || a.id - b.id);
}

// liveTitle is a sale's card title and the tag beside it.
function liveTitle(v) {
  const meal = liveCap(liveMeal(v));
  if (v.for_friend) return { title: meal, tag: v.friend ? `${v.friend}'s` : "A friend's" };
  if (v.extra) return { title: `${meal} · ${v.extra}`, tag: '' };
  return { title: meal, tag: '' };
}

// liveVerdict is the line over the orb while sales run: "Selling dinner",
// "Selling 2 dinners" when every sale is the same meal, else "Selling 3
// meals". needs is the buyers who need you, said under it.
function liveVerdict(sales) {
  if (!sales.length) return '';
  const word = (v) => (v.extra ? `${liveMeal(v)} ${v.extra.toLowerCase()}` : liveMeal(v));
  if (sales.length === 1) return `Selling ${word(sales[0])}`;
  const same = sales.every((v) => word(v) === word(sales[0]));
  const plural = (w) => (w.endsWith('s') ? w : /(ch|sh|x)$/.test(w) ? w + 'es' : w + 's');
  return same ? `Selling ${sales.length} ${plural(word(sales[0]))}` : `Selling ${sales.length} meals`;
}

// liveQueued reports whether an active sale is waiting in the cross-account
// posting queue before its first group post goes out. The server sends queue
// only until a post lands, so failed post rows don't hide it.
function liveQueued(v) {
  return !!(v && v.state === 'active' && v.queue && v.queue.position > 0);
}

// liveQueueText formats a queued sale's slot status using fmtTime(unixSec).
function liveQueueText(v, fmtTime) {
  if (!liveQueued(v)) return '';
  const q = v.queue;
  const waitPos = q.wait_pos || 1;
  const when = q.next_at && fmtTime ? (waitPos > 1 ? ` · next slot ${fmtTime(q.next_at)}` : ` · posting by ${fmtTime(q.next_at)}`) : '';
  return `Queued · #${q.position} of ${q.total}${when}`;
}

// liveSub is the line under that verdict: whose meals they are and how many
// buyers need you.
function liveSub(sales) {
  const parts = [];
  const friends = sales.filter((v) => v.for_friend).map((v) => (v.friend ? `${v.friend}'s` : "a friend's"));
  const mine = sales.some((v) => !v.for_friend);
  if (friends.length) {
    const names = [...new Set(friends)];
    parts.push(mine ? `Yours and ${names.join(', ')}` : liveCap(names.join(', ')));
  }
  const need = sales.reduce((n, v) => n + liveRows(v).active.filter((r) => r.l.tone === 'need').length, 0);
  const active = sales.reduce((n, v) => n + liveRows(v).active.length, 0);
  if (need) parts.push(need === 1 ? '1 buyer needs you' : `${need} buyers need you`);
  else if (active) parts.push(active === 1 ? '1 buyer active' : `${active} buyers active`);
  else if (sales.length && sales.every((v) => liveQueued(v))) {
    parts.push(sales.length === 1 ? `Queued #${sales[0].queue.position} of ${sales[0].queue.total}` : 'Queued for a group slot');
  } else parts.push('Waiting for buyers');
  return parts.join(' · ');
}

// liveTrack is the price bar: lo and hi bound it with room either side, so
// your range and every pinned offer fit.
function liveTrack(v, rows) {
  const ps = [v.min, v.max, ...rows.map((r) => r.l.pin).filter((p) => p > 0)];
  let lo = Math.min(...ps), hi = Math.max(...ps);
  const pad = Math.max(5, (hi - lo) * 0.15);
  lo = Math.max(0, Math.floor((lo - pad) / 5) * 5);
  hi = Math.ceil((hi + pad) / 5) * 5;
  const at = (p) => ((p - lo) / (hi - lo)) * 100;
  // Pins closer than 7% apart lift one step so neither hides the other.
  // One step is all the track has room for; a third close pin shares it.
  const pins = rows.filter((r) => r.l.pin > 0).map((r) => ({ key: r.b.key, tone: r.l.tone, at: at(r.l.pin), lift: 0 }))
    .sort((a, b) => a.at - b.at);
  for (let i = 1; i < pins.length; i++) {
    const near = pins.slice(0, i).filter((p) => pins[i].at - p.at < 7);
    if (near.some((p) => p.lift === 0)) pins[i].lift = 1;
  }
  return { lo, hi, min: at(v.min), max: at(v.max), pins };
}

// liveSteps is the haggle as a run of prices, theirs and the bot's, last
// few only.
function liveSteps(b) {
  const out = [];
  for (const e of b.events || []) {
    if (e.kind === 'read' && String(e.text || '').startsWith('offer') && e.n) out.push({ who: 'them', n: e.n });
    else if ((e.kind === 'bot_said' || e.kind === 'agreed') && e.n) out.push({ who: 'bot', n: e.n, deal: e.kind === 'agreed' });
  }
  // A repeat of the same price by the same side says nothing new.
  const steps = out.filter((s, i) => !(i && out[i - 1].who === s.who && out[i - 1].n === s.n));
  return steps.slice(-5);
}

// liveInitial is the letter on a buyer's face.
function liveInitial(b) {
  const s = String(b.name || '').trim();
  const ch = s ? [...s][0] : '#';
  return /\p{L}|\p{N}/u.test(ch) ? ch.toUpperCase() : '#';
}

if (typeof module !== 'undefined') {
  module.exports = { liveBuyer, liveRows, liveSales, liveTitle, liveVerdict, liveSub, liveTrack, liveSteps, liveInitial, liveReason, liveQueued, liveQueueText };
}

// ---------- the page ----------

if (typeof document !== 'undefined' && document.getElementById('liveSales')) {
  const box = document.getElementById('liveSales');
  const I = (body) => `<svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${body}</svg>`;
  const ICON = {
    chev: I('<path d="m6 9 6 6 6-6"/>'),
    arrow: I('<path d="M5 12h14m-5-5 5 5-5 5"/>'),
    friend: I('<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20c.8-3.5 3.3-5.5 6.5-5.5s5.7 2 6.5 5.5M16 4.8a3.5 3.5 0 0 1 0 6.4M18 14.8c1.8.8 3 2.6 3.5 5.2"/>'),
  };
  const svg = (k) => svgEl(ICON[k]);
  const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
  const hmz = (u) => new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: tz() }).format(u * 1000);
  const clock = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`;

  // Cards and rows keep their elements across redraws, so an open row, its
  // chat and its scroll survive every api/state.
  const cards = new Map(); // sale id -> card element
  const open = new Set(); // `${sale id}:${buyer key}` of open rows
  const chats = new Map(); // same key -> { at, sig, busy }
  const showDone = new Set(); // sale ids whose finished buyers are listed
  let demo = null; // the welcome tour's practice sale, or null

  function render() {
    const sales = liveSales(D);
    if (demo) sales.unshift(demo);
    box.hidden = !sales.length;
    const keep = new Set(sales.map((v) => v.id));
    for (const [id, c] of cards) if (!keep.has(id)) { c.remove(); cards.delete(id); }
    let at = box.firstChild;
    for (const v of sales) {
      let c = cards.get(v.id);
      if (!c) { c = cardShell(v); cards.set(v.id, c); }
      fillCard(c, v);
      if (at === c) at = c.nextSibling;
      else box.insertBefore(c, at);
    }
    tick();
  }

  function cardShell(v) {
    const c = el('section', 'live-sale' + (v.for_friend ? ' is-friend' : '') + (v.demo ? ' is-demo' : ''));
    const head = el('div', 'live-head');
    const dot = el('span', 'live-dot');
    dot.setAttribute('aria-hidden', 'true');
    const title = el('div', 'live-title');
    const ring = el('div', 'live-clock');
    ring.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" class="bg"/><circle cx="12" cy="12" r="9" class="arc" pathLength="100" stroke-dasharray="100"/></svg>';
    ring.append(el('span', 'live-left'));
    head.append(dot, title, ring);
    const note = el('p', 'live-note');
    const track = el('div', 'live-track');
    track.setAttribute('aria-hidden', 'true');
    const list = el('ul', 'live-buyers');
    list.setAttribute('aria-label', 'Buyers');
    const empty = el('p', 'live-empty', 'No replies yet. The offer is up in your groups.');
    const done = el('button', 'live-done');
    done.type = 'button';
    done.addEventListener('click', () => {
      if (showDone.has(v.id)) showDone.delete(v.id); else showDone.add(v.id);
      render();
    });
    const doneList = el('ul', 'live-buyers done');
    const foot = el('div', 'live-foot');
    const prices = el('button', 'live-pill', 'Edit prices');
    prices.type = 'button';
    prices.addEventListener('click', () => {
      const cur = (D.sales || []).find((x) => x.id === v.id) || v;
      if (typeof openTaskMenu !== 'function' || !openTaskMenu(cur, 'prices')) location.href = 'sales.html';
    });
    const stop = el('button', 'live-pill stop', 'Stop selling');
    stop.type = 'button';
    stop.addEventListener('click', () => {
      const cur = (D.sales || []).find((x) => x.id === v.id) || v;
      saleActionForm(cur, 'stop');
    });
    foot.append(prices, stop);
    c.append(head, note, track, list, empty, done, doneList, foot);
    return c;
  }

  function fillCard(c, v) {
    const { title, tag } = liveTitle(v);
    const queued = liveQueued(v);
    const qTag = queued ? `Queued #${v.queue.position}` : '';
    const qTitle = queued ? liveQueueText(v, hmz) : '';
    c.classList.toggle('is-queued', queued);
    c.setAttribute('aria-label', `${tag ? tag + ' ' : 'Your '}${liveMeal(v)} sale`);
    const t = c.querySelector('.live-title');
    const sub = [v.mess, v.diet].filter(Boolean).join(' · ');
    const sig = JSON.stringify([title, tag, qTag, qTitle, sub]);
    if (t.dataset.sig !== sig) {
      t.dataset.sig = sig;
      const name = el('b', '', title);
      t.replaceChildren(name);
      if (tag) {
        const tg = el('span', 'live-tag');
        tg.append(svg('friend'), document.createTextNode(tag));
        t.append(tg);
      }
      if (qTag) {
        const qt = el('span', 'live-tag queue', qTag);
        qt.title = qTitle;
        t.append(qt);
      }
      if (sub) t.append(el('small', '', sub));
    }
    const ring = c.querySelector('.live-clock');
    ring.dataset.from = v.started || 0;
    ring.dataset.until = v.ends || 0;
    ring.title = v.ends ? `Ends ${hmz(v.ends)}` : '';

    const { active, done } = liveRows(v);
    const qLine = queued ? liveQueueText(v, hmz) : '';
    const note = c.querySelector('.live-note');
    const noteParts = [];
    if (v.for_friend) noteParts.push('Kept out of your totals');
    else if (v.autopilot) noteParts.push('On autopilot. Buyers who would need you are skipped.');
    if (qLine && active.length > 0) noteParts.push(qLine);
    note.textContent = noteParts.join(' · ');
    note.hidden = !note.textContent;

    drawTrack(c.querySelector('.live-track'), v, active);
    // One map over both lists, so a buyer who moves between them keeps
    // their row, open state, chat and all.
    const lists = c.querySelectorAll('.live-buyers');
    const have = new Map([...lists].flatMap((l) => [...l.children]).map((li) => [li.dataset.key, li]));
    drawRows(lists[0], v, active, have);
    const empty = c.querySelector('.live-empty');
    empty.hidden = active.length > 0;
    empty.classList.toggle('is-queue', queued);
    if (queued) {
      empty.textContent = `${qLine}. Posts to your groups when your slot opens.`;
    } else {
      empty.textContent = 'No replies yet. The offer is up in your groups.';
    }
    const btn = c.querySelector('.live-done');
    btn.hidden = !done.length;
    const shown = showDone.has(v.id);
    btn.setAttribute('aria-expanded', String(shown));
    btn.textContent = shown ? 'Hide finished buyers' : done.length === 1 ? '1 more passed or dropped' : `${done.length} more passed or dropped`;
    const dl = c.querySelector('.live-buyers.done');
    dl.hidden = !shown || !done.length;
    drawRows(dl, v, shown ? done : [], have);
    for (const li of have.values()) li.remove();
  }

  function drawTrack(track, v, rows) {
    const tr = liveTrack(v, rows);
    const sig = JSON.stringify(tr);
    if (track.dataset.sig === sig) return;
    track.dataset.sig = sig;
    const bar = el('div', 'bar');
    const range = el('div', 'range');
    range.style.left = tr.min + '%';
    range.style.right = (100 - tr.max) + '%';
    const lab = (p, pct) => { const l = el('span', 'lab', liveRup(p)); l.style.left = pct + '%'; return l; };
    const kids = [bar, range, lab(v.min, tr.min)];
    if (v.max !== v.min) kids.push(lab(v.max, tr.max));
    const byKey = new Map(rows.map((r) => [r.b.key, r]));
    for (const p of tr.pins) {
      const pin = el('div', `pin t-${p.tone}`);
      pin.style.left = p.at + '%';
      pin.style.setProperty('--lift', p.lift);
      pin.append(el('b', '', liveInitial(byKey.get(p.key).b)), el('i'));
      kids.push(pin);
    }
    track.replaceChildren(...kids);
  }

  function drawRows(list, v, rows, have) {
    let at = list.firstChild;
    for (const r of rows) {
      let li = have.get(r.b.key);
      have.delete(r.b.key);
      if (!li) li = rowShell(v, r.b.key);
      fillRow(li, v, r);
      if (at === li) at = li.nextSibling;
      else list.insertBefore(li, at);
    }
  }

  function rowShell(v, key) {
    const li = el('li', 'live-buyer');
    li.dataset.key = key;
    const k = `${v.id}:${key}`;
    li.id = `attn-parked-${v.id}-${key}`;
    const row = el('button', 'live-row');
    row.type = 'button';
    const face = el('span', 'live-face');
    face.setAttribute('aria-hidden', 'true');
    const who = el('span', 'live-who');
    who.append(el('span', 'live-name'), el('span', 'live-state'));
    const amt = el('span', 'live-amt');
    row.append(face, who, amt, svg('chev'));
    const more = el('div', 'live-more');
    const inner = el('div', 'live-inner');
    const steps = el('div', 'live-steps');
    const chat = el('div', 'live-chat');
    chat.setAttribute('role', 'log');
    chat.setAttribute('aria-label', 'Chat');
    chat.tabIndex = 0; // so a keyboard can scroll it; inert while the row is shut
    const acts = el('div', 'live-acts');
    inner.append(steps, chat, acts);
    const wrap = el('div');
    wrap.append(inner);
    more.append(wrap);
    li.append(row, more);
    row.addEventListener('click', () => {
      if (open.has(k)) open.delete(k); else open.add(k);
      syncOpen(li, k);
      if (open.has(k)) loadChat(li, true);
    });
    syncOpen(li, k);
    return li;
  }

  function syncOpen(li, k) {
    const on = open.has(k);
    li.classList.toggle('open', on);
    li.querySelector('.live-row').setAttribute('aria-expanded', String(on));
    li.querySelector('.live-more').inert = !on;
  }

  function fillRow(li, v, r) {
    const { b, l } = r;
    const k = `${v.id}:${b.key}`;
    li.className = `live-buyer t-${l.tone}`;
    syncOpen(li, k);
    li._sale = v;
    li._buyer = b;
    const name = b.name || (b.phone ? '+' + digits(b.phone) : 'Buyer');
    const face = li.querySelector('.live-face');
    face.textContent = liveInitial(b);
    face.classList.toggle('spin', l.tone === 'pay' && !!l.timer);
    li.querySelector('.live-name').textContent = name;
    const st = li.querySelector('.live-state');
    const sig = JSON.stringify([l.word, l.timer]);
    if (st.dataset.sig !== sig) {
      st.dataset.sig = sig;
      st.replaceChildren(el('span', 'w', l.word));
      if (l.timer) {
        const d = el('span', 'live-drain');
        const i = el('i');
        i.dataset.from = l.timer[0];
        i.dataset.until = l.timer[1];
        d.append(i);
        const left = el('span', 'live-tl');
        left.dataset.until = l.timer[1];
        st.append(d, left);
      }
    }
    li.querySelector('.live-amt').textContent = l.price ? liveRup(l.price) : '';
    li.querySelector('.live-row').setAttribute('aria-label', `${name}: ${l.word}${l.price ? ', ' + liveRup(l.price) : ''}`);

    const steps = liveSteps(b);
    const sbox = li.querySelector('.live-steps');
    const ssig = JSON.stringify([steps, l.tone]);
    if (sbox.dataset.sig !== ssig) {
      sbox.dataset.sig = ssig;
      sbox.replaceChildren();
      steps.forEach((s, i) => {
        if (i) sbox.append(svg('arrow'));
        const last = i === steps.length - 1;
        const chip = el('span', last ? 'end' : s.who === 'bot' ? 'bot' : '', liveRup(s.n));
        chip.title = s.who === 'bot' ? (s.deal ? 'Deal' : 'Bot asked') : 'They offered';
        sbox.append(chip);
      });
      sbox.hidden = !steps.length;
    }

    const acts = li.querySelector('.live-acts');
    const asig = JSON.stringify([b.muted, !!b.phone, v.state]);
    if (acts.dataset.sig !== asig) {
      acts.dataset.sig = asig;
      acts.replaceChildren();
      const btn = (label, cls, fn) => {
        const x = el('button', 'live-pill' + (cls ? ' ' + cls : ''), label);
        x.type = 'button';
        x.addEventListener('click', () => fn(li._sale, li._buyer));
        acts.append(x);
      };
      btn('Sold · send QR', 'go', (sv, sb) => saleActionForm(sv, 'sold', sb));
      const link = chatLink(b);
      if (link) {
        const a = el('a', 'live-pill', 'Open chat');
        a.href = link;
        if (link.startsWith('https:')) { a.target = '_blank'; a.rel = 'noopener noreferrer'; }
        acts.append(a);
      }
      btn(b.muted ? 'Unmute' : 'Mute', '', (sv, sb) => saleActionForm(sv, sb.muted ? 'unmute' : 'mute', sb));
      btn('Details', 'quiet', (sv, sb) => openBuyerSheet(sv, sb.key));
    }
    if (open.has(k)) loadChat(li, false);
  }

  // loadChat fetches the conversation for an open row: at once when it
  // opens, then at most every 10s while it stays open and Home redraws.
  // chats keeps the last messages per buyer; the box remembers which it
  // shows, so a fresh box draws them before any fetch.
  async function loadChat(li, now) {
    const v = li._sale, b = li._buyer;
    if (v.demo) { showChat(li.querySelector('.live-chat'), (v.chats && v.chats[b.key]) || [], b, ''); return; }
    const k = `${v.id}:${b.key}`;
    const st = chats.get(k) || { at: 0, msgs: null, busy: false };
    chats.set(k, st);
    // A row rebuilt while a fetch runs gets a new box: the fetch draws into
    // whichever box is current when it lands.
    st.box = li.querySelector('.live-chat');
    const box = st.box;
    const url = `api/sale-conversation?id=${encodeURIComponent(v.id)}&buyer=${encodeURIComponent(b.key)}`;
    if (st.msgs && !box._ids) showChat(box, st.msgs, b, url);
    if (st.busy || (!now && Date.now() - st.at < 10000)) return;
    st.busy = true;
    st.at = Date.now();
    if (!box._ids) box.replaceChildren(el('p', 'live-chat-note', 'Loading the chat…'));
    try {
      const r = await fetch(url, { cache: 'no-store' });
      if (!r.ok) throw new Error();
      st.msgs = await r.json();
      showChat(st.box, st.msgs, b, url);
    } catch {
      if (!st.box._ids) st.box.replaceChildren(el('p', 'live-chat-note bad', "Couldn't load the chat. Close the row and open it again."));
    } finally {
      st.busy = false;
    }
  }

  // showChat draws msgs into box. When the box already shows the start of
  // the list it only appends the new ones, so a screen reader hears just
  // those. It keeps the view at the bottom unless you scrolled up.
  function showChat(box, msgs, b, url) {
    const sig = JSON.stringify(msgs);
    if (box._sig === sig) return;
    const fresh = !box._ids;
    const stuck = fresh || box.scrollHeight - box.scrollTop - box.clientHeight < 24;
    const was = box.scrollTop;
    const ids = msgs.map((m) => m.id);
    const old = box._ids || [];
    const prefix = old.length && old.length <= ids.length && old.every((id, i) => id === ids[i])
      && JSON.stringify(msgs.slice(0, old.length)) === box._head;
    if (prefix) {
      for (const m of msgs.slice(old.length)) box.append(bubble(m, b, url));
    } else {
      box.replaceChildren();
      if (!msgs.length) box.append(el('p', 'live-chat-note', 'No messages recorded for this sale yet.'));
      for (const m of msgs) box.append(bubble(m, b, url));
    }
    box._ids = ids;
    box._sig = sig;
    box._head = sig;
    if (stuck) box.scrollTop = box.scrollHeight;
    else if (!prefix) box.scrollTop = was;
  }

  function bubble(m, b, url) {
    const row = el('div', 'live-msg ' + (m.from_me ? 'me' : 'them') + (m.checking ? ' check' : ''));
    if (m.checking) row.append(el('span', 'live-msg-check', m.checking));
    const [first, ...rest] = String(m.text || '').split('\n');
    const pay = m.kind === 'payment' && /^Paid INR (\d+)\.(\d\d)$/.exec(first);
    if (pay) {
      row.classList.add('pay');
      row.append(el('b', 'live-pay', `₹${Number(pay[1]).toLocaleString('en-IN')}${pay[2] === '00' ? '' : '.' + pay[2]}`));
      const note = rest.join('\n').replace(/^Note: /, '');
      if (note) row.append(el('span', 'live-text', note));
      row.append(el('small', '', 'WhatsApp Pay'));
    } else if (m.text) {
      row.append(el('span', 'live-text', m.text));
    }
    if (m.media && m.kind === 'image') {
      const img = el('img');
      img.src = url + '&media=' + encodeURIComponent(m.id);
      img.alt = m.from_me ? 'Picture sent to the buyer' : 'Picture the buyer sent';
      img.loading = 'lazy';
      row.append(img);
    } else if (m.media) {
      const a = el('a', 'live-file', `Download ${m.kind}`);
      a.href = url + '&media=' + encodeURIComponent(m.id);
      a.download = 'attachment';
      row.append(a);
    } else if (!m.text && m.kind && m.kind !== 'text') {
      row.append(el('span', 'live-text dim', `${liveCap(m.kind)} unavailable`));
    }
    row.append(el('time', '', hm(m.at)));
    return row;
  }

  // tick moves the clocks and the draining bars between api/state loads.
  function tick() {
    const n = now();
    for (const r of box.querySelectorAll('.live-clock')) {
      const from = +r.dataset.from, until = +r.dataset.until;
      const left = Math.max(0, until - n);
      const frac = until > from ? left / (until - from) : 0;
      r.querySelector('.arc').style.strokeDashoffset = String(100 - frac * 100);
      const mins = Math.ceil(left / 60);
      r.querySelector('.live-left').textContent = !until ? '' : mins >= 60 ? `${Math.floor(mins / 60)}h${mins % 60 ? ` ${mins % 60}m` : ''} left`
        : left >= 60 ? `${mins}m left` : left > 0 ? 'Ending' : 'Ended';
    }
    for (const i of box.querySelectorAll('.live-drain i')) {
      const from = +i.dataset.from, until = +i.dataset.until;
      i.style.transform = `scaleX(${Math.min(1, Math.max(0, (until - n) / Math.max(1, until - from)))})`;
    }
    for (const t of box.querySelectorAll('.live-tl')) t.textContent = clock(Math.max(0, +t.dataset.until - n));
  }
  setInterval(() => { if (document.visibilityState === 'visible' && !box.hidden) tick(); }, 1000);

  // #attn-parked-<sale>-<buyer> opens that buyer's row once it shows.
  let jumped = '';
  function jump() {
    const h = location.hash;
    if (!h.startsWith('#attn-parked-') || h === jumped) return;
    let id;
    try { id = decodeURIComponent(h.slice(1)); } catch { return; }
    const li = document.getElementById(id);
    if (!li || !box.contains(li)) return;
    jumped = h;
    if (!li.classList.contains('open')) li.querySelector('.live-row').click();
    li.scrollIntoView({ block: 'center', behavior: reduced() ? 'auto' : 'smooth' });
  }
  addEventListener('hashchange', jump);

  window.liveRender = () => { render(); jump(); };
  // liveDemo shows the welcome tour's practice sale v, or takes it down
  // (null). v.id must not be a number, so it can't meet a real sale's.
  window.liveDemo = (v) => {
    if (!v && demo) for (const k of [...open]) if (k.startsWith(`${demo.id}:`)) open.delete(k);
    demo = v;
    render();
  };
}
