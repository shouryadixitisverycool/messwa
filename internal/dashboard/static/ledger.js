'use strict';

// The meal calendar on the sales page: every registered meal from four
// weeks back to four weeks ahead, one Monday-to-Sunday week at a time.
// Past meals show what became of them; meals still to come can be sold
// or scheduled from the panel beside the grid.
//
// Clicking a meal opens it in the panel. Shift-, Ctrl- or Cmd-clicking,
// clicking a day or meal heading, or turning on "Pick several" picks more
// than one meal still to come, and the panel then sets them all at once.
// Every button in the panel saves straight away; nothing waits for a save
// bar.

let calWeek = '';        // Monday of the week shown
let calPicked = [];      // "date|meal" keys, in the order picked
let calMulti = false;    // taps add to the pick instead of replacing it
let calBusy = false;     // a request from the panel is in flight
let calForm = null;      // the panel's form values, kept across reloads
let calNote = null;      // {key, error|text}: what the last action did
let calPanelSig = '';    // what the panel was last drawn from
// Extras (Kadamba's dinner eggs) sell apart from their meal, from the
// panel's Extras section.
const calXFetched = new Map(); // "date|meal" → {extras, at, dRev, error, loading}: api/meal-extras answers
const calXForms = new Map();   // "date|meal|Egg" → {count, min, max}: what the section's form holds
let calXNote = null;           // {key, error|text}: what the last extras action did
let calXVer = 0;               // bumps when a fetch starts or ends, so the panel redraws
let calDRev = 0;               // bumps on each api/sales load so same-second Verify answers win
let calXBtns = [];             // the sell buttons on screen, relabelled when the posting time moves

const calKey = (date, c) => `${date}|${c.meal}`;
const calStep = 5;       // posting time moves in 5-minute steps
const mondayOf = (date) => addDays(date, -((dayOf(date).getUTCDay() + 6) % 7));

// The chips under the grid double as its key. Tapping one fades every meal
// in another state; tapping it again shows them all.
const CAL_FILTERS = [
  ['sold', 'Sold', ['sold', 'sending'], true],
  ['selling', 'Selling', ['selling', 'armed', 'handoff'], true],
  ['scheduled', 'Scheduled', ['scheduled'], true],
  ['open', 'Open', ['open'], false],
  ['ate', 'Ate', ['ate'], false],
  ['wasted', 'Wasted', ['wasted'], false],
];
let calFilter = '';
const calFilterHas = (f, c) => (CAL_FILTERS.find((x) => x[0] === f)?.[2] || []).includes(c.state);
let calUrlDirty = false;
let calInNav = false;

function calValidDate(v) {
  if (!v || !/^\d{4}-\d{2}-\d{2}$/.test(v)) return false;
  const d = dayOf(v);
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === v;
}
function calParseUrl(search) {
  if (typeof URLSearchParams !== 'function') return { week: '', filter: '', dirty: false };
  const p = new URLSearchParams(search || '');
  const rawWeek = p.get('week');
  const rawFilter = p.get('filter');
  let week = '', filter = '';
  if (rawWeek != null && calValidDate(rawWeek)) week = mondayOf(rawWeek);
  if (rawFilter != null && CAL_FILTERS.some((x) => x[0] === rawFilter)) filter = rawFilter;
  return { week, filter, dirty: rawWeek != null || rawFilter != null };
}
function syncCalUrl(replace) {
  if (typeof location === 'undefined' || typeof history === 'undefined' || typeof URLSearchParams !== 'function') return;
  const cur = location.search || '';
  const p = new URLSearchParams(cur);
  const defWeek = D ? mondayOf(D.today) : '';
  if (calWeek && calWeek !== defWeek) p.set('week', calWeek); else p.delete('week');
  if (calFilter) p.set('filter', calFilter); else p.delete('filter');
  const qs = p.toString();
  const next = qs ? '?' + qs : '';
  if (next === cur) return;
  const url = (location.pathname || '') + next + (location.hash || '');
  if (replace) history.replaceState?.(null, '', url);
  else history.pushState?.(null, '', url);
}
function calNav(fn, replace) {
  calInNav = true;
  try {
    fn();
    renderCalendar();
  } finally {
    calInNav = false;
  }
  syncCalUrl(!!replace);
}
if (typeof location !== 'undefined') {
  const init = calParseUrl(location.search);
  calWeek = init.week;
  calFilter = init.filter;
  calUrlDirty = init.dirty;
}

// calCells maps every date with data to its cells. Days before today come
// from the ledger, days after it from the planner's four weeks. Today
// comes from the ledger, whose cells say which meal is up next.
function calCells() {
  const m = new Map();
  for (const d of D.days) m.set(d.date, d.cells);
  for (const d of D.upcoming || []) if (d.date > D.today) m.set(d.date, d.cells);
  // Extras checked from the panel stand in for the page's when the page has
  // none for that meal, when fetched after this page load (even within the
  // same second), or when strictly newer than the page's verification time.
  for (const [key, f] of calXFetched) {
    if (f.loading || !f.extras) continue;
    const [date, meal] = key.split('|');
    const c = m.get(date)?.find((x) => x.meal === meal);
    if (!c || (c.extras?.length && f.dRev !== calDRev && !(f.at > (c.extras_verified_at || 0)))) continue;
    c.extras = f.extras;
    c.extras_err = f.error || '';
  }
  return m;
}
function calXReset() { calXFetched.clear(); calXVer++; }
// A fresh page drops panel answers for meals past tomorrow: the page has no
// extras of its own for them, so an old answer would keep showing slots
// cancelled since. The panel asks again when the meal is open.
function calXPageLoaded() {
  calDRev++;
  const tomorrow = addDays(D.today, 1);
  for (const [key, f] of calXFetched) if (!f.loading && key.split('|')[0] > tomorrow) calXFetched.delete(key);
}
const calFirst = () => mondayOf(D.days[0]?.date || D.today);
const calLast = () => mondayOf((D.upcoming || []).at(-1)?.date || D.today);
const weekDates = () => Array.from({ length: 7 }, (_, i) => addDays(calWeek, i));

// calPlannable: a meal still to come that the panel can schedule, or
// reschedule while its schedule waits. Running sales go to the sell sheet.
const calPlannable = (c) => !!D.owner && !c.task && c.end > now()
  && (c.state === 'open' || (c.state === 'scheduled' && c.schedule && (!c.schedule.state || c.schedule.state === 'waiting')));

function calFind(key) {
  const [date, meal] = key.split('|');
  const c = calCells().get(date)?.find((x) => x.meal === meal);
  return c ? [date, c] : null;
}
const calPicks = () => calPicked.map(calFind).filter(Boolean);

// ---------- posting time ----------

// The server takes a posting time from 30 minutes before serving starts to
// 90 after, and before the meal ends. Offsets are minutes from the start.
const OFF_MIN = -30;
const calOffMax = (c) => Math.min(90, Math.floor((c.end - c.start) / 60) - 1);
const calClampOff = (c, off) => Math.max(OFF_MIN, Math.min(calOffMax(c), off));
const calDefaultOff = () => Math.round((D.list_at || 0) / 60);
// calAt is when an offer set off minutes from c's start really goes up:
// never while the meal before it is still being served.
const calAt = (c, off) => Math.max(c.start + calClampOff(c, off) * 60, c.opens || 0);
const offWords = (off) => {
  if (off === 0) return 'as serving starts';
  const m = Math.abs(off);
  const len = m < 60 ? `${m} min` : `${Math.floor(m / 60)}h${m % 60 ? ` ${m % 60}m` : ''}`;
  return `${len} ${off < 0 ? 'before' : 'after'} serving starts`;
};

