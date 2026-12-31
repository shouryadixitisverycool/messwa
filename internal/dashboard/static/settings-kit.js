'use strict';

// What the settings page and the admin settings page share: a draft of
// the values that Save sends to one endpoint, Undo, and the controls that
// bind to a key. A value that matches the default isn't saved, so it
// keeps following config.toml.

const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const clone = (v) => JSON.parse(JSON.stringify(v));
const store = {
  get(k) { try { return JSON.parse(localStorage.getItem(k) || 'null'); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* private window */ } },
};
const reducedMotion = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

let D = null;   // last GET of the endpoint
let draft = {}; // D.values with this page's edits
const painters = [];
const paint = (fn) => { painters.push(fn); return fn; };
// beforeSave returns an error to show instead of saving, or ''. onReset
// runs after Undo and after a save, for state a page keeps beside draft.
// pending says that state still needs a save or an Undo.
let beforeSave = () => '';
let onReset = () => {};
let pending = () => false;
let saving = false;

function set(key, v) {
  draft[key] = v;
  repaint();
}
function patch(values) {
  Object.assign(draft, values);
  repaint();
}
function repaint() {
  if (!D) return;
  for (const p of painters) {
    try { p(); } catch (e) { console.error(e); }
  }
  paintSave();
}

const changedKeys = () => (D ? Object.keys(D.values).filter((k) => !same(draft[k], D.values[k])) : []);

function paintSave() {
  const n = changedKeys().length;
  const dirty = n > 0 || pending();
  if (!dirty && !saving) showErr();
  $('save').classList.toggle('clean', !dirty);
  $('saveTxt').replaceChildren(...(n ? [el('b', '', String(n)), ` unsaved change${n > 1 ? 's' : ''}`] : [dirty ? 'Not done yet' : 'All saved']));
  $('undo').disabled = !dirty || saving;
  $('saveBtn').disabled = !dirty || saving;
}

function showErr(e) {
  const msg = e ? e.message || String(e) : '';
  const saveErr = $('saveErr');
  const pageErr = $('err');
  const docked = !!(saveErr && $('main') && !$('main').hidden);
  if (saveErr) {
    saveErr.textContent = docked ? msg : '';
    saveErr.hidden = !(docked && msg);
    $('save')?.classList.toggle('has-err', !!(docked && msg));
  }
  if (pageErr) {
    pageErr.textContent = docked ? '' : msg;
    pageErr.hidden = docked || !msg;
  }
}

// startSettings loads url and wires Save and Undo to it.
async function startSettings(url) {
  $('undo').addEventListener('click', () => { draft = clone(D.values); onReset(); showErr(); repaint(); });
  $('saveBtn').addEventListener('click', async () => {
    const bad = beforeSave();
    if (bad) { showErr(new Error(bad)); return; }
    // Edits made while the save is on its way are kept on top of what
    // comes back.
    let sent;
    saving = true;
    paintSave();
    try {
      // PUT replaces every value, so this waits for a Notifications card
      // save in flight and builds from the draft it updated. Only values
      // that differ from config.toml are saved.
      D = await saveSettings(() => {
        const values = {};
        for (const k of Object.keys(D.values)) if (!same(draft[k], D.defaults[k])) values[k] = draft[k];
        sent = clone(draft);
        return send('PUT', url, { values });
      });
      const later = Object.keys(draft).filter((k) => !same(draft[k], sent[k]));
      const keep = Object.fromEntries(later.map((k) => [k, draft[k]]));
      draft = Object.assign(clone(D.values), keep);
      onReset(true);
      showErr();
    } catch (e) {
      if (!(e && e.message === 'signed out')) {
        const msg = plainError(e).message.trim();
        const ended = /[.!?]$/.test(msg) ? msg : `${msg}.`;
        const uncertain = /Couldn't reach the server|Couldn't read the server's reply/i.test(msg);
        const prefix = uncertain ? "Couldn't confirm the save." : 'Not saved.';
        const tail = /\breload\b/i.test(msg) ? '' : ' Your changes are still here.';
        showErr(new Error(`${prefix} ${ended}${tail}`));
      }
    } finally {
      saving = false;
    }
    repaint();
  });
  addEventListener('beforeunload', (e) => { if (changedKeys().length || pending()) e.preventDefault(); });
  // The Notifications card saves its own keys. Take them in without losing
  // edits made elsewhere on the page. One that lands before the first load
  // is applied after it, since that load may have read the old values.
  let early = null;
  document.addEventListener('notify-saved', (e) => {
    if (!D) { early = { state: e.detail.state, keys: [...(early ? early.keys : []), ...e.detail.keys] }; return; }
    D = e.detail.state;
    for (const k of e.detail.keys) draft[k] = clone(D.values[k]);
    repaint();
  });
  try {
    const r = await fetch(url, { cache: 'no-store' });
    if (r.status === 401) { toLogin(); return false; }
    if (!r.ok) {
      const d = await r.json().catch(() => ({}));
      throw new Error((d && d.error) || httpError(r.status, "Couldn't load settings."));
    }
    D = await parseJSON(r, "Couldn't load settings.");
  } catch (e) {
    showErr(plainError(e, "Couldn't load settings."));
    return false;
  }
  if (early) {
    for (const k of early.keys) D.values[k] = clone(early.state.values[k]);
    early = null;
  }
  draft = clone(D.values);
  return true;
}

// bindToggles makes every .tg[data-key] a switch for its key.
function bindToggles(root = document) {
  for (const b of root.querySelectorAll('.tg[data-key]')) {
    b.setAttribute('role', 'switch');
    b.addEventListener('click', () => set(b.dataset.key, !draft[b.dataset.key]));
    paint(() => b.setAttribute('aria-checked', String(!!draft[b.dataset.key])));
  }
}

// opt builds one choice in a radio group.
function opt(icon, label, sub, onPick) {
  const b = el('button', 'opt');
  b.type = 'button';
  b.setAttribute('role', 'radio');
  if (icon) {
    const ic = el('span', 'ic');
    if (icon.startsWith('<svg')) ic.append(svgEl(icon)); else ic.textContent = icon;
    b.append(ic);
  }
  b.append(el('b', '', label));
  if (sub) b.append(el('span', '', sub));
  b.addEventListener('click', onPick);
  return b;
}

// stepper fills box with − value + for key. step and the limits are in the
// key's own unit; fmt shows a value.
function stepper(box, key, { step, min, max, fmt, toUnit = (v) => v, fromUnit = (v) => v, zero = false }) {
  const minus = el('button', '', '−');
  const plus = el('button', '', '+');
  const out = el('span');
  minus.type = plus.type = 'button';
  minus.setAttribute('aria-label', 'Less');
  plus.setAttribute('aria-label', 'More');
  const cur = () => toUnit(draft[key]);
  minus.addEventListener('click', () => {
    let v = cur() - step;
    if (v < min) v = zero ? 0 : min;
    set(key, fromUnit(v));
  });
  plus.addEventListener('click', () => set(key, fromUnit(Math.min(max, cur() <= 0 && zero ? min : cur() + step))));
  box.replaceChildren(minus, out, plus);
  return paint(() => {
    const v = cur();
    out.textContent = fmt(v);
    minus.disabled = zero ? v <= 0 : v <= min;
    plus.disabled = v >= max;
  });
}

// hoursStepper is a stepper for a duration key saved in seconds.
function hoursStepper(box) {
  stepper(box, box.dataset.key, { step: 1, min: 1, max: 168, toUnit: (s) => Math.round(s / 3600), fromUnit: (h) => h * 3600, fmt: (h) => `${h}h` });
}
