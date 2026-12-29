// The shelf: every disc that went through, with search. Discs of one film or
// one season stand together.
import { $, $$, esc, post, untilDone, toast, dialog, during, heading, outcome, plural, needsYou, failure, importFailed, kept, clearable, fmtBytes, fmtWhen, terminal, isTV, waitingPart, shareOf, filmName, picksOf, libraryKept } from './lib.js';
import { link, stageText, checkButton } from './now.js';

const FILTERS = [['all', 'All', () => true], ['needs', 'Needs attention', needsYou], ['done', 'Ripped', j => j.stage === 'done'], ['failed', 'Failed', j => !['', 'library'].includes(failure(j))], ['other', 'Skipped', j => ['skipped', 'cancelled', 'discarded'].includes(j.stage)]];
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

// ---- clearing records ----

const FAILURES = [['rip', 'Failed rips', ''], ['copy', 'Failed copies', 'Not in library. Reinsert the disc to finish.'], ['import', 'Failed imports', 'Can be ripped again.']];
const noteOf = j => (FAILURES.find(f => f[0] === (['review', 'discarded'].includes(j.stage) || failure(j) === 'library' ? 'import' : failure(j))) || [])[2] || '';

// A review that is still open is finished from its record.
export const clearButton = (j, s) => clearable(j) && !s.status.reviews.includes(j.id)
  ? `<button data-do="clear" data-id="${esc(j.id)}" data-name="${esc(heading(j))}" data-note="${esc(noteOf(j))}">Clear</button>` : '';

// The files in the staging folder go with their records. Only those shown to
// the person are deleted.
const stagedFor = async ids => ids.length ? (await post('/api/history/clear/files', { ids })).files : [];
const sizeOfAll = files => fmtBytes(files.reduce((n, f) => n + f.size, 0));
const LIBRARY = { none: 'Not in library', incomplete: 'Incomplete in library', other: 'Already in library' };
const filesHTML = files => `<div class="scroll staged"><table><thead><tr><th scope="col">File</th><th scope="col">Size</th><th scope="col">Library</th></tr></thead><tbody>${files.map(f => `<tr><th scope="row">${esc(f.path.split('/').pop())}</th><td class="num">${esc(fmtBytes(f.size))}</td><td>${f.extra ? 'Extra' : LIBRARY[f.library] || ''}</td></tr>`).join('')}</tbody></table></div>`;
const deletes = files => {
  const only = files.filter(f => !f.extra && f.library !== 'other').length;
  return `Deletes ${plural(files.length, 'file')} (${sizeOfAll(files)}) from the staging folder${only ? `, ${only} not in library` : ''}.`;
};

const clear = async (ids, files) => {
  const r = await untilDone('POST', '/api/history/clear', { ids, files });
  toast([r.cleared && `${plural(r.cleared, 'record')} cleared`, r.files && `${plural(r.files, 'file')} deleted`, r.kept && `${plural(r.kept, 'record')} kept: ${r.error || 'in use or imported'}`].filter(Boolean).join('. ') || 'Already cleared', r.kept > 0);
  return r.cleared;
};

// clearFailed asks which kinds go. A failed copy or import has files that
// are finished from its record, so those are not ticked beforehand.
const clearFailed = async (jobs, refresh) => {
  const kinds = FAILURES.map(([kind, name, note]) => ({ kind, name, note, ids: jobs.filter(j => failure(j) === kind && clearable(j)).map(j => j.id) })).filter(k => k.ids.length);
  const files = await stagedFor(kinds.flatMap(k => k.ids));
  kinds.forEach(k => { k.files = files.filter(f => k.ids.includes(f.id)); });
  const d = dialog(`<h2>Clear failed records</h2><p>This cannot be undone.</p>
    <ul class="kinds">${kinds.map(k => `<li><label class="check"><input type="checkbox" value="${k.kind}"${k.note || k.files.length ? '' : ' checked'}> ${esc(k.name)} (${k.ids.length})</label>${k.note ? `<p class="small soft">${esc(k.note)}</p>` : ''}${k.files.length ? `<p class="small">${esc(deletes(k.files))}</p><details><summary class="small">Show files</summary>${filesHTML(k.files)}</details>` : ''}</li>`).join('')}</ul>
    <div class="actions end"><button data-close>Cancel</button><button class="danger" data-yes></button></div>`);
  const yes = $('[data-yes]', d), chosen = () => kinds.filter(k => $(`[value=${k.kind}]`, d).checked);
  const show = () => {
    const ks = chosen(), n = ks.flatMap(k => k.ids).length, list = ks.flatMap(k => k.files);
    yes.textContent = n ? `Clear ${plural(n, 'record')}${list.length ? `, delete ${plural(list.length, 'file')}` : ''}` : 'Clear';
    yes.disabled = !n;
  };
  const boxes = $$('input', d);
  boxes.forEach(x => { x.onchange = show; });
  yes.onclick = async () => {
    const ks = chosen();
    boxes.forEach(x => { x.disabled = true; });
    await during(yes, 'Clearing…', async () => { await clear(ks.flatMap(k => k.ids), ks.flatMap(k => k.files)); d.close(); refresh(); });
    boxes.forEach(x => { x.disabled = false; });
    show();
  };
  show();
};

