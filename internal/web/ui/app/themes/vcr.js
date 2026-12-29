// VCR, the 1980s: what the recorder writes on the blue screen, a cassette for a
// disc in a drive, and a cabinet of tapes for the shelf.
import { esc, fmtSpeed } from '../lib.js';
import { clock } from '../display.js';
import { art, hue } from '../art.js';
import { liveImg } from '../pictures.js';
import { asks, ask, doneAt, whole, said, setDots, progress, facts, rolled } from './parts.js';

// What is drawn more than once a page: the cassette, a hub of a reel, the front
// of the recorder, and its lift when it is open.
const DEFS = `<svg class="vc-defs" aria-hidden="true" width="0" height="0" data-key="defs" data-keep><defs><g id="vc-shell"><rect width="760" height="424" rx="16" fill="#18181d"/><path d="M16 2.500H744" stroke="#5a5a66" stroke-width="3"/><path d="M2 18V406M758 18V406" stroke="#34343d" stroke-width="3"/><g fill="#2b2b33"><rect x="9" y="116" width="22" height="9"/><rect x="729" y="116" width="22" height="9"/><rect x="9" y="136" width="22" height="9"/><rect x="729" y="136" width="22" height="9"/><rect x="9" y="156" width="22" height="9"/><rect x="729" y="156" width="22" height="9"/><rect x="9" y="176" width="22" height="9"/><rect x="729" y="176" width="22" height="9"/><rect x="9" y="196" width="22" height="9"/><rect x="729" y="196" width="22" height="9"/><rect x="9" y="216" width="22" height="9"/><rect x="729" y="216" width="22" height="9"/><rect x="9" y="236" width="22" height="9"/><rect x="729" y="236" width="22" height="9"/><rect x="9" y="256" width="22" height="9"/><rect x="729" y="256" width="22" height="9"/><rect x="9" y="276" width="22" height="9"/><rect x="729" y="276" width="22" height="9"/></g><g fill="#050507"><circle cx="20" cy="24" r="6"/><circle cx="740" cy="24" r="6"/></g><rect x="40" y="18" width="680" height="348" rx="7" fill="#f6efdf"/><path d="M720 122H374L334 162V366" fill="none" stroke="#d8321f" stroke-width="8.4"/><path d="M720 130H377.3L342 165.3V366" fill="none" stroke="#ef7d1a" stroke-width="8.4"/><path d="M720 138H380.6L350 168.6V366" fill="none" stroke="#f7c325" stroke-width="8.4"/><path d="M720 146H383.9L358 171.9V366" fill="none" stroke="#1f8f4e" stroke-width="8.4"/><path d="M720 154H387.2L366 175.2V366" fill="none" stroke="#1d4fc4" stroke-width="8.4"/><path d="M62 106H640" stroke="#9fb0c9" stroke-width="1.5"/><rect x="650" y="34" width="54" height="36" rx="3" fill="none" stroke="#18181d" stroke-width="3"/><text class="vc-print" x="376" y="344" font-size="32" fill="#18181d">T-120</text></g>
<g id="vc-hub"><circle r="37" fill="#f2f2ee"/><circle r="37" fill="none" stroke="#b9b9b3" stroke-width="2"/><circle r="24" fill="#15151a"/><g fill="#f2f2ee"><rect x="-5" y="-24" width="10" height="11" transform="rotate(0)"/><rect x="-5" y="-24" width="10" height="11" transform="rotate(60)"/><rect x="-5" y="-24" width="10" height="11" transform="rotate(120)"/><rect x="-5" y="-24" width="10" height="11" transform="rotate(180)"/><rect x="-5" y="-24" width="10" height="11" transform="rotate(240)"/><rect x="-5" y="-24" width="10" height="11" transform="rotate(300)"/></g><rect x="-3" y="-35" width="6" height="9" fill="#9a9a94"/><rect x="-3" y="-35" width="6" height="9" fill="#9a9a94" transform="rotate(120)"/><rect x="-3" y="-35" width="6" height="9" fill="#9a9a94" transform="rotate(240)"/></g>
<g id="vc-front"><rect x="-19" y="402" width="816" height="104" rx="10" style="fill:var(--shade)"/><path d="M-10 376H770L788 396H-28z" fill="#050507"/><rect x="-28" y="392" width="816" height="104" rx="8" fill="#26262d"/><rect x="-28" y="392" width="816" height="9" rx="4" fill="#6d6d7b"/><path d="M-28 418H788M-28 428H788M-28 438H788" stroke="#15151a" stroke-width="3"/><rect x="-28" y="454" width="816" height="42" rx="8" fill="#1b1b21"/></g>
<g id="vc-lift"><path d="M27 88L49 -121H733L755 88z" style="fill:var(--shade)"/><path d="M14 84L38 -130H722L746 84z" fill="#26262d"/><path d="M38 -130H722" stroke="#7d7d8c" stroke-width="7"/><path d="M52 70L70 -106H690L708 70z" fill="#0b0b11"/><path d="M210 -106H300L240 70H142zM336 -106H362L306 70H278z" fill="#fff" opacity=".07"/><path d="M-10 64H770L788 88H-28z" fill="#050507"/></g><g id="vc-low"><rect x="-19" y="94" width="816" height="104" rx="10" style="fill:var(--shade)"/><path d="M-10 68H770L788 88H-28z" fill="#050507"/><rect x="-28" y="84" width="816" height="104" rx="8" fill="#26262d"/><rect x="-28" y="84" width="816" height="9" rx="4" fill="#6d6d7b"/><path d="M-28 110H788M-28 120H788M-28 130H788" stroke="#15151a" stroke-width="3"/><rect x="-28" y="146" width="816" height="42" rx="8" fill="#1b1b21"/><rect x="726" y="161" width="34" height="11" fill="#ffef1f"/></g></defs></svg>`;
const ICONS = { play: ['M4 2l16 10L4 22z', 'M1 -1l16 10L1 19z'], stop: ['M3 3h19v19H3z', 'M0 0h19v19H0z'], eject: ['M12 2l10 11H2zM2 17h20v5H2z', 'M9.5 -1l10 11h-20zM-.5 14h20v5h-20z'], fast: ['M4 2l12 9.5V2l14 10L16 22v-7.5L4 22z', 'M1 -1l12 9.5V-1l14 10-14 10v-7.5L1 19z'], pause: ['M5 3h6v19H5zM15 3h6v19h-6z', 'M2 0h6v19H2zM12 0h6v19h-6z'] };
const icon = n => `<svg class="vc-ico" aria-hidden="true" viewBox="0 0 ${n === 'fast' ? '30 20" style="width:.95em' : '20 20'}"><path class="vc-s" d="${ICONS[n][0]}"/><path d="${ICONS[n][1]}"/></svg>`;
const SIGNS = { read: 'play', load: 'play', find: 'play', open: 'eject', copy: 'fast', join: 'fast', queue: 'pause', label: 'pause' };
const word = v => `<span class="vc-word">${icon(SIGNS[v.kind] || 'stop')}${esc(v.word)}</span>`;

