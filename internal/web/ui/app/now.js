// The front page: what needs a person, what each drive is doing, and what
// just finished.
import { esc, disc, discFor, heading, outcome, plural, fmtBytes, fmtSpeed, fmtLeft, fmtDur, fmtWhen, fmtElapsed, listWords, cap, terminal, isMovie, isTV, shareOf, picksOf, outputsOf, pickCode, pickName, importFailed, verification, filmName, canRetitle } from './lib.js';
import { liveHTML } from './pictures.js';

const link = j => `#/discs/${encodeURIComponent(j.id)}`;
const verbs = { rip: 'Ripping', remux: 'Preparing', copy: 'Copying', backup: 'Copying the whole disc', join: 'Joining the discs' };

export const stageText = j => {
  const n = picksOf(j).length, unit = isTV(j) ? 'episode' : 'title';
  switch (j.stage) {
    case 'queued': case 'scanning': return 'Reading what is on the disc';
    case 'identifying': return 'Working out what it is';
    case 'selecting': return 'Choosing what to rip';
    case 'ripping': return n > 1 ? `Ripping ${unit} ${Math.max(1, j.current || 1)} of ${n}` : 'Ripping';
    case 'postprocessing': return (j.activities || []).some(a => a.kind === 'join') || /together/.test(j.message || '') ? 'Joining the film’s discs' : 'Preparing the files';
    case 'delivering': return /waiting/.test(j.message || '') ? 'Waiting for another copy to finish' : 'Copying to your library';
    case 'handoff': return `Handing over to ${isTV(j) ? 'Sonarr' : 'Radarr'}`;
    case 'labelling': return 'Waiting for you to label its titles';
  }
  return cap(j.message || j.stage);
};

// needs lists what only a person can do. Films waiting for a disc are asked
// for at the drive instead.
export const needs = s => {
  const out = [], add = (key, what, more, action) => out.push({ key, html: `<li data-key="${esc(key)}"><div class="what"><strong>${esc(what)}</strong>${more ? `<span class="soft small">${esc(more)}</span>` : ''}</div>${action}</li>` });
  for (const j of s.jobs.filter(j => j.stage === 'labelling')) add('l' + j.id, `Say what is on ${heading(j)}`, 'The disc waits in the drive.', `<a class="btn primary" href="${link(j)}">Label titles</a>`);
  for (const id of s.status.reviews) {
    const j = s.history.find(h => h.id === id) || { id, label: 'A disc' };
    add('r' + id, `Check the titles of ${heading(j)}`, 'It is ripped. Nothing is imported until you have looked.', `<a class="btn primary" href="${link(j)}">Check titles</a>`);
  }
  for (const f of s.status.film_sets.filter(f => f.error && !f.joining)) add('f' + f.id, `${filmName(f)} could not be put together`, f.error, `<a class="btn" href="#/sets">Look at its discs</a>`);
  for (const j of s.history.filter(j => j.retry_delivery)) add('d' + j.id, `${heading(j)} is ripped but did not reach your library`, j.error, `<button class="primary" data-do="redeliver" data-id="${esc(j.id)}">Retry delivery</button>`);
  for (const j of s.history.filter(importFailed)) {
    const why = (j.outputs || []).map(o => o.import || '').find(x => /^not /.test(x)) || '';
    add('i' + j.id, `${heading(j)} was not fully imported`, cap(why.replace(/^not (imported|placed): /, '')), `<button class="primary" data-do="retry-import" data-id="${esc(j.id)}">Retry import</button>`);
  }
  for (const d of s.status.drives.filter(d => d.last_error)) add('e' + d.path, `${d.model || d.path} is not working`, d.last_error, '');
  const st = s.status.storage;
  if (st && st.state && st.state !== 'ok') {
    add('storage', st.state === 'slow' ? 'Your library folder is slow' : 'Your library folder cannot be reached', `${st.path}${st.error ? ': ' + st.error : ''}. Ripping goes on; copying waits for it.`, '');
  } else if (st?.free_bytes && st.free_bytes < 100e9) {
    add('storage', `Your library has only ${fmtBytes(st.free_bytes)} left`, st.path, '');
  }
  const key = s.status.makemkv_key;
  if (key) add('key', key.title, key.detail, `<span class="actions"><a class="btn${key.newer ? ' primary' : ''}" href="${esc(key.url)}" target="_blank" rel="noopener">${key.newer ? 'Get the new key' : 'Look at the forum'}</a>${key.in_settings ? '<a class="btn" href="#/settings/makemkv">Enter a key</a>' : ''}</span>`);
  return out;
};

