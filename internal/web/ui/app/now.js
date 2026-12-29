// The front page: the current status, a player for each drive, the picture of
// what is being ripped, what just finished, and what needs a person.
import { esc, heading, outcome, plural, fmtBytes, fmtSpeed, fmtLeft, fmtDur, fmtWhen, fmtElapsed, listWords, cap, terminal, isMovie, isTV, shareOf, picksOf, outputsOf, pickCode, pickName, failure, held, incomplete, libraryState, chooseText, libraryText, ripText, fileName, titlesOf, importing, fileState, verification, verified, filmName, nextDisc, inRadarr, doneButton, canRetitle, disc, canInstall, updateState } from './lib.js';
import { display, player, powerOn, DISC, ring, changer, cassette, when, noon, spinup, count, lcd, segments, seg, clock, inTime, mini } from './display.js';
import { calm } from './lcd.js';
import { screenHTML, screenOf } from './pictures.js';
import { fold as folds, FEW } from './folds.js';

export const link = j => `#/discs/${encodeURIComponent(j.id)}`;
const verbs = { rip: 'Ripping', remux: 'Processing', copy: 'Copying', backup: 'Backing up disc', join: 'Joining discs' };
const act = (j, ...kinds) => (j.activities || []).find(a => kinds.includes(a.kind));
const joins = j => !!act(j, 'join') || /joining/.test(j.message || '');
const queued = j => /waiting/.test(j.message || '');

export const stageText = j => {
  const n = picksOf(j).length, unit = isTV(j) ? 'episode' : 'title';
  switch (j.stage) {
    case 'queued': case 'scanning': return 'Scanning disc';
    case 'identifying': return 'Identifying';
    case 'selecting': return 'Selecting titles';
    case 'ripping': return j.waiting_space ? 'Waiting for disk space' : act(j, 'backup') ? 'Backing up disc' : n > 1 ? `Ripping ${unit} ${Math.max(1, j.current || 1)} of ${n}` : isMovie(j) ? 'Ripping movie' : 'Ripping';
    case 'postprocessing': return joins(j) ? 'Joining discs' : j.waiting_space ? 'Waiting for disk space' : 'Processing';
    case 'delivering': return queued(j) ? 'Waiting to copy' : 'Copying to library';
    case 'handoff': return importing(j);
    case 'labelling': return 'Waiting for labels';
  }
  return cap(j.message || j.stage);
};

// ---- the drives' names ----

export const nameOf = (s, path) => {
  const all = s.status.drives, i = all.findIndex(d => d.path === path);
  return i < 0 ? path : all[i].name || (all.length === 1 ? 'Disc drive' : `Drive ${i + 1}`);
};
// ---- how long a disc still takes ----

// What is read and what there is to read, over all titles of the disc.
const readSoFar = j => {
  const b = act(j, 'backup'), a = act(j, 'rip');
  if (b) return { done: b.done, total: b.total, speed: b.speed };
  const sizes = picksOf(j).map(p => p.title.size_bytes || 0), at = Math.max(0, (j.current || 1) - 1);
  const sum = l => l.reduce((n, x) => n + x, 0);
  if (!a || !a.total || sizes.some(x => !x)) return null;
  return { done: sum(sizes.slice(0, at)) + a.done, total: sum(sizes), speed: a.speed };
};
// The estimate moves a little with every reading; the page only moves with
// it when it is off by more than a minute.
const said = {};
export const readyAt = j => {
  if (j.waiting_space) return null;
  const r = j.stage === 'ripping' && readSoFar(j);
  if (!r || !(r.speed > 0)) return j.stage === 'ripping' && said[j.id] > Date.now() ? said[j.id] : null;
  const at = Date.now() + (r.total - r.done) / r.speed * 1000;
  if (!said[j.id] || Math.abs(said[j.id] - at) > 70000) said[j.id] = at;
  return said[j.id];
};

// ---- what needs a person ----

// Radarr or Sonarr may have finished an import that was given up here.
export const checkButton = '<button data-do="check-imports">Check imports</button>';

