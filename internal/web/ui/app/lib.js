// Shared pieces: formatting, the API, keeping the page current without
// losing what is being typed, dialogs, and the disc drawing.

export const $ = (s, el = document) => el.querySelector(s);
export const $$ = (s, el = document) => [...el.querySelectorAll(s)];
export const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
export const pad = n => String(n).padStart(2, '0');
export const plural = (n, word, many = word + 's') => `${n} ${n === 1 ? word : many}`;
export const cap = s => s ? s[0].toUpperCase() + s.slice(1) : '';
export const listWords = a => a.length < 2 ? a.join('') : a.slice(0, -1).join(', ') + ' and ' + a.at(-1);

export const fmtBytes = n => !n ? '' : n >= 1e12 ? (n / 1e12).toFixed(1) + ' TB' : n >= 1e9 ? (n / 1e9).toFixed(1) + ' GB' : Math.max(1, Math.round(n / 1e6)) + ' MB';
export const fmtSpeed = n => n > 0 ? (n / 1e6).toFixed(1) + ' MB/s' : '';
export const fmtDur = ns => {
  const t = Math.round((ns || 0) / 1e9), h = Math.floor(t / 3600), m = Math.floor(t % 3600 / 60), s = t % 60;
  return h ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
};
export const fmtLeft = s => {
  if (!s || s <= 0) return '';
  const h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60);
  return h ? `${h} h ${m} min left` : m ? `${m} min left` : `${s} s left`;
};
// Go prints "1h2m3s"; people read "1 h 2 min".
export const fmtElapsed = s => {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:([\d.]+)s)?$/.exec(s || '');
  if (!m) return s || '';
  const [h, min, sec] = [+m[1] || 0, +m[2] || 0, Math.round(+m[3] || 0)];
  return h ? `${h} h ${min} min` : min ? `${min} min` : `${sec} s`;
};
export const fmtWhen = t => {
  if (!t || t.startsWith('0001')) return '';
  const d = new Date(t), time = d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  const day = x => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const ago = Math.round((day(new Date()) - day(d)) / 864e5);
  if (ago === 0) return `Today, ${time}`;
  if (ago === 1) return `Yesterday, ${time}`;
  return d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' });
};

// ---- the server ----

