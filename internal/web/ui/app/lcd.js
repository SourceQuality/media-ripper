// The parts of the display that need drawing again and again: the bars, the
// snake, the dolphins and words that slide. The page says where they go and
// what they show with <canvas class="lcd" data-lcd="…">, twice as many pixels
// as it takes up. Whatever only turns or blinks is done in style.css.
import { W, H, glyph } from './display.js';

const LIT = '#6fe9d8', GLOW = '#b5f8ec', HOT = '#eafffb', OFF = '#0f2b2a', GLASS = '#041211';
export const calm = matchMedia('(prefers-reduced-motion: reduce)');
const clamp = (v, a = 0, b = 1) => Math.max(a, Math.min(b, v));
const any = n => Math.floor(Math.random() * n);

// ---- bars that dance to the read speed ----

const COLS = 26, ROWS = 14;
// The fastest this disc was read is the full height.
const bars = (c, el, st, time, dt) => {
  const t = time + st.nth * 37; // no two drives dance alike
  const speed = +el.dataset.speed || 0;
  st.top = Math.max(st.top || 1, speed);
  st.share = calm.matches ? speed / st.top : (st.share || 0) + (speed / st.top - (st.share || 0)) * Math.min(1, dt * 2);
  st.peaks ||= Array.from({ length: COLS }, () => ({ at: 0, hold: 0 }));
  const beat = Math.abs(Math.sin(t * 3.1)) ** 3;
  for (let i = 0; i < COLS; i++) {
    const dance = .72 + .3 * Math.sin(t * (4 + (i * 7 % 17) * .35) + i * 2.3) + .22 * Math.sin(t * (7 + (i * 5 % 23) * .3) + i * 3.8);
    const level = st.share * ((.88 - .5 * i / COLS + .16 * Math.sin(i * .9)) * dance + beat * .26 * (1 - i / COLS));
    const n = clamp(Math.round(level * ROWS), 1, ROWS), p = st.peaks[i];
    // A peak hangs for a moment, then falls.
    if (n >= p.at) { p.at = n; p.hold = .45; } else if ((p.hold -= dt) < 0) p.at = Math.max(n, p.at - 9 * dt);
    for (let r = 0; r < ROWS; r++) { c.fillStyle = r >= n ? OFF : r > 9 ? GLOW : LIT; c.fillRect(i * 22, (ROWS - 1 - r) * 20, 18, 14); }
    const top = Math.round(p.at);
    if (top > n) { c.fillStyle = HOT; c.fillRect(i * 22, (ROWS - top) * 20 + 3, 18, 8); }
  }
};

// ---- the snake that grows with the rip ----

