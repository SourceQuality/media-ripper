// Hi-Fi, the 1970s: a tuner for the headline, an amplifier with two needles
// for a disc being ripped, a turntable for an open drive, a tape deck for a
// disc that is being finished, and records for the shelf.
import { esc, picksOf } from '../lib.js';
import { art } from '../art.js';
import { liveImg } from '../pictures.js';
import { asks, ask, doneAt, whole, said, setDots, progress, facts } from './parts.js';

// What is drawn more than once a page.
const DEFS = `<svg class="hf-defs" aria-hidden="true" width="0" height="0" data-key="defs" data-keep><defs><linearGradient id="hf-tr1" x2="0" y2="1"><stop stop-color="#0c0b0a"/><stop offset=".35" stop-color="#3b3835"/><stop offset="1" stop-color="#6b6660"/></linearGradient><linearGradient id="hf-tr2" x2="0" y2="1"><stop stop-color="#fdfbf6"/><stop offset=".08" stop-color="#d5d1c8"/><stop offset=".75" stop-color="#a7a299"/><stop offset="1" stop-color="#5e5951"/></linearGradient><linearGradient id="hf-tr3"><stop stop-color="#5d5850"/><stop offset=".18" stop-color="#f2efe7"/><stop offset=".34" stop-color="#8d887e"/><stop offset=".6" stop-color="#eceae1"/><stop offset=".82" stop-color="#7a756c"/><stop offset="1" stop-color="#35312c"/></linearGradient><radialGradient id="hf-tr4" cx=".4" cy=".3" r=".9"><stop stop-color="#3a3734"/><stop offset=".6" stop-color="#1b1917"/><stop offset="1" stop-color="#0d0c0b"/></radialGradient><radialGradient id="hf-tr5"><stop offset=".6"/><stop offset="1" stop-opacity="0"/></radialGradient><radialGradient id="hf-pk" cx=".38" cy=".3" r=".85"><stop stop-color="#8d5a38"/><stop offset=".45" stop-color="#52301b"/><stop offset="1" stop-color="#2a160b"/></radialGradient><linearGradient id="hf-al" x2="1" y2="1"><stop stop-color="#fbf9f3"/><stop offset=".3" stop-color="#b4afa5"/><stop offset=".5" stop-color="#ebe8e0"/><stop offset=".72" stop-color="#969187"/><stop offset="1" stop-color="#d8d4cb"/></linearGradient><linearGradient id="hf-hd" x2="0" y2="1"><stop stop-color="#fbf9f4"/><stop offset=".1" stop-color="#cbc7be"/><stop offset=".8" stop-color="#a29d93"/><stop offset="1" stop-color="#6b665d"/></linearGradient><clipPath id="hf-tube" clipPathUnits="objectBoundingBox"><path d="M.07 .035Q.5 -.014 .93 .035Q.984 .042 .988 .13Q1.012 .5 .988 .87Q.984 .958 .93 .965Q.5 1.014 .07 .965Q.016 .958 .012 .87Q-.012 .5 .012 .13Q.016 .042 .07 .035Z"/></clipPath>
<symbol id="hf-spool" viewBox="0 0 188 188"><path fill-rule="evenodd" fill="url(#hf-al)" d="M94 2A92 92 0 1 0 94 186A92 92 0 1 0 94 2ZM39.1 37.2A79 79 0 0 1 148.9 37.2L112.0 62.8A36 36 0 0 0 76.0 62.8ZM170.7 74.9A79 79 0 0 1 115.8 169.9L112.0 125.2A36 36 0 0 0 130.0 94.0ZM72.2 169.9A79 79 0 0 1 17.3 74.9L58.0 94.0A36 36 0 0 0 76.0 125.2Z"/><path d="M39.1 37.2A79 79 0 0 1 148.9 37.2L112.0 62.8A36 36 0 0 0 76.0 62.8ZM170.7 74.9A79 79 0 0 1 115.8 169.9L112.0 125.2A36 36 0 0 0 130.0 94.0ZM72.2 169.9A79 79 0 0 1 17.3 74.9L58.0 94.0A36 36 0 0 0 76.0 125.2Z" fill="none" stroke="#fff" stroke-opacity=".55"/><circle cx="94" cy="94" r="91" fill="none" stroke="#fff" stroke-opacity=".6"/><circle cx="94" cy="94" r="85" fill="none" stroke="#4b463e" stroke-opacity=".5"/><circle cx="94" cy="94" r="22" fill="#26211c"/><circle cx="94" cy="94" r="20" fill="#8f897e"/><path d="M94 72V84M75 105L85.4 99M113 105L102.6 99" stroke="#17130f" stroke-width="6"/><circle cx="94" cy="94" r="11" fill="#e9e5dc" stroke="#3a342c"/><circle cx="94" cy="94" r="3" fill="#3a342c"/></symbol>
<symbol id="hf-tray" viewBox="0 0 600 222"><ellipse cx="300" cy="206" rx="296" ry="16" fill="url(#hf-tr5)" opacity=".75"/><path d="M34 0H566L597 166H3Z" fill="url(#hf-tr1)"/><path d="M34 0H566L567 6H33Z" fill="#000" opacity=".7"/><path d="M34 0L3 166M566 0L597 166" stroke="#a09a90" stroke-width="1.5" opacity=".7"/><ellipse cx="300" cy="95" rx="232" ry="68" fill="#000" opacity=".5"/><path d="M74 74V84A226 64 0 0 0 526 84V74Z" fill="url(#hf-tr3)"/><path d="M74 79A226 64 0 0 0 526 79" fill="none" stroke="#1a1714" stroke-width="5" stroke-dasharray="3.4 4.6"/><ellipse cx="300" cy="74" rx="226" ry="64" fill="url(#hf-tr3)"/><ellipse cx="300" cy="74" rx="214" ry="60" fill="#0d0b0a"/><ellipse cx="300" cy="73" rx="211" ry="58.5" fill="url(#hf-tr4)"/><g fill="none" stroke="#5b554e" stroke-opacity=".55"><ellipse cx="300" cy="73" rx="200" ry="55"/><ellipse cx="300" cy="73" rx="184" ry="50.5"/><ellipse cx="300" cy="73" rx="150" ry="41"/><ellipse cx="300" cy="73" rx="134" ry="36.6"/><ellipse cx="300" cy="73" rx="118" ry="32"/><ellipse cx="300" cy="73" rx="102" ry="27.8"/><ellipse cx="300" cy="73" rx="70" ry="19"/></g><ellipse cx="300" cy="73" rx="167" ry="45.6" fill="none" stroke="#7a3f08" stroke-width="5"/><g class="hf-glow"><ellipse cx="300" cy="73" rx="167" ry="45.6" fill="none" stroke="#ff9d1c" stroke-opacity=".35" stroke-width="15"/><ellipse cx="300" cy="73" rx="167" ry="45.6" fill="none" stroke="#ffc766" stroke-width="5"/></g><ellipse cx="300" cy="74" rx="26" ry="7.4" fill="#8d887e"/><path d="M291 72V60A9 3 0 0 1 309 60V72A9 3 0 0 1 291 72Z" fill="url(#hf-tr3)"/><ellipse cx="300" cy="60" rx="9" ry="3" fill="#f4f1ea"/><rect x="2" y="165" width="596" height="37" rx="3" fill="url(#hf-tr2)"/><path d="M4 166.5H596" stroke="#fff"/><path d="M250 185A50 13 0 0 1 350 185Z" transform="translate(0 3)" fill="#6a655c"/><path d="M250 188H350" stroke="#fff" stroke-opacity=".7"/></symbol></defs></svg>`;
const SCREWS = '<span class="hf-screw hf-a" aria-hidden="true"></span><span class="hf-screw hf-b" aria-hidden="true"></span>';
const jewel = c => `<span class="hf-jewel ${c}" aria-hidden="true"></span>`;
const LAMP = { on: '', you: 'hf-calls', bad: 'hf-red', off: 'hf-dark' };
const pct2 = n => n.toFixed(2);

