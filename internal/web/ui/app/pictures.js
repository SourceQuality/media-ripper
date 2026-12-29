// Pictures of what is on a disc: stills of its titles, the title playing
// right there, the official pictures to hold them against, and the live
// picture of a rip.
import { $, $$, esc, cap, get, jobURL, fmtDur, heading, terminal, picksOf, pad } from './lib.js';
import { readIdentity } from './identity.js';
import { corners, calm } from './lcd.js';

const uhd = (j, tid) => /2160|3840/.test((j.titles || []).find(t => t.id === +tid)?.video || '');
const time = s => fmtDur(Math.max(0, s) * 1e9);

// ---- stills ----

// Where the stills of a ripped title are taken, as shares of its length:
// stillPlaces in internal/pipeline/preview.go. Place 0 is the one still a
// disc in the drive gives.
const PLACES = [1 / 3, .04, .25, .5, .985];

// stillsHTML is a row of stills of one title; pressing one plays the title
// from there. places picks which. why says what stands in for them, if any.
export const stillsHTML = (j, tid, dur, places, why = '') => {
  if (why) return `<p class="small soft">${esc(why)}</p>`;
  const len = (dur || 0) / 1e9;
  return `<div class="stills n${places.length}">${places.map(p => { const at = Math.floor(len * PLACES[p]); return `<button type="button" data-play-at="${at}" aria-label="Play title ${tid} from ${time(at)}"><img loading="lazy" alt="" src="${jobURL(j.id, `/titles/${tid}/thumb${p ? `?place=${p}` : ''}`)}"><span>${time(at)}</span></button>`; }).join('')}</div>`;
};
export const officialHTML = '<figure class="official" data-official hidden><div class="frame"></div><figcaption></figcaption></figure>';

// wireOfficial keeps the official pictures in step with what the form says
// each title is. episodeOf returns a row's season and episode, or null when
// it is no episode. named is told each episode's name as it becomes known.
export const wireOfficial = (form, j, episodeOf, named = () => {}) => {
  // What was said about each season, kept while the form is open.
  const guides = new Map(), note = $('[data-guide-note]', form);
  const guideFor = query => {
    if (!guides.has(query)) guides.set(query, get('/api/episodes?' + query).catch(e => {
      setTimeout(() => guides.delete(query), 20000); // then it may be asked again
      return { episodes: [], error: `${e.status === 404 ? cap(e.message) : `Episode pictures unavailable: ${e.message}`}` };
    }));
    return guides.get(query);
  };
  // The name a title came with belongs to the episode it came as.
  const episodeKey = (li, id) => JSON.stringify([id.tvdb_id, id.tmdb_id, episodeOf(li, id)]);
  const names = $$('[data-ep-name]', form).map(el => ({ el, li: el.closest('[data-title]'), text: el.textContent }));
  for (const n of names) n.key = episodeKey(n.li, readIdentity(form));
  const show = (li, at, g, query) => {
    const name = $('[data-ep-name]', li), e = g.episodes.find(x => x.number === at.episode);
    if (name && e?.title) name.textContent = e.title;
    named();
    if (g.error) { note.textContent = g.error; note.hidden = false; }
    // The row has one, and the player beside its picture another.
    for (const box of $$('[data-official]', li)) {
      box.hidden = !!g.error;
      if (g.error) continue;
      const src = e?.picture ? `/api/episodes/picture?${query}&episode=${at.episode}` : '';
      if (!src || src !== $('img', box)?.getAttribute('src')) $('.frame', box).innerHTML = src ? `<img alt="Episode ${at.episode} still from ${esc(g.source)}" src="${esc(src)}">` : e ? 'No picture' : 'Not found';
      $('figcaption', box).innerHTML = e ? `<strong>${esc(e.title || 'No title')}</strong><br>S${pad(at.season)}E${pad(at.episode)} on ${esc(g.source)}${e.runtime ? `, ${Math.round(e.runtime / 6e10)}\u00a0min` : ''}` : `S${pad(at.season)}E${pad(at.episode)} not found on ${esc(g.source)}`;
    }
  };
  let asked = 0, timer;
  const update = () => {
    const me = ++asked, id = readIdentity(form), known = id.kind === 'tv' && (id.tvdb_id || id.tmdb_id);
    note.hidden = true;
    for (const n of names) n.el.textContent = n.key === episodeKey(n.li, id) ? n.text : n.el.dataset.epName;
    named();
    for (const li of $$('li[data-title]', form)) {
      const at = known && episodeOf(li, id);
      if (!at || !(at.season > 0) || !(at.episode > 0)) { $$('[data-official]', li).forEach(x => { x.hidden = true; }); continue; }
      const query = new URLSearchParams({ tvdb_id: id.tvdb_id, tmdb_id: id.tmdb_id, season: at.season }).toString();
      guideFor(query).then(g => { if (me === asked) show(li, at, g, query); });
    }
  };
  form.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(update, 250); });
  update();
  return update;
};