const FW = 30, FH = 12, CELL = 24, CELLS = FW * FH;
const long = pct => 4 + Math.round(clamp(pct, 0, 100) * .6);
const around = c => [c % FW < FW - 1 ? c + 1 : -1, c % FW ? c - 1 : -1, c + FW < CELLS ? c + FW : -1, c - FW].filter(x => x >= 0);
// flood walks the free cells from one: the way to goal, or how many there are.
const flood = (from, shut, goal = -1) => {
  const way = new Map([[from, -1]]), todo = [from];
  for (let i = 0; i < todo.length; i++) {
    if (todo[i] === goal) { let c = goal; while (way.get(c) !== from) c = way.get(c); return { next: c, room: todo.length }; }
    for (const x of around(todo[i])) if (!shut.has(x) && !way.has(x)) { way.set(x, todo[i]); todo.push(x); }
  }
  return { next: -1, room: todo.length };
};
const spot = st => { let c; do c = any(CELLS); while (st.body.includes(c) || c === st.food); return c; };
// coil lays a snake of this length in rows, its head on the way out.
const coil = n => Array.from({ length: n }, (_, i) => { const y = Math.floor(i / 12), x = i % 12; return (y + 3) * FW + (y % 2 ? 13 - x : 2 + x); });
const crawl = (st, pct) => {
  const head = st.body.at(-1), hungry = st.eaten < pct, shut = new Set(st.body.slice(1));
  // Until the next percent is there it wanders, and goes around its food.
  const walls = hungry ? shut : new Set(shut).add(st.food), goal = hungry ? st.food : st.goal;
  let { next } = flood(head, walls, goal);
  const roomy = c => flood(c, walls).room;
  if (next < 0 || roomy(next) < Math.min(st.body.length, 40)) next = around(head).filter(c => !walls.has(c)).map(c => [c, roomy(c)]).sort((a, b) => b[1] - a[1])[0]?.[0] ?? -1;
  if (next < 0) { st.body = coil(long(pct)); st.food = spot(st); st.goal = spot(st); return; }
  st.body.push(next);
  if (next === st.food) { st.eaten = pct; st.food = spot(st); }
  if (next === goal || !any(60)) st.goal = spot(st);
  while (st.body.length > long(st.eaten)) st.body.shift();
};
const snake = (c, el, st, t) => {
  const pct = +el.dataset.pct || 0;
  if (!st.body || pct < st.eaten || calm.matches) { st.eaten = pct; st.body = coil(long(pct)); st.food = -1; st.food = spot(st); st.goal = spot(st); st.moved = t; }
  if (t - st.moved >= .12) { st.moved = t; crawl(st, pct); }
  const at = i => [i % FW * CELL + 8, Math.floor(i / FW) * CELL + 8];
  c.strokeStyle = '#1f4643'; c.lineWidth = 4; c.strokeRect(2, 2, FW * CELL + 8, FH * CELL + 8);
  c.fillStyle = '#081d1c'; for (let i = 0; i < CELLS; i++) c.fillRect(...at(i), 20, 20);
  c.fillStyle = LIT;
  st.body.forEach((b, i) => {
    const [x, y] = at(b), [u, v] = at(st.body[i + 1] ?? b);
    c.fillRect(Math.min(x, u), Math.min(y, v), Math.abs(x - u) + 20, Math.abs(y - v) + 20);
  });
  const [hx, hy] = at(st.body.at(-1)), [fx, fy] = at(st.food);
  c.fillStyle = HOT; c.fillRect(hx, hy, 20, 20); c.fillStyle = GLASS; c.fillRect(hx + 7, hy + 7, 6, 6);
  if (Math.floor(t * 4) % 4 < 3) { c.fillStyle = '#fff'; c.beginPath(); c.moveTo(fx + 10, fy); c.lineTo(fx + 20, fy + 10); c.lineTo(fx + 10, fy + 20); c.lineTo(fx, fy + 10); c.fill(); }
};

// ---- the dolphins of an empty drive ----

