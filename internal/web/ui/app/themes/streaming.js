// Streaming, today: what is in the drive fills the top of the page, and the
// shelf is a wall of posters.
import { esc, fmtSpeed } from '../lib.js';
import { art } from '../art.js';
import { liveImg } from '../pictures.js';
import { calm } from '../lcd.js';
import { asks, ask, doneAt, whole, said, setDots, progress } from './parts.js';

const EQ = '<span class="st-eq" aria-hidden="true"><i></i><i></i><i></i></span>';
const BLANK = '<svg class="st-disc" aria-hidden="true" viewBox="0 0 900 312" preserveAspectRatio="xMidYMid slice" fill="none" stroke="currentColor"><circle cx="560" cy="180" r="262" stroke-width="2"/><circle cx="560" cy="180" r="250" opacity=".5"/><circle cx="560" cy="180" r="205" opacity=".3"/><circle cx="560" cy="180" r="160" opacity=".3"/><circle cx="560" cy="180" r="98" opacity=".5"/><circle cx="560" cy="180" r="86" stroke-width="2"/><circle cx="560" cy="180" r="30" stroke-width="2"/></svg>';
const BONES = '<span class="st-bones" aria-hidden="true"><span class="st-sheen"></span></span>';
const TICK = '<svg class="st-ok" aria-hidden="true" viewBox="0 0 36 36" width="30" height="30"><circle class="st-o" cx="18" cy="18" r="15.5" pathLength="1" transform="rotate(180 18 18)"/><path class="st-k" d="M11 18.6l5 5 9.5-10.5" pathLength="1"/></svg>';
const SIGN = { you: 'M10 5v6M10 14v.6', bad: 'M6.8 6.8l6.4 6.4M13.2 6.8l-6.4 6.4' };
const sign = cls => SIGN[cls] ? `<svg aria-hidden="true" viewBox="0 0 20 20" width="20" height="20"><circle cx="10" cy="10" r="9" fill="currentColor"/><path d="${SIGN[cls]}" stroke="var(--page)" stroke-width="2.2" stroke-linecap="round"/></svg>` : '';
const seeks = v => v.kind === 'load' || v.kind === 'find';
const opened = x => x.open && !x.d.last_error;
const backdrop = (j, title, seek) => seek ? BONES : j ? art(j, title, 'backdrop') : BLANK;

const tone = x => x.v.tone === 'you' && !x.phase ? 'st-ask' : x.v.tone === 'bad' ? 'st-red' : '';
const word = x => `<span class="st-word ${tone(x)}">${x.v.kind === 'read' || x.v.kind === 'copy' || x.v.kind === 'join' ? EQ : ''}${esc(x.v.word)}</span>`;
const lamp = x => `<span class="st-lit"><i class="st-lamp st-l-${x.led}" aria-hidden="true"></i>${esc(x.lamp)}</span>`;
const tags = v => (v.on || []).filter(Boolean).map((l, i) => i ? `<span>${l.length < 4 ? l : l[0] + l.slice(1).toLowerCase()}</span>` : `<b>${l}</b>`).join('');
const track = v => v.pct == null ? '' : `<div class="st-track"${progress(v.title, v.pct)}><i style="width:${v.pct}%"></i></div>`;
const edge = v => v.pct == null ? '' : `<div class="st-edge"${progress(v.title, v.pct)}><i style="width:${v.pct}%"></i></div>`;
const acts = x => { const all = x.j ? x.buttons + x.cancel : [x.mode, x.rip, x.eject, x.sets].filter(Boolean).join(''); return all ? `<div class="st-acts">${all}</div>` : ''; };

const year = t => { const [, name, y] = /^(.+?)(?: (\(\d{4}\)))?$/.exec(t) || [null, t]; return `${esc(name)}${y ? ` <span class="st-yr">${y}</span>` : ''}`; };
const headline = (h, own) => { const [, does, what] = own && /^(Ripping|Scanning|Identifying|Loading|Copying|Waiting for) (?!disc$)(.+)$/.exec(h) || [null, '', h], n = what.replace(/ \(\d{4}\)$/, '').length; return `<h1 class="${n < 7 ? 'st-big' : n < 18 ? 'st-mid' : 'st-long'}">${does ? `<span class="st-verb">${esc(does)} </span>` : ''}${year(what)}</h1>`; };