// One line per title that stays put while its state moves on.
const titleLines = j => {
  const picks = picksOf(j), movie = isMovie(j);
  const outs = outputsOf(j);
  const acts = Object.fromEntries((j.activities || []).map(a => [`${a.kind}:${a.item}`, a]));
  const items = new Set();
  const lines = picks.map((p, i) => ({ p, i })).sort((a, b) => (a.p.season || 0) - (b.p.season || 0) || (a.p.episode || 0) - (b.p.episode || 0) || a.i - b.i).map(({ p, i }) => {
    const item = p.episode ? `S${String(p.season).padStart(2, '0')}E${String(p.episode).padStart(2, '0')}` : `title ${p.title.id}`;
    items.add(item);
    const o = outs[p.title.id], live = acts[`copy:${item}`] || acts[`remux:${item}`] || acts[`rip:${item}`];
    let cls = 'soft', state = 'Waiting', bar = '';
    if (o) {
      const bad = /^not /.test(o.import || '');
      cls = bad ? 'care' : 'good'; state = bad ? cap(o.import) : o.import === 'imported' ? 'Imported' : 'Copied';
    } else if (live) {
      cls = ''; state = [live.percent >= 0 ? `${verbs[live.kind]} ${Math.floor(live.percent)}%` : verbs[live.kind], fmtSpeed(live.speed)].filter(Boolean).join(', ');
      if (live.percent >= 0) bar = `<div class="meter"><i style="width:${live.percent.toFixed(1)}%"></i></div>`;
    } else if (j.stage !== 'ripping' || i < (j.current || 1) - 1) state = 'Ripped';
    else if (i === (j.current || 1) - 1) { // its size is unknown, so there is no speed
      cls = ''; state = j.progress > 0 ? `Ripping ${Math.floor(j.progress)}%` : 'Ripping';
    }
    return `<li data-key="${p.title.id}"><span class="code">${esc(pickCode(p, movie))}</span><span>${esc(pickName(p, j))}</span>
      <span class="num">${esc(fmtDur(p.title.duration))}</span><span class="num size">${esc(fmtBytes(o?.size || p.title.size_bytes))}</span><span class="state ${cls}">${esc(state)}</span>${bar}</li>`;
  });
  // Steps that belong to no single title, like joining a film's discs.
  const other = (j.activities || []).filter(a => !items.has(a.item)).map(a => `<div data-key="act-${esc(a.kind)}"><p class="small">${esc([verbs[a.kind] || a.kind, a.total ? `${fmtBytes(a.done)} of ${fmtBytes(a.total)}` : fmtBytes(a.done), fmtSpeed(a.speed), fmtLeft(a.eta_seconds)].filter(Boolean).join(', '))}</p>
    ${a.percent >= 0 ? `<div class="meter"><i style="width:${a.percent.toFixed(1)}%"></i></div>` : ''}</div>`).join('');
  return (lines.length ? `<ul class="titles">${lines.join('')}</ul>` : '') + other;
};

const eta = j => {
  const a = (j.activities || []).find(a => a.kind === 'rip') || (j.activities || [])[0];
  return a ? fmtLeft(a.eta_seconds) : '';
};

const jobPanel = (d, j, detached) => {
  const share = shareOf(j), busy = share === null && j.stage !== 'labelling', live = detached ? '' : liveHTML(j);
  return `<section class="panel drive${live ? ' has-live' : ''}" data-key="${esc(detached ? j.id : d.path)}">
    <p class="where soft small"><span>${esc(d.model || d.path)}${d.model ? ` (${esc(d.path)})` : ''}</span><span>${detached || j.ejected ? 'The disc is out; the rest happens without it' : ''}</span></p>
    ${disc((share ?? 0) / 100, 'active', 'big' + (busy ? ' busy' : ''))}
    <div class="body">
      <h1>${esc(heading(j))}</h1>
      <p class="now">${share !== null && j.stage === 'ripping' ? `<b>${Math.floor(share)}%</b>` : ''}<span>${esc(stageText(j))}</span><span class="soft">${esc(eta(j))}</span></p>
      ${j.part && !terminal(j.stage) && j.part.state !== 'joined' ? `<p>Disc ${j.part.number} of ${j.part.total}. The film is joined once every disc is ripped.</p>` : ''}
      ${j.pending_title ? `<p>It goes into your library as ${esc(j.pending_title)} once the copying is done.</p>` : ''}
      ${j.contribute ? '<p>Only read for TheDiscDB; it is not ripped.</p>' : ''}
      ${verification(j) ? `<p class="soft small">${esc(verification(j))}</p>` : ''}
      <div class="actions">
        ${j.stage === 'labelling' ? `<a class="btn primary" href="${link(j)}">Label titles</a>` : `<a class="btn" href="${link(j)}">Disc details</a>`}
        ${canRetitle(j) ? `<button data-do="title" data-id="${esc(j.id)}">Change title</button>` : ''}
        ${detached ? '' : `<button class="danger" data-do="cancel" data-id="${esc(j.id)}" data-name="${esc(heading(j))}">Cancel</button>`}
      </div>
    </div>
    ${live}
    ${j.contribute || j.stage === 'labelling' ? '' : `<div class="rest" style="grid-column:1/-1">${titleLines(j)}</div>`}
  </section>`;
};

