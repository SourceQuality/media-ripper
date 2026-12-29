// The person's own list of discs, read from a Google Sheet, next to what is
// really in the library. The sheet is only ever read: ticking is done there.
import { tabs } from './discs.js';
import { fold, FEW } from './folds.js';
import { $, $$, esc, disc, get, post, plural, fmtBytes, fmtWhen, filmName, dialog, toast, during } from './lib.js';

// shown is how many rows are on the page, by list; PAGE unless more were asked for.
export const view = { text: '', filter: 'todo', format: '', shown: {} };
const PAGE = 60;

const FILTERS = [
  ['todo', 'Not ripped', r => r.mark === 'todo' && r.check !== 'tick'],
  ['check', 'Mismatches', r => !!r.check],
  ['ripped', 'Ripped', r => r.mark === 'ripped' || r.check === 'tick'],
  ['stuck', 'Failed or unsure', r => r.mark === 'failed' || r.mark === 'problem'],
  ['all', 'All', () => true],
];
const FORMATS = [['', 'All formats', () => true], ['4K', '4K', r => r.format === '4K'], ['Blu-ray', 'Blu-ray', r => r.format === 'Blu-ray'], ['DVD', 'DVD', r => r.format === 'DVD'], ['criterion', 'Criterion', r => r.criterion]];
const CHECKS = [
  ['tick', 'Ripped, not checked off', 'Ripped here but not checked in the sheet'],
  ['missing', 'Checked off, file missing', 'Missing or incomplete in Radarr or Sonarr'],
  ['pick', 'Multiple matches', 'Select the correct title'],
  ['have', 'In library, not checked off', 'Found in Radarr or Sonarr, not ripped here'],
  ['smaller', '4K disc, lower resolution file', 'The file in Radarr is not 4K'],
];

const appOf = r => r.tv ? 'Sonarr' : 'Radarr';
const when = t => fmtWhen(t).replace(/^[TY](?=oday|esterday)/, c => c.toLowerCase());
const plain = s => s.toLowerCase().normalize('NFD').replace(/[^\p{L}\p{N}]+/gu, '');

// Which film an unripped disc is says nothing yet while there is no file.
const matters = r => r.picked || !!r.check || !!r.here || r.mark === 'ripped' || (!!r.file && r.file.have !== 'none');

// What is known about a row, in a few short parts.
const facts = r => {
  const out = [], f = r.file, app = appOf(r);
  if (r.mark === 'failed') out.push('Marked X');
  if (r.mark === 'problem') out.push('Marked ?');
  if (r.note) out.push(`“${esc(r.note)}”`);
  if (r.here) out.push(`<a href="#/discs/${encodeURIComponent(r.here.job_id)}">Ripped here</a> ${esc(when(r.here.at))}`);
  if (f?.have === 'all') out.push(esc([`In ${app}`, f.quality, fmtBytes(f.size)].filter(Boolean).join(', ')) + (f.download ? ', possibly downloaded' : ''));
  else if (f?.have === 'some') out.push(`${f.complete} of ${plural(f.seasons, 'season')} complete in Sonarr`);
  else if (f && r.mark === 'ripped' && r.check !== 'pick') out.push(r.gone ? `No longer in ${app}` : r.match ? `No file in ${app}` : `Not found in ${app}`);
  if (r.match && matters(r) && plain(r.match.title) !== plain(r.title)) out.push(`Matched to ${esc(filmName(r.match))}`);
  return out;
};

const line = r => {
  const have = r.file?.have === 'all' || r.here || (!r.file && r.mark === 'ripped');
  const look = r.mark === 'failed' || r.mark === 'problem' ? disc(0, 'warn') : r.check === 'missing' ? disc(0, 'warn') : have || r.mark === 'ripped' ? disc(1, 'done') : disc(0, 'missing');
  const known = facts(r);
  const kind = [r.format, r.criterion && 'Criterion'].filter(Boolean).map(x => `<span class="tag">${esc(x)}</span>`).join('');
  const fix = matters(r) && (r.match || r.picked || r.check === 'missing') ? `<button class="plain small" data-do="list-match" data-key="${esc(r.key)}">${r.check === 'missing' && !r.match ? 'Find match' : 'Change match'}</button>` : '';
  return `<li data-key="${r.row}">${look}<div class="grow"><strong>${esc(r.title)}</strong>${r.year ? ` <span class="soft">${esc(r.year)}</span>` : ''} ${kind}
      ${known.length ? `<span class="soft small line">${known.join('. ')}</span>` : ''}
      ${r.check === 'pick' ? `<span class="found line">${r.maybe.map(m => `<button data-do="list-pick" data-key="${esc(r.key)}" data-id="${m.id}">${esc(filmName(m))}</button>`).join('')}<button class="plain" data-do="list-match" data-key="${esc(r.key)}">Other…</button></span>` : ''}</div>
    ${r.check === 'pick' ? '' : fix}<span class="soft small where" title="Row in the sheet">Row ${r.row}</span></li>`;
};

