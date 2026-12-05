'use strict';
// Timing and drawing helpers for the launch videos. Everything here is a
// pure function of t: renderAt sets every animated property on every call.

const clamp = (x, a = 0, b = 1) => Math.min(b, Math.max(a, x));
const lerp = (a, b, k) => a + (b - a) * k;
// prog: 0 before a, 1 after b, linear in between.
const prog = (t, a, b) => clamp((t - a) / (b - a));
const E = {
  lin: (k) => k,
  outCubic: (k) => 1 - Math.pow(1 - k, 3),
  outQuart: (k) => 1 - Math.pow(1 - k, 4),
  outExpo: (k) => (k >= 1 ? 1 : 1 - Math.pow(2, -10 * k)),
  inCubic: (k) => k * k * k,
  inQuart: (k) => k * k * k * k,
  inOutCubic: (k) => (k < .5 ? 4 * k * k * k : 1 - Math.pow(-2 * k + 2, 3) / 2),
  inOutQuint: (k) => (k < .5 ? 16 * k ** 5 : 1 - Math.pow(-2 * k + 2, 5) / 2),
  outBack: (k, s = 1.70158) => 1 + (s + 1) * Math.pow(k - 1, 3) + s * Math.pow(k - 1, 2),
  // A damped spring that settles at 1; overshoot ~ 1 + bounce.
  spring: (k, bounce = .35) => (k >= 1 ? 1 : 1 - Math.exp(-6 * k) * Math.cos(k * Math.PI * (2 + 6 * bounce))),
};
const ease = (t, a, b, fn = E.outCubic) => fn(prog(t, a, b));
// Window: rises over [a, a+r], holds, falls over [b-f, b].
const win = (t, a, b, r = .3, f = .3, fin = E.outCubic, fout = E.inCubic) =>
  Math.min(fin(prog(t, a, a + r)), 1 - fout(prog(t, b - f, b)));

// Deterministic hash noise, seeded by integers.
function hash(n) {
  let x = Math.imul(n ^ 0x9e3779b9, 0x85ebca6b);
  x = Math.imul(x ^ (x >>> 13), 0xc2b2ae35);
  return ((x ^ (x >>> 16)) >>> 0) / 4294967296;
}

function h(tag, cls, parent, html) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (html != null) e.innerHTML = html;
  if (parent) parent.appendChild(e);
  return e;
}
function st(e, o) {
  const s = e.style;
  for (const k in o) {
    const v = o[k];
    if (k === 'tr') s.transform = v;
    else if (k === 'op') s.opacity = v;
    else if (k.startsWith('--')) s.setProperty(k, v);
    else s[k] = v;
  }
}
const vis = (e, on) => { e.style.display = on ? '' : 'none'; };

// A messwa listing slot, built the way app.js's slotNode builds one.
function slotEl(l, parent) {
  const b = h('div', 'slot item', parent);
  b.style.setProperty('--accent', messColor(l.mess));
  const p = h('span', 'price' + (l.price === 0 ? ' free' : ''), b);
  if (l.price === 0) p.textContent = 'FREE';
  else p.innerHTML = `<span class="r">₹</span>${l.price}`;
  h('span', 'diet', b, dietMark(l.diet));
  h('span', 'mealg', b, icon(l.meal));
  h('span', 'messg', b, messIcon(l.mess));
  if (l.qty > 1) h('span', 'qty', b, 'x' + l.qty);
  if (l.sold) { b.classList.add('sold'); h('span', 'stamp', b, 'SOLD'); }
  return b;
}

// The coin from favicon.svg, as markup.
const COIN_SVG = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12" shape-rendering="crispEdges"><path fill="#c98a12" d="M4 0h4v1h2v1h1v2h1v4h-1v2h-1v1H8v1H4v-1H2v-1H1V8H0V4h1V2h1V1h2z"/><path fill="#ffc53d" d="M4 1h4v1h2v2h1v4h-1v2H8v1H4v-1H2V8H1V4h1V2h2z"/><path fill="#fff2b8" d="M3 2h2v1H3v2H2V3h1z"/><path fill="#c98a12" d="M4 3h4v1H4zM3 4h1v4H3zm5 0h1v4H8zM4 8h4v1H4z"/></svg>';

// The WhatsApp ✅ reaction, drawn so it doesn't depend on an emoji font.
const TICK_SVG = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="1.5" y="1.5" width="21" height="21" rx="5" fill="#3fb950"/><path d="M6.5 12.5l3.6 3.6 7.6-8.2" fill="none" stroke="#fff" stroke-width="2.8" stroke-linecap="round" stroke-linejoin="round"/></svg>';

// Waits for fonts and images, then sets __ready.
// beforeReady runs once fonts are in, so layout measured there is final.
async function kitReady(extraFonts = [], beforeReady = null) {
  const faces = ['400 20px Inter', '500 20px Inter', '600 20px Inter', '700 20px Inter', '800 20px Inter', '900 20px Inter',
    '400 20px Pixel', '700 20px Pixel', ...extraFonts];
  await Promise.all(faces.map((f) => document.fonts.load(f, 'Aa₹0')));
  await document.fonts.ready;
  await Promise.all([...document.images].map((i) => (i.complete ? null : i.decode().catch(() => null))));
  if (beforeReady) beforeReady();
  window.__ready = true;
}

// Chromium can keep tiles from the last paint when a transform changes by
// a hair, so a frame could depend on the one before it. Re-inserting the
// body's children rebuilds their layout objects and repaints everything.
function freshPaint() {
  const kids = [...document.body.children].filter((e) => e.tagName !== 'SCRIPT');
  for (const k of kids) k.remove();
  for (const k of kids) document.body.insertBefore(k, document.body.querySelector('script'));
}

// Slows the story down unevenly. KNOTS are [story second, video second]
// pairs; between them time runs linearly, so busy moments can get more room
// than transitions. Returns the story time to draw for video time T.
function warp(knots, T) {
  for (let i = 1; i < knots.length; i++) {
    const [s0, v0] = knots[i - 1], [s1, v1] = knots[i];
    if (T <= v1 || i === knots.length - 1) return s0 + (s1 - s0) * clamp((T - v0) / (v1 - v0));
  }
  return 0;
}
