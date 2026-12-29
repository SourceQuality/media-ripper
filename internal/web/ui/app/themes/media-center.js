// Media center, 2008: cases that stand on a floor that shines, and the shelf as
// covers to go through.
import { esc, fmtSpeed } from '../lib.js';
import { art } from '../art.js';
import { liveImg } from '../pictures.js';
import { calm } from '../lcd.js';
import { asks, ask, doneAt, whole, said, setDots, progress, facts, rolled } from './parts.js';

const MARK = { done: 'M4.5 10.5l4 4 7-9', you: 'M10 4v7.5M10 15.7v.1', bad: 'M6 6l8 8M14 6l-8 8', other: 'M6 10h8', part: 'M10 2.5a7.5 7.5 0 0 1 0 15z', live: 'M10 10h.1' };
const badge = (kind, cls = 'mc-mk') => `<span class="${cls} mc-${kind}" aria-hidden="true"><svg viewBox="0 0 20 20"><path d="${MARK[kind]}"/></svg></span>`;
// Beads of light that go round while a disc is looked at.
const RING = `<span class="mc-ring">${[...Array(12)].map((_, i) => { const a = i * Math.PI / 6; return `<i class="mc-bead" style="left:${(60 * Math.sin(a)).toFixed(1)}px;top:${(-60 * Math.cos(a)).toFixed(1)}px"><i style="animation-delay:${(i * .15 - 1.8).toFixed(2)}s"></i></i>`; }).join('')}</span>`;
const seeks = v => v.kind === 'load' || v.kind === 'find';
const opened = x => x.open && !x.d.last_error;

// box is the case a disc came in, standing on a floor that shines.
const box = (j, title, { seek, right, more = '', style = '' } = {}) => {
  const face = j && !seek ? art(j, title) : seek ? RING : '<i class="mc-disc"></i>', none = j && !seek ? '' : 'mc-none', spine = `<span class="mc-spine">${j && !seek ? art(j, title) : ''}</span>`;
  return `<div class="mc-box" aria-hidden="true"${style ? ` style="${style}"` : ''}><i class="mc-shade"></i><div class="mc-turn ${right ? 'mc-r' : ''}"><div class="mc-mirror">${spine}<div class="mc-face ${none}">${face}</div></div><div class="mc-lift">${spine}<div class="mc-face ${none}">${face}<i class="mc-gloss"></i></div>${more}</div></div></div>`;
};
const head = x => `<div class="mc-dh"><h2>${esc(x.name)}</h2><span class="mc-lamp mc-l-${x.led}"><i></i>${esc(x.lamp)}</span></div><p class="mc-model">${esc(x.model)}</p>`;
const tone = (x, v = x.v) => v.tone === 'you' && !x.phase ? 'mc-you' : v.tone === 'bad' ? 'mc-red' : v.pct != null || seeks(v) || x.phase ? 'mc-on' : '';
const legends = v => { const on = (v.on || []).filter(Boolean); return `<ul class="mc-legends" aria-label="Disc">${on.map(l => `<li>${l}</li>`).join('')}</ul>`; };
const bar = v => v.pct == null ? '' : `<div class="mc-cap"${progress(v.title, v.pct)}><i class="mc-fill" style="width:${v.pct}%"><i class="mc-shine"></i></i></div>`;
const acts = x => { const all = x.j ? x.buttons + x.cancel : [x.mode, x.rip, x.eject, x.sets].filter(Boolean).join(''); return all ? `<div class="mc-acts">${all}</div>` : ''; };
const when = x => { const done = x.v.kind === 'read' && doneAt(x.v); return done || x.speed ? `<p class="mc-when">${done ? `<b>${esc(done[0])}</b><span>${esc(done[1])}</span><br>` : ''}${x.speed ? `<span class="mc-soft">${esc(fmtSpeed(x.speed))}</span>` : ''}</p>` : ''; };
const TICK = badge('done', 'mc-bang mc-tick');

