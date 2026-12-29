// The front of a player: its fluorescent display, with the turning disc and
// the segment letters of a 90s DVD player, and the tray. Everything here is
// drawn; what it says is also there as text for a screen reader.
import { esc } from './lib.js';

// ---- segment letters ----

// A digit has seven bars; a letter has fourteen.
export const W = 12, H = 21;
const BARS = {
  a: [0, 0, W, 0], b: [W, 0, W, H / 2], c: [W, H / 2, W, H], d: [0, H, W, H], e: [0, H / 2, 0, H], f: [0, 0, 0, H / 2],
  g: [0, H / 2, W / 2, H / 2], n: [W / 2, H / 2, W, H / 2], G: [0, H / 2, W, H / 2], i: [W / 2, 1.2, W / 2, H / 2], l: [W / 2, H / 2, W / 2, H - 1.2],
  h: [1.7, 2.2, W / 2 - .9, H / 2 - 1.2], j: [W - 1.7, 2.2, W / 2 + .9, H / 2 - 1.2], k: [1.7, H - 2.2, W / 2 - .9, H / 2 + 1.2], m: [W - 1.7, H - 2.2, W / 2 + .9, H / 2 + 1.2],
};
const LETTERS = { A: 'abcefgn', B: 'abcdiln', C: 'adef', D: 'abcdil', E: 'adefgn', F: 'aefgn', G: 'acdefn', H: 'bcefgn', I: 'adil', J: 'bcde', K: 'efgjm', L: 'def', M: 'bcefhj', N: 'bcefhm', O: 'abcdef', P: 'abefgn', Q: 'abcdefm', R: 'abefgnm', S: 'acdfgn', T: 'ail', U: 'bcdef', V: 'efkj', W: 'bcefkm', X: 'hjkm', Y: 'hjl', Z: 'adjk',
  '*': 'abcdefgnhijklm', '-': 'gn', "'": 'i', '&': 'adeghjm', '?': 'abln', '/': 'jk', '+': 'giln' };
const DIGITS = { 0: 'abcdef', 1: 'bc', 2: 'abdeG', 3: 'abcdG', 4: 'bcfG', 5: 'acdfG', 6: 'acdefG', 7: 'abc', 8: 'abcdefG', 9: 'abcdfG' };
const barPath = ([x1, y1, x2, y2], t) => {
  const len = Math.hypot(x2 - x1, y2 - y1), ux = (x2 - x1) / len, uy = (y2 - y1) / len, g = .45, o = g + t / 2;
  return 'M' + [[g, 0], [o, 1], [len - o, 1], [len - g, 0], [len - o, -1], [o, -1]].map(([d, s]) => `${(x1 + ux * d - uy * s * t / 2).toFixed(1)} ${(y1 + uy * d + ux * s * t / 2).toFixed(1)}`).join('L') + 'Z';
};
const drawn = { ':': { on: 'M4.6 5.5h2.8v2.8h-2.8zM4.6 13.5h2.8v2.8h-2.8z', off: '' } };
export const glyph = ch => drawn[ch] ??= (() => {
  const digit = ch in DIGITS, lit = digit ? DIGITS[ch] : LETTERS[ch] || '', t = digit ? 2.5 : 2.7;
  const path = list => list.map(k => barPath(BARS[k], t)).join('');
  return { on: path([...lit]), off: path([...(digit ? 'abcdefG' : 'abcdefgnhijklm')].filter(k => !lit.includes(k))) };
})();

// seg draws a word in segments. It is only a picture: say it in text too.
export const seg = (text, cls = '') => {
  let x = 3, on = '', off = '', i = 0;
  for (const ch of text.toUpperCase()) {
    if (ch === ' ') { x += 10; continue; }
    const at = `transform="translate(${x.toFixed(1)} 0)"`;
    if (ch === ':') { on += `<path ${at} d="M-.6 5.5h2.8v2.8h-2.8zM-.9 13.5h2.8v2.8h-2.8z"/>`; x += 5.6; continue; }
    if (ch === '%') { on += `<path ${at} d="M0 1h4v4h-4zM7 16h4v4h-4zM9 1h2.4L2.4 20H0z"/>`; x += 15; continue; }
    const g = glyph(ch);
    on += `<path ${at} style="--i:${i++}" d="${g.on}"/>`; off += `<path ${at} d="${g.off}"/>`;
    x += W + 5.2;
  }
  return `<svg class="seg ${cls}" aria-hidden="true" viewBox="-1 -2 ${(x + 3).toFixed(1)} 25"><g transform="skewX(-6) translate(2 0)"><g class="off">${off}</g><g class="on">${on}</g></g></svg>`;
};

