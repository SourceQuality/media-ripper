// The front page: what to do next, a player for each drive, the picture of
// what is being ripped, and what just finished.
import { esc, heading, outcome, plural, fmtBytes, fmtSpeed, fmtLeft, fmtDur, fmtWhen, fmtElapsed, listWords, cap, terminal, isMovie, isTV, shareOf, picksOf, outputsOf, pickCode, pickName, failure, importing, verification, verified, filmName, canRetitle, disc, canInstall, updateState } from './lib.js';
import { display, player, ring, seg, clock, mini } from './display.js';
import { screenHTML } from './pictures.js';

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
    case 'ripping': return act(j, 'backup') ? 'Backing up disc' : n > 1 ? `Ripping ${unit} ${Math.max(1, j.current || 1)} of ${n}` : isMovie(j) ? 'Ripping movie' : 'Ripping';
    case 'postprocessing': return joins(j) ? 'Joining discs' : 'Processing';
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
  const out = [], add = (key, what, more, action = '') => out.push({ key, what, more, action });
  for (const d of s.status.drives.filter(d => d.last_error)) add('e' + d.path, `${nameOf(s, d.path)} not responding`, `${cap(d.last_error)}. Check cable and power.`, '<a class="btn" href="#/settings/setup-check">Setup check</a>');
  for (const j of s.jobs.filter(j => j.stage === 'labelling')) add('l' + j.id, `Label titles: ${heading(j)}`, `${nameOf(s, j.drive)}. Ripping starts after labeling.`, `<a class="btn you" href="${link(j)}">Label titles</a>`);
  for (const id of s.status.reviews) {
    const j = s.history.find(h => h.id === id) || { id, label: 'a disc' };
    const size = (j.outputs || []).reduce((n, o) => n + (o.size || 0), 0);
    add('r' + id, `Review ${heading(j)}`, `${size ? `${fmtBytes(size)} ripped. ` : ''}Not imported yet.`, `<a class="btn you" href="${link(j)}">Review</a>`);
  }
  for (const f of s.status.film_sets.filter(f => f.error && !f.joining)) add('f' + f.id, `Joining failed: ${filmName(f)}`, `${cap(f.error)}. Ripped discs are kept.`, `<button class="you" data-do="film-finish" data-id="${esc(f.id)}">Retry</button><a class="btn" href="#/sets">Show discs</a>`);
  // More than a few of one kind take one line, or they push everything else
  // off the page. s.all has a disc being worked on again only as it runs.
  const failed = (kind, what, more, action = '') => {
    const jobs = s.all.filter(j => failure(j) === kind);
    if (jobs.length <= 3) return jobs;
    add(kind, `${jobs.length} ${what} failed`, more, '<button class="you" data-do="show-failed">Show</button>' + action);
    return [];
  };
  for (const j of failed('copy', 'copies', 'Rips kept. Discs not needed.')) add('d' + j.id, `Copy failed: ${heading(j)}`, [j.error && cap(j.error) + '.', 'Rip kept. Disc not needed.'].filter(Boolean).join(' '), `<button class="you" data-do="redeliver" data-id="${esc(j.id)}">Retry copy</button><a class="btn" href="${link(j)}">Details</a>`);
  for (const j of failed('import', 'imports', 'Files are in the staging folder.', checkButton)) {
    const why = (j.outputs || []).map(o => o.import || '').find(x => /^not /.test(x)) || '';
    add('i' + j.id, `Import failed: ${heading(j)}`, cap(why.replace(/^not (imported|placed): /, '')), `<button class="you" data-do="retry-import" data-id="${esc(j.id)}">Retry import</button><a class="btn" href="${link(j)}">Details</a>`);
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
      const bad = /^not /.test(o.import || '');
      cls = bad ? 'care' : ''; state = bad ? cap(o.import) : o.import === 'imported' ? 'Imported' : 'Copied';
    } else if (live) {
      cls = ''; state = [live.percent >= 0 ? `${verbs[live.kind]} ${Math.floor(live.percent)}%` : verbs[live.kind], live.kind === 'rip' ? '' : fmtSpeed(live.speed)].filter(Boolean).join(', ');
      if (live.percent >= 0) bar = meter(live.percent);
    } else if (j.stage !== 'ripping' || i < (j.current || 1) - 1) state = 'Ripped';
    else if (i === (j.current || 1) - 1) { // its size is unknown, so there is no speed
      cls = ''; state = j.progress > 0 ? `Ripping ${Math.floor(j.progress)}%` : 'Ripping';
    }
    const more = [fmtDur(p.title.duration), fmtBytes(o?.size || p.title.size_bytes)].filter(Boolean).join(', ');
    return { busy: !!live && live.kind !== 'rip', bad: cls === 'care', html: `<li data-key="${p.title.id}"><strong>${esc(pickCode(p, movie))}</strong><span>${esc(pickName(p, j))} <span class="dim">${esc(more)}</span></span><span class="state ${cls}">${esc(state)}</span>${bar}</li>` };
  });
  // Steps that belong to no single title, like joining a film's discs.
  const other = (j.activities || []).filter(a => !items.has(a.item) && a.kind !== 'backup').map(a => `<li data-key="act-${esc(a.kind)}"><strong>${esc(verbs[a.kind] || cap(a.kind))}</strong><span class="dim">${esc([a.total ? `${fmtBytes(a.done)} of ${fmtBytes(a.total)}` : fmtBytes(a.done), fmtSpeed(a.speed), fmtLeft(a.eta_seconds)].filter(Boolean).join(', '))}</span>${a.percent >= 0 ? meter(a.percent) : ''}</li>`);
  // One title alone is what the display already shows.
  const show = lines.length > 1 || lines.some(l => l.busy || l.bad);
  return show || other.length ? `<ul class="titles">${show ? lines.map(l => l.html).join('') : ''}${other.join('')}</ul>` : '';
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
  if (j.stage === 'delivering') return queued(j) && !a ? { kind: 'queue', word: 'QUEUED', lines: ['Waiting to copy'] } : { kind: 'copy', word: 'COPYING', pct, lines };
  if (j.stage === 'handoff') return { kind: 'find', word: 'IMPORTING', lines: [stageText(j)] };
  return { kind: 'copy', word: 'PROCESSING', pct, lines: [stageText(j)] };
};