// ---- the two needles ----

// A face printed with a scale from 0 to max, whose needle goes 44 degrees to
// either side.
const at = (deg, r) => { const a = deg * Math.PI / 180; return `${(200 + r * Math.sin(a)).toFixed(1)} ${(300 - r * Math.cos(a)).toFixed(1)}`; };
const ticks = (n, from, to) => Array.from({ length: n + 1 }, (_, i) => { const d = -44 + 88 * i / n; return `M${at(d, from)}L${at(d, to)}`; }).join('');
const faces = {};
const face = (name, unit, max) => faces[name + max] ||= `<svg viewBox="0 0 400 236"><path class="hf-ln" d="M${at(-44, 219)}A219 219 0 0 1 ${at(44, 219)}${ticks(25, 219, 230)}" stroke-width="2"/><path class="hf-ln" d="${ticks(5, 216, 235)}" stroke-width="4"/><path class="hf-hot" d="M${at(26.4, 225)}A225 225 0 0 1 ${at(44, 225)}" stroke-width="11"/>${[0, 1, 2, 3, 4, 5].map(i => { const d = -44 + 17.6 * i; return `<text transform="translate(${at(d, 243)}) rotate(${d.toFixed(1)})">${max / 5 * i}</text>`; }).join('')}<text class="hf-nm" x="22" y="214">${name}</text><text class="hf-un" x="378" y="214">${unit}</text></svg>`;
const needle = (name, unit, max, value, how) => `<div class="hf-vu" aria-hidden="true"><div class="hf-face"></div>${face(name, unit, max)}<div class="hf-needle" style="transform:rotate(${pct2(-44 + 88 * Math.min(value / max, 1))}deg)"><i class="${how}"><b></b></i></div><div class="hf-hood"></div><div class="hf-pane"></div></div>`;

