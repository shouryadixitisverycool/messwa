'use strict';
// Video 1: chaos to calm. Selling a spare lunch by hand buries you in
// group spam and DMs. Then messwa's Home: the sale runs itself, a buyer
// pays, the post gets its ✅ and the money lands. Made-up names only.

const stage = document.getElementById('stage');
const calm = document.getElementById('calm');
const capsEl = document.getElementById('caps');
const endEl = document.getElementById('end');

const T_FREEZE = 4.55;
const T_CALM = 5.2;
const T_SOLD = 10.3;
const T_END = 12.0;

const P = {
  Aarav: '#53bdeb', Isha: '#f15c6d', Kabir: '#a5b337', Meera: '#ffbc38', Rohan: '#9d8cff', Tanvi: '#25d366',
  Dev: '#ff8a65', Nisha: '#06cf9c', Arjun: '#e26ab6', Sara: '#5cc3f5', Vikram: '#fa6533', Diya: '#c4a5ff',
};
const COL_X = [110, 690, 1270];
const BODY_H = 960 - 96;

// ---------- chaos columns ----------
// Each column is a list of [arrival, spec]. Ten old messages sit there at t=0.
function arrivals(c, n0 = 10) {
  const arr = [];
  for (let k = n0; k > 0; k--) arr.push(-k);
  let t = 0.2 + c * 0.13, k = 0;
  while (t < T_FREEZE - 0.08) {
    arr.push(t);
    t += lerp(0.6, 0.13, Math.pow(t / T_FREEZE, 1.2)) * (0.78 + 0.44 * hash(c * 97 + k++));
  }
  return arr;
}
const GROUP_NOISE = [
  ['Dev', 'anyone selling bf??'], ['Sara', 'sold'], ['Vikram', 'yuktahar lunch 30/-'], ['Diya', 'need 2 lunch kadamba'],
  ['Arjun', 'wts palash dinner @35'], ['Nisha', null], ['Isha', 'kadamba lunch 35 anyone'], ['Kabir', 'selling bakul snacks 15'],
  ['Meera', 'is yuktahar open on sunday'], ['Rohan', 'lunch kadamba nv 38'], ['Tanvi', 'giving away palash lunch, free'],
  ['Aarav', 'wrong group sorry'], ['Dev', 'pls dm'], ['Vikram', 'sold sold'], ['Arjun', 'kadamba lunch available 40'],
];
const YOU_POSTS = { 0.62: 'selling kadamba non-veg lunch @40', 2.85: 'kadamba nv lunch 40, anyone??' };
const DM = [
  [-11, 0, 'hi'], [-10, 0, 'is the lunch still there'], [-9, 1, 'yes'], [-8, 0, 'nv?'], [-7, 1, 'yes nv'],
  [-6, 0, 'how much'], [-5, 1, '40'], [-4, 0, '35?'], [-3, 1, 'cant, 38?'], [-2, 0, '36 final'], [-1, 1, 'ok 38'],
  [0.45, 0, 'send qr'], [1.15, 0, 'hello?'], [1.7, 1, 'one sec, in class'], [2.25, 0, 'bro'], [2.7, 0, 'paid'],
  [3.05, 0, "where's the qr"], [3.35, 0, '??'], [3.6, 1, 'sending'], [3.82, 0, 'i paid 36 btw'], [4.02, 0, 'bro??'],
  [4.2, 0, 'hello'], [4.36, 0, 'refund then'], [4.47, 0, '???'],
];
const CHATS = [
  ['Sara', 'still available?'], ['Vikram', 'send qr'], ['Diya', 'how much'], ['Arjun', 'can u do 30'], ['Nisha', 'is it non-veg?'],
  ['Kabir', 'is it for today?'], ['Meera', 'paid, check'], ['Rohan', 'hello??'], ['Tanvi', 'taking it'], ['Isha', '35 final?'],
  ['Aarav', 'still there?'], ['Sara', 'pls reply'], ['Vikram', 'bro'], ['Diya', 'ok 40 send qr'],
];
const initials = (n) => n[0];