const main = x => {
  const { v } = x, j = x.j || x.ended, lines = v.lines.filter(Boolean), reads = v.pct != null, rest = reads ? lines.slice(1) : lines.slice(1);
  return `<section class="mc-top" aria-label="${esc(x.name)}" data-key="top-${esc(x.key)}"><div class="mc-stood">${box(j, v.title, { seek: seeks(v), more: x.phase === 'complete' || v.kind === 'done' ? TICK : '' })}<div class="mc-under-base"></div></div>
    <div class="mc-facts"><div class="mc-dh"><h2>${esc(x.name)}</h2><span class="mc-lamp mc-l-${x.led}"><i></i>${esc(x.lamp)}</span></div><p class="mc-model">${esc(x.model)}</p><p class="mc-word ${tone(x)}">${esc(v.word)}</p><h3 class="mc-title ${v.title.length > 22 ? 'mc-long' : ''}">${esc(v.title)}</h3>${legends(v)}<div class="mc-match">${setDots(x.set)}${rest.map(l => `<p>${esc(l)}</p>`).join('')}</div>
      ${reads ? `<div class="mc-nums"><p class="mc-pct">${whole(v.pct)}<span>%</span></p>${when(x)}</div>${bar(v)}` : ''}${lines[0] ? `<p class="mc-state">${esc(lines[0])}</p>` : ''}${x.list}<div class="mc-under-base">${acts(x)}</div></div></section>`;
};
const live = m => { const x = m.screen; return x?.job ? `<div class="mc-live" data-key="live"><div class="mc-turn"><figure class="tv">${liveImg(x)}<i class="mc-gl" aria-hidden="true"></i><figcaption>${esc(x.caption)}</figcaption></figure>${x.url ? `<img class="mc-echo" src="${esc(x.url)}" alt="" aria-hidden="true">` : ''}</div>${x.choice}</div>` : ''; };

// Another drive: the case of its disc, or a jewel case that waits for one.
const other = x => {
  const { v } = x, j = x.j || x.ended, lines = v.lines.filter(Boolean), open = opened(x) && !j;
  if (j && !seeks(v)) return `<section class="mc-bottom mc-job" aria-label="${esc(x.name)}" data-key="${esc(x.key)}">${head(x)}<div class="mc-stand">${box(j, v.title, { more: x.phase === 'complete' ? TICK : '' })}<div class="mc-say"><p class="mc-word ${tone(x)}">${esc(v.word)}</p><h3 class="mc-nm">${esc(v.title)}</h3>${v.pct == null ? '' : `<p class="mc-pct">${whole(v.pct)}<span>%</span></p>`}</div></div>${bar(v)}<div class="mc-lines">${when(x)}${legends(v)}${setDots(x.set)}${lines.map((l, i) => `<p${i ? ' class="mc-soft"' : ''}>${esc(l)}</p>`).join('')}</div>${x.list}${acts(x)}</section>`;
  const cover = x.cover || x.ended, lid = cover ? art(cover, v.title) : '<i class="mc-disc"></i>';
  return `<section class="mc-bottom" aria-label="${esc(x.name)}" data-key="${esc(x.key)}">${head(x)}<div class="mc-jewel ${open ? 'mc-wait' : seeks(v) ? 'mc-seek' : ''}"><div class="mc-tray mc-rt" aria-hidden="true"><div class="mc-well"><i class="mc-hub"></i></div></div><div class="mc-lid mc-rl" aria-hidden="true">${lid}</div><div class="mc-tray"><div class="mc-well">${open ? '<i class="mc-slip" aria-hidden="true"></i>' : ''}${seeks(v) ? RING : '<i class="mc-hub" aria-hidden="true"></i>'}<p class="mc-word">${esc(v.word)}</p><h3 class="mc-ask ${v.title.length > 13 ? 'mc-long' : ''}">${esc(v.title)}</h3></div></div><div class="mc-lid" aria-hidden="true">${lid}</div></div>
    <div class="mc-under-base">${lines.map((l, i) => `<p class="${i ? 'mc-soft' : 'mc-want'}">${esc(l)}</p>`).join('')}${acts(x)}</div></section>`;
};

const finishing = (r, i) => `<section class="mc-fin" aria-label="Finishing ${esc(r.v.title)}" data-key="${esc(r.key)}">${i ? '' : '<div class="mc-hd"><h2>Finishing</h2></div>'}<div class="mc-stand">${box(r.j, r.v.title)}<div class="mc-say"><p class="mc-word ${tone(r)}">${esc(r.v.word)}</p>${r.v.pct == null ? '' : `<p class="mc-pct">${whole(r.v.pct)}<span>%</span></p>`}</div></div>${bar(r.v)}<h3 class="mc-nm"><a href="${r.href}">${esc(r.v.title)}</a></h3>${said(r.v, 'mc-soft')}${r.pending ? `<p class="mc-soft">${esc(r.pending)}</p>` : ''}${r.list}${r.retitle}</section>`;

// ---- covers side by side, the chosen one in front ----

