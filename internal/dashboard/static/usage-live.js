'use strict';

// Live now on the usage page: every meal users are selling through messwa
// right now. /api/usage/events fires when a listing, sale, WhatsApp
// connection or account changes, and each event refetches /api/usage/live.
// Buyers arrive as counts only.

const LV = { data: null, at: 0, filter: 'all', streaming: false, busy: false, again: false, last: 0 };
const LV_MEALS = typeof MEALS !== 'undefined' ? MEALS : ['breakfast', 'lunch', 'snacks', 'dinner'];

function parseLiveUrl(search) {
  if (typeof URLSearchParams !== 'function') return 'all';
  const v = new URLSearchParams(search || '').get('live');
  if (!v || v === 'all') return 'all';
  if (v === 'problems') return 'problems';
  if (LV.data) {
    const meals = new Set((LV.data.tasks || []).map((t) => lvBase(t.meal)));
    return meals.has(v) ? v : 'all';
  }
  return LV_MEALS.includes(v) ? v : 'all';
}
function syncLiveUrl(replace) {
  if (typeof location === 'undefined' || typeof history === 'undefined' || typeof URLSearchParams !== 'function') return;
  const cur = location.search || '';
  const p = new URLSearchParams(cur);
  if (LV.filter && LV.filter !== 'all') p.set('live', LV.filter); else p.delete('live');
  const qs = p.toString();
  const next = qs ? '?' + qs : '';
  if (next === cur) return;
  const url = (location.pathname || '') + next + (location.hash || '');
  if (replace) history.replaceState?.(null, '', url);
  else history.pushState?.(null, '', url);
}
if (typeof location !== 'undefined' && typeof URLSearchParams === 'function') {
  LV.filter = parseLiveUrl(location.search);
  if (new URLSearchParams(location.search || '').has('live')) syncLiveUrl(true);
}

// Server time now, moved on by the time since the last fetch.
const lvNow = () => LV.data.now + Math.round((Date.now() - LV.at) / 1000);
const lvBase = (meal) => meal.split('#')[0];
const lvMin = (sec) => Math.max(0, Math.round(sec / 60));
const lvN = (v) => Math.round(v).toLocaleString('en-IN');
const lvAmt = (v) => (Number.isInteger(v) ? v.toLocaleString('en-IN') : v.toFixed(2));
const lvDur = (sec) => { const m = lvMin(sec); return m >= 60 ? `${Math.floor(m / 60)}h${m % 60 ? ` ${m % 60}m` : ''}` : `${m}m`; };
const lvClock = (unix) => new Date(unix * 1000).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone: (typeof D !== 'undefined' && D && D.tz) || undefined });
const LV_QUIET = 45 * 60; // no replies this long reads as slow

let lvTimer = 0;
async function lvLoad() {
  // One fetch at a time, and at most one every two seconds: the hub fires
  // on every group message.
  if (LV.busy) { LV.again = true; return; }
  const wait = LV.last + 2000 - Date.now();
  if (wait > 0) {
    if (!lvTimer) lvTimer = setTimeout(() => { lvTimer = 0; lvLoad(); }, wait);
    return;
  }
  LV.busy = true;
  LV.again = false;
  LV.last = Date.now();
  try {
    const r = await fetch('api/usage/live', { cache: 'no-store' });
    if (r.ok) {
      LV.data = await r.json();
      LV.at = Date.now();
      keepScroll(lvRender);
    } else if (!LV.data) {
      lvClearLoading();
    }
  } catch {
    if (!LV.data) lvClearLoading();
  }
  LV.busy = false;
  if (LV.again) lvLoad();
}

function lvConnect() {
  if (typeof EventSource === 'undefined') return;
  const es = new EventSource('api/usage/events');
  es.addEventListener('open', () => { LV.streaming = true; lvLoad(); lvHead(); });
  es.addEventListener('live', () => { if (document.visibilityState === 'visible') lvLoad(); });
  es.addEventListener('error', () => { LV.streaming = false; lvHead(); });
}

// state is [class, text] for a task's one-line status, worst first.
function lvState(t, now) {
  if (!t.linked) return ['bad', 'WhatsApp not linked'];
  if (!t.connected) return ['bad', 'WhatsApp offline'];
  if (t.failed && !t.groups) return ['bad', `Post failed in ${t.failed === 1 ? 'its group' : `all ${t.failed} groups`}`];
  if (t.failed) return ['bad', `Post failed in ${t.failed} of ${t.failed + t.groups} groups`];
  if (t.paying) {
    const left = t.pay_until ? ` · ${lvDur(t.pay_until - now)} left` : '';
    return ['pay', `${t.paying > 1 ? `${t.paying} buyers` : 'Buyer'} paying${left}`];
  }
  if (t.in_line) return ['line', `${t.in_line} ${t.in_line === 1 ? 'buyer' : 'buyers'} in line`];
  if (!t.groups) return ['slow', 'Not posted yet'];
  const since = Math.max(t.first_post || 0, t.last_reply || 0);
  if (since && now - since >= LV_QUIET) return ['slow', `No replies in ${lvDur(now - since)}`];
  return ['', 'Waiting for buyers'];
}