// ---- playing a title ----

// wirePlay makes every still and Play button under root play its title right
// there. Rows are [data-title] with data-dur (seconds) and a [data-player]
// to put it in. side(row) gives the HTML shown next to the picture and
// wired(row, box) connects it. One title plays at a time.
export const wirePlay = (root, j, side = () => '', wired = () => {}) => {
  const rows = () => $$('[data-title][data-dur]', root).filter(r => $('[data-play]', r));
  let open = null;
  const close = (focus = true) => {
    if (!open) return;
    const { row, video, box } = open;
    open = null;
    // Letting go of the stream frees the drive for the next one.
    video.onerror = null; video.removeAttribute('src'); video.load();
    box.remove(); mark(row, -1);
    const b = $('[data-play]', row);
    b.textContent = 'Play'; b.setAttribute('aria-expanded', 'false');
    if (focus) b.focus();
  };
  const mark = (row, at) => {
    const all = $$('[data-play-at]', row);
    const near = at < 0 ? null : all.reduce((a, b) => !a || Math.abs(b.dataset.playAt - at) < Math.abs(a.dataset.playAt - at) ? b : a, null);
    all.forEach(b => b.setAttribute('aria-pressed', String(b === near)));
  };
  const start = (row, at) => {
    if (open?.row === row) { open.go(at); return; }
    close(false);
    const tid = row.dataset.title, dur = +row.dataset.dur, list = rows(), i = list.indexOf(row);
    const jumps = [['Start', 0], ['Middle', Math.floor(dur / 2)], ['Credits', Math.floor(dur * PLACES[4])]];
    const box = document.createElement('section');
    box.className = 'glass player'; box.tabIndex = -1; box.setAttribute('aria-label', `Title ${tid}, playing`);
    box.innerHTML = `<div class="stage"><div class="thumb"><video playsinline></video><p role="status">Loading preview…</p></div>
        <label class="seek"><span data-now></span><input type="range" min="0" max="${dur}" step="1" aria-label="Position"><span class="dim">${time(dur)}</span></label>
        <div class="actions"><button type="button" class="lit" data-pp>Pause</button><button type="button" data-step="-30" aria-label="Back 30 seconds">−30 s</button><button type="button" data-step="30" aria-label="Forward 30 seconds">+30 s</button><button type="button" data-sound>Mute</button></div>
        <div class="actions" role="group" aria-label="Go to">${jumps.map(([n, s]) => `<button type="button" data-jump="${s}">${n}</button>`).join('')}</div>
        ${uhd(j, tid) ? '<p class="small dim">4K preview: about 1 frame per second, with sound</p>' : ''}</div>
      <div class="beside">${side(row)}<div class="actions">${list.length > 1 ? `<button type="button" data-go="1"${i === list.length - 1 ? ' disabled' : ''}>Next</button><button type="button" data-go="-1"${i ? '' : ' disabled'}>Previous</button>` : ''}<button type="button" data-shut>Close</button></div></div>`;
    $('[data-player]', row).append(box);
    const video = $('video', box), say = $('[role=status]', box), slide = $('input[type=range]', box), pp = $('[data-pp]', box);
    // The stream starts where it was asked to; from is that place.
    let from = 0, dragging = false;
    const at_ = () => Math.min(dur, from + (video.currentTime || 0));
    const draw = () => { if (dragging) return; const t = at_(); slide.value = t; slide.setAttribute('aria-valuetext', time(t)); $('[data-now]', box).textContent = time(t); mark(row, t); };
    const go = s => {
      from = Math.max(0, Math.min(dur - 2, Math.floor(s)));
      say.hidden = false; say.textContent = 'Loading preview…';
      video.src = jobURL(j.id, `/titles/${tid}/preview?start=${from}`);
      video.play().catch(() => {}); // it says why itself, or waits for Play
      draw();
    };
    video.onplaying = () => { say.hidden = true; };
    video.ontimeupdate = draw;
    video.onplay = video.onpause = () => { pp.textContent = video.paused ? 'Play' : 'Pause'; };
    video.onerror = async () => {
      const src = video.getAttribute('src'), stop = new AbortController();
      if (!src) return;
      let why = '';
      try {
        const r = await fetch(src, { signal: stop.signal });
        if (!r.ok) why = (await r.json()).error;
      } catch { /* it stays unknown */ }
      stop.abort();
      if (video.getAttribute('src') !== src) return;
      say.hidden = false; say.textContent = `Preview failed${why ? ': ' + why : ''}`;
      pp.textContent = 'Retry';
    };
    pp.onclick = () => video.error ? go(from) : video.paused ? video.play().catch(() => {}) : video.pause();
    slide.oninput = e => { e.stopPropagation(); dragging = true; $('[data-now]', box).textContent = time(+slide.value); };
    slide.onchange = () => { dragging = false; go(+slide.value); };
    $$('[data-step]', box).forEach(b => b.onclick = () => go(at_() + +b.dataset.step));
    $$('[data-jump]', box).forEach(b => b.onclick = () => go(+b.dataset.jump));
    $('[data-sound]', box).onclick = e => { video.muted = !video.muted; e.currentTarget.textContent = video.muted ? 'Unmute' : 'Mute'; };
    $$('[data-go]', box).forEach(b => b.onclick = () => { const to = list[i + +b.dataset.go], t = at_(); start(to, Math.min(t, +to.dataset.dur * PLACES[4])); });
    $('[data-shut]', box).onclick = () => close();
    box.onkeydown = e => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); } else if (e.key === 'Enter' && e.target.matches('input')) e.preventDefault(); };
    open = { row, video, box, go };
    const b = $('[data-play]', row);
    b.textContent = 'Close'; b.setAttribute('aria-expanded', 'true');
    wired(row, box);
    go(at);
    box.focus({ preventScroll: true }); box.scrollIntoView({ block: 'nearest' });
  };
  root.addEventListener('click', e => {
    const b = e.target.closest('[data-play],[data-play-at]'), row = b?.closest('[data-title]');
    if (!row || !root.contains(b)) return;
    if (b.dataset.playAt) start(row, +b.dataset.playAt);
    else if (open?.row === row) close();
    else start(row, 0);
  });
};

