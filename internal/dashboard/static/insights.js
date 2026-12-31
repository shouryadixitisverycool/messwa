'use strict';

// The insights page: one permanent row per ended listing (listing_facts),
// grouped by weekday slot, diet, hour and seller. Each weekday has its own
// menu, so the board treats "Bakul, Tuesday lunch" as one slot across weeks.
// Seller names are untrusted push names and only reach the page through
// textContent.

let D = null;   // last /api/insights
let R = [];     // its rows as objects
let G = [];     // its gala dinner rows, which R leaves out
let pick = null; // the slot in the inspector: { mess, wd, meal }
let failed = false;
let loadSeq = 0;

const PREFS = 'messwa.insights';
const RANGES = [[4, '4 WEEKS'], [8, '8 WEEKS'], [12, '12 WEEKS'], [0, 'ALL']];
const TERM = '#7aa7ff', BREAK = 'var(--gold)'; // season kinds
const MAX_SEASONS = 6; // chips and comparison bars
const METRICS = [['rate', 'SOLD %'], ['listed', 'LISTED'], ['ask', 'ASK'], ['wanted', 'WANTED']];
const DIET_NAMES = [['all', 'Any diet'], ['veg', 'Veg'], ['nonveg', 'Non-veg'], ['egg', 'Egg']];
// season is a season's key, '' for whichever one today is in, or 'all'.
const FDEF = { season: '', weeks: 4, mess: 'all', diet: 'all' }; // what Reset filters goes back to
const F_URL_DEF = { ...FDEF, metric: 'rate' };
const F_URL_KEYS = ['season', 'weeks', 'mess', 'diet', 'metric'];

function validInsightsMess(v) {
  if (v === 'all') return true;
  if (D && D.messes && D.messes.length) return D.messes.some((m) => m.name === v);
  return typeof MESS !== 'undefined' && Object.prototype.hasOwnProperty.call(MESS, v);
}
function validInsightsSeason(v) {
  if (!v || v === 'all') return true;
  if (D && D.seasons && D.seasons.length) return D.seasons.some((s) => s.key === v);
  return /^[a-z0-9_-]{1,32}$/i.test(v);
}
function hasInsightsUrlParams(search) {
  if (typeof URLSearchParams !== 'function') return false;
  const p = new URLSearchParams(search || '');
  return F_URL_KEYS.some((k) => p.has(k));
}
function parseInsightsUrl(search) {
  const out = { ...F_URL_DEF };
  if (typeof URLSearchParams !== 'function') return out;
  const p = new URLSearchParams(search || '');
  const season = p.get('season');
  if (season != null && validInsightsSeason(season)) out.season = season;
  const weeks = p.get('weeks');
  if (weeks != null && /^\d+$/.test(weeks) && RANGES.some(([v]) => v === +weeks)) out.weeks = +weeks;
  const mess = p.get('mess');
  if (mess && validInsightsMess(mess)) out.mess = mess;
  const diet = p.get('diet');
  if (diet && DIET_NAMES.some(([v]) => v === diet)) out.diet = diet;
  const metric = p.get('metric');
  if (metric && METRICS.some(([v]) => v === metric)) out.metric = metric;
  return out;
}
function syncInsightsUrl(replace) {
  if (typeof location === 'undefined' || typeof history === 'undefined' || typeof URLSearchParams !== 'function') return;
  const cur = location.search || '';
  const p = new URLSearchParams(cur);
  const set = (k, v) => { if (v == null || v === '') p.delete(k); else p.set(k, String(v)); };
  set('season', F.season && F.season !== F_URL_DEF.season ? F.season : '');
  set('weeks', F.weeks !== F_URL_DEF.weeks ? String(F.weeks) : '');
  set('mess', F.mess && F.mess !== F_URL_DEF.mess ? F.mess : '');
  set('diet', F.diet && F.diet !== F_URL_DEF.diet ? F.diet : '');
  set('metric', F.metric && F.metric !== F_URL_DEF.metric ? F.metric : '');
  const qs = p.toString();
  const next = qs ? '?' + qs : '';
  if (next === cur) return;
  const url = (location.pathname || '') + next + (location.hash || '');
  if (replace) history.replaceState?.(null, '', url);
  else history.pushState?.(null, '', url);
}

const F = { ...F_URL_DEF };
try { Object.assign(F, JSON.parse(localStorage.getItem(PREFS) || '{}')); } catch { /* private mode */ }
if (!validInsightsSeason(F.season)) F.season = F_URL_DEF.season;
if (!RANGES.some(([v]) => v === F.weeks)) F.weeks = F_URL_DEF.weeks;
if (!validInsightsMess(F.mess)) F.mess = F_URL_DEF.mess;
if (!DIET_NAMES.some(([v]) => v === F.diet)) F.diet = F_URL_DEF.diet;
if (!METRICS.some(([v]) => v === F.metric)) F.metric = F_URL_DEF.metric;
let insightsUrlDirty = false;
// A link like insights.html?mess=bakul&metric=ask opens that view.
if (typeof location !== 'undefined') {
  if (hasInsightsUrlParams(location.search)) {
    Object.assign(F, parseInsightsUrl(location.search));
    insightsUrlDirty = true;
  } else {
    syncInsightsUrl(true);
  }
}
// A past season isn't remembered, so the next visit opens on today's.
const savePrefs = () => { try { localStorage.setItem(PREFS, JSON.stringify({ ...F, season: F.season === 'all' ? 'all' : '' })); } catch { /* ignore */ } };
const WD = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
const WD_LONG = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];
const BLUE = '#7aa7ff';
const GOAL_DAYS = 28; // four servings of every weekday slot
const MIN_SLOT = 6;   // fewer listings than this and a slot's rate is noise

// ---------- small helpers ----------

const tz = () => (D && D.tz) || 'Asia/Kolkata';
const dayOf = (date) => new Date(date + 'T12:00:00Z');
const fmtD = (date, o) => new Intl.DateTimeFormat('en-GB', { ...o, timeZone: 'UTC' }).format(dayOf(date));
const fmtShort = (date) => fmtD(date, { day: 'numeric', month: 'short' });
const fmtDay = (date) => fmtD(date, { weekday: 'short', day: 'numeric', month: 'short' });
const wdOf = (date) => (dayOf(date).getUTCDay() + 6) % 7; // Monday is 0
const daysBetween = (a, b) => Math.round((dayOf(b) - dayOf(a)) / 86400000);
const sum = (xs) => xs.reduce((a, b) => a + b, 0);
const pc = (a, b) => (b ? Math.round((100 * a) / b) : null);
const pcs = (a, b) => (b ? `${pc(a, b)}%` : '-');
function median(xs) {
  if (!xs.length) return null;
  const v = xs.slice().sort((a, b) => a - b), h = v.length >> 1;
  return v.length % 2 ? v[h] : (v[h - 1] + v[h]) / 2;
}
const fmtPhone = (p) => (/^\+91\d{10}$/.test(p) ? `+91 ${p.slice(3, 8)} ${p.slice(8)}` : p);
function dur(sec) {
  const m = Math.round(Math.max(0, sec) / 60);
  return m < 60 ? `${m}m` : `${Math.floor(m / 60)}h${m % 60 ? ` ${m % 60}m` : ''}`;
}
const messName = (m) => (m ? cap(m) : 'No mess');
const slotName = (mess, wd, meal) => `${messName(mess)} · ${WD_LONG[wd]} ${meal}`;
const vegOnly = (m) => !!(D.messes.find((x) => x.name === m) || {}).veg_only;
const mealNames = () => D.windows.map((w) => w.meal);

const isOffer = (r) => r.kind !== 'buy' && r.mess && !r.deleted;
const isWanted = (r) => r.kind === 'buy' && !r.deleted;
const inMess = (r) => F.mess === 'all' || r.mess === F.mess;
const inDiet = (r) => F.diet === 'all' || r.diet === F.diet;
const view = () => R.filter((r) => inMess(r) && inDiet(r));

// ---------- svg ----------

const NS = 'http://www.w3.org/2000/svg';
function S(tag, attrs, parent) {
  const e = document.createElementNS(NS, tag);
  for (const k in attrs) e.setAttribute(k, attrs[k]);
  if (parent) parent.append(e);
  return e;
}
function T(parent, x, y, text, attrs) {
  const e = S('text', { x, y, ...attrs }, parent);
  e.textContent = text;
  return e;
}
function chart(host, h, min = 240) {
  host.replaceChildren();
  const w = Math.max(min, Math.floor(host.clientWidth));
  const s = S('svg', { width: w, height: h, viewBox: `0 0 ${w} ${h}` }, host);
  return [s, w];
}
// Bars get a 4px rounded data end and a square baseline.
function barV(x, y, w, h, r = 4) {
  r = Math.min(r, h, w / 2);
  return `M${x},${y + h}V${y + r}Q${x},${y} ${x + r},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h}Z`;
}
function barH(x, y, w, h, r = 4) {
  r = Math.min(r, w, h / 2);
  return `M${x},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h - r}Q${x + w},${y + h} ${x + w - r},${y + h}H${x}Z`;
}
function niceMax(v) {
  if (v <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(v)), n = v / p;
  return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10) * p;
}
// yAxis draws gridlines at round steps. max comes from niceMax, so its
// leading digit picks a step that divides it evenly.
function yAxis(s, x0, x1, y, max, fmt = (v) => String(v)) {
  const lead = Math.round(max / 10 ** Math.floor(Math.log10(max)));
  const ticks = lead === 2 ? 4 : 5;
  for (let i = 0; i <= ticks; i++) {
    const v = (max * i) / ticks, yy = y(v);
    S('line', { x1: x0, x2: x1, y1: yy, y2: yy, stroke: i ? '#1d2330' : '#2b3346' }, s);
    T(s, x0 - 6, yy + 3, fmt(Math.round(v * 10) / 10), { 'text-anchor': 'end' });
  }
}

