// Pixel art, diet marks and mess identities, copied from messwa's
// internal/dashboard/static/common.js.
function pix(rows, pal) {
  const H = rows.length, W = rows[0].length;
  let r = '';
  rows.forEach((row, y) => {
    for (let x = 0; x < W;) {
      const c = row[x];
      if (c === '.') { x++; continue; }
      let n = 1;
      while (x + n < W && row[x + n] === c) n++;
      r += `<rect x="${x}" y="${y}" width="${n}" height="1" fill="${pal[c]}"/>`;
      x += n;
    }
  });
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" shape-rendering="crispEdges" aria-hidden="true">${r}</svg>`;
}

const ART = {
  kadamba: [[
    '...o..o.o...',
    '.o.oooooo.o.',
    '..owwoooooo.',
    '.owwoooooooo',
    'oowoooooooO.',
    '.oooooooOOOo',
    'oooooooOOOO.',
    '.ooooOOOOOd.',
    '..oOOOOOdd..',
    '.o..dddd..o.',
    '.....gG.....',
    '....gGG.....',
  ], { o: '#f7c548', O: '#d99a1e', w: '#fff0b3', d: '#a8721a', g: '#5aa85d', G: '#2f6b34' }],
  palash: [[
    '.......r....',
    '......rr....',
    '.....rrr..r.',
    '....rryr.rr.',
    '...rryyrrrr.',
    '..rryyyyrr..',
    '..ryylyyrR..',
    '..ryyyyrrR..',
    '..rryyrrRR..',
    '...rrrrRR...',
    '....RRkk....',
    '.....kk.....',
  ], { r: '#ff5a36', R: '#c63a1f', y: '#ffb04a', l: '#ffe2a8', k: '#6b3a2a' }],
  yuktahar: [[
    '...SSSSSS...',
    '..SssssssS..',
    '.SsyysgggsS.',
    'SsyyysggggsS',
    'SsyyysggggsS',
    'SssysssggssS',
    'SsbbswwwsrsS',
    'SbbbwwwwsrrS',
    'SsbbwwwwsrsS',
    '.SsswwwsssS.',
    '..SssssssS..',
    '...SSSSSS...',
  ], { S: '#7f8b9b', s: '#cdd5df', y: '#f2c14e', g: '#5bb55b', w: '#f6f3ea', b: '#c88d4e', r: '#e2553f' }],
  bakul: [[
    '.....ll.....',
    '.....lL.....',
    '..l..lL..l..',
    '...lLLLLl...',
    '....LccL....',
    'llLLLccLLLll',
    '..DLLccLLD..',
    '...lLLLLl...',
    '..l..LD..l..',
    '.....LD.....',
    '.....D......',
    '............',
  ], { l: '#efe6ff', L: '#b89cff', D: '#8466e0', c: '#f7c548' }],
  all: [[
    '............',
    '.kkkk..yyyy.',
    '.kkkk..yyyy.',
    '.kkkk..yyyy.',
    '.kkkk..yyyy.',
    '............',
    '............',
    '.pppp..bbbb.',
    '.pppp..bbbb.',
    '.pppp..bbbb.',
    '.pppp..bbbb.',
    '............',
  ], { k: '#f7c548', y: '#36c9b0', p: '#ff5a36', b: '#b89cff' }],

  breakfast: [[
    'y..y..y',
    '.y.y.y.',
    '..yyy..',
    '.yyyyy.',
    'yyyyyyy',
    'hhhhhhh',
    '.......',
  ], { y: '#ffc94a', h: '#7f93b3' }],
  lunch: [[
    'y..y..y',
    '.yyyyy.',
    '.yyyyy.',
    'yyyyyyy',
    '.yyyyy.',
    '.yyyyy.',
    'y..y..y',
  ], { y: '#ffd84a' }],
  snacks: [[
    '...a...',
    '..aaa..',
    '..aaa..',
    '.aaaAa.',
    '.aaAaa.',
    'aaaaaAa',
    'AAAAAAA',
  ], { a: '#e8a447', A: '#a8681f' }],
  dinner: [[
    '..mmmm.',
    '.mmm...',
    'mmm....',
    'mmm....',
    'mmm....',
    '.mmm...',
    '..mmmm.',
  ], { m: '#dfe4f2' }],

  clock: [[
    '...RRRRRR...',
    '..RffffffR..',
    '.RffffhfffR.',
    'RfffffhffffR',
    'RfffffhffffR',
    'RfffffhhhffR',
    'RffffffffffR',
    'RffffffffffR',
    '.RffffffffR.',
    '..RffffffR..',
    '...RRRRRR...',
    '............',
  ], { R: '#e8c25a', f: '#f3efe2', h: '#2b2f3a' }],
  coin: [[
    '....GGGG....',
    '..GGggggGG..',
    '.GgwwgggggG.',
    '.GwgddddggG.',
    'GgwdggggdggG',
    'GggdggggdggG',
    'GggdggggdggG',
    'GggdggggdggG',
    '.GggddddggG.',
    '.GgggggggGG.',
    '..GGggggGG..',
    '....GGGG....',
  ], { G: '#c98a12', g: '#ffc53d', w: '#fff2b8', d: '#d99a1e' }],
  ingot: [[
    '............',
    '............',
    '...GGGGGGGG.',
    '..GwwwggggGG',
    '.GwggggggGdG',
    'GGGGGGGGGddG',
    'GwwwgggggGdG',
    'GwgggggggGd.',
    'GggggggggG..',
    'GGGGGGGGGG..',
    '............',
    '............',
  ], { G: '#c98a12', g: '#ffc53d', w: '#fff2b8', d: '#9a6a0e' }],
  paper: [[
    '............',
    '..PPPPPPPP..',
    '..PppppppP..',
    '..PpkkkkpP..',
    '..PppppppP..',
    '..PpkkkkpP..',
    '..PppppppP..',
    '..PpkkkppP..',
    '..PppppppP..',
    '..PPPPPPPP..',
    '............',
    '............',
  ], { P: '#b9a77a', p: '#efe3c2', k: '#6b5a33' }],
  check: [[
    '............',
    '..........cc',
    '.........cc.',
    '........cc..',
    '.......cc...',
    'cc....cc....',
    '.cc..cc.....',
    '..cccc......',
    '...cc.......',
    '............',
    '............',
    '............',
  ], { c: '#5be37a' }],
  // Two sheets, the front one over the back. It takes the button's colour.
  copy: [[
    '............',
    '.cccccc.....',
    '.c....c.....',
    '.c..cccccc..',
    '.c..c....c..',
    '.c..c....c..',
    '.cccc....c..',
    '....c....c..',
    '....c....c..',
    '....cccccc..',
    '............',
    '............',
  ], { c: 'currentColor' }],
  chart: [[
    '............',
    '..........bb',
    '..........bb',
    '....yy....bb',
    '....yy....bb',
    '....yy....bb',
    '.kk.yy....bb',
    '.kk.yy....bb',
    '.kk.yy.pp.bb',
    '.kk.yy.pp.bb',
    '.kk.yy.pp.bb',
    '.kk.yy.pp.bb',
  ], { k: '#f7c548', y: '#36c9b0', p: '#ff5a36', b: '#b89cff' }],
  next: [[
    '............',
    '.....a......',
    '.....aa.....',
    '.....aaa....',
    'aaaaaaaaa...',
    'aaaaaaaaaa..',
    'aaaaaaaaa...',
    '.....aaa....',
    '.....aa.....',
    '.....a......',
    '............',
    '............',
  ], { a: '#dfe4f2' }],
};
ART.prev = [ART.next[0].map((r) => [...r].reverse().join('')), ART.next[1]];
// A boiled egg, for meal extras (Kadamba's dinner eggs) sold apart from the meal.
ART.egg = [[
  '...oo...',
  '..owwo..',
  '.owwwwo.',
  '.owhwwo.',
  'owhwwwso',
  'owwwwwso',
  'owwwwsso',
  '.owwsso.',
  '..oooo..',
], { o: '#8a6d3b', w: '#fff3d6', h: '#ffffff', s: '#e3c48c' }];
const icon = (name) => pix(ART[name][0], ART[name][1]);
// extraIcon is the mark for a registered extra. Eggs are the only extra the
// mess sells today, so every extra gets the egg.
const extraIcon = () => icon('egg');
// extraWord names count of an extra: "1 egg", "3 eggs", or "2× Omelette Full"
// for multi-word items so they don't get an awkward trailing "s".
const extraWord = (name, n) => {
  const raw = (name || 'extra').trim();
  if (raw.includes(' ')) return n === 1 ? `1 ${raw}` : `${n}× ${raw}`;
  const w = raw.toLowerCase();
  return `${n} ${n === 1 || /s$/.test(w) ? w : w + 's'}`;
};