const cover = (tag, attrs, inner, { o, big, ring, left = 0, right = 0 }) => {
  // A row that is longer on one side moves over by half of that.
  const a = Math.abs(o), s = Math.sign(o), near = Math.min(left, 1) - Math.min(right, 1), step = Math.max(0, left - 1) - Math.max(0, right - 1), out = ring && a > 6 || a > 7;
  return `<${tag} class="mc-cover" ${attrs} style="transform:translateX(calc(${s} * (var(--near) + ${Math.max(0, a - 1)} * var(--step)) + ${near / 2} * var(--near) + ${step / 2} * var(--step))) translateZ(${a ? big ? -110 : -70 : 0}px) rotateY(${s * (big ? -65 : -62)}deg);z-index:${40 - a}${out ? ';opacity:0;visibility:hidden' : ''}"><span class="mc-under">${inner}</span><span class="mc-pic">${inner}<i class="mc-gloss"></i><i class="mc-veil" style="opacity:${a ? big ? Math.min(.62, .22 + a * .07).toFixed(2) : .34 : 0}"></i></span>`;
};
let front = null;
export const actions = { cover: b => { front = b.dataset.id; } };

export const home = m => {
  const busy = x => x.j || x.phase, first = m.drives.find(x => x.v.kind === 'read') || m.drives.find(busy) || m.drives.find(x => x.d.status === 'not-ready') || m.drives.find(opened) || m.drives[0], rest = m.drives.filter(x => x !== first), tv = live(m), side = tv || rest.length;
  const n = m.head.h.length - 8, at = Math.max(0, m.recent.findIndex(r => r.key === front)), size = n < 14 ? [92, 11.6] : n < 20 ? [72, 10.4] : [58, 9.6], less = m.finishing.length || m.needs.length || m.update;
  return `<div class="mc-page mc-pd" data-key="now"><div class="mc-hero" data-key="hero"><div class="mc-room" aria-hidden="true"><span class="mc-ghost">drives</span><i class="mc-floor"></i></div><div class="mc-in mc-cols ${side ? '' : 'mc-one'}">
    <div class="mc-main" data-key="main"><h1 style="font-size:min(${size[0]}px,${size[1]}vw)">${esc(m.head.h)}</h1>${m.head.p ? `<p class="mc-sub">${esc(m.head.p)}</p>` : ''}${m.head.action ? `<div class="mc-acts">${m.head.action}</div>` : ''}${first ? main(first) : ''}</div>
    ${side ? `<div class="mc-side" data-key="side">${tv}${rest.map(other).join('')}</div>` : ''}</div></div>
    <div class="mc-rest" data-key="rest"><div class="mc-room" aria-hidden="true"><span class="mc-ghost">recent</span><i class="mc-floor"></i></div><div class="mc-in mc-three ${m.finishing.length ? '' : 'mc-nofin'} ${less ? '' : 'mc-one'}">
      ${m.finishing.length ? `<div class="mc-fins" data-key="fin">${m.finishing.map(finishing).join('')}</div>` : ''}
      <section class="mc-recent" aria-label="Recent" data-key="recent">${m.recent.length ? rolled('mc-hd', `<div class="mc-flow mc-mini" style="--n:${m.recent.length}" aria-hidden="true" data-key="flow">${m.recent.map((r, i) => `${cover('button', `type="button" tabindex="-1" data-do="cover" data-id="${esc(r.key)}" data-key="${esc(r.key)}"`, art(r.job, r.title), { o: i - at, left: at, right: m.recent.length - 1 - at })}</button>`).join('')}</div>
        <ul class="mc-rows" data-key="rows">${m.recent.map((r, i) => `<li data-key="${esc(r.key)}"><a class="${i === at ? 'mc-cur' : ''}" href="${r.href}"><b>${esc(r.title)}</b><span class="mc-sm ${r.mark ? 'mc-you' : ''}">${esc(r.note)}</span><time>${esc(r.when)}</time></a></li>`).join('')}</ul>`) : '<div class="mc-hd"><h2>Recent</h2></div><p class="mc-soft">No discs yet</p>'}</section>
      ${m.needs.length || m.update ? `<div class="mc-ends" data-key="ends">${asks(m, 'mc-need', x => `<div class="mc-stand">${x.job ? box(x.job, x.what, { right: true, style: '--turn:-26deg', more: badge('you', 'mc-bang') }) : ''}<div class="mc-say">${ask(x)}</div></div>`)}${m.update ? `<div class="mc-up" data-key="up">${m.update}</div>` : ''}</div>` : ''}</div></div>
    <footer class="mc-in mc-foot" data-key="version">${esc(m.version)}</footer></div>`;
};

// ---- the shelf ----

// The slider and the arrow keys turn the covers. A disc chosen in the list
// below brings them back into view.
const rows = () => [...document.querySelectorAll('.mc-list a[data-pick]')];
document.addEventListener('input', e => { if (e.target.matches?.('.mc-slide input')) rows()[e.target.value - 1]?.click(); });
document.addEventListener('keydown', e => {
  const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
  if (!d || !e.target.closest?.('.mc-big') || e.metaKey || e.ctrlKey || e.altKey) return;
  e.preventDefault();
  const all = rows(), at = all.findIndex(a => a.getAttribute('aria-current')), to = all[(at + d + all.length) % all.length];
  to?.click();
  document.querySelector('.mc-big [aria-current]')?.focus({ preventScroll: true });
});
document.addEventListener('click', e => {
  const flow = e.target.closest?.('.mc-list a[data-pick]') && document.querySelector('.mc-big');
  if (e.isTrusted && flow && flow.getBoundingClientRect().bottom < 160) flow.scrollIntoView({ block: 'center', behavior: calm() ? 'auto' : 'smooth' });
});

