// The person's own list of discs, read from a Google Sheet, next to what is
// really in the library. The sheet is only ever read: ticking is done there.
import { $, $$, esc, disc, get, post, plural, fmtBytes, fmtWhen, filmName, dialog, toast, during } from './lib.js';

export const view = { text: '', filter: 'todo', format: '', shown: 60 };

const FILTERS = [
  ['todo', 'Not ripped', r => r.mark === 'todo' && r.check !== 'tick'],
  ['check', 'To check', r => !!r.check],
  ['ripped', 'Ripped', r => r.mark === 'ripped' || r.check === 'tick'],
  ['stuck', 'X and ?', r => r.mark === 'failed' || r.mark === 'problem'],
  ['all', 'All', () => true],
];
const FORMATS = [['', 'Any disc', () => true], ['4K', '4K', r => r.format === '4K'], ['Blu-ray', 'Blu-ray', r => r.format === 'Blu-ray'], ['DVD', 'DVD', r => r.format === 'DVD'], ['criterion', 'Criterion', r => r.criterion]];
const CHECKS = [
  ['tick', 'Ripped, not ticked yet', 'Media Ripper ripped these. Tick them in your sheet when you like.'],
  ['missing', 'Ticked, but the file is not there', 'Your sheet says these are ripped. Radarr or Sonarr has no file, or not every episode.'],
  ['pick', 'Which one is it?', 'More than one title could be meant, or the year is different. Your answer is remembered here.'],
  ['have', 'In your library, not ticked', 'Radarr or Sonarr has these. Media Ripper has no record of ripping them.'],
  ['smaller', '4K disc, smaller file', 'You own the 4K disc, and the file in Radarr is not 4K.'],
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
  if (f?.have === 'all') out.push(esc([`In ${app}`, f.quality, fmtBytes(f.size)].filter(Boolean).join(', ')) + (f.download ? ', looks like a download' : ''));
  else if (f?.have === 'some') out.push(`Sonarr has every episode of ${f.complete} of ${plural(f.seasons, 'season')}`);
  else if (f && r.mark === 'ripped' && r.check !== 'pick') out.push(r.gone ? `No longer in ${app}` : r.match ? `${app} knows it but has no file` : `Not found in ${app}`);
  if (r.match && matters(r) && plain(r.match.title) !== plain(r.title)) out.push(`Matched with ${esc(filmName(r.match))}`);
  return out;
};

const line = r => {
  const have = r.file?.have === 'all' || r.here || (!r.file && r.mark === 'ripped');
  const look = r.mark === 'failed' || r.mark === 'problem' ? disc(0, 'warn') : r.check === 'missing' ? disc(0, 'warn') : have || r.mark === 'ripped' ? disc(1, 'done') : disc(0, 'missing');
  const known = facts(r);
  const kind = [r.format, r.criterion && 'Criterion'].filter(Boolean).map(x => `<span class="tag">${esc(x)}</span>`).join('');
  const fix = matters(r) && (r.match || r.picked || r.check === 'missing') ? `<button class="plain small" data-do="list-match" data-key="${esc(r.key)}">${r.check === 'missing' && !r.match ? 'Find it' : 'Wrong match?'}</button>` : '';
  return `<li data-key="${r.row}">${look}<div class="grow"><strong>${esc(r.title)}</strong>${r.year ? ` <span class="soft">${esc(r.year)}</span>` : ''} ${kind}
      ${known.length ? `<span class="soft small line">${known.join('. ')}</span>` : ''}
      ${r.check === 'pick' ? `<span class="found line">${r.maybe.map(m => `<button data-do="list-pick" data-key="${esc(r.key)}" data-id="${m.id}">${esc(filmName(m))}</button>`).join('')}<button class="plain" data-do="list-match" data-key="${esc(r.key)}">Something else</button></span>` : ''}</div>
    ${r.check === 'pick' ? '' : fix}<span class="soft small where" title="Its row in your sheet">Row ${r.row}</span></li>`;
};

const setup = `<div class="panel" data-key="setup"><h2>See what is left to rip</h2>
  <p>Media Ripper can read the list of discs you keep in a Google Sheet and compare it with what is in your library. It can only read: nothing here can change the sheet.</p>
  <ol class="steps-list"><li>In your sheet, choose File, Share, Publish to web.</li><li>Choose the tab with your list, and Microsoft Excel (.xlsx) as the format. Then press Publish.</li><li>Copy the link and save it here in Settings.</li></ol>
  <p class="soft">Anyone who has that link can read the tab, so keep it to yourself.</p>
  <div class="actions"><a class="btn primary" href="#/settings/google-sheet">Add the link</a></div></div>`;