const LEGENDS = ['DVD', 'BD', '4K', 'MOVIE', 'TV', 'VERIFIED'];
const legends = on => `<ul class="hf-legs" aria-label="Disc">${LEGENDS.map(t => `<li class="${on?.includes(t) ? 'hf-on' : ''}" aria-hidden="${!on?.includes(t)}">${t}</li>`).join('')}</ul>`;
const head = x => `<div class="hf-head"><h2>${esc(x.name)}</h2><span class="hf-model">${esc(x.model)}</span><span class="hf-lamp">${jewel(x.phase ? 'hf-green' : LAMP[x.led])}${esc(x.lamp)}</span></div>`;

// amp is a drive with a disc it reads, or one it has just finished.
const amp = x => {
  const { v } = x, done = doneAt(v), seek = v.kind === 'load' || v.kind === 'find', live = v.kind === 'read';
  const speed = live ? x.speed / 1e6 : 0, max = speed > 50 ? 100 : v.on?.includes('DVD') ? 20 : 50, pct = seek ? 0 : v.pct ?? 0;
  return `<div class="hf-bay" data-key="${esc(x.key)}"><section class="hf-unit hf-amp ${x.phase ? 'hf-ended' : ''}" aria-label="${esc(x.name)}">${SCREWS}${head(x)}
    <div class="hf-lit hf-pair"><div>${needle('Speed', 'MB/s', max, speed, seek ? 'hf-seek' : live && speed ? 'hf-shiver' : '')}<p class="hf-read">${live && speed ? `<span class="sr">Speed </span>${speed.toFixed(1)} MB/s` : '&nbsp;'}</p></div>
      ${legends(v.on)}
      <div${progress(`Progress of ${v.title}`, v.pct)}>${needle('Progress', '%', 100, pct, seek ? 'hf-seek hf-late' : live ? 'hf-creep' : '')}<p class="hf-read">${v.pct == null ? '&nbsp;' : whole(v.pct) + '%'}</p></div></div>
    <div class="hf-info"><div class="hf-now ${v.kind === 'label' ? 'hf-amber' : 'hf-lit'} ${v.tone === 'bad' ? 'hf-off' : ''}"><p class="hf-word">${esc(v.word)}</p><h3>${esc(v.title)}</h3>${setDots(x.set)}${said(v, 'hf-q')}${done && live ? `<p class="hf-eta"><b>${esc(done[0])}</b><span>${esc(done[1])}</span></p>` : ''}</div>
      ${x.j ? `<div class="hf-bank">${x.buttons}${x.cancel}</div>` : `<div class="hf-keys">${selector(x)}<div class="hf-bank">${x.rip}${x.eject}</div></div>`}</div>
    ${x.list ? `<div class="hf-lit hf-list">${x.list}</div>` : ''}</section></div>`;
};