// ---------- data ----------

async function load() {
  const seq = ++loadSeq;
  try {
    const q = new URLSearchParams({ weeks: F.weeks, season: F.season });
    // The answer only changes when the facts do, so a revisit is a 304.
    const r = await fetch(`api/insights?${q}`, { cache: 'no-cache' });
    if (seq !== loadSeq) return;
    if (r.status === 401) return toLogin();
    if (!r.ok) {
      const text = (await r.text().catch(() => '')).trim();
      if (seq !== loadSeq) return;
      let msg = '';
      if (text) {
        try { msg = JSON.parse(text)?.error || ''; } catch { if (!/^</.test(text)) msg = text; }
      }
      throw new Error(msg || httpError(r.status, "Couldn't load insights."));
    }
    const d = await parseJSON(r, "Couldn't load insights.");
    if (seq !== loadSeq) return;
    D = d;
    parse();
    failed = false;
    // An unknown season key falls back to today's on the server.
    let normalized = false;
    if (F.season && F.season !== 'all' && (F.season !== D.season || F.season === D.current)) {
      F.season = '';
      normalized = true;
    }
    if (F.mess !== 'all' && !(D.messes || []).some((m) => m.name === F.mess)) {
      F.mess = 'all';
      normalized = true;
    }
    if (normalized || insightsUrlDirty) {
      insightsUrlDirty = false;
      syncInsightsUrl(true);
    }
    renderFilters();
  } catch (e) {
    if (seq !== loadSeq) return;
    failed = true;
    if (!D) {
      clearLoading();
      const msg = plainError(e, "Couldn't load insights.").message;
      $('notice').hidden = false;
      $('notice').textContent = msg.startsWith("Couldn't load insights") ? msg : `Couldn't load insights. ${msg}`;
      return;
    }
  }
  if (seq !== loadSeq) return;
  render();
}

// parse turns the columns in D.facts back into one object per fact. The
// server sends times as differences; see factCols in insights.go.
function parse() {
  R = rowsOf(D.facts);
  G = rowsOf(D.gala_facts);
}

function rowsOf(C) {
  const hourFmt = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', hourCycle: 'h23', timeZone: tz() });
  const dateFmt = new Intl.DateTimeFormat('en-CA', { timeZone: tz() });
  let end = 0;
  return (C.date || []).map((date, i) => {
    end += C.end[i];
    const first = end + C.first[i];
    const r = {
      date, meal: C.meal[i], mess: C.mess[i], diet: C.diet[i], kind: C.kind[i], price: C.price[i], qty: C.qty[i],
      first, last: first + C.last[i], end, sold: C.sold[i] == null ? 0 : first + C.sold[i],
      posts: C.posts[i], groups: C.groups[i], seller: C.seller[i], closed: C.closed[i], others: C.others[i], deleted: C.deleted[i],
    };
    r.wd = wdOf(r.date);
    r.hour = parseInt(hourFmt.format(r.first * 1000), 10);
    r.day = dateFmt.format(r.first * 1000);
    r.soldHour = r.sold ? parseInt(hourFmt.format(r.sold * 1000), 10) : -1;
    return r;
  });
}

// ---------- seasons ----------

const seasonYear = (s) => s.from.slice(0, 4);
const seasonLabel = (s) => (s ? `${s.name} ${seasonYear(s)}` : 'All seasons');
const seasonChip = (s) => `${s.name.replace(/ term$/i, '')} '${seasonYear(s).slice(2)}`.toUpperCase();
const seasonByKey = (k) => D.seasons.find((s) => s.key === k);
const seasonColor = (s) => (s.term ? TERM : BREAK);
const seasonKind = (s) => (s.term ? 'Term: everyone is registered with a mess' : 'Break: only people who registered themselves');
// shownSeasons are the latest seasons with data, plus today's.
const shownSeasons = () => D.seasons.filter((s) => s.days || s.key === D.current).slice(-MAX_SEASONS);
const seasonTip = (s) => () => [
  [{ t: seasonLabel(s), c: 'nm', color: seasonColor(s) }],
  [{ t: `${fmtDay(s.from)} to ${fmtDay(s.to)}`, c: 'c7' }],
  [{ t: seasonKind(s), c: 'c8' }],
  null,
  [{ t: s.days ? `${s.days} day${s.days === 1 ? '' : 's'} of data` : 'No data yet', c: 'c6' }],
];

// servings is how many of each weekday the data covers, Monday first.
function servings() {
  const n = [0, 0, 0, 0, 0, 0, 0];
  for (const d of new Set(R.map((r) => r.date))) if (d <= D.today) n[wdOf(d)]++;
  return n;
}

// slot gathers one weekday slot's numbers from rows.
function slot(rows, mess, wd, meal, nServ) {
  const here = rows.filter((r) => r.mess === mess && r.wd === wd && r.meal === meal);
  const off = here.filter(isOffer);
  const sold = off.filter((r) => r.sold).length;
  const asks = off.filter((r) => r.kind === 'sell' && r.price > 0).map((r) => r.price);
  const wanted = here.filter(isWanted).length;
  const serv = Math.max(1, nServ);
  return { mess, wd, meal, here, off, n: off.length, sold, rate: off.length ? sold / off.length : null, ask: median(asks), asks: asks.length, wanted, listedPer: off.length / serv, wantedPer: wanted / serv, serv: nServ };
}

// ---------- filters ----------

// HOPPER is the filter button's icon, a pixel funnel.
const HOPPER_ROWS = [
  'oooooooooooooo',
  'oLLLLLLLLLLLLo',
  'oLddddddddddLo',
  'oLddddddddddLo',
  'oLLLLLLLLLLLLo',
  'ooDLLLLLLLLDoo',
  '..oDLLLLLLDo..',
  '...oDLLLLDo...',
  '....oLLLLo....',
  '....oDDDDo....',
  '.....oLLo.....',
  '.....oDDo.....',
  '......oo......',
];
const HOPPER = pix(HOPPER_ROWS, { o: '#3b4150', L: '#a3acbb', D: '#727b8c', d: '#262a33' });
const HOPPER_ON = pix(HOPPER_ROWS, { o: '#5c4513', L: '#ffc53d', D: '#c98f16', d: '#2b220c' }); // a filter is on
let fView = ''; // the group open in the filter menu, '' for the list of groups

// Icons for the picks that have none of their own.
const ANY_SEASON = pix(Array(12).fill('bbbbbbgggggg'), { b: TERM, g: '#ffc53d' });
const ANY_DIET = pix([
  '............',
  '.gggg..rrrr.',
  '.gggg..rrrr.',
  '.gggg..rrrr.',
  '.gggg..rrrr.',
  '............',
  '............',
  '....yyyy....',
  '....yyyy....',
  '....yyyy....',
  '....yyyy....',
  '............',
], { g: '#34c463', r: '#e2553f', y: '#f2b51b' });
// weeksIcon draws a range as three bars of four weeks; all weeks fills them blue.
function weeksIcon(n) {
  const rows = [];
  for (let i = 0; i < 3; i++) {
    const c = !n ? 'b' : i < n / 4 ? 'g' : 'd';
    rows.push(c.repeat(12), c.repeat(12), c.repeat(12), '............');
  }
  return pix(rows, { g: '#ffc53d', d: '#2b3346', b: TERM });
}

// filterGroups lists the menu's groups. Each item is [value, label, icon, tip, note].
function filterGroups() {
  const sel = F.season || D.current;
  const swatch = (s) => pix(Array(12).fill('xxxxxxxxxxxx'), { x: s.term ? TERM : '#ffc53d' });
  return [
    {
      key: 'season', name: 'Season', on: (v) => v === sel,
      items: [...shownSeasons().map((s) => [s.key, `${s.name.replace(/ term$/i, '')} '${seasonYear(s).slice(2)}`, swatch(s), seasonTip(s), `${fmtShort(s.from)} to ${fmtShort(s.to)}`]),
        ['all', 'All seasons', ANY_SEASON, () => [[{ t: 'All seasons', c: 'nm' }], [{ t: 'Terms and breaks together. Weekday patterns blend two different markets.', c: 'c7' }]], 'Terms and breaks together']],
      set: (v) => { F.season = v === D.current ? '' : v; pick = null; load(); },
    },
    { key: 'range', name: 'Range', field: 'weeks', on: (v) => F.weeks === v, items: RANGES.map(([v]) => [v, v ? `${v} weeks` : 'All weeks', weeksIcon(v)]), set: () => load() },
    {
      key: 'mess', name: 'Mess', field: 'mess', on: (v) => F.mess === v,
      items: [['all', 'All messes', icon('all')], ...D.messes.map((m) => [m.name, cap(m.name), messIcon(m.name)])],
      set: (v) => { if (pick && v !== 'all' && pick.mess !== v) pick = null; render(); },
    },
    { key: 'diet', name: 'Diet', field: 'diet', on: (v) => F.diet === v, items: DIET_NAMES.map(([v, t]) => [v, t, v === 'all' ? ANY_DIET : dietMark(v)]), set: () => render() },
  ];
}
const current = (g) => g.items.find(([v]) => g.on(v)) || [];
const picked = (g) => current(g)[1] || '';
const changed = (g) => (g.field ? F[g.field] !== FDEF[g.field] : F.season !== FDEF.season);
const filtered = () => Object.keys(FDEF).some((k) => F[k] !== FDEF[k]);

