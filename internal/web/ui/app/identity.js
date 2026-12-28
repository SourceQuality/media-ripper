// Saying what a disc is: movie or TV show, the title from Radarr's or
// Sonarr's search, and whether a movie spans several discs. Used to correct
// a title, to review a disc and to label its titles.
import { $, $$, esc, get, heading, isTV, post, during, toast, dialog, jobURL } from './lib.js';

export const identityHTML = (j, uid) => {
  const id = j.identity || {}, tv = id.kind === 'tv';
  const known = id.kind === 'tv' || id.kind === 'movie';
  const part = j.part, joined = part?.state === 'joined';
  return `<div class="ident" data-ident data-tmdb="${known ? id.tmdb_id || '' : ''}" data-tvdb="${known ? id.tvdb_id || '' : ''}">
    <div class="line">
      <label class="check"><input type="radio" name="kind-${uid}" value="movie"${tv ? '' : ' checked'}> Movie</label>
      <label class="check"><input type="radio" name="kind-${uid}" value="tv"${tv ? ' checked' : ''}> TV show</label>
    </div>
    <div class="line">
      <label class="f grow"><span>Title</span><input data-i="title" value="${esc(id.title || j.label || '')}" autocomplete="off"></label>
      <label class="f"><span>Year</span><input data-i="year" type="number" value="${id.year || ''}"></label>
      <label class="f" data-tv${tv ? '' : ' hidden'}><span>Season</span><input data-i="season" type="number" min="1" value="${id.season || 1}"></label>
      <button type="button" data-i="search">Search</button>
    </div>
    <div class="found" data-i="found" aria-live="polite"></div>
    ${joined ? '' : `<div class="split" data-movie${tv ? ' hidden' : ''}>
      <label class="check"><input type="checkbox" data-i="split"${part ? ' checked' : ''}> This movie is split over several discs</label>
      <span data-i="which"${part ? '' : ' hidden'}>This is disc <input data-i="part" type="number" min="1" max="20" value="${part?.number || id.disc || 1}" aria-label="Disc number"> of <input data-i="parts" type="number" min="2" max="20" value="${part?.total || 2}" aria-label="Number of discs"></span>
    </div>`}
  </div>`;
};

export const kindOf = root => $('input[type=radio]:checked', root).value;

export const readIdentity = root => {
  const ident = $('[data-ident]', root), q = n => $(`[data-i="${n}"]`, ident), num = n => parseInt(q(n)?.value, 10) || 0;
  const kind = kindOf(ident), split = kind === 'movie' && q('split');
  return {
    kind, title: q('title').value.trim(), year: num('year'),
    tmdb_id: +ident.dataset.tmdb || 0, tvdb_id: +ident.dataset.tvdb || 0,
    season: kind === 'tv' ? num('season') : 0,
    part: split ? (split.checked ? num('part') || 1 : -1) : 0,
    parts: split && split.checked ? num('parts') || 2 : 0,
  };
};

// wireIdentity makes the fields work; changed runs when the kind changes.
export const wireIdentity = (root, changed = () => {}, searchNow = false) => {
  const ident = $('[data-ident]', root), q = n => $(`[data-i="${n}"]`, ident), found = q('found');
  let asked = 0;
  const search = async () => {
    const text = q('title').value.trim(), kind = kindOf(ident), me = ++asked;
    if (!text) { found.textContent = 'Type a title to search for.'; return; }
    found.textContent = `Searching ${kind === 'tv' ? 'Sonarr' : 'Radarr'}…`;
    try {
      const list = await get(`/api/lookup?kind=${kind}&q=${encodeURIComponent(text)}`);
      if (me !== asked) return;
      found.innerHTML = list.length ? list.slice(0, 10).map((x, i) => `<button type="button" data-n="${i}" aria-pressed="false">${esc(x.title)}${x.year ? ` (${x.year})` : ''}</button>`).join('')
        : 'Nothing found. Try fewer words, or the original title.';
      $$('button', found).forEach(b => b.onclick = () => {
        const x = list[+b.dataset.n];
        q('title').value = x.title; q('year').value = x.year || '';
        ident.dataset.tmdb = x.tmdb_id || ''; ident.dataset.tvdb = x.tvdb_id || '';
        $$('button', found).forEach(o => o.setAttribute('aria-pressed', String(o === b)));
        ident.dispatchEvent(new Event('input', { bubbles: true })); // as if typed
      });
    } catch (e) {
      if (me === asked) found.textContent = e.message;
    }
  };
  const forget = () => { ident.dataset.tmdb = ident.dataset.tvdb = ''; $$('button', found).forEach(b => b.setAttribute('aria-pressed', 'false')); };
  $$('input[type=radio]', ident).forEach(r => r.onchange = () => {
    const tv = kindOf(ident) === 'tv';
    $$('[data-tv]', root).forEach(e => { e.hidden = !tv; });
    $$('[data-movie]', root).forEach(e => { e.hidden = tv; });
    forget(); changed(tv);
    search(); // the other kind is the other app
  });
  q('search').onclick = search;
  // Typing a new title lets go of the old one's ids.
  q('title').oninput = forget;
  q('title').onkeydown = e => { if (e.key === 'Enter') { e.preventDefault(); search(); } };
  if (q('split')) q('split').onchange = () => { q('which').hidden = !q('split').checked; };
  if (searchNow) search();
};

// The dialog that corrects a disc's title at any point.
export const openTitle = (j, done) => {
  const d = dialog(`<h2>What is this disc?</h2>
    <p class="soft">Now: ${esc(heading(j))}</p>
    ${identityHTML(j, 'dlg')}
    <p class="small soft" data-tv${isTV(j) ? '' : ' hidden'}>Episodes are numbered in playback order from where that season stopped.</p>
    <div class="actions end"><button data-close>Go back</button><button class="primary" data-save>Change title</button></div>`);
  wireIdentity(d, undefined, true);
  $('[data-save]', d).onclick = e => {
    const id = readIdentity(d);
    if (!id.title) { toast('Type a title first.', true); return; }
    during(e.currentTarget, 'Changing… an import can take a minute', async () => {
      const r = await post(jobURL(j.id, '/title'), id);
      toast((r.message || 'Title changed') + '.');
      d.close(); done();
    });
  };
};
