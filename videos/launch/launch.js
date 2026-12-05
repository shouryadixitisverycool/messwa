'use strict';
// The launch video: three slices of the two slowed videos, cut together.
//   A. a/ chaos: selling by hand, buried posts, "Or let messwa sell it".
//   B. b/ setup: "SET IT UP ONCE." and the four steps, "THEN FORGET IT."
//   C. a/ calm: one sale runs itself while you're in class, then a/'s
//      end card.
// Each slice plays a stretch of its scene's slowed timeline (the KNOTS
// below match the standalone videos/1 and videos/3, so audio slices line
// up).

const KNOTS_A = [[0, 0], [2.3, 3.45], [4.55, 7.05], [5.2, 8.35], [6.85, 10.85], [8.45, 14.85], [10.3, 19.0], [12.0, 22.4], [15, 26]];
const KNOTS_B = [[0, 0], [1.38, 2.6], [5.42, 11.5], [6.85, 13.8], [11.9, 24.9], [15, 28.5]];
const FADE_OUT = 0.25, FADE_IN = 0.3;

// at: start in the launch video; from: where in the scene's slowed timeline
// it starts. Each slice runs until the next one starts.
const SLICES = [
  { f: 'a', knots: KNOTS_A, at: 0, from: 0 },
  { f: 'b', knots: KNOTS_B, at: 8.25, from: 0 },
  { f: 'a', knots: KNOTS_A, at: 22.05, from: 8.75, hideCap: 2 },
];
const DURATION = 39.3;

const frames = { a: document.getElementById('a'), b: document.getElementById('b') };
const clamp = (x) => Math.min(1, Math.max(0, x));
function warp(knots, T) {
  for (let i = 1; i < knots.length; i++) {
    const [s0, v0] = knots[i - 1], [s1, v1] = knots[i];
    if (T <= v1 || i === knots.length - 1) return s0 + (s1 - s0) * clamp((T - v0) / (v1 - v0));
  }
  return 0;
}

// One slice at a time. Cuts dip briefly through the dark background.
window.renderAt = function renderAt(T) {
  let cur = 0;
  for (let i = 0; i < SLICES.length; i++) if (T >= SLICES[i].at) cur = i;
  const s = SLICES[cur];
  const end = cur + 1 < SLICES.length ? SLICES[cur + 1].at : Infinity;
  const fin = cur === 0 ? 1 : clamp((T - s.at) / FADE_IN);
  const fout = clamp((end - T) / FADE_OUT);

  for (const f of ['a', 'b']) frames[f].style.visibility = f === s.f ? 'visible' : 'hidden';
  const el = frames[s.f];
  el.style.opacity = String(Math.min(fin, fout));
  const w = el.contentWindow;
  w.draw(warp(s.knots, s.from + (T - s.at)));
  if (s.hideCap != null) {
    const cap = w.document.querySelectorAll('#caps .cap')[s.hideCap];
    if (cap) cap.style.display = 'none';
  }
};

// Ready once both scenes have loaded their fonts.
function sceneReady(el) {
  return new Promise((res) => {
    const poll = () => (el.contentWindow && el.contentWindow.__ready ? res() : setTimeout(poll, 20));
    poll();
  });
}
Promise.all([sceneReady(frames.a), sceneReady(frames.b)]).then(() => {
  window.renderAt(0);
  window.__ready = true;
});