// needs lists what only a person can do. Films waiting for a disc are asked
// for at the drive instead.
export const needs = s => {
  const out = [], add = (key, what, more, action = '', job = null) => out.push({ key, what, more, action, job });
  for (const d of s.status.drives.filter(d => d.last_error)) add('e' + d.path, `${nameOf(s, d.path)} not responding`, `${cap(d.last_error)}. Check cable and power.`, '<a class="btn" href="#/settings/setup-check">Setup check</a>');
  for (const j of s.jobs.filter(j => j.stage === 'labelling')) add('l' + j.id, `Label titles: ${heading(j)}`, `${nameOf(s, j.drive)}. Ripping starts after labeling.`, `<a class="btn you" href="${link(j)}">Label titles</a>`, j);
  for (const id of s.status.reviews) {
    const j = s.history.find(h => h.id === id) || { id, label: 'a disc' };
    const size = (j.outputs || []).reduce((n, o) => n + (o.size || 0), 0);
    add('r' + id, `Review ${heading(j)}`, `${size ? `${fmtBytes(size)} ripped. ` : ''}Not imported yet.`, `<a class="btn you" href="${link(j)}">Review</a>`, j);
  }
  for (const f of s.status.film_sets.filter(f => f.error && !f.joining)) {
    const has = inRadarr(f), show = '<a class="btn" href="#/sets">Show discs</a>';
    if (has) add('f' + f.id, `Already in Radarr: ${filmName(f)}`, `${has}. Discs not joined here.`, doneButton(f, true) + show, { identity: { ...f, kind: 'movie' } });
    else add('f' + f.id, `Joining failed: ${filmName(f)}`, `${cap(f.error)}.${/^file of disc/.test(f.error) ? '' : ' Ripped discs are kept.'}`, `<button class="you" data-do="film-finish" data-id="${esc(f.id)}">Retry</button>${show}`, { identity: { ...f, kind: 'movie' } });
  }
  // More than a few of one kind take one line, or they push everything else
  // off the page. s.all has a disc being worked on again only as it runs.
  const several = (kind, what, more, action = '', filter = 'failed', only = () => true) => {
    const jobs = s.all.filter(j => failure(j) === kind && only(j));
    if (jobs.length <= 3) return jobs;
    add(kind + what, `${jobs.length} ${what}`, more, `<button class="you" data-do="show-failed" data-filter="${filter}">Show</button>${action}`);
    return [];
  };
  for (const j of several('copy', 'copies failed', 'Rips kept. Discs not needed.')) add('d' + j.id, `Copy failed: ${heading(j)}`, [j.error && cap(j.error) + '.', 'Rip kept. Disc not needed.'].filter(Boolean).join(' '), `<button class="you" data-do="redeliver" data-id="${esc(j.id)}">Retry copy</button><a class="btn" href="${link(j)}">Details</a>`, j);
  for (const j of several('import', 'imports failed', 'Files are in the staging folder.', checkButton)) {
    const why = (j.outputs || []).filter(o => !held(o)).map(o => o.import || '').find(x => /^not /.test(x)) || '';
    add('i' + j.id, `Import failed: ${heading(j)}`, cap(why.replace(/^not (imported|placed): /, '')), `<button class="you" data-do="retry-import" data-id="${esc(j.id)}">Retry import</button><a class="btn" href="${link(j)}">Details</a>`, j);
  }
  for (const j of [...several('library', 'discs incomplete in library', 'Not imported. Rips are in the staging folder.', '', 'needs', incomplete), ...several('library', 'discs already in library', 'Not imported. Choose which files to keep.', '', 'needs', j => !incomplete(j))]) {
    const files = j.outputs.filter(held), one = files.length === 1 && files[0];
    add('b' + j.id, `${libraryState(j)}: ${heading(j)}`, one ? `${isTV(j) ? fileName(j, one) + '. ' : ''}New rip: ${ripText(one, j)}. Library file: ${libraryText(one)}.` : `${plural(titlesOf(j, files), isTV(j) ? 'episode' : 'title')}. Not imported.`, `<button class="you" data-do="library" data-id="${esc(j.id)}">${chooseText(j)}</button><a class="btn" href="${link(j)}">Details</a>`, j);
  }
  const staged = s.status.staged;
  if (staged?.files) add('staged', `${plural(staged.files, 'staged copy', 'staged copies')} left over`, `Already imported.${staged.bytes ? ` ${fmtBytes(staged.bytes)} in the staging folder.` : ''}`, `<button data-do="delete-staged" data-files="${staged.files}" data-bytes="${staged.bytes}">Delete</button>`);
  const st = s.status.storage;
  if (st && st.state && st.state !== 'ok') {
    add('storage', st.state === 'slow' ? 'Library folder slow' : 'Library folder unavailable', `${st.path}${st.error ? ': ' + st.error : ''}. ${st.state === 'slow' ? 'Copying may take longer.' : 'Copying is paused.'}`);
  } else if (st?.free_bytes && st.free_bytes < 100e9) {
    add('storage', `Library low on space: ${fmtBytes(st.free_bytes)} free`, st.path);
  }
  const key = s.status.makemkv_key;
  if (key) add('key', key.title, key.detail, `<a class="btn${key.newer ? ' you' : ''}" href="${esc(key.url)}" target="_blank" rel="noopener">${key.newer ? 'Get new key' : 'MakeMKV forum'}</a>${key.in_settings ? '<a class="btn" href="#/settings/makemkv">Enter key</a>' : ''}`);
  return out;
};

// The list is last on the page and folds. This browser remembers which.
let folded = false;
try { folded = localStorage.getItem('mr-needs-folded') === '1'; } catch { /* private window */ }
export const fold = shut => { if (shut === folded) return; folded = shut; try { localStorage.setItem('mr-needs-folded', shut ? '1' : '0'); } catch { /* private window */ } };
const attention = list => `<details class="panel asks" data-key="needs"${folded ? '' : ' open'}><summary><h2>Needs attention</h2><span class="count">${list.length}</span></summary>
      <ul>${list.map(n => `<li data-key="${esc(n.key)}"><div><h3>${esc(n.what)}</h3>${n.more ? `<p>${esc(n.more)}</p>` : ''}</div>${n.action ? `<div class="actions">${n.action}</div>` : ''}</li>`).join('')}</ul></details>`;

// ---- the titles of a disc in a drive ----