function renderFilters() {
  const group = (box, items, on, set) => {
    box.replaceChildren();
    for (const [v, label] of items) {
      const b = el('button', 'win' + (on(v) ? ' on' : ''), label);
      b.type = 'button';
      b.addEventListener('click', () => set(v));
      box.append(b);
    }
  };
  group($('fMetric'), METRICS, (v) => F.metric === v, (v) => { F.metric = v; savePrefs(); syncInsightsUrl(false); renderFilters(); renderBoards(); });
  const gs = filterGroups(), on = filtered();
  const t = $('fToggle');
  t.classList.toggle('on', on);
  t.title = `Filters: ${gs.map(picked).join(' · ')}`;
  t.setAttribute('aria-label', t.title);
  $('fIcon').replaceChildren(pixIcon(on ? HOPPER_ON : HOPPER, 16));
  if (!$('fMenu').hidden) renderMenu(gs);
}

const pixIcon = (markup, size) => {
  const i = svgEl(markup);
  i.setAttribute('width', size); i.setAttribute('height', size);
  return i;
};

// renderMenu draws the filter menu: a slot per group showing its current
// pick, or the open group's choices with a way back.
function renderMenu(gs = filterGroups()) {
  const m = $('fMenu');
  m.replaceChildren();
  const tile = (markup) => { const t = el('span', 'ftile'); if (markup) t.append(pixIcon(markup, 16)); return t; };
  const text = (top, main, note) => {
    const t = el('span', 'ftext');
    if (top) t.append(el('b', '', top));
    t.append(el('span', '', main));
    if (note) t.append(el('small', '', note));
    return t;
  };
  const row = (cls, ...kids) => {
    const b = el('button', `fitem ${cls}`);
    b.type = 'button';
    b.setAttribute('role', 'menuitem');
    b.append(...kids);
    m.append(b);
    return b;
  };
  const head = el('div', 'fhead');
  m.append(head);
  const g = gs.find((x) => x.key === fView);
  const back = () => { fView = ''; renderMenu(gs); m.querySelector('.fitem').focus(); };
  if (!g) {
    head.append(pixIcon(HOPPER, 14), el('b', '', 'FILTERS'));
    const r = el('button', 'freset', 'RESET');
    r.type = 'button';
    r.disabled = !filtered();
    r.addEventListener('click', () => {
      const reload = F.season !== FDEF.season || F.weeks !== FDEF.weeks;
      Object.assign(F, FDEF);
      pick = null;
      savePrefs();
      syncInsightsUrl(false);
      if (reload) load(); else { renderFilters(); render(); }
    });
    head.append(r);
    for (const x of gs) {
      row(changed(x) ? 'set' : '', tile(current(x)[2]), text(x.name.toUpperCase(), picked(x)), pixIcon(icon('next'), 10))
        .addEventListener('click', () => { fView = x.key; renderMenu(gs); m.querySelector('.fitem').focus(); });
    }
    return;
  }
  const bk = el('button', 'fbackbtn');
  bk.type = 'button';
  bk.setAttribute('aria-label', 'Back to filters');
  bk.append(pixIcon(icon('prev'), 10));
  bk.addEventListener('click', back);
  head.append(bk, el('b', '', g.name.toUpperCase()));
  for (const [v, label, mark, tipFn, note] of g.items) {
    const on = g.on(v);
    const b = row(`fopt${on ? ' on' : ''}`, tile(mark), text('', label, note));
    if (on) b.append(pixIcon(icon('check'), 12));
    b.setAttribute('role', 'menuitemradio');
    b.setAttribute('aria-checked', on);
    if (tipFn) tip(b, tipFn);
    b.addEventListener('click', () => {
      if (g.field) F[g.field] = v;
      g.set(v);
      savePrefs();
      syncInsightsUrl(false);
      fView = '';
      renderFilters();
    });
  }
}

function showMenu(open) {
  $('fMenu').hidden = !open;
  $('fToggle').setAttribute('aria-expanded', open);
  if (open) { fView = ''; renderMenu(); }
}
$('fIcon').append(pixIcon(HOPPER, 16)); // until the data loads
$('fToggle').addEventListener('click', () => showMenu($('fMenu').hidden && !!D));
document.addEventListener('pointerdown', (e) => { if (!$('fMenu').hidden && !e.target.closest('.fbar')) showMenu(false); });
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || $('fMenu').hidden) return;
  if (fView) { fView = ''; renderMenu(); $('fMenu').querySelector('.fitem').focus(); } else { showMenu(false); $('fToggle').focus(); }
});

// ---------- render ----------

function render() {
  if (!D) return;
  const empty = !R.some(isOffer);
  $('notice').hidden = !empty && !failed;
  if (failed) $('notice').textContent = 'Lost the connection to messwa; showing the last data.';
  else if (empty && D.first) $('notice').textContent = `No ended listings from ${seasonLabel(seasonByKey(D.season))} in this range yet. Pick another season above.`;
  else if (empty) $('notice').textContent = 'No ended listings stored yet. messwa run writes one row per listing every hour, once its meal is over.';
  renderOverview();
  renderSeasons();
  renderGala();
  renderBoards();
  renderDiet();
  renderHours();
  renderPlaybook();
  renderSellers();
}

function renderOverview() {
  // A past season's range runs to its end, so count only the dates with data.
  const dates = [...new Set(R.map((r) => r.date))].sort();
  const days = dates.length, since = dates[0], until = dates[dates.length - 1];
  $('collectV').textContent = days >= GOAL_DAYS ? `${Math.floor(days / 7)} weeks` : `${days} of ${GOAL_DAYS} days`;
  $('collectBar').style.setProperty('--days', GOAL_DAYS);
  $('collectFill').style.setProperty('width', `${Math.min(100, (days / GOAL_DAYS) * 100)}%`);
  const sv = servings(), lo = Math.min(...sv);
  $('collectRow').replaceChildren();
  const span = (html) => { const s = el('span'); s.append(...html); return s; };
  $('collectRow').append(
    span([el('b', '', days ? `Since ${fmtDay(since)}` : 'Nothing yet'), document.createTextNode(` · every weekday slot seen ${lo === Math.max(...sv) ? `${lo}×` : `${lo}–${Math.max(...sv)}×`} in this range`)]),
    span([document.createTextNode(days >= GOAL_DAYS ? 'Weekly patterns are on solid ground' : `Weekly patterns firm up after ${GOAL_DAYS - days} more days`)]),
  );
  const kinds = new Set(D.seasons.filter((s) => s.days && s.from <= D.to && s.to >= D.from).map((s) => s.term));
  if (D.season === 'all' && kinds.size > 1) {
    $('collectRow').append(span([el('b', 'warn', 'Terms and breaks mixed'), document.createTextNode(' · weekday patterns blend two different markets')]));
  }
  const where = seasonLabel(seasonByKey(D.season));
  $('ovMeta').textContent = days ? `${where} · ${fmtShort(since)} to ${fmtShort(until)}, ended meals only` : where;

  const rows = view(), off = rows.filter(isOffer), sold = off.filter((r) => r.sold);
  const waits = sold.filter((r) => r.sold >= r.first).map((r) => r.sold - r.first);
  const asks = off.filter((r) => r.kind === 'sell' && r.price > 0).map((r) => r.price);
  const sells = off.filter((r) => r.kind === 'sell');
  const want = rows.filter(isWanted);
  const nDays = Math.max(1, new Set(rows.map((r) => r.date)).size);
  const sellers = new Set(off.map((r) => r.seller)), buyers = new Set(want.map((r) => r.seller));
  const box = $('kpis');
  box.replaceChildren();
  const kpi = (v, label, sub, tipFn) => {
    const k = el('div', 'kpi');
    k.append(el('b', v == null ? 'none' : '', v == null ? '-' : v), el('span', '', label), el('em', '', sub));
    if (tipFn) tip(k, tipFn);
    box.append(k);
  };
  const med = median(waits);
  kpi(off.length.toLocaleString('en-IN'), 'LISTINGS', `${Math.round(off.length / nDays)} a day`);
  kpi(pcs(sold.length, off.length), 'SOLD', `${sold.length.toLocaleString('en-IN')} ticked`, () => [
    [{ t: 'Sell-through', c: 'nm' }],
    [{ t: 'A listing counts as sold when its seller ticks it or says "sold". Deleted listings are left out.', c: 'c7' }],
    null,
    [{ t: 'Sellers who never tick make this read low. See the flags under Sellers.', c: 'c8' }],
  ]);
  kpi(med == null ? null : dur(med), 'TO SELL', `${pcs(waits.filter((w) => w <= 1800).length, waits.length)} in 30 min`);
  const ma = median(asks);
  kpi(ma == null ? null : rupees(ma), 'MEDIAN ASK', `${pcs(asks.length, sells.length)} state a price`);
  kpi(want.length.toLocaleString('en-IN'), 'WANTED', `${pcs(want.filter((r) => r.sold).length, want.length)} found a seller`);
  kpi(sellers.size.toLocaleString('en-IN'), 'SELLERS', `${buyers.size.toLocaleString('en-IN')} asked to buy`);
}

