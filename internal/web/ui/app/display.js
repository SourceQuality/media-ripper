// The front of a player: its fluorescent display, with the turning disc and
// the segment letters of a 90s DVD player, and the tray. Everything here is
// drawn; what it says is also there as text for a screen reader.
import { esc } from './lib.js';

// ---- segment letters ----

// A digit has seven bars; a letter has fourteen.
const W = 12, H = 21, BARS = {
  a: [0, 0, W, 0], b: [W, 0, W, H / 2], c: [W, H / 2, W, H], d: [0, H, W, H], e: [0, H / 2, 0, H], f: [0, 0, 0, H / 2],
  g: [0, H / 2, W / 2, H / 2], n: [W / 2, H / 2, W, H / 2], G: [0, H / 2, W, H / 2], i: [W / 2, 1.2, W / 2, H / 2], l: [W / 2, H / 2, W / 2, H - 1.2],
  h: [1.7, 2.2, W / 2 - .9, H / 2 - 1.2], j: [W - 1.7, 2.2, W / 2 + .9, H / 2 - 1.2], k: [1.7, H - 2.2, W / 2 - .9, H / 2 + 1.2], m: [W - 1.7, H - 2.2, W / 2 + .9, H / 2 + 1.2],
};
const LETTERS = { A: 'abcefgn', B: 'abcdiln', C: 'adef', D: 'abcdil', E: 'adefgn', F: 'aefgn', G: 'acdefn', H: 'bcefgn', I: 'adil', J: 'bcde', K: 'efgjm', L: 'def', M: 'bcefhj', N: 'bcefhm', O: 'abcdef', P: 'abefgn', Q: 'abcdefm', R: 'abefgnm', S: 'acdfgn', T: 'ail', U: 'bcdef', V: 'efkj', W: 'bcefkm', X: 'hjkm', Y: 'hjl', Z: 'adjk' };
const DIGITS = { 0: 'abcdef', 1: 'bc', 2: 'abdeG', 3: 'abcdG', 4: 'bcfG', 5: 'acdfG', 6: 'acdefG', 7: 'abc', 8: 'abcdefG', 9: 'abcdfG' };
const barPath = ([x1, y1, x2, y2], t) => {
  const len = Math.hypot(x2 - x1, y2 - y1), ux = (x2 - x1) / len, uy = (y2 - y1) / len, g = .45, o = g + t / 2;
  return 'M' + [[g, 0], [o, 1], [len - o, 1], [len - g, 0], [len - o, -1], [o, -1]].map(([d, s]) => `${(x1 + ux * d - uy * s * t / 2).toFixed(1)} ${(y1 + uy * d + ux * s * t / 2).toFixed(1)}`).join('L') + 'Z';
};
const drawn = {};
const glyph = ch => drawn[ch] ??= (() => {
  const digit = ch in DIGITS, lit = digit ? DIGITS[ch] : LETTERS[ch] || '', t = digit ? 2.5 : 2.7;
  const path = list => list.map(k => barPath(BARS[k], t)).join('');
  return { on: path([...lit]), off: path([...(digit ? 'abcdefG' : 'abcdefgnhijklm')].filter(k => !lit.includes(k))) };
})();

// seg draws a word in segments. It is only a picture: say it in text too.
export const seg = (text, cls = '') => {
  let x = 3, on = '', off = '';
  for (const ch of text.toUpperCase()) {
    if (ch === ' ') { x += 10; continue; }
    const at = `transform="translate(${x.toFixed(1)} 0)"`;
    if (ch === ':') { on += `<path ${at} d="M-.6 5.5h2.8v2.8h-2.8zM-.9 13.5h2.8v2.8h-2.8z"/>`; x += 5.6; continue; }
    if (ch === '%') { on += `<path ${at} d="M0 1h4v4h-4zM7 16h4v4h-4zM9 1h2.4L2.4 20H0z"/>`; x += 15; continue; }
    const g = glyph(ch);
    on += `<path ${at} d="${g.on}"/>`; off += `<path ${at} d="${g.off}"/>`;
    x += W + 5.2;
  }
  return `<svg class="seg ${cls}" aria-hidden="true" viewBox="-1 -2 ${(x + 3).toFixed(1)} 25"><g transform="skewX(-6) translate(2 0)"><g class="off">${off}</g><g class="on">${on}</g></g></svg>`;
};

// ---- the turning disc ----