// ---------- what Save sends ----------

// calForms gives the form's starting values for the picked meals: the
// saved schedule when they all share one, else prices around the median.
function calFormFor(picks) {
  const scs = picks.map(([, c]) => c.schedule).filter(Boolean);
  const off = (c) => Math.round((c.schedule.at - c.start) / 60);
  const ign = (c) => c.schedule.ignore_unregistered !== false;
  const same = scs.length === picks.length && picks.every(([, c]) => c.schedule.min === scs[0].min && c.schedule.max === scs[0].max
    && !!c.schedule.autopilot === !!scs[0].autopilot && ign(c) === ign(picks[0][1]) && off(c) === off(picks[0][1]));
  if (same) return { min: scs[0].min, max: scs[0].max, off: off(picks[0][1]), autopilot: !!scs[0].autopilot, ignoreUnregistered: ign(picks[0][1]) };
  const c = picks.find(([, x]) => x.ask != null)?.[1] || picks[0][1];
  const [min, max] = sellDefaults({ ...c, schedule: null, planner: true }, sellBounds({ ...c, planner: true }));
  return { min, max, off: calDefaultOff(), autopilot: false, ignoreUnregistered: true };
}

// calPlanBody is the sell action that sets c to the form: a new schedule,
// or an edit of the waiting one at the revision the page last read.
function calPlanBody(date, c, f) {
  const sc = c.schedule;
  return { action: 'plan', id: sc?.id || 0, revision: sc?.revision || 0, date, meal: c.meal, min: f.min, max: f.max, at: c.start + calClampOff(c, f.off) * 60, autopilot: !!f.autopilot, ignore_unregistered: f.ignoreUnregistered !== false };
}

// calUnchanged: c's saved schedule already matches the form.
const calUnchanged = (c, f) => !!c.schedule && c.schedule.min === f.min && c.schedule.max === f.max
  && !!c.schedule.autopilot === !!f.autopilot && (c.schedule.ignore_unregistered !== false) === (f.ignoreUnregistered !== false) && c.schedule.at === calAt(c, f.off);

function calValid(f) {
  return Number.isInteger(f.min) && Number.isInteger(f.max) && f.min >= 1 && f.max >= f.min && f.max <= 10000;
}

// ---------- the grid ----------

function renderCalendar() {
  const first = calFirst(), last = calLast();
  if (!calWeek) calWeek = mondayOf(D.today);
  const beforeWeek = calWeek;
  calWeek = calWeek < first ? first : calWeek > last ? last : calWeek;
  let normalized = calWeek !== beforeWeek;
  if (calFilter && !D.owner && CAL_FILTERS.find((x) => x[0] === calFilter)?.[3]) {
    calFilter = '';
    normalized = true;
  }
  if (!calInNav && (normalized || calUrlDirty)) {
    calUrlDirty = false;
    syncCalUrl(true);
  }
  const cells = calCells();
  // Picks that ended or stopped being plannable drop out; one meal open in
  // the panel stays whatever it is.
  if (calPicked.length > 1) calPicked = calPicked.filter((k) => { const hit = calFind(k); return hit && calPlannable(hit[1]); });
  if (calPicked.length === 1 && !calFind(calPicked[0])) calPicked = [];
  const picked = new Set(calPicked);
  const dates = weekDates();

  const g = $('lgrid');
  g.classList.remove('is-loading');
  $('insp').classList.remove('is-loading');
  $('lfilter').classList.remove('is-loading');
  g.replaceChildren(el('div'));
  for (const date of dates) {
    const day = cells.get(date);
    const plannable = (day || []).filter((c) => calPlannable(c));
    const h = el(plannable.length ? 'button' : 'div', 'dh' + (date === D.today ? ' today' : date > D.today ? ' later' : ''),
      date === D.today ? 'TODAY' : fmt(date, { weekday: 'short' }).toUpperCase());
    // The date goes under the weekday on phones.
    h.append(el('i', 'dn', ` ${dayOf(date).getUTCDate()}`));
    const total = sum(D.sales.filter((s) => isSold(s) && s.date === date).map((s) => s.amount));
    // The day's takings; meals still to sell show in the grid below.
    h.append(total ? el('span', '', rupees(total)) : el('span', 'none', ' '));
    if (plannable.length) {
      h.type = 'button';
      h.disabled = calBusy;
      h.dataset.pick = plannable.map((c) => calKey(date, c)).join(',');
      h.title = `Pick every meal on ${fmtDay(date)} still to sell`;
    }
    g.append(h);
  }

  // Skip a meal row when nothing in it (nor any extra) was registered this week.
  const cellAt = (date, meal) => cells.get(date)?.find((x) => x.meal === meal);
  const shown = meals().filter((meal) => dates.some((date) => { const c = cellAt(date, meal); return c && (c.state !== 'none' || c.extras?.length); }));
  for (const meal of shown) {
    const plannable = dates.flatMap((date) => { const c = cellAt(date, meal); return c && calPlannable(c) ? [calKey(date, c)] : []; });
    const mh = el(plannable.length ? 'button' : 'div', 'mh');
    mh.append(svgEl(icon(meal)));
    mh.title = cap(meal);
    if (plannable.length) {
      mh.type = 'button';
      mh.disabled = calBusy;
      mh.dataset.pick = plannable.join(',');
      mh.title = `Pick every ${meal} this week still to sell`;
      mh.setAttribute('aria-label', mh.title);
    }
    g.append(mh);
    for (const date of dates) {
      const c = cellAt(date, meal);
      if (!c) { g.append(el('div', 'slot out')); continue; }
      if (c.state === 'none' && !c.extras?.length) { g.append(el('div', 'slot')); continue; }
      g.append(calCellNode(date, c, picked));
    }
  }
  if (!shown.length) {
    const empty = el('div', 'empty-note', 'Nothing registered this week.');
    empty.style.setProperty('grid-column', '1 / -1');
    g.append(empty);
  }

  renderCalMeta(dates, cells);
  renderCalFilter();
  $('pgPrev').disabled = calWeek <= first;
  $('pgNext').disabled = calWeek >= last;
  $('pgToday').hidden = calWeek === mondayOf(D.today);
  $('calMulti').hidden = !D.owner;
  $('calMulti').setAttribute('aria-pressed', String(calMulti));
  $('calMulti').classList.toggle('on', calMulti);
  renderCalPanel();
  if (tipFor && !tipFor.isConnected) hideTip();
}