// The film disc a free drive should get, one per drive.
const wanted = s => s.status.film_sets.filter(f => f.missing.length && !f.joining).map(f => ({ film: f, number: f.missing[0] }));
const free = d => !d.last_error && d.status !== 'disc-ok' && !(d.job && !terminal(d.job.stage) && !d.job.ejected);

const MODES = [['', 'Rip'], ['label', 'Label first'], ['contribute', 'TheDiscDB only']];
const modeSelect = (d, s, inside) => {
  const manual = s.status.mode === 'manual', cur = d.next_disc || (manual ? 'label' : '');
  return `<label class="next">${inside ? 'This disc' : 'Next disc'} <select data-change="next" data-drive="${esc(d.path)}"${manual ? ' data-manual' : ''}>${(manual ? MODES.slice(1) : MODES).map(([v, n]) => `<option value="${v}"${v === cur ? ' selected' : ''}>${esc(!v && d.ignored ? 'Rip again' : n)}</option>`).join('')}</select></label>`;
};

// A drive nothing is being read in.
const restView = (d, s, want) => {
  const last = d.job, moving = last && !terminal(last.stage) ? last : null, manual = s.status.mode === 'manual';
  const starts = moving ? `Starts after ${heading(moving)}` : manual ? 'Scans the disc, then waits for labels' : 'Rips automatically';
  if (d.last_error) return { kind: 'bad', word: 'OFFLINE', tone: 'bad', title: 'Drive not responding', lines: ['Check cable and power.', cap(d.last_error)] };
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
  const have = Object.keys(want.film.parts).map(Number).sort((a, b) => a - b);
  return { ...v, title: `Insert disc ${want.number}`, lines: [filmName(want.film), `Disc ${listWords(have)} of ${want.film.total} ripped`] };
};

const modelText = d => [d.model, d.path].filter(Boolean).join(', ');
const cancelButton = j => `<button class="danger" data-do="cancel" data-id="${esc(j.id)}" data-name="${esc(heading(j))}">Cancel</button>`;
const jobButtons = j => (j.stage === 'labelling' ? `<a class="btn you" href="${link(j)}">Label titles</a>` : `<a class="btn" href="${link(j)}">Details</a>`)
  + (canRetitle(j) ? `<button data-do="title" data-id="${esc(j.id)}">Change title</button>` : '');