// ---------- terms vs breaks ----------

// renderSeasons compares whole seasons side by side from the totals, which
// follow the mess and diet filters but not the range.
function renderSeasons() {
  const c = Object.fromEntries(D.total_cols.map((k, i) => [k, i]));
  const shown = D.seasons.map((s, i) => ({ ...s, i })).filter((s) => s.days).slice(-MAX_SEASONS);
  const agg = shown.map((s) => ({ s, offers: 0, sold: 0, wanted: 0, askSum: 0, asks: 0 }));
  const at = new Map(shown.map((s, j) => [s.i, agg[j]]));
  for (const t of D.totals) {
    const a = at.get(t[c.season]);
    if (!a || (F.mess !== 'all' && t[c.mess] !== F.mess) || (F.diet !== 'all' && t[c.diet] !== F.diet)) continue;
    a.offers += t[c.offers]; a.sold += t[c.sold]; a.wanted += t[c.wanted]; a.askSum += t[c.ask_sum]; a.asks += t[c.asks];
  }
  const count = (v) => (v >= 10 ? String(Math.round(v)) : v.toFixed(1));
  const metrics = [
    ['Listings a day', (a) => a.offers / a.s.days, count, 0],
    ['Sold', (a) => (a.offers ? a.sold / a.offers : null), (v) => `${Math.round(v * 100)}%`, 1],
    ['Average ask', (a) => (a.asks ? a.askSum / a.asks : null), (v) => `₹${Math.round(v)}`, 0],
    ['Wanted a day', (a) => a.wanted / a.s.days, count, 0],
  ];
  const host = $('seasons');
  host.replaceChildren();
  const note = $('snNote');
  const kinds = new Set(shown.map((s) => s.term));
  const cur = seasonByKey(D.current);
  note.hidden = kinds.size !== 1 || !cur;
  if (!note.hidden) {
    const other = cur.term ? 'break' : 'term';
    note.textContent = `Only ${cur.term ? 'terms' : 'breaks'} so far. ${seasonLabel(D.next)} starts ${fmtDay(D.next.from)}, and the first ${other} shows up next to this one from then.`;
  }
  if (!shown.length) return;

  for (const [name, fn, fmt, isRate] of metrics) {
    const box = el('div', 'mini');
    const ch = el('div');
    box.append(el('h4', '', name), ch);
    host.append(box);
    const h = 138, b = 34, top = 16;
    const [s, w] = chart(ch, h, 140);
    const vals = agg.map(fn);
    const max = isRate ? 1 : niceMax(Math.max(...vals.filter((v) => v != null), 0.001)), y = (v) => h - b - ((h - b - top) * v) / max;
    S('line', { x1: 0, x2: w, y1: h - b, y2: h - b, stroke: '#2b3346' }, s);
    const bw = w / agg.length, cw = Math.min(30, bw - 10);
    agg.forEach((a, i) => {
      const v = vals[i], x0 = i * bw, cx = x0 + (bw - cw) / 2, on = D.season === 'all' || a.s.key === D.season;
      const g = S('g', { class: 'h' }, s);
      S('rect', { class: 'hit', x: x0, y: 0, width: bw, height: h }, g);
      if (v != null && v > 0) S('path', { class: 'mk', d: barV(cx, y(v), cw, h - b - y(v)), fill: seasonColor(a.s), opacity: on ? 1 : 0.45 }, g);
      T(g, x0 + bw / 2, (v == null ? h - b : y(v)) - 5, v == null ? '-' : fmt(v), { 'text-anchor': 'middle', class: 'v' });
      const word = a.s.name.split(' ')[0];
      T(g, x0 + bw / 2, h - b + 14, bw > 64 ? word : word.slice(0, 3), { 'text-anchor': 'middle', style: on ? 'fill:var(--text)' : '' });
      T(g, x0 + bw / 2, h - b + 27, `'${seasonYear(a.s).slice(2)}`, { 'text-anchor': 'middle' });
      tip(g, () => [
        [{ t: seasonLabel(a.s), c: 'nm', color: seasonColor(a.s) }],
        [{ t: `${a.s.days} day${a.s.days === 1 ? '' : 's'} of data, ${fmtShort(a.s.from)} to ${fmtShort(a.s.to)}`, c: 'c8' }],
        null,
        [{ t: 'Listed ', c: 'c7' }, { t: `${a.offers.toLocaleString('en-IN')} (${count(a.offers / a.s.days)} a day)`, c: 'cf' }],
        [{ t: 'Sold ', c: 'c7' }, { t: `${a.sold.toLocaleString('en-IN')} (${pcs(a.sold, a.offers)})`, c: 'cf' }],
        [{ t: 'Average ask ', c: 'c7' }, { t: a.asks ? `₹${Math.round(a.askSum / a.asks)} from ${a.asks.toLocaleString('en-IN')}` : 'no prices', c: a.asks ? 'c6' : 'c8' }],
        [{ t: 'Wanted ', c: 'c7' }, { t: `${a.wanted.toLocaleString('en-IN')} (${count(a.wanted / a.s.days)} a day)`, c: 'cf' }],
      ]);
    });
  }
}

// ---------- weekly menu board ----------

function cellValue(c) {
  switch (F.metric) {
    case 'rate': return c.n >= 3 ? c.rate : null;
    case 'listed': return c.n ? c.listedPer : null;
    case 'ask': return c.asks ? c.ask : null;
    default: return c.wanted ? c.wantedPer : null;
  }
}
function cellLabel(c, v) {
  if (v == null) return '-';
  switch (F.metric) {
    case 'rate': return `${Math.round(v * 100)}%`;
    case 'ask': return `₹${Math.round(v)}`;
    default: return v >= 10 ? String(Math.round(v)) : v.toFixed(1);
  }
}

function renderBoards() {
  const rows = R.filter(inDiet), sv = servings(), meals = mealNames();
  const messes = D.messes.map((m) => m.name).filter((m) => F.mess === 'all' || m === F.mess);
  const cells = [];
  for (const m of messes) for (let wd = 0; wd < 7; wd++) for (const ml of meals) cells.push(slot(rows, m, wd, ml, sv[wd]));
  const vals = cells.map(cellValue).filter((v) => v != null);
  const lo = F.metric === 'ask' && vals.length ? Math.min(...vals) : 0, hi = F.metric === 'rate' ? 1 : Math.max(...vals, 0.001);
  const shade = (v) => (v == null ? 0 : (v - lo) / Math.max(hi - lo, 0.001));
  const todayWd = wdOf(D.today);
  const box = $('boards');
  box.className = 'boards' + (messes.length === 1 ? ' one' : '');
  box.replaceChildren();
  if (!pick || !messes.includes(pick.mess)) pick = best(cells, 1)[0] || null;

  for (const m of messes) {
    const card = el('div', 'board');
    card.style.setProperty('--m', messColor(m));
    const head = el('div', 'board-head');
    head.append(svgEl(messIcon(m)));
    const nm = el('b', '', m.toUpperCase());
    nm.style.setProperty('color', messColor(m));
    const mine = cells.filter((c) => c.mess === m);
    const n = sum(mine.map((c) => c.n)), s = sum(mine.map((c) => c.sold));
    const stats = el('span', 'board-stats');
    stats.append(el('span', '', `${n.toLocaleString('en-IN')} listed`), el('span', '', `${pcs(s, n)} sold`));
    head.append(nm, stats);
    const g = el('div', 'wgrid');
    g.append(el('div'));
    WD.forEach((d, i) => {
      const h = el('div', 'dh' + (i === todayWd ? ' today' : ''), d.toUpperCase());
      const pips = el('span', sv[i] ? '' : 'none', sv[i] ? `×${sv[i]}` : '×0');
      h.append(pips);
      tip(h, () => [[{ t: WD_LONG[i], c: 'nm' }], [{ t: `${sv[i]} serving${sv[i] === 1 ? '' : 's'} of each meal in this range`, c: 'c7' }]]);
      g.append(h);
    });
    for (const ml of meals) {
      const mh = el('div', 'mh');
      mh.append(svgEl(icon(ml)));
      tip(mh, () => [[{ t: cap(ml), c: 'nm' }]]);
      g.append(mh);
      for (let wd = 0; wd < 7; wd++) {
        const c = mine.find((x) => x.wd === wd && x.meal === ml);
        const v = cellValue(c);
        const b = el('button', 'wc');
        b.type = 'button';
        if (!c.n && !c.wanted) {
          b.classList.add('none');
          g.append(b);
          continue;
        }
        if (v == null) b.classList.add('thin');
        const a = v == null ? 6 : Math.round(12 + shade(v) * 76);
        b.style.setProperty('background', `color-mix(in srgb, ${messColor(m)} ${a}%, var(--slot))`);
        if (a > 58) b.classList.add('hi');
        if (F.metric === 'rate' && c.n < MIN_SLOT && v != null) b.style.setProperty('opacity', '.6');
        if (pick && pick.mess === m && pick.wd === wd && pick.meal === ml) b.classList.add('on');
        b.append(el('b', '', cellLabel(c, v)));
        tip(b, () => slotLines(c, rows));
        b.addEventListener('click', () => { pick = { mess: m, wd, meal: ml }; renderBoards(); });
        g.append(b);
      }
    }
    card.append(head, g);
    box.append(card);
  }
  const key = el('div', 'wkey');
  const ramp = el('span', 'ramp');
  for (const a of [12, 31, 50, 69, 88]) {
    const i = el('i');
    i.style.setProperty('background', `color-mix(in srgb, ${messes.length === 1 ? messColor(messes[0]) : 'var(--text)'} ${a}%, var(--slot))`);
    ramp.append(i);
  }
  const what = { rate: 'share of listings that sold', listed: 'listings per serving', ask: 'median asking price', wanted: 'buy requests per serving' }[F.metric];
  // Rate's scale is always 0-100%. The others come from the data, so with no
  // values their ends read '-', like an empty cell.
  const ends = F.metric === 'rate' ? ['0', '100%'] : vals.length ? [F.metric === 'ask' ? cellLabel({}, lo) : '0', cellLabel({}, hi)] : ['-', '-'];
  key.append(el('span', '', ends[0]), ramp, el('span', '', ends[1]), el('span', 'wnote', `${cap(what)}. ×N under a day is how many of it this range covers.${F.metric === 'rate' ? ` Faded slots have fewer than ${MIN_SLOT} listings.` : ''}`));
  keyPop(box.closest('.chest').querySelector('.chest-head')).replaceChildren(key);
  renderRanks(cells);
  renderSlot(rows, sv);
}