const setup = `<div class="panel" data-key="setup"><h2>Google Sheet not connected</h2>
  <p>Compares a list of discs in a Google Sheet with your library. Read-only.</p>
  <ol class="steps-list"><li>In Google Sheets: File, Share, Publish to web</li><li>Select the tab and Microsoft Excel (.xlsx), then Publish</li><li>Paste the link in Settings</li></ol>
  <p class="soft">Anyone with the link can view the tab.</p>
  <div class="actions"><a class="btn primary" href="#/settings/google-sheet">Open settings</a></div></div>`;

export const render = s => {
  const c = s.checklist, head = more => `<div class="stack" data-key="checklist"><div class="pagehead"><h1>Checklist</h1>${tabs('list')}</div>${more}`;
  if (!c && s.checklistError) return head('') + `<p class="note-box bad" data-key="err">${esc(s.checklistError)}</p></div>`;
  if (!c) return head('') + '<p class="soft" data-key="wait">Loading…</p></div>';
  if (!c.set) return head('') + setup + '</div>';
  // Without cell colours there is no kind to choose, nor a way to undo it.
  const format = c.colours ? view.format : '', inFormat = FORMATS.find(f => f[0] === format)[2];
  const q = plain(view.text), matches = r => !q || plain(r.title).includes(q) || (!!r.match && plain(r.match.title).includes(q));
  const some = c.rows.filter(r => inFormat(r) && matches(r)), hits = q ? c.rows.filter(matches).length : 0;
  const rows = some.filter(FILTERS.find(f => f[0] === view.filter)[2]);
  const ticked = c.rows.filter(r => r.mark === 'ripped').length;
  const problem = (name, a) => a.state === 'bad' ? `<p class="note-box" data-key="bad-${name}">${name} unavailable: ${esc(a.error)}</p>` : '';
  const list = (part, key) => {
    const shown = view.shown[key] || PAGE, left = part.length - shown;
    return part.length ? `<ul class="rows own">${part.slice(0, shown).map(line).join('')}</ul>${left > 0 ? `<div class="actions"><button data-do="list-more" data-list="${key}">Show ${Math.min(PAGE, left)} more of ${part.length}</button></div>` : ''}` : '';
  };
  // What a search finds is not left folded.
  const body = view.filter !== 'check' ? list(rows, 'all') : rows.length ? `<div data-key="groups">${CHECKS.map(([key, name, why]) => {
    const part = rows.filter(r => r.check === key);
    return part.length ? `<details class="folds group"${q ? ` data-key="found-${key}-${esc(q)}" open` : fold(`check-${key}`, part.length <= FEW)}><summary><h2>${name}</h2> <span class="soft">${part.length}</span></summary><p class="soft">${why}</p>${list(part, key)}</details>` : '';
  }).join('')}</div>` : '';
  const none = hits ? `No matches in this filter. ${plural(hits, 'match', 'matches')} in All.`
    : q ? 'No matches'
    : view.filter !== 'check' ? 'No discs'
    : some.some(r => !r.file) ? 'No mismatches. Some titles were not compared.'
    : format ? 'No mismatches in this format' : 'No mismatches';
  return head(`<div class="actions"><span class="soft">${ticked} of ${plural(c.rows.length, 'disc')} checked off${c.read_at ? `. Updated ${esc(when(c.read_at))}` : ''}</span><button data-do="list-fresh">Refresh</button></div>`) + `
    ${c.error ? `<p class="note-box bad" data-key="err">Could not read sheet: ${esc(c.error)}${c.rows.length ? '. Showing the last version.' : ''}</p>` : ''}
    ${problem('Radarr', c.radarr)}${problem('Sonarr', c.sonarr)}
    ${c.rows.length ? `<div class="filters"><input type="search" id="find-row" value="${esc(view.text)}" placeholder="Search checklist" aria-label="Search checklist">
      <span class="choice" role="group" aria-label="Show">${FILTERS.map(([v, n, test]) => `<button data-do="list-filter" data-filter="${v}" aria-pressed="${v === view.filter}">${n} <span class="soft">${some.filter(test).length}</span></button>`).join('')}</span>
      ${c.colours ? `<select id="row-format" aria-label="Format">${FORMATS.map(([v, n]) => `<option value="${v}"${v === format ? ' selected' : ''}>${n}</option>`).join('')}</select>` : ''}</div>
    ${body || `<p class="panel quiet" data-key="none">${none}</p>`}` : ''}
  </div>`;
};