function colShell(c, title, sub, avHtml, avBg, listMode) {
  const col = h('div', 'col', stage);
  col.style.left = COL_X[c] + 'px';
  const head = h('div', 'col-head', col);
  const av = h('div', 'col-av', head, avHtml); av.style.background = avBg;
  const tx = h('div', '', head);
  h('div', 'col-name', tx, title);
  const subEl = h('div', 'col-sub', tx, sub);
  const body = h('div', 'col-body' + (listMode ? ' list' : ''), col);
  return { el: col, body, subEl, items: [] };
}
function bubble(body, who, txt, me, a) {
  const b = h('div', 'bub' + (me ? ' me' : ''), body);
  if (!me && who) { const nm = h('div', 'who', b, who); nm.style.color = P[who]; }
  const t = h('div', 'txt' + (txt == null ? ' del' : ''), b);
  t.textContent = txt == null ? 'This message was deleted' : txt;
  const mins = Math.min(59, 31 + Math.floor((a + 10) * 0.9));
  h('div', 'tm', b, `11:${String(mins).padStart(2, '0')}`);
  return b;
}

const cols = [];
{ // Group: your post, buried twice.
  const c = colShell(0, 'Kadamba Buy/Sell', 'Aarav, Isha, Kabir, Meera and 212 others', messIcon('kadamba'), 'color-mix(in srgb, #f7c548 22%, #111b21)');
  const arr = arrivals(0);
  const youAt = Object.keys(YOU_POSTS).map(Number);
  const all = [...arr.map((a) => ({ a })), ...youAt.map((a) => ({ a, you: YOU_POSTS[a] }))].sort((x, y) => x.a - y.a);
  all.forEach((m, i) => {
    if (m.you) m.el = bubble(c.body, null, m.you, true, m.a);
    else { const [w, tx] = GROUP_NOISE[(i * 7 + 3) % GROUP_NOISE.length]; m.el = bubble(c.body, w, tx, false, m.a); }
    c.items.push(m);
  });
  cols.push(c);
}
{ // Chats list: new DMs land on top.
  const c = colShell(1, 'Chats', '14 unread chats', '<svg viewBox="0 0 24 24" width="30" height="30"><path fill="#fff" d="M12 2a10 10 0 0 0-8.6 15.1L2 22l5-1.3A10 10 0 1 0 12 2Z"/></svg>', '#25d366', true);
  c.list = true;
  const arr = [-4, -3, -2, -1, ...arrivals(1, 0).filter((a) => a > 0.3)].slice(0, 4 + CHATS.length);
  arr.forEach((a, i) => {
    const [who, pv] = CHATS[i % CHATS.length];
    const r = h('div', 'row', c.body);
    const av = h('div', 'av', r, initials(who)); av.style.background = P[who];
    const mid = h('div', 'mid', r); h('div', 'nm', mid, who); h('div', 'pv', mid, pv);
    const rt = h('div', 'rt', r); h('div', 'tt', rt, `11:${String(Math.min(59, 33 + i)).padStart(2, '0')}`);
    h('div', 'ub', rt, String(1 + Math.floor(hash(i * 5) * 4)));
    c.items.push({ a, el: r });
  });
  cols.push(c);
}
{ // One buyer's DM.
  const c = colShell(2, 'Dev', 'typing…', 'D', P.Dev, false);
  c.subEl.classList.add('typing');
  DM.forEach(([a, me, tx]) => c.items.push({ a, el: bubble(c.body, 'Dev', tx, !!me, a) }));
  c.items.forEach((m) => { const w = m.el.querySelector('.who'); if (w) w.remove(); });
  cols.push(c);
}