// Posting order: tasks whose queue has the same bucket compete for the same
// group slots across accounts, and the coordinator ranks them. Busy and
// failed tasks have rank 0 and sort last.
const lvRank = (t) => (t.queue && t.queue.rank) || 1e9;

function lvOrderText(q, now) {
  switch (q.state) {
    case 'posting': return 'posting now';
    case 'live': return q.posted >= q.groups ? 'posted' : `posted in ${q.posted} of ${q.groups}`;
    case 'next': return q.next_at && q.next_at > now ? `next, by ${lvClock(q.next_at)}` : 'next';
    case 'waiting': return 'waiting';
    case 'busy': return 'with a buyer';
    default: return 'posts failed';
  }
}

// why lists what moved a task up or down the order, as [short, long].
function lvWhy(q) {
  const bits = [];
  if (q.wave_pos) bits.push([`won slot ${q.wave_pos}`, `won slot ${q.wave_pos} in this round`]);
  if (q.long_shot) bits.push(['high ask', 'ask well above the usual price, so it goes after the rest']);
  if (q.lead > 0.05) bits.push(['owed a turn', 'lost out to other sellers before, so it moves up']);
  else if (q.lead < -0.05) bits.push(['had a turn', 'went first before, so it gives way']);
  if (q.pooled) bits.push(['pooled', 'shares the posts of their other meal']);
  return bits;
}

// lvOrder is the posting order strip for the tasks in one meal section, one
// row per bucket that has two or more sellers.
function lvOrder(rows, now) {
  const by = new Map();
  for (const t of rows) {
    if (!t.queue || t.queue.pooled) continue;
    const k = t.queue.bucket;
    if (!by.has(k)) by.set(k, []);
    by.get(k).push(t);
  }
  const lists = [...by.values()].filter((ts) => ts.length > 1);
  if (!lists.length) return null;
  const box = el('div', 'lv-order');
  for (const ts of lists) {
    ts.sort((a, b) => lvRank(a) - lvRank(b));
    const row = el('div', 'lv-orow');
    const [, , mess, diet, extra] = ts[0].queue.bucket.split('|');
    const what = [cap(mess) || 'Any mess', diet, extra].filter(Boolean).join(' ');
    row.append(el('span', 'lv-ok', lists.length > 1 ? `ORDER · ${what.toUpperCase()}` : 'POSTING ORDER'));
    const ol = el('ol');
    for (const t of ts) {
      const q = t.queue;
      const li = el('li', 'q-' + q.state);
      li.append(el('b', '', q.rank ? String(q.rank) : '·'), el('span', 'who', t.user), el('span', 'qs', lvOrderText(q, now)));
      const why = lvWhy(q);
      if (why.length) li.title = why.map((w) => w[1]).join('; ');
      ol.append(li);
    }
    row.append(ol);
    box.append(row);
  }
  return box;
}

// window is the serving slot for a task, from today's schedule.
function lvWindow(t) {
  const s = (LV.data.meals || []).find((m) => m.date === t.date && m.meal === lvBase(t.meal));
  if (s) return { start: Date.parse(s.start) / 1000, end: Date.parse(s.end) / 1000 };
  return { start: t.created, end: t.ends };
}

function lvFrac(w, now) {
  if (now < w.start) return 1;
  return Math.max(0, Math.min(1, (w.end - now) / Math.max(1, w.end - w.start)));
}

function lvHead() {
  const dot = $('lvDot');
  if (!dot) return;
  dot.classList.toggle('off', !LV.streaming);
  const meta = $('lvMeta');
  if (!LV.data) { meta.textContent = LV.streaming ? 'loading' : 'connecting'; return; }
  const users = new Set(LV.data.tasks.map((t) => t.user)).size;
  const bits = [LV.data.tasks.length ? `${LV.data.tasks.length} ${LV.data.tasks.length === 1 ? 'meal' : 'meals'} on sale by ${users} ${users === 1 ? 'user' : 'users'}` : 'Nothing on sale'];
  if (!LV.streaming) bits.push(`reconnecting, updated ${lvDur((Date.now() - LV.at) / 1000)} ago`);
  meta.replaceChildren(...bits.map((t) => el('span', '', t)));
}