// ---- the cassette ----

// The tape keeps its area: what leaves the left reel lands on the right one.
const pack = p => Math.sqrt(37 * 37 + p * (112 * 112 - 37 * 37));
const shine = r => { const a = (t, q) => (q * Math.cos(t)).toFixed(1) + ' ' + (q * Math.sin(t)).toFixed(1), w = t => `M0 0L${a(t, r)}A${r.toFixed(1)} ${r.toFixed(1)} 0 0 1 ${a(t + .42, r)}Z`; return w(-1.1) + w(2.04); };
const reel = (x, p, cls) => { const r = pack(p); return `<rect x="${x - 5}" y="163" width="262" height="190" rx="14" fill="#08080b"/><svg x="${x}" y="168" width="252" height="180" viewBox="0 0 252 180"><rect width="252" height="180" style="fill:var(--win)"/><path d="M0 150h252" stroke="#08080b" stroke-width="3" opacity=".5"/><g transform="translate(126 90)"><circle r="${r.toFixed(1)}" fill="#1d1512"/><circle r="${r.toFixed(1)}" fill="none" stroke="#4b3930" stroke-width="2"/><path d="${shine(r)}" fill="#8a7466" opacity=".5"/><g class="${cls}"><use href="#vc-hub"/></g><circle r="8" fill="#3a3a42"/></g><path d="M30 0h44L-20 180h-44zM92 0h14L12 180H-2z" fill="#fff" opacity=".1"/></svg>`; };
// The title is written on the label by hand, on one line or two.
const label = n => {
  let l = [n];
  if (n.length > 20) { const m = n.length / 2; let c = -1; for (let i = 0; i < n.length; i++) if (n[i] === ' ' && Math.abs(i - m) < Math.abs(c - m)) c = i; if (c > 0) l = [n.slice(0, c), n.slice(c + 1)]; }
  const size = Math.min(l[1] ? 40 : 66, 570 / (Math.max(...l.map(x => x.length)) * .62)).toFixed(1);
  return l.map((t, i) => `<text class="vc-hand" x="62" y="${l[1] ? 58 + 41 * i : 92}" font-size="${size}" fill="#17171c">${esc(t)}</text>`).join('');
};
const LED = { on: '#3dff5a', you: '#ffef1f', bad: '#ff3b4e', off: '#33333c' };
const cassette = (v, led, move) => {
  const p = (v.pct ?? 0) / 100, spin = move === 'vc-runs' ? ['vc-spin vc-a', 'vc-spin vc-b'] : ['', ''], type = v.on?.includes('DVD') ? 'DVD' : v.on?.includes('BD') ? 'BD' : '';
  return `<svg class="vc-vhs ${move}" viewBox="-28 -4 830 500" aria-hidden="true"><g class="vc-cass"><use href="#vc-shell"/>${type ? `<rect x="650" y="34" width="54" height="36" rx="3" fill="none" stroke="#18181d" stroke-width="3"/><text class="vc-print" x="677" y="62" font-size="32" text-anchor="middle" fill="#18181d">${type}</text>` : ''}${label(v.title)}${reel(58, 1 - p, spin[0])}${reel(450, p, spin[1])}</g><use href="#vc-front"/><rect x="726" y="469" width="34" height="11" fill="${LED[led]}"/></svg>`;
};
const slot = (want, slides) => `<svg class="vc-slot ${slides ? 'vc-slides' : ''}" aria-hidden="true" viewBox="-28 -138 830 336"><use href="#vc-lift"/><g class="vc-ghost"><g><g fill="none" stroke="#ffef1f" stroke-width="5"><rect x="104" y="-88" width="552" height="236" rx="10" stroke-dasharray="20 12"/><rect x="142" y="0" width="180" height="120" rx="6"/><rect x="438" y="0" width="180" height="120" rx="6"/><circle cx="232" cy="60" r="38"/><circle cx="528" cy="60" r="38"/><circle cx="232" cy="60" r="14"/><circle cx="528" cy="60" r="14"/></g><text class="vc-print" x="380" y="-26" text-anchor="middle" font-size="72" fill="#ffef1f">${want ? `DISC ${want.number}` : 'DISC'}</text></g></g><use href="#vc-low"/></svg>`;
const shut = led => `<svg class="vc-shut" aria-hidden="true" viewBox="-28 372 830 138"><use href="#vc-front"/><rect x="726" y="469" width="34" height="11" fill="${LED[led]}"/></svg>`;