// ---- the live picture ----

// By job: the picture, the title it is of and how far in, a few from before
// it, and when to ask for the next. The server says when: it makes few, so
// the rip is not slowed, and none at all while nobody looks.
const live = {}, KEEP = 3, APART = 90;
// The drive whose picture is on, when more than one rips.
let tuned = '';
export const tune = path => { tuned = path; };

const ripping = s => s.status.drives.filter(d => d.job && d.job.stage === 'ripping' && !d.job.waiting_space && !d.last_error);
export const onScreen = s => { const all = ripping(s); return all.find(d => d.path === tuned) || all[0]; };
const caption = (j, p) => {
  const pick = picksOf(j).find(x => x.title.id === p.title), what = pick?.episode ? `, episode ${pick.episode}` : '';
  return `${heading(j)}${what}. ${time(p.at)}`;
};

// With nothing to show, the logo wanders over the television (style.css, lcd.js).
const wide = r => `<circle cx="0" cy="0" r="${r}" fill="none" stroke="currentColor" stroke-width="13" pathLength="240" stroke-dasharray="${r > 40 ? '8.2 1.8' : '17.6 2.4'}"`;
const saver = () => `<figure class="tv" data-key="saver" aria-hidden="true"><div class="bezel"><div class="thumb saver" data-keep><div class="across"><div class="down">
    <svg viewBox="0 0 128 74"><g transform="translate(64 24) scale(1 .42)">${wide(50)}/>${wide(33)} opacity=".55"/></g><text x="64" y="69" text-anchor="middle" textLength="122" lengthAdjust="spacingAndGlyphs">Media Ripper</text></svg></div></div></div></div>${calm.matches ? '' : `<figcaption>Corner hits: <span id="corners">${corners()}</span></figcaption>`}</figure>`;