function calCellNode(date, c, picked) {
  const key = calKey(date, c);
  const n = cellNode(date, c);
  // Every meal still to come can be sold here, so the call-to-sell border
  // would be everywhere. The next meal keeps it.
  if (!c.sellable || date > D.today) n.classList.remove('sellable');
  n.tabIndex = 0;
  n.setAttribute('role', 'button');
  n.classList.toggle('picked', picked.has(key));
  n.classList.toggle('active', calPicked.length === 1 && calPicked[0] === key);
  if (picked.has(key) && calPicked.length > 1) n.append(el('span', 'pick-mark', '✓'));
  if (calFilter && !calFilterHas(calFilter, c)) n.classList.add('faded');
  if (c.kept && c.state === 'open') { n.classList.add('kept'); n.append(el('span', 'stamp long', 'KEPT')); }
  if (c.schedule_issue && !c.schedule && c.state === 'open') n.classList.add('issue');
  if (c.schedule?.retry_at) n.classList.add('retry');
  const what = `${cap(c.meal)}, ${fmtDay(date)}`;
  n.setAttribute('aria-label', `${what}: ${c.task ? 'selling' : c.schedule ? `scheduled for ${hm(c.schedule.at)}` : c.state}${picked.has(key) ? ', picked' : ''}`);
  if (calPlannable(c)) n.setAttribute('aria-pressed', String(picked.has(key)));
  // The panel already shows a picked meal, so it needs no tooltip.
  if (!picked.has(key)) tip(n, () => cellLines(date, c));
  return n;
}

// renderCalMeta is the week's line between the arrows: its dates, what it
// made and how many meals went to waste. The grid shows the rest.
function renderCalMeta(dates, cells) {
  const all = dates.flatMap((d) => (cells.get(d) || []).map((c) => [d, c]));
  const wasted = all.filter(([, c]) => c.state === 'wasted').length;
  const earned = sum(D.sales.filter((s) => isSold(s) && dates.includes(s.date)).map((s) => s.amount));
  const [a, b] = [dayOf(dates[0]), dayOf(dates[6])];
  const range = a.getUTCMonth() === b.getUTCMonth() ? `${a.getUTCDate()}–${fmtShort(dates[6])}` : `${fmtShort(dates[0])} – ${fmtShort(dates[6])}`;
  const meta = $('ledMeta');
  meta.replaceChildren(el('span', 'wk', range));
  if (D.owner && earned) meta.append(el('span', 'gold', rupees(earned)));
  if (wasted) meta.append(el('span', 'red', `${wasted} wasted`));
}

// ---------- filters ----------

function renderCalFilter() {
  const box = $('lfilter');
  // Tapping a chip redraws the row; keep focus on the chip.
  const on = document.activeElement;
  const focused = on && on.parentNode === box ? on.dataset.f : '';
  box.replaceChildren();
  for (const [id, label, , own] of CAL_FILTERS) {
    if (own && !D.owner) continue;
    const b = el('button', 'lf lf-' + id);
    b.type = 'button';
    b.dataset.f = id;
    b.setAttribute('aria-pressed', String(calFilter === id));
    b.append(el('i'), label);
    b.addEventListener('click', () => calNav(() => { calFilter = calFilter === id ? '' : id; }));
    box.append(b);
    if (focused === id) b.focus();
  }
}

// ---------- picking ----------

// calClick opens one meal, or with add (shift-click, or Pick several on)
// adds or removes a meal still to come from the pick.
function calClick(key, add) {
  const hit = calFind(key);
  if (!hit || calBusy) return;
  const plannable = calPlannable(hit[1]);
  if (add && plannable) {
    // A past or running meal open in the panel can't join a pick.
    const keep = calPicked.filter((k) => { const h = calFind(k); return h && calPlannable(h[1]); });
    calPicked = keep.includes(key) ? keep.filter((k) => k !== key) : [...keep, key];
  } else {
    calPicked = calPicked.length === 1 && calPicked[0] === key ? [] : [key];
  }
  calNote = null;
  calXNote = null;
  renderCalendar();
}

// calPickAll adds a heading's meals to the pick, or takes them out when
// they're all in already.
function calPickAll(keys) {
  if (calBusy) return;
  const keep = calPicked.filter((k) => { const h = calFind(k); return h && calPlannable(h[1]); });
  const all = keys.every((k) => keep.includes(k));
  calPicked = all ? keep.filter((k) => !keys.includes(k)) : [...keep, ...keys.filter((k) => !keep.includes(k))];
  calNote = null;
  renderCalendar();
}

function calClear() { calPicked = []; calNote = null; renderCalendar(); }

// ---------- the panel ----------

function renderCalPanel() {
  const picks = calPicks();
  const one = picks.length === 1 ? picks[0] : null;
  // A meal past tomorrow has no extras on the page, so ask the portal now.
  if (one && calXWant(...one)) calXLoad(one[0], one[1].meal, false);
  const sig = JSON.stringify([calPicked, picks, calBusy, calNote, calXNote, calXVer, D.sell_off, calMulti, calPicked.length ? '' : weekDates()[0]]);
  // A reload that changed nothing for these meals keeps the panel as it is,
  // so a slider being dragged or a box being typed in isn't rebuilt.
  if (sig === calPanelSig && $('insp').childNodes.length) return;
  calPanelSig = sig;
  const formKey = calPicked.join(',');
  // The form follows the saved schedule until you change something in it.
  if (!calForm || calForm.key !== formKey || !calForm.touched) calForm = picks.length && picks.every(([, c]) => calPlannable(c)) ? { key: formKey, ...calFormFor(picks) } : null;

  const panel = $('insp');
  calXBtns = [];
  panel.classList.toggle('calm', !picks.length);
  if (!picks.length) { $('sideK').textContent = 'This week'; return calWeekPanel(panel); }
  $('sideK').textContent = one ? 'Meal' : `${picks.length} meals picked`;
  if (one && !calPlannable(one[1])) return calInfoPanel(panel, ...one);
  return calPlanPanel(panel, picks);
}

// calWeekPanel is the panel with nothing picked: the week in numbers and
// how to pick.
function calWeekPanel(panel) {
  const cells = calCells();
  const all = weekDates().flatMap((d) => (cells.get(d) || []).map((c) => [d, c]));
  const n = (f) => all.filter(([, c]) => f(c)).length;
  const sold = n((c) => c.state === 'sold' || c.state === 'sending');
  const free = n((c) => calPlannable(c) && !c.schedule);
  const queued = n((c) => !!c.schedule), selling = n((c) => !!c.task);
  const lines = [[{ t: `Week of ${fmtShort(calWeek)}`, c: 'nm' }], null];
  if (sold) lines.push([{ t: 'Sold ', c: 'c7' }, { t: String(sold), c: 'cf' }, { t: ' for ', c: 'c7' }, { t: rupees(sum(all.filter(([, c]) => c.sale != null && (c.state === 'sold' || c.state === 'sending')).map(([, c]) => D.sales[c.sale].amount))), c: 'c6' }]);
  if (selling) lines.push([{ t: 'Selling now ', c: 'c7' }, { t: String(selling), c: 'c6' }]);
  if (queued) lines.push([{ t: 'Scheduled ', c: 'c7' }, { t: String(queued), c: 'ce' }]);
  if (D.owner && free) lines.push([{ t: 'Registered, not up for sale ', c: 'c7' }, { t: String(free), c: 'cf' }]);
  if (lines.length === 2) lines.push([{ t: all.length ? 'Nothing sold or scheduled.' : 'Nothing registered this week.', c: 'c8' }]);
  fillLines(panel, lines);
}

