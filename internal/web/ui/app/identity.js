// Saying what a disc is: one search over movies and TV shows, with how many
// of the disc's titles are as long as each result, or a title typed by hand;
// the season; and whether a movie spans several discs. Used to correct a
// title, to check a disc and to label its titles.
import { $, $$, esc, get, heading, isTV, post, during, toast, dialog, jobURL, picksOf, fmtDur, plural, cap, filmName, editionOf } from './lib.js';

const secs = ns => Math.round((ns || 0) / 1e9);
// fits says whether a title of this length can be the movie, or an episode.
export const fits = (kind, runtime, length) => runtime > 0 && (kind === 'tv' ? length > runtime * .65 && length < runtime * 1.35 : Math.abs(length - runtime) <= 480);

// Editions that are offered; any other name can be typed.
const EDITIONS = ['Final Cut', "Director's Cut", 'Extended Edition', 'Theatrical Cut', 'Unrated', 'IMAX'];

// The edition is asked for where there is one title it can be of. Labels name
// that of each title in their own form (uid lab).
export const identityHTML = (j, uid) => {
  const id = j.identity || {}, tv = id.kind === 'tv', known = (tv || id.kind === 'movie') && !!id.title;
  const part = j.part, joined = part?.state === 'joined';
  const at = known ? { kind: id.kind, title: id.title, year: id.year || '', tmdb: id.tmdb_id || '', tvdb: id.tvdb_id || '', runtime: secs(tv ? id.episode_runtime : id.runtime) } : { kind: 'movie', title: '', year: '', tmdb: '', tvdb: '', runtime: 0 };
  return `<div class="ident" data-ident data-uid="${uid}" ${Object.entries(at).map(([k, v]) => `data-${k}="${esc(v)}"`).join(' ')}>
    <div class="line"><label class="f grow"><span>Title</span><input data-i="q" type="search" value="${esc(id.title || j.label || '')}" autocomplete="off"></label><button type="button" data-i="search">Search</button></div>
    <div class="choice" role="group" aria-label="Show">${[['', 'All'], ['movie', 'Movies'], ['tv', 'TV shows']].map(([v, n]) => `<button type="button" data-only="${v}" aria-pressed="${!v}">${n}</button>`).join('')}</div>
    <fieldset><legend class="sr">Title</legend><div data-i="found"></div><p data-i="say" role="status" class="soft"></p>
      <label class="result"><input type="radio" name="pick-${uid}" value="hand"><span>Enter manually</span></label></fieldset>
    <div class="line" data-i="hand" hidden><label class="f grow"><span>Title</span><input data-i="title" autocomplete="off"></label><label class="f"><span>Year</span><input data-i="year" type="number"></label>
      <label class="check"><input type="radio" name="kind-${uid}" value="movie"> Movie</label><label class="check"><input type="radio" name="kind-${uid}" value="tv"> TV show</label></div>
    <div class="line rule" data-tv${tv ? '' : ' hidden'}><label class="f"><span>Season</span><input data-i="season" type="number" min="1" value="${id.season || 1}"></label><span data-i="more-tv"></span></div>
    ${uid === 'lab' || (uid === 'dlg' && picksOf(j).filter(p => !p.extra).length > 1) ? '' : `<div class="line rule" data-movie${tv ? ' hidden' : ''}><label class="f"><span>Edition (optional)</span><input data-i="edition" list="editions-${uid}" maxlength="60" value="${esc(editionOf(j))}" autocomplete="off"></label><datalist id="editions-${uid}">${EDITIONS.map(e => `<option value="${esc(e)}">`).join('')}</datalist></div>`}
    ${joined ? '' : `<div class="line rule" data-movie${tv ? ' hidden' : ''}><label class="check"><input type="checkbox" data-i="split"${part ? ' checked' : ''}> Movie spans multiple discs</label>
      <span data-i="which"${part ? '' : ' hidden'}>Disc <input data-i="part" type="number" min="1" max="20" value="${part?.number || id.disc || 1}" aria-label="Disc number"> of <input data-i="parts" type="number" min="2" max="20" value="${part?.total || 2}" aria-label="Number of discs"></span></div>`}
  </div>`;
};