const askClear = (name, note, files) => new Promise(done => {
  const d = dialog(`<h2>Clear ${esc(name)}?</h2><p>${esc([files.length ? deletes(files) : 'Removes the record.', note, 'This cannot be undone.'].filter(Boolean).join(' '))}</p>${files.length ? filesHTML(files) : ''}
    <div class="actions end"><button data-close>Cancel</button><button class="danger" data-yes>${files.length ? `Clear and delete ${plural(files.length, 'file')}` : 'Clear'}</button></div>`, files.length ? '' : 'ask');
  let ok = false;
  $('[data-yes]', d).onclick = () => { ok = true; d.close(); };
  d.addEventListener('close', () => done(ok));
});

export const actions = {
  'clear-failed': (b, s, refresh) => during(b, 'Checking files…', () => clearFailed(found(s), refresh)),
  clear: async (b, s, refresh) => {
    const { id, name, note } = b.dataset, files = await during(b, 'Checking files…', () => stagedFor([id]));
    if (!files || !await askClear(name, note, files)) return;
    during(b, 'Clearing…', async () => {
      if (await clear([id], files) && location.hash === link({ id })) location.hash = '#/discs';
      else refresh();
    });
  },
};

// ---- the list ----

// entry is what the shelf says about a disc, or about the discs of one set.
const entry = (g, s) => {
  const j = g[0], id = j.identity || {}, set = setOf(j), film = set && j.part, outs = g.map(outcome);
  const waiting = film && g.some(waitingPart) && s.status.film_sets.find(f => (id.tmdb_id && f.tmdb_id === id.tmdb_id) || f.title === id.title);
  const chips = set && (g.length > 1 || film);
  const name = !chips ? heading(j) : film ? filmName(id) : `${id.title}, season ${id.season || 1}`;
  let { mark, text } = outs.find(o => o.mark !== 'done') || outs[0], to = link(j);
  const live = !terminal(j.stage), pct = shareOf(j);
  if (live) text = stageText(j) + (pct > 0 && pct < 100 ? `, ${Math.floor(pct)}%` : '');
  else if (waiting) { text = `${Object.keys(waiting.parts).length} of ${plural(waiting.total, 'disc')} ripped`; to = '#/sets'; }
  else if (chips && mark === 'done') {
    const files = g.flatMap(x => (x.outputs || []).filter(o => !o.extra)), given = g.reduce((n, x) => n + libraryKept(x), 0), n = files.filter(o => !kept(o)).length;
    text = g.some(x => x.part?.marked) ? 'Marked as done' : [film ? (given ? '' : `Movie imported${g.length > 1 ? `, ${g.length} discs joined` : ''}`) : n && `${plural(n, 'episode')} imported`, given && `${plural(given, 'library file')} kept`].filter(Boolean).join(', ');
  }
  else if (!chips) text = text.replace(/, [\d.]+ [KMGT]B$/, '');
  const sorted = [...g].sort((a, b) => numberOf(a) - numberOf(b)), types = [...new Set(g.map(typeOf).filter(Boolean))];
  return { key: j.id, job: j, name, href: to, text, live, pct: live ? pct : null, cls: needsYou(j) ? 'you' : mark === 'warn' ? 'care' : mark === 'failed' ? 'bad' : '', types: types.join(', '), size: fmtBytes(g.reduce((n, x) => n + sizeOf(x), 0)),
    when: live ? 'Now' : fmtWhen(j.finished_at || j.started_at), clear: view.filter === 'failed' ? clearButton(j, s) : '',
    chips: !chips ? [] : [...sorted.map(x => ({ name: numberOf(x) ? `Disc ${numberOf(x)}` : x.label || 'Disc', href: link(x) })), ...(waiting?.missing || []).filter(n => !waiting.coming?.includes(n)).map(n => ({ name: `Disc ${n} missing`, gone: true }))] };
};
export const chipsHTML = r => r.chips.length ? `<span class="chips">${r.chips.map(c => c.gone ? `<span class="chip gone">${esc(c.name)}</span>` : `<a class="chip" href="${c.href}">${esc(c.name)}</a>`).join('')}</span>` : '';
const row = r => `<tr data-key="${esc(r.key)}"><th scope="row"><a href="${r.href}">${esc(r.name)}</a>${chipsHTML(r)}</th>
    <td class="what ${r.cls}">${esc(r.text)}</td><td class="wide">${esc(r.types)}</td><td class="num wide">${esc(r.size)}</td>
    <td class="num when${view.filter === 'failed' ? ' wide' : ''}">${esc(r.when)}</td>${view.filter === 'failed' ? `<td class="num">${r.clear}</td>` : ''}</tr>`;