// calInfoPanel is a meal the panel can't schedule: past, selling or sold.
// Its sale opens in the sell sheet.
function calInfoPanel(panel, date, c) {
  // The head names the meal and its time, so the lines start after them;
  // the click hints are for the grid. Extras get their own section.
  fillLines(panel, cellLines(date, c, { extras: false }).slice(2).filter((l) => !(Array.isArray(l) && l[0]?.c === 'lore')));
  const xnote = calXMealNote(c);
  if (xnote) panel.prepend(xnote);
  panel.prepend(calHead(c, date));
  const xsec = calExtrasSec(date, c);
  if (D.owner) {
    const open = (label, cls) => { const b = el('button', 'sell-btn ' + cls, label); b.type = 'button'; b.onclick = () => openSell(date, c); return b; };
    if (c.task) panel.append(calActs(open('MANAGE SALE', 'gold')));
    else if (SELL.isSold(c)) panel.append(calActs(saleChat(D.sales[c.sale]), open('DELETE SALE', 'red')));
    else if (c.schedule) panel.append(calActs(open('OPEN SCHEDULE', 'gold')));
  }
  if (xsec) panel.append(xsec);
}

function calHead(c, date) {
  const head = el('div', 'cal-head');
  const name = el('div', 'nm', `${messName(c.mess)} ${c.diet ? DIET_LABEL[c.diet].toLowerCase() + ' ' : ''}${c.meal}`);
  name.style.setProperty('color', messColor(c.mess));
  const box = el('div');
  box.append(name, el('div', 'ln c8', `${fmtDay(date)}, ${hm(c.start)}–${hm(c.end)}`));
  const close = el('button', 'pg cal-x'); close.type = 'button'; close.setAttribute('aria-label', 'Close');
  // A drawn cross, since the × glyph sits above the middle of its line.
  close.append(svgEl('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" aria-hidden="true"><path d="M2 2l6 6M8 2l-6 6" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>'));
  close.onclick = calClear;
  head.append(box, close);
  return head;
}

// saleChat opens the chat with a sold meal's buyer, or is null when the
// sale has no phone number.
function saleChat(s) {
  const href = s && chatHref(s.phone);
  if (!href) return null;
  const a = el('a', 'sell-btn', 'OPEN CHAT');
  a.href = href;
  if (href.startsWith('https:')) { a.target = '_blank'; a.rel = 'noopener noreferrer'; }
  return a;
}

const calActs = (...buttons) => { const a = el('div', 'sell-acts cal-acts'); a.append(...buttons.filter(Boolean)); return a; };

function calBtn(label, cls, fn) {
  const b = el('button', 'sell-btn ' + cls, label);
  b.type = 'button';
  b.disabled = calBusy || ((cls.includes('gold') || cls.includes('red')) && !!D.sell_off);
  b.onclick = fn;
  return b;
}

// calPlanPanel sells, schedules or reschedules the picked meals.
function calPlanPanel(panel, picks) {
  panel.replaceChildren();
  const one = picks.length === 1 ? picks[0] : null;
  const f = calForm;
  const scheduled = picks.filter(([, c]) => c.schedule);
  const fresh = picks.filter(([, c]) => !c.schedule);

  if (one) {
    const [date, c] = one;
    panel.append(calHead(c, date));
    if (c.schedule?.retry_at) panel.append(el('p', 'sell-err', `${c.schedule.detail}. Retrying at ${hm(c.schedule.retry_at)}.`));
    if (c.schedule_issue && !c.schedule) panel.append(el('p', 'sell-err', `${cap(c.schedule_state)}: ${c.schedule_issue}`));
    if (c.schedule?.rule_id) panel.append(calRuleNote(c.schedule));
    const xnote = calXMealNote(c);
    if (xnote) panel.append(xnote);
    if (c.kept && !c.schedule) {
      const allow = calBtn('ALLOW RULES AGAIN', '', () => calRun(async () => {
        await send('POST', 'api/recurring-rules', { action: 'allow', date, meal: c.meal });
        return { text: 'Rules can schedule it again.' };
      }));
      const note = el('div', 'cal-kept');
      note.append(el('p', 'sell-note', 'You kept this one, so recurring rules skip it.'), allow);
      panel.append(note);
    }
  } else {
    const head = el('div', 'cal-head');
    const box = el('div');
    box.append(el('div', 'nm', `${picks.length} meals`));
    const list = el('div', 'cal-list');
    for (const [date, c] of picks) {
      const chip = el('button', 'cal-chip' + (c.schedule ? ' on' : ''));
      chip.type = 'button';
      chip.style.setProperty('--m', messColor(c.mess));
      chip.append(svgEl(icon(c.meal)), `${fmt(date, { weekday: 'short', day: 'numeric' })}`);
      chip.title = `${cap(c.meal)}, ${fmtDay(date)}${c.schedule ? `, scheduled ${priceText(c.schedule)}` : ''}. Click to drop it from the pick.`;
      chip.onclick = () => calClick(calKey(date, c), true);
      list.append(chip);
    }
    box.append(list);
    const close = el('button', 'pg cal-x', '×'); close.type = 'button'; close.setAttribute('aria-label', 'Clear the pick'); close.onclick = calClear;
    head.append(box, close);
    panel.append(head);
    const parts = [fresh.length && `${fresh.length} not up for sale yet`, scheduled.length && `${scheduled.length} already scheduled`].filter(Boolean);
    panel.append(el('div', 'ln c7 cal-sum', parts.join(' · ')));
  }

  // Prices: the median mark only means something when the meals share it.
  const asks = [...new Set(picks.map(([, c]) => c.ask).filter((a) => a != null).map(Math.round))];
  const base = one ? one[1] : picks[0][1];
  const fieldset = el('fieldset', 'plan-fieldset cal-form');
  fieldset.disabled = calBusy || !!D.sell_off;
  const slider = priceSlider({ ...base, ask: asks.length === 1 ? asks[0] : null, task: null, planner: true, schedule: { min: f.min, max: f.max } },
    (lo, hi) => { if (lo !== f.min || hi !== f.max) f.touched = true; f.min = lo; f.max = hi; calDirty(); });
  fieldset.append(...slider.nodes);

  const time = calTimeBox(one ? one[1] : null, f, () => { f.touched = true; calDirty(); });
  const switches = el('div', 'sell-switches');
  const makeSwitch = (setting, label, ariaLabel, getOn, getSub, toggle) => {
    const sw = el('button', 'sell-sw');
    sw.type = 'button';
    sw.dataset.setting = setting;
    sw.setAttribute('role', 'switch');
    sw.setAttribute('aria-label', ariaLabel);
    const txt = el('span', 'sell-sw-t');
    const title = el('b', '', label);
    const sub = el('small');
    sub.id = `cal-sw-sub-${setting}`;
    sw.setAttribute('aria-describedby', sub.id);
    txt.append(title, sub);
    const knob = el('i');
    knob.setAttribute('aria-hidden', 'true');
    sw.append(txt, knob);
    const draw = () => {
      const on = !!getOn();
      sw.classList.toggle('on', on);
      sw.setAttribute('aria-checked', String(on));
      sub.textContent = getSub(on);
    };
    sw.onclick = () => { toggle(); f.touched = true; draw(); calDirty(); };
    draw();
    return sw;
  };
  const autoSw = makeSwitch(
    'autopilot',
    'Autopilot',
    'Autopilot',
    () => f.autopilot,
    (on) => (on ? 'Sells without you · skips buyers who need you' : 'Off · buyers who need you wait for you'),
    () => { f.autopilot = !f.autopilot; },
  );
  const ignSw = makeSwitch(
    'ignore-unregistered',
    'Ignore unregistered',
    'Ignore unregistered meals',
    () => f.ignoreUnregistered !== false,
    (on) => (on
      ? (one ? "Skips quietly if this meal isn't registered" : "Skips quietly if a meal isn't registered")
      : (one ? "Warns you if this meal isn't registered" : "Warns you if a meal isn't registered")),
    () => { f.ignoreUnregistered = !(f.ignoreUnregistered !== false); },
  );
  switches.append(autoSw, ignSw);
  fieldset.append(time, switches);
  panel.append(fieldset);

  const err = el('p', 'sell-err');
  err.setAttribute('role', 'alert');
  err.id = 'calErr';
  const note = el('p', 'sell-note cal-done');
  note.setAttribute('role', 'status');
  if (calNote?.key === calPicked.join(',') || calNote?.key === '*') {
    if (calNote.error) err.textContent = calNote.error; else note.textContent = calNote.text;
  }
  if (D.sell_off) err.textContent = D.sell_off;

  const acts = el('div', 'sell-acts cal-acts');
  acts.id = 'calActs';
  panel.append(err, note, acts);
  const xsec = one && calExtrasSec(...one);
  if (xsec) panel.append(xsec);
  calDirty();
}