function slotLines(c, rows) {
  const lines = [
    [{ t: slotName(c.mess, c.wd, c.meal), c: 'nm', color: messColor(c.mess) }],
    [{ t: `${c.serv} serving${c.serv === 1 ? '' : 's'} in range`, c: 'c8' }],
    null,
    [{ t: 'Sold ', c: 'c7' }, { t: `${c.sold} of ${c.n}`, c: 'cf' }, { t: c.n ? ` (${pcs(c.sold, c.n)})` : '', c: 'c6' }],
    [{ t: 'Listed per serving ', c: 'c7' }, { t: c.listedPer.toFixed(1), c: 'cf' }],
    [{ t: 'Median ask ', c: 'c7' }, { t: c.ask == null ? 'no prices' : `${rupees(c.ask)} from ${c.asks}`, c: c.ask == null ? 'c8' : 'c6' }],
    [{ t: 'Wanted per serving ', c: 'c7' }, { t: c.wantedPer.toFixed(1), c: 'cf' }],
  ];
  if (!vegOnly(c.mess) && F.diet === 'all') {
    const parts = [];
    for (const d of ['veg', 'nonveg', 'egg']) {
      const o = c.off.filter((r) => r.diet === d);
      if (o.length) parts.push({ t: `${DIET_LABEL[d]} `, c: DIET_COLOR[d] }, { t: `${pcs(o.filter((r) => r.sold).length, o.length)} of ${o.length}  `, c: 'c7' });
    }
    if (parts.length) lines.push(null, parts);
  }
  lines.push({ rar: 'CLICK FOR EVERY WEEK', c: 'c8' });
  return lines;
}

// best ranks slots by sell-through, highest first, skipping thin ones.
function best(cells, dir) {
  const ok = cells.filter((c) => c.n >= MIN_SLOT);
  return ok.sort((a, b) => dir * (b.rate - a.rate) || b.n - a.n);
}

function renderRanks(cells) {
  const fill = (box, list, lo) => {
    box.replaceChildren();
    if (!list.length) { box.append(el('div', 'none', `No slot has ${MIN_SLOT}+ listings yet`)); return; }
    for (const c of list.slice(0, 3)) {
      const b = el('button', 'rank');
      b.type = 'button';
      b.style.setProperty('--m', messColor(c.mess));
      b.append(svgEl(messIcon(c.mess)), el('span', 'w', `${cap(c.mess)} · ${WD[c.wd]} ${c.meal}`), el('span', 'v' + (lo ? ' lo' : ''), `${Math.round(c.rate * 100)}%`));
      tip(b, () => [[{ t: slotName(c.mess, c.wd, c.meal), c: 'nm', color: messColor(c.mess) }], [{ t: `${c.sold} of ${c.n} sold`, c: 'c7' }]]);
      b.addEventListener('click', () => { pick = { mess: c.mess, wd: c.wd, meal: c.meal }; renderBoards(); });
      box.append(b);
    }
  };
  fill($('best'), best(cells.slice(), 1), false);
  fill($('worst'), best(cells.slice(), -1), true);
}

// renderSlot shows one slot across every week in range: how much was
// listed and sold each time, so a menu that sells shows up week after week.
function renderSlot(rows, sv) {
  const box = $('slot');
  box.replaceChildren();
  if (!pick) { $('slotK').textContent = 'Click a slot'; box.append(el('div', 'ln c8', 'Click any slot on the board to see it week by week.')); return; }
  const c = slot(rows, pick.mess, pick.wd, pick.meal, sv[pick.wd]);
  $('slotK').textContent = 'Every week of this slot';
  fillLines(box, slotLines(c, rows).filter((l) => !(l && l.rar)));
  const dates = [...new Set(R.map((r) => r.date))].filter((d) => wdOf(d) === pick.wd && d <= D.today).sort();
  const hist = el('div', 'hist');
  box.append(hist);
  if (!dates.length) return;
  const per = dates.map((d) => {
    const o = c.off.filter((r) => r.date === d);
    return { d, n: o.length, s: o.filter((r) => r.sold).length, w: c.here.filter((r) => r.date === d && isWanted(r)).length, ask: median(o.filter((r) => r.kind === 'sell' && r.price > 0).map((r) => r.price)) };
  });
  const h = 120, b = 18, lp = 30;
  const [s, w] = chart(hist, h);
  const max = niceMax(Math.max(...per.map((p) => p.n), 1)), y = (v) => h - b - ((h - b - 12) * v) / max;
  yAxis(s, lp, w, y, max);
  const bw = Math.min(64, (w - lp) / per.length);
  const col = messColor(pick.mess);
  per.forEach((p, i) => {
    const x0 = lp + i * bw, cw = Math.min(24, bw - 8), cx = x0 + (bw - cw) / 2;
    const g = S('g', { class: 'h' }, s);
    S('rect', { class: 'hit', x: x0, y: 0, width: bw, height: h }, g);
    if (p.n) S('path', { class: 'mk', d: barV(cx, y(p.n), cw, h - b - y(p.n)), fill: col, opacity: 0.3 }, g);
    if (p.s) S('path', { class: 'mk', d: barV(cx + 4, y(p.s), cw - 8, h - b - y(p.s), 3), fill: col }, g);
    if (p.n) T(g, cx + cw / 2, y(p.n) - 4, pcs(p.s, p.n), { 'text-anchor': 'middle', class: 'v' });
    T(g, x0 + bw / 2, h - 4, fmtShort(p.d), { 'text-anchor': 'middle' });
    tip(g, () => [
      [{ t: `${cap(pick.meal)}, ${fmtDay(p.d)}`, c: 'nm', color: col }],
      [{ t: 'Sold ', c: 'c7' }, { t: `${p.s} of ${p.n}`, c: 'cf' }],
      [{ t: 'Median ask ', c: 'c7' }, { t: p.ask == null ? 'no prices' : rupees(p.ask), c: p.ask == null ? 'c8' : 'c6' }],
      [{ t: 'Wanted ', c: 'c7' }, { t: String(p.w), c: 'cf' }],
    ]);
  });
}

// ---------- veg vs non-veg ----------

function renderDiet() {
  const diets = [['veg', 'var(--veg)'], ['nonveg', 'var(--nonveg)'], ['egg', 'var(--egg)']];
  const leg = $('dietLeg');
  leg.replaceChildren();
  for (const [d, col] of diets) {
    const s = el('span'), i = el('i', 'dv');
    i.style.setProperty('background', col);
    s.append(i, DIET_LABEL[d]);
    leg.append(s);
  }
  const messes = D.messes.filter((m) => !m.veg_only && (F.mess === 'all' || m.name === F.mess)).map((m) => m.name);
  const lines = [];
  for (const m of messes) for (const ml of mealNames()) {
    const off = R.filter((r) => r.mess === m && r.meal === ml && isOffer(r));
    const pts = diets.map(([d, col]) => {
      const o = off.filter((r) => r.diet === d);
      return { d, col, n: o.length, s: o.filter((r) => r.sold).length };
    }).filter((p) => p.n >= 5);
    if (pts.length) lines.push({ m, ml, pts });
  }
  const host = $('diet');
  if (!lines.length) { host.replaceChildren(el('div', 'empty-note', F.mess !== 'all' ? `${cap(F.mess)} serves only veg.` : 'Not enough non-veg listings yet.')); return; }
  // Phones drop the right-hand labels; the dots' tooltips have the numbers.
  const narrow = host.clientWidth < 560;
  const rh = 30, top = 6, lw = narrow ? 118 : 150, rw = narrow ? 14 : 190;
  const [s, w] = chart(host, lines.length * rh + top + 22);
  const x = (v) => lw + ((w - lw - rw) * v) / 100;
  const bottom = top + lines.length * rh;
  for (const t of [0, 25, 50, 75, 100]) {
    S('line', { x1: x(t), x2: x(t), y1: top, y2: bottom, stroke: t ? '#1d2330' : '#2b3346' }, s);
    T(s, x(t), bottom + 14, `${t}%`, { 'text-anchor': 'middle' });
  }
  lines.forEach((ln, i) => {
    const y = top + i * rh + rh / 2;
    T(s, 0, y + 4, `${cap(ln.m)} ${ln.ml}`, { class: 'v' });
    const ps = ln.pts.map((p) => pc(p.s, p.n));
    S('line', { x1: x(Math.min(...ps)), x2: x(Math.max(...ps)), y1: y, y2: y, stroke: '#3a4356', 'stroke-width': 2 }, s);
    ln.pts.forEach((p) => {
      const g = S('g', {}, s);
      S('circle', { class: 'hit', cx: x(pc(p.s, p.n)), cy: y, r: 12 }, g);
      S('circle', { cx: x(pc(p.s, p.n)), cy: y, r: 5.5, fill: p.col, stroke: '#141821', 'stroke-width': 2 }, g);
      tip(g, () => [[{ t: `${cap(ln.m)} ${ln.ml}, ${DIET_LABEL[p.d].toLowerCase()}`, c: 'nm', color: messColor(ln.m) }], [{ t: `${p.s} of ${p.n} sold (${pcs(p.s, p.n)})`, c: 'c7' }]]);
    });
    if (!narrow) T(s, w, y + 4, ln.pts.map((p) => `${DIET_LABEL[p.d].toLowerCase()} ${pcs(p.s, p.n)}`).join(' · '), { 'text-anchor': 'end' });
  });
}

