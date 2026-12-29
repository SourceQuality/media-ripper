// Video store, the 1990s: the state in neon, a card punched for a disc that is
// being read, and racks of cases for the shelf.
import { esc, fmtSpeed } from '../lib.js';
import { art, hue } from '../art.js';
import { liveImg } from '../pictures.js';
import { asks, ask, doneAt, whole, said, setDots, progress, facts } from './parts.js';

const CLIP = '<svg class="vs-clip" aria-hidden="true" viewBox="0 0 90 58" width="90" height="58"><path d="M32 26V16a13 13 0 0 1 26 0v10" fill="none" stroke="#d9d6e4" stroke-width="5"/><path d="M12 24h66l10 30H2z" fill="#1d1229"/><path d="M12 24h66l2 6H10z" fill="#4a3a63"/></svg>';
const SHEEN = '<svg class="vs-sheen" aria-hidden="true" viewBox="0 0 100 146" preserveAspectRatio="none"><path opacity=".17" d="M52 0h24L34 146H10z"/><path opacity=".12" d="M84 0h9L51 146h-9z"/></svg>';
const SHAPES = '<svg class="vs-shapes" aria-hidden="true" viewBox="0 0 120 130" width="120" height="130"><g class="vs-gl"><circle cx="40" cy="38" r="26"/><path d="M84 40l28 50H56z"/><path d="M8 112q8-18 16 0t16 0 16 0 16 0 16 0 16 0"/></g><g class="vs-co"><circle cx="40" cy="38" r="26"/><path d="M84 40l28 50H56z"/><path d="M8 112q8-18 16 0t16 0 16 0 16 0 16 0 16 0"/></g></svg>';
const REWIND = '<svg class="vs-rewind" aria-hidden="true" viewBox="0 0 92 92" width="96" height="96"><circle cx="46" cy="46" r="45" fill="#ffd64a"/><circle cx="46" cy="46" r="40" fill="none" stroke="#d4146a" stroke-width="2.5"/><g font-family="Bungee" font-size="13" fill="#2a1038" text-anchor="middle"><text x="46" y="37">Be kind,</text><text x="46" y="54" font-size="16">rewind</text></g><path d="M46 60v14l-13-7zM60 60v14l-13-7z" fill="#d4146a"/></svg>';
const RIPPED = '<svg class="vs-rewind vs-stuck" aria-hidden="true" viewBox="-60 -60 120 120" width="112" height="112"><circle r="58" fill="#ffd64a"/><circle r="51" fill="none" stroke="#d4146a" stroke-width="3"/><text y="0" font-family="Bungee" font-size="21" fill="#2a1038" text-anchor="middle">Ripped</text><path d="M-13 23l9 9 18-19" fill="none" stroke="#d4146a" stroke-width="7" stroke-linecap="round" stroke-linejoin="round"/></svg>';
const PUNCH = '<g class="vs-hl"><path class="vs-st" d="M50 78L34 42"/><path class="vs-gr" d="M34 44Q27 32 26 22"/></g><g class="vs-hr"><path class="vs-st" d="M40 78L56 42"/><path class="vs-gr vs-g2" d="M56 44Q63 32 64 22"/></g><path class="vs-jaw" fill-rule="evenodd" d="M36 66h18l4 22a24 24 0 1 1-26 0zM45 90a18.5 18.5 0 1 0 0 37 18.5 18.5 0 1 0 0-37z"/><circle cx="45" cy="72" r="5" fill="#2a1038"/>';

// A neon tube has a thin bright line in its middle.
const neon = (text, n) => `<span class="vs-tube vs-n${n}">${esc(text)}<i aria-hidden="true">${esc(text)}</i></span>`;
const box = (j, title, more = '') => `${art(j, title)}${SHEEN}${more}`;
const LAMP = { on: '', you: 'vs-am', bad: 'vs-re', off: 'vs-no' };
const lamp = x => `<span class="vs-lamp ${LAMP[x.led]}"><i aria-hidden="true"></i>${esc(x.lamp)}</span>`;

// ---- a drive with a disc ----