function mealsAllIcon(meals = MEALS) {
  const sub = meals.map((m, i) => {
    const s = icon(m).replace('<svg ', `<svg x="${(i % 2) * 8}" y="${Math.floor(i / 2) * 8}" width="7" height="7" `);
    return s;
  }).join('');
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 15 15" aria-hidden="true">${sub}</svg>`;
}

// face draws a buyer as an 8x8 pixel head. The same buyer always gets the
// same face, so a regular is recognisable in the ledger before hovering.
function face(key) {
  let h = 2166136261;
  for (const ch of key) h = Math.imul(h ^ ch.charCodeAt(0), 16777619) >>> 0;
  const rnd = () => { h = Math.imul(h ^ (h >>> 15), 2246822507) >>> 0; h = Math.imul(h ^ (h >>> 13), 3266489909) >>> 0; return ((h ^= h >>> 16) >>> 0) / 4294967296; };
  const pick = (xs) => xs[Math.floor(rnd() * xs.length)];
  const pal = {
    s: pick(['#c68642', '#8d5524', '#e0ac69', '#a5673f', '#f1c27d']),
    h: pick(['#2b1a10', '#141414', '#5a3a1a', '#7a4b2a', '#3b2a20', '#6b6b78']),
    e: pick(['#3a2a1a', '#24486b', '#2f5a2f']),
    w: '#f4f4f4', m: '#6b3a2a', n: '#00000033',
  };
  const style = Math.floor(rnd() * 3);
  const rows = [];
  for (let y = 0; y < 8; y++) {
    let row = '';
    for (let x = 0; x < 8; x++) {
      let c = 's';
      if (y === 0) c = 'h';
      else if (y === 1) c = style === 0 || (style === 1 && x < 5) || (style === 2 && (x < 2 || x > 5)) ? 'h' : 's';
      else if (y === 2) c = x === 0 || x === 7 || (style === 1 && x < 2) ? 'h' : 's';
      if (y === 4 && (x === 1 || x === 5)) c = 'w';
      if (y === 4 && (x === 2 || x === 6)) c = 'e';
      if (y === 5 && (x === 3 || x === 4)) c = 'n';
      if (y === 6 && x >= 2 && x <= 5) c = 'm';
      row += c;
    }
    rows.push(row);
  }
  return pix(rows, pal);
}