const meter = (name, pct, live) => { const n = Math.floor(pct * .4); return `<div class="vc-meter"><div class="vc-blocks"${progress(name, pct)}>${Array.from({ length: 40 }, (_, i) => `<i class="${i < n ? 'vc-on' : i === n && live ? 'vc-now' : ''}"></i>`).join('')}</div><b>${whole(pct)}%</b></div>`; };
const seeking = `<div class="vc-meter"><div class="vc-blocks vc-seek">${Array.from({ length: 40 }, (_, i) => `<i style="animation-delay:${i * 50}ms"></i>`).join('')}</div></div>`;

// ---- a drive ----

const player = (x, side) => {
  const { v } = x, busy = x.j || x.phase, done = doneAt(v), live = v.kind === 'read', seek = v.kind === 'load' || v.kind === 'find', open = x.open && !x.d.last_error, ask = v.tone === 'you' && !x.phase;
  const facts = [], [first, ...rest] = v.lines.filter(Boolean);
  if (first) facts.push(['vc-big', esc(first)], ['vc-big', live && done ? esc(done[0]) : '']);
  rest.forEach((l, i) => facts.push(['', esc(l)], ['', !i && live && done ? esc(done[1]) : '']));
  const tags = (v.on || []).filter(Boolean);
  if (busy && (tags.length || x.set)) facts.push(['vc-tags', setDots(x.set) + tags.map(t => `<span>${t}</span>`).join('')], ['', live ? esc(fmtSpeed(x.speed)) : '']);
  const list = facts.length ? `<ul class="vc-facts">${facts.map(([c, h]) => `<li class="${c}">${h}</li>`).join('')}</ul>` : '';
  const title = busy || !open ? `<p class="vc-name">${esc(v.title)}</p>` : `<p class="vc-insert">${esc(v.title)}<span aria-hidden="true">${esc(v.title)}</span></p>`;
  return `<section class="${side} vc-drive" data-key="${esc(x.key)}" aria-label="${esc(x.name)}"><div class="vc-head"><h2>${esc(x.name)}</h2><span class="vc-model">${esc(x.model)}</span><span class="vc-lamp vc-${x.led}"><i></i>${esc(x.lamp)}</span></div>
    ${busy && !open ? cassette(v, x.led, live ? 'vc-runs' : seek ? 'vc-in' : '') : ''}${busy && open ? cassette(v, 'you', 'vc-up') : ''}
    ${busy && !live && !seek && !(x.phase && !open) || !busy ? `<p class="vc-state ${ask ? 'vc-ask' : v.tone === 'bad' ? 'vc-bad' : ''}">${word(v)}</p>${title}` : busy && x.phase ? `<p class="vc-state">${word(v)}</p>` : ''}
    ${busy ? seek ? seeking : v.pct != null && !open ? meter(x.name, v.pct, live) : '' : setDots(x.set)}
    ${busy ? list : v.lines.filter(Boolean).map((l, i) => `<p${i ? '' : ' class="vc-first"'}>${esc(l)}</p>`).join('')}
    ${!busy ? open ? slot(x.want, x.slides) : shut(x.led) : ''}${x.list}
    ${x.j ? `<div class="vc-keys">${x.buttons}${x.cancel}</div>` : `<div class="vc-keys">${x.mode}${x.rip}${x.eject}${x.sets}</div>`}</section>`;
};
const job = r => `<div class="vc-job" data-key="${esc(r.key)}"><div class="vc-row1">${word(r.v)}<a class="vc-title" href="${r.href}">${esc(r.v.title)}</a></div>${r.v.pct == null ? '' : meter(r.v.title, r.v.pct, r.v.kind === 'copy' || r.v.kind === 'join')}<div class="vc-row2"><div>${said(r.v)}${r.pending ? `<p>${esc(r.pending)}</p>` : ''}</div>${r.retitle}</div>${r.list}</div>`;
const television = x => `<figure class="vc-R" data-key="tv"><div class="vc-crt"><div class="vc-glass tv">${liveImg(x)}${x.url ? `<span class="vc-play" aria-hidden="true">PLAY${icon('play')}</span><div class="vc-band" aria-hidden="true"></div>` : ''}</div></div><figcaption>${esc(x.caption)}</figcaption>${x.choice}</figure>`;
const top = (title, more = '') => `<div class="vc-top"><h2>${title}</h2>${more}</div>`;