function lvRender() {
  if (!LV.data) return;
  const now = lvNow();
  const tasks = LV.data.tasks.map((t) => ({ ...t, st: lvState(t, now), w: lvWindow(t) }))
    .sort((a, b) => a.w.end - b.w.end || a.created - b.created);
  lvHead();

  // filters: all, each meal on sale, problems
  const groups = [];
  for (const t of tasks) {
    const k = `${t.date}|${lvBase(t.meal)}`;
    let g = groups.find((x) => x.k === k);
    if (!g) groups.push(g = { k, meal: lvBase(t.meal), date: t.date, w: t.w, rows: [] });
    g.rows.push(t);
  }
  for (const g of groups) {
    g.rows.sort((a, b) => ((a.queue && a.queue.bucket) || '').localeCompare((b.queue && b.queue.bucket) || '') || lvRank(a) - lvRank(b));
  }
  const opts = [['all', 'ALL'], ...[...new Set(groups.map((g) => g.meal))].map((m) => [m, m.toUpperCase()]), ['problems', 'PROBLEMS']];
  if (!opts.some(([v]) => v === LV.filter)) {
    LV.filter = 'all';
    syncLiveUrl(true);
  }
  $('lvWins').replaceChildren(...opts.map(([v, label]) => {
    const b = el('button', 'win' + (LV.filter === v ? ' on' : ''), label);
    b.type = 'button';
    b.addEventListener('click', () => { LV.filter = v; syncLiveUrl(false); lvRender(); });
    return b;
  }));

  // counts
  const sumOf = (k) => tasks.reduce((a, t) => a + (t[k] || 0), 0);
  const priced = tasks.filter((t) => t.market != null);
  const gap = priced.length ? Math.round(priced.reduce((a, t) => a + t.max - t.market, 0) / priced.length) : null;
  const problems = tasks.filter((t) => t.st[0] === 'bad').length;
  const users = new Set(tasks.map((t) => t.user)).size;
  const kp = [
    ['', String(tasks.length), 'ON SALE', `${users} ${users === 1 ? 'user' : 'users'} · ${sumOf('groups')} group posts`],
    ['hand', String(sumOf('in_line')), 'IN LINE', 'buyers who replied'],
    ['ok', String(sumOf('paying')), 'PAYING NOW', 'payment prompt open'],
    ['', gap == null ? '-' : `${gap > 0 ? '+' : gap < 0 ? '−' : ''}₹${lvN(Math.abs(gap))}`, 'ASK VS MARKET', 'average over median ask'],
    [problems ? 'bad' : '', String(problems), 'PROBLEMS', 'offline or failed posts'],
  ];
  $('lvKpis').replaceChildren(...kp.map(([c, v, k, e]) => {
    const d = el('div', 'kpi');
    d.append(el('b', c, v), el('span', '', k), el('em', '', e));
    return d;
  }));

  const host = $('lvMeals');
  const keep = (t) => LV.filter === 'all' || (LV.filter === 'problems' ? t.st[0] === 'bad' : lvBase(t.meal) === LV.filter);
  const nodes = [];
  for (const g of groups) {
    const rows = g.rows.filter(keep);
    if (!rows.length) continue;
    const sec = el('div', 'lv-meal');
    const h = el('div', 'lv-mh');
    const frac = lvFrac(g.w, now);
    const when = now < g.w.start ? `starts ${lvClock(g.w.start)}` : `ends ${lvClock(g.w.end)} · ${lvDur(g.w.end - now)} left`;
    const tr = el('span', 'track'), fi = el('i');
    fi.style.setProperty('width', `${frac * 100}%`);
    fi.style.setProperty('background', `hsl(${Math.round(frac * 120)} 75% 52%)`);
    tr.append(fi);
    const day = typeof D !== 'undefined' && D && g.date !== D.today ? ` ${fmtShort(g.date)}` : '';
    h.append(el('b', '', `${g.meal.toUpperCase()}${day.toUpperCase()} · ${rows.length}`), el('span', '', when), tr);
    const grid = el('div', 'lv-cards');
    grid.append(...rows.map((t) => lvCard(t, frac)));
    sec.append(h);
    const order = LV.filter === 'problems' ? null : lvOrder(g.rows, now);
    if (order) sec.append(order);
    sec.append(grid);
    nodes.push(sec);
  }
  if (!nodes.length) {
    nodes.push(el('p', 'lv-empty', tasks.length ? 'Nothing matches this filter.' : 'Nobody is selling through messwa right now.'));
  }
  host.replaceChildren(...nodes);
}