const deck = (d, s, want) => {
  const j = d.job && !terminal(d.job.stage) && !d.job.ejected ? d.job : null, base = { key: d.path, name: nameOf(s, d.path), model: modelText(d) };
  if (j) {
    const lamp = d.last_error ? ['bad', 'Not responding'] : j.stage === 'labelling' ? ['you', 'Needs labels'] : ['on', 'Reading'], speed = (act(j, 'rip', 'backup') || {}).speed;
    return player({ ...base, led: lamp[0], lamp: lamp[1], body: display(jobView(j, d, s)) + (j.contribute || j.stage === 'labelling' ? '' : titleLines(j)),
      controls: `${jobButtons(j)}${cancelButton(j)}<span class="soft small end">${esc(fmtSpeed(speed))}</span>` });
  }
  const inside = d.status === 'disc-ok', open = d.status === 'tray-open', v = restView(d, s, want);
  const lamp = d.last_error ? ['bad', 'Not responding'] : open ? ['you', 'Tray open'] : ['off', inside ? 'Idle' : 'Empty'];
  const controls = [modeSelect(d, s, inside),
    inside && !d.next_disc && !(d.job && !terminal(d.job.stage)) ? `<button data-do="rescan" data-drive="${esc(d.path)}">${s.status.mode === 'manual' ? 'Scan disc' : d.ignored ? 'Rip again' : 'Rip'}</button>` : '',
    open ? '' : `<button data-do="eject" data-drive="${esc(d.path)}">Open tray</button>`,
    want ? '<a class="end" href="#/sets">Show discs</a>' : ''].join('');
  return player({ ...base, led: lamp[0], lamp: lamp[1], body: display(v), controls,
    tray: !open ? null : want ? [`Disc ${want.number}`, filmName(want.film)] : ['Insert disc', 'DVD or Blu-ray'] });
};

// ---- the headline ----

const headline = (s, list, wants) => {
  const drives = s.status.drives, busy = drives.filter(d => d.job && !terminal(d.job.stage) && !d.job.ejected);
  if (!drives.length) return { h: 'No drives found', p: 'Connect a DVD or Blu-ray drive.', action: '<a class="btn you" href="#/settings/setup-check">Setup check</a>' };
  const times = busy.filter(d => !d.last_error).map(d => ({ d, at: readyAt(d.job) })).filter(x => x.at).sort((a, b) => a.at - b.at);
  const timeText = times.map(x => `${nameOf(s, x.d.path)} done at ${clock(x.at).text}`).join(', ');
  const broken = list[0]?.key[0] === 'e';
  if (!broken && wants.length) {
    const { d, want } = wants[0];
    return { h: `Insert disc ${want.number} of ${want.film.title}`, p: [nameOf(s, d.path), timeText].filter(Boolean).join('. '), used: 0 };
  }
  if (list.length) return { h: list[0].what, p: [list[0].more, timeText].filter(Boolean).join(' '), action: list[0].action, used: 1 };
  if (times.length) return { h: times.length > 1 ? `Ripping ${times.length} discs` : `Ripping ${heading(times[0].d.job)}`, p: timeText };
  if (busy.length) return { h: `${stageText(busy[0].job)}`, p: `${heading(busy[0].job)}. ${nameOf(s, busy[0].path)}` };
  return { h: 'Insert a disc', p: s.status.mode === 'manual' ? 'Scans the disc, then waits for labels.' : 'Ripping starts automatically.' };
};

const finishing = (j, s) => {
  const v = jobView(j, null, s);
  return `<li data-key="${esc(j.id)}">${ring(v.kind, v.pct ?? null)}<div><p class="state"><span class="sr">${esc(cap(v.word.toLowerCase()))}</span>${seg(v.word)}</p><a href="${link(j)}"><strong>${esc(v.title)}</strong></a><span class="dim">${esc(v.lines[0])}</span>${j.pending_title ? `<span class="dim">Will be imported as ${esc(j.pending_title)}</span>` : ''}
    ${canRetitle(j) ? `<button class="plain" data-do="title" data-id="${esc(j.id)}">Change title</button>` : ''}</div>${titleLines(j)}</li>`;
};

