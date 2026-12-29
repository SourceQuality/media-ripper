// DVD menu, 2000: the main drive as the menu of the disc in it, with its parts
// as scenes, and the shelf as a scene selection.
import { esc, fmtSpeed } from '../lib.js';
import { art } from '../art.js';
import { liveImg } from '../pictures.js';
import { asks, ask, doneAt, whole, said, setDots, progress, facts, rolled } from './parts.js';

// The chrome of the titles: light from the upper left, and a dark edge.
const DEFS = '<svg class="dv-defs" aria-hidden="true" width="0" height="0"><filter id="dv-bevel" x="-4%" y="-10%" width="108%" height="130%" color-interpolation-filters="sRGB"><feGaussianBlur in="SourceAlpha" stdDeviation="1.7" result="b"/><feDiffuseLighting in="b" surfaceScale="5" diffuseConstant="1.15" lighting-color="#fff" result="d"><feDistantLight azimuth="235" elevation="52"/></feDiffuseLighting><feComposite in="SourceGraphic" in2="d" operator="arithmetic" k1="1.12" k2="0" k3="0" k4="0" result="m"/><feSpecularLighting in="b" surfaceScale="6" specularConstant="1" specularExponent="26" lighting-color="#fff" result="s"><feDistantLight azimuth="235" elevation="42"/></feSpecularLighting><feComposite in="m" in2="s" operator="arithmetic" k1="0" k2="1" k3=".75" k4="0" result="t"/><feComposite in="t" in2="SourceAlpha" operator="in" result="face"/><feMorphology in="SourceAlpha" operator="dilate" radius="1" result="e"/><feOffset in="e" dx="1" dy="2" result="eo"/><feGaussianBlur in="eo" stdDeviation="1" result="sh"/><feFlood flood-color="#000" flood-opacity=".9"/><feComposite in2="sh" operator="in" result="shade"/><feMerge><feMergeNode in="shade"/><feMergeNode in="face"/></feMerge></filter><filter id="dv-bevel-s" x="-4%" y="-14%" width="108%" height="136%" color-interpolation-filters="sRGB"><feGaussianBlur in="SourceAlpha" stdDeviation=".8" result="b"/><feDiffuseLighting in="b" surfaceScale="2.4" diffuseConstant="1.2" lighting-color="#fff" result="d"><feDistantLight azimuth="235" elevation="54"/></feDiffuseLighting><feComposite in="SourceGraphic" in2="d" operator="arithmetic" k1="1.1" k2="0" k3="0" k4="0" result="m"/><feComposite in="m" in2="SourceAlpha" operator="in" result="face"/><feOffset in="SourceAlpha" dx="1" dy="1" result="eo"/><feGaussianBlur in="eo" stdDeviation=".8" result="sh"/><feFlood flood-color="#000" flood-opacity=".95"/><feComposite in2="sh" operator="in" result="shade"/><feMerge><feMergeNode in="shade"/><feMergeNode in="face"/></feMerge></filter></svg>';
const ORN = `<div class="dv-orn" aria-hidden="true">${['tl', 'tr', 'bl', 'br'].map(c => `<svg class="dv-${c}" viewBox="0 0 92 92"><g fill="none" stroke="currentColor"><path stroke-width="1.3" d="M92 5.500H48C30 5.5 25 14 28 21C31 27.5 39 25 37.5 19.500C36.5 16.5 33 17 33 19.500M5.5 92V48C5.5 30 14 25 21 28C27.5 31 25 39 19.5 37.500C16.5 36.5 17 33 19.5 33"/><path stroke-width="1.5" d="M80 11H58C48 11 45 17 48 21M11 80V58C11 48 17 45 21 48"/></g><g fill="currentColor"><path d="M3 3C14 4 23 11 27 27C11 23 4 14 3 3Z"/><path d="M47 5.500C52 12 59 13 67 11C62 6 55 4 47 5.500ZM5.5 47C12 52 13 59 11 67C6 62 4 55 5.5 47Z"/><circle cx="31" cy="31" r="2.2"/><circle cx="85" cy="11" r="1.9"/><circle cx="11" cy="85" r="1.9"/></g></svg>`).join('')}</div>`;
const BLANK = '<svg class="dv-blank" aria-hidden="true" viewBox="0 0 320 180"><circle cx="160" cy="90" r="66" fill="none" stroke="#c9d3e6" stroke-width="2.500"/><circle cx="160" cy="90" r="22" fill="none" stroke="#c9d3e6" stroke-width="2"/><circle cx="160" cy="90" r="9" fill="none" stroke="#c9d3e6" stroke-width="2"/><path d="M207 43L194 60L203 71L181 80M113 137L127 119L118 108L139 99" fill="none" stroke="#ffb0a6" stroke-width="2.500" stroke-linejoin="round"/></svg>';
const FLAG = { you: 'M8 1.8L15 14H1ZM8 6.4v3.4M8 11.9v.1', bad: 'M8 1.5a6.5 6.5 0 1 0 .01 0ZM5.6 5.6l4.8 4.8M10.4 5.6l-4.8 4.8' };