// calDirty redraws the panel's buttons for the form as it stands, without
// rebuilding the form.
function calDirty() {
  const acts = $('calActs');
  if (!acts) return;
  const picks = calPicks(), f = calForm;
  if (!f || !picks.length) return;
  const one = picks.length === 1 ? picks[0] : null;
  const scheduled = picks.filter(([, c]) => c.schedule);
  const changed = picks.filter(([, c]) => !calUnchanged(c, f));
  const ok = calValid(f);
  const bs = [];
  if (one) {
    const [date, c] = one;
    const at = calAt(c, f.off);
    if (!c.schedule) {
      const label = at <= now() ? 'START SELLING NOW' : `SCHEDULE FOR ${hm(at)}`;
      bs.push(calBtn(label, 'gold', () => calSave(picks)));
    } else {
      const save = calBtn(changed.length ? 'SAVE CHANGES' : 'SAVED', 'gold', () => calSave(picks));
      save.disabled ||= !changed.length;
      // Start now sells at the prices on screen, saved or not.
      const start = calBtn('START NOW', '', () => calRun(async () => {
        const res = await send('POST', 'api/sell-action', { action: 'start', now: true, date, meal: c.meal, min: f.min, max: f.max, autopilot: !!f.autopilot, ignore_unregistered: f.ignoreUnregistered !== false });
        return res?.at ? { text: `Goes up at ${hm(res.at)}, once ${c.opens_after || 'the meal before'} ends.` } : {};
      }));
      start.disabled ||= !ok;
      bs.push(save, start, calUnscheduleBtn(scheduled));
    }
  } else {
    const add = changed.filter(([, c]) => !c.schedule).length, upd = changed.length - add;
    const label = [add && `SCHEDULE ${add}`, upd && `UPDATE ${upd}`].filter(Boolean).join(' · ') || 'ALL SET';
    const save = calBtn(label, 'gold', () => calSave(picks));
    save.disabled ||= !changed.length;
    bs.push(save);
    if (scheduled.length) bs.push(calUnscheduleBtn(scheduled));
  }
  for (const b of bs) if (b.classList.contains('gold')) b.disabled ||= !ok;
  acts.replaceChildren(...bs);
  // Say when each picked meal will go up.
  const when = document.querySelector('#insp .pr-when');
  if (when) when.textContent = one ? calWhenText(one[1], f.off) : `Each meal goes up ${offWords(f.off)}.`;
  // The extras go up with the meal, so their buttons follow the time too.
  calXDirty();
}

function calUnscheduleBtn(scheduled) {
  const n = scheduled.length;
  const b = calBtn(n > 1 ? `UNSCHEDULE ${n}` : 'UNSCHEDULE', 'red', () => {
    if (!b.dataset.sure) {
      b.dataset.sure = '1';
      b.textContent = n > 1 ? `SURE? UNSCHEDULE ${n}` : 'SURE? UNSCHEDULE';
      const ruled = scheduled.some(([, c]) => c.schedule.rule_id);
      if (ruled) $('calErr').textContent = 'Recurring rules will skip these meals until you allow them again.';
      return;
    }
    calRun(async () => {
      const fails = [];
      for (const [date, c] of scheduled) {
        try { await send('POST', 'api/sell-action', { action: 'unplan', id: c.schedule.id, revision: c.schedule.revision }); }
        catch (e) { fails.push(`${fmtDay(date)} ${c.meal}: ${e.message}`); }
      }
      if (fails.length) throw new Error(fails.join('\n'));
      return n > 1 ? { text: `Unscheduled ${n} meals.` } : {};
    });
  });
  return b;
}

function calWhenText(c, off) {
  const at = calAt(c, off);
  if (at <= now()) return 'Goes up as soon as you schedule it.';
  if (c.opens && at === c.opens && c.start + calClampOff(c, off) * 60 < c.opens) return `Waits for ${c.opens_after || 'the meal before'} to end, then sells till ${hm(c.end)}.`;
  return `${cap(offWords(calClampOff(c, off)))}, sells till ${hm(c.end)}.`;
}

// calTimeBox is the posting time: a −/+ box like the price boxes, in
// 5-minute steps. With one meal it shows the clock time; with several,
// minutes from each meal's start.
function calTimeBox(c, f, changed) {
  const w = el('div', 'pr-box cal-time');
  const lo = OFF_MIN, hi = c ? calOffMax(c) : 90;
  f.off = Math.max(lo, Math.min(hi, f.off));
  const minus = el('button', '', '−'), plus = el('button', '', '+');
  const out = el('output', 'cal-time-v');
  out.tabIndex = 0;
  out.setAttribute('role', 'spinbutton');
  out.setAttribute('aria-label', 'Posting time');
  out.setAttribute('aria-valuemin', String(lo));
  out.setAttribute('aria-valuemax', String(hi));
  const when = el('p', 'sell-note pr-when');
  const draw = () => {
    const cur = el('span', 'cur');
    cur.append(uiIcon('clock'));
    if (c) out.replaceChildren(cur, hm(calAt(c, f.off)));
    else out.replaceChildren(cur, `${Math.abs(f.off)}`, el('small', '', f.off < 0 ? ' MIN BEFORE' : f.off > 0 ? ' MIN AFTER' : ' AT START'));
    out.setAttribute('aria-valuenow', String(f.off));
    out.setAttribute('aria-valuetext', c ? `${hm(calAt(c, f.off))}, ${offWords(f.off)}` : offWords(f.off));
    minus.disabled = f.off <= lo;
    plus.disabled = f.off >= hi;
  };
  const step = (d) => {
    // Land on the next multiple of the step, like the price boxes.
    const next = d > 0 ? (Math.floor(f.off / calStep) + 1) * calStep : (Math.ceil(f.off / calStep) - 1) * calStep;
    f.off = Math.max(lo, Math.min(hi, next));
    draw(); changed();
  };
  for (const [b, d, word] of [[minus, -1, 'Earlier'], [plus, 1, 'Later']]) {
    b.type = 'button';
    b.setAttribute('aria-label', `${word} by ${calStep} minutes`);
    b.onclick = () => step(d);
  }
  out.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowUp' || e.key === 'ArrowRight') { e.preventDefault(); step(1); }
    if (e.key === 'ArrowDown' || e.key === 'ArrowLeft') { e.preventDefault(); step(-1); }
  });
  const field = el('div', 'pr-in');
  field.append(minus, out, plus);
  w.append(el('span', 'pr-k', 'GOES UP'), field, when);
  draw();
  return w;
}