// The main drive is the picture that everything else is over.
const stage = (m, x) => {
  if (!x) return `<div class="st-stage" data-key="stage"><div class="st-art" aria-hidden="true">${BLANK}</div><div class="st-hero"><div class="st-say">${headline(m.head.h)}${m.head.p ? `<p class="st-meta">${esc(m.head.p)}</p>` : ''}${m.head.action ? `<div class="st-acts">${m.head.action}</div>` : ''}</div></div></div>`;
  const { v } = x, j = x.j || x.ended, own = m.head.h.includes(v.title), lines = v.lines.filter(Boolean), done = v.kind === 'read' && doneAt(v), tv = m.screen?.job ? m.screen : null, over = x.phase === 'complete' || v.kind === 'done';
  return `<div class="st-stage" data-key="stage-${esc(x.key)}"><div class="st-art" aria-hidden="true">${backdrop(j, v.title, seeks(v))}</div><div class="st-hero"><div class="st-say">${headline(m.head.h, own)}${own ? '' : `<h2 class="st-of ${tone(x)}">${esc(v.title)}</h2>`}
      <p class="st-meta">${tv?.job.id === x.j?.id && tv ? '' : word(x)}${over ? TICK : ''}${tags(v)}</p>${setDots(x.set)}<div class="st-run">${v.pct == null ? '' : `<span>${whole(v.pct)}%</span>${track(v)}`}${m.head.p ? `<span class="st-hp">${esc(m.head.p)}</span>` : ''}</div>${m.head.action ? `<div class="st-acts">${m.head.action}</div>` : ''}${acts(x)}</div>
    ${tv ? `<figure class="st-still"><div class="st-pic tv">${liveImg(tv)}${tv.job.id === x.j?.id ? word(x) : ''}</div><figcaption>${esc(tv.caption)}</figcaption>${tv.choice}</figure>` : ''}</div>
    <section class="st-facts" aria-label="${esc(x.name)}"><div><h2>${esc(x.name)}</h2><p>${esc(x.model)}</p></div><div><b>${lamp(x)}</b>${x.speed ? `<p>${esc(fmtSpeed(x.speed))}</p>` : ''}</div><div><b><span>${esc(lines[0] || '')}</span></b>${lines.slice(1).map(l => `<p>${esc(l)}</p>`).join('')}</div>${done ? `<div><b><span>${esc(done[0])}</span></b><p>${esc(done[1])}</p></div>` : '<div></div>'}</section></div>${x.list ? `<div class="st-parts" data-key="parts">${x.list}</div>` : ''}`;
};

const other = x => {
  const { v } = x, j = x.j || x.ended, lines = v.lines.filter(Boolean), done = v.kind === 'read' && doneAt(v), cover = j || x.cover;
  return `<section aria-label="${esc(x.name)}" data-key="${esc(x.key)}"><div class="st-head"><h2>${esc(x.name)}</h2><p>${esc(x.model)}</p><span class="st-end">${lamp(x)}</span></div>
    <div class="st-scene st-open ${x.j ? 'st-has' : ''} ${tone(x)} ${opened(x) && !j ? 'st-ask' : ''} ${cover || seeks(v) ? '' : 'st-bare'}">${backdrop(cover, v.title, seeks(v))}${word(x)}<h3 class="${v.title.length > 18 ? 'st-lng' : ''}">${year(v.title)}</h3>${tags(v) ? `<p class="st-meta">${x.phase === 'complete' ? TICK : ''}${tags(v)}</p>` : ''}${setDots(x.set)}
      ${v.pct == null ? '' : `<div class="st-run"><span>${whole(v.pct)}%</span>${track(v)}${done ? `<span>${esc(done[0])}</span>` : ''}</div>`}${lines.map((l, i) => `<p class="${i || v.pct != null ? 'st-pips' : 'st-of'}">${esc(l)}</p>`).join('')}${x.speed ? `<p class="st-pips">${esc(fmtSpeed(x.speed))}${done ? `, ${esc(done[1])}` : ''}</p>` : ''}${x.list}${acts(x)}</div></section>`;
};
const finishing = (r, i) => `<section aria-label="Finishing ${esc(r.v.title)}" data-key="${esc(r.key)}">${i ? '' : '<div class="st-head"><h2>Finishing</h2></div>'}<div class="st-scene st-copy">${art(r.j, r.v.title, 'backdrop')}${word(r)}<div class="st-ttl"><h3><a href="${r.href}">${esc(r.v.title)}</a></h3>${r.v.pct == null ? '' : `<b>${whole(r.v.pct)}%</b>`}</div>${said(r.v)}${r.pending ? `<p>${esc(r.pending)}</p>` : ''}${r.list}${r.retitle}${edge(r.v)}</div></section>`;

export const actions = { rail: b => { const r = b.closest('section').querySelector('ul'); r.scrollBy({ left: b.dataset.by * r.clientWidth * .7, behavior: calm() ? 'auto' : 'smooth' }); } };
const step = (by, name, d) => `<button type="button" class="st-step" aria-label="${name}" data-do="rail" data-by="${by}"><svg aria-hidden="true" viewBox="0 0 12 20" width="11" height="18"><path d="${d}" fill="none" stroke="currentColor" stroke-width="2.2"/></svg></button>`;