// ---------- calm: Home ----------
const hero = h('div', 'hero', calm);
const orb = h('div', 'orb', hero, '<i class="orb-glow"></i><i class="orb-body"></i><i class="orb-body b2"></i><i class="orb-ring"></i><i class="orb-ring"></i>');
const [orbGlow, orbB1, orbB2, ring1, ring2] = orb.children;
const sparks = [0, 1, 2].map(() => h('i', 'spark', orb));
const verdictA = h('div', 'verdict', hero, 'Selling<br>kadamba lunch');
const verdictB = h('div', 'verdict', hero, 'All good.<br><span id="wk">₹190</span> this week.');
const wk = verdictB.querySelector('#wk');
const sinceA = h('div', 'since', hero, '');
const sinceB = h('div', 'since', hero, 'Since 11:30: 1 sold, ₹40.');

const card = h('div', 'card', calm);
const lh = h('div', 'lh', card);
const lhDot = h('i', 'dot', lh);
const lhT = h('div', 'tt', lh, `<span style="width:34px;height:34px;display:block">${icon('lunch')}</span><b>Lunch</b><small>Kadamba · non-veg</small>`);
const tag = h('span', 'tag', lh, 'Selling');
const clock = h('div', 'clock', lh, '<svg viewBox="0 0 40 40"><circle class="bg" cx="20" cy="20" r="16"/><circle class="arc" cx="20" cy="20" r="16" stroke-dasharray="100.5"/></svg><span></span>');
const arc = clock.querySelector('.arc'), clockTxt = clock.querySelector('span');
void lhT;
h('div', 'note', card, 'On autopilot. Buyers who would need you are skipped.');
const track = h('div', 'track', card);
h('i', 'bar', track); const range = h('i', 'range', track);
const FLOOR = 30, ASK = 45, LO = 25, HI = 50;
const px = (v) => ((v - LO) / (HI - LO)) * 100;
st(range, { left: px(FLOOR) + '%', width: px(ASK) - px(FLOOR) + '%' });
for (const v of [FLOOR, ASK]) { const l = h('span', 'lab', track, '₹' + v); l.style.left = px(v) + '%'; }
const pinDev = h('div', 'pin t-talk', track, '<b>₹30</b><i></i>');
const pinSara = h('div', 'pin t-talk', track, '<b>₹35</b><i></i>');
const empty = h('div', 'empty', card, 'No replies yet. The offer is up in your groups.');
const buyers = h('div', 'buyers', card);
function buyerRow(name) {
  const r = h('div', 'buyer', buyers);
  const f = h('div', 'face', r, name[0]);
  h('div', 'bn', r, name);
  const chips = h('div', 'chips', r);
  const s = h('div', 'bs', r, '');
  return { r, f, chips, s };
}
const rowDev = buyerRow('Dev');
const rowSara = buyerRow('Sara');
const posted = h('div', 'posted', card);
const postedA = `${messIcon('kadamba')}${messIcon('yuktahar')}${messIcon('palash')}<span>Posted in 3 groups · asking ₹45</span>`;
const postedB = `<span style="width:34px;height:34px">${TICK_SVG}</span><span>Reacted on all 3 offer posts</span>`;
const flycoin = h('div', 'flycoin', calm, COIN_SVG);

const banner = h('div', 'note-banner', calm, `<div class="ic">${COIN_SVG}</div><div><div class="app">messwa · now</div><div class="ti">Lunch gone. You're ₹40 richer.</div><div class="bd">Sold to Sara for ₹40</div></div>`);