// calRun runs one panel action, then reloads. fn returns {text} for the
// note under the buttons.
async function calRun(fn) {
  calBusy = true;
  const key = calPicked.join(',');
  calNote = null;
  renderCalendar();
  try {
    const out = await fn();
    if (out?.text) calNote = { key: '*', text: out.text };
    calForm = null;
  } catch (e) {
    calNote = { key, error: e.message };
  } finally {
    calBusy = false;
    await load();
    if (typeof loadRecurringRules === 'function') loadRecurringRules();
  }
}

// calSave schedules every picked meal the form would change. Meals that
// fail stay picked with the reason; the rest leave the pick.
async function calSave(picks) {
  const f = calForm;
  if (!calValid(f)) { $('calErr').textContent = 'Use whole rupees: lowest at least ₹1, opening at least the lowest and at most ₹10,000.'; return; }
  const todo = picks.filter(([, c]) => !calUnchanged(c, f));
  calBusy = true;
  calNote = { key: calPicked.join(','), text: todo.length > 1 ? `Saving 0 of ${todo.length}…` : 'Saving…' };
  renderCalendar();
  const failed = [], lines = [];
  let started = 0, done = 0;
  for (const [date, c] of todo) {
    try {
      const res = await send('POST', 'api/sell-action', calPlanBody(date, c, f));
      if (!res?.at) started++;
      done++;
      const s = document.querySelector('#insp .cal-done');
      if (s && todo.length > 1) s.textContent = `Saving ${done} of ${todo.length}…`;
    } catch (e) {
      failed.push(calKey(date, c));
      lines.push(`${fmtDay(date)} ${c.meal}: ${e.message}`);
    }
  }
  calBusy = false;
  const ok = todo.length - failed.length;
  if (failed.length) {
    calPicked = failed;
    calForm = { ...f, key: failed.join(',') };
    calNote = { key: failed.join(','), error: `${ok ? `Saved ${ok}. ` : ''}${failed.length === 1 && todo.length === 1 ? lines[0].replace(/^[^:]*: /, '') : `These didn't save:\n${lines.join('\n')}`}` };
  } else {
    calNote = null;
    if (picks.length > 1) {
      const what = started === ok ? (ok > 1 ? `Selling ${ok} meals now.` : 'Selling now.')
        : ok > 1 ? `Scheduled ${ok} meals${started ? `, ${started} selling now` : ''}.` : 'Scheduled.';
      calPicked = [];
      toast(what);
    }
    calForm = null;
  }
  await load();
  if (typeof loadRecurringRules === 'function') loadRecurringRules();
}

const calHasRules = () => typeof recurringRules !== 'undefined' && recurringRules.some((r) => r.enabled);

// calRuleNote names the rule behind a schedule and says what editing it here does.
function calRuleNote(sc) {
  const r = typeof recurringRules !== 'undefined' ? recurringRules.find((x) => x.id === sc.rule_id) : null;
  const name = r?.name || `Rule #${sc.rule_id}`;
  const rel = r?.pricing === 'median' ? r.relative?.[sc.meal] : null;
  const note = el('p', 'sell-note plan-rule');
  const link = el('a', 'nav-link', 'Edit rule'); link.href = '#recurring-rule=' + sc.rule_id;
  note.append(`From ${name}. `);
  if (sc.overridden) note.append('Edited here, so rule changes leave it alone. ');
  else if (rel) note.append(`Price follows the median at ${signedPct(rel.low)} to ${signedPct(rel.high)}. Saving here fixes it for this meal. `);
  else note.append('Saving here keeps it as is when the rule changes. ');
  note.append(link);
  return note;
}

// ---------- extras ----------

// An extra (an egg registered with Kadamba's dinner) sells on its own: the
// meal's sale never includes it. The section lists what the mess portal
// has registered for the meal, the extras already up for sale or sold, and
// for the owner a form to put some up: how many, at what price.

// calXWant: the page has nothing on c's extras because it only asks the
// portal for today and tomorrow, and the panel hasn't asked yet.
const calXWant = (date, c) => c.state !== 'none' && c.end > now() && !c.extras?.length && !c.extras_err
  && date > addDays(D.today, 1) && !calXFetched.has(calKey(date, c));

// calXLoad asks the server, and through it the mess portal, which extras
// are registered for date's meal. refresh skips the server's minute-long
// cache. The panel redraws once the answer is in.
async function calXLoad(date, meal, refresh) {
  const key = `${date}|${meal}`;
  const reqRev = calDRev;
  const prev = calXFetched.get(key);
  calXFetched.set(key, { ...(prev || {}), loading: true });
  calXVer++;
  let next;
  try {
    const r = await fetch(`api/meal-extras?date=${encodeURIComponent(date)}&meal=${encodeURIComponent(meal)}${refresh ? '&refresh=1' : ''}`, { cache: 'no-store' });
    if (r.status === 401) { toLogin(); return; }
    if (!r.ok) {
      const data = await r.json().catch(() => ({}));
      throw new Error((data && data.error) || (typeof httpError === 'function' ? httpError(r.status, "Couldn't check extras.") : "Couldn't check extras."));
    }
    const data = typeof parseJSON === 'function' ? await parseJSON(r, "Couldn't check extras.") : await r.json();
    next = { extras: data.extras || [], at: data.verified_at || Math.floor(now()), dRev: reqRev, error: data.error || '' };
  } catch (e) {
    next = { extras: prev?.extras || null, at: Math.floor(now()), dRev: reqRev, error: (typeof plainError === 'function' ? plainError(e, "Couldn't check extras.") : e).message };
  }
  calXFetched.set(key, next);
  calXVer++;
  if (D) renderCalendar();
}

// calXClamp keeps a count of extras to sell between 1 and what is free.
const calXClamp = (n, available) => Math.max(1, Math.min(Math.max(1, available), Math.round(Number(n) || 1)));

const calXPlural = (name) => { const w = (name || 'extra').toLowerCase(); return /s$/.test(w) ? w : w + 's'; };

// calXMealNote explains how selling extras separately works and warns that
// meals and extras share the same account QR at the mess counter.
function calXMealNote(c) {
  const xs = (c.extras || []).filter((x) => x.total || x.slots?.length);
  if (!xs.length) return null;
  const names = xs.map((x) => (x.name.includes(' ') ? x.name : calXPlural(x.name))).join(' and ');
  const p = el('p', 'sell-note cal-xmeal');
  p.append(svgEl(extraIcon()), `Sell ${names} on their own under Extras. Mess and extras share your account QR, so tell buyers what they're scanning for.`);
  return p;
}

// calXWhen is when extras sold from the panel go up: in the plan panel, at
// the posting time and autopilot set for the meal; otherwise when a meal
// sold now would (listAt), 0 meaning straight away.
function calXWhen(date, c) {
  const f = calForm;
  if (f && calPicked.length === 1 && calPicked[0] === calKey(date, c) && calPlannable(c)) {
    const at = calAt(c, f.off);
    return { at: at <= now() ? 0 : at, autopilot: !!f.autopilot, ignoreUnregistered: f.ignoreUnregistered !== false };
  }
  return { at: typeof listAt === 'function' ? listAt(c) || 0 : 0, autopilot: false, ignoreUnregistered: true };
}

// calXBody is the sell-extras action for count of extra x on date's meal.
function calXBody(date, c, x, f, startNow) {
  const w = calXWhen(date, c);
  const body = { action: 'sell-extras', date, meal: c.meal, extra: x.name, count: calXClamp(f.count, x.available), min: f.min, max: f.max, autopilot: w.autopilot, ignore_unregistered: w.ignoreUnregistered };
  if (startNow || !w.at) body.now = true;
  else body.at = w.at;
  return body;
}

// calXSell puts the form's count of extra x up for sale, then reloads.
async function calXSell(date, c, x, f, startNow) {
  const key = calKey(date, c);
  if (!calValid(f)) { calXNote = { key, error: 'Use whole rupees: lowest at least ₹1, opening at least the lowest and at most ₹10,000.' }; calPanelSig = ''; renderCalPanel(); return; }
  const body = calXBody(date, c, x, f, startNow);
  calBusy = true;
  calXNote = { key, text: 'Checking your extras on the mess portal…' };
  renderCalendar();
  try {
    const res = await send('POST', 'api/sell-action', body);
    const n = res?.count || body.count;
    const what = extraWord(res?.extra || x.name, n);
    const left = res && res.verified_available != null ? ` ${res.verified_available} left to sell.` : '';
    calXNote = { key, text: res?.at ? `Scheduled ${what} for ${hm(res.at)}.${left}` : `Selling ${what} now.${left}` };
    calXForms.delete(`${key}|${x.name}`);
    calXFetched.delete(key);
  } catch (e) {
    calXNote = { key, error: e.message };
  } finally {
    calBusy = false;
    await load();
    // load redraws on success; this also covers a reload that failed.
    if (D) renderCalendar();
  }
}

// calXDirty relabels the extras' sell buttons for the posting time now set.
function calXDirty() {
  for (const b of calXBtns) b.draw();
}

const XSLOT = {
  selling: ['SELLING', 'sel'], scheduled: ['SCHEDULED', 'sch'], armed: ['PAYING', 'arm'], sending: ['PAID', 'arm'],
  sold: ['SOLD', 'sold'], handoff: ['HANDED OFF', 'arm'],
};

// calXSlot is one extra already up for sale or sold. It opens the sell
// sheet, to reprice, mark sold, stop, unschedule or delete the sale.
function calXSlot(date, c, x, s) {
  const n = /#e(\d+)$/.exec(s.slot)?.[1];
  const [word, cls] = XSLOT[s.state] || [String(s.state || '').toUpperCase(), ''];
  const b = el(D.owner ? 'button' : 'div', `cal-xslot ${cls}`);
  if (D.owner) {
    b.type = 'button';
    b.disabled = calBusy;
    b.onclick = () => openSell(date, extraCell(date, c, x, s));
  }
  const t = s.task, sc = s.schedule;
  const price = t ? priceText(t) : sc ? priceText(sc) : s.amount ? rupees(s.amount) : '';
  const tag = el('b');
  if (s.state === 'scheduled' && sc) tag.append(uiIcon('clock'), ' ' + hm(sc.at));
  else tag.textContent = word;
  b.append(el('span', 'n', `${x.name}${n ? ' ' + n : ''}`), tag, el('span', 'p', price));
  if (s.buyer) b.append(el('span', 'who', s.buyer));
  b.setAttribute('aria-label', `${x.name}${n ? ' ' + n : ''}: ${word.toLowerCase()}${price ? ', ' + price : ''}${s.buyer ? ', ' + s.buyer : ''}`);
  return b;
}

// calXCount is the how-many box: − / count / + between 1 and max.
function calXCount(f, max, changed) {
  const w = el('div', 'pr-box cal-xcount');
  const minus = el('button', '', '−'), plus = el('button', '', '+');
  const out = el('output', 'cal-time-v');
  out.tabIndex = 0;
  out.setAttribute('role', 'spinbutton');
  out.setAttribute('aria-label', 'How many to sell');
  out.setAttribute('aria-valuemin', '1');
  out.setAttribute('aria-valuemax', String(max));
  const draw = () => {
    f.count = calXClamp(f.count, max);
    out.replaceChildren(String(f.count), el('small', '', ` OF ${max}`));
    out.setAttribute('aria-valuenow', String(f.count));
    minus.disabled = f.count <= 1;
    plus.disabled = f.count >= max;
  };
  const step = (d) => { f.count = calXClamp(f.count + d, max); draw(); changed(); };
  for (const [b, d, word] of [[minus, -1, 'One fewer'], [plus, 1, 'One more']]) {
    b.type = 'button';
    b.setAttribute('aria-label', word);
    b.onclick = () => step(d);
  }
  out.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowUp' || e.key === 'ArrowRight') { e.preventDefault(); step(1); }
    if (e.key === 'ArrowDown' || e.key === 'ArrowLeft') { e.preventDefault(); step(-1); }
  });
  const field = el('div', 'pr-in');
  field.append(minus, out, plus);
  w.append(el('span', 'pr-k', 'HOW MANY'), field);
  draw();
  return w;
}