function lvCard(t, frac) {
  const c = el('div', 'lv-card' + (t.st[0] === 'bad' ? ' warn' : ''));
  const tile = el('div', 'lv-tile');
  tile.style.setProperty('--m', messColor(t.mess));
  const p = el('span', 'price' + (t.max >= 100 ? ' wide' : ''));
  p.append(el('span', 'r', '₹'), lvN(t.max));
  const diet = el('span', 'lv-diet');
  diet.append(svgEl(dietMark(t.diet)));
  const bar = el('span', 'lv-bar'), fill = el('i');
  fill.style.setProperty('width', `${frac * 100}%`);
  fill.style.setProperty('background', `hsl(${Math.round(frac * 120)} 75% 52%)`);
  bar.append(fill);
  tile.append(el('span', 'lv-mess'), diet, p, bar);

  const b = el('div', 'lv-body');
  const l1 = el('div', 'lv-l1');
  const mn = el('span', 'mn', cap(t.mess) || 'Any mess');
  mn.style.setProperty('color', messColor(t.mess));
  l1.append(el('span', 'who', t.user), mn, el('span', 'ago', t.first_post ? `${lvDur(lvNow() - t.first_post)} ago` : 'new'));

  const l2 = el('div', 'lv-l2 lv-prices');
  const range = t.min === t.max ? `ask ₹${lvAmt(t.min)}` : `ask ₹${lvAmt(t.min)}–${lvAmt(t.max)}`;
  l2.append(el('span', 'lv-ask', range));
  if (t.market != null) {
    const d = Math.round(t.max - t.market);
    const mkt = el('span', 'lv-mkt');
    mkt.append(`market ₹${lvN(t.market)} `, el('span', d > 0 ? 'pos' : d < 0 ? 'neg' : 'eq', d === 0 ? '(same)' : `(${d > 0 ? '+' : '−'}₹${lvN(Math.abs(d))})`));
    l2.append(mkt);
  }
  let st;
  if (t.st[0]) {
    st = el('span', 'lv-st ' + t.st[0]);
    const dot = el('i');
    dot.setAttribute('aria-hidden', 'true');
    st.append(dot, el('span', '', t.st[1]));
  } else {
    st = el('span', 'lv-l2 lv-st-quiet', t.st[1]);
  }
  const reposts = t.reposts ? `${t.reposts} ${t.reposts === 1 ? 'repost' : 'reposts'}` : 'no reposts';
  const posts = t.failed ? `${t.groups} of ${t.groups + t.failed} groups` : `${t.groups} ${t.groups === 1 ? 'group' : 'groups'}`;
  const l3 = el('div', 'lv-l2 lv-meta');
  l3.append(el('span', '', posts), el('span', '', reposts));
  if (t.handoff === 'on_reply') l3.append(el('span', '', 'hands off on reply'));
  b.append(l1, l2, st, l3);
  const q = t.queue;
  if (q && q.rank && q.total > 1) {
    const why = lvWhy(q);
    const line = el('div', 'lv-l2 lv-q');
    line.append(
      el('span', '', `#${q.rank} of ${q.total} in posting order`),
      ...why.map((w) => el('span', '', w[0])),
    );
    if (why.length) line.title = why.map((w) => w[1]).join('; ');
    b.append(line);
  }
  c.append(tile, b);
  c.setAttribute('aria-label', `${t.user}, ${t.mess} ${t.meal}, ${t.st[1]}`);
  return c;
}

function lvRenderLoading() {
  const mk = (tag, cls) => {
    const n = el(tag, cls);
    n.setAttribute('aria-hidden', 'true');
    return n;
  };
  $('lvKpis').replaceChildren(...Array.from({ length: 5 }, () => {
    const k = mk('div', 'kpi skel');
    k.append(mk('span', 'skel-bar skel-kpi-v'), mk('span', 'skel-bar skel-kpi-l'), mk('span', 'skel-bar skel-kpi-s'));
    return k;
  }));
  $('lvMeals').replaceChildren(mk('div', 'skel skel-block skel-lv-meals'));
}

function lvClearLoading() {
  $('lvKpis').replaceChildren();
  $('lvMeals').replaceChildren(el('p', 'lv-empty', "Couldn't load live sales."));
}

$('lvIcon').append(svgEl(icon('clock')));
lvHead();
lvRenderLoading();
lvLoad();
lvConnect();
if (typeof addEventListener === 'function') {
  addEventListener('popstate', () => {
    LV.filter = parseLiveUrl(typeof location !== 'undefined' ? location.search : '');
    lvRender();
  });
}
// Countdowns move without a fetch; without the stream, poll once a minute.
setInterval(() => {
  if (document.visibilityState !== 'visible') return;
  if (!LV.streaming && Date.now() - LV.last > 60 * 1000) lvLoad();
  else lvRender();
}, 15 * 1000);
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') lvLoad(); });
