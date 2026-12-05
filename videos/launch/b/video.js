'use strict';
// Video 3: set it once, forget it. Kinetic type over messwa's real setup
// steps (welcome-plan.js, sell.js, recurring rules), then a week of lunches
// selling on their own and filling the Sell tab's jar. Titles are messwa's
// own sold notifications. Made-up names and numbers.

const cap = (s) => (s ? s[0].toUpperCase() + s.slice(1) : '');
const flashbg = document.getElementById('flashbg');
const setup = document.getElementById('setup');
const week = document.getElementById('week');
const kin = document.getElementById('kin');
const endEl = document.getElementById('end');

const S0 = [1.4, 2.4, 3.4, 4.4], S_OUT = 5.42;
const T_WEEK = 6.85, T_END = 11.9;
const CHECK = (c = '#0b0d12') => `<svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5" fill="none" stroke="${c}" stroke-width="3.4" stroke-linecap="round" stroke-linejoin="round"/></svg>`;

// ---------- kinetic words ----------
function kw(words, top, cls = '') {
  const e = h('div', 'kw ' + cls, kin);
  e.style.top = top + 'px';
  const parts = words.map(([w, g]) => {
    const m = h('span', 'm', e);
    const s = h('span', g ? 'g' : '', m, w);
    e.appendChild(document.createTextNode(' '));
    return s;
  });
  return { e, parts };
}
const K = [
  { w: kw([['SET'], ['IT'], ['UP']], 410), times: [-0.3, 0.1, 0.28], out: 0.68 },
  { w: kw([['ONCE.', 1]], 400, 'px'), times: [0.7], out: 1.38 },
  { w: kw([['THEN']], 290), times: [5.85], out: 6.85 },
  { w: kw([['FORGET'], ['IT.', 1]], 520), times: [6.08, 6.3], out: 6.85 },
];
function drawKw(k, t) {
  const on = t >= k.times[0] - 0.3 && t < k.out + 0.05;
  vis(k.w.e, on);
  if (!on) return;
  k.w.parts.forEach((p, i) => {
    const a = k.times[i];
    const pin = E.outExpo(prog(t, a, a + 0.4));
    const pout = E.inQuart(prog(t, k.out - 0.18, k.out));
    st(p, { tr: `translateY(${(1 - pin) * 130 - pout * 130}%) scale(${1 + 0.25 * (1 - E.outCubic(prog(t, a, a + 0.25)))})`, op: t >= a ? 1 : 0 });
  });
}

// ---------- setup ----------
const stepno = h('div', 'stepno', setup, 'STEP <b>1</b> OF 4');
const stepB = stepno.querySelector('b');
const TITLES = ['Link<br>WhatsApp', 'Pick your<br>groups', 'Set your<br>prices', 'Pick a<br>schedule'];
const titles = TITLES.map((tt) => {
  const e = h('div', 'title', setup);
  const lines = tt.split('<br>').map((l) => h('span', '', h('span', 'm', e), l));
  return { e, lines };
});
const dots4 = h('div', 'dots4', setup, '<i><b></b></i><i><b></b></i><i><b></b></i><i><b></b></i>');
const dotFills = [...dots4.querySelectorAll('b')];
const card = h('div', 'card', setup);
const panes = [0, 1, 2, 3].map(() => h('div', 'pane', card));
// 1. Link WhatsApp (welcome-plan.js).
panes[0].innerHTML = `<div class="q">In WhatsApp open Settings › Linked devices › Link a device, then type:</div><div class="hint">Linking sends no messages.</div>`;
const CODE = 'K7Q2-9XMB';
const codeEl = h('div', 'code', panes[0]);
const codeCells = [...CODE].map((ch) => { const i = h('i', ch === '-' ? 'dash' : '', codeEl, ''); i.dataset.ch = ch; return i; });
const linked = h('div', 'linked', panes[0], `<span class="c">${CHECK()}</span>WhatsApp linked`);
// 2. Groups.
panes[1].innerHTML = '<div class="q">Where should I post your offers? Tap them in the order I should try.</div>';
const GROUPS = [['Kadamba Buy/Sell', 'kadamba'], ["Mess Coupons '26", 'yuktahar'], ['Palash + Bakul Xchange', 'palash']];
const grpEls = GROUPS.map(([n, m]) => {
  const g = h('div', 'grp', panes[1], `<span class="av" style="background:color-mix(in srgb, ${messColor(m)} 22%, #111b21)">${messIcon(m)}</span>${n}`);
  const num = h('span', 'n', g, '');
  return { g, num };
});
const btnGroups = h('div', 'btn', panes[1], 'Post in these');
// 3. Prices (sell.js).
panes[2].innerHTML = '<div class="q">Your lunch price</div>';
const rng = h('div', 'rng', panes[2], '<i class="bar"></i><i class="fill"></i><i class="h lo"></i><i class="h hi"></i><span class="v vlo"></span><span class="v vhi"></span><span class="l llo">never below</span><span class="l lhi">opens at</span>');
const rFill = rng.querySelector('.fill'), hLo = rng.querySelector('.lo'), hHi = rng.querySelector('.hi');
const vLo = rng.querySelector('.vlo'), vHi = rng.querySelector('.vhi'), lLo = rng.querySelector('.llo'), lHi = rng.querySelector('.lhi');
h('div', 'pricenote', panes[2], 'Opens at <b>₹45</b> and haggles down toward the median, reaching <b>₹30</b> only as the meal nears its end. Never goes below <b>₹30</b>.');
// 4. Schedule (recurring rules).
const rule = h('div', 'rule', panes[3], '<small>Rule</small><span class="rn"></span>');
const ruleName = rule.querySelector('.rn');
const wkEl = h('div', 'wk', panes[3]);
h('span', '', wkEl, '');
const DAYS = ['MON', 'TUE', 'WED', 'THU', 'FRI', 'SAT', 'SUN'];
DAYS.forEach((d) => h('span', 'dh', wkEl, d));
const wkCells = {};
for (const meal of ['breakfast', 'lunch', 'snacks', 'dinner']) {
  h('span', 'mh', wkEl, `${icon(meal)}${cap(meal)}`);
  wkCells[meal] = DAYS.map(() => h('span', 'c', wkEl, ''));
}
const btnRule = h('div', 'btn px', panes[3], 'SAVE RULE');