const DW = 159, DH = 41, SEA = 32, DOT = 8;
// A dolphin from the side, nose to the right, about 100 long; y points up.
const BACK = [[50, -2], [44, 1.5], [39, 3], [37, 7], [31, 11.5], [22, 14.5], [12, 16], [4, 16], [-1, 20], [-7, 24], [-13, 25.5], [-11, 20.5], [-10, 14.5], [-18, 11.5], [-29, 6.5], [-38, 3]];
const FLUKE = [[-43, 5], [-49, 12], [-56, 15], [-54, 6], [-51, 1], [-55, -4], [-58, -11], [-50, -8], [-43, -2]];
const BELLY = [[-38, -1.5], [-28, -4], [-16, -7.5], [-4, -10], [6, -10.5], [2, -18], [-5, -24], [4, -23], [12, -17], [17, -10], [26, -8], [34, -5.5], [39, -4], [50, -4.5]];
const DOLPHIN = [...BACK, ...FLUKE, ...BELLY], PALE = [[38, -1.5], [28, -2], [16, -3], [0, -4.5], [-16, -4], [-28, -2.5], [-28, -4], [-16, -7.5], [-4, -10], [6, -10.5], [17, -10], [26, -8], [34, -5.5]];
// How late, how big, how high and from where each one leaps.
const PACK = [[0, .44, 22, -6], [1.2, .4, 20, -40], [2.05, .29, 15, -76]], ROUND = 17, AIR = 1.7, HOP = 2.3;
// bend curls a dolphin along its leap; the tail beats a little more.
const bend = (pts, size, a, curl, beat, cx, cy) => pts.map(([x, y]) => {
  const k = curl + (x < 0 ? beat * x / -50 : 0), q = x * k, flat = Math.abs(k) < 1e-4;
  const bx = flat ? x : (1 / k - y) * Math.sin(q), by = flat ? y : 1 / k - (1 / k - y) * Math.cos(q);
  return [cx + size * (bx * Math.cos(a) - by * Math.sin(a)), cy - size * (bx * Math.sin(a) + by * Math.cos(a))];
});
const fill = (grid, pts, v) => {
  for (let y = 0; y < DH; y++) {
    const q = y + .5, xs = pts.flatMap(([x1, y1], i) => { const [x2, y2] = pts[(i + 1) % pts.length]; return y1 <= q !== y2 <= q ? [x1 + (q - y1) / (y2 - y1) * (x2 - x1)] : []; }).sort((a, b) => a - b);
    for (let i = 0; i + 1 < xs.length; i += 2) for (let x = Math.max(0, Math.round(xs[i])); x < Math.min(DW, Math.round(xs[i + 1])); x++) grid[y * DW + x] = v;
  }
};
const dolphins = (c, el, st, time) => {
  const t = (time + st.nth * 6) % ROUND, grid = new Uint8Array(DW * DH), dot = (x, y, v) => { if (x >= 0 && x < DW && y >= 0 && y < DH) grid[y * DW + x] = v; };
  for (const [late, size, high, from] of PACK) for (let hop = 0; hop < 4; hop++) {
    const u = (t - late - hop * HOP) / AIR;
    if (u < -.25 || u > 1.3) continue;
    // Up out of the sea and down again; the nose follows the way it goes.
    const span = 62, x = from + hop * 66 + u * span, y = SEA + 4 - 4 * u * (1 - u) * (high + 1), a = Math.atan2(4 * (1 - 2 * u) * high, span);
    const body = pts => bend(pts, size, a, -.016, .012 * Math.sin(time * 13 + late), x, y);
    fill(grid, body(DOLPHIN), 2); fill(grid, body(PALE), 3);
    const [eye] = body([[33, 4]]);
    dot(Math.round(eye[0] - .5), Math.round(eye[1] - .5), 0);
    // Drops where it comes out and where it goes in.
    for (const at of [.1, .93]) {
      const s = (u - at) * AIR;
      if (s > 0 && s < .6) for (let i = 0; i < 9; i++) { const y = Math.round(SEA - (26 + i * 7 % 5 * 6) * s + 70 * s * s); if (y < SEA) dot(Math.round(x + (at - u) * span + (i - 4) * 5.5 * s), y, 3); }
    }
  }
  for (let x = 0; x < DW; x++) {
    const top = SEA + Math.round(1.1 * Math.sin(x / 7 + time * 2.6) + .8 * Math.sin(x / 3.1 - time * 1.7));
    for (let y = top; y < DH; y++) grid[y * DW + x] = y === top ? 2 : (y - top) % 3 === 0 && (x + y * 5 + Math.floor(time * 3)) % 11 < 6 ? 1 : 0;
  }
  const shade = ['#0a201f', '#2f7f76', LIT, '#d6fff7'];
  c.fillStyle = shade[0]; c.fillRect(0, 0, DW * DOT, DH * DOT);
  for (let y = 0; y < DH; y++) for (let x = 0, n; x < DW; x += n) {
    const v = grid[y * DW + x];
    for (n = 1; x + n < DW && grid[y * DW + x + n] === v;) n++;
    if (v) { c.fillStyle = shade[v]; c.fillRect(x * DOT, y * DOT, n * DOT, DOT); }
  }
  c.fillStyle = GLASS;
  for (let x = 1; x <= DW; x++) c.fillRect(x * DOT - 2, 0, 2, DH * DOT);
  for (let y = 1; y <= DH; y++) c.fillRect(0, y * DOT - 2, DW * DOT, 2);
};

// ---- words that slide over a row of places ----