// ---- a drive that has nothing to read ----

// selector is what happens with the next disc, with a knob that points at it.
const selector = x => { const i = (x.mode.split(' selected')[0].match(/<option/g) || []).length - 1, n = x.mode.match(/<option/g).length; return `<div class="hf-sel"><span class="hf-knob" aria-hidden="true"><i style="transform:rotate(${n < 2 ? 0 : -45 + 90 * i / (n - 1)}deg)"></i></span>${x.mode}</div>`; };
const TRAY = '<svg class="hf-out" viewBox="0 0 600 222"><use href="#hf-tray"/></svg>';
const deck = x => {
  const { v } = x, on = x.open && !x.d.last_error, keys = x.rip + x.eject;
  return `<div class="hf-bay" data-key="${esc(x.key)}"><section class="hf-unit hf-deck" aria-label="${esc(x.name)}">${SCREWS}${head(x)}
    <div class="hf-ask"><div class="hf-say ${on ? 'hf-amber' : 'hf-lit'} ${v.tone === 'bad' ? 'hf-off' : ''}"><p class="hf-word">${esc(v.word)}</p><h3>${esc(v.title)}</h3>${setDots(x.set)}${said(v)}</div>
      <div class="hf-keys">${selector(x)}${keys ? `<div class="hf-bank">${keys}</div>` : ''}${x.sets.replace('class="end"', 'class="hf-link"')}</div></div>
    <div class="hf-tray ${on ? '' : 'hf-shut'} ${on && x.slides ? 'hf-slides' : ''}" aria-hidden="true"><div class="hf-slot"></div>${on ? TRAY : '<div class="hf-lid"></div>'}</div></section></div>`;
};

// ---- what is being finished ----