// screenOf is what the television shows: the live picture of a rip, or the
// logo when none is on. null without a television.
export const screenOf = (s, nameOf) => {
  const all = ripping(s), d = onScreen(s);
  if (!s.status.pictures) return null;
  if (!d) return s.status.drives.length && !s.status.drives.some(d => d.last_error) ? { saver: saver() } : null;
  const p = live[d.job.id];
  return { job: d.job, path: d.path, url: p?.url || '', why: p?.why || 'Loading picture…', caption: `${nameOf(d.path)}, ${p?.url ? caption(d.job, p) : heading(d.job)}`, at: p?.url ? time(p.at) : '',
    choice: all.length > 1 ? `<div class="choice" role="group" aria-label="Drive">${all.map(x => `<button data-do="tune" data-drive="${esc(x.path)}" aria-pressed="${x === d}">${esc(nameOf(x.path))}</button>`).join('')}</div>` : '' };
};
export const liveImg = x => x.url ? `<img alt="Live picture from the rip" src="${esc(x.url)}">` : `<p>${esc(x.why)}</p>`;
// screenHTML is the television above the players.
export const screenHTML = (s, nameOf) => {
  const x = screenOf(s, nameOf);
  return !x ? '' : x.saver || `<figure class="tv" data-key="tv"><div class="bezel"><div class="thumb">${liveImg(x)}</div></div>
    <figcaption>${esc(x.caption)}</figcaption>
    ${x.choice}</figure>`;
};

// soFarHTML is the same on a disc's own page, with the pictures before it.
export const soFarHTML = j => {
  const p = live[j.id];
  if (!p?.url || terminal(j.stage)) return '';
  return `<section class="glass sofar" data-key="sofar" aria-label="Live pictures"><figure><div class="thumb"><img alt="Live picture from the rip" src="${esc(p.url)}"></div><figcaption class="dim">${esc(caption(j, p))}</figcaption></figure>
    ${p.past.length ? `<div class="stills n3">${p.past.map(o => `<figure><img alt="" src="${esc(o.url)}"><span>${time(o.at)}</span></figure>`).join('')}</div>` : ''}</section>`;
};

const drop = p => [p, ...(p.past || [])].forEach(x => x.url && URL.revokeObjectURL(x.url));
const ask = async (id, redraw) => {
  const p = live[id];
  p.next = Infinity;
  let wait = 10;
  try {
    const r = await fetch(jobURL(id, '/live'));
    wait = +r.headers.get('X-Next') || wait;
    if (live[id] !== p) return; // it is not ripping any more
    if (r.status === 200) {
      const old = { url: p.url, title: p.title, at: p.at }, blob = await r.blob();
      if (live[id] !== p) return;
      Object.assign(p, { url: URL.createObjectURL(blob), title: +r.headers.get('X-Title'), at: +r.headers.get('X-Position'), why: '' });
      const last = p.past.at(-1);
      let gone = old;
      if (old.url && (!last || old.title !== last.title || old.at - last.at >= APART)) { p.past.push(old); gone = p.past.length > KEEP ? p.past.shift() : null; }
      redraw();
      if (gone?.url) setTimeout(() => URL.revokeObjectURL(gone.url), 1000);
    } else if (!r.ok) {
      const url = p.url;
      p.url = ''; p.why = 'No picture available';
      redraw();
      if (url) URL.revokeObjectURL(url);
    }
  } catch { /* the page says so when the server is gone */ }
  p.next = Date.now() + wait * 1000;
};

// watchLive asks for the picture that is on the page: the television's, or
// that of the disc whose page is open.
export const watchLive = (s, page, redraw) => {
  const all = ripping(s);
  for (const id of Object.keys(live)) if (!all.some(d => d.job.id === id)) { drop(live[id]); delete live[id]; }
  if (document.hidden) return;
  const d = page.name === 'now' ? onScreen(s) : page.name === 'discs' ? all.find(d => d.job.id === page.id) : null;
  if (d && (live[d.job.id] ??= { next: 0, past: [] }).next <= Date.now()) ask(d.job.id, redraw);
};
