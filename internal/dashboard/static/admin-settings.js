'use strict';

// The admin settings page: what changes messwa for everyone, saved to
// /api/admin/settings. Only admins can open the page (see pageRoles).

bindToggles();
for (const box of document.querySelectorAll('.step[data-key]')) hoursStepper(box);

// ---------- market ----------

// A list of short strings, as chips with ✕ and a ＋ that opens an input.
for (const box of document.querySelectorAll('[data-list]')) {
  const key = box.dataset.list;
  const emoji = 'emoji' in box.dataset;
  const minimum = key === 'sold.emojis' ? 1 : 0;
  let adding = false;
  paint(() => {
    const list = draft[key];
    const chips = list.map((w, i) => {
      const c = el('span', 'chip' + (emoji ? ' emoji' : ''), w);
      if (list.length > minimum) {
        const x = el('button', 'x', '✕');
        x.type = 'button';
        x.setAttribute('aria-label', `Remove ${w}`);
        x.addEventListener('click', () => set(key, list.filter((_, j) => j !== i)));
        c.append(x);
      }
      return c;
    });
    if (adding) {
      const c = el('span', 'chip' + (emoji ? ' emoji' : ''));
      const inp = el('input');
      inp.maxLength = emoji ? 8 : 24;
      inp.setAttribute('aria-label', emoji ? 'New emoji' : 'New word');
      const done = (keep) => {
        if (!adding) return;
        adding = false;
        const v = inp.value.trim();
        if (keep && v && !list.includes(v)) set(key, [...list, v]); else repaint();
      };
      inp.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') { e.preventDefault(); done(true); }
        if (e.key === 'Escape') done(false);
      });
      inp.addEventListener('blur', () => done(true));
      c.append(inp);
      chips.push(c);
      requestAnimationFrame(() => inp.focus());
    } else {
      const add = el('button', 'chip add', emoji ? '＋' : '＋ word');
      add.type = 'button';
      add.addEventListener('click', () => { adding = true; repaint(); });
      chips.push(add);
    }
    box.replaceChildren(...chips);
  });
}


// ---------- calendar ----------

const MEAL_COLOR = { breakfast: '#f2b51b', lunch: '#34c463', snacks: '#5aa9ff', dinner: '#e2553f' };
const MEAL_SHORT = { breakfast: 'BF' };
const clock = (s) => { const [h, m] = s.split(':').map(Number); return h * 60 + m; };

function restartTag(id, key) {
  paint(() => { $(id).hidden = !(D.restart.includes(key) || !same(draft[key], D.values[key])); });
}
restartTag('messRestart', 'messes.veg_only');

let mealInputs = null;
// Meal time inputs holding text that isn't HH:MM. They aren't in draft,
// so Save would quietly drop them.
const badTimes = new Set();
pending = () => badTimes.size > 0;
beforeSave = () => (badTimes.size ? 'Write meal times as HH:MM, like 07:30.' : '');
onReset = (afterSave) => { if (!afterSave) badTimes.clear(); };
paint(() => {
  const times = draft['meals.times'];
  const bars = [el('div', 'axis')];
  for (const name of D.meals) {
    const t = times[name];
    if (!t) continue;
    const st = clock(t.starts);
    const en = clock(t.ends);
    if (!(en > st)) continue;
    const b = el('div', 'meal');
    b.style.left = `${(st / 1440) * 100}%`;
    b.style.width = `${((en - st) / 1440) * 100}%`;
    b.style.background = MEAL_COLOR[name] || '#9aa3b5';
    const label = el('span', '', MEAL_SHORT[name] || name);
    label.style.color = MEAL_COLOR[name] || '#9aa3b5';
    b.append(label);
    bars.push(b);
  }
  const ticks = el('div', 'ticks');
  for (const h of [0, 6, 12, 18, 24]) ticks.append(el('span', '', String(h)));
  $('day').replaceChildren(...bars, ticks);

  // The inputs are built once so typing in one keeps its focus.
  if (!mealInputs) {
    mealInputs = {};
    for (const name of D.meals) {
      const row = el('div', 'time');
      const dot = el('span', 'dot');
      dot.style.background = MEAL_COLOR[name] || '#9aa3b5';
      // Text, not type=time: that shows 12-hour clocks in some locales,
      // and the mess timings are 24-hour.
      const a = el('input');
      const b = el('input');
      for (const x of [a, b]) {
        x.type = 'text';
        x.inputMode = 'numeric';
        x.maxLength = 5;
        x.placeholder = 'HH:MM';
        x.spellcheck = false;
      }
      a.setAttribute('aria-label', `${name} starts`);
      b.setAttribute('aria-label', `${name} ends`);
      const hhmm = (v) => /^([01]\d|2[0-3]):[0-5]\d$/.test(v);
      const update = () => {
        for (const x of [a, b]) x.classList.toggle('red', !hhmm(x.value));
        // The row saves as a pair, so a good time beside a bad one is held
        // too, or the repaint would put the old one back.
        if (!hhmm(a.value) || !hhmm(b.value)) { badTimes.add(a).add(b); repaint(); return; }
        badTimes.delete(a);
        badTimes.delete(b);
        set('meals.times', Object.assign(clone(draft['meals.times']), { [name]: { starts: a.value, ends: b.value } }));
      };
      a.addEventListener('change', update);
      b.addEventListener('change', update);
      row.append(dot, el('b', '', MEAL_SHORT[name] || name), a, b);
      $('mealTimes').append(row);
      mealInputs[name] = [a, b];
    }
  }
  for (const [name, [a, b]] of Object.entries(mealInputs)) {
    const t = times[name] || { starts: '', ends: '' };
    // A time that isn't HH:MM yet stays as typed until it's fixed or undone.
    const keep = (x) => document.activeElement === x || badTimes.has(x);
    if (!keep(a)) { a.value = t.starts; a.classList.remove('red'); }
    if (!keep(b)) { b.value = t.ends; b.classList.toggle('red', !!t.starts && clock(t.ends) <= clock(t.starts)); }
  }
});