export const recentRow = j => {
  const o = outcome(j), took = j.stage === 'done' && j.elapsed ? `, took ${fmtElapsed(j.elapsed)}` : '';
  return `<li data-key="${esc(j.id)}"><a href="${link(j)}"><strong>${esc(heading(j))}</strong><span class="when">${esc(fmtWhen(j.finished_at || j.started_at).replace(/^Today, /, ''))}</span><span class="note ${o.mark}">${esc(o.text + took)}</span></a></li>`;
};

export const render = s => {
  const list = needs(s), up = s.status.update, st = s.status.storage;
  // Each free drive is asked for a disc of its own, the open ones first.
  const asked = wanted(s), wants = s.status.drives.filter(free).sort((a, b) => (b.status === 'tray-open') - (a.status === 'tray-open')).map((d, i) => ({ d, want: asked[i] })).filter(x => x.want);
  const head = headline(s, list, wants), rest = list.slice(head.used || 0);
  const outside = [...s.status.drives.map(d => d.job).filter(j => j && !terminal(j.stage) && j.ejected), ...(s.status.finishing || [])];
  const recent = s.history.filter(j => terminal(j.stage)).slice(0, 8), tv = screenHTML(s, path => nameOf(s, path));
  return `<div class="stack home" data-key="now">
    <div class="hero" data-key="hero">${tv}<div class="next-up"><h1>${esc(head.h)}</h1><p class="lead">${esc(head.p)}</p>${head.action ? `<div class="actions">${head.action}</div>` : ''}</div></div>
    <div class="room" data-key="room"><div class="decks" data-key="decks">${s.status.drives.map(d => deck(d, s, wants.find(x => x.d === d)?.want)).join('')}</div>
    <div class="side" data-key="side">
      ${rest.length ? `<section class="panel asks" data-key="needs"><h2>${'Needs attention'}</h2><ul>${rest.map(n => `<li data-key="${esc(n.key)}"><h3>${esc(n.what)}</h3>${n.more ? `<p>${esc(n.more)}</p>` : ''}${n.action ? `<div class="actions">${n.action}</div>` : ''}</li>`).join('')}</ul></section>` : ''}
      ${outside.length ? `<section data-key="finishing"><h2>Finishing</h2><ul class="glass jobs">${outside.map(j => finishing(j, s)).join('')}</ul></section>` : ''}
      <section data-key="recent"><div class="pagehead"><h2>Recent</h2>${recent.length ? '<a href="#/discs">View all</a>' : ''}</div>
        ${recent.length ? `<ul class="recent">${recent.map(recentRow).join('')}</ul>` : '<p class="soft">No discs yet</p>'}</section>
      ${up ? `<section class="update" data-key="update"><h2>Update available: ${esc(up.tag)}</h2><p>Installed: ${esc(s.status.version)}. <a href="${esc(up.url)}" target="_blank" rel="noopener">Release notes</a></p>${updateState(up) ? `<p class="${up.error ? 'bad' : 'soft'}">${esc(updateState(up))}</p>` : ''}${canInstall(up) ? '<div class="actions"><button data-do="install">Install</button></div>' : ''}</section>` : ''}
    </div></div>
    <p class="small soft" data-key="version">Media Ripper ${esc(s.status.version)}${st?.free_bytes ? `. Library: ${esc(fmtBytes(st.free_bytes))} free` : ''}</p>
  </div>`;
};

// ---- the strip at the top of the other pages ----

export const strip = s => s.status.drives.map(d => {
  const j = d.job && !terminal(d.job.stage) && !d.job.ejected ? d.job : null, name = nameOf(s, d.path).replace(/ drive$/i, '');
  const at = j && readyAt(j), pct = j && shareOf(j);
  const say = d.last_error ? ['bad', 'not responding'] : j ? (j.stage === 'labelling' ? ['you', `${heading(j)}, needs labels`] : ['', at ? `${heading(j)}, done ${clock(at).text}` : heading(j)])
    : d.status === 'tray-open' ? ['you', 'open'] : d.status === 'disc-ok' ? ['', 'idle'] : ['', 'empty'];
  return `<span class="${say[0]}">${pct ? mini(pct) : ''}<strong>${esc(name)}</strong> ${esc(say[1])}</span>`;
}).join('');