const PLACE = W + 5.2, SIZE = 3.2, paths = {};
const path = (ch, part) => paths[part + ch] ??= new Path2D(glyph(ch)[part]);
// roll shows a text that is longer than its row, over and over. With
// data-once it slides in, from data-after seconds on, and stays; with
// data-test every segment lights up before that.
const roll = (c, el, st, t) => {
  const text = el.dataset.text, once = 'once' in el.dataset, room = el.clientWidth * 2 / PLACE;
  // A word that stays has to fit.
  const size = once ? Math.min(SIZE, room / text.length) : SIZE, n = Math.max(4, Math.floor(room / size + .1));
  const whole = once ? ' '.repeat(n) + text : text + '    ', late = t - (once ? +el.dataset.after || 0 : 1.6);
  const at = once ? clamp(Math.floor(late * 14), 0, n) : text.length > n ? Math.max(0, Math.floor(late * 6.5)) % whole.length : 0;
  const shown = (once ? whole : whole + whole).slice(at, at + n).padEnd(n);
  c.setTransform(size, 0, -.105 * size, size, 4 * size, (el.height - H * size) / 2);
  for (const ch of shown) {
    c.fillStyle = 'test' in el.dataset && t > .2 && t < 1.3 ? GLOW : OFF; c.fill(path('*', 'on'));
    c.fillStyle = HOT; c.fill(path(ch, 'on'));
    c.translate(PLACE, 0);
  }
  c.resetTransform();
};

// ---- drawing them ----

const kinds = { bars, snake, dolphins, roll }, states = new WeakMap(), all = document.getElementsByClassName('lcd');
let going = false, before = 0;
const step = now => {
  const dt = Math.min(.25, (now - before) / 1000);
  before = now;
  for (const el of all) {
    const about = `${el.dataset.lcd} ${el.dataset.id || el.dataset.text || ''}`, seen = JSON.stringify(el.dataset) + el.clientWidth;
    let st = states.get(el);
    if (st?.about !== about) states.set(el, st = { about, from: now, nth: [...all].filter(x => x.dataset.lcd === el.dataset.lcd).indexOf(el) });
    // For those who want no motion: one picture, and a new one when it says something new.
    if (calm.matches && st.seen === seen) continue;
    st.seen = seen;
    const c = el.getContext('2d');
    c.clearRect(0, 0, el.width, el.height);
    kinds[el.dataset.lcd]?.(c, el, st, calm.matches ? 3.1 : (now - st.from) / 1000, dt);
  }
  going = all.length > 0;
  if (going) setTimeout(() => requestAnimationFrame(step), 60);
};
// start draws what is on the page, until nothing there needs it.
export const start = () => { if (!going && all.length) { going = true; before = performance.now(); requestAnimationFrame(step); } };

// ---- the logo on the television ----

// style.css moves it: across and down at paces that meet in a corner about
// once a minute. Here it gets another color at every edge, and a corner counts.
const COLORS = [LIT, '#ffa62b', '#f5eff0', '#ff8d80', '#b9a5ff', '#84dcb8'];
let color = 0, last = {}, hits = 0;
try { hits = +localStorage.getItem('mr-corners') || 0; } catch { /* private window */ }
export const corners = () => hits;
document.addEventListener('animationiteration', e => {
  if (!['across', 'down'].includes(e.animationName)) return;
  const el = e.target.closest('.saver'), corner = last.name !== e.animationName && Math.abs(last.at - e.elapsedTime) < .02;
  last = { name: e.animationName, at: e.elapsedTime };
  if (!corner) { el.style.setProperty('--ink-now', COLORS[color = (color + 1) % COLORS.length]); return; }
  try { hits = Math.max(hits, +localStorage.getItem('mr-corners') || 0); } catch { /* private window */ } // another tab counts too
  hits++;
  try { localStorage.setItem('mr-corners', hits); } catch { /* private window */ }
  el.classList.add('corner');
  setTimeout(() => el.classList.remove('corner'), 900);
  const say = document.getElementById('corners');
  if (say) say.textContent = hits;
});