// ---------- captions ----------
function makeCap(html) {
  const e = h('div', 'cap', capsEl);
  const tmp = document.createElement('div'); tmp.innerHTML = html;
  const words = [];
  tmp.childNodes.forEach((n) => {
    const isEm = n.nodeType === 1;
    (n.textContent.match(/\S+/g) || []).forEach((w) => {
      const m = h('span', 'w', e);
      const inner = h(isEm ? 'em' : 'span', '', m); inner.textContent = w;
      words.push(inner);
      e.appendChild(document.createTextNode(' '));
    });
  });
  return { e, words };
}
const CAPS = [
  { c: makeCap('Selling your spare lunch?'), a: 0.2, b: 2.3 },
  { c: makeCap('Post it. Haggle. <em>Chase the payment.</em>'), a: 2.3, b: 4.55 },
  { c: makeCap('Or let <em>messwa</em> sell it for you.'), a: 4.62, b: 7.55 },
  { c: makeCap("You're in class. It's handling it."), a: 7.55, b: 10.25 },
];
function drawCap({ c, a, b }, t) {
  const on = t > a - 0.05 && t < b + 0.05;
  vis(c.e, on);
  if (!on) return;
  c.words.forEach((w, k) => {
    const pin = E.outExpo(prog(t, a + k * 0.045, a + k * 0.045 + 0.55));
    const pout = E.inCubic(prog(t, b - 0.3 + k * 0.012, b + k * 0.012));
    w.style.transform = `translateY(${(1 - pin) * 112 - pout * 112}%)`;
  });
}

// ---------- end card ----------
const coin = h('div', 'coin', endEl, COIN_SVG + '<div class="gl"><i></i></div>');
const glint = coin.querySelector('.gl i');
const nameEl = h('div', 'name', endEl);
const letters = [...'messwa'].map((ch) => h('span', '', nameEl, ch));
const line = h('div', 'line', endEl, 'Set it up once. It sells your <em>spare meals</em>.');
const messRow = h('div', 'messes', endEl);
const messItems = ['kadamba', 'yuktahar', 'palash', 'bakul'].map((m) => {
  const d = h('div', '', messRow, messIcon(m) + `<span>${m.toUpperCase()}</span>`);
  d.style.color = messColor(m);
  return d;
});

// ---------- measure once, after fonts load (see kitReady below) ----------
const MGAP = 12;
function measure() {
  for (const c of cols) {
    c.items.sort((x, y) => x.a - y.a);
    for (const m of c.items) m.h = m.el.offsetHeight;
  }
}
const arrive = (m, t) => E.outCubic(prog(t, m.a, m.a + 0.24));
// Chat columns stack from the bottom; the chats list stacks from the top.
function itemY(c, i, t) {
  const it = c.items;
  if (c.list) {
    let y = 0;
    for (let j = i + 1; j < it.length; j++) y += it[j].h * arrive(it[j], t);
    return y - (1 - arrive(it[i], t)) * it[i].h;
  }
  let y = BODY_H - 22 - it[i].h;
  for (let j = i + 1; j < it.length; j++) y -= (it[j].h + MGAP) * arrive(it[j], t);
  return y + (1 - arrive(it[i], t)) * (it[i].h + MGAP);
}

const ORB_GOLD = [240, 190, 80], ORB_GREEN = [76, 195, 138];