// calXForm is the owner's form for selling some of extra x.
function calXForm(date, c, x, primary = false) {
  const fk = `${calKey(date, c)}|${x.name}`;
  let f = calXForms.get(fk);
  if (!f) {
    const base = { extra: x.name, rate: x.rate, ask: null, task: null, schedule: null, planner: true };
    const [min, max] = sellDefaults(base, sellBounds(base));
    f = { count: x.available, min, max };
    calXForms.set(fk, f);
  }
  f.count = calXClamp(f.count, x.available);
  const box = el('fieldset', 'plan-fieldset cal-xform');
  box.disabled = calBusy || !!D.sell_off;
  const acts = el('div', 'sell-acts cal-acts');
  const go = calBtn('', primary ? 'gold cal-xgo' : 'cal-xgo', () => calXSell(date, c, x, f, false));
  const now_ = calBtn('SELL NOW', '', () => calXSell(date, c, x, f, true));
  now_.title = 'Post it now instead of with the meal';
  const draw = () => {
    const w = calXWhen(date, c);
    const what = extraWord(x.name, f.count).toUpperCase();
    go.textContent = w.at ? `SCHEDULE ${what} · ${hm(w.at)}` : `SELL ${what} NOW`;
    now_.hidden = !w.at;
    go.disabled = calBusy || !!D.sell_off || !calValid(f);
  };
  const count = calXCount(f, x.available, draw);
  const slider = priceSlider({ extra: x.name, rate: x.rate, ask: null, task: null, planner: true, schedule: { min: f.min, max: f.max } },
    (lo, hi) => { f.min = lo; f.max = hi; draw(); });
  box.append(count, ...slider.nodes);
  acts.append(go, now_);
  calXBtns.push({ draw });
  draw();
  return [box, acts];
}