// chrome is a title in metal, with a light that passes over it.
const chrome = (html, { gold, small, gleam } = {}) => `<span class="dv-chis"><span class="dv-metal ${gold ? 'dv-gold' : ''} ${small ? 'dv-small' : ''}">${html}</span>${gleam ? `<span class="dv-gleam" aria-hidden="true"><i>${html}</i></span>` : ''}</span>`;
const frame = (inner, more = '') => `<div class="dv-fr"><div class="dv-im">${inner}</div>${more}</div>`;
const picture = (j, title) => `<div class="dv-pic" aria-hidden="true">${j ? art(j, title, 'backdrop', 'dv-drift') : ''}<span class="dv-sweep"></span><span class="dv-sweep"></span></div><div class="dv-scrim" aria-hidden="true"></div>${ORN}`;
const silver = seek => `<div class="dv-silver" aria-hidden="true">${seek ? '<div class="dv-spin"><b class="dv-s1"></b><b class="dv-s2"></b></div><b class="dv-s3"></b>' : '<b class="dv-s1"></b><b class="dv-s2"></b><b class="dv-s3"></b><span class="dv-glint"></span>'}</div>`;
const who = x => `<div class="dv-who"><h2>${esc(x.name)}</h2><p class="dv-model">${esc(x.model)}</p><p class="dv-lamp dv-l-${x.led}"><i aria-hidden="true"></i>${esc(x.lamp)}</p></div>`;
const legends = v => { const on = (v.on || []).filter(Boolean); return on.length ? `<ul class="dv-legends" aria-label="Disc">${on.map(l => `<li>${l}</li>`).join('')}</ul>` : ''; };
// The disc is the cursor: it goes to what is pointed at.
const choices = x => { const all = x.j ? x.buttons + x.cancel : [x.mode, x.rip, x.eject, x.sets].filter(Boolean).join(''); return all ? `<div class="dv-choices">${all}<span class="dv-sel" aria-hidden="true"><i class="dv-mini"></i></span></div>` : ''; };
const seeks = v => v.kind === 'load' || v.kind === 'find';
const opened = x => x.open && !x.d.last_error;

