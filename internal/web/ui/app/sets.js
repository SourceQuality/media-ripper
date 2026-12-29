// Things that take more than one disc: movies split over discs, TV seasons
// numbered from disc to disc, and box sets.
import { esc, get, plural, listWords, fmtDur, fmtWhen, fmtBytes, filmName, nextDisc, picksOf, inRadarr, doneButton } from './lib.js';
import { tabs } from './discs.js';
import { fold } from './folds.js';

const low = t => t.replace(/^[TY](?=oday|esterday)/, c => c.toLowerCase());

// ---- movies on several discs ----

// Each disc is as wide as its share of the movie. What the missing ones hold
// is a guess from how long the movie is said to be.
const film = f => {
  const have = Object.keys(f.parts).length, there = f.discs.filter(d => d.part).reduce((n, d) => n + d.part.duration, 0);
  const rest = f.runtime > there ? (f.runtime - there) / f.missing.length : 0, usual = there / Math.max(1, have);
  const has = inRadarr(f), whole = f.error || !f.missing.length;
  return `<section class="panel film" data-key="${esc(f.id)}">
  <div class="pagehead"><h3 class="h1s">${esc(filmName(f))}</h3><span>${have} of ${plural(f.total, 'disc')} ripped</span></div>
  ${has ? `<p class="note-box info">Already in Radarr: ${esc(has)}</p>` : f.error ? `<p class="note-box bad">Joining failed: ${esc(f.error)}</p>` : ''}
  <ul class="parts">${f.discs.map(d => `<li data-key="d${d.number}" class="${d.part ? 'in' : ''}" style="flex-grow:${Math.max(1, Math.round((d.part ? d.part.duration : rest || usual) / 6e10))}">${d.part
    ? `<a href="#/discs/${encodeURIComponent(d.part.job_id)}"><strong>Disc ${d.number}</strong><span>${esc([fmtDur(d.part.duration), fmtBytes(d.part.size), `ripped ${low(fmtWhen(d.part.at))}`].join(', '))}</span></a>`
    : `<strong>Disc ${d.number}</strong><span>${esc([rest > 6e10 && `~${fmtDur(rest).replace(/:\d\d$/, rest >= 36e11 ? '' : ' min')}`, (f.coming || []).includes(d.number) ? 'in progress' : d.number === nextDisc(f) ? 'insert next' : 'not ripped'].filter(Boolean).join(', '))}</span>`}</li>`).join('')}</ul>
  ${f.joining ? '<p role="status"><strong>Joining discs…</strong></p>' : `
  ${f.runtime ? `<p class="soft">Runtime ${esc(fmtDur(f.runtime))}</p>` : ''}
  <div class="actions">
    ${has ? doneButton(f, true) : ''}
    ${whole ? `<button${has ? '' : ' class="you"'} data-do="film-finish" data-id="${esc(f.id)}">Retry</button>` : `<button data-do="film-finish" data-id="${esc(f.id)}" data-ask="${esc(`${filmName(f)} will contain ${plural(have, 'disc')} of ${f.total}.`)}">Finish without disc ${esc(listWords(f.missing))}</button>`}
    <button data-do="film-more" data-id="${esc(f.id)}" data-total="${f.total + 1}">Add a disc</button>
    ${f.total - 1 > have && !f.parts[f.total] ? `<button data-do="film-more" data-id="${esc(f.id)}" data-total="${f.total - 1}">Remove a disc</button>` : ''}
    ${whole && !has ? doneButton(f) : ''}
    <button class="plain" data-do="film-forget" data-id="${esc(f.id)}" data-name="${esc(filmName(f))}">Remove</button>
  </div>`}
</section>`;
};

// ---- TV seasons ----

// next holds what a person typed for a season and has not saved yet.
export const view = { next: {} };
export const keyOf = (series, season) => `${series}|${season}`;
export const unsaved = s => (s.series || []).some(p => { const n = view.next[keyOf(p.series, p.season)]; return n > 0 && n !== p.next_episode; });
const counts = {}; // how many episodes a season has, once somebody said