// segments is a title as the segments can say it, or '' when they cannot.
export const segments = text => {
  const t = text.normalize('NFD').replace(/\p{M}/gu, '').replace(/[‘’`]/g, "'").replace(/[–—]/g, '-').replace(/[·_]/g, ' ').replace(/[().,!"“”;…[\]]/g, '')
    .replace(/[æœøłđ]/gi, c => ({ æ: 'ae', œ: 'oe', ø: 'o', ł: 'l', đ: 'd' }[c.toLowerCase()])).toUpperCase().replace(/\s+/g, ' ').trim();
  return [...t].every(c => c === ' ' || c === ':' || c in LETTERS && c !== '*' || c in DIGITS) ? t : '';
};
// lcd is a part of the display that lcd.js draws; w and h are its pixels.
export const lcd = (kind, w, h, data) => `<canvas class="lcd ${kind}" aria-hidden="true" width="${w}" height="${h}" data-lcd="${kind}" ${Object.entries(data).map(([k, v]) => `data-${k}="${esc(v)}"`).join(' ')}></canvas>`;

// ---- the turning disc ----

const arc = (r, at, n, of, cls = 'on', op = 1) => `<circle class="${cls}" cx="60" cy="60" r="${r}" pathLength="${of}" stroke-dasharray="${n} ${of - n}" transform="rotate(${-90 + 360 * at / of} 60 60)"${op < 1 ? ` opacity="${op}"` : ''}/>`;
const cuts = (n, r1, r2, w) => `<path class="cut" stroke-width="${w}" d="${Array.from({ length: n }, (_, i) => { const t = 2 * Math.PI * i / n, s = Math.sin(t), c = Math.cos(t); return `M${(60 + r1 * s).toFixed(1)} ${(60 - r1 * c).toFixed(1)}L${(60 + r2 * s).toFixed(1)} ${(60 - r2 * c).toFixed(1)}`; }).join('')}"/>`;
const CUTS = cuts(24, 43, 57, 2.2) + cuts(12, 26, 40, 2.6);
const turn = (cls, inner) => `<g class="turn ${cls}">${inner}</g>`;
const trail = (r, of, fades) => fades.map((o, i) => arc(r, (of - i) % of, 1, of, 'on', o)).join('');
const TAIL = trail(33, 12, [1, .7, .45, .25, .12]), CHASE = trail(50, 24, [1, .84, .68, .54, .4, .28, .18, .1]);
// The inner ring says what is going on.
const INNER = {
  read: turn('fast', TAIL),
  halt: turn('halt', TAIL),
  load: turn('load back', TAIL),
  find: turn('slow', [0, 3, 6, 9].map(a => arc(33, a, 1, 12)).join('')),
  join: turn('join', arc(33, 0, 3, 12)) + turn('join back', arc(33, 6, 3, 12, 'on', .55)),
  queue: turn('creep', arc(33, 0, 1, 12)),
  done: arc(33, 0, 12, 12), test: arc(33, 0, 12, 12),
  label: arc(33, 0, 12, 12, 'you'),
  bad: [0, 2, 4, 6, 8, 10].map(a => arc(33, a, 1, 12, 'bad')).join(''),
};
// While nobody knows how much there is to do, the outer ring chases itself.
const OUTER = { load: turn('spinup', CHASE), find: turn('chase', CHASE), copy: turn('copy', arc(50, 0, 1, 24, 'hot')) };
// The outer ring says how much is done: percent, or null when nobody knows.
export const ring = (kind, pct = null, cls = '') => `<span class="ring ${cls}" aria-hidden="true"><svg viewBox="0 0 120 120"><circle class="ghost" cx="60" cy="60" r="50"/>
  ${pct === null ? '' : `<circle class="${kind === 'bad' ? 'bad' : 'on'} done" cx="60" cy="60" r="50" pathLength="100" stroke-dasharray="${(Math.round(Math.min(100, pct) * .24) / .24).toFixed(2)} 100" transform="rotate(-90 60 60)"/>`}
  ${pct === null || kind === 'copy' ? OUTER[kind] || '' : ''}
  <circle class="ghost" cx="60" cy="60" r="33"/>${INNER[kind] || ''}${CUTS}</svg>${pct === null ? '' : seg(Math.floor(pct) + '%', kind === 'bad' ? 'bad' : '')}</span>`;

// changer is the carousel of a set: a small disc for each, turned so that the
// one at hand is on top. discs: true for the ones that are done.
export const changer = (discs, at, pct = null, cls = '') => {
  const n = discs.length, r = Math.min(27, 52 * Math.sin(Math.PI / n)), k = r / 60, where = i => { const a = 2 * Math.PI * i / n; return `${(86 + 55 * Math.sin(a)).toFixed(1)}px, ${(86 - 55 * Math.cos(a)).toFixed(1)}px`; };
  return `<span class="ring changer ${cls}" aria-hidden="true"><svg viewBox="0 0 172 172"><path class="here" d="M60 1.500h-7v7M112 1.500h7v7"/><g class="carousel" style="--at:${at};--n:${n}">${discs.map((done, i) => {
    const here = i === at && !done, d = String(i + 1);
    return `<g style="transform: translate(${where(i)}) rotate(calc(var(--at) * 360deg / ${n}))"><g transform="scale(${k.toFixed(3)}) translate(-60 -60)"><circle class="ghost" cx="60" cy="60" r="45"/>${done ? '<circle class="on" cx="60" cy="60" r="45" opacity=".55"/>' : here && pct !== null ? `<circle class="on done" cx="60" cy="60" r="45" pathLength="100" stroke-dasharray="${(Math.round(Math.min(100, pct) * .12) / .12).toFixed(2)} 100" transform="rotate(-90 60 60)"/>` : ''}${cuts(12, 31, 59, 4)}
      <g class="${done || here ? 'num' : 'num off'}" transform="translate(${60 - 10.5 * d.length} ${43}) scale(1.6)">${[...d].map((c, x) => `<path transform="translate(${x * 14} 0)" d="${glyph(c).on}"/>`).join('')}</g></g></g>`;
  }).join('')}</g></svg></span>`;
};

// ---- the display ----

const LEGENDS = ['DVD', 'BD', '4K', 'MOVIE', 'TV', 'VERIFIED'];
const legends = (on, cls = '') => `<span class="legends ${cls}">${LEGENDS.map(n => on.includes(n) ? `<span>${n}</span>` : `<span class="unlit" aria-hidden="true">${n}</span>`).join('')}</span>`;

// clock says a time the way the browser writes it, with or without am and pm.
export const clock = t => {
  const parts = Object.fromEntries(new Intl.DateTimeFormat([], { hour: 'numeric', minute: '2-digit' }).formatToParts(t).map(p => [p.type, p.value]));
  const half = (parts.dayPeriod || '').replace(/[^a-z]/gi, '').toLowerCase();
  return { time: `${parts.hour}:${parts.minute}`, half: ['am', 'pm'].includes(half) ? half : '', text: new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }) };
};
export const inTime = t => { const m = Math.max(0, Math.round((t - Date.now()) / 60000)); return m < 1 ? 'in a moment' : m < 60 ? `in ${m} min` : `in ${Math.floor(m / 60)} h ${m % 60} min`; };
const half = on => `<span class="half">${['am', 'pm'].map(h => `<span class="${h === on ? '' : 'unlit'}">${h.toUpperCase()}</span>`).join('')}</span>`;
export const when = (label, t, more = inTime(t)) => {
  const c = clock(t), plain = /^[\d:]+$/.test(c.time);
  return `<span class="when"><span>${esc(label)}</span><span class="sr">${esc(c.text)}</span><span class="big" aria-hidden="true">${plain ? seg(c.time) : esc(c.text)}${plain && c.half ? half(c.half) : ''}</span><span>${esc(more)}</span></span>`;
};
// noon is a clock that nobody has set.
export const noon = `<span class="when noon" aria-hidden="true"><span class="big">${seg('12:00')}${half('am')}</span></span>`;
// spinning up: twelve bars, one after the other.
export const spinup = `<span class="spinbars" aria-hidden="true">${Array.from({ length: 12 }, (_, i) => `<i style="--i:${i}"></i>`).join('')}</span>`;
// count is a number out of how many.
export const count = (label, n, of) => `<span class="when discno" aria-hidden="true"><span>${esc(label)}</span>${seg(String(n))}<span>of ${of}</span></span>`;

// display draws what a drive or a job says. v: kind and word (what the disc
// and the segments show), tone (you | bad), title, lines, pct, on (the
// legends that are lit; none are drawn without it), at ([label, time]).
// For show: disc is drawn in place of the ring, big is a word in large
// segments in place of the title, roll the title sliding by in them, panel is
// drawn at the end in place of the time, mark colors the word, cls adds a class.
export const display = v => `<div class="vfd ${v.tone || ''} ${v.cls || ''}">
  ${v.disc ?? ring(v.kind, v.pct ?? null)}
  <div class="says"><p class="state"><span class="sr">${esc(v.word[0] + v.word.slice(1).toLowerCase())}${v.pct == null ? '' : `, ${Math.floor(v.pct)}%`}</span>${v.big ? '' : seg(v.word, v.mark || v.tone || '')}${v.on ? legends(v.on, v.hunt ? 'hunt' : '') : ''}</p>
    ${v.big ? `<h3 class="large"><span class="sr">${esc(v.title)}</span>${seg(v.big, 'wave')}</h3>` : v.roll ? `<h3 class="large"><span class="sr">${esc(v.title)}</span>${lcd('roll', 1400, 80, { text: v.roll })}</h3>` : `<h3>${esc(v.title)}</h3>`}
    ${(v.lines || []).filter(Boolean).map((l, i) => `<p class="${i ? 'dim' : ''}">${esc(l)}</p>`).join('')}</div>
  ${v.panel || (v.at ? when(...v.at) : '')}</div>`;

// powerOn is what a display shows as it comes on: every part of it at once,
// then a word that slides in. title is for a screen reader.
export const powerOn = title => `<div class="vfd poweron" data-key="poweron">${ring('test', 100)}
  <div class="says"><p class="state" aria-hidden="true">${seg('**********')}${legends(LEGENDS)}</p><h3 class="large"><span class="sr">${esc(title)}</span>${lcd('roll', 1400, 80, { text: 'HELLO', test: '', once: '', after: 1.3 })}</h3><p class="meter"><i></i></p></div>
  <span class="when" aria-hidden="true"><span class="big">${seg('88:88')}<span class="half"><span>AM</span><span>PM</span></span></span></span></div>`;

// player is the whole box: name plate, display, buttons, and the tray, shut
// or out with what belongs on it: two lines, or DISC. slides is while it comes out.
export const DISC = `<g class="platter"><ellipse cx="280" cy="74" rx="197" ry="51" fill="#0a0c0d"/><ellipse cx="280" cy="72" rx="196" ry="50" fill="#aeb6bd"/>${[[200, 232, '#fff', .75], [232, 250, '#b9a5ff', .4], [20, 52, '#fff', .6], [52, 72, '#6fe9d8', .35], [300, 330, '#4f5960', .5], [120, 150, '#4f5960', .5]].map(([a, b, color, op]) => { const p = d => `${(280 + 196 * Math.cos(d * Math.PI / 180)).toFixed(1)} ${(72 + 50 * Math.sin(d * Math.PI / 180)).toFixed(1)}`; return `<path d="M280 72L${p(a)}A196 50 0 0 1 ${p(b)}Z" fill="${color}" fill-opacity="${op}"/>`; }).join('')}<ellipse cx="280" cy="72" rx="196" ry="50" fill="none" stroke="#e9eef0" stroke-width="1.5"/><ellipse cx="280" cy="72" rx="62" ry="16" fill="#8b949b"/><ellipse cx="280" cy="72" rx="46" ry="12" fill="#c9d0d4"/><ellipse cx="280" cy="72" rx="20" ry="5.4" fill="#15181a"/></g>`;
export const player = ({ key, name, model, led, lamp, body, controls, tray, slides }) => `<section class="deck" data-key="${esc(key)}" aria-label="${esc(name)}">
  <div class="face${tray ? ' open' : ''}"><div class="plate"><h2>${esc(name)}</h2><span class="soft small">${esc(model)}</span><span class="led ${led}">${esc(lamp)}</span></div>
    <div class="glass">${body}</div><div class="actions">${controls}</div><div class="slot" aria-hidden="true"></div></div>
  ${tray ? `<div class="tray${slides ? ' slides' : ''}" data-key="tray"><svg aria-hidden="true" viewBox="0 0 560 172" preserveAspectRatio="none"><path class="bed" d="M40 0H520L560 142H0Z"/><path class="lip" d="M0 142H560V166Q560 172 554 172H6Q0 172 0 166Z"/><path class="shine" d="M0 143.500H560"/><ellipse cx="280" cy="75" rx="222" ry="60" fill="#050607"/><ellipse cx="280" cy="72" rx="222" ry="60" fill="#3a4145"/><ellipse cx="280" cy="75" rx="212" ry="55" fill="#15181a"/>${tray === DISC ? DISC : ''}</svg>
    ${tray === DISC ? '' : `<p><strong>${esc(tray[0])}</strong><span>${esc(tray[1])}</span></p>`}</div>` : '<div class="feet" aria-hidden="true"><i></i><i></i></div>'}
</section>`;

// cassette is a tape that runs from one reel to the other as a file is
// copied: the fuller a reel, the slower it turns.
const RINGS = [27, 33, 39, 45, 51, 57], spokes = (n, r1, r2) => `<path d="${Array.from({ length: n }, (_, i) => { const a = 2 * Math.PI * i / n, s = Math.sin(a), c = Math.cos(a); return `M${(r1 * c).toFixed(1)} ${(r1 * s).toFixed(1)}L${(r2 * c).toFixed(1)} ${(r2 * s).toFixed(1)}`; }).join('')}"/>`;
const THREE = spokes(3, 20, 62), SIX = spokes(6, 7, 13);
export const cassette = (pct, from, to) => {
  const p = Math.min(100, Math.max(0, pct ?? 0)) / 100, size = share => Math.sqrt(24 ** 2 + (60 ** 2 - 24 ** 2) * share), l = size(1 - p), r = size(p);
  const reel = (x, full) => `<g transform="translate(${x} 78)"><g class="empty">${RINGS.map(q => `<circle r="${q}"/>`).join('')}</g><g class="wound">${RINGS.filter(q => q <= full + 1.5).map(q => `<circle r="${q}"/>`).join('')}</g><g class="reel" style="animation-duration:${(1.6 + Math.round((full - 24) / 9) * .5).toFixed(1)}s"><g class="gaps">${THREE}</g><circle class="hub" r="17"/><g class="hub">${SIX}</g></g></g>`;
  const tape = `d="M${(118 - l).toFixed(0)} 78L40 150L62 162H394L416 150L${(338 + r).toFixed(0)} 78"`;
  return `<span class="cassette" aria-hidden="true"><svg viewBox="0 0 456 176"><rect x="1.500" y="1.500" width="453" height="173" rx="9"/><path d="M92 174L104 146H352L364 174"/>${reel(118, l)}${reel(338, r)}<path ${tape}/><path class="tape" ${tape}/><g class="arrows"><path d="M206 66l14 12l-14 12z"/><path d="M222 66l14 12l-14 12z"/><path d="M238 66l14 12l-14 12z"/></g></svg><span>${esc(from)}</span><span>${esc(to)}</span></span>`;
};

// mini is the disc of the strip at the top of the other pages.
export const mini = pct => `<svg class="mini" aria-hidden="true" viewBox="0 0 120 120"><circle class="ghost" cx="60" cy="60" r="46"/><circle class="on" cx="60" cy="60" r="46" pathLength="100" stroke-dasharray="${pct.toFixed(1)} 100" transform="rotate(-90 60 60)"/></svg>`;