// The disc in four parts, each a piece of the picture, lit one after another.
const VIEWS = ['30% 30%;transform:scale(1.5)', '74% 46%;transform:scale(2.3)', '52% 92%;transform:scale(1.8)', '92% 12%;transform:scale(2.5)'];
const parts = (x, at = '') => {
  const { v } = x, p = v.pct ?? 0, j = x.j || x.ended;
  return `<ol class="dv-parts" aria-hidden="true">${VIEWS.map((view, i) => {
    const f = Math.max(0, Math.min(1, p / 25 - i)), now = v.kind === 'read' && i === Math.min(3, Math.floor(p / 25)), s = now ? 'now' : f === 1 ? 'full' : 'dark';
    return `<li data-s="${s}"><div class="dv-fr"><span class="dv-halo"></span><div class="dv-im"><div class="dv-view" style="transform-origin:${view}">${art(j, v.title, 'backdrop')}</div></div><span class="dv-num">${i + 1}</span><span class="dv-fill"><i style="width:${Math.round(f * 100)}%"></i></span></div><p>${now ? at || `${whole(p)}%` : `${i * 25} to ${i * 25 + 25}%`}</p></li>`;
  }).join('')}</ol>`;
};
const percent = v => v.pct == null ? '' : `<p class="dv-pct"${progress(v.title, v.pct)}>${chrome(`${whole(v.pct)}%`)}</p>`;

// ---- the main drive ----

// A long title goes on two lines of about the same length.
const headline = h => {
  const [, does, rest] = /^(Ripping|Scanning|Identifying|Loading|Copying|Waiting for) (?!disc$)(.+)$/.exec(h) || [null, '', h], [, name, year] = /^(.+?)( \(\d{4}\))?$/.exec(rest);
  const w = name.split(' '), cut = w.map((_, i) => Math.abs(name.length / 2 - w.slice(0, i).join(' ').length)), at = name.length > 14 ? cut.indexOf(Math.min(...cut)) : 0;
  const lines = (at ? [w.slice(0, at), w.slice(at)] : [w]).map(l => l.join(' ')), len = Math.max(...lines.map(l => l.length)), s = Math.min(at ? 78 : len < 7 ? 132 : 98, Math.floor(1500 / len));
  const text = lines.map((l, i) => `<span class="dv-ln">${esc(l)}${year && i === lines.length - 1 ? `<span class="dv-yr">${esc(year.trim())}</span>` : ''} </span>`).join('');
  return `<h1 style="--s:${s}px;--v:${Math.min(23, 112 / len).toFixed(1)}vw">${does ? `<span class="dv-verb">${esc(does)} </span>` : ''}${chrome(text, { gleam: true, small: at })}</h1>`;
};
const live = x => x ? `<figure class="dv-tv"><div class="dv-fr"><div class="dv-im tv">${liveImg(x)}</div></div>${x.choice}</figure>` : '';
const hero = (m, x) => {
  const head = `${headline(m.head.h)}${m.head.p || m.head.action ? `<div class="dv-when">${m.head.p ? `<p>${esc(m.head.p)}</p>` : ''}${m.head.action ? `<div class="actions">${m.head.action}</div>` : ''}</div>` : ''}`;
  if (!x) return `<section class="dv-top" data-key="top"><div class="dv-screen">${picture(null, '')}<div class="dv-in">${head}</div></div></section>`;
  const { v } = x, j = x.j || x.ended, reads = v.kind === 'read', done = reads && doneAt(v), lines = v.lines.filter(Boolean), rest = reads ? lines.slice(1) : [], tv = m.screen?.job ? m.screen : null, mine = tv && tv.job.id === x.j?.id;
  return `<section class="dv-top" data-key="top-${esc(x.key)}" aria-label="${esc(x.name)}"><div class="dv-screen ${v.tone === 'you' && !x.phase ? 'dv-asks' : v.tone === 'bad' ? 'dv-fails' : ''}">${picture(j, v.title)}${j && !seeks(v) ? '' : silver(seeks(v))}
    <div class="dv-in ${j ? '' : 'dv-free'}">${who(x)}${legends(v)}${head}${live(tv)}${choices(x)}${j ? `<div class="dv-scenes4">${parts(x, mine ? tv.at : '')}${x.list}</div>` : ''}
      <div class="dv-read"><p class="dv-word">${x.phase ? '<i class="dv-fly" aria-hidden="true"><i class="dv-mini"></i></i>' : ''}${esc(v.word)}</p>${m.head.h.includes(v.title) ? '' : `<h3>${esc(v.title)}</h3>`}${setDots(x.set)}${percent(v)}${(reads ? lines.slice(0, 1) : lines).map(l => `<p>${esc(l)}</p>`).join('')}${done ? `<p class="dv-at"><b>${esc(done[0])}</b> ${esc(done[1])}</p>` : ''}</div></div></div>
    ${rest.length || tv?.caption || (reads && x.speed) ? `<div class="dv-under"><p>${rest.map(esc).join('<br>')}</p><p class="dv-cap">${esc(tv?.caption || '')}</p><p>${reads && x.speed ? esc(fmtSpeed(x.speed)) : ''}</p></div>` : ''}</section>`;
};