// One line per title that stays put while its state moves on.
const titleLines = j => {
  const picks = picksOf(j), movie = isMovie(j), outs = outputsOf(j);
  const acts = Object.fromEntries((j.activities || []).map(a => [`${a.kind}:${a.item}`, a]));
  const items = new Set(), meter = p => `<div class="meter"><i style="width:${p.toFixed(1)}%"></i></div>`;
  const lines = picks.map((p, i) => ({ p, i })).sort((a, b) => (a.p.season || 0) - (b.p.season || 0) || (a.p.episode || 0) - (b.p.episode || 0) || a.i - b.i).map(({ p, i }) => {
    const item = p.episode ? `S${String(p.season).padStart(2, '0')}E${String(p.episode).padStart(2, '0')}` : `title ${p.title.id}`;
    items.add(item);
    const o = outs[p.title.id], live = acts[`copy:${item}`] || acts[`remux:${item}`] || acts[`rip:${item}`];
    let cls = 'dim', state = 'Waiting', bar = '';
    if (o) {
      state = fileState(j, o); cls = /^Not /.test(state) ? 'care' : '';
    } else if (live) {
      cls = ''; state = [live.percent >= 0 ? `${verbs[live.kind]} ${Math.floor(live.percent)}%` : verbs[live.kind], live.kind === 'rip' ? '' : fmtSpeed(live.speed)].filter(Boolean).join(', ');
      if (live.percent >= 0) bar = meter(live.percent);
    } else if (j.stage !== 'ripping' || i < (j.current || 1) - 1) state = 'Ripped';
    else if (i === (j.current || 1) - 1) { // its size is unknown, so there is no speed
      if (!j.waiting_space) cls = '', state = j.progress > 0 ? `Ripping ${Math.floor(j.progress)}%` : 'Ripping';
    }
    const more = [fmtDur(p.title.duration), fmtBytes(o?.size || p.title.size_bytes)].filter(Boolean).join(', ');
    return { busy: !!live && live.kind !== 'rip', bad: cls === 'care', read: !/^(Waiting|Ripping)/.test(state), copied: !!o, imported: /^Imported/.test(state), html: `<li data-key="${p.title.id}"><strong>${esc(pickCode(p, movie))}</strong><span>${esc(pickName(p, j))} <span class="dim">${esc(more)}</span></span><span class="state ${cls}">${esc(state)}</span>${bar}</li>` };
  });
  // Steps that belong to no single title, like joining a film's discs.
  const other = (j.activities || []).filter(a => !items.has(a.item) && a.kind !== 'backup').map(a => `<li data-key="act-${esc(a.kind)}"><strong>${esc(verbs[a.kind] || cap(a.kind))}</strong><span class="dim">${esc([a.total ? `${fmtBytes(a.done)} of ${fmtBytes(a.total)}` : fmtBytes(a.done), fmtSpeed(a.speed), fmtLeft(a.eta_seconds)].filter(Boolean).join(', '))}</span>${a.percent >= 0 ? meter(a.percent) : ''}</li>`);
  // One title alone is what the display already shows.
  const show = lines.some(l => l.busy || l.bad), list = l => l.length ? `<ul class="titles">${l.join('')}</ul>` : '';
  if (lines.length < 2) return list([...(show ? lines.map(l => l.html) : []), ...other]);
  const [is, word] = j.stage === 'handoff' ? ['imported', 'imported'] : j.stage === 'delivering' || j.stage === 'postprocessing' && lines.some(l => l.copied) ? ['copied', 'copied'] : ['read', 'ripped'], bad = lines.filter(l => l.bad).length;
  return `<details class="folds"${folds(`titles-${j.id}`, lines.length <= FEW)}><summary>${picks.every(p => p.episode) ? 'Episodes' : 'Titles'} <span class="dim">${lines.filter(l => l[is]).length} of ${lines.length} ${word}</span>${bad ? ` <span class="care">${bad} not imported</span>` : ''}</summary>${list(lines.map(l => l.html))}</details>${list(other)}`;
};

// ---- what the display says ----

const legendsOf = j => [
  /dvd/i.test(j.disc_type || '') ? 'DVD' : /blu-?ray|bd/i.test(j.disc_type || '') ? 'BD' : '',
  picksOf(j).some(p => (p.title.streams || []).some(x => /2160|3840/.test(x.video_size || ''))) ? '4K' : '',
  isMovie(j) ? 'MOVIE' : isTV(j) ? 'TV' : '', verified(j) ? 'VERIFIED' : ''];

const jobView = (j, d, s) => {
  const pct = shareOf(j), r = readSoFar(j), size = r ? `, ${fmtBytes(r.done) || '0 GB'} of ${fmtBytes(r.total)}` : '';
  const v = { title: heading(j), on: legendsOf(j), lines: [stageText(j)] };
  switch (j.stage) {
    case 'queued': case 'scanning': Object.assign(v, { kind: 'load', word: 'LOADING' }); break;
    case 'identifying': case 'selecting': Object.assign(v, { kind: 'find', word: 'FINDING' }); break;
    case 'labelling': Object.assign(v, { kind: 'label', word: 'READY', tone: 'you' }); break;
    case 'ripping': {
      if (j.waiting_space) { Object.assign(v, { kind: 'queue', word: 'QUEUED', lines: [cap(j.message || stageText(j))] }); break; }
      const at = readyAt(j);
      Object.assign(v, { kind: 'read', word: 'READING', pct, at: at && ['Done at', at] });
      v.lines[0] += size;
      break;
    }
    default: Object.assign(v, after(j));
  }
  if (d?.last_error) Object.assign(v, { kind: 'bad', word: 'OFFLINE', tone: 'bad', at: null, lines: ['Drive not responding. Check cable and power. The rip resumes when it reconnects.', cap(d.last_error)] });
  v.lines.push([verification(j), j.part && j.part.state !== 'joined' && `Disc ${j.part.number} of ${j.part.total}`,
    j.pending_title && `Will be imported as ${j.pending_title}`, j.contribute && 'TheDiscDB only, not ripping'].filter(Boolean).map(x => x.replace(/\.$/, '') + '.').join(' '));
  return v;
};
// The steps after the disc has been read.
const after = j => {
  const a = act(j, 'join', 'copy', 'remux'), pct = a && a.percent >= 0 ? a.percent : null;
  const lines = [a && a.total ? [`${fmtBytes(a.done) || '0 GB'} of ${fmtBytes(a.total)}${a.speed > 0 ? ` at ${fmtSpeed(a.speed)}` : ''}`, fmtLeft(a.eta_seconds)].filter(Boolean).join(', ') : stageText(j)];
  if (joins(j)) return { kind: 'join', word: 'JOINING', pct, lines: [`Joining discs${pct === null ? '' : `, ${Math.floor(pct)}%`}`] };
  if (j.waiting_space) return { kind: 'queue', word: 'QUEUED', lines: [cap(j.message || stageText(j))] };
  if (j.stage === 'delivering') return queued(j) && !a ? { kind: 'queue', word: 'QUEUED', lines: ['Waiting to copy'] } : { kind: 'copy', word: 'COPYING', pct, lines };
  if (j.stage === 'handoff') return { kind: 'find', word: 'IMPORTING', lines: [stageText(j)] };
  return { kind: 'copy', word: 'PROCESSING', pct, lines: [stageText(j)] };
};