export const readIdentity = root => {
  const ident = $('[data-ident]', root), at = ident.dataset, q = n => $(`[data-i="${n}"]`, ident), num = n => parseInt(q(n)?.value, 10) || 0;
  const kind = at.kind, split = kind === 'movie' && q('split'), cut = kind === 'movie' && q('edition');
  return {
    ...(cut && !cut.disabled ? { edition: cut.value.trim() } : {}),
    kind, title: at.title.trim(), year: +at.year || 0, tmdb_id: +at.tmdb || 0, tvdb_id: +at.tvdb || 0,
    season: kind === 'tv' ? num('season') : 0,
    part: split ? (split.checked ? num('part') || 1 : -1) : 0,
    parts: split && split.checked ? num('parts') || 2 : 0,
  };
};
// How long the movie or a usual episode is, in seconds; 0 when nobody said.
export const runtimeOf = root => +$('[data-ident]', root).dataset.runtime || 0;

// wireIdentity makes the fields work. lengths are those of the disc's titles
// in seconds; picked runs when the person chooses something else. It returns
// the function that searches.
export const wireIdentity = (root, lengths = [], picked = () => {}, searchNow = true) => {
  const ident = $('[data-ident]', root), at = ident.dataset, q = n => $(`[data-i="${n}"]`, ident), found = q('found'), say = q('say');
  const sameAs = x => x.kind === at.kind && ((x.tmdb && x.tmdb === at.tmdb) || (x.tvdb && x.tvdb === at.tvdb) || (x.title === at.title && String(x.year) === at.year));
  const start = at.title ? { kind: at.kind, title: at.title, year: at.year, tmdb: at.tmdb, tvdb: at.tvdb, runtime: +at.runtime, now: true } : null;
  let list = start ? [start] : [], only = '', asked = 0, hand = false;
  const tell = () => ident.dispatchEvent(new Event('input', { bubbles: true })); // as if typed

  const row = (x, i) => {
    const n = lengths.filter(l => fits(x.kind, x.runtime, l)).length;
    const what = [`${x.kind === 'tv' ? 'TV show' : 'Movie'}${x.year ? `, ${x.year}` : ''}`, x.kind === 'tv' ? [x.seasons && plural(x.seasons, 'season'), x.runtime && `${Math.round(x.runtime / 60)} min episodes`].filter(Boolean).join(', ') : x.runtime && `${fmtDur(x.runtime * 1e9).replace(/:\d\d$/, '')}`].filter(Boolean);
    const fit = !x.runtime || !lengths.length ? '' : n ? (x.kind === 'tv' ? `${n} of ${plural(lengths.length, 'title')} match length` : 'Length matches') : 'Length does not match';
    return `<label class="result"><input type="radio" name="pick-${at.uid}" value="${i}"${!hand && sameAs(x) ? ' checked' : ''}><span><strong>${esc(x.title)}</strong><span class="soft">${esc([...what, x.now && 'current match'].filter(Boolean).join(', '))}</span></span>${fit ? `<span class="fit${n ? ' good' : ''}">${esc(fit)}</span>` : ''}</label>`;
  };
  const draw = () => { found.innerHTML = list.map((x, i) => !only || x.kind === only || sameAs(x) ? row(x, i) : '').join(''); };
  const kindShown = () => {
    const tv = at.kind === 'tv';
    $$('[data-tv]', root).forEach(e => { e.hidden = !tv; });
    $$('[data-movie]', root).forEach(e => { e.hidden = tv; });
  };
  const choose = x => {
    Object.assign(at, { kind: x.kind, title: x.title, year: x.year || '', tmdb: x.tmdb || '', tvdb: x.tvdb || '', runtime: x.runtime || 0 });
    kindShown(); picked(x); tell();
  };
  const typed = () => ({ kind: $('input[type=radio][name^=kind]:checked', ident)?.value || 'movie', title: q('title').value.trim(), year: q('year').value });

  const search = async () => {
    const text = q('q').value.trim(), me = ++asked;
    if (!text) { say.textContent = 'Enter a title.'; return; }
    say.textContent = 'Searching…';
    try {
      const r = await get(`/api/lookup?kind=all&q=${encodeURIComponent(text)}`);
      if (me !== asked) return;
      const hits = r.results.slice(0, 16).map(x => ({ kind: x.kind, title: x.title, year: x.year || '', tmdb: String(x.tmdb_id || ''), tvdb: String(x.tvdb_id || ''), runtime: secs(x.runtime), seasons: x.seasons }));
      // What is chosen stays in the list, whatever is searched for.
      const mine = hits.find(sameAs), kept = !hand && at.title && (list.find(sameAs) || start);
      if (mine && !hand) { mine.now = !!kept?.now; if (!+at.runtime && mine.runtime) at.runtime = mine.runtime; }
      list = kept && !mine ? [kept, ...hits] : hits;
      draw();
      // A title with the edition in it: the movie is listed without.
      const cut = q('edition');
      if (cut && r.edition && !cut.value && !('typed' in cut.dataset)) cut.value = r.edition;
      say.textContent = [hits.length ? '' : 'No results', ...(r.missing || []).map(m => m + '.')].filter(Boolean).join(' ');
      tell();
    } catch (e) {
      if (me === asked) say.textContent = `${cap(e.message)}.`;
    }
  };

  ident.addEventListener('change', e => {
    if (e.target.name === `pick-${at.uid}`) {
      hand = e.target.value === 'hand'; q('hand').hidden = !hand;
      if (!hand) { choose(list[+e.target.value]); return; }
      if (!q('title').value) q('title').value = q('q').value;
      const k = $(`input[name="kind-${at.uid}"][value="${at.kind}"]`, ident);
      if (!$('input[type=radio][name^=kind]:checked', ident)) k.checked = true;
      choose(typed()); q('title').focus();
    } else if (e.target.name === `kind-${at.uid}`) choose(typed());
  });
  for (const n of ['title', 'year']) q(n).oninput = () => Object.assign(at, { ...typed(), tmdb: '', tvdb: '', runtime: 0 });
  $$('[data-only]', ident).forEach(b => b.onclick = () => { only = b.dataset.only; $$('[data-only]', ident).forEach(x => x.setAttribute('aria-pressed', String(x === b))); draw(); });
  q('search').onclick = search;
  q('q').onkeydown = e => { if (e.key === 'Enter') { e.preventDefault(); search(); } };
  if (q('edition')) q('edition').oninput = () => { q('edition').dataset.typed = ''; };
  if (q('split')) q('split').onchange = () => { q('which').hidden = !q('split').checked; };
  draw();
  if (searchNow) search();
  return search;
};

// The dialog that corrects a disc's title at any point.
export const openTitle = (j, done) => {
  const d = dialog(`<h2>Change title</h2>
    <p class="soft">Current: ${esc(heading(j))}</p>
    ${identityHTML(j, 'dlg')}
    <p class="small soft" data-tv${isTV(j) ? '' : ' hidden'}>Episode numbers continue from the last disc of the season.</p>
    <div class="actions end"><button data-close>Cancel</button><button class="primary" data-save>Save</button></div>`);
  wireIdentity(d, picksOf(j).map(p => secs(p.title.duration)));
  $('[data-save]', d).onclick = e => {
    const id = readIdentity(d);
    if (!id.title) { toast('Select a title.', true); return; }
    during(e.currentTarget, 'Saving…', async () => {
      const r = await post(jobURL(j.id, '/title'), id);
      toast((r.message || 'Title changed') + '.');
      d.close(); done();
    });
  };
};
export const nameOfIdentity = id => id.title ? filmName(id) + (id.edition ? `, ${id.edition}` : '') + (id.kind === 'tv' ? `, season ${id.season}` : '') : '';