// ---- the other drives ----

const panel = x => {
  const { v } = x, j = x.j || x.ended, open = opened(x), done = v.kind === 'read' && doneAt(v), gold = v.tone === 'you' && !x.phase || open && !j;
  return `<section class="dv-next ${gold ? 'dv-gilt' : v.tone === 'bad' ? 'dv-fails' : ''} ${j ? 'dv-busy' : ''}" data-key="${esc(x.key)}" aria-label="${esc(x.name)}">${picture(j || x.cover, v.title)}${j && !seeks(v) ? '' : silver(seeks(v))}
    <div class="dv-in">${who(x)}<p class="dv-word">${x.phase ? '<i class="dv-fly" aria-hidden="true"><i class="dv-mini"></i></i>' : ''}${esc(v.word)}</p><div class="dv-ask ${v.title.length > 16 ? 'dv-small' : ''}">${chrome(esc(v.title), { gold, small: j || v.title.length > 16, gleam: !j })}</div>${legends(v)}${setDots(x.set)}
      <div class="dv-row"><div class="dv-said">${said(v, 'dv-rp')}${done ? `<p class="dv-at"><b>${esc(done[0])}</b> ${esc(done[1])}${x.speed ? `, ${esc(fmtSpeed(x.speed))}` : ''}</p>` : ''}</div>${percent(v)}</div>${j && !seeks(v) ? parts(x) : ''}${x.list}${choices(x)}</div></section>`;
};

const finishing = (r, i) => `<section class="dv-fin" data-key="${esc(r.key)}" aria-label="Finishing ${esc(r.v.title)}">${i ? '' : '<h2>Finishing</h2>'}${frame(`${art(r.j, r.v.title, 'backdrop')}<span class="dv-copy"><span class="dv-word ${r.v.tone === 'bad' ? 'dv-red' : ''}">${esc(r.v.word)}</span>${r.v.pct == null ? '' : `<b>${whole(r.v.pct)}%</b>`}</span>`)}
  ${r.v.pct == null ? '' : `<span class="dv-groove"${progress(r.v.title, r.v.pct)}><i style="width:${r.v.pct}%"></i></span>`}<div class="dv-ft"><div><h3><a href="${r.href}">${esc(r.v.title)}</a></h3>${said(r.v)}${r.pending ? `<p>${esc(r.pending)}</p>` : ''}</div>${r.retitle}</div>${r.list}</section>`;