const arc = (r, at, n, of, cls = 'on', op = 1) => `<circle class="${cls}" cx="60" cy="60" r="${r}" pathLength="${of}" stroke-dasharray="${n} ${of - n}" transform="rotate(${-90 + 360 * at / of} 60 60)"${op < 1 ? ` opacity="${op}"` : ''}/>`;
const cuts = (n, r1, r2, w) => `<path class="cut" stroke-width="${w}" d="${Array.from({ length: n }, (_, i) => { const t = 2 * Math.PI * i / n, s = Math.sin(t), c = Math.cos(t); return `M${(60 + r1 * s).toFixed(1)} ${(60 - r1 * c).toFixed(1)}L${(60 + r2 * s).toFixed(1)} ${(60 - r2 * c).toFixed(1)}`; }).join('')}"/>`;
const CUTS = cuts(24, 43, 57, 2.2) + cuts(12, 26, 40, 2.6);
const turn = (cls, inner) => `<g class="turn ${cls}">${inner}</g>`;
// The inner ring says what is going on.
const INNER = {
  read: turn('fast', [1, .7, .45, .25, .12].map((o, i) => arc(33, (12 - i) % 12, 1, 12, 'on', o)).join('')),
  load: turn('load', arc(33, 2, 10, 12)),
  find: turn('slow', [0, 3, 6, 9].map(a => arc(33, a, 1, 12)).join('')),
  join: turn('join', arc(33, 0, 3, 12)) + turn('join back', arc(33, 6, 3, 12, 'on', .55)),
  queue: turn('creep', arc(33, 0, 1, 12)),
  done: arc(33, 0, 12, 12),
  label: arc(33, 0, 12, 12, 'you'),
  bad: [0, 2, 4, 6, 8, 10].map(a => arc(33, a, 1, 12, 'bad')).join(''),
};
// The outer ring says how much is done: percent, or null when nobody knows.
export const ring = (kind, pct = null, cls = '') => `<span class="ring ${cls}" aria-hidden="true"><svg viewBox="0 0 120 120"><circle class="ghost" cx="60" cy="60" r="50"/>
  ${pct === null ? '' : `<circle class="${kind === 'bad' ? 'bad' : 'on'} done" cx="60" cy="60" r="50" pathLength="100" stroke-dasharray="${(Math.round(Math.min(100, pct) * .24) / .24).toFixed(2)} 100" transform="rotate(-90 60 60)"/>`}
  ${kind === 'copy' ? turn('copy', arc(50, 0, 1, 24, 'hot')) : ''}
  <circle class="ghost" cx="60" cy="60" r="33"/>${INNER[kind] || ''}${CUTS}</svg>${pct === null ? '' : seg(Math.floor(pct) + '%', kind === 'bad' ? 'bad' : '')}</span>`;

// ---- the display ----

const LEGENDS = ['DVD', 'BD', '4K', 'MOVIE', 'TV', 'VERIFIED'];
const legends = on => `<span class="legends">${LEGENDS.map(n => on.includes(n) ? `<span>${n}</span>` : `<span class="unlit" aria-hidden="true">${n}</span>`).join('')}</span>`;

// clock says a time the way the browser writes it, with or without am and pm.
export const clock = t => {
  const parts = Object.fromEntries(new Intl.DateTimeFormat([], { hour: 'numeric', minute: '2-digit' }).formatToParts(t).map(p => [p.type, p.value]));
  const half = (parts.dayPeriod || '').replace(/[^a-z]/gi, '').toLowerCase();
  return { time: `${parts.hour}:${parts.minute}`, half: ['am', 'pm'].includes(half) ? half : '', text: new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }) };
};
export const inTime = t => { const m = Math.max(0, Math.round((t - Date.now()) / 60000)); return m < 1 ? 'in a moment' : m < 60 ? `in ${m} min` : `in ${Math.floor(m / 60)} h ${m % 60} min`; };
const when = (label, t) => {
  const c = clock(t), plain = /^[\d:]+$/.test(c.time);
  return `<span class="when"><span>${esc(label)}</span><span class="sr">${esc(c.text)}</span><span class="big" aria-hidden="true">${plain ? seg(c.time) : esc(c.text)}${plain && c.half ? `<span class="half">${['am', 'pm'].map(h => `<span class="${h === c.half ? '' : 'unlit'}">${h.toUpperCase()}</span>`).join('')}</span>` : ''}</span><span>${esc(inTime(t))}</span></span>`;
};

// display draws what a drive or a job says. v: kind and word (what the disc
// and the segments show), tone (you | bad), title, lines, pct, on (the
// legends that are lit; none are drawn without it), at ([label, time]).
export const display = v => `<div class="vfd ${v.tone || ''}">
  ${ring(v.kind, v.pct ?? null)}
  <div class="says"><p class="state"><span class="sr">${esc(v.word[0] + v.word.slice(1).toLowerCase())}${v.pct == null ? '' : `, ${Math.floor(v.pct)}%`}</span>${seg(v.word, v.tone || '')}${v.on ? legends(v.on) : ''}</p>
    <h3>${esc(v.title)}</h3>${(v.lines || []).filter(Boolean).map((l, i) => `<p class="${i ? 'dim' : ''}">${esc(l)}</p>`).join('')}</div>
  ${v.at ? when(...v.at) : ''}</div>`;

// player is the whole box: name plate, display, buttons, and the tray, shut
// or out with what belongs on it.
export const player = ({ key, name, model, led, lamp, body, controls, tray }) => `<section class="deck" data-key="${esc(key)}" aria-label="${esc(name)}">
  <div class="face${tray ? ' open' : ''}"><div class="plate"><h2>${esc(name)}</h2><span class="soft small">${esc(model)}</span><span class="led ${led}">${esc(lamp)}</span></div>
    <div class="glass">${body}</div><div class="actions">${controls}</div><div class="slot" aria-hidden="true"></div></div>
  ${tray ? `<div class="tray" data-key="tray"><svg aria-hidden="true" viewBox="0 0 560 172" preserveAspectRatio="none"><path class="bed" d="M40 0H520L560 142H0Z"/><path class="lip" d="M0 142H560V166Q560 172 554 172H6Q0 172 0 166Z"/><path class="shine" d="M0 143.500H560"/><ellipse cx="280" cy="75" rx="222" ry="60" fill="#050607"/><ellipse cx="280" cy="72" rx="222" ry="60" fill="#3a4145"/><ellipse cx="280" cy="75" rx="212" ry="55" fill="#15181a"/></svg>
    <p><strong>${esc(tray[0])}</strong><span>${esc(tray[1])}</span></p></div>` : '<div class="feet" aria-hidden="true"><i></i><i></i></div>'}
</section>`;

// mini is the disc of the strip at the top of the other pages.
export const mini = pct => `<svg class="mini" aria-hidden="true" viewBox="0 0 120 120"><circle class="ghost" cx="60" cy="60" r="46"/><circle class="on" cx="60" cy="60" r="46" pathLength="100" stroke-dasharray="${pct.toFixed(1)} 100" transform="rotate(-90 60 60)"/></svg>`;