// ---------- week ----------
const wtitle = h('div', 'wtitle', week, 'THIS WEEK');
const wsub = h('div', 'wsub', week, 'Weekday lunches · on autopilot');
const AMTS = [40, 35, 45, 40, 30];
const TOASTS = [
  "Lunch gone. You're ₹40 richer.",
  "Someone's eating your lunch. You're ₹35 up.",
  'Your lunch found a new home · ₹45',
  'Lunch skipped, ₹40 earned',
  "Free money alert: ₹30 for a lunch you weren't eating",
];
const dayAt = (k) => 7.05 + k * 0.78;
const days = AMTS.map((a, k) => {
  const d = h('div', 'day', week);
  d.style.left = 150 + k * 240 + 'px';
  const s = h('div', 'slot', d);
  const mg = h('span', 'mg', s, icon('lunch'));
  const ic = h('span', 'ic', s, '');
  const amt = h('span', 'amt', s, `<span class="r">₹</span>${a}`);
  const bdg = h('span', 'bdg', s, '');
  const ring = h('div', 'ring', d);
  h('div', 'dn', d, DAYS[k]);
  void mg;
  return { d, s, ic, amt, bdg, ring, a };
});
const CLOCK_ART = icon('clock'), COIN_ART = icon('coin');
const LIVE_ART = pix(['...gg...', '..gyyg..', '.gyyyyg.', 'gyyyyyyg', 'gyyyyyyg', '.gyyyyg.', '..gyyg..', '...gg...'], { g: '#c98a12', y: '#ffc53d' });
const toast = h('div', 'toast', week, `<div class="ic">${COIN_SVG}</div><div><div class="ap">messwa · now</div><div class="ti"></div></div>`);
const toastTi = toast.querySelector('.ti');
const recap = h('div', 'recap', week, '<span class="a">5 of 5 spare meals sold</span><span class="b">+₹190</span>');
const jar = h('div', 'jar', week, '<div class="lid"></div><div class="glass"></div><div class="mo">DECEMBER SO FAR</div><div class="am"></div><div class="of">of ₹3,900 mess bill</div>');
const glass = jar.querySelector('.glass'), jarAm = jar.querySelector('.am');
// Coins already in the jar, then one per sale this week.
const coinSpot = (i) => {
  const row = Math.floor(i / 5), col = i % 5;
  return [10 + col * 58 + (row % 2 ? 14 : 0) + (hash(i * 3) - .5) * 8, 420 - 10 - 56 - row * 40 + (hash(i * 5) - .5) * 6];
};
const OLD = 16;
for (let i = 0; i < OLD; i++) { const c = h('span', 'cn', glass, COIN_SVG); const [x, y] = coinSpot(i); st(c, { left: x + 'px', top: y + 'px' }); }
const newCoins = AMTS.map((_, k) => { const c = h('span', 'cn', glass, COIN_SVG); const [x, y] = coinSpot(OLD + k); st(c, { left: x + 'px', top: y + 'px' }); return c; });
const flies = AMTS.map(() => h('div', 'fly', week, COIN_SVG));