export const api = async (method, url, body, signal) => {
  let r;
  try {
    r = await fetch(url, { method, signal, cache: 'no-store', headers: body === undefined ? {} : { 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw Object.assign(new Error('Cannot reach Media Ripper.'), { offline: true });
  }
  if (r.status === 401) {
    location.href = '/login.html?next=' + encodeURIComponent('/' + location.hash);
    return new Promise(() => {}); // the page is going away
  }
  let j = null;
  try { j = await r.json(); } catch { /* not JSON */ }
  if (!r.ok) throw Object.assign(new Error((j && j.error) || `Error ${r.status} ${r.statusText}`), { status: r.status });
  return j;
};
// limit gives up on a request after ms; older browsers wait.
export const limit = ms => AbortSignal.timeout?.(ms);
export const get = (url, signal) => api('GET', url, undefined, signal);
export const post = (url, body) => api('POST', url, body);
// untilDone starts something that may take minutes and waits for how it ends.
export const untilDone = async (method, url, body) => {
  let r = await api(method, url, body);
  while (r.running) r = await get(url);
  return r;
};
export const jobURL = (id, rest = '') => `/api/jobs/${encodeURIComponent(id)}${rest}`;

// ---- keeping the page current ----

// morph changes only what differs between the page and the new HTML, so
// buttons keep their focus, half-typed text stays and nothing flickers.
// Elements with data-key are matched by it; data-keep ones are left alone
// once they are there; data-busy ones are waiting for an answer. A list that
// folds stays as it is: open says only how a new one starts.
export const morph = (el, html) => {
  const t = document.createElement('template');
  t.innerHTML = html;
  sync(el, t.content);
};
const keyOf = n => n.nodeType === 1 ? n.getAttribute('data-key') : null;
const same = (a, b) => a.nodeType === b.nodeType && a.nodeName === b.nodeName && keyOf(a) === keyOf(b);
const sync = (a, b) => {
  const want = [...b.childNodes];
  want.forEach((n, i) => {
    let cur = a.childNodes[i];
    const key = keyOf(n);
    if (key && !(cur && same(cur, n))) {
      const found = [...a.children].find(c => same(c, n));
      if (found) { a.insertBefore(found, cur || null); cur = found; }
    }
    if (!cur) { a.appendChild(n); return; }
    if (!same(cur, n)) {
      // A keyed element may still be wanted further on: do not overwrite it.
      if (keyOf(cur) && want.slice(i + 1).some(w => same(cur, w))) a.insertBefore(n, cur);
      else cur.replaceWith(n);
      return;
    }
    if (cur.nodeType !== 1) { if (cur.nodeValue !== n.nodeValue) cur.nodeValue = n.nodeValue; return; }
    const picked = n.nodeName === 'SELECT' ? n.value : undefined;
    if (cur.hasAttribute('data-keep') || cur.hasAttribute('data-busy')) return;
    for (const at of [...cur.attributes]) if (!n.hasAttribute(at.name) && at.name !== 'open') cur.removeAttribute(at.name);
    for (const at of n.attributes) if (cur.getAttribute(at.name) !== at.value && at.name !== 'open') cur.setAttribute(at.name, at.value);
    sync(cur, n);
    // The choice a person made in a list outlives the attribute; follow the server unless they are in it.
    if (cur.nodeName === 'SELECT' && cur !== document.activeElement && picked !== undefined) cur.value = picked;
  });
  while (a.childNodes.length > want.length) a.lastChild.remove();
};

// ---- telling and asking ----

export const toast = (text, bad = false) => {
  const el = document.createElement('div');
  el.className = 'toast' + (bad ? ' bad' : '');
  el.setAttribute('role', bad ? 'alert' : 'status');
  el.textContent = text;
  $('#toasts').append(el);
  setTimeout(() => el.remove(), bad ? 12000 : 5000);
  el.onclick = () => el.remove();
};

export const dialog = (html, cls = '') => {
  const d = document.createElement('dialog');
  d.className = cls;
  d.innerHTML = html;
  document.body.append(d);
  d.addEventListener('close', () => d.remove());
  d.addEventListener('click', e => { if (e.target === d || e.target.closest('[data-close]')) d.close(); });
  d.showModal();
  return d;
};

export const ask = (title, text, yes, danger = false, no = 'Cancel') => new Promise(done => {
  const d = dialog(`<h2>${esc(title)}</h2><p>${esc(text)}</p>
    <div class="actions end"><button data-close>${esc(no)}</button><button class="${danger ? 'danger' : 'primary'}" data-yes>${esc(yes)}</button></div>`, 'ask');
  let ok = false;
  $('[data-yes]', d).onclick = () => { ok = true; d.close(); };
  d.addEventListener('close', () => done(ok));
});

// during runs fn with the button marked as working and reports a failure.
export const during = async (btn, label, fn) => {
  const was = btn && btn.innerHTML;
  if (btn) { btn.dataset.busy = ''; btn.disabled = true; if (label) btn.textContent = label; }
  try {
    return await fn();
  } catch (e) {
    toast(e.message, true);
  } finally {
    if (btn) { delete btn.dataset.busy; btn.disabled = false; if (label) btn.innerHTML = was; }
  }
};

// ---- updates ----

export const canInstall = u => !!u?.can_install && (u.state === 'available' || (u.state === 'waiting' && !u.busy));
export const updateState = u => u.state === 'downloading' ? 'Downloading…' : u.state === 'restarting' ? 'Restarting…'
  : u.state === 'waiting' ? (u.busy ? `Waiting: ${u.busy}` : 'Installing soon') : u.error ? `Update failed: ${u.error}` : '';

// ---- jobs ----

export const terminal = s => ['done', 'failed', 'skipped', 'cancelled', 'review', 'discarded'].includes(s);
export const isTV = j => j.identity?.kind === 'tv' && !!j.identity.title;
export const isMovie = j => j.identity?.kind === 'movie' && !!j.identity.title;
export const waitingPart = j => j.part?.state === 'waiting';
// Radarr's file of a movie whose discs could not be joined here.
export const inRadarr = f => f.in_radarr ? [f.in_radarr.quality, fmtBytes(f.in_radarr.size)].filter(Boolean).join(', ') : '';
export const doneButton = (f, main) => `<button${main ? ' class="you"' : ''} data-do="film-done" data-id="${esc(f.id)}" data-name="${esc(filmName(f))}" data-has="${esc(inRadarr(f))}">Mark as done</button>`;
const withYear = (t, y) => y ? `${t} (${y})` : t;
export const filmName = f => withYear(f.title, f.year);
// The first disc a film still needs that is not being ripped or copied.
export const nextDisc = f => f.missing.find(n => !(f.coming || []).includes(n));

// The cut of a movie with one title, e.g. Final Cut, or of one of its files.
export const editionOf = (j, o) => {
  if (!isMovie(j)) return '';
  const main = (j.selection?.picks || []).filter(p => !p.extra);
  return (main.length === 1 ? main[0] : o && main.find(p => p.title.id === o.title_id))?.edition || '';
};
export const heading = j => {
  const id = j.identity || {};
  if (isTV(j)) return `${id.title}, season ${id.season || 1}${id.disc ? `, disc ${id.disc}` : ''}`;
  if (isMovie(j)) return withYear(id.title, id.year) + (editionOf(j) ? `, ${editionOf(j)}` : '') + (j.part ? `, disc ${j.part.number}` : '');
  return j.label || 'Unidentified disc';
};
export const verified = j => !!(j.hash_matched || (j.catalog_matched > 0 && j.catalog_matched === j.catalog_compared) || j.identity?.source === 'manual');
// The server's sentence starts with an emoji; the page has its own marks.
export const verification = j => (j.verification || '').replace(/^[^\p{L}\p{N}]+/u, '');
// outputsOf gives each title's file, by title. A film put together from
// several discs also lists files of the other discs, whose titles have
// numbers of their own: extras, and parts that are not joined.
export const outputsOf = j => {
  const extras = new Set(picksOf(j).filter(p => p.extra).map(p => p.title.id)), out = {};
  for (const { title_id: id } of j.outputs || []) {
    const all = j.outputs.filter(o => o.title_id === id), fits = all.filter(o => !!o.extra === extras.has(id));
    out[id] = (!extras.has(id) && fits[j.part?.number - 1]) || fits[0] || all[0];
  }
  return out;
};
export const picksOf = j => j.selection?.picks || [];
export const importFailed = j => j.stage === 'done' && (j.outputs || []).some(o => /^not (imported|placed)/.test(o.import || ''));
// The library has a file as good as this one: a person chooses.
export const held = o => !o.extra && !!o.library?.length && !o.replace && /^not imported/.test(o.import || '');
// Given up for the library's file, or for another version from the same disc.
export const kept = o => ['library file kept', 'other version kept'].includes(o.import);
// The two files of such a title: the new rip, and what the library has in its
// place, or had.
export const ripText = (o, j) => [j && editionOf(j, o), o.quality, fmtBytes(o.size)].filter(Boolean).join(', ');
export const libraryText = (o, now = true) => o.library.map(f => [f.edition, f.quality, fmtBytes(f.on_disk || f.size), f.cut_off ? 'incomplete' : now && f.unread && 'not checked'].filter(Boolean).join(', ')).join(' and ') + (o.library_lacks?.length ? `, no ${listWords(o.library_lacks)}` : '');
// The titles that wait for a choice, or whose replacement failed.
export const contested = j => (j.outputs || []).filter(o => !o.extra && o.library?.length && /^not imported/.test(o.import || ''));
// The library's file can stay in place of the rip: it was checked and is whole.
export const keepable = o => !o.library_lacks?.length && !o.library.some(f => f.cut_off || f.unread);
export const chooseText = j => { const outs = contested(j); return `${outs.some(keepable) ? 'Choose' : 'Replace'} file${outs.length > 1 ? 's' : ''}`; };
// All that the library has of these titles is a part of the file, as an
// interrupted import leaves it.
export const allCutOff = outs => outs.length > 0 && outs.every(o => o.library.some(f => f.cut_off));
export const incomplete = j => allCutOff((j.outputs || []).filter(held));
export const libraryState = j => `${incomplete(j) ? 'Incomplete' : 'Already'} in library`;
// An import that takes long goes on after the server has answered.
export const importing = j => `Importing to ${isTV(j) ? 'Sonarr' : 'Radarr'}`;
// What became of a title's file. While it is imported again, the last
// attempt's outcome no longer counts.
export const fileState = (j, o) => cap(o.import === 'imported' ? o.library?.length ? `imported, replaced ${libraryText(o, false)}` : o.import : j.stage === 'handoff' && !kept(o) ? 'importing' : o.import || 'copied');
export const needsYou = j => j.stage === 'review' || j.stage === 'labelling' || importFailed(j) || !!j.retry_delivery;
// What went wrong with a disc: 'rip', 'copy' (the rip is kept) or 'import',
// or 'library' when all it waits for is a choice.
export const failure = j => j.retry_delivery ? 'copy' : importFailed(j) ? (j.outputs.every(o => held(o) || !/^not /.test(o.import || '')) ? 'library' : 'import') : j.stage === 'failed' ? 'rip' : '';
// A disc with files in the library keeps its record, whatever else failed.
const partlyIn = j => {
  const outs = j.outputs || [], main = outs.filter(o => !o.extra);
  return importFailed(j) && !j.retry_delivery && (main.length ? main : outs).some(o => !/^not /.test(o.import || '') && o.import !== 'other version kept');
};
export const clearable = j => (failure(j) && !partlyIn(j)) || ['skipped', 'cancelled', 'review', 'discarded'].includes(j.stage);
// What the titles of a finished disc are can still be changed: none of them is
// in the library as the movie or an episode.
export const reviewable = j => (j.stage === 'discarded' || (j.stage === 'done' && !j.contribute && !j.dry_run && !j.part && !!j.fingerprint && (j.outputs || []).every(o => o.extra || o.import)))
  && !!j.selection && !!j.outputs?.length && !j.outputs.some(o => o.import === 'imported' || kept(o));
export const canRetitle = j => !j.contribute && (!terminal(j.stage) ? !['labelling', 'handoff'].includes(j.stage) : j.stage === 'done' && (j.outputs || []).some(o => !o.extra) && !j.outputs.some(kept));

export const pickCode = (p, movie) => p.extra ? (p.extra.replace(/s$/, ''))
  : p.episode ? `S${pad(p.season)}E${pad(p.episode)}${p.episode_end > p.episode ? '–' + pad(p.episode_end) : ''}` : movie ? 'Movie' : `Title ${p.title.id}`;
export const pickName = (p, j) => p.extra ? (p.extra_name || `Title ${p.title.id}`)
  : p.episode ? (p.episode_title || '') : isMovie(j) ? heading(j) : (p.title.source_file || '');
// A title's file by its episode, or by the disc's title.
export const fileName = (j, o) => { const p = picksOf(j).find(p => p.title.id === o.title_id && !p.extra); return p?.episode ? pickCode(p) : heading(j); };
// The disc's other files of the same episode, and whether a person has to
// choose between such versions.
export const versionsOf = (j, o) => picksOf(j).some(p => p.title.id === o.title_id && p.episode && !p.extra) ? j.outputs.filter(v => v.title_id !== o.title_id && !v.extra && fileName(j, v) === fileName(j, o)) : [];
export const hasVersions = j => contested(j).some(o => versionsOf(j, o).some(v => !kept(v)));

// How many titles these files are of: versions of an episode count as one.
export const titlesOf = (j, outs) => new Set(outs.map(o => isTV(j) && !o.extra && picksOf(j).some(p => p.title.id === o.title_id && p.episode) ? fileName(j, o) : o.path)).size;
export const libraryKept = j => titlesOf(j, (j.outputs || []).filter(o => o.import === 'library file kept'));

// What became of a disc, in a few words.
export const outcome = j => {
  const total = picksOf(j).length, all = j.outputs || [], outs = all.filter(o => !kept(o)), given = libraryKept(j), unit = isTV(j) ? 'episode' : 'title';
  if (j.contribute && j.stage === 'done') return { mark: 'done', text: 'Saved for TheDiscDB, not ripped' };
  if (waitingPart(j)) return { mark: 'part', text: `Disc ${j.part.number} of ${j.part.total} ripped` };
  if (j.part?.state === 'joined' && !all.some(o => !o.extra)) return { mark: 'done', text: j.part.marked ? 'Marked as done' : 'Joined with other discs' };
  switch (j.stage) {
    case 'done': {
      const bad = outs.filter(o => /^not /.test(o.import || '')).length;
      if (failure(j) === 'library') {
        const main = outs.filter(o => !o.extra), n = titlesOf(j, main.filter(held)), of = titlesOf(j, main);
        return { mark: 'warn', text: n < of ? `${n} of ${plural(of, unit)} ${libraryState(j).toLowerCase()}` : libraryState(j) };
      }
      if (bad) return { mark: 'warn', text: `${bad} of ${plural(outs.length, 'file')} not imported` };
      if (j.backup && !outs.length) return { mark: 'done', text: 'Disc backup saved' };
      if (given && !outs.some(o => !o.extra)) return { mark: 'done', text: given > 1 ? 'Library files kept' : 'Library file kept' };
      if (all.length < total && !(j.part)) return { mark: 'warn', text: `${all.length} of ${plural(total, unit)} copied` };
      const size = outs.reduce((n, o) => n + (o.size || 0), 0);
      return { mark: 'done', text: `${isMovie(j) && outs.length === 1 ? 'Movie' : plural(outs.length, unit)} imported${given ? `, ${plural(given, 'library file')} kept` : ''}${size ? ', ' + fmtBytes(size) : ''}` };
    }
    case 'review': return { mark: 'warn', text: 'Needs review' };
    case 'discarded': return { mark: 'skipped', text: 'Discarded' };
    case 'failed': return { mark: 'failed', text: 'Failed' + (j.error ? ': ' + j.error : '') };
    case 'cancelled': return { mark: 'skipped', text: 'Cancelled' + (outs.length ? `, ${outs.length} of ${plural(total, unit)} copied` : '') };
    case 'skipped': return { mark: 'skipped', text: cap(j.error || j.message || 'skipped') };
  }
  return { mark: 'active', text: cap(j.stage) };
};

// ---- the disc ----

// disc is a small ring for a row: lit as far as the share says, dashed when
// the disc is not there yet.
export const disc = (share, state = '') => `<span class="disc ${esc(state)}" style="--p:${Math.round(Math.min(1, Math.max(0, share || 0)) * 100)}%" aria-hidden="true"></span>`;
// How much of the disc has been read, in percent; null when it is not known.
export const shareOf = j => {
  if (j.stage === 'ripping') return j.progress >= 0 || j.overall > 0 ? j.overall : null;
  if (['postprocessing', 'delivering', 'handoff'].includes(j.stage)) return 100;
  return null;
};