export const home = m => {
  const busy = x => x.j || x.phase, main = m.drives.find(x => x.v.kind === 'read') || m.drives.find(busy) || m.drives.find(x => x.d.status === 'not-ready') || m.drives.find(opened) || m.drives[0], rest = m.drives.filter(x => x !== main), side = m.finishing.length || m.needs.length || m.update;
  return `<div class="dv-page dv-pd" data-key="now">${DEFS}${hero(m, main)}
    <div class="dv-lower" data-key="lower"><div class="dv-grid ${side ? '' : 'dv-one'}"><div class="dv-col" data-key="l">${rest.length ? `<div class="dv-panels" data-key="rest">${rest.map(panel).join('')}</div>` : ''}
      <section class="dv-rec" data-key="recent">${m.recent.length ? rolled('dv-hd', `<ul>${m.recent.map(r => `<li data-key="${esc(r.key)}">${frame(art(r.job, r.title, 'backdrop'))}<h3><a href="${r.href}">${esc(r.title)}</a></h3><p class="${r.mark}">${esc(r.note)}</p><p>${esc(r.when)}</p></li>`).join('')}</ul>`) : '<div class="dv-hd"><h2>Recent</h2></div><p>No discs yet</p>'}</section></div>
      ${side ? `<div class="dv-col" data-key="r">${m.finishing.map(finishing).join('')}${asks(m, 'dv-need', n => `${n.job ? frame(art(n.job, n.what, 'backdrop')) : ''}${ask(n)}`)}${m.update ? `<div class="dv-up" data-key="up">${m.update}</div>` : ''}</div>` : ''}</div></div>
    <footer class="dv-foot" data-key="version">${esc(m.version)}</footer></div>`;
};

// ---- the shelf ----

export const shelf = m => {
  const c = m.pick, flag = r => r.cls === 'you' ? 'Needs attention' : r.cls === 'bad' ? 'Failed' : '';
  return `<div class="dv-page dv-ps" data-key="discs">${DEFS}<div class="dv-scenes" data-key="scenes"><div class="dv-pic" aria-hidden="true" data-key="pic">${c && !m.none ? art(c.job, c.name, 'backdrop', 'dv-drift') : ''}<span class="dv-sweep"></span></div><div class="dv-scrim" aria-hidden="true" data-key="scrim"></div>${ORN}
    <div class="dv-in" data-key="in"><div class="dv-head" data-key="head"><h1>${chrome('Shelf', { gleam: true })}</h1>${m.tabs}</div>${m.stats ? `<p class="dv-sum" data-key="stats">${m.stats}</p>` : ''}<div class="dv-find" data-key="find">${m.show}${m.find}</div>${m.bulk}
      ${m.none ? `<div class="dv-none" data-key="none">${m.none}</div>` : `<ul class="dv-frames" data-key="frames">${m.rows.map((r, i) => `<li data-key="${esc(r.key)}" data-mark="${r.cls === 'you' ? 'needs' : r.cls === 'bad' ? 'failed' : ''}"><a class="dv-frame" href="${r.href}" data-pick="${esc(r.key)}"${c && r.key === c.key ? ' aria-current="true"' : ''}><span class="dv-fr"><span class="dv-halo" aria-hidden="true"></span><span class="dv-im">${r.cls === 'bad' && !r.job?.identity?.tmdb_id ? BLANK : art(r.job, r.name, 'backdrop')}</span><span class="dv-num" aria-hidden="true">${i + 1}</span>${flag(r) ? `<span class="dv-flag"><svg aria-hidden="true" viewBox="0 0 16 16" width="16" height="16"><path d="${FLAG[r.cls]}" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>${flag(r)}</span>` : ''}</span><span class="dv-nm">${esc(r.name)}</span><span class="dv-nt">${esc(r.text)}</span></a></li>`).join('')}</ul>`}${m.more}
      ${c && !m.none ? `<aside class="dv-about" data-key="about" data-picked="${esc(c.key)}" aria-label="Selected disc" aria-live="polite"><i class="dv-mini" aria-hidden="true"></i><div class="dv-what"><h2><a href="${c.href}">${esc(c.name)}</a></h2><p>${esc(c.text)}</p></div>${c.chips.length ? `<ul class="dv-chips">${c.chips.map(x => `<li>${x.gone ? `<span>${esc(x.name)}</span>` : `<a href="${x.href}">${esc(x.name)}</a>`}</li>`).join('')}</ul>` : ''}<dl>${facts(c).map(([k, t]) => `<div><dt>${k}</dt><dd>${esc(t)}</dd></div>`).join('')}</dl><div class="actions"><a class="btn" href="${c.href}">Details</a>${c.clear}</div></aside>` : ''}</div></div></div>`;
};