export const home = m => {
  const busy = x => x.j || x.phase, main = m.drives.find(x => x.v.kind === 'read') || m.drives.find(busy) || m.drives.find(x => x.d.status === 'not-ready') || m.drives[0], at = m.screen?.at;
  const mode = main?.v.kind === 'read' ? main.v : m.finishing.length && !(main && busy(main)) ? m.finishing[0].v : main?.v;
  const others = m.drives.filter(x => x !== main);
  return `<div class="vc-page vc-pd" data-key="now">${DEFS}
    <div class="vc-osd ${m.head.h.length > 34 ? 'vc-long' : ''}" style="--n:${Math.max(14, m.head.h.length)}" data-key="osd"><div>${mode ? `<p class="vc-mode">${word(mode)}<span aria-hidden="true">SP</span></p>` : ''}<h1>${esc(m.head.h)}</h1>${m.head.p ? `<p class="vc-sub">${esc(m.head.p)}</p>` : ''}${m.head.action ? `<div class="actions">${m.head.action}</div>` : ''}</div>
      <div class="vc-side" aria-hidden="true"><p><span>CH 03</span><span>${esc(clock(Date.now()).text)}</span></p>${at ? `<p class="vc-tape">${at}</p>` : ''}</div></div>
    <div class="vc-stage" data-key="stage">${m.screen?.job || main && busy(main) && !others.length ? '<div class="vc-paper" aria-hidden="true"></div>' : ''}
      ${m.screen?.job ? television(m.screen) : ''}${main ? player(main, 'vc-L') : ''}${others.map((x, i) => player(x, i % 2 ? 'vc-L' : 'vc-R')).join('')}
      ${m.finishing.length ? `<section class="vc-L" data-key="finishing">${top('Finishing')}${m.finishing.map(job).join('')}</section>` : ''}
      <section class="vc-L" data-key="recent">${m.recent.length ? rolled('vc-top', `<ul class="vc-prog">${m.recent.map(r => `<li data-key="${esc(r.key)}"><a href="${r.href}">${art(r.job, r.title, 'backdrop')}<span class="vc-n">${esc(r.title)}</span><span class="vc-w">${esc(r.when)}</span><span class="vc-m ${r.mark}">${esc(r.note)}</span></a></li>`).join('')}</ul>`) : `${top('Recent')}<p>No discs yet</p>`}</section>
      ${m.needs.length ? `<div class="vc-R" data-key="ask">${asks(m, 'vc-att', n => `${n.job ? art(n.job, n.what, 'backdrop') : ''}${ask(n)}`)}</div>` : ''}
      ${m.update ? `<div class="vc-R vc-up" data-key="up">${m.update}</div>` : ''}</div>
    <p class="vc-foot" data-key="version">${esc(m.version)}</p></div>`;
};