// ---------- rush hours ----------

function renderHours() {
  const rows = view();
  const nDays = Math.max(1, new Set(rows.map((r) => r.day)).size);
  const listed = Array(24).fill(0), sold = Array(24).fill(0), wanted = Array(24).fill(0);
  for (const r of rows) {
    if (isOffer(r)) { listed[r.hour]++; if (r.sold) sold[r.soldHour]++; }
    if (isWanted(r)) wanted[r.hour]++;
  }
  const per = (a) => a.map((v) => v / nDays);
  const L = per(listed), Sd = per(sold), W = per(wanted);
  const h = 190, b = 20, lp = 32, top = 18;
  const [s, w] = chart($('hours'), h);
  const max = niceMax(Math.max(...L, ...W, 1)), y = (v) => h - b - ((h - b - top) * v) / max;
  const bw = (w - lp) / 24;
  for (const win of D.windows) {
    const [a, z] = [win.starts, win.ends].map((t) => { const [hh, mm] = t.split(':').map(Number); return hh + mm / 60; });
    S('rect', { x: lp + a * bw, y: top - 4, width: (z - a) * bw, height: h - b - top + 4, fill: 'rgba(255,255,255,.035)', rx: 4 }, s);
    const ic = svgEl(icon(win.meal));
    ic.setAttribute('x', lp + ((a + z) / 2) * bw - 6); ic.setAttribute('y', 0); ic.setAttribute('width', 12); ic.setAttribute('height', 12);
    s.append(ic);
  }
  yAxis(s, lp, w, y, max);
  for (let i = 0; i < 24; i++) {
    const x0 = lp + i * bw, cw = Math.min(22, bw - 3), cx = x0 + (bw - cw) / 2, iw = cw / 2 - 1;
    const g = S('g', { class: 'h' }, s);
    S('rect', { class: 'hit', x: x0, y: 0, width: bw, height: h }, g);
    if (L[i] > 0.05) S('path', { class: 'mk', d: barV(cx, y(L[i]), cw, h - b - y(L[i])), fill: 'color-mix(in srgb, var(--gold) 28%, transparent)' }, g);
    if (Sd[i] > 0.05) S('path', { class: 'mk', d: barV(cx, y(Sd[i]), iw, h - b - y(Sd[i]), 3), fill: 'var(--gold)' }, g);
    if (W[i] > 0.05) S('path', { class: 'mk', d: barV(cx + iw + 2, y(W[i]), iw, h - b - y(W[i]), 3), fill: BLUE }, g);
    if (i % 3 === 0) T(s, x0 + bw / 2, h - 5, String(i).padStart(2, '0'), { 'text-anchor': 'middle' });
    const hh = String(i).padStart(2, '0');
    tip(g, () => [
      [{ t: `${hh}:00 to ${hh}:59`, c: 'nm' }],
      [{ t: 'Listed ', c: 'c7' }, { t: `${L[i].toFixed(1)} a day`, c: 'cf' }],
      [{ t: 'Sold ', c: 'c7' }, { t: `${Sd[i].toFixed(1)} a day`, c: 'c6' }],
      [{ t: 'Wanted ', c: 'c7' }, { t: `${W[i].toFixed(1)} a day`, c: 'cf' }],
      null,
      [{ t: `Averaged over ${nDays} day${nDays === 1 ? '' : 's'}`, c: 'c8' }],
    ]);
  }
  const peak = L.indexOf(Math.max(...L));
  if (L[peak] > 0) T(s, lp + peak * bw + bw / 2, y(L[peak]) - 5, String(Math.round(L[peak])), { 'text-anchor': 'middle', class: 'v' });
}

// ---------- seller's playbook ----------

function renderPlaybook() {
  const off = view().filter(isOffer);
  const overall = off.length ? off.filter((r) => r.sold).length / off.length : 0;

  // Time to sale.
  const bins = [[5, '<5m'], [15, '5-15'], [30, '15-30'], [60, '30-60'], [120, '1-2h'], [240, '2-4h'], [480, '4-8h'], [1e9, '8h+']];
  const counts = bins.map(() => 0);
  for (const r of off) {
    if (!r.sold || r.sold < r.first) continue;
    const m = (r.sold - r.first) / 60;
    counts[bins.findIndex(([e]) => m < e)]++;
  }
  const tot = sum(counts);
  {
    const h = 170, b = 18, lp = 32;
    const [s, w] = chart($('tts'), h);
    const max = niceMax(Math.max(...counts, 1)), y = (v) => h - b - ((h - b - 16) * v) / max;
    yAxis(s, lp, w, y, max);
    const bw = (w - lp) / bins.length;
    let cum = 0;
    counts.forEach((v, i) => {
      cum += v;
      const c = cum, x0 = lp + i * bw, cw = Math.min(24, bw - 6), cx = x0 + (bw - cw) / 2;
      const g = S('g', { class: 'h' }, s);
      S('rect', { class: 'hit', x: x0, y: 0, width: bw, height: h }, g);
      if (v) S('path', { class: 'mk', d: barV(cx, y(v), cw, h - b - y(v)), fill: 'var(--gold)' }, g);
      if (i < 3 && v) T(s, cx + cw / 2, y(v) - 4, pcs(v, tot), { 'text-anchor': 'middle', class: 'v' });
      T(s, x0 + bw / 2, h - 4, bins[i][1], { 'text-anchor': 'middle' });
      tip(g, () => [[{ t: bins[i][1] === '8h+' ? '8 hours or more' : `${bins[i][1]}${i < 4 ? ' min' : ''}`, c: 'nm' }],
        [{ t: `${v} sales (${pcs(v, tot)})`, c: 'c7' }], [{ t: `${pcs(c, tot)} of sales happen by then`, c: 'c6' }]]);
    });
  }

  // What changes the odds.
  const servMed = new Map();
  {
    const asks = new Map();
    for (const r of off) if (r.kind === 'sell' && r.price > 0) {
      const k = `${r.date}|${r.meal}|${r.mess}`;
      if (!asks.has(k)) asks.set(k, []);
      asks.get(k).push(r.price);
    }
    for (const [k, ps] of asks) if (ps.length >= 4) servMed.set(k, median(ps));
  }
  const groups = [
    ['Posted before the meal ends', [['<1h', (r) => r.end - r.first < 3600], ['1-3h', (r) => r.end - r.first >= 3600 && r.end - r.first < 10800], ['3-6h', (r) => r.end - r.first >= 10800 && r.end - r.first < 21600], ['6h+', (r) => r.end - r.first >= 21600]]],
    ['Times posted', [['1', (r) => r.posts === 1], ['2', (r) => r.posts === 2], ['3', (r) => r.posts === 3], ['4+', (r) => r.posts >= 4]]],
    ['Ask vs that serving\'s median', (() => {
      const rel = (r) => { const m = servMed.get(`${r.date}|${r.meal}|${r.mess}`); return r.kind === 'sell' && r.price > 0 && m != null ? r.price - m : null; };
      return [['Below', (r) => { const d = rel(r); return d != null && d < -2; }], ['At', (r) => { const d = rel(r); return d != null && Math.abs(d) <= 2; }], ['Above', (r) => { const d = rel(r); return d != null && d > 2; }], ['No price', (r) => r.price < 0]];
    })()],
    ['Groups posted in', [['1', (r) => r.groups === 1], ['2', (r) => r.groups === 2], ['3+', (r) => r.groups >= 3]]],
  ];
  const host = $('odds');
  host.replaceChildren();
  for (const [title, buckets] of groups) {
    const m = el('div', 'mini');
    m.append(el('h4', '', title));
    host.append(m);
    const holder = el('div');
    m.append(holder);
    const data = buckets.map(([lab, f]) => { const o = off.filter(f); return { lab, n: o.length, s: o.filter((r) => r.sold).length }; });
    oddsChart(holder, data, overall);
  }
}