// The card has ten holes, punched one by one.
const card = x => {
  const { v } = x, live = v.kind === 'read', seek = v.kind === 'load' || v.kind === 'find', p = v.pct ?? 0, k = Math.min(9, Math.floor(p / 10)), at = `left:${k * 10 + 5}%`, done = live && doneAt(v), [first, ...rest] = v.lines.filter(Boolean);
  return `<div class="vs-cardwrap">${live ? `<div class="vs-chads" aria-hidden="true" style="${at}"><i></i><i></i><i></i><i></i><b></b></div>` : ''}<div class="vs-card vs-paper">
    <div class="vs-holes ${seek ? 'vs-seek' : ''}"${progress(v.title, v.pct)}>${Array.from({ length: 10 }, (_, i) => { const f = Math.max(0, Math.min(1, p / 10 - i)); return `<span class="vs-hole"><b>${i + 1}</b><i style="${f ? `transform:translateX(${(-(1 - f) * 80).toFixed(0)}%)` : 'visibility:hidden'}"></i></span>`; }).join('')}${live ? `<svg class="vs-tool" aria-hidden="true" style="${at}" viewBox="0 0 90 130" width="90" height="130">${PUNCH}</svg>` : ''}</div>
    <div class="vs-head ${v.tone === 'you' && !x.phase ? 'vs-asks' : v.tone === 'bad' ? 'vs-fails' : ''}"><strong class="vs-word">${esc(v.word)}</strong><ul aria-label="Disc">${(v.on || []).filter(Boolean).map(l => `<li>${l}</li>`).join('')}</ul></div>
    <div class="vs-fields"><h3>${esc(v.title)}</h3>${setDots(x.set)}<p class="vs-ln"><span>${esc(first || '')}</span>${live && x.speed ? `<b>${esc(fmtSpeed(x.speed))}</b>` : ''}</p>
      ${v.pct == null ? rest.map(l => `<p>${esc(l)}</p>`).join('') : `<div class="vs-nums"><strong class="vs-pct">${whole(v.pct)}%</strong><p>${done ? `<b>${esc(done[0])}</b>${esc(done[1])}` : ''}</p>${rest.length ? `<p class="vs-r">${rest.map(esc).join('<br>')}</p>` : ''}</div>`}${x.list}</div></div></div>`;
};
const stand = x => {
  const { v } = x, seek = v.kind === 'load' || v.kind === 'find';
  return `<section class="vs-top" data-key="${esc(x.key)}" aria-label="${esc(x.name)}"><div class="vs-stand"><div class="vs-case vs-big ${seek ? 'vs-drops' : ''} ${x.phase === 'out' ? 'vs-up' : ''}">${box(x.j || x.ended, v.title, x.phase ? RIPPED : v.kind === 'read' ? REWIND : '')}</div>${card(x)}</div>
    <header class="vs-plate"><h2>${esc(x.name)}</h2><span class="vs-model">${esc(x.model)}</span>${lamp(x)}</header><div class="vs-acts">${x.j ? x.buttons + x.cancel : x.mode + x.rip + x.eject}</div></section>`;
};

// ---- a drive without one ----

const disc = n => `<svg class="vs-disc" viewBox="0 0 150 150" width="150" height="150"><circle cx="75" cy="75" r="74" fill="#ece8f6"/><path d="M75 75L22 23a74 74 0 0 1 32-19z" fill="#bfe9e6"/><path d="M75 75L128 127a74 74 0 0 1-32 19z" fill="#bfe9e6"/><path d="M75 75L149 72a74 74 0 0 0-8-32z" fill="#ffd0e2"/><path d="M75 75L1 78a74 74 0 0 0 8 32z" fill="#ffd0e2"/><circle cx="75" cy="75" r="46" fill="#ff4d97"/>${n ? `<text x="75" y="70" font-family="Bungee" font-size="42" fill="#2a1038" text-anchor="middle">${n}</text>` : ''}<circle cx="75" cy="88" r="9" fill="#2a1038"/></svg>`;
const counter = x => {
  const { v } = x, open = x.open && !x.d.last_error;
  return `<section class="vs-bottom" data-key="${esc(x.key)}" aria-label="${esc(x.name)}"><header><h2>${esc(x.name)}</h2><span class="vs-model">${esc(x.model)}</span>${lamp(x)}</header>
    <strong class="vs-open ${open ? '' : v.tone === 'bad' ? 'vs-red' : 'vs-out'}">${neon(v.word, open ? 1 : 2)}</strong><div class="vs-slot" aria-hidden="true"><div class="vs-well">${open ? disc(x.want?.number) : ''}</div><div class="vs-flap"></div></div>
    <div class="vs-ask vs-paper"><div class="vs-light ${open ? '' : 'vs-dark'}"><h3 class="${v.title.length > 16 ? 'vs-small' : ''}">${esc(v.title)}</h3>${setDots(x.set)}${said(v)}</div></div>
    <div class="vs-next">${x.mode}${x.rip}${x.eject}${x.sets}</div></section>`;
};

// ---- what is being finished ----