export const render = s => {
  const c = s.checklist, head = more => `<div class="stack" data-key="checklist"><div class="pagehead"><h1>Checklist</h1>${more}</div>`;
  if (!c && s.checklistError) return head('') + `<p class="note-box bad" data-key="err">${esc(s.checklistError)}</p></div>`;
  if (!c) return head('') + '<p class="soft" data-key="wait">Reading your sheet and your library…</p></div>';
  if (!c.set) return head('') + setup + '</div>';
  // Without cell colours there is no kind to choose, nor a way to undo it.
  const format = c.colours ? view.format : '', inFormat = FORMATS.find(f => f[0] === format)[2];
  const q = plain(view.text), matches = r => !q || plain(r.title).includes(q) || (!!r.match && plain(r.match.title).includes(q));
  const some = c.rows.filter(r => inFormat(r) && matches(r)), hits = q ? c.rows.filter(matches).length : 0;
  const rows = some.filter(FILTERS.find(f => f[0] === view.filter)[2]);
  const ticked = c.rows.filter(r => r.mark === 'ripped').length;
  const problem = (name, a) => a.state === 'bad' ? `<p class="note-box" data-key="bad-${name}">${name} could not be asked, so nothing is compared with it: ${esc(a.error)}</p>` : '';
  let shown = view.shown;
  const list = part => { const now = part.slice(0, Math.max(0, shown)); shown -= now.length; return now.length ? `<ul class="rows own">${now.map(line).join('')}</ul>` : ''; };
  const body = view.filter !== 'check' ? list(rows) : CHECKS.map(([key, name, why]) => {
    const part = rows.filter(r => r.check === key), html = list(part);
    return html && `<section class="stack" data-key="g-${key}"><div><h2>${name} <span class="soft">${part.length}</span></h2><p class="soft">${why}</p></div>${html}</section>`;
  }).join('');
  const none = hits ? `Nothing here matches, but ${plural(hits, 'disc')} in your whole list ${hits === 1 ? 'does' : 'do'}.`
    : q ? 'No disc in your list matches.'
    : view.filter !== 'check' ? 'There is nothing here.'
    : some.some(r => !r.file) ? 'Nothing to check, but not everything could be compared with your library.'
    : format ? 'Nothing of this kind needs checking.' : 'Your list and your library agree.';
  return head(`<div class="actions"><span class="soft">${ticked} of ${plural(c.rows.length, 'disc')} ticked${c.read_at ? `. Read ${esc(when(c.read_at))}` : ''}</span><button data-do="list-fresh">Read again</button></div>`) + `
    ${c.error ? `<p class="note-box bad" data-key="err">Your sheet could not be read: ${esc(c.error)}.${c.rows.length ? ' What you see is from before.' : ''}</p>` : ''}
    ${problem('Radarr', c.radarr)}${problem('Sonarr', c.sonarr)}
    ${c.rows.length ? `<div class="filters"><input type="search" id="find-row" value="${esc(view.text)}" placeholder="Search your list" aria-label="Search your list">
      <span class="choice" role="group" aria-label="Show">${FILTERS.map(([v, n, test]) => `<button data-do="list-filter" data-filter="${v}" aria-pressed="${v === view.filter}">${n} <span class="soft">${some.filter(test).length}</span></button>`).join('')}</span>
      ${c.colours ? `<select id="row-format" aria-label="Kind of disc">${FORMATS.map(([v, n]) => `<option value="${v}"${v === format ? ' selected' : ''}>${n}</option>`).join('')}</select>` : ''}</div>
    ${body || `<p class="panel quiet" data-key="none">${none}</p>`}
    ${rows.length > view.shown ? `<div class="actions"><button data-do="list-more">Show ${Math.min(60, rows.length - view.shown)} more of ${rows.length}</button></div>` : ''}` : ''}
  </div>`;
};

const choose = async (key, pick) => { await post('/api/checklist/pick', { key, pick }); };

// The dialog that says which film or show of the library a row is.
const openMatch = (r, done) => {
  const word = r.title.replace(/[([].*$/, '').replace(/:.*$/, '').trim() || r.title;
  const d = dialog(`<h2>Which one is ${esc(r.title)}?</h2>
    <p class="soft">Media Ripper remembers this for your list. Your sheet stays as it is.</p>
    <div class="line actions"><label class="check"><input type="radio" name="row-kind" value="movie"${r.tv ? '' : ' checked'}> Movie</label><label class="check"><input type="radio" name="row-kind" value="tv"${r.tv ? ' checked' : ''}> TV show</label>
      <input type="search" class="grow" value="${esc(word)}" aria-label="Search your library"></div>
    <div class="found" aria-live="polite"></div>
    <div class="actions end">${r.picked ? '<button data-none="forget">Forget my choice</button>' : ''}<button data-none="none">It is not in my library</button><button data-close>Go back</button></div>`);
  const found = $('.found', d), text = $('input[type=search]', d), kind = () => $('input[type=radio]:checked', d).value;
  let asked = 0, wait;
  const save = (btn, pick) => during(btn, '', async () => { await choose(r.key, pick); d.close(); toast(pick ? 'Remembered.' : 'Forgotten.'); await done(); });
  const search = async () => {
    const me = ++asked, k = kind();
    if (!text.value.trim()) { found.textContent = 'Type a title to search for.'; return; }
    try {
      const list = await get(`/api/checklist/titles?kind=${k}&q=${encodeURIComponent(text.value)}`);
      if (me !== asked) return;
      found.innerHTML = list.map((x, i) => `<button data-n="${i}" aria-pressed="${x.id === r.match?.id}">${esc(filmName(x))}</button>`).join('') || `Nothing in ${k === 'tv' ? 'Sonarr' : 'Radarr'} matches. Try fewer words.`;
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
  'list-filter': (b, s, load, draw) => { view.filter = b.dataset.filter; view.shown = 60; draw(); },
  'list-more': (b, s, load, draw) => { view.shown += 60; draw(); },
  'list-fresh': (b, s, load) => during(b, 'Reading…', () => load(true)),
  'list-match': (b, s, load) => { const r = s.checklist.rows.find(r => r.key === b.dataset.key); if (r) openMatch(r, load); },
  'list-pick': (b, s, load) => during(b, '', async () => {
    // Two discs of one film share a key, and only one may offer the title.
    const its = m => m.id === +b.dataset.id, r = s.checklist.rows.find(r => r.key === b.dataset.key && r.maybe?.some(its)), m = r.maybe.find(its);
    await choose(r.key, { kind: r.tv ? 'tv' : 'movie', id: m.id, title: m.title, year: m.year });
    toast('Remembered.'); await load();
  }),
};