// ---------- end card ----------
const coin = h('div', 'coin', endEl, COIN_SVG + '<div class="gl"><i></i></div>');
const glint = coin.querySelector('.gl i');
const nameEl = h('div', 'name', endEl);
const letters = [...'messwa'].map((ch) => h('span', '', nameEl, ch));
const line = h('div', 'line', endEl, 'Set it up once. Get paid for the <em>meals you skip</em>.');

const inr = (n) => '₹' + n.toLocaleString('en-IN');

// ---------- render ----------
function draw(t) {
  freshPaint();
  // Gold flash under "ONCE.".
  const fl = Math.max(0, 1 - prog(t, 0.7, 1.05)) * (t >= 0.7 ? 1 : 0);
  flashbg.style.opacity = String(0.22 * fl);
  for (const k of K) drawKw(k, t);

  // ----- setup -----
  const sOn = t >= S0[0] - 0.4 && t < S_OUT + 0.5;
  vis(setup, sOn);
  if (sOn) {
    const out = ease(t, S_OUT, S_OUT + 0.33, E.inCubic);
    st(setup, { op: 1 - out, tr: `translateY(${-out * 80}px)` });
    const cin = ease(t, S0[0] - 0.25, S0[0] + 0.45, E.outExpo);
    st(card, { tr: `translateX(${(1 - cin) * 900}px) rotate(${(1 - cin) * 6}deg)` });
    const step = S0.filter((s) => t >= s).length - 1;
    stepB.textContent = String(Math.max(1, step + 1));
    st(stepno, { op: ease(t, S0[0] - 0.1, S0[0] + 0.3) });
    dotFills.forEach((d, i) => {
      const end = i < 3 ? S0[i + 1] : S_OUT;
      d.style.transform = `scaleX(${prog(t, S0[i], end)})`;
    });
    titles.forEach((tt, i) => {
      const a = S0[i], b = i < 3 ? S0[i + 1] : S_OUT + 1;
      const on = t >= a - 0.1 && t < b + 0.1;
      vis(tt.e, on);
      if (!on) return;
      tt.lines.forEach((ln, j) => {
        const pin = E.outExpo(prog(t, a + j * 0.06, a + j * 0.06 + 0.45));
        const pout = E.inCubic(prog(t, b - 0.16 + j * 0.03, b + j * 0.03));
        ln.style.transform = `translateY(${(1 - pin) * 105 - pout * 105}%)`;
      });
    });
    panes.forEach((p, i) => {
      const a = S0[i], b = i < 3 ? S0[i + 1] : S_OUT + 1;
      const on = t >= a - 0.25 && t < b + 0.05;
      vis(p, on || (i === 0 && t < a));
      const pin = i === 0 ? 1 : E.outExpo(prog(t, a - 0.05, a + 0.4));
      const pout = E.inCubic(prog(t, b - 0.22, b));
      st(p, { tr: `translateY(${(1 - pin) * 70 - pout * 70}px)`, op: Math.min(pin, 1 - pout) });
    });
    // 1: type the code, then linked.
    codeCells.forEach((c, i) => { const shown = t >= 1.55 + i * 0.05; c.textContent = shown ? c.dataset.ch : ''; c.style.borderColor = shown && c.dataset.ch !== '-' ? '#4cc38a66' : ''; });
    const lk = E.spring(prog(t, 2.05, 2.5), .4);
    st(linked, { op: clamp(prog(t, 2.05, 2.15)), tr: `scale(${0.7 + 0.3 * lk})`, transformOrigin: '0 50%' });
    // 2: tap the groups in order.
    grpEls.forEach((g, i) => {
      const at = 2.62 + i * 0.18;
      const k = E.spring(prog(t, at, at + 0.4), .45);
      vis(g.num, t >= at);
      g.num.textContent = String(i + 1);
      st(g.num, { tr: `scale(${k})` });
      st(g.g, { borderColor: t >= at ? 'rgba(255,197,61,.7)' : '', background: t >= at ? 'rgba(255,197,61,.07)' : '' });
    });
    const press = (at) => 1 - 0.07 * Math.sin(Math.PI * prog(t, at, at + 0.18));
    st(btnGroups, { tr: `scale(${press(3.2)})` });
    // 3: the price handles slide out.
    const pk = ease(t, 3.52, 3.95, E.outExpo);
    const lo = lerp(37.5, 30, pk), hi = lerp(37.5, 45, pk);
    const P = (v) => ((v - 20) / 35) * 100;
    st(hLo, { left: P(lo) + '%' }); st(hHi, { left: P(hi) + '%' });
    st(rFill, { left: P(lo) + '%', width: P(hi) - P(lo) + '%' });
    vLo.textContent = '₹' + Math.round(lo); vHi.textContent = '₹' + Math.round(hi);
    st(vLo, { left: P(lo) + '%' }); st(vHi, { left: P(hi) + '%' }); st(lLo, { left: P(lo) + '%', op: pk }); st(lHi, { left: P(hi) + '%', op: pk });
    // 4: name the rule, light weekday lunches, save.
    const nm = 'Weekday lunches';
    ruleName.textContent = nm.slice(0, Math.max(0, Math.min(nm.length, Math.floor((t - 4.47) / 0.022))));
    wkCells.lunch.forEach((c, i) => {
      const on = i < 5 && t >= 4.8 + i * 0.07;
      c.classList.toggle('on', on);
      c.innerHTML = on ? CLOCK_ART : '';
      st(c, { tr: on ? `scale(${E.spring(prog(t, 4.8 + i * 0.07, 5.15 + i * 0.07), .5)})` : 'none' });
    });
    st(btnRule, { tr: `scale(${press(5.17)})`, background: t >= 5.25 ? 'var(--calm-ok)' : '' });
    btnRule.textContent = t >= 5.25 ? 'SAVED' : 'SAVE RULE';
  }

  // ----- week -----
  const wOn = t >= T_WEEK - 0.05;
  vis(week, wOn);
  if (wOn) {
    const endK = ease(t, T_END, T_END + 0.6, E.inOutCubic);
    st(week, { op: 1 - endK, tr: `scale(${1 - 0.06 * endK})`, filter: endK > 0 ? `blur(${endK * 10}px)` : 'none' });
    const ti = ease(t, T_WEEK, T_WEEK + 0.5, E.outExpo);
    st(wtitle, { op: ti, tr: `translateY(${(1 - ti) * 30}px)` });
    st(wsub, { op: ease(t, T_WEEK + 0.1, T_WEEK + 0.6), tr: `translateY(${(1 - ease(t, T_WEEK + 0.1, T_WEEK + 0.6, E.outExpo)) * 30}px)` });
    let earned = 0, last = -1;
    days.forEach((d, k) => {
      const a0 = dayAt(k);
      const pin = E.spring(prog(t, T_WEEK + k * 0.06, T_WEEK + 0.6 + k * 0.06), .35);
      st(d.d, { op: clamp(prog(t, T_WEEK + k * 0.06, T_WEEK + 0.15 + k * 0.06)), tr: `translateY(${(1 - pin) * 60}px)` });
      const selling = t >= a0 && t < a0 + 0.4, sold = t >= a0 + 0.4;
      if (sold) { earned += d.a; last = k; }
      d.s.classList.toggle('hi', selling);
      d.s.style.setProperty('--accent', selling ? '#ffc53d' : sold ? '#4cc38a' : '#e8ecf3');
      vis(d.ic, !sold);
      d.ic.innerHTML = selling ? LIVE_ART : CLOCK_ART;
      st(d.ic, { tr: selling ? `scale(${1 + 0.08 * Math.sin((t - a0) * 20)})` : 'none', op: selling ? 1 : 0.55 });
      vis(d.amt, sold);
      const sk = E.spring(prog(t, a0 + 0.4, a0 + 0.85), .45);
      st(d.amt, { tr: `scale(${sk})` });
      d.bdg.textContent = sold ? 'SOLD' : selling ? 'SELLING' : 'SCHEDULED';
      d.bdg.style.color = sold ? 'var(--calm-ok)' : selling ? 'var(--gold)' : '#7ea6ff';
      st(d.s, { borderColor: sold ? 'rgba(76,195,138,.55)' : '', background: sold ? 'rgba(76,195,138,.07)' : '' });
      const r = prog(t, a0 + 0.4, a0 + 1.0);
      vis(d.ring, r > 0 && r < 1);
      st(d.ring, { op: 1 - r, tr: `scale(${1 + 0.35 * E.outCubic(r)})`, borderColor: '#4cc38a' });
      // Coin to the jar.
      const f = prog(t, a0 + 0.45, a0 + 1.05);
      vis(flies[k], f > 0 && f < 1);
      if (f > 0 && f < 1) {
        const e = E.inOutCubic(f);
        const [cx, cy] = coinSpot(OLD + k);
        const x0 = 150 + k * 240 + 100, y0 = 450, x1 = 1400 + 30 + cx + 28 + 5, y1 = 250 + 70 + cy + 28 + 5;
        st(flies[k], { left: lerp(x0, x1, e) - 32 + 'px', top: lerp(y0, y1, e) - 32 - Math.sin(Math.PI * e) * 260 + 'px', tr: `rotate(${e * 720}deg) scale(${1 - 0.12 * e})` });
      }
      const landed = t >= a0 + 1.05;
      vis(newCoins[k], landed);
      st(newCoins[k], { tr: landed ? `translateY(${-14 * Math.sin(Math.PI * prog(t, a0 + 1.05, a0 + 1.3))}px)` : 'none' });
    });
    const jk = ease(t, T_WEEK + 0.2, T_WEEK + 0.8, E.outExpo);
    st(jar, { op: jk, tr: `translateX(${(1 - jk) * 120}px)` });
    // Jar amount counts with each landed coin.
    let landedSum = 0;
    days.forEach((d, k) => { landedSum += d.a * ease(t, dayAt(k) + 1.0, dayAt(k) + 1.35); });
    jarAm.textContent = inr(Math.round(1050 + landedSum));
    // Toast: the newest sale's title.
    const recapAt = dayAt(4) + 1.15;
    vis(toast, last >= 0 && t < recapAt + 0.1);
    if (last >= 0) {
      if (toastTi.textContent !== TOASTS[last]) toastTi.textContent = TOASTS[last];
      const a0 = dayAt(last) + 0.4;
      const tk = E.outExpo(prog(t, a0, a0 + 0.35));
      const first = last === 0 ? tk : 1;
      const out = ease(t, recapAt - 0.2, recapAt + 0.05, E.inCubic);
      st(toast, { op: Math.min(first, 1 - out), tr: `translateY(${(1 - tk) * 26 + out * 20}px) scale(${0.97 + 0.03 * tk})` });
    }
    void earned;
    const rk = ease(t, recapAt, recapAt + 0.5, E.outExpo);
    vis(recap, t >= recapAt);
    st(recap, { op: rk, tr: `translateY(${(1 - rk) * 30}px)` });
  }

  // ----- end card -----
  const endOn = t >= T_END + 0.15;
  vis(endEl, endOn);
  if (endOn) {
    const ck = E.spring(prog(t, T_END + 0.2, T_END + 1.0), .4);
    const f = Math.sin((t - T_END) * 2.2) * 6;
    st(coin, { op: clamp(prog(t, T_END + 0.2, T_END + 0.35)), tr: `translateY(${f}px) rotate(${(1 - ck) * -40}deg) scale(${ck})` });
    st(glint, { left: lerp(-60, 130, E.inOutCubic(prog(t, 13.3, 13.9))) + '%' });
    letters.forEach((e, k) => {
      const a0 = T_END + 0.42 + k * 0.05;
      const lk = E.spring(prog(t, a0, a0 + 0.5), .35);
      st(e, { op: clamp(prog(t, a0, a0 + 0.1)), tr: `translateY(${(1 - lk) * 60}px) scale(${0.6 + 0.4 * lk})` });
    });
    const lk = ease(t, T_END + 0.85, T_END + 1.45, E.outExpo);
    st(line, { op: lk, tr: `translateY(${(1 - lk) * 26}px)` });
  }
}

// The story was cut for 15 seconds. These knots stretch it to 28.5 so each
// beat stays on screen long enough to read; the busiest parts stretch most.
const KNOTS = [[0, 0], [1.38, 2.6], [5.42, 11.5], [6.85, 13.8], [11.9, 24.9], [15, 28.5]];
window.renderAt = (T) => draw(warp(KNOTS, T));

kitReady().then(() => window.renderAt(0));