// The film disc a free drive should get, one per drive.
const wanted = s => s.status.film_sets.filter(f => !f.joining && nextDisc(f)).map(f => ({ film: f, number: nextDisc(f) }));
const free = d => !d.last_error && d.status !== 'disc-ok' && !(d.job && !terminal(d.job.stage) && !d.job.ejected);

const MODES = [['', 'Rip'], ['label', 'Label first'], ['contribute', 'TheDiscDB only']];
const modeSelect = (d, s, inside) => {
  const manual = s.status.mode === 'manual', cur = d.next_disc || (manual ? 'label' : '');
  return `<label class="next">${inside ? 'This disc' : 'Next disc'} <select data-change="next" data-drive="${esc(d.path)}"${manual ? ' data-manual' : ''}>${(manual ? MODES.slice(1) : MODES).map(([v, n]) => `<option value="${v}"${v === cur ? ' selected' : ''}>${esc(!v && d.ignored ? 'Rip again' : n)}</option>`).join('')}</select></label>`;
};

// A job whose disc is out can still say that it rips.
const withoutDrive = j => j.stage === 'ripping' ? { ...j, stage: act(j, 'remux') ? 'postprocessing' : 'delivering' } : j;

// A drive nothing is being read in.
const restView = (d, s, want) => {
  const last = d.job, moving = last && !terminal(last.stage) ? last : null, manual = s.status.mode === 'manual';
  const starts = moving ? `Starts after ${heading(moving)}` : manual ? 'Scans the disc, then waits for labels' : 'Rips automatically';
  if (d.last_error) return { kind: 'bad', word: 'OFFLINE', tone: 'bad', title: 'Drive not responding', lines: ['Check cable and power.', cap(d.last_error)] };
  const same = d.status === 'disc-ok' && (s.status.finishing || []).find(j => j.id === d.finishing);
  if (same) return { kind: 'done', word: 'RIPPED', title: `Already ripped: ${heading(same)}`, on: legendsOf(same), lines: [stageText(withoutDrive(same))] };
  if (d.status === 'disc-ok' && moving) return { kind: 'queue', word: 'QUEUED', title: 'Next disc loaded', lines: [starts] };
  if (d.status === 'disc-ok' && d.ignored) {
    const before = s.history.find(h => d.label && h.label === d.label && h.stage === 'done');
    return { kind: 'done', word: 'RIPPED', title: `Already ripped: ${before ? heading(before) : d.label || 'this disc'}`, on: before ? legendsOf(before) : undefined,
      lines: [before && `${outcome(before).text}, ${fmtWhen(before.finished_at || before.started_at).replace('Yes', 'yes')}`] };
  }
  if (d.status === 'disc-ok') {
    const failed = last?.stage === 'failed';
    return { kind: failed ? 'bad' : 'none', word: failed ? 'FAILED' : 'STOPPED', tone: failed ? 'bad' : '', title: last ? heading(last) : d.label || 'Disc loaded', lines: [failed ? cap(last.error || 'rip failed') : 'Not ripping', failed ? 'Finished titles are kept for the next try' : ''] };
  }
  if (d.status === 'not-ready') return { kind: 'load', word: 'LOADING', title: 'Loading disc', lines: [] };
  const open = d.status === 'tray-open', v = open ? { kind: 'open', word: 'OPEN', tone: 'you' } : { kind: 'none', word: 'NO DISC' };
  if (!want) return { ...v, title: 'Insert a disc', lines: [starts] };
  const have = Object.keys(want.film.parts).map(Number).sort((a, b) => a - b), coming = want.film.coming || [];
  return { ...v, title: `Insert disc ${want.number}`, lines: [filmName(want.film), `Disc ${listWords(have)} of ${want.film.total} ripped${coming.length ? `, disc ${listWords(coming)} in progress` : ''}`] };
};

// ---- what moves on the displays ----

// What the Display button puts on the display of a rip. This browser remembers it.
const SCREENS = ['bars', 'snake', 'time'];
let screen = SCREENS[0];
try { screen = SCREENS.find(x => x === localStorage.getItem('mr-display')) || screen; } catch { /* private window */ }
export const nextScreen = () => { screen = SCREENS[(SCREENS.indexOf(screen) + 1) % SCREENS.length]; try { localStorage.setItem('mr-display', screen); } catch { /* private window */ } };