// Seasons: a year bar, then one row per season.
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const DAYS_IN = [31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
const yearDay = (md) => { const [m, d] = md.split('-').map(Number); return DAYS_IN.slice(0, m - 1).reduce((a, b) => a + b, 0) + d - 1; };

function monthDay(value, onChange, label) {
  const [m, d] = value.split('-').map(Number);
  const ms = el('select');
  const ds = el('select');
  ms.setAttribute('aria-label', `${label} month`);
  ds.setAttribute('aria-label', `${label} day`);
  MONTHS.forEach((n, i) => ms.append(new Option(n, String(i + 1))));
  const days = () => {
    const keep = Number(ds.value) || d;
    ds.replaceChildren(...Array.from({ length: DAYS_IN[Number(ms.value) - 1] }, (_, i) => new Option(String(i + 1), String(i + 1))));
    ds.value = String(Math.min(keep, ds.options.length));
  };
  ms.value = String(m);
  days();
  ds.value = String(d);
  const emit = () => onChange(`${ms.value.padStart(2, '0')}-${ds.value.padStart(2, '0')}`);
  ms.addEventListener('change', () => { days(); emit(); });
  ds.addEventListener('change', emit);
  const box = el('span', 'md');
  box.append(ms, ds);
  return box;
}

// seasonRows is the list the rows show, so a repaint rebuilds them only
// when something else changed it (add, remove, undo, save).
let seasonRows = null;
paint(() => {
  const ss = draft['seasons'];
  const bar = [];
  for (const s of ss) {
    const a = yearDay(s.starts);
    const b = yearDay(s.ends);
    const parts = b >= a ? [[a, b]] : [[a, 364], [0, b]];
    for (const [x, y] of parts) {
      const seg = el('div', 'yseg ' + (s.term ? 'term' : 'brk'), (y - x) > 40 ? s.name.split(' ')[0] : '');
      seg.style.left = `${(x / 365) * 100}%`;
      seg.style.width = `${((y - x + 1) / 365) * 100}%`;
      seg.title = s.name;
      bar.push(seg);
    }
  }
  $('year').replaceChildren(...bar);

  // Typing in a row updates seasonRows first, so the row keeps its focus.
  if (same(seasonRows, ss)) return;
  seasonRows = clone(ss);
  const rows = ss.map((s, i) => {
    const row = el('div', 'season');
    const name = el('input');
    name.type = 'text';
    name.value = s.name;
    name.maxLength = 40;
    name.setAttribute('aria-label', 'Season name');
    const edit = (patch) => {
      const next = clone(draft['seasons']);
      Object.assign(next[i], patch);
      seasonRows = clone(next);
      set('seasons', next);
    };
    name.addEventListener('input', () => edit({ name: name.value }));
    const term = el('button', 'term-tg', 'Term');
    term.type = 'button';
    term.setAttribute('aria-pressed', String(s.term));
    term.addEventListener('click', () => { term.setAttribute('aria-pressed', String(!draft['seasons'][i].term)); edit({ term: !draft['seasons'][i].term }); });
    const del = el('button', 'icon-btn', '✕');
    del.type = 'button';
    del.setAttribute('aria-label', `Remove ${s.name}`);
    del.addEventListener('click', () => set('seasons', draft['seasons'].filter((_, j) => j !== i)));
    row.append(name, term, monthDay(s.starts, (v) => edit({ starts: v }), 'Starts'), el('span', 'to', '→'), monthDay(s.ends, (v) => edit({ ends: v }), 'Ends'), del);
    return row;
  });
  const add = el('button', 'chip add', '＋ season');
  add.type = 'button';
  add.addEventListener('click', () => set('seasons', [...draft['seasons'], { name: 'New season', term: false, starts: '01-01', ends: '01-01' }]));
  $('seasons').replaceChildren(...rows, add);
});

paint(() => {
  const veg = draft['messes.veg_only'];
  $('messes').replaceChildren(...D.messes.map((m) => {
    const c = el('button', 'chip mess');
    c.type = 'button';
    c.setAttribute('aria-pressed', String(!!veg[m]));
    c.title = veg[m] ? 'Veg only. Click to allow non-veg.' : 'Click to mark veg only';
    const ic = el('span', 'mess-ic');
    ic.append(svgEl(messIcon(m)));
    c.append(ic, cap(m));
    if (veg[m]) {
      const lf = el('span', 'leaf');
      lf.append(uiIcon('leaf'));
      c.append(lf);
    }
    c.addEventListener('click', () => set('messes.veg_only', Object.assign(clone(veg), { [m]: !veg[m] })));
    return c;
  }));
});

// ---------- start ----------

(async () => {
  if (!(await startSettings('api/admin/settings'))) return;
  $('main').hidden = false;
  repaint();
})();