function oddsChart(host, data, overall) {
  const rh = 26, lw = 64;
  const [s, w] = chart(host, data.length * rh + 18);
  const max = Math.max(0.6, ...data.map((d) => (d.n ? d.s / d.n : 0))) * 1.0;
  const x = (v) => lw + ((w - lw - 40) * v) / max;
  data.forEach((d, i) => {
    const y0 = i * rh + 4, v = d.n ? d.s / d.n : 0;
    const g = S('g', { class: 'h' }, s);
    S('rect', { class: 'hit', x: 0, y: y0 - 4, width: w, height: rh }, g);
    T(g, 0, y0 + 12, d.lab);
    if (d.n) S('path', { class: 'mk', d: barH(lw, y0 + 2, Math.max(2, x(v) - lw), 14), fill: 'var(--gold)', opacity: d.n < 30 ? 0.45 : 1 }, g);
    T(g, (d.n ? x(v) : lw) + 5, y0 + 13, d.n ? pcs(d.s, d.n) : '-', { class: 'v' });
    tip(g, () => [[{ t: d.lab, c: 'nm' }], [{ t: `${d.s} of ${d.n} sold`, c: 'c7' }], d.n < 30 ? [{ t: 'Few listings, so this can swing a lot', c: 'c8' }] : null].filter(Boolean));
  });
  if (overall) S('line', { x1: x(overall), x2: x(overall), y1: 0, y2: data.length * rh + 2, stroke: 'var(--text)', opacity: 0.4 }, s);
  for (const t of [0, 0.3, 0.6]) if (t <= max) T(s, x(t), data.length * rh + 16, `${Math.round(t * 100)}%`, { 'text-anchor': 'middle' });
}

// ---------- gala dinners ----------

// renderGala lists every marked gala dinner next to a normal dinner from
// the range, under the mess and diet filters but whatever the range.
function renderGala() {
  const dates = $('galaDates');
  dates.replaceChildren();
  for (const d of [...D.gala].reverse()) {
    const chip = el('span', 'gala-chip');
    const x = el('button', 'gala-x', '×');
    x.type = 'button';
    x.title = `Unmark ${fmtDay(d)}: its dinner goes back into the normal numbers`;
    x.setAttribute('aria-label', x.title);
    x.addEventListener('click', () => markGala(d, false));
    chip.append(el('span', '', fmtDay(d)), x);
    dates.append(chip);
  }

  const t = $('gala');
  t.replaceChildren();
  const rows = G.filter((r) => inMess(r) && inDiet(r));
  const normal = view().filter((r) => r.meal === 'dinner');
  const normalAsk = median(normal.filter((r) => isOffer(r) && r.kind === 'sell' && r.price > 0).map((r) => r.price));
  $('galaNote').hidden = D.gala.length > 0;
  $('galaNote').textContent = 'No gala dinners marked yet. Pick the date above; its dinner moves out of the normal numbers and shows here.';
  t.hidden = !D.gala.length;
  if (!D.gala.length) return;

  const stats = (rs) => {
    const off = rs.filter(isOffer), sold = off.filter((r) => r.sold);
    const asks = off.filter((r) => r.kind === 'sell' && r.price > 0).map((r) => r.price);
    return { n: off.length, sold: sold.length, ask: median(asks), wanted: rs.filter(isWanted).length };
  };
  const hr = el('tr');
  for (const [h, n] of [['DINNER', 0], ['LISTED', 1], ['SOLD', 1], ['RATE', 1], ['MEDIAN ASK', 1], ['VS NORMAL', 1], ['WANTED', 1]]) hr.append(el('th', n ? 'n' : '', h));
  t.append(hr);
  const line = (label, sub, st, cls) => {
    const tr = el('tr', cls);
    const td0 = el('td');
    td0.append(el('span', 'nm', label), el('span', 'ph', sub));
    const rate = el('span', 'rate'), fill = el('i');
    fill.style.setProperty('width', `${pc(st.sold, st.n) || 0}%`);
    rate.append(fill);
    const tdR = el('td', 'n');
    tdR.append(rate, pcs(st.sold, st.n));
    const vs = st.ask != null && normalAsk ? `${(st.ask / normalAsk).toFixed(1)}×` : '-';
    tr.append(td0, el('td', 'n', String(st.n)), el('td', 'n', String(st.sold)), tdR, el('td', 'n', st.ask == null ? '-' : rupees(st.ask)),
      el('td', 'n', cls ? '' : vs), el('td', 'n', String(st.wanted)));
    return tr;
  };
  for (const d of [...D.gala].reverse()) {
    const here = rows.filter((r) => r.date === d);
    const st = stats(here);
    const tr = line(fmtDay(d), d > D.today ? 'coming up' : here.length ? '' : 'no listings stored', st);
    tip(tr, () => {
      const by = new Map();
      for (const r of here.filter(isOffer)) {
        if (!by.has(r.mess)) by.set(r.mess, []);
        by.get(r.mess).push(r);
      }
      return [[{ t: `Gala dinner · ${fmtDay(d)}`, c: 'nm' }], null,
        ...(by.size ? [...by.entries()].sort((a, b) => b[1].length - a[1].length).map(([m, rs]) => {
          const s = stats(rs);
          return [{ t: `${messName(m)} `, color: messColor(m) }, { t: `${s.n} listed, ${pcs(s.sold, s.n)} sold${s.ask == null ? '' : `, ask ${rupees(s.ask)}`}`, c: 'c7' }];
        }) : [[{ t: 'Nothing listed yet', c: 'c8' }]])];
    });
    t.append(tr);
  }
  // A normal dinner, per serving, for scale.
  const nDays = new Set(normal.map((r) => r.date)).size;
  if (nDays) {
    const st = stats(normal);
    const per = (v) => Math.round(v / nDays);
    const tr = line('Normal dinner', `average of ${nDays} in range`, { ...st, n: per(st.n), sold: per(st.sold), wanted: per(st.wanted) }, 'base');
    t.append(tr);
  }
}

async function markGala(date, gala) {
  $('galaErr').hidden = true;
  try {
    await send('PUT', 'api/insights/gala', { date, gala });
    await load();
  } catch (e) {
    $('galaErr').hidden = false;
    $('galaErr').textContent = `Couldn't save. ${plainError(e).message}`;
  }
}

$('galaForm').addEventListener('submit', (e) => {
  e.preventDefault();
  const d = $('galaDate').value;
  if (d) markGala(d, true).then(() => { $('galaDate').value = ''; });
});

// ---------- sellers ----------