// The tape goes from one spool to the other as the disc is copied.
const FULL = 7674, HUB = 890;
const pack = (x, share) => { const r = Math.sqrt(HUB + share * (FULL - HUB)); return `<circle cx="${x}" cy="104" r="${(r + 1.5).toFixed(1)}" fill="#120a05"/><circle cx="${x}" cy="104" r="${r.toFixed(1)}" fill="url(#hf-pk)"/>${[.35, .6, .85].map(q => `<circle cx="${x}" cy="104" r="${(30 + (r - 30) * q).toFixed(1)}" fill="none" stroke="#8a5a38" stroke-opacity=".35"/>`).join('')}`; };
const guide = x => `<circle cx="${x}" cy="205" r="13" fill="#15110f"/><circle cx="${x}" cy="205" r="9" fill="url(#hf-al)"/><circle cx="${x}" cy="205" r="2.6" fill="#2b2621"/>`;
const reel = r => {
  const { v } = r, p = v.pct == null ? .5 : v.pct / 100, n = whole(v.pct), still = v.kind === 'queue' || v.kind === 'bad';
  return `<div class="hf-bay" data-key="${esc(r.key)}"><section class="hf-unit hf-reel" aria-label="Finishing ${esc(v.title)}">${SCREWS}<div class="hf-head"><h2>Finishing</h2>${r.retitle ? `<span class="hf-bank">${r.retitle}</span>` : ''}</div>
    <div class="hf-spools ${still ? 'hf-still' : ''}"${progress(`${v.word.toLowerCase()} ${v.title}`, v.pct)}><svg aria-hidden="true" viewBox="0 0 420 236"><circle cx="108" cy="108" r="95" opacity=".5"/><circle cx="312" cy="108" r="95" opacity=".5"/><circle cx="108" cy="104" r="92" fill="#1a1715"/><circle cx="312" cy="104" r="92" fill="#1a1715"/>${pack(108, 1 - p)}${pack(312, p)}<path d="M50.6 104L31 204A9 9 0 0 0 40 214H380A9 9 0 0 0 389 204L381.9 104" fill="none" stroke="#6d4226" stroke-width="3.4"/></svg>
      <svg class="hf-sp hf-l" aria-hidden="true"><use href="#hf-spool"/></svg><svg class="hf-sp hf-r" aria-hidden="true"><use href="#hf-spool"/></svg>
      <svg aria-hidden="true" viewBox="0 0 420 236">${guide(40)}${guide(380)}<rect x="128" y="193" width="164" height="42" rx="6" opacity=".55"/><rect x="128" y="190" width="164" height="42" rx="6" fill="url(#hf-hd)"/></svg><div class="hf-ctr" aria-hidden="true">${(n == null ? '---' : String(n).padStart(2, '0') + '%').split('').map(c => `<span>${c}</span>`).join('')}</div></div>
    <div class="hf-lit hf-cop"><p class="hf-word">${esc(v.word)}</p><h3><a href="${r.href}">${esc(v.title)}</a></h3>${said(v)}${r.pending ? `<p>${esc(r.pending)}</p>` : ''}${r.list}</div></section></div>`;
};

// ---- the page ----

// tuner is the headline. The dial has the length of what is ripped above the
// line and how much of it is done below.
const tuner = m => {
  const reads = m.drives.filter(x => !x.phase && x.v.kind === 'read' && x.v.pct != null), one = reads.length === 1 && reads[0];
  const run = one ? picksOf(one.j).reduce((n, p) => n + (p.title.duration || 0), 0) / 1e9 : 0, left = p => `left:${pct2(p)}%`, out = ['<i class="hf-rail"></i>'];
  const step = run > 21600 ? 1800 : run > 10800 ? 600 : 300, every = run > 21600 ? 7200 : run > 10800 ? 3600 : 1800;
  for (let t = 0; run && t <= run; t += step) { const p = t * 100 / run, big = t % every === 0; out.push(`<i class="${big ? 'hf-t1' : 'hf-t2'}" style="${left(p)}"></i>`); if (big) out.push(`<span class="hf-hr" style="${left(p)}">${Math.floor(t / 3600)}:${String(t % 3600 / 60).padStart(2, '0')}</span>`); }
  for (let p = 0; p <= 100; p += 2.5) { const big = p % 25 === 0; out.push(`<i class="${big ? 'hf-p1' : 'hf-p2'}" style="${left(p)}"></i>`); if (big) out.push(`<span class="hf-pc" style="${left(p)}">${p}%</span>`); }
  return `<section class="hf-unit hf-tuner" data-key="tuner">${SCREWS}<div class="hf-lit hf-dial ${reads.length ? '' : 'hf-rest'}"><h1>${esc(m.head.h)}</h1>${m.head.p ? `<p class="hf-sub">${esc(m.head.p)}</p>` : ''}${m.head.action ? `<div class="actions">${m.head.action}</div>` : ''}
    <div class="hf-scale ${run ? '' : 'hf-short'}" aria-hidden="true">${out.join('')}${reads.map(x => `<div class="hf-ptr" data-key="p${esc(x.key)}" style="transform:translateX(${pct2(x.v.pct)}%)"><b></b></div>`).join('')}</div></div>
    <span class="hf-knob" aria-hidden="true"><i style="transform:rotate(${((reads[0]?.v.pct ?? 0) * 2.7 - 135).toFixed(0)}deg)"></i></span></section>`;
};
const television = x => `<div class="hf-bay hf-tvbay" data-key="tv"><figure><div class="hf-handle" aria-hidden="true"></div><div class="hf-set"><div class="hf-mask"><div class="hf-crt"><div class="tv">${liveImg(x)}</div></div><div class="hf-ctl" aria-hidden="true"><span class="hf-knob"><i style="transform:rotate(-52deg)"></i></span><span class="hf-knob"><i style="transform:rotate(24deg)"></i></span><span class="hf-grille"></span></div></div><figcaption>${esc(x.caption)}</figcaption>${x.choice}</div></figure></div>`;