// The tape goes from the left reel to the right one.
const reel = (cx, share, cls) => `<g transform="translate(${cx} 64)"><circle class="vs-pk" r="${Math.sqrt(520 + share * 1330).toFixed(1)}"/><g class="vs-reel ${cls}"><circle class="vs-hb" r="19"/><path class="vs-th" d="M0-19v9M0 19v-9M-19 0h9M19 0h-9M-13.4-13.4l6.4 6.4M13.4-13.4l-6.4 6.4M-13.4 13.4l6.4-6.4M13.4 13.4l-6.4-6.4"/><circle class="vs-ho" r="7"/></g></g>`;
const deck = r => {
  const { v } = r, p = (v.pct ?? 50) / 100, still = v.kind === 'queue' || v.kind === 'bad';
  return `<section class="vs-finishing" data-key="${esc(r.key)}" aria-label="Finishing ${esc(v.title)}"><div class="vs-win ${still ? 'vs-still' : ''}" aria-hidden="true"><svg viewBox="0 0 176 164" width="176" height="164"><path class="vs-tp" d="M14 72L20 138H156L172 72"/>${reel(46, 1 - p, 'vs-r1')}${reel(128, p, 'vs-r2')}<circle class="vs-ro" cx="20" cy="138" r="9"/><circle class="vs-ro" cx="156" cy="138" r="9"/><path class="vs-hd" d="M66 124h44v26H66z"/></svg></div>
    <div class="vs-face"><h2>Finishing</h2><span class="vs-copy ${v.tone === 'bad' ? 'vs-re' : ''}"><i aria-hidden="true"></i>${esc(v.word)}</span><h3><a href="${r.href}">${esc(v.title)}</a></h3>${said(v)}${r.pending ? `<p>${esc(r.pending)}</p>` : ''}${r.list}${v.pct == null ? '<span></span>' : `<strong class="vs-p62"${progress(v.title, v.pct)}>${whole(v.pct)}%</strong>`}${r.retitle}</div></section>`;
};
const television = x => `<figure class="vs-tv" data-key="tv"><svg class="vs-arm" aria-hidden="true" viewBox="0 0 468 72"><path class="vs-k2" d="M164 0h140v12H164z"/><path class="vs-k1" d="M214 12h40v36h-40z"/><path class="vs-k4" d="M214 12h12v36h-12z"/><path class="vs-k3" d="M92 42h284l40 32H52z"/><path class="vs-k5" d="M92 42h284l5 4H87z"/></svg>
  <div class="vs-set"><div class="vs-crt"><div class="vs-pic tv">${liveImg(x)}<span class="vs-roll" aria-hidden="true"></span></div><figcaption>${esc(x.caption)}</figcaption><span class="vs-scan" aria-hidden="true"></span><svg class="vs-glare" aria-hidden="true" viewBox="0 0 100 75" preserveAspectRatio="none"><path d="M58 0h26L58 75H32z"/></svg></div>
  <svg class="vs-knobs" aria-hidden="true" viewBox="0 0 420 34" width="100%"><path class="vs-sp" d="M4 9h96M4 17h96M4 25h96"/><g class="vs-kn"><rect x="262" y="11" width="22" height="12" rx="3"/><rect x="290" y="11" width="22" height="12" rx="3"/><rect x="318" y="11" width="22" height="12" rx="3"/><rect x="346" y="11" width="22" height="12" rx="3"/></g><circle class="vs-pw" cx="398" cy="17" r="6"/></svg></div>${x.choice}</figure>`;

// sign is the state of it all in neon, what it does apart from what it does it to.
const sign = m => {
  const [, does, what] = /^(Ripping|Scanning|Identifying|Loading|Copying|Waiting for) (.+)$/.exec(m.head.h) || [null, '', m.head.h], n = what.length, size = n <= 13 ? 78 : n <= 20 ? 58 : n <= 25 ? 47 : n <= 40 ? 44 : 36;
  return `<section class="vs-sign" data-key="sign" aria-label="Status"><h1 style="font-size:${size}px">${does ? neon(does, 1) : ''}${neon(what, 2)}</h1>${m.head.p ? `<p>${esc(m.head.p)}</p>` : ''}${m.head.action ? `<div class="actions">${m.head.action}</div>` : ''}${n <= 13 || n > 25 ? SHAPES : ''}</section>`;
};
export const home = m => {
  const busy = m.drives.filter(x => x.j || x.phase), rest = m.drives.filter(x => !x.j && !x.phase), tv = m.screen?.job, right = tv || m.finishing.length;
  return `<div class="vs-page vs-pd" data-key="now"><div class="vs-wall" data-key="wall"><div class="vs-cols ${right ? '' : 'vs-one'}"><div class="vs-col" data-key="l">${sign(m)}${busy.map(stand).join('')}</div>${right ? `<div class="vs-col vs-side" data-key="r">${tv ? television(m.screen) : ''}${m.finishing.map(deck).join('')}</div>` : ''}</div></div>
    <div class="vs-low" data-key="low"><div class="vs-items"><div class="vs-stack" data-key="stack">${rest.length ? `<div class="vs-counters" data-key="rest">${rest.map(counter).join('')}</div>` : ''}
      <section class="vs-recent" data-key="recent"><header><h2>Recent</h2>${m.recent.length ? '<a href="#/discs">View all</a>' : ''}</header>${m.recent.length ? `<ul>${m.recent.map(r => `<li data-key="${esc(r.key)}"><span class="vs-mini" aria-hidden="true"><i style="background:hsl(${hue(r.title)} 60% 40%)"></i>${art(r.job, r.title)}</span><div><h3><a href="${r.href}">${esc(r.title)}</a></h3><p class="${r.mark}">${esc(r.note)}</p><p class="vs-when">${esc(r.when)}</p></div></li>`).join('')}</ul>` : '<p class="vs-empty">No discs yet</p>'}</section></div>
      ${m.needs.length || m.update ? `<div class="vs-notes" data-key="notes">${asks(m, 'vs-needs vs-paper', ask, CLIP)}${m.update ? `<div class="vs-up" data-key="up">${m.update}</div>` : ''}</div>` : ''}</div></div>
    <footer class="vs-foot" data-key="version">${esc(m.version)}</footer></div>`;
};