function renderSellers() {
  const rows = view(), off = rows.filter(isOffer);
  const per = new Map();
  for (const r of off) {
    if (!per.has(r.seller)) per.set(r.seller, { i: r.seller, rows: [] });
    per.get(r.seller).rows.push(r);
  }
  const list = [...per.values()];
  for (const p of list) {
    p.n = p.rows.length;
    p.s = p.rows.filter((r) => r.sold).length;
    p.never = p.n >= 3 && p.s === 0;
    p.days = new Set(p.rows.map((r) => r.day)).size;
    const slots = new Map();
    for (const r of p.rows) { const k = `${r.mess}|${r.wd}|${r.meal}`; slots.set(k, (slots.get(k) || 0) + 1); }
    const [top, topN] = [...slots.entries()].sort((a, b) => b[1] - a[1])[0];
    const [mess, wd, meal] = top.split('|');
    p.slot = { mess, wd: +wd, meal, n: topN };
    p.ask = median(p.rows.filter((r) => r.kind === 'sell' && r.price > 0).map((r) => r.price));
  }
  list.sort((a, b) => b.n - a.n || b.s - a.s);
  const never = list.filter((p) => p.never), neverN = sum(never.map((p) => p.n));
  const tenth = Math.max(1, Math.round(list.length / 10)), topShare = pc(sum(list.slice(0, tenth).map((p) => p.n)), off.length);
  $('slMeta').textContent = list.length
    ? `${list.length.toLocaleString('en-IN')} sellers. The busiest 10% post ${topShare}% of listings. ${never.length} never tick (${pcs(neverN, off.length)} of listings).`
    : '';

  // New and returning, per day or per week for long ranges.
  const days = [...new Set(rows.map((r) => r.day))].sort();
  const weekly = days.length > 35;
  const bucket = (d) => (weekly ? addDaysISO(d, -wdOf(d)) : d);
  const firstSeen = new Map();
  for (const r of off) if (!firstSeen.has(r.seller) || r.day < firstSeen.get(r.seller)) firstSeen.set(r.seller, r.day);
  const keys = [...new Set(days.map(bucket))].sort();
  const nr = keys.map((k) => {
    const active = new Set(off.filter((r) => bucket(r.day) === k).map((r) => r.seller));
    let n = 0;
    for (const id of active) if (bucket(firstSeen.get(id)) === k) n++;
    return { k, n, r: active.size - n };
  });
  $('nrK').textContent = weekly ? 'People listing per week' : 'People listing per day';
  {
    const h = 170, b = 18, lp = 36;
    const [s, w] = chart($('newret'), h);
    const max = niceMax(Math.max(...nr.map((x) => x.n + x.r), 1)), y = (v) => h - b - ((h - b - 16) * v) / max;
    yAxis(s, lp, w, y, max);
    const bw = (w - lp) / Math.max(1, nr.length), every = Math.ceil(nr.length / 8);
    nr.forEach((x, i) => {
      const x0 = lp + i * bw, cw = Math.min(24, bw - 3), cx = x0 + (bw - cw) / 2, base = h - b;
      const g = S('g', { class: 'h' }, s);
      S('rect', { class: 'hit', x: x0, y: 0, width: bw, height: h }, g);
      const rh = base - y(x.r), nh = base - y(x.n);
      if (x.r) S('rect', { class: 'mk', x: cx, y: base - rh, width: cw, height: rh, fill: 'var(--gold)' }, g);
      if (x.n) S('path', { class: 'mk', d: barV(cx, base - rh - nh - (x.r ? 2 : 0), cw, nh), fill: BLUE }, g);
      else if (x.r) S('path', { class: 'mk', d: barV(cx, base - rh, cw, rh), fill: 'var(--gold)' }, g);
      if (i % every === 0) T(s, x0 + bw / 2, h - 4, fmtShort(x.k), { 'text-anchor': 'middle' });
      tip(g, () => [[{ t: weekly ? `Week of ${fmtDay(x.k)}` : fmtDay(x.k), c: 'nm' }],
        [{ t: 'Returning ', c: 'c7' }, { t: String(x.r), c: 'c6' }], [{ t: 'New ', c: 'c7' }, { t: String(x.n), c: 'cf' }],
        null, [{ t: 'New means their first listing in this range.', c: 'c8' }]]);
    });
  }

  // Listings per seller.
  {
    const bins = [[1, '1'], [3, '2-3'], [6, '4-6'], [10, '7-10'], [20, '11-20'], [1e9, '21+']];
    const cnt = bins.map(() => 0);
    for (const p of list) cnt[bins.findIndex(([e]) => p.n <= e)]++;
    const rh = 26, lw = 44;
    const [s, w] = chart($('freq'), bins.length * rh + 4);
    const max = Math.max(...cnt, 1), x = (v) => lw + ((w - lw - 44) * v) / max;
    bins.forEach(([, lab], i) => {
      const y0 = i * rh + 4, g = S('g', { class: 'h' }, s);
      S('rect', { class: 'hit', x: 0, y: y0 - 4, width: w, height: rh }, g);
      T(g, 0, y0 + 12, lab);
      if (cnt[i]) S('path', { class: 'mk', d: barH(lw, y0 + 2, Math.max(2, x(cnt[i]) - lw), 14), fill: BLUE }, g);
      T(g, (cnt[i] ? x(cnt[i]) : lw) + 5, y0 + 13, String(cnt[i]), { class: 'v' });
      tip(g, () => [[{ t: `${lab} listing${lab === '1' ? '' : 's'}`, c: 'nm' }], [{ t: `${cnt[i]} sellers`, c: 'c7' }]]);
    });
  }

  // The table.
  const t = $('sellers');
  t.replaceChildren();
  const hr = el('tr');
  for (const [h, n] of [['SELLER', 0], ['LISTED', 1], ['SOLD', 1], ['RATE', 1], ['USUAL SLOT', 0], ['ASK', 1], ['DAYS', 1]]) hr.append(el('th', n ? 'n' : '', h));
  t.append(hr);
  for (const p of list.slice(0, 15)) {
    const who = D.sellers[p.i] || {};
    const tr = el('tr');
    const td0 = el('td');
    td0.append(el('span', 'nm', who.name || 'No name'), el('span', 'ph', who.phone ? fmtPhone(who.phone) : ''));
    if (p.never) td0.append(el('span', 'flag', 'NEVER TICKS'));
    const rate = el('span', 'rate'), fill = el('i');
    fill.style.setProperty('width', `${pc(p.s, p.n)}%`);
    rate.append(fill);
    const tdR = el('td', 'n');
    tdR.append(rate, pcs(p.s, p.n));
    const tdSlot = el('td'), sc = el('span', 'slot-cell');
    sc.append(
      svgEl(messIcon(p.slot.mess)),
      el('span', 'slot-mess', cap(p.slot.mess)),
      el('span', 'slot-when', `${WD[p.slot.wd]} ${p.slot.meal} ×${p.slot.n}`),
    );
    tdSlot.append(sc);
    tr.append(td0, el('td', 'n', String(p.n)), el('td', 'n', String(p.s)), tdR, tdSlot, el('td', 'n', p.ask == null ? '-' : rupees(p.ask)), el('td', 'n', String(p.days)));
    tip(tr, () => {
      const by = new Map();
      for (const r of p.rows) by.set(r.mess, (by.get(r.mess) || 0) + 1);
      return [[{ t: who.name || 'No name', c: 'nm' }], who.phone ? [{ t: fmtPhone(who.phone), c: 'c8' }] : null, null,
        ...[...by.entries()].sort((a, b) => b[1] - a[1]).map(([m, n]) => [{ t: `${messName(m)} `, color: messColor(m) }, { t: `${n} listed`, c: 'c7' }]),
        ...(p.never ? [null, [{ t: "Listed 3+ times and never ticked, so their sales don't show.", c: 'c6' }]] : [])].filter((x) => x !== undefined);
    });
    t.append(tr);
  }
}

function addDaysISO(date, n) {
  const d = dayOf(date);
  d.setUTCDate(d.getUTCDate() + n);
  return d.toISOString().slice(0, 10);
}

function renderLoading() {
  const mk = (tag, cls) => {
    const n = el(tag, cls);
    n.setAttribute('aria-hidden', 'true');
    return n;
  };
  $('collectV').replaceChildren(mk('span', 'skel skel-bar skel-collect-v'));
  $('collectRow').replaceChildren(mk('span', 'skel skel-bar skel-collect-r'));
  $('kpis').replaceChildren(...Array.from({ length: 6 }, () => {
    const k = mk('div', 'kpi skel');
    k.append(mk('span', 'skel-bar skel-kpi-v'), mk('span', 'skel-bar skel-kpi-l'), mk('span', 'skel-bar skel-kpi-s'));
    return k;
  }));
  $('seasons').replaceChildren(...Array.from({ length: 4 }, () => {
    const m = mk('div', 'mini');
    m.append(mk('span', 'skel skel-bar skel-board-h'), mk('div', 'skel skel-block skel-chart-sm'));
    return m;
  }));
  $('boards').replaceChildren(...Array.from({ length: 2 }, () => {
    const b = mk('div', 'board');
    b.append(mk('span', 'skel skel-bar skel-board-h'), mk('div', 'skel skel-block skel-board-g'));
    return b;
  }));
  for (const id of ['best', 'worst']) {
    $(id).replaceChildren(...Array.from({ length: 3 }, () => {
      const r = mk('div', 'rank skel');
      r.append(mk('span', 'skel-bar'));
      return r;
    }));
  }
  $('slotK').replaceChildren(mk('span', 'skel skel-bar skel-slot-k'));
  const sl = mk('div', 'skel-slot-lines');
  sl.append(mk('span', 'skel skel-bar w60'), mk('span', 'skel skel-bar w85'), mk('span', 'skel skel-bar w45'));
  $('slot').replaceChildren(sl);
  $('diet').replaceChildren(mk('div', 'skel skel-block skel-chart-md'));
  $('hours').replaceChildren(mk('div', 'skel skel-block skel-chart-lg'));
  $('tts').replaceChildren(mk('div', 'skel skel-block skel-chart-md'));
  $('odds').replaceChildren(...Array.from({ length: 4 }, () => {
    const m = mk('div', 'mini');
    m.append(mk('span', 'skel skel-bar skel-board-h'), mk('div', 'skel skel-block skel-odds-c'));
    return m;
  }));
  $('newret').replaceChildren(mk('div', 'skel skel-block skel-chart-md'));
  $('freq').replaceChildren(mk('div', 'skel skel-block skel-chart-md'));
  $('sellers').replaceChildren(...Array.from({ length: 5 }, () => {
    const tr = mk('tr', 'skel-tbl-row');
    const td = mk('td');
    td.colSpan = 6;
    td.append(mk('span', 'skel skel-bar'));
    tr.append(td);
    return tr;
  }));
}

function clearLoading() {
  for (const id of ['collectV', 'collectRow', 'kpis', 'seasons', 'boards', 'best', 'worst', 'slotK', 'slot', 'diet', 'hours', 'tts', 'odds', 'newret', 'freq', 'sellers']) {
    $(id).replaceChildren();
  }
}

// ---------- boot ----------

$('ovIcon').append(svgEl(icon('paper')));
$('snIcon').append(svgEl(icon('chart')));
$('galaIcon').append(svgEl(icon('dinner')));
$('wkIcon').append(svgEl(icon('clock')));
$('dietIcon').append(svgEl(icon('lunch')));
$('hrIcon').append(svgEl(icon('clock')));
$('pbIcon').append(svgEl(icon('check')));
$('slIcon').append(svgEl(icon('coin')));

renderLoading();
(async () => {
  await load();
  if (D) renderFilters();
})();
if (typeof addEventListener === 'function') {
  addEventListener('popstate', () => {
    const prevSeason = F.season, prevWeeks = F.weeks;
    Object.assign(F, parseInsightsUrl(typeof location !== 'undefined' ? location.search : ''));
    if (F.season !== prevSeason || (pick && F.mess !== 'all' && pick.mess !== F.mess)) pick = null;
    savePrefs();
    if (!D || F.season !== prevSeason || F.weeks !== prevWeeks) load();
    else { renderFilters(); render(); }
  });
}
let resizeT = 0;
addEventListener('resize', () => { clearTimeout(resizeT); resizeT = setTimeout(render, 150); });
// Facts land hourly, so a slow refresh is plenty.
setInterval(() => { if (document.visibilityState === 'visible') load(); }, 10 * 60 * 1000);