// calExtrasSec is the panel's Extras section for one meal, or null when
// there is nothing to show or check.
function calExtrasSec(date, c) {
  const key = calKey(date, c);
  const f = calXFetched.get(key);
  const xs = c.extras || [];
  const ahead = c.state !== 'none' && c.end > now();
  if (!xs.length && !c.extras_err && !f && !(ahead && D.owner)) return null;

  const sec = el('section', 'cal-xsec');
  sec.setAttribute('aria-label', 'Extras');
  const head = el('div', 'cal-xhead');
  const k = el('span', 'side-k', 'EXTRAS');
  const when = el('span', 'cal-xwhen');
  if (f?.loading) when.textContent = 'checking the portal…';
  else if (f?.at) when.textContent = `checked ${hm(f.at)}`;
  else if (c.extras_verified_at) when.textContent = `checked ${hm(c.extras_verified_at)}`;
  else if (xs.length && D.now) when.textContent = `checked ${hm(D.now)}`;
  const verify = el('button', 'pg cal-xverify', f?.loading ? '…' : '↻ VERIFY');
  verify.type = 'button';
  verify.disabled = calBusy || !!f?.loading;
  verify.title = 'Ask the mess portal again how many are registered';
  verify.setAttribute('aria-label', 'Check the registered extras on the mess portal again');
  verify.onclick = () => calXLoad(date, c.meal, true);
  head.append(k, when, verify);
  sec.append(head);

  if (c.extras_err) sec.append(el('p', 'sell-err', `Couldn't check the portal: ${c.extras_err}`));
  if (!xs.length) {
    sec.append(el('p', 'sell-note cal-xnone', f?.loading && !c.extras_err ? 'Asking the mess portal…' : 'No extras registered for this meal.'));
  }
  let extraPrimary = !(calPlannable(c) || c.task || (!SELL.isSold(c) && c.schedule));
  for (const x of xs) {
    const item = el('div', 'cal-xitem');
    const name = el('div', 'cal-xname');
    const ic = el('span', 'cal-xic');
    ic.append(svgEl(extraIcon()));
    name.append(ic, el('b', '', x.name), el('span', '', `${x.total} registered`));
    if (x.rate) name.append(el('span', 'cal-xrate', `${rupees(x.rate)} each`));
    item.append(name);
    const pills = el('div', 'cal-xpills');
    const pill = (n, word, cls) => { if (n) pills.append(el('span', 'xpill ' + cls, `${n} ${word}`)); };
    pill(x.available, 'TO SELL', 'left');
    pill(x.selling, 'SELLING', 'sel');
    pill(x.scheduled, 'SCHEDULED', 'sch');
    pill(x.sold, 'SOLD', 'sold');
    pill(x.availed, 'EATEN', 'ate');
    if (!pills.children.length) pills.append(el('span', 'xpill ate', x.total ? 'NONE LEFT' : 'NONE'));
    item.append(pills);
    if (x.earned) item.append(el('p', 'sell-note cal-xearned', `Earned ${rupees(x.earned)} from ${extraWord(x.name, x.sold)}.`));
    if (x.slots?.length) {
      const list = el('div', 'cal-xslots');
      for (const s of x.slots) list.append(calXSlot(date, c, x, s));
      item.append(list);
    }
    if (D.owner && x.available > 0 && c.end > now()) {
      item.append(...calXForm(date, c, x, extraPrimary));
      extraPrimary = false;
    }
    sec.append(item);
  }

  const err = el('p', 'sell-err');
  err.setAttribute('role', 'alert');
  const note = el('p', 'sell-note cal-done');
  note.setAttribute('role', 'status');
  if (calXNote?.key === key) { if (calXNote.error) err.textContent = calXNote.error; else note.textContent = calXNote.text; }
  sec.append(err, note);
  return sec;
}

// calGoto shows the week with date and opens that meal in the panel.
function calGoto(date, meal) {
  calNav(() => {
    calWeek = mondayOf(date);
    calPicked = [`${date}|${meal}`];
    calNote = null;
    calXNote = null;
  }, true);
  $('insp').scrollIntoView({ block: 'center' });
}

function renderCalendarLoading() {
  const mk = (tag, cls) => {
    const n = el(tag, cls);
    n.setAttribute('aria-hidden', 'true');
    return n;
  };
  $('ledMeta').replaceChildren(mk('span', 'skel skel-bar skel-week-meta'));
  const g = $('lgrid');
  g.classList.add('is-loading');
  const nodes = [el('div')];
  for (let d = 0; d < 7; d++) {
    const h = mk('div', 'dh skel-dh');
    h.append(mk('span', 'skel skel-bar skel-dh-d'), mk('span', 'skel skel-bar skel-dh-v'));
    nodes.push(h);
  }
  for (let m = 0; m < 4; m++) {
    const mh = mk('div', 'mh');
    mh.append(mk('span', 'skel skel-mh'));
    nodes.push(mh);
    for (let d = 0; d < 7; d++) nodes.push(mk('div', 'slot skel'));
  }
  g.replaceChildren(...nodes);

  const insp = $('insp');
  insp.classList.add('is-loading');
  const lines = mk('div', 'skel-insp');
  lines.append(mk('span', 'skel skel-bar w55'), mk('span', 'skel skel-bar w80'), mk('span', 'skel skel-bar w65'));
  insp.replaceChildren(lines);

  const flt = $('lfilter');
  flt.classList.add('is-loading');
  flt.replaceChildren(...Array.from({ length: 5 }, () => mk('span', 'lf skel skel-pill')));
}

function clearCalendarLoading() {
  $('ledMeta').replaceChildren();
  $('lgrid').classList.remove('is-loading');
  $('lgrid').replaceChildren();
  $('insp').classList.remove('is-loading');
  $('insp').replaceChildren();
  $('lfilter').classList.remove('is-loading');
  $('lfilter').replaceChildren();
}

// ---------- events ----------

$('lgrid').addEventListener('click', (e) => {
  const h = e.target.closest('[data-pick]');
  if (h) { calPickAll(h.dataset.pick.split(',')); return; }
  const n = e.target.closest('.cell');
  if (n?.dataset.k) calClick(n.dataset.k, calMulti || e.shiftKey || e.ctrlKey || e.metaKey);
});
$('lgrid').addEventListener('keydown', (e) => {
  const n = e.target.closest('.cell');
  if (!n?.dataset.k || (e.key !== 'Enter' && e.key !== ' ')) return;
  e.preventDefault();
  calClick(n.dataset.k, calMulti || e.shiftKey);
  // The grid was rebuilt; keep focus on the same meal.
  for (const x of $('lgrid').querySelectorAll('.cell')) if (x.dataset.k === n.dataset.k) x.focus();
});
$('calMulti').addEventListener('click', () => {
  calMulti = !calMulti;
  // Turning it off with several picked keeps the first open.
  if (!calMulti && calPicked.length > 1) calPicked = [];
  renderCalendar();
});
$('pgPrev').addEventListener('click', () => { if (!D) return; calNav(() => { calWeek = addDays(calWeek, -7); }); });
$('pgNext').addEventListener('click', () => { if (!D) return; calNav(() => { calWeek = addDays(calWeek, 7); }); });
$('pgToday').addEventListener('click', () => { if (!D) return; calNav(() => { calWeek = mondayOf(D.today); }); });
if (typeof addEventListener === 'function') {
  addEventListener('popstate', () => {
    const st = calParseUrl(typeof location !== 'undefined' ? location.search : '');
    calWeek = st.week;
    calFilter = st.filter;
    calUrlDirty = st.dirty;
    if (D) renderCalendar();
  });
}
addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && calPicked.length && $('modal').hidden && !e.target.closest('.modal')) calClear();
});
if ((typeof D === 'undefined' || !D) && (typeof failed === 'undefined' || !failed)) renderCalendarLoading();