const found = s => {
  const q = view.text.trim().toLowerCase(), test = FILTERS.find(f => f[0] === view.filter)[2];
  return s.all.filter(j => test(j) && (!q || [heading(j), j.label, ...picksOf(j).map(p => p.episode_title)].some(x => (x || '').toLowerCase().includes(q))));
};

// model is the page for a theme that draws the discs its own way (app/themes).
export const model = s => {
  const sets = new Map(), rows = [], failed = view.filter === 'failed';
  for (const j of found(s)) {
    const key = setOf(j);
    if (key && sets.has(key)) { sets.get(key).push(j); continue; }
    const g = [j];
    if (key) sets.set(key, g);
    rows.push(g);
  }
  // What can be done to all the failed discs listed.
  const bulk = failed ? [rows.some(g => g.some(importFailed)) && checkButton, rows.some(g => g.some(clearable)) && '<button data-do="clear-failed">Clear failed</button>'].filter(Boolean) : [];
  const st = s.stats, ripped = st ? (st.discs.done || 0) + (st.discs.review || 0) : 0;
  const list = rows.slice(0, view.shown).map(g => entry(g, s));
  return { failed, rows: list, pick: list.find(r => r.key === view.pick) || list[0], tabs: tabs('all'),
    stats: ripped ? `${plural(ripped, 'disc')} ripped, ${fmtBytes(st.bytes)}, ${Math.round(st.video_seconds / 3600)} hours, ${st.verified} verified, ${plural(st.imported, 'title')} imported${st.busy_seconds > 0 ? `, ${(st.bytes / st.busy_seconds / 1e6).toFixed(0)} MB/s average` : ''}` : '',
    find: `<label class="f grow"><span>Search</span><input type="search" id="find-disc" value="${esc(view.text)}" placeholder="Title, episode or disc label"></label>`,
    show: `<span class="choice" role="group" aria-label="Show">${FILTERS.map(([v, n]) => `<button data-do="filter" data-filter="${v}" aria-pressed="${v === view.filter}">${n}</button>`).join('')}</span>`,
    bulk: bulk.length ? `<div class="actions" data-key="bulk"><strong>${rows.length} failed</strong>${bulk.join('')}</div>` : '',
    none: rows.length ? '' : `<p class="lead" data-key="none">${s.all.length ? 'No matches' : 'No discs yet'}</p>`,
    more: rows.length > view.shown ? `<div class="actions" data-key="more"><button data-do="more">Show ${Math.min(60, rows.length - view.shown)} more of ${rows.length}</button></div>` : '' };
};
// frame is the page around the discs, the same in every theme.
export const frame = (m, list) => `<div class="stack" data-key="discs">
    <div class="pagehead"><h1>Shelf</h1>${tabs('all')}</div>
    ${m.stats ? `<p class="lead" data-key="stats">${m.stats}</p>` : ''}
    <div class="filters" data-key="filters">${m.find}
      ${m.show}</div>
    ${m.bulk}
    ${m.none || list}
    ${m.more}
  </div>`;
export const render = s => {
  const m = model(s);
  return frame(m, `<table class="shelf" data-key="shelf"><thead><tr><th scope="col">Title</th><th scope="col">Status</th><th scope="col" class="wide">Disc</th><th scope="col" class="num wide">Size</th><th scope="col" class="num${m.failed ? ' wide' : ''}">Date</th>${m.failed ? '<th scope="col"><span class="sr">Clear</span></th>' : ''}</tr></thead><tbody>${m.rows.map(row).join('')}</tbody></table>`);
};
