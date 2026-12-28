// Pictures of what is on a disc: stills and previews of its titles, the
// official pictures to hold them against, and the live picture of a rip.
import { $, $$, esc, cap, get, jobURL, fmtDur, picksOf, pickCode, isMovie, pad, toast, dialog } from './lib.js';
import { readIdentity } from './identity.js';

const uhd = (j, tid) => /2160|3840/.test((j.titles || []).find(t => t.id === +tid)?.video || '');

// ---- a title next to its official picture ----

// shotsHTML is a still of a title with a button to play it, and room for
// the official picture. why says what stands in for a still, if anything.
export const shotsHTML = (j, tid, dur, why = '') => `<div class="shots">
  <figure><div class="thumb">${why ? esc(why) : `<img loading="lazy" alt="Still from title ${tid}" src="${jobURL(j.id, `/titles/${tid}/thumb`)}">`}</div>
    <figcaption>${why ? '' : `<button type="button" class="plain" data-play="${tid}" data-dur="${Math.round((dur || 0) / 1e9)}">Play title ${tid}</button>`}</figcaption></figure>
  <figure data-official hidden><div class="thumb"></div><figcaption></figcaption></figure></div>`;

// wireShots plays titles and keeps the official pictures in step with what
// the form says each title is. episodeOf returns a row's season and episode,
// or null when it is no episode.
export const wireShots = (form, j, episodeOf) => {
  $$('[data-play]', form).forEach(b => b.onclick = () => openPlayer(j, b.dataset.play, +b.dataset.dur));
  // What was said about each season, kept while the form is open.
  const guides = new Map(), note = $('[data-guide-note]', form);
  const guideFor = query => {
    if (!guides.has(query)) guides.set(query, get('/api/episodes?' + query).catch(e => {
      setTimeout(() => guides.delete(query), 20000); // then it may be asked again
      return { episodes: [], error: `${e.status === 404 ? cap(e.message) : `The official episode pictures could not be looked up: ${e.message}`}.` };
    }));
    return guides.get(query);
  };
  // The name a title came with belongs to the episode it came as.
  const episodeKey = (li, id) => JSON.stringify([id.tvdb_id, id.tmdb_id, episodeOf(li, id)]);
  const names = $$('[data-ep-name]', form).map(el => ({ el, li: el.closest('[data-title]'), text: el.textContent }));
  for (const n of names) n.key = episodeKey(n.li, readIdentity(form));
  const show = (li, at, g, query) => {
    const box = $('[data-official]', li), name = $('[data-ep-name]', li), e = g.episodes.find(x => x.number === at.episode);
    if (name && e?.title) name.textContent = e.title;
    box.hidden = !!g.error;
    if (g.error) { note.textContent = g.error; note.hidden = false; return; }
    const src = e?.picture ? `/api/episodes/picture?${query}&episode=${at.episode}` : '';
    if (!src || src !== $('img', box)?.getAttribute('src')) $('.thumb', box).innerHTML = src ? `<img alt="Official picture of episode ${at.episode}" src="${esc(src)}">` : e ? 'No official picture' : 'No such episode';
    $('figcaption', box).textContent = e ? `S${pad(at.season)}E${pad(at.episode)} on ${g.source}: ${e.title || 'no title'}${e.runtime ? `, ${Math.round(e.runtime / 6e10)} min` : ''}` : `Season ${at.season} has no episode ${at.episode} on ${g.source}`;
  };
  let asked = 0, timer;
  const update = () => {
    const me = ++asked, id = readIdentity(form), known = id.kind === 'tv' && (id.tvdb_id || id.tmdb_id);
    note.hidden = true;
    for (const n of names) n.el.textContent = n.key === episodeKey(n.li, id) ? n.text : n.el.dataset.epName;
    for (const li of $$('[data-title]', form)) {
      const at = known && episodeOf(li, id);
      if (!at || !(at.season > 0) || !(at.episode > 0)) { $('[data-official]', li).hidden = true; continue; }
      const query = new URLSearchParams({ tvdb_id: id.tvdb_id, tmdb_id: id.tmdb_id, season: at.season }).toString();
      guideFor(query).then(g => { if (me === asked) show(li, at, g, query); });
    }
  };
  form.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(update, 250); });
  update();
};

// ---- playing a title ----

export const openPlayer = (j, tid, dur) => {
  const at = [0, .25, .5, .75].map(f => Math.floor(dur * f));
  const d = dialog(`<h2>Title ${esc(tid)}</h2><video controls autoplay playsinline></video>
    ${uhd(j, tid) ? '<p class="small soft">4K is shown at about one picture a second, with its sound.</p>' : ''}
    <div class="actions"><span class="soft">Start at</span>${at.map(s => `<button data-at="${s}">${fmtDur(s * 1e9)}</button>`).join('')}<span class="grow"></span><button data-close>Close</button></div>`, 'player');
  const video = $('video', d), play = s => { video.src = jobURL(j.id, `/titles/${tid}/preview?start=${s}`); };
  video.onerror = async () => {
    const src = video.getAttribute('src'), stop = new AbortController();
    if (!src) return;
    let why = '';
    try {
      const r = await fetch(src, { signal: stop.signal });
      if (!r.ok) why = (await r.json()).error;
    } catch { /* it stays unknown */ }
    stop.abort();
    if (video.getAttribute('src') === src) toast(why ? `${cap(why)}.` : 'The preview could not be played.', true);
  };
  $$('[data-at]', d).forEach(b => b.onclick = () => play(b.dataset.at));
  // Letting go of the stream frees the drive for the next one.
  d.addEventListener('close', () => { video.removeAttribute('src'); video.load(); });
  play(0);
};

// ---- the live picture ----

// By job: the picture, the title it is of and how far in, and when to ask
// for the next. The server says when: it makes few, so the rip is not
// slowed, and none at all while nobody looks.
const live = {};

export const liveHTML = j => {
  const p = live[j.id];
  if (!p?.url || j.stage !== 'ripping') return '';
  const pick = picksOf(j).find(x => x.title.id === p.title);
  return `<figure class="live" data-key="live"><div class="thumb"><img alt="A picture of what is being ripped" src="${esc(p.url)}"></div>
    <figcaption class="small soft">${esc(pick ? pickCode(pick, isMovie(j)) : `Title ${p.title}`)} at ${esc(fmtDur(p.at * 1e9))}</figcaption></figure>`;
};

const ask = async (id, redraw) => {
  const p = live[id];
  p.next = Infinity;
  let wait = 10;
  try {
    const r = await fetch(jobURL(id, '/live'));
    wait = +r.headers.get('X-Next') || wait;
    if (live[id] !== p) return; // it is not ripping any more
    if (r.status === 200) {
      const old = p.url;
      p.url = URL.createObjectURL(await r.blob());
      p.title = +r.headers.get('X-Title'); p.at = +r.headers.get('X-Position');
      redraw();
      if (old) setTimeout(() => URL.revokeObjectURL(old), 1000);
    } else if (!r.ok && p.url) { URL.revokeObjectURL(p.url); p.url = ''; redraw(); }
  } catch { /* the page says so when the server is gone */ }
  p.next = Date.now() + wait * 1000;
};

// watchLive asks for the pictures of the jobs that are on the page.
export const watchLive = (jobs, redraw) => {
  const ripping = jobs.filter(j => j.stage === 'ripping');
  for (const id of Object.keys(live)) if (!ripping.some(j => j.id === id)) { if (live[id].url) URL.revokeObjectURL(live[id].url); delete live[id]; }
  for (const j of ripping) if ((live[j.id] ??= { next: 0 }).next <= Date.now()) ask(j.id, redraw);
};