// The records have a disc only once it is copied; its drive has read it before.
const copying = (s, is) => (s.status.finishing || []).some(is);
const partOf = (film, number) => j => j.part?.number === number && !!j.identity && (film.tmdb_id ? j.identity.tmdb_id === film.tmdb_id : j.identity.title === film.title && j.identity.year === film.year);
const discsOf = (film, s) => Array.from({ length: film.total }, (_, i) => !!film.parts[i + 1] || copying(s, partOf(film, i + 1)));
// The set a disc belongs to: which of its discs are done, and which one this
// is. A film's discs are known from its record, a season's from TheDiscDB.
const setOf = (j, s) => {
  const cd = j.catalog_disc, p = j.part;
  let discs = [], at = -1;
  if (p?.total) {
    // The server names the set only once the disc has been copied.
    const id = j.identity || {}, have = s.status.film_sets.find(f => f.id === p.set || (id.tmdb_id ? f.tmdb_id === id.tmdb_id : f.title === id.title && f.year === id.year))?.parts || {};
    discs = Array.from({ length: p.total }, (_, i) => !!have[i + 1] || copying(s, partOf(id, i + 1))); at = p.number - 1;
  } else if (cd && isTV(j)) {
    const set = (s.boxsets || []).find(b => b.kind === cd.kind && b.title === cd.title && b.release === cd.release);
    const group = (set?.groups || []).find(g => g.discs.some(d => d.index === cd.index));
    if (group) { discs = group.discs.map(d => d.ripped || copying(s, ({ catalog_disc: c }) => c && c.kind === cd.kind && c.title === cd.title && c.release === cd.release && c.index === d.index)); at = group.discs.findIndex(d => d.index === cd.index); }
  }
  if (discs.length < 2 || discs.length > 8 || !(at in discs)) return null;
  discs[at] = false;
  return { discs, at };
};
// seasonDisc is the disc whose set only the box sets know, for main.js to load them.
export const seasonDisc = s => s.jobs.find(j => j.catalog_disc && isTV(j) && !j.ejected)?.id;

const spinning = { panel: spinup, on: [], hunt: true };
// dress adds the moving parts to what a display says.
const dress = (v, j, s) => {
  if (v.word === 'OFFLINE') return { ...v, panel: noon };
  if (v.kind === 'load') return { ...v, ...spinning, on: v.on, hunt: !v.on.some(Boolean), big: 'LOADING', lines: [v.lines[0], j.label || j.identity?.title ? v.title : '', ...v.lines.slice(1)] };
  if (v.kind === 'find') return { ...v, panel: spinup };
  if (!['read', 'copy', 'join'].includes(v.kind)) return v;
  const set = setOf(j, s), out = { ...v, lines: [...v.lines], roll: v.title.length > 22 && !calm.matches && segments(v.title) };
  if (set) {
    out.disc = changer(set.discs, set.at, v.pct ?? null);
    if (v.pct != null && v.kind !== 'join') out.lines[0] += `, ${Math.floor(v.pct)}%`;
  }
  if (v.kind === 'read' && screen !== 'time') {
    if (v.at) out.lines.splice(1, 0, `${v.at[0]} ${clock(v.at[1]).text}, ${inTime(v.at[1])}`);
    out.panel = screen === 'snake' && v.pct != null ? lcd('snake', 732, 300, { id: j.id, pct: Math.floor(v.pct) }) : lcd('bars', 568, 274, { id: j.id, speed: Math.round((act(j, 'rip', 'backup') || {}).speed || 0) });
  }
  return out;
};
const dressRest = (v, d, want, s) => {
  if (v.word === 'OFFLINE') return { ...v, panel: noon };
  if (v.kind === 'load') return { ...v, ...spinning, big: 'LOADING' };
  if (want && ['none', 'open'].includes(v.kind)) {
    const { total } = want.film;
    return { ...v, disc: total > 1 && total <= 8 ? changer(discsOf(want.film, s), want.number - 1) : undefined, panel: count('Disc', want.number, total) };
  }
  return v.word === 'NO DISC' ? { ...v, cls: 'sea', disc: '', panel: lcd('dolphins', 1272, 328, { id: d.path }) } : v;
};

// The displays come on once in a browser tab, and again after a restart.
const ON = 3600;
let cameOn = 0, redraw = () => {};
const comeOn = s => {
  if (cameOn || document.hidden) return;
  cameOn = 1;
  if (calm.matches) return;
  try { if (sessionStorage.getItem('mr-on') === s.status.started) return; sessionStorage.setItem('mr-on', s.status.started); } catch { return; }
  cameOn = Date.now();
  setTimeout(() => { cameOn = 1; redraw(); }, ON + 30);
};
export const signedOut = () => { try { sessionStorage.removeItem('mr-on'); } catch { /* private window */ } };