export const home = m => {
  const busy = x => x.j || x.phase, main = m.drives.find(x => x.v.kind === 'read') || m.drives.find(busy) || m.drives.find(x => x.d.status === 'not-ready') || m.drives.find(opened) || m.drives[0], rest = m.drives.filter(x => x !== main), fin = m.finishing;
  return `<div class="st-page st-pd" data-key="now">${stage(m, main)}
    ${rest.length || fin.length ? `<div class="st-pair ${rest.length ? fin.length ? '' : 'st-one' : 'st-row'}" data-key="pair">${rest.length ? `<div data-key="rest">${rest.map(other).join('')}</div>` : ''}${fin.length ? `<div class="st-fins" data-key="fin">${fin.map(finishing).join('')}</div>` : ''}</div>` : ''}
    <section class="st-recent" aria-label="Recent" data-key="recent"><div class="st-head"><h2>Recent</h2>${m.recent.length ? `<span class="st-end"><a class="st-lnk" href="#/discs">View all</a></span>${step(-1, 'Scroll back', 'M10 2l-8 8 8 8')}${step(1, 'Scroll forward', 'M2 2l8 8-8 8')}` : ''}</div>${m.recent.length ? `<ul class="st-rail" data-key="rail">${m.recent.map(r => `<li data-key="${esc(r.key)}"><a href="${r.href}"><span class="st-shot">${art(r.job, r.title, 'backdrop')}</span><strong>${esc(r.title)}</strong><span class="st-sub ${r.mark ? 'st-ask' : ''}">${esc(r.note)}</span><span class="st-sub">${esc(r.when)}</span></a></li>`).join('')}</ul>` : '<p class="st-nil">No discs yet</p>'}</section>
    ${asks(m, 'st-need', n => `<div class="st-scene st-fix ${n.job ? '' : 'st-bare'}">${n.job ? art(n.job, n.what, 'backdrop') : ''}${ask(n)}</div>`)}${m.update ? `<div class="st-up" data-key="up">${m.update}</div>` : ''}
    <footer class="st-foot" data-key="version">${esc(m.version)}</footer></div>`;
};

// ---- the shelf ----

const tag = r => r.cls === 'you' ? ['st-ask', r.text.length < 15 ? r.text : 'Needs attention'] : r.cls === 'bad' ? ['st-bad', 'Failed'] : r.live ? null : /^(\d+ of \d+) discs/.test(r.text) ? ['', RegExp.$1] : /not ripped/.test(r.text) ? ['', 'Not ripped'] : /^Skipped/.test(r.text) ? ['', 'Skipped'] : null;
const pictured = r => r.job?.identity?.tmdb_id || r.job?.identity?.tvdb_id;
// A name such as LOGICAL_VOLUME_ID can go on more than one line.
const broken = t => esc(t).replace(/_/g, '_<wbr>');

export const shelf = m => {
  const c = m.pick;
  return `<div class="st-page st-ps" data-key="discs"><div class="st-top" data-key="top"><h1>Shelf</h1>${m.tabs}${m.find}</div><div class="st-sort" data-key="sort">${m.show}${m.stats ? `<p class="st-sum">${m.stats}</p>` : ''}</div>${m.bulk}
    ${m.none ? `<div class="st-zero" data-key="none">${m.none}</div>` : `${c ? `<div class="st-pin" data-key="pin"><section class="st-show" data-picked="${esc(c.key)}" aria-label="Selected disc" aria-live="polite"><div class="st-side" aria-hidden="true" data-key="side-${esc(c.key)}">${pictured(c) ? art(c.job, c.name, 'backdrop') : `<div class="st-none">${BLANK}</div>`}</div>
      <h2 class="${c.name.length > 24 ? 'st-lng' : ''}"><a href="${c.href}">${broken(c.name)}</a></h2><p class="st-state ${c.cls === 'you' ? 'st-ask' : c.cls === 'bad' ? 'st-bad' : ''}">${sign(c.cls)}${esc(c.text)}</p><p class="st-info">${c.types ? `<b>${esc(c.types)}</b>` : ''}${c.size ? `<span>${esc(c.size)}</span>` : ''}${c.when ? `<span>${esc(c.when)}</span>` : ''}${c.chips.map(x => x.gone ? `<i class="st-miss">${esc(x.name)}</i>` : `<a href="${x.href}">${esc(x.name)}</a>`).join('')}</p><div class="st-acts"><a class="btn" href="${c.href}">Details</a>${c.clear}</div></section></div>` : ''}
    <ul class="st-wall" data-key="wall">${m.rows.map(r => { const t = tag(r); return `<li data-key="${esc(r.key)}"><a class="st-pickit" href="${r.href}" data-pick="${esc(r.key)}"${c && r.key === c.key ? ' aria-current="true"' : ''}><span class="st-post">${pictured(r) ? art(r.job, r.name) : `<span class="st-type" aria-hidden="true">${broken(r.name)}</span>`}${t ? `<span class="st-tag ${t[0]}">${esc(t[1])}</span>` : ''}${r.pct == null ? '' : `<span class="st-wait" aria-hidden="true"><i style="width:${r.pct}%"></i></span>`}</span><span class="st-nm">${broken(r.name)}</span></a></li>`; }).join('')}</ul>`}${m.more ? `<div class="st-more" data-key="more">${m.more}</div>` : ''}</div>`;
};