const choose = async (key, pick) => { await post('/api/checklist/pick', { key, pick }); };

// The dialog that says which film or show of the library a row is.
const openMatch = (r, done) => {
  const word = r.title.replace(/[([].*$/, '').replace(/:.*$/, '').trim() || r.title;
  const d = dialog(`<h2>Match ${esc(r.title)}</h2>
    <div class="line actions"><label class="check"><input type="radio" name="row-kind" value="movie"${r.tv ? '' : ' checked'}> Movie</label><label class="check"><input type="radio" name="row-kind" value="tv"${r.tv ? ' checked' : ''}> TV show</label>
      <input type="search" class="grow" value="${esc(word)}" aria-label="Search library"></div>
    <div class="found" aria-live="polite"></div>
    <div class="actions end">${r.picked ? '<button data-none="forget">Clear match</button>' : ''}<button data-none="none">Not in library</button><button data-close>Cancel</button></div>`);
  const found = $('.found', d), text = $('input[type=search]', d), kind = () => $('input[type=radio]:checked', d).value;
  let asked = 0, wait;
  const save = (btn, pick) => during(btn, '', async () => { await choose(r.key, pick); d.close(); toast(pick ? 'Match saved' : 'Match cleared'); await done(); });
  const search = async () => {
    const me = ++asked, k = kind();
    if (!text.value.trim()) { found.textContent = 'Enter a title'; return; }
    try {
      const list = await get(`/api/checklist/titles?kind=${k}&q=${encodeURIComponent(text.value)}`);
      if (me !== asked) return;
      found.innerHTML = list.map((x, i) => `<button data-n="${i}" aria-pressed="${x.id === r.match?.id}">${esc(filmName(x))}</button>`).join('') || `No results in ${k === 'tv' ? 'Sonarr' : 'Radarr'}`;
      $$('button', found).forEach(b => b.onclick = () => { const x = list[+b.dataset.n]; save(b, { kind: k, id: x.id, title: x.title, year: x.year }); });
    } catch (e) { if (me === asked) found.textContent = e.message; }
  };
  text.oninput = () => { clearTimeout(wait); wait = setTimeout(search, 200); };
  $$('input[type=radio]', d).forEach(x => x.onchange = () => { found.textContent = ''; search(); });
  $$('[data-none]', d).forEach(b => b.onclick = () => save(b, b.dataset.none === 'none' ? { kind: kind() } : null));
  search();
};

// actions are the buttons of this page: load reads the list again, draw only
// shows it again.
export const actions = {
  'list-filter': (b, s, load, draw) => { view.filter = b.dataset.filter; view.shown = {}; draw(); },
  'list-more': (b, s, load, draw) => { const key = b.dataset.list; view.shown[key] = (view.shown[key] || PAGE) + PAGE; draw(); },
  'list-fresh': (b, s, load) => during(b, 'Refreshing…', () => load(true)),
  'list-match': (b, s, load) => { const r = s.checklist.rows.find(r => r.key === b.dataset.key); if (r) openMatch(r, load); },
  'list-pick': (b, s, load) => during(b, '', async () => {
    // Two discs of one film share a key, and only one may offer the title.
    const its = m => m.id === +b.dataset.id, r = s.checklist.rows.find(r => r.key === b.dataset.key && r.maybe?.some(its)), m = r.maybe.find(its);
    await choose(r.key, { kind: r.tv ? 'tv' : 'movie', id: m.id, title: m.title, year: m.year });
    toast('Match saved'); await load();
  }),
};