// When a disc is done it slows down and stops, COMPLETE blinks three times
// and the tray comes out with the disc on it.
const STOP = 1700, BLINK = 1900, SHOW = 14000, SLIDE = 1200;
const seen = {}, endings = {}, opened = {};
// follow compares each drive with what it did when the server was last asked.
export const follow = (s, draw) => {
  redraw = draw;
  for (const p in seen) if (!s.status.drives.some(d => d.path === p)) delete seen[p];
  for (const d of s.status.drives) {
    // What a page saw before it was put to sleep is too old to go by.
    const last = seen[d.path], was = last && Date.now() - last.at < 30000 ? last : null, now = d.job;
    // The disc is still needed after its last title, and a drive that dropped
    // out scans it again: the rip is over when the disc is out or the job is.
    const rip = now && !now.ejected && (now.stage === 'ripping' || was?.rip?.id === now.id && !terminal(now.stage)) ? now : null;
    if (was && was.status !== 'tray-open' && d.status === 'tray-open') opened[d.path] = Date.now();
    // A disc that was moved goes on in the other drive.
    if (was?.rip && was.rip.id !== rip?.id && !d.last_error && !s.status.drives.some(x => x !== d && x.job?.id === was.rip.id)) {
      // The history has a job only a moment after the drive says it is done.
      const j = now?.id === was.rip.id ? now : s.all.find(x => x.id === was.rip.id);
      if (j && !['failed', 'cancelled', 'skipped'].includes(j.stage) && !document.hidden && !calm.matches) {
        // The disc slows down if it was turning until now.
        const word = was.rip.stage === 'ripping' ? 'READING' : j.ejected || d.status === 'tray-open' ? 'EJECT' : '', skip = word ? 0 : STOP;
        endings[d.path] = { from: Date.now() - skip, word, job: was.rip, size: was.size };
        for (const ms of [STOP, STOP + BLINK, SHOW]) setTimeout(draw, ms - skip + 30);
      }
    }
    seen[d.path] = { at: Date.now(), status: d.status, rip, size: (rip && readSoFar(rip)?.total) || (rip && was?.rip?.id === rip.id ? was.size : 0) };
  }
};
// endingOf is what a drive shows of a disc that is done: phase halt, then
// complete, then out once the tray may come out. null when there is nothing.
const endingOf = d => {
  const e = endings[d.path], open = d.status === 'tray-open';
  if (!e) return null;
  const t = Date.now() - e.from, next = d.job && !terminal(d.job.stage) && !d.job.ejected && d.job.id !== e.job.id;
  e.open ||= open;
  // It is over early when the next disc goes in.
  if (t < 0 || t >= SHOW || d.last_error || next || (e.open && !open)) { delete endings[d.path]; return null; }
  // The titles stay until the tray comes out, so that the page moves only once.
  const phase = t < STOP ? 'halt' : t < STOP + BLINK ? 'complete' : 'out';
  return { phase, open, job: e.job, word: phase === 'halt' ? e.word : phase === 'out' && open ? 'OPEN' : 'COMPLETE', lamp: phase === 'halt' && e.word === 'READING' ? 'Reading' : 'Done', from: e.from,
    v: { title: heading(e.job), on: legendsOf(e.job), pct: 100, lines: [`Ripped${e.size ? `, ${fmtBytes(e.size)}` : ''}`] },
    list: phase === 'out' ? '' : titleLines({ ...e.job, stage: 'postprocessing', activities: [] }), slides: phase === 'out' && Date.now() - Math.max(e.from + STOP + BLINK, opened[d.path] || 0) < SLIDE };
};
const ending = d => {
  const e = endingOf(d);
  if (!e) return null;
  const v = { ...e.v, panel: when('Finished', e.from, ''), word: e.word };
  if (e.phase === 'halt') return { led: 'on', lamp: e.lamp, body: display({ ...v, kind: 'halt' }) + e.list, tray: null };
  if (e.phase === 'complete') return { led: 'on', lamp: e.lamp, body: display({ ...v, kind: 'done', big: 'COMPLETE', cls: 'blinks' }) + e.list, tray: null };
  return { ...(e.open ? {} : { led: 'on', lamp: e.lamp }), body: display({ ...v, kind: 'done', mark: e.open ? 'you' : '' }), tray: e.open ? DISC : null, slides: e.slides };
};
// onShow is a player with what it puts on for the moment, if anything. title
// is what the display says, list the titles below it.
const onShow = (d, p, title, list = '') => player({ ...p, body: p.body + list, slides: Date.now() - opened[d.path] < SLIDE, ...(Date.now() - cameOn < ON ? { body: powerOn(title) + list } : ending(d)) });

const modelText = d => [d.model, d.path].filter(Boolean).join(', ');
const cancelButton = j => `<button class="danger" data-do="cancel" data-id="${esc(j.id)}" data-name="${esc(heading(j))}">Cancel</button>`;
const jobButtons = j => (j.stage === 'labelling' ? `<a class="btn you" href="${link(j)}">Label titles</a>` : `<a class="btn" href="${link(j)}">Details</a>`)
  + (canRetitle(j) ? `<button data-do="title" data-id="${esc(j.id)}">Change title</button>` : '');

// driveOf is all there is to say about a drive, and what can be done with it.
const driveOf = (d, s, want) => {
  const j = d.job && !terminal(d.job.stage) && !d.job.ejected ? d.job : null, cover = want && { identity: { kind: 'movie', tmdb_id: want.film.tmdb_id } }, base = { d, j, want, cover, key: d.path, name: nameOf(s, d.path), model: modelText(d) };
  if (j) {
    const [led, lamp] = d.last_error ? ['bad', 'Not responding'] : j.stage === 'labelling' ? ['you', 'Needs labels'] : j.waiting_space ? ['off', 'Waiting'] : ['on', 'Reading'];
    return { ...base, led, lamp, v: jobView(j, d, s), speed: (act(j, 'rip', 'backup') || {}).speed || 0, list: j.contribute || j.stage === 'labelling' ? '' : titleLines(j), buttons: jobButtons(j), cancel: cancelButton(j) };
  }
  const inside = d.status === 'disc-ok', open = d.status === 'tray-open';
  const [led, lamp] = d.last_error ? ['bad', 'Not responding'] : open ? ['you', 'Tray open'] : ['off', inside ? 'Idle' : 'Empty'];
  return { ...base, led, lamp, open, v: restView(d, s, want), speed: 0, list: '', mode: modeSelect(d, s, inside),
    rip: inside && !d.next_disc && !d.finishing && !(d.job && !terminal(d.job.stage)) ? `<button data-do="rescan" data-drive="${esc(d.path)}">${s.status.mode === 'manual' ? 'Scan disc' : d.ignored ? 'Rip again' : 'Rip'}</button>` : '',
    eject: open ? '' : `<button data-do="eject" data-drive="${esc(d.path)}">Open tray</button>`, sets: want ? '<a class="end" href="#/sets">Show discs</a>' : '' };
};