const MODES = [['', 'Rip it'], ['label', 'Let me label it first'], ['contribute', 'Only read it for TheDiscDB']];
const idlePanel = (d, s) => {
  const inside = d.status === 'disc-ok', manual = s.status.mode === 'manual';
  const waiting = s.status.film_sets.filter(f => f.missing.length && !f.joining);
  let title = 'Put in a disc', text = 'It starts by itself, and the tray opens when the disc is no longer needed.';
  if (manual) text = 'It is scanned, then waits for you to say what to rip.';
  if (inside) [title, text] = d.ignored ? [`${d.label || 'This disc'} is already ripped`, 'Take it out, or rip it again.'] : [d.label || 'A disc is in', 'It is not being ripped.'];
  else if (d.status === 'tray-open') title = 'The tray is open';
  if (!inside && waiting.length) text = `Next: ${listWords(waiting.slice(0, 3).map(f => `disc ${listWords(f.missing)} of ${filmName(f)}`))}, or any other disc.`;
  const modes = manual ? MODES.slice(1) : MODES, cur = d.next_disc || modes[0][0];
  return `<section class="panel drive idle" data-key="${esc(d.path)}">
    <p class="where soft small"><span>${esc(d.model || d.path)}${d.model ? ` (${esc(d.path)})` : ''}</span></p>
    ${disc(inside && d.ignored ? 1 : 0, '', 'big')}
    <div class="body">
      <h1>${esc(title)}</h1><p class="soft">${esc(text)}</p>
      <div class="actions">
        <span class="choice" role="group" aria-label="${inside ? 'What to do with this disc' : 'What to do with the next disc'}">${modes.map(([v, n]) => `<button data-do="next" data-drive="${esc(d.path)}" data-mode="${manual && v === 'label' ? '' : v}" aria-pressed="${v === cur}">${esc(n)}</button>`).join('')}</span>
      </div>
      <div class="actions">
        ${inside && !d.next_disc ? `<button class="primary" data-do="rescan" data-drive="${esc(d.path)}">${manual ? 'Scan disc' : d.ignored ? 'Rip again' : 'Rip disc'}</button>` : ''}
        ${d.status !== 'tray-open' ? `<button data-do="eject" data-drive="${esc(d.path)}">Open tray</button>` : ''}
      </div>
    </div>
  </section>`;
};

export const discRow = (j, s) => {
  const o = terminal(j.stage) ? outcome(j) : { mark: 'active', text: stageText(j) };
  const took = j.stage === 'done' && j.elapsed ? `, took ${fmtElapsed(j.elapsed)}` : '';
  return `<li data-key="${esc(j.id)}"><a href="${link(j)}">${discFor(j)}<span class="name">${esc(heading(j))}</span><span class="when">${esc(terminal(j.stage) ? fmtWhen(j.finished_at || j.started_at) : 'Now')}</span>
    <span class="note ${o.mark}">${esc(o.text + took)}</span></a></li>`;
};

export const render = s => {
  const list = needs(s);
  const drives = s.status.drives.map(d => d.job && !terminal(d.job.stage) ? jobPanel(d, d.job) : idlePanel(d, s)).join('');
  const models = Object.fromEntries(s.status.drives.map(d => [d.path, d.model]));
  const finishing = (s.status.finishing || []).map(j => jobPanel({ path: j.drive, model: models[j.drive] }, j, true)).join('');
  const recent = s.history.filter(j => terminal(j.stage)).slice(0, 8);
  const up = s.status.update;
  return `<div class="stack" data-key="now">
    ${list.length ? `<div data-key="needs"><h2 style="margin-bottom:.6rem">${list.length === 1 ? 'One thing needs you' : `${plural(list.length, 'thing')} need you`}</h2><ul class="needs">${list.map(n => n.html).join('')}</ul></div>` : ''}
    ${drives || '<section class="panel quiet" data-key="none"><h2>No disc drive found</h2><p>Connect a DVD or Blu-ray drive. It shows up here within a few seconds. If it does not, run the setup check in <a href="#/settings/setup-check">Settings</a>.</p></section>'}
    ${finishing}
    <div data-key="recent"><div class="pagehead" style="margin:2rem 0 .6rem"><h2>Just finished</h2>${recent.length ? '<a href="#/discs">All discs</a>' : ''}</div>
    ${recent.length ? `<ul class="rows">${recent.map(j => discRow(j, s)).join('')}</ul>` : '<p class="soft">Discs you rip are listed here.</p>'}</div>
    <p class="version small soft" data-key="version">Media Ripper ${esc(s.status.version)}${up ? `. Version ${esc(up.tag)} is available: <a href="${esc(up.url)}" target="_blank" rel="noopener">see what is new</a>` : ''}</p>
  </div>`;
};