// Indian food marks: green dot for veg, brown triangle for non-veg.
function dietMark(d) {
  const col = { veg: '#34c463', nonveg: '#c9513a', egg: '#f2b51b' }[d];
  if (!col) return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12" aria-hidden="true"><rect x="1" y="1" width="10" height="10" rx="1.5" fill="none" stroke="#4a5266" stroke-width="1.3" stroke-dasharray="2 1.6"/></svg>';
  const inner = d === 'nonveg'
    ? `<polygon points="6,3 9.2,8.6 2.8,8.6" fill="${col}"/>`
    : `<circle cx="6" cy="6" r="2.7" fill="${col}"/>`;
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12" aria-hidden="true"><rect x="1" y="1" width="10" height="10" rx="1.5" fill="none" stroke="${col}" stroke-width="1.4"/>${inner}</svg>`;
}

// ---------- mess identities ----------

const MESS = {
  kadamba: { color: '#f7c548', blurb: 'Golden kadamba blossoms' },
  yuktahar: { color: '#36c9b0', blurb: 'The balanced thali' },
  palash: { color: '#ff6a45', blurb: 'Flame of the forest' },
  bakul: { color: '#b89cff', blurb: 'Star-shaped bakul flowers' },
  all: { color: '#e8ecf3', blurb: 'Every mess at once' },
};
const messColor = (m) => (MESS[m] || {}).color || '#9aa3b5';
const messIcon = (m) => (ART[m] ? icon(m) : pix(['xxxx', 'xxxx', 'xxxx', 'xxxx'], { x: messColor(m) }));
const MEALS = ['breakfast', 'lunch', 'snacks', 'dinner'];