const season = (p, s, names, redraw, open) => {
  const key = keyOf(p.series, p.season), show = names[p.series], next = view.next[key] ?? p.next_episode;
  const got = new Set();
  let top = p.next_episode;
  for (const j of show?.discs || []) if ((j.identity.season || 1) === p.season && j.stage !== 'discarded' && (j.outputs || []).length) for (const x of picksOf(j)) {
    for (let e = x.extra ? 0 : x.episode || 0; e && e <= Math.max(x.episode, x.episode_end || 0); e++) { got.add(e); top = Math.max(top, e); }
  }
  const [kind, id] = p.series.split(':');
  if (counts[key] === undefined && /^(tmdb|tvdb)$/.test(kind)) {
    counts[key] = 0;
    get('/api/episodes?' + new URLSearchParams({ tvdb_id: kind === 'tvdb' ? id : show?.tvdb || 0, tmdb_id: kind === 'tmdb' ? id : 0, season: p.season }))
      .then(g => { counts[key] = Math.max(0, ...g.episodes.map(e => e.number)); redraw(); }, () => {});
  }
  const cells = Array.from({ length: Math.min(200, Math.max(counts[key] || 0, top, next || 0)) }, (_, i) => i + 1);
  return `<details class="folds season"${fold(`season-${key}`, open)}><summary><h3>${esc(show?.title || p.title || p.series)}, season ${p.season}</h3> <span class="soft">Next episode: ${next > 0 && next !== p.next_episode ? `${next}, not saved` : p.next_episode}. Last disc: ${p.last_disc ? `disc ${p.last_disc}, ` : ''}${esc(low(fmtWhen(p.updated_at)))}</span></summary>
    <form class="stack-s" data-season data-series="${esc(p.series)}" data-n="${p.season}"><div class="cells">${cells.map(n => `<button type="button" data-do="season-pick" data-ep="${n}" class="${got.has(n) ? 'in' : ''}" aria-pressed="${n === next}" aria-label="Episode ${n}${got.has(n) ? ', ripped' : ''}${n === next ? ', next disc starts here' : ''}">${n}</button>`).join('')}</div>
    <div class="actions"><label class="next">Next disc starts at episode <input type="number" min="1" value="${p.next_episode}"></label>
      ${next !== p.next_episode && next > 0 ? '<button type="submit" class="primary">Save</button>' : ''}${p.next_episode > 1 ? '<button type="button" class="plain" data-do="season-reset">Reset to 1</button>' : ''}</div></form></details>`;
};

// ---- box sets ----

const boxSet = (b, open) => `<details class="folds boxset"${fold(`box-${b.kind}|${b.title}|${b.release}`, open)}><summary><h3>${esc([filmName(b), b.release_name].filter(Boolean).join(', '))}</h3> <span class="soft">${b.total ? `${b.ripped} of ${plural(b.total, 'disc')} ripped` : `${plural(b.ripped, 'disc')} ripped`}</span></summary>
  <div class="groups">${(b.groups || []).map(g => `<div><h4>${esc(g.name)}</h4><ul>${g.discs.map(d => `<li class="${d.ripped ? 'in' : ''}">${d.ripped && d.job_id ? `<a href="#/discs/${encodeURIComponent(d.job_id)}">${esc(d.name || d.short)}</a>` : `<span>${esc(d.name || d.short)}</span>`}<span class="soft">${d.ripped ? esc(fmtWhen(d.at)) || 'Ripped' : 'Not ripped'}</span></li>`).join('')}</ul></div>`).join('')}</div>
</details>`;

export const render = (s, redraw) => {
  const films = s.status.film_sets, seasons = s.series || [];
  // The record knows a series by a number; the discs know its name.
  const names = {};
  for (const j of s.all) if (j.identity?.kind === 'tv') for (const k of [j.identity.tmdb_id && `tmdb:${j.identity.tmdb_id}`, j.identity.tvdb_id && `tvdb:${j.identity.tvdb_id}`]) if (k) (names[k] ??= { title: j.identity.title, tvdb: j.identity.tvdb_id, discs: [] }).discs.push(j);
  return `<div class="stack wide-gap" data-key="sets">
    <div class="pagehead"><h1>Sets</h1>${tabs('sets')}</div>
    <section class="stack-s" data-key="films"><h2>Multi-disc movies</h2>
    ${films.length ? films.map(film).join('') : '<p class="soft">None. To mark a disc as part of a movie, open it and select Change title.</p>'}</section>
    <section class="stack-s" data-key="seasons"><h2>TV seasons</h2>
    ${seasons.length ? `<p class="lead">Used for discs not listed on TheDiscDB.</p>${seasons.map(p => season(p, s, names, redraw, seasons.length === 1)).join('')}
      <p class="soft key"><span class="in">Ripped</span><span class="at">Next disc</span></p>` : '<p class="lead">No seasons yet</p>'}</section>
    <section class="stack-s" data-key="boxes"><h2>Box sets</h2>
    ${s.boxsets === null ? '<p class="soft">Loading…</p>' : s.boxsets.length ? s.boxsets.map(b => boxSet(b, s.boxsets.length === 1)).join('') : '<p class="lead">No box sets yet</p>'}</section>
  </div>`;
};