// ---------- render ----------
function draw(t) {
  freshPaint();

  // ----- chaos -----
  const chaosOn = t < 5.5;
  vis(stage, chaosOn);
  if (chaosOn) {
    const cam = 1 + 0.05 * ease(t, 0, T_FREEZE, E.inOutCubic);
    const shake = t < T_FREEZE ? Math.pow(prog(t, 2.4, T_FREEZE), 2) * 4 : 0;
    const f = Math.floor(t * 30);
    st(stage, { tr: `translate(${shake * (hash(f) - .5) * 2}px, ${shake * (hash(f + 7) - .5) * 2}px) scale(${cam})` });
    const frozen = ease(t, T_FREEZE, T_FREEZE + 0.12);
    cols.forEach((c, ci) => {
      const out = E.inCubic(prog(t, 4.7 + ci * 0.07, 5.3 + ci * 0.07));
      st(c.el, {
        op: 1 - out, filter: `saturate(${1 - 0.7 * frozen}) brightness(${1 - 0.35 * frozen})`,
        tr: `translateY(${out * 420}px) rotate(${(ci - 1) * 7 * out}deg)`,
      });
      c.subEl.textContent = ci === 1 ? `${4 + c.items.filter((m) => m.a > 0 && m.a <= t).length + 10} unread chats` : c.subEl.textContent;
      c.items.forEach((m, i) => {
        const y = itemY(c, i, t);
        const show = t >= m.a - 0.01 && y > -m.h - 30 && y < BODY_H;
        vis(m.el, show);
        if (!show) return;
        const a = arrive(m, t);
        const sc = c.list ? 1 : 0.94 + 0.06 * E.outBack(prog(t, m.a, m.a + 0.3));
        st(m.el, { op: Math.min(1, a * 1.6), tr: `translate(0, ${y}px) scale(${sc})`, transformOrigin: m.el.classList.contains('me') ? '100% 100%' : '0 100%' });
      });
    });
  }

  // ----- calm -----
  const calmIn = ease(t, T_CALM, T_CALM + 0.9);
  const endK = ease(t, T_END, T_END + 0.8, E.inOutCubic);
  vis(calm, t >= T_CALM);
  if (t >= T_CALM) {
    st(calm, { op: calmIn * (1 - 0.95 * endK), tr: `scale(${(0.96 + 0.04 * E.outCubic(calmIn)) * (1 - 0.06 * endK)})`, filter: endK > 0 ? `blur(${endK * 12}px)` : 'none' });
    // Orb (home.css live mode, then idle green after the sale).
    const g = ease(t, T_SOLD, T_SOLD + 0.8, E.inOutCubic);
    const rgb = ORB_GOLD.map((v, k) => Math.round(lerp(v, ORB_GREEN[k], g)));
    orb.style.setProperty('--orb', rgb.join(','));
    const pulse = (k) => 0.97 + 0.1 * (0.5 - 0.5 * Math.cos(2 * Math.PI * k));
    st(orbB1, { tr: `rotate(${t * 360 / 14}deg) scale(${pulse(t / 2.4)})`, op: 0.8 + 0.2 * pulse(t / 2.4) });
    st(orbB2, { tr: `rotate(${-t * 360 / 20}deg) scale(${pulse(t / 2.4 + 0.5)})` });
    [ring1, ring2].forEach((r, k) => {
      const p = (((t - k * 1.8) % 3.6) + 3.6) % 3.6 / 3.6;
      const e = E.outCubic(p);
      st(r, { tr: `scale(${0.7 + 0.85 * e})`, op: (p < 0.2 ? p / 0.2 * 0.9 : 0.9 * (1 - (p - 0.2) / 0.8)) * (1 - g) });
    });
    sparks.forEach((s, k) => {
      const p = prog(t, T_SOLD + k * 0.12, T_SOLD + 1.1 + k * 0.12);
      vis(s, p > 0 && p < 1);
      st(s, { inset: '26%', tr: `scale(${0.6 + 1.3 * E.outCubic(p)})`, op: 1 - p });
    });
    // Verdict and since line.
    const vx = ease(t, T_SOLD + 0.32, T_SOLD + 0.85, E.outExpo);
    const vOut = ease(t, T_SOLD + 0.05, T_SOLD + 0.28, E.inCubic);
    st(verdictA, { op: 1 - vOut, tr: `translateY(${-30 * vOut}px)`, filter: vOut > 0 ? `blur(${vOut * 6}px)` : 'none' });
    vis(verdictB, vx > 0);
    st(verdictB, { op: vx, tr: `translateY(${30 * (1 - vx)}px)` });
    wk.textContent = '₹' + Math.round(lerp(150, 190, ease(t, T_SOLD + 0.95, T_SOLD + 1.5, E.outCubic)));
    const nAct = (t >= 6.85) + (t >= 7.55);
    sinceA.textContent = nAct ? `${nAct} buyer${nAct > 1 ? 's' : ''} active` : 'Waiting for buyers';
    st(sinceA, { op: 1 - vOut });
    vis(sinceB, vx > 0);
    st(sinceB, { op: vx, tr: `translateY(${20 * (1 - vx)}px)` });

    // Live card.
    const won = t >= T_SOLD;
    card.classList.toggle('won', won);
    const cardIn = ease(t, T_CALM + 0.3, T_CALM + 1.1, E.outExpo);
    st(card, { op: cardIn, tr: `translateY(${(1 - cardIn) * 40}px)` });
    const beat = ((t % 1.6) / 1.6);
    lhDot.style.boxShadow = won ? 'none' : `0 0 0 ${E.outCubic(beat) * 12}px rgba(233, 180, 76, ${0.6 * (1 - beat)})`;
    tag.textContent = won ? 'Sold' : 'Selling';
    const minsLeft = Math.round(lerp(65, 49, prog(t, T_CALM, T_SOLD)));
    clockTxt.textContent = won ? 'Ended' : `${Math.floor(minsLeft / 60) ? '1h ' : ''}${minsLeft % 60}m left`;
    arc.setAttribute('stroke-dashoffset', String(100.5 * (1 - (won ? 0 : minsLeft / 120))));

    const rowsOn = t >= 6.85;
    vis(empty, !rowsOn);
    vis(buyers, rowsOn);
    const setRow = (row, at, tone, status, chips) => {
      const k = E.outExpo(prog(t, at, at + 0.5));
      vis(row.r, t >= at);
      row.r.className = 'buyer t-' + tone;
      st(row.r, { op: k, tr: `translateX(${(1 - k) * 40}px)` });
      row.s.textContent = status;
      const html = chips.map(([cls, sm, b]) => `<div class="chip ${cls}"><small>${sm}</small><b>${b}</b></div>`).join('');
      if (row.chips.innerHTML !== html) row.chips.innerHTML = html;
    };
    // Dev.
    if (t < 7.2) setRow(rowDev, 6.85, 'talk', 'Haggling', [['', 'They offered', '₹30']]);
    else if (t < 8.45) setRow(rowDev, 6.85, 'talk', 'Haggling', [['', 'They offered', '₹30'], ['', 'Bot asked', '₹42']]);
    else if (t < T_SOLD + 0.15) setRow(rowDev, 6.85, 'wait', 'Waiting their turn', [['', 'Bot asked', '₹42']]);
    else setRow(rowDev, 6.85, 'gone', 'Told sold', []);
    // Sara.
    if (t < 7.9) setRow(rowSara, 7.55, 'talk', 'Haggling', [['', 'They offered', '₹35']]);
    else if (t < 8.45) setRow(rowSara, 7.55, 'talk', 'Haggling', [['', 'They offered', '₹35'], ['', 'Bot asked', '₹40']]);
    else if (t < 9.3) {
      const left = 299 - Math.floor((t - 8.45) * 9);
      setRow(rowSara, 7.55, 'check', `Asked to pay · ${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`, [['deal', 'Deal', '₹40']]);
    } else if (t < T_SOLD) setRow(rowSara, 7.55, 'pay', 'Paying ₹40', [['deal', 'Deal', '₹40']]);
    else setRow(rowSara, 7.55, 'pay', 'Bought it', [['deal', 'Paid', '₹40']]);
    // Pins on the price track.
    const pd = ease(t, 6.85, 7.25, E.outBack);
    vis(pinDev, t >= 6.85);
    pinDev.className = 'pin ' + (t < 8.45 ? 't-talk' : t < T_SOLD + 0.15 ? 't-wait' : 't-gone');
    st(pinDev, { left: px(30) + '%', op: clamp(pd), tr: `translateX(-50%) translateY(${(1 - pd) * 16}px)` });
    const ps = ease(t, 7.55, 7.95, E.outBack);
    const sv = lerp(35, 40, ease(t, 8.45, 8.95, E.inOutCubic));
    vis(pinSara, t >= 7.55);
    pinSara.className = 'pin ' + (t < 8.45 ? 't-talk' : 't-pay');
    pinSara.querySelector('b').textContent = '₹' + Math.round(sv);
    st(pinSara, { left: px(sv) + '%', op: clamp(ps), tr: `translateX(-50%) translateY(${(1 - ps) * 16}px)` });
    const ph = won ? postedB : postedA;
    if (posted.dataset.k !== String(won)) { posted.innerHTML = ph; posted.dataset.k = String(won); }

    // A coin flies from Sara's row to the verdict.
    const fc = prog(t, T_SOLD + 0.1, T_SOLD + 0.7);
    vis(flycoin, fc > 0 && fc < 1);
    if (fc > 0 && fc < 1) {
      const sr = rowSara.r.getBoundingClientRect();
      const x0 = 1040 + 690, y0 = sr.top + 52 - 0, x1 = 140 + 410, y1 = 280 + 340;
      const e = E.inOutCubic(fc);
      st(flycoin, { left: lerp(x0, x1, e) - 36 + 'px', top: lerp(y0, y1, e) - 36 - Math.sin(Math.PI * e) * 160 + 'px', tr: `scale(${1 - 0.5 * e}) rotate(${e * 540}deg)`, op: 1 - prog(t, T_SOLD + 0.62, T_SOLD + 0.7) });
    }
    // Notification.
    const bn = win(t, T_SOLD + 0.15, T_END + 0.1, 0.55, 0.35, E.outExpo, E.inCubic);
    vis(banner, bn > 0.001);
    st(banner, { op: bn, tr: `translateY(${(1 - bn) * -160}px) scale(${0.96 + 0.04 * bn})` });
  }

  for (const c of CAPS) drawCap(c, t);

  // ----- end card -----
  const endOn = t >= T_END + 0.2;
  vis(endEl, endOn);
  if (endOn) {
    const ck = E.spring(prog(t, T_END + 0.25, T_END + 1.05), .4);
    const fl = Math.sin((t - T_END) * 2.2) * 6;
    st(coin, { op: clamp(prog(t, T_END + 0.25, T_END + 0.4)), tr: `translateY(${fl}px) rotate(${(1 - ck) * -40}deg) scale(${ck})` });
    st(glint, { left: lerp(-60, 130, E.inOutCubic(prog(t, 13.35, 13.95))) + '%' });
    letters.forEach((e, k) => {
      const a0 = T_END + 0.5 + k * 0.055;
      const lk = E.spring(prog(t, a0, a0 + 0.55), .35);
      st(e, { op: clamp(prog(t, a0, a0 + 0.1)), tr: `translateY(${(1 - lk) * 60}px) scale(${0.6 + 0.4 * lk})` });
    });
    const lk = ease(t, T_END + 0.95, T_END + 1.6, E.outExpo);
    st(line, { op: lk, tr: `translateY(${(1 - lk) * 26}px)` });
    messItems.forEach((d, k) => {
      const mk = ease(t, T_END + 1.35 + k * 0.08, T_END + 1.85 + k * 0.08, E.outExpo);
      st(d, { op: mk, tr: `translateY(${(1 - mk) * 20}px)` });
    });
  }
}

// The story was cut for 15 seconds. These knots stretch it to 26 so each
// beat stays on screen long enough to read; the busiest parts stretch most.
const KNOTS = [[0, 0], [2.3, 3.45], [4.55, 7.05], [5.2, 8.35], [6.85, 10.85], [8.45, 14.85], [10.3, 19.0], [12.0, 22.4], [15, 26]];
window.renderAt = (T) => draw(warp(KNOTS, T));

kitReady([], measure).then(() => window.renderAt(0));
