// The shelf: every disc that went through, with search. Discs of one film or
// one season stand together.
import { esc, heading, outcome, plural, needsYou, fmtBytes, fmtWhen, terminal, isTV, waitingPart, shareOf, filmName, listWords, picksOf } from './lib.js';
import { link, stageText } from './now.js';

const FILTERS = [['all', 'All', () => true], ['needs', 'Needs attention', needsYou], ['done', 'Ripped', j => j.stage === 'done'], ['failed', 'Failed', j => j.stage === 'failed'], ['other', 'Skipped', j => j.stage === 'skipped' || j.stage === 'cancelled']];
export const view = { text: '', filter: 'all', shown: 60 };

export const tabs = cur => `<nav class="choice" aria-label="Shelf">${[['all', '#/discs', 'All discs'], ['sets', '#/sets', 'Sets'], ['list', '#/checklist', 'Checklist']].map(([k, to, n]) => `<a href="${to}"${k === cur ? ' aria-current="page"' : ''}>${n}</a>`).join('')}</nav>`;

const sizeOf = j => (j.outputs || []).reduce((n, o) => n + (o.size || 0), 0) || (terminal(j.stage) ? 0 : picksOf(j).reduce((n, p) => n + (p.title.size_bytes || 0), 0));
const typeOf = j => /dvd/i.test(j.disc_type || '') ? 'DVD' : /blu-?ray|bd/i.test(j.disc_type || '') ? 'Blu-ray' : j.disc_type || '';
const numberOf = j => j.part?.number || j.identity?.disc || 0;
// What a disc is one of several of; '' when it stands alone.
const setOf = j => {
  const id = j.identity || {};
  if (j.stage !== 'done' || j.contribute || needsYou(j)) return '';
  if (j.part) return `film|${id.tmdb_id || id.title}`;
  return isTV(j) ? `tv|${id.tmdb_id || id.tvdb_id || id.title}|${id.season || 1}` : '';
};

const row = (g, s) => {
  const j = g[0], id = j.identity || {}, set = setOf(j), film = set && j.part, outs = g.map(outcome);
  const waiting = film && g.some(waitingPart) && s.status.film_sets.find(f => (id.tmdb_id && f.tmdb_id === id.tmdb_id) || f.title === id.title);
  const chips = set && (g.length > 1 || film);
  const name = !chips ? heading(j) : film ? filmName(id) : `${id.title}, season ${id.season || 1}`;
  let { mark, text } = outs.find(o => o.mark !== 'done') || outs[0], to = link(j);
  const live = !terminal(j.stage), pct = shareOf(j);
  if (live) text = stageText(j) + (pct > 0 && pct < 100 ? `, ${Math.floor(pct)}%` : '');
  else if (waiting) { text = `${Object.keys(waiting.parts).length} of ${plural(waiting.total, 'disc')} ripped`; to = '#/sets'; }
  else if (chips && mark === 'done') text = film ? `Movie imported${g.length > 1 ? `, ${g.length} discs joined` : ''}` : `${plural(g.reduce((n, x) => n + (x.outputs || []).filter(o => !o.extra).length, 0), 'episode')} imported`;
  else if (!chips) text = text.replace(/, [\d.]+ [KMGT]B$/, '');
  const sorted = [...g].sort((a, b) => numberOf(a) - numberOf(b)), types = [...new Set(g.map(typeOf).filter(Boolean))];
  return `<tr data-key="${esc(j.id)}"><th scope="row"><a href="${to}">${esc(name)}</a>${chips ? `<span class="chips">${sorted.map(x => `<a class="chip" href="${link(x)}">${numberOf(x) ? `Disc ${numberOf(x)}` : esc(x.label || 'Disc')}</a>`).join('')}${(waiting?.missing || []).map(n => `<span class="chip gone">Disc ${n} missing</span>`).join('')}</span>` : ''}</th>
    <td class="what ${needsYou(j) ? 'you' : mark === 'warn' ? 'care' : mark === 'failed' ? 'bad' : ''}">${esc(text)}</td><td class="wide">${esc(types.join(', '))}</td><td class="num wide">${esc(fmtBytes(g.reduce((n, x) => n + sizeOf(x), 0)))}</td>
    <td class="num when">${live ? 'Now' : esc(fmtWhen(j.finished_at || j.started_at))}</td></tr>`;
};

export const render = s => {
  const q = view.text.trim().toLowerCase();
  const test = FILTERS.find(f => f[0] === view.filter)[2];
  const found = s.all.filter(j => test(j) && (!q || [heading(j), j.label, ...picksOf(j).map(p => p.episode_title)].some(x => (x || '').toLowerCase().includes(q))));
  const sets = new Map(), rows = [];
  for (const j of found) {
    const key = setOf(j);
    if (key && sets.has(key)) { sets.get(key).push(j); continue; }
    const g = [j];
    if (key) sets.set(key, g);
    rows.push(g);
  }
  const st = s.stats, ripped = st ? (st.discs.done || 0) + (st.discs.review || 0) : 0;
  return `<div class="stack" data-key="discs">
    <div class="pagehead"><h1>Shelf</h1>${tabs('all')}</div>
    ${ripped ? `<p class="lead" data-key="stats">${plural(ripped, 'disc')} ripped, ${fmtBytes(st.bytes)}, ${Math.round(st.video_seconds / 3600)} hours, ${st.verified} verified, ${plural(st.imported, 'title')} imported${st.busy_seconds > 0 ? `, ${(st.bytes / st.busy_seconds / 1e6).toFixed(0)} MB/s average` : ''}</p>` : ''}
    <div class="filters" data-key="filters"><label class="f grow"><span>Search</span><input type="search" id="find-disc" placeholder="Title, episode or disc label"></label>
      <span class="choice" role="group" aria-label="Show">${FILTERS.map(([v, n]) => `<button data-do="filter" data-filter="${v}" aria-pressed="${v === view.filter}">${n}</button>`).join('')}</span></div>
    ${rows.length ? `<table class="shelf" data-key="shelf"><thead><tr><th scope="col">Title</th><th scope="col">Status</th><th scope="col" class="wide">Disc</th><th scope="col" class="num wide">Size</th><th scope="col" class="num">Date</th></tr></thead><tbody>${rows.slice(0, view.shown).map(g => row(g, s)).join('')}</tbody></table>`
      : `<p class="lead" data-key="none">${s.all.length ? 'No matches' : 'No discs yet'}</p>`}
    ${rows.length > view.shown ? `<div class="actions" data-key="more"><button data-do="more">Show ${Math.min(60, rows.length - view.shown)} more of ${rows.length}</button></div>` : ''}
  </div>`;
};