const deck = (d, s, want) => {
  const x = driveOf(d, s, want), { j, v } = x;
  if (j) return onShow(d, { ...x, body: display(dress(v, j, s)),
    controls: `${x.buttons}${j.stage === 'ripping' && !j.waiting_space && !d.last_error ? `<button data-do="display" aria-label="Display: ${screen}" title="Display: ${screen}">Display</button>` : ''}${x.cancel}<span class="soft small end">${esc(fmtSpeed(x.speed))}</span>` }, v.title, x.list);
  return onShow(d, { ...x, body: display(dressRest(v, d, want, s)), controls: x.mode + x.rip + x.eject + x.sets,
    tray: !x.open ? null : want ? [`Disc ${want.number}`, filmName(want.film)] : ['Insert disc', 'DVD or Blu-ray'] }, v.title);
};

// ---- the headline ----

// headline says what the drives are doing now. What waits for a person is
// listed under Needs attention.
const headline = (s, wants, outside) => {
  const drives = s.status.drives, busy = drives.filter(d => d.job && !terminal(d.job.stage) && !d.job.ejected);
  if (!drives.length) return { h: 'No drives found', p: 'Connect a DVD or Blu-ray drive.', action: '<a class="btn you" href="#/settings/setup-check">Setup check</a>' };
  const names = l => l.map(d => nameOf(s, d.path)).join(', ');
  const times = busy.filter(d => !d.last_error).map(d => ({ d, at: readyAt(d.job) })).filter(x => x.at).sort((a, b) => a.at - b.at);
  const timeText = times.map(x => `${drives.length > 1 ? `${nameOf(s, x.d.path)} done` : 'Done'} at ${clock(x.at).text}`).join(', ');
  const broken = drives.filter(d => d.last_error);
  if (broken.length) return { h: broken.length > 1 ? `${broken.length} drives not responding` : `${names(broken)} not responding`, p: ['Check cable and power.', timeText].filter(Boolean).join(' ') };
  const rips = busy.filter(d => d.job.stage === 'ripping' && !d.job.waiting_space);
  if (rips.length) return { h: rips.length > 1 ? `Ripping ${rips.length} discs` : `Ripping ${heading(rips[0].job)}`, p: timeText || names(rips), verb: rips.length > 1 ? '' : 'Ripping', job: rips.length > 1 ? null : rips[0].job };
  // A disc that waits for labels keeps its drive, but nothing is happening to it.
  const at = busy.find(d => d.job.stage !== 'labelling') || busy[0];
  if (at) return { h: stageText(at.job), p: `${heading(at.job)}. ${names([at])}` };
  const loading = drives.filter(d => d.status === 'not-ready');
  if (loading.length) return { h: 'Loading disc', p: names(loading) };
  if (outside.length) return outside.length > 1 ? { h: `Finishing ${outside.length} discs` } : { h: stageText(outside[0]), p: heading(outside[0]) };
  if (wants.length) return { h: 'Idle', p: `Insert disc ${wants[0].want.number} of ${filmName(wants[0].want.film)}.` };
  if (drives.some(free)) return { h: 'Idle', p: s.status.mode === 'manual' ? 'Insert a disc to scan it.' : 'Insert a disc to start ripping.' };
  // Until a new disc is read, the drive still has the job of the one before.
  const d = drives[0], j = d.job && !d.job.ejected && (s.all.find(x => x.id === d.job.id) || d.job);
  if (d.ignored || !j) return { h: 'Idle', p: d.ignored ? restView(d, s).title : 'Disc loaded' };
  const failed = failure(j), ripped = ['done', 'review'].includes(j.stage) && !j.contribute;
  return { h: 'Idle', p: `${failed === 'library' ? libraryState(j) : failed ? `${cap(failed)} failed` : ripped ? 'Ripped' : 'Not ripping'}: ${heading(j)}` };
};

// The discs that are out of their drive and still being worked on. One started
// again is in both lists, and one just read says ripping until its next step.
const finishingOf = s => [...s.status.drives.map(d => d.job).filter(j => j && !terminal(j.stage) && j.ejected), ...(s.status.finishing || [])]
  .filter((j, i, all) => all.findIndex(x => x.id === j.id) === i)
  .map(withoutDrive);

const finishing = (j, s) => {
  // Radarr and Sonarr report no progress, so their reels are half full.
  const v = jobView(j, null, s), copy = v.word === 'COPYING', tape = copy || v.word === 'IMPORTING';
  return `<li data-key="${esc(j.id)}"${tape ? ' class="tape"' : ''}>${tape ? (copy ? cassette(v.pct, 'Working folder', 'Library') : cassette(50, 'Staging folder', isTV(j) ? 'Sonarr' : 'Radarr')) : ring(v.kind, v.pct ?? null)}<div><p class="state"><span class="sr">${esc(cap(v.word.toLowerCase()))}${tape && v.pct != null ? `, ${Math.floor(v.pct)}%` : ''}</span>${seg(v.word)}${tape && v.pct != null ? seg(Math.floor(v.pct) + '%') : ''}</p><a href="${link(j)}"><strong>${esc(v.title)}</strong></a><span class="dim">${esc(v.lines[0])}</span>${j.pending_title ? `<span class="dim">Will be imported as ${esc(j.pending_title)}</span>` : ''}
    ${canRetitle(j) ? `<button class="plain" data-do="title" data-id="${esc(j.id)}">Change title</button>` : ''}</div>${copy && picksOf(j).length < 2 ? '' : titleLines(j)}</li>`;
};