const paper = (key, title, more, body) => `<section class="hf-paper" data-key="${key}"><div class="hf-rh"><h2>${title}</h2>${more}</div><div class="hf-stripes" aria-hidden="true"></div>${body}</section>`;
const recent = m => paper('recent', 'Recent', m.recent.length ? '<a href="#/discs">View all</a>' : '', m.recent.length ? `<ul class="hf-rec">${m.recent.map(r => `<li data-key="${esc(r.key)}">${art(r.job, r.title)}<div><h3><a href="${r.href}">${esc(r.title)}</a></h3><p class="${r.mark}">${esc(r.note)}</p><p>${esc(r.when)}</p></div></li>`).join('')}</ul>` : '<p>No discs yet</p>');

export const home = m => {
  const tv = m.screen?.job ? television(m.screen) : '', rows = [];
  // The drives stay in their order. Those that read are as wide as the page,
  // the others stand next to what is being finished.
  let reels = m.finishing.map(reel).join('');
  for (const x of m.drives) {
    if (x.j || x.phase && !x.open) rows.push({ html: amp(x) });
    else if (rows.at(-1)?.decks) rows.at(-1).decks += deck(x);
    else { rows.push({ decks: deck(x), reels, n: rows.length }); reels = ''; }
  }
  return `<div class="hf-page" data-key="now">${DEFS}
    <div class="hf-row ${tv ? '' : 'hf-one'}" data-key="top"><div class="hf-bay" data-key="tune">${tuner(m)}</div>${tv}</div>
    ${rows.map(r => r.html || `<div class="hf-row ${r.reels ? '' : 'hf-one'}" data-key="row${r.n}"><div class="hf-col">${r.decks}</div>${r.reels ? `<div class="hf-col">${r.reels}</div>` : ''}</div>`).join('')}
    ${reels ? `<div class="hf-row hf-even" data-key="reels">${reels}</div>` : ''}
    <div class="hf-row hf-low ${m.needs.length || m.update ? '' : 'hf-one'}" data-key="low">${recent(m)}${m.needs.length || m.update ? `<div class="hf-col" data-key="side">${asks(m, 'hf-needs', ask, jewel('hf-red'))}${m.update ? `<div class="hf-paper" data-key="up">${m.update}</div>` : ''}</div>` : ''}</div>
    <p class="hf-foot" data-key="version">${esc(m.version)}</p></div>`;
};

// ---- the shelf ----