// ---- the shelf ----

// Sleeves of the time: four shapes each on the end of a box, and the color of
// the sleeve, the print on it and the four inks.
const SLEEVES = [
  ['M0 0h92v60H0z', 'M0 12h74v48H0z', 'M0 24h56v36H0z', 'M0 36h38v24H0z'],
  ['M0 0h92v60H0z', 'M34 0h16L20 60H4z', 'M56 0h16L42 60H26z', 'M78 0h14v4L64 60H48z'],
  ['M0 0h92v60H0z', 'M0 12h92v8H0z', 'M0 26h92v8H0z', 'M0 40h92v8H0z'],
  ['M0 0h92v60H0z', 'M20 0h14v60H20z', 'M42 0h14v60H42z', 'M64 0h14v60H64z'],
  ['M0 0h92v60H0z', 'M0 60L92 0v60z', 'M30 60L92 20v40z', 'M60 60l32-21v21z'],
  ['M0 0h92v60H0z', 'M10 60V30L30 10h62v10H34L20 34v26z', 'M20 60V34L34 20h58v10H38l-8 8v22z', 'M30 60V38l8-8h54v10H42l-2 2v18z']];
const INKS = [['#16161b', '#fff', '#16161b', '#d8321f', '#ef7d1a', '#f7c325'], ['#1d4fc4', '#fff', '#1d4fc4', '#f6efdf', '#6fc3f2', '#d8321f'], ['#ece3cd', '#17171c', '#ece3cd', '#d8321f', '#1f8f4e', '#1d4fc4'], ['#c22a1a', '#fff', '#c22a1a', '#f7c325', '#f6efdf', '#16161b'], ['#17694a', '#fff', '#17694a', '#f6efdf', '#f7c325', '#ef7d1a'], ['#5a2a86', '#fff', '#5a2a86', '#e94f9b', '#ef7d1a', '#f7c325'], ['#e9a80f', '#17171c', '#e9a80f', '#d8321f', '#17171c', '#f6efdf']];
const WARN = '<svg aria-hidden="true" viewBox="0 0 16 16" width="15" height="15"><path d="M6 0h4v10H6zM6 12h4v4H6z" fill="currentColor"/></svg>', FAIL = '<svg aria-hidden="true" viewBox="0 0 16 16" width="15" height="15"><path d="M1 3l2-2 5 5 5-5 2 2-5 5 5 5-2 2-5-5-5 5-2-2 5-5z" fill="currentColor"/></svg>';
const spine = (r, pick) => {
  const n = hue(r.name), [back, ink, ...inks] = INKS[n % 7], shapes = SLEEVES[n % 6], known = r.job.identity?.title, size = r.name.length < 17 ? 24 : r.name.length < 30 ? 20 : r.name.length < 38 ? 17 : 14;
  return `<li data-key="${esc(r.key)}" style="margin:0 ${8 + n * 7 % 11}px 0 ${n * 5 % 13}px"><a class="vc-spine" href="${r.href}" data-pick="${esc(r.key)}"${r.key === pick ? ' aria-current="true"' : ''}><span style="background:${known ? back : '#3a3a42'}"><svg class="vc-art" aria-hidden="true" viewBox="0 0 92 60" preserveAspectRatio="none">${known ? shapes.map((d, i) => `<path d="${d}" fill="${inks[i]}"/>`).join('') : ''}</svg><span class="vc-lab ${known ? `vc-hand vc-f${size}` : 'vc-blank'}${r.cls ? ' vc-flagged' : ''}">${esc(r.name)}</span><span class="vc-type" style="color:${known ? ink : '#fff'}">${/DVD/.test(r.types) ? 'DVD' : /Blu/.test(r.types) ? 'BD' : ''}</span></span>${r.cls ? `<span class="vc-flag ${r.cls === 'bad' ? 'vc-bad' : ''}">${r.cls === 'bad' ? FAIL + 'Failed' : WARN + (r.cls === 'you' ? 'Review' : 'Check')}</span>` : ''}</a></li>`;
};
const reader = r => `<aside class="vc-read" data-key="read" data-picked="${esc(r.key)}" aria-label="Selected disc" aria-live="polite"><div class="vc-crt" aria-hidden="true"><div class="vc-glass"><span class="vc-snow"></span>${art(r.job, r.name, 'backdrop')}</div></div>
    <div><h2><a href="${r.href}">${esc(r.name)}</a></h2><p class="vc-note ${r.cls === 'bad' ? 'vc-failed' : r.cls ? 'vc-needs' : ''}">${esc(r.text)}</p><dl>${facts(r).map(([k, x]) => `<dt>${k}</dt><dd>${esc(x)}</dd>`).join('')}</dl>
      ${r.chips.length ? `<ul class="vc-tags">${r.chips.map(c => `<li>${c.gone ? esc(c.name) : `<a href="${c.href}">${esc(c.name)}</a>`}</li>`).join('')}</ul>` : ''}<div class="actions"><a class="btn" href="${r.href}">Details</a>${r.clear}</div></div></aside>`;
export const shelf = m => {
  const half = Math.ceil(m.rows.length / 2), few = m.rows.length < 5, bays = few ? [m.rows] : [m.rows.slice(0, half), m.rows.slice(half)];
  return `<div class="vc-page vc-ps" data-key="discs"><div class="vc-osd" data-key="osd"><h1>Shelf</h1>${m.tabs}</div>${m.stats ? `<p class="vc-stats" data-key="stats">${m.stats}</p>` : ''}
    <div class="vc-find" data-key="find">${m.find}${m.show}</div>${m.bulk}
    ${m.none ? `<div class="vc-nope" data-key="none">${m.none}</div>` : `<div class="vc-wall" data-key="wall"><div class="vc-paper" aria-hidden="true"></div><div class="vc-cab"><div class="vc-bays ${few ? 'vc-one' : ''}">${bays.map((b, i) => `<ul class="vc-bay" data-key="b${i}">${b.map(r => spine(r, m.pick?.key)).join('')}</ul>`).join('')}</div></div>${m.pick ? reader(m.pick) : ''}</div>`}
    ${m.more}</div>`;
};