const kind = r => r.cls === 'you' ? 'you' : r.cls === 'bad' ? 'bad' : r.live ? 'live' : r.cls === 'care' ? 'part' : /^Saved|not ripped|[Ss]kipped/.test(r.text) ? 'other' : 'done';
const chips = r => r.chips.map(x => x.gone ? `<span class="mc-chip">${esc(x.name)}</span>` : `<a class="mc-chip" href="${x.href}">${esc(x.name)}</a>`).join('');
const pic = r => r.job?.identity?.tmdb_id || r.job?.identity?.tvdb_id ? art(r.job, r.name) : '<i class="mc-disc"></i>';

export const shelf = m => {
  const c = m.pick, n = m.rows.length, at = c ? Math.max(0, m.rows.findIndex(r => r.key === c.key)) : 0, ring = n >= 9, half = Math.floor(n / 2), off = i => ring ? ((i - at + half) % n + n) % n - half : i - at;
  const go = (i, text) => { const r = m.rows[ring ? (i + n) % n : i]; return r ? `<a class="btn" href="${r.href}" data-pick="${esc(r.key)}">${text}</a>` : `<span class="btn mc-end">${text}</span>`; };
  return `<div class="mc-page mc-ps" data-key="discs"><div class="mc-room" aria-hidden="true"><span class="mc-ghost">shelf</span><i class="mc-floor"></i></div>
    <div class="mc-in" data-key="top"><div class="mc-headline"><h1>Shelf</h1>${m.tabs}</div>${m.stats ? `<p class="mc-stats">${m.stats}</p>` : ''}<div class="mc-tool">${m.show}${m.find}</div>${m.bulk}</div>
    ${m.none ? `<div class="mc-in mc-nothing" data-key="none">${m.none}</div>` : `<div class="mc-flow mc-big" role="group" aria-label="Covers" data-key="flow">${m.rows.map((r, i) => [r, off(i)]).filter(([, o]) => Math.abs(o) < 9).map(([r, o]) => `${cover('a', `href="${r.href}" data-pick="${esc(r.key)}" data-key="${esc(r.key)}" aria-label="${esc(r.name)}" ${o ? 'tabindex="-1"' : 'aria-current="true"'}`, pic(r), { o, big: true, ring })}${r.cls === 'you' || r.cls === 'bad' ? badge(r.cls, 'mc-flag') : ''}</a>`).join('')}</div>
    ${c ? `<div class="mc-in mc-about" data-key="about" data-picked="${esc(c.key)}"><div class="mc-chosen" aria-live="polite"><h2><a href="${c.href}">${esc(c.name)}</a></h2><p class="mc-note">${badge(kind(c))}${esc(c.text)}${chips(c)}</p><ul class="mc-facts">${facts(c).map(([, t]) => `<li>${esc(t)}</li>`).join('')}</ul><div class="mc-acts"><a class="btn" href="${c.href}">Details</a>${c.clear}</div></div>
      ${n > 1 ? `<div class="mc-turner">${go(at - 1, 'Previous')}<label class="mc-slide"><span class="mc-ends"><span>Position</span><output>${at + 1} of ${n}</output></span><input type="range" aria-label="Position" min="1" max="${n}" step="1" value="${at + 1}" aria-valuetext="${esc(c.name)}"></label>${go(at + 1, 'Next')}</div>` : ''}</div>` : ''}
    <div class="mc-in" data-key="list"><div class="mc-cols" aria-hidden="true"><span>Name</span><span>Status</span><span>Disc</span><span>Size</span><span>Date</span></div><ul class="mc-list">${m.rows.map(r => `<li data-key="${esc(r.key)}"><a class="mc-nm" href="${r.href}" data-pick="${esc(r.key)}"${c && r.key === c.key ? ' aria-current="true"' : ''}>${esc(r.name)}</a><span class="mc-st ${r.cls === 'you' || r.cls === 'bad' ? 'mc-hot' : ''}">${badge(kind(r))}<span>${esc(r.text)}</span>${chips(r)}</span><span class="mc-c">${esc(r.types || '')}</span><span class="mc-c">${esc(r.size || '')}</span><span class="mc-c">${esc(r.when || '')}</span></li>`).join('')}</ul>${m.more ? `<div class="mc-more">${m.more}</div>` : ''}</div>`}</div>`;
};