const WARN = '<svg class="hf-ic" aria-hidden="true" viewBox="0 0 20 18" width="20" height="18"><path d="M10 0L20 18H0Z" fill="currentColor"/><path class="hf-in" d="M10 6V11.5M10 13.5V15.8" stroke-width="2.2"/></svg>';
const FAIL = '<svg class="hf-ic" aria-hidden="true" viewBox="0 0 20 20" width="19" height="19"><path d="M6 0H14L20 6V14L14 20H6L0 14V6Z" fill="currentColor"/><path class="hf-in" d="M6 6L14 14M14 6L6 14" stroke-width="2.4"/></svg>';
const mark = r => r.cls === 'bad' ? FAIL : r.cls ? WARN : '';
const FLAG = { you: 'Needs attention', care: 'Check', bad: 'Failed' };
const sleeve = r => `<span class="hf-slv"><span class="hf-inner"></span>${art(r.job, r.name)}</span>`;
const pulled = r => `<aside class="hf-bay hf-pull" data-key="pull" data-picked="${esc(r.key)}" aria-label="Selected disc" aria-live="polite">
    <div class="hf-stage" aria-hidden="true"><div class="hf-disc ${r.live ? 'hf-on' : ''}"><svg viewBox="0 0 300 300"><g fill="none" stroke="#000"><circle cx="150" cy="150" r="119" stroke-width="3"/><circle cx="150" cy="150" r="89" stroke-width="3"/><circle cx="150" cy="150" r="138" stroke-width="2"/><circle cx="150" cy="150" r="62" stroke-width="7" stroke="#161312"/></g></svg><svg class="hf-lb" viewBox="0 0 300 300"><circle cx="150" cy="150" r="52" fill="#c65a1c"/><path d="M98 150A52 52 0 0 1 202 150Z" fill="#dc9a2c"/><circle cx="150" cy="150" r="5" fill="#0b0a0a"/><path d="M150 7V29" stroke="#fff" stroke-opacity=".16" stroke-width="3"/></svg></div>${sleeve(r)}</div>
    <div class="hf-paper hf-notes"><h2><a href="${r.href}">${esc(r.name)}</a></h2><p class="hf-st ${r.cls ? 'hf-bad' : ''}">${mark(r)}${esc(r.text)}</p><div class="hf-stripes" aria-hidden="true"></div>
      <div class="hf-facts"><dl>${facts(r).map(([k, x]) => `<div><dt>${k}</dt><dd>${esc(x)}</dd></div>`).join('')}</dl>${r.chips.length ? `<ul class="hf-chips">${r.chips.map(c => `<li>${c.gone ? `<span>${esc(c.name)}</span>` : `<a href="${c.href}">${esc(c.name)}</a>`}</li>`).join('')}</ul>` : ''}<div class="hf-bank"><a href="${r.href}">Details</a>${r.clear}</div></div></div></aside>`;
const card = (r, pick) => `<li class="${r.cls ? 'hf-' + r.cls : ''} ${r.live ? 'hf-live' : ''}" data-key="${esc(r.key)}"><a class="hf-lp" href="${r.href}" data-pick="${esc(r.key)}"${r.key === pick ? ' aria-current="true"' : ''}><span class="hf-well">${sleeve(r)}${r.cls ? `<span class="hf-flag" aria-hidden="true">${mark(r)}${FLAG[r.cls]}</span>` : ''}</span><span class="hf-tab"><b>${esc(r.name)}</b><span class="hf-n">${esc(r.text)}</span></span></a></li>`;
export const shelf = m => `<div class="hf-page" data-key="discs">${DEFS}
    <div class="hf-bay" data-key="pre"><section class="hf-unit hf-pre">${SCREWS}<div class="hf-lit hf-title"><h1>Shelf</h1>${m.stats ? `<p>${m.stats}</p>` : ''}</div>${m.tabs}${m.show}<div class="hf-find">${m.find}</div>${m.bulk}</section></div>
    ${m.none ? `<div class="hf-paper hf-none" data-key="none">${m.none}</div>` : `<div class="hf-rack" data-key="rack">${m.pick ? pulled(m.pick) : ''}<div class="hf-cub"><ul class="hf-rows" aria-label="Discs">${m.rows.map(r => card(r, m.pick?.key)).join('')}</ul></div></div>`}
    ${m.more ? `<div class="hf-more" data-key="more">${m.more}</div>` : ''}</div>`;