const recentOf = j => {
  const o = outcome(j), took = j.stage === 'done' && j.elapsed ? `, took ${fmtElapsed(j.elapsed)}` : '';
  return { key: j.id, job: j, href: link(j), title: heading(j), when: fmtWhen(j.finished_at || j.started_at).replace(/^Today, /, ''), mark: o.mark, note: o.text + took };
};
const recentRow = r => `<li data-key="${esc(r.key)}"><a href="${r.href}"><strong>${esc(r.title)}</strong><span class="when">${esc(r.when)}</span><span class="note ${r.mark}">${esc(r.note)}</span></a></li>`;
const updateHTML = s => {
  const up = s.status.update;
  return up ? `<section class="update" data-key="update"><h2>Update available: ${esc(up.tag)}</h2><p>Installed: ${esc(s.status.version)}. <a href="${esc(up.url)}" target="_blank" rel="noopener">Release notes</a></p>${updateState(up) ? `<p class="${up.error ? 'bad' : 'soft'}">${esc(updateState(up))}</p>` : ''}${canInstall(up) ? '<div class="actions"><button data-do="install">Install</button></div>' : ''}</section>` : '';
};
const versionText = s => `Media Ripper ${s.status.version}${s.status.storage?.free_bytes ? `. Library: ${fmtBytes(s.status.storage.free_bytes)} free` : ''}`;

// gather is what the front page is about, however it looks.
const gather = s => {
  // Each free drive is asked for a disc of its own, the open ones first.
  const asked = wanted(s), wants = s.status.drives.filter(free).sort((a, b) => (b.status === 'tray-open') - (a.status === 'tray-open')).map((d, i) => ({ d, want: asked[i] })).filter(x => x.want);
  const outside = finishingOf(s);
  return { wantOf: d => wants.find(x => x.d === d)?.want, outside, head: headline(s, wants, outside), recent: s.history.filter(j => terminal(j.stage)).slice(0, 8).map(recentOf) };
};

// model is the front page for a theme that draws it its own way (app/themes):
// what the players say, as data, and their controls. A drive has v as display
// takes it, and phase (halt, complete, out) while a finished disc is shown.
export const model = s => {
  comeOn(s);
  const { wantOf, outside, head, recent } = gather(s);
  return { s, head, recent, screen: screenOf(s, path => nameOf(s, path)), needs: needs(s), folded, update: updateHTML(s), version: versionText(s), comingOn: Date.now() - cameOn < ON,
    drives: s.status.drives.map(d => {
      const x = driveOf(d, s, wantOf(d)), e = endingOf(d), set = x.j && setOf(x.j, s);
      if (x.want) { const { total } = x.want.film; x.set = total > 1 && total <= 8 ? { discs: discsOf(x.want.film, s), at: x.want.number - 1 } : null; } else x.set = set || null;
      if (!e) return { ...x, phase: '', slides: Date.now() - opened[d.path] < SLIDE };
      return { ...x, ...(e.open && e.phase === 'out' ? {} : { led: 'on', lamp: e.lamp }), phase: e.phase, slides: e.slides, list: e.list, ended: e.job, v: { ...e.v, kind: 'done', word: e.word || 'COMPLETE', finished: e.from } };
    }),
    finishing: outside.map(j => { const v = jobView(j, null, s); return { key: j.id, j, v, href: link(j), pending: j.pending_title ? `Will be imported as ${j.pending_title}` : '', retitle: canRetitle(j) ? `<button data-do="title" data-id="${esc(j.id)}">Change title</button>` : '', list: v.word === 'COPYING' && picksOf(j).length < 2 ? '' : titleLines(j) }; }) };
};

export const render = s => {
  comeOn(s);
  const list = needs(s), { wantOf, outside, head, recent } = gather(s), tv = screenHTML(s, path => nameOf(s, path));
  return `<div class="stack home" data-key="now">
    <div class="hero" data-key="hero">${tv}<div class="next-up"><h1>${esc(head.h)}</h1>${head.p ? `<p class="lead">${esc(head.p)}</p>` : ''}${head.action ? `<div class="actions">${head.action}</div>` : ''}</div></div>
    <div class="room" data-key="room"><div class="decks" data-key="decks">${s.status.drives.map(d => deck(d, s, wantOf(d))).join('')}</div>
    <div class="side" data-key="side">
      ${outside.length ? `<details class="folds"${folds('finishing', true)}><summary><h2>Finishing</h2> <span class="soft">${outside.length}</span></summary><ul class="glass jobs">${outside.map(j => finishing(j, s)).join('')}</ul></details>` : ''}
      ${recent.length ? `<section class="beside-link" data-key="recent"><details class="folds"${folds('recent', true)}><summary><h2>Recent</h2></summary><ul class="recent">${recent.map(recentRow).join('')}</ul></details><a href="#/discs">View all</a></section>`
        : '<section data-key="recent"><h2>Recent</h2><p class="soft">No discs yet</p></section>'}
      ${updateHTML(s)}
    </div></div>
    ${list.length ? attention(list) : ''}
    <p class="small soft" data-key="version">${esc(versionText(s))}</p>
  </div>`;
};

// ---- the strip at the top of the other pages ----

export const strip = s => s.status.drives.map(d => {
  const j = d.job && !terminal(d.job.stage) && !d.job.ejected ? d.job : null, name = nameOf(s, d.path).replace(/ drive$/i, '');
  const at = j && readyAt(j), pct = j && shareOf(j);
  const say = d.last_error ? ['bad', 'not responding'] : j ? (j.stage === 'labelling' ? ['you', `${heading(j)}, needs labels`] : j.waiting_space ? ['', `${heading(j)}, waiting for disk space`] : ['', at ? `${heading(j)}, done ${clock(at).text}` : heading(j)])
    : d.status === 'tray-open' ? ['you', 'open'] : d.status === 'disc-ok' ? ['', 'idle'] : ['', 'empty'];
  return `<span class="${say[0]}">${pct ? mini(pct) : ''}<strong>${esc(name)}</strong> ${esc(say[1])}</span>`;
}).join('');