// ---- the shelf ----

const STAR = '<svg aria-hidden="true" viewBox="-50 -50 100 100"><path d="M0-49l8 13 13-9 3 15 16-4-4 16 15 3-9 13 13 8-13 8 9 13-15 3 4 16-16-4-3 15-13-9-8 13-8-13-13 9-3-15-16 4 4-16-15-3 9-13-13-8 13-8-9-13 15-3-4-16 16 4 3-15 13 9z" transform="translate(0 -6)scale(.88)"/></svg>', STRING = '<svg aria-hidden="true" viewBox="0 0 60 26"><path d="M30 25Q8 10 4 0M30 25Q52 10 56 0" fill="none" stroke="#fff" stroke-width="2.4"/></svg>';
// flag is what is stuck on a case.
const flag = r => {
  const part = r.chips.find(c => c.gone);
  if (r.cls === 'you') return `<span class="vs-glo">${STAR}<b>Needs review</b></span>`;
  if (r.cls === 'bad') return `<span class="vs-tag">${STRING}<b>Failed</b></span>`;
  return r.live || r.cls === 'care' ? `<span class="vs-price">${esc(r.text)}</span>` : part ? `<span class="vs-price">${esc(part.name)}</span>` : '';
};
export const shelf = m => {
  const c = m.pick;
  return `<div class="vs-page vs-ps" data-key="discs"><div class="vs-head" data-key="head"><h1 class="vs-sign">${neon('Shelf', 2)}</h1><div class="vs-info">${m.tabs}${m.find}${m.stats ? `<p>${m.stats}</p>` : ''}</div></div>
    <div class="vs-floorplan" data-key="plan"><div class="vs-racks" data-key="racks"><div class="vs-signs" data-key="signs">${m.show}</div>${m.bulk}
      ${m.none ? `<div class="vs-none" data-key="none">${m.none}</div>` : `<ul class="vs-cases" data-key="cases">${m.rows.map(r => `<li data-key="${esc(r.key)}"><a href="${r.href}" data-pick="${esc(r.key)}"${c && r.key === c.key ? ' aria-current="true"' : ''}><span class="vs-spot"><span class="vs-case">${box(r.job, r.name)}</span>${flag(r)}</span><span class="vs-lbl"><b>${esc(r.name)}</b><span>${esc([r.types, r.size].filter(Boolean).join(', '))}</span></span></a></li>`).join('')}</ul>`}${m.more}</div>
      ${c && !m.none ? `<aside class="vs-desk" data-key="desk" data-picked="${esc(c.key)}" aria-label="Selected disc" aria-live="polite"><div class="vs-off" data-key="off-${esc(c.key)}"><span class="vs-case">${box(c.job, c.name)}</span></div><div class="vs-slab" aria-hidden="true"></div>
        <div class="vs-fr"><div class="vs-slip vs-paper"><h2><a href="${c.href}">${esc(c.name)}</a></h2><p class="vs-note ${c.cls ? `vs-${c.cls}` : ''}">${esc(c.text)}</p>${c.chips.length ? `<ul class="vs-chips">${c.chips.map(x => `<li>${x.gone ? `<span>${esc(x.name)}</span>` : `<a href="${x.href}">${esc(x.name)}</a>`}</li>`).join('')}</ul>` : ''}<dl>${facts(c).map(([k, t]) => `<div><dt>${k}</dt><dd>${esc(t)}</dd></div>`).join('')}</dl><div class="actions"><a class="btn" href="${c.href}">Details</a>${c.clear}</div></div><svg class="vs-deco" aria-hidden="true" viewBox="0 0 316 250"><circle cx="92" cy="74" r="46"/><path d="M214 54l58 100H156z"/><path d="M36 214q20-44 41 0t41 0 41 0 41 0 41 0 41 0"/></svg></div></aside>` : ''}</div></div>`;
};
