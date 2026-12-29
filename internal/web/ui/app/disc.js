// One disc: what it is, what came of it, and everything a person can do
// about it, from checking its titles to adding it to TheDiscDB.
import { $, $$, esc, get, post, api, jobURL, heading, outcome, verification, terminal, isMovie, isTV, picksOf, outputsOf, pickCode, pickName, importFailed, failure, held, kept, contested, chooseText, importing, fileState, canRetitle, reviewable, limit, waitingPart, doneButton, shareOf, filmName, listWords, fmtDur, fmtBytes, fmtWhen, fmtElapsed, plural, cap, pad, toast, ask, during } from './lib.js';
import { identityHTML, readIdentity, wireIdentity, runtimeOf, fits, nameOfIdentity } from './identity.js';
import { stageText, nameOf, readyAt } from './now.js';
import { clearButton } from './discs.js';
import { clock } from './display.js';
import { stillsHTML, officialHTML, wireOfficial, wirePlay, soFarHTML } from './pictures.js';
import { fold, FEW } from './folds.js';

// ---- checking a disc held before import ----

const secs = ns => Math.round((ns || 0) / 1e9);
const playButton = id => `<button type="button" data-play aria-expanded="false" aria-label="Play or close title ${id}">Play</button>`;

const KINDS = [['main', 'Main movie'], ['episode', 'Episode'], ['extra', 'Extra'], ['trailer', 'Trailer'], ['skip', 'Skip']];
const NAME_HINT = { main: 'Edition (optional)', episode: 'Episode title (optional)', extra: 'Name', trailer: 'Name', skip: '' };
const CATEGORIES = [['featurette', 'Featurette'], ['behind-the-scenes', 'Behind the scenes'], ['deleted-scene', 'Deleted scene'], ['interview', 'Interview'], ['scene', 'Scene'], ['short', 'Short'], ['other', 'Other']];
const options = (list, cur) => list.map(([v, n]) => `<option value="${v}"${v === cur ? ' selected' : ''}>${esc(n)}</option>`).join('');

const FEATURE = 40 * 60; // seconds: a shorter title is no movie

// The finished discs whose titles are being gone through again.
const reviewing = new Set();
const REINSERT = /^reinsert the disc/;
const joined = j => j.part?.state === 'joined'; // its files are of several discs
const folderKey = s => s.toLowerCase().replace(/s$/, '').replace(/\W+/g, '-');
const kindsFor = tv => KINDS.filter(([k]) => k !== 'skip' && k !== (tv ? 'main' : 'episode'));

const reviewForm = (j, pictures, missing, open) => {
  const tv = !isMovie(j) && (isTV(j) || picksOf(j).some(p => p.episode)), outs = outputsOf(j), picks = picksOf(j), whole = joined(j);
  const film = j.identity?.runtime || 0, main = picks.filter(p => !p.extra);
  const short = !tv && !j.part && film > 0 && main.length === 1 && main[0].title.duration < film * .8;
  const numbered = !tv && !j.part && !short && /(^|[ _.-])(disc|disk|dvd|bd|d)[ _.-]*0*[1-9]\d?($|[ _.-])/i.test(j.label || '');
  const size = picks.reduce((n, p) => n + (outs[p.title.id]?.size || p.title.size_bytes || 0), 0);
  const row = (t, p) => {
    const id = t.id, o = outs[id], gone = missing.includes(id), file = !!o && !gone, dur = o?.duration || t.duration, source = t.source_file || t.source || '';
    const said = p ? null : (j.labels || []).find(l => l.title_id === id && kindsFor(tv).some(([k]) => k === l.kind)); // a title labeled but not ripped
    const kind = said ? said.kind : !p ? (tv ? 'episode' : 'extra') : p.extra === 'Trailers' ? 'trailer' : p.extra ? 'extra' : tv ? 'episode' : 'main';
    const category = CATEGORIES.find(([c]) => folderKey(p?.extra || '') === folderKey(c))?.[0] || said?.category || 'featurette';
    const about = [`Title ${id}`, fmtDur(t.duration), fmtBytes(o?.size || t.size_bytes) || t.size, !p && t.video, source].filter(Boolean).join(', ');
    return `<li data-title="${id}" data-dur="${secs(dur)}"${file || whole ? ' data-file' : ''} data-cut="${esc(p?.edition || (said?.kind === 'main' && said.name) || '')}">
        <input type="checkbox" data-r="keep"${p && (file || whole) ? ' checked' : ''} aria-label="Import title ${id}">
        <div class="name"><strong data-ep-name="${esc(source || `Title ${id}`)}">${esc(p?.episode_title || source || `Title ${id}`)}</strong><span class="small soft">${esc(about)}</span></div>
        <div class="does">${pictures && file ? playButton(id) : ''}</div>
        <div class="what">${whole ? '' : `<select data-r="kind" aria-label="Type of title ${id}">${options(kindsFor(tv), kind)}</select>`}
          <label class="check" data-for="episode">${whole ? 'Episode' : 'Number'} <input type="number" min="1" data-r="ep" value="${p?.episode || said?.episode || ''}" aria-label="Episode number of title ${id}"></label>
          <select data-r="category" data-for="extra" aria-label="Category of title ${id}">${options(CATEGORIES, category)}</select>
          <input data-r="name" data-for="extra trailer" type="text" value="${esc(p?.extra_name || (said && said.kind !== 'main' && said.name) || '')}" placeholder="Name" aria-label="Name of title ${id}"></div>
        <span class="length" aria-hidden="true"><i></i><b hidden></b></span>
        <div class="pics">${officialHTML}${!p ? '' : !file ? '<p class="small care">File not found</p>' : pictures ? stillsHTML(j, id, dur, [1, 2, 3, 4]) : ''}</div><div data-player></div></li>`;
  };
  const rest = whole ? [] : (j.titles || []).filter(t => !picks.some(p => p.title.id === t.id));
  const feature = Math.max(0, ...picks.filter(p => outs[p.title.id] && !missing.includes(p.title.id)).map(p => p.title.duration));
  return `<form class="check-form" data-keep data-key="review-${esc(j.id)}" data-form="review">
    <div class="main"><section class="panel" aria-label="Title">
      ${short ? `<p class="note-box">Title is ${esc(fmtDur(main[0].title.duration))}, movie is ${esc(fmtDur(film))}. If it spans multiple discs, select “Movie spans multiple discs”.</p>` : ''}
      ${numbered ? `<p class="note-box">The label (${esc(j.label)}) has a disc number. If the movie continues on another disc, select “Movie spans multiple discs”.</p>` : ''}
      ${identityHTML(j, 'rev')}</section>
    <section><h2>Titles to import</h2>
      ${pictures ? '<p class="small soft">Click a still to play from that point.</p>' : '<p class="note-box">Previews need ffmpeg, which is not installed.</p>'}
      <p class="small soft">${size ? `${esc(fmtBytes(size))}. ` : ''}<span data-expect></span></p>
      <p class="small care" data-guide-note role="status" hidden></p>
      <ul class="title-list review">${picks.map(p => row(p.title, p)).join('')}</ul>
      ${rest.length ? `<details class="panel" data-rest${rest.some(t => secs(t.duration) >= FEATURE && t.duration > feature) ? ' open' : ''}><summary>Not ripped<span class="soft">${plural(rest.length, 'title')}</span></summary>
        <p class="small soft">Select a title to rip it. The disc is needed again.</p>
        <ul class="title-list review">${[...rest].sort((a, b) => b.duration - a.duration).map(t => row(t)).join('')}</ul></details>` : ''}</section></div>
    <aside class="glass result-box" aria-label="Import summary"><h2 data-head></h2><ul data-files></ul><p data-note role="status"></p><p class="dim" data-left></p>
      <div class="actions"><button class="you" data-r="approve"></button>${open ? '<button type="button" data-r="discard">Discard</button>' : '<button type="button" data-r="cancel">Cancel</button>'}</div></aside>
  </form>`;
};

const wireReview = (form, j, refresh) => {
  const rows = $$('li[data-title]', form), f = (li, n) => $(`[data-r="${n}"]`, li), go = f(form, 'approve'), whole = joined(j);
  const isKept = li => f(li, 'keep').checked, hasFile = li => 'file' in li.dataset, isTVNow = () => readIdentity(form).kind === 'tv';
  const kindOf = li => f(li, 'kind')?.value || (isTVNow() ? 'episode' : 'main');
  const episode = li => kindOf(li) === 'episode' ? parseInt(f(li, 'ep').value, 10) || 0 : 0;
  const length = li => fmtDur(li.dataset.dur * 1e9);
  const first = document.createElement('label');
  first.className = 'f'; first.innerHTML = `<span>First episode</span><input type="number" min="1" data-first>`;
  $('[data-i="more-tv"]', form).append(first);
  const firstInput = $('input', first), numbers = rows.map(li => +f(li, 'ep').value).filter(Boolean);
  firstInput.value = numbers.length ? Math.min(...numbers) : 1;
  const inOrder = () => [...rows].filter(li => isKept(li) && kindOf(li) === 'episode').sort((a, b) => a.dataset.title - b.dataset.title);
  const number = () => { let n = +firstInput.value || 1; for (const li of numbers.length ? rows.filter(li => inOrder().includes(li)) : inOrder()) f(li, 'ep').value = n++; };
  // What a title can be depends on what the disc is.
  let wasTV = isTVNow();
  const follow = () => {
    const tv = isTVNow();
    if (tv === wasTV) return;
    wasTV = tv;
    for (const li of rows) {
      const s = f(li, 'kind');
      if (s) s.innerHTML = options(kindsFor(tv), s.value === 'main' ? 'episode' : s.value === 'episode' ? (isKept(li) ? 'main' : 'extra') : s.value);
    }
  };

  const show = () => {
    follow();
    const cut = $('[data-i="edition"]', form); // of the only movie
    cut.disabled = rows.filter(li => isKept(li) && kindOf(li) === 'main').length > 1; cut.closest('label').hidden = cut.disabled;
    const id = readIdentity(form), tv = id.kind === 'tv', run = runtimeOf(form), name = nameOfIdentity(id);
    const longest = Math.max(run, ...rows.map(li => +li.dataset.dur), 1), kept = rows.filter(isKept), left = rows.filter(li => hasFile(li) && !isKept(li)).length, need = kept.filter(li => !hasFile(li));
    for (const li of rows) {
      li.classList.toggle('left', !isKept(li));
      $('.length i', li).style.width = `${(li.dataset.dur / longest * 100).toFixed(1)}%`;
      const mark = $('.length b', li); mark.hidden = !run; mark.style.left = `calc(${(run / longest * 100).toFixed(1)}% - 2px)`;
      f(li, 'ep').disabled = !isKept(li);
      $$('[data-for]', li).forEach(x => { x.hidden = !x.dataset.for.split(' ').includes(kindOf(li)); });
    }
    $('[data-expect]', form).textContent = run ? `Marker: ${tv ? 'episode' : 'movie'} runtime, ${run >= 3600 ? fmtDur(run * 1e9).replace(/:\d\d$/, '') : `${Math.round(run / 60)} min`}` : '';
    const eps = kept.filter(li => kindOf(li) === 'episode').map(episode), mains = kept.filter(li => kindOf(li) === 'main').length, twice = eps.find((n, i) => n && eps.indexOf(n) !== i), split = id.parts > 0;
    const wrong = !id.title ? 'Select a title.' : !kept.length ? 'Select at least one title to import.' : tv && !id.season ? 'Enter a season.' : eps.some(n => !n) ? 'Enter an episode number for each selected episode.' : twice ? `Episode ${twice} is used twice.` : split && id.part > id.parts ? 'Disc number is higher than the disc count.' : '';
    $('[data-head]', form).textContent = name || 'No title selected';
    $('[data-files]', form).innerHTML = kept.map(li => {
      const k = kindOf(li), n = $('[data-ep-name]', li), known = n.textContent !== n.dataset.epName, own = f(li, 'name').value.trim() || `Title ${li.dataset.title}`;
      const what = k === 'episode' ? `S${pad(id.season)}E${pad(episode(li))}${known ? ' ' + n.textContent : ''}` : k !== 'main' ? own : mains > 1 ? `Title ${li.dataset.title}, ${length(li)}` : name;
      return `<li><span>${esc(what)}</span>${/extra|trailer/.test(k) ? `<span class="dim">${esc(k === 'extra' ? f(li, 'category').selectedOptions[0].text : 'Trailer')}</span>` : ''}</li>`;
    }).join('');
    const waits = Array.from({ length: id.parts }, (_, i) => i + 1).filter(n => n !== id.part);
    $('[data-note]', form).textContent = wrong || (need.length ? `Not ripped: title ${listWords(need.map(li => li.dataset.title))}. Reinsert the disc after saving.` : split ? `Waiting for disc ${listWords(waits)}` : eps.length ? `Next disc starts at episode ${Math.max(...eps) + 1}` : '');
    $('[data-left]', form).textContent = left ? `${plural(left, 'title')} not selected. Files stay in staging.` : '';
    if (!('busy' in go.dataset)) { go.textContent = need.length ? 'Save and rip again' : split ? `Save as disc ${id.part} of ${id.parts}` : eps.length && eps.length === kept.length ? `Import ${plural(eps.length, 'episode')}` : mains === 1 && kept.length === 1 ? 'Import movie' : `Import ${plural(kept.length, 'title')}`; go.disabled = !!wrong; }
  };
  wireIdentity(form, rows.map(li => +li.dataset.dur), x => {
    follow();
    // The titles that are as long as what was picked are what it is about:
    // those with a file, else the one that comes closest.
    const all = rows.filter(li => fits(x.kind, x.runtime, +li.dataset.dur)), off = li => Math.abs(li.dataset.dur - x.runtime);
    let fit = all.filter(hasFile);
    if (!fit.length && x.kind === 'movie') fit = all.sort((a, b) => off(a) - off(b)).slice(0, 1);
    if (fit.length) for (const li of rows) {
      f(li, 'keep').checked = fit.includes(li);
      const s = f(li, 'kind');
      if (s) s.value = fit.includes(li) ? (x.kind === 'tv' ? 'episode' : 'main') : x.kind === 'movie' && s.value === 'main' ? 'extra' : s.value;
    }
    const rest = $('[data-rest]', form);
    if (rest && fit.some(li => rest.contains(li))) rest.open = true;
    if (x.kind === 'tv' && rows.some(li => isKept(li) && kindOf(li) === 'episode' && !episode(li))) number();
  });
  firstInput.oninput = number;
  wireOfficial(form, j, (li, id) => kindOf(li) === 'episode' ? { season: id.season, episode: episode(li) } : null, show);
  form.addEventListener('input', show);
  form.addEventListener('change', show);
  show();
  // Beside the picture: what the title goes in as, and the same two fields.
  wirePlay(form, j, li => `<p><span class="dim">Title ${li.dataset.title}</span><br><strong data-as></strong></p>${officialHTML}<label class="check" data-ep-of>Episode number <input type="number" min="1" data-ep2></label><label class="check"><input type="checkbox" data-keep2> Import this title</label>`, (li, box) => {
    const ep = $('[data-ep2]', box), keep = $('[data-keep2]', box);
    const same = () => { keep.checked = isKept(li); $('[data-ep-of]', box).hidden = kindOf(li) !== 'episode'; if (document.activeElement !== ep) ep.value = f(li, 'ep').value; $('[data-as]', box).textContent = !isKept(li) ? 'Not imported' : kindOf(li) === 'episode' ? $('[data-ep-name]', li).textContent : f(li, 'kind')?.selectedOptions[0].text || 'Main movie'; };
    ep.oninput = () => { f(li, 'ep').value = ep.value; };
    keep.onchange = () => { f(li, 'keep').checked = keep.checked; };
    new MutationObserver(same).observe($('[data-ep-name]', li), { childList: true, characterData: true, subtree: true });
    form.addEventListener('input', same); form.addEventListener('change', same);
    same(); form.dispatchEvent(new Event('input'));
  });
  form.onsubmit = async e => {
    e.preventDefault();
    if (go.disabled) return;
    const id = readIdentity(form), tv = id.kind === 'tv', body = { ...id }, cut = $('[data-i="edition"]', form);
    if (whole) body.episodes = Object.fromEntries(rows.filter(isKept).map(li => [li.dataset.title, tv ? episode(li) : 0]));
    else body.labels = rows.map(li => {
      const kind = kindOf(li), extra = /extra|trailer/.test(kind);
      return { title_id: +li.dataset.title, kind, rip: isKept(li), name: extra ? f(li, 'name').value.trim() : kind !== 'main' ? '' : isKept(li) && !cut.disabled ? cut.value.trim() : li.dataset.cut, category: kind === 'extra' ? f(li, 'category').value : '', season: kind === 'episode' ? id.season : 0, episode: episode(li) };
    });
    body.rerip = rows.some(li => isKept(li) && !hasFile(li)); // what the button said
    if (!whole && !tv && !rows.some(li => isKept(li) && kindOf(li) === 'main') && !await ask('No main movie selected', 'Only extras will be imported.', 'Import')) return;
    during(go, go.textContent === 'Save and rip again' ? 'Saving…' : 'Importing…', async () => {
      const r = await post(`/api/reviews/${encodeURIComponent(j.id)}/approve`, body);
      const warn = r.warnings || [], again = warn.find(w => REINSERT.test(w));
      const main = (r.outputs || []).filter(o => !o.extra);
      if (again) toast(cap(again));
      else if (r.running) toast(terminal(r.stage) ? importing(r) : stageText(r));
      else if (main.length && main.every(held)) toast(cap(main[0].import), true);
      else toast(warn.length ? 'Imported with warnings: ' + warn.join('; ') : waitingPart(r) ? `Saved as disc ${r.part.number} of ${r.part.total}. Insert the next disc.` : 'Imported', warn.length > 0);
      reviewing.delete(j.id);
      refresh();
    });
  };
  const discard = f(form, 'discard'), cancel = f(form, 'cancel');
  if (cancel) cancel.onclick = () => { reviewing.delete(j.id); refresh(); };
  if (discard) discard.onclick = async () => {
    if (!await ask('Discard this disc?', 'Not imported. Files stay in the staging folder. The disc can be ripped again.', 'Discard', true)) return;
    during(discard, 'Discarding…', async () => { await post(`/api/reviews/${encodeURIComponent(j.id)}/discard`); toast('Discarded'); refresh(); });
  };
};

// ---- labelling a disc that waits in the drive ----

const labelForm = (j, previews) => {
  const titles = Object.fromEntries((j.titles || []).map(t => [t.id, t])), known = isTV(j) || isMovie(j);
  return `<form class="check-form" data-keep data-key="label-${esc(j.id)}" data-form="label">
    <div class="main"><details class="panel" data-ident-box${known ? '' : ' open'}><summary>${known ? 'Change title' : 'Title'}</summary>${identityHTML(j, 'lab')}</details>
    <section><h2>Titles to rip</h2>
      ${previews ? '<p class="small soft">Click a still to play. Extras and trailers are saved in Plex and Jellyfin folders.</p>' : '<p class="small soft">Previews need ffmpeg with libbluray.</p>'}
      <p class="small care" data-guide-note role="status" hidden></p>
      <ul class="title-list label">${(j.labels || []).map(l => {
        const id = l.title_id, t = titles[id] || {}, playable = previews && /\.mpls$/i.test(t.source || '');
        return `<li data-title="${id}" data-dur="${secs(l.duration)}" data-size="${t.size_bytes || 0}"${l.guess && l.guess !== 'previous label' ? ' data-guess' : ''}>
        <label class="check"><input data-f="rip" type="checkbox"${l.rip ? ' checked' : ''}${l.kind === 'skip' ? ' disabled' : ''}> Rip</label>
        <div class="name"><strong>Title ${id}, ${esc(fmtDur(l.duration))}</strong><span class="small soft">${esc([t.size, t.video, t.source].filter(Boolean).join(', '))}</span>${l.guess ? `<span class="small soft" data-why>${esc(cap(l.guess))}</span>` : ''}</div>
        <div class="does">${playable ? playButton(id) : ''}</div>
        <div class="what"><select data-f="kind" aria-label="What title ${id} is">${options(KINDS, l.kind)}</select>
          <span data-ep class="actions"${l.kind === 'episode' ? '' : ' hidden'}>Season <input data-f="season" type="number" min="1" value="${l.season || j.identity?.season || 1}" aria-label="Season"> episode <input data-f="episode" type="number" min="1" value="${l.episode || ''}" aria-label="Episode"></span>
          <select data-f="category" aria-label="Kind of extra"${l.kind === 'extra' ? '' : ' hidden'}>${options(CATEGORIES, l.category || 'featurette')}</select>
          <input data-f="name" type="text" value="${esc(l.name || '')}" placeholder="${esc(NAME_HINT[l.kind] || '')}" aria-label="Name"${l.kind === 'skip' ? ' hidden' : ''}></div>
        <div class="pics">${stillsHTML(j, id, l.duration, [0], playable ? '' : previews ? 'No preview available' : ' ')}${officialHTML}</div><div data-player></div></li>`;
      }).join('')}</ul></section></div>
    <aside class="glass result-box" aria-label="Rip summary"><h2 data-head></h2><ul data-files></ul><p class="small care" data-twice role="status"></p>
      <div class="actions column"><button class="you" data-decide="rip">Rip selected</button><button type="button" data-decide="contribute">TheDiscDB only</button><button type="button" data-decide="eject">Eject without ripping</button></div></aside>
  </form>`;
};

const longest = rows => rows.filter(li => +li.dataset.dur >= FEATURE).sort((a, b) => b.dataset.dur - a.dataset.dur)[0];

const wireLabels = (form, j, refresh) => {
  const rows = $$('li[data-title]', form), f = (li, n) => $(`[data-f="${n}"]`, li);
  const hasMain = () => rows.some(li => f(li, 'kind').value === 'main' && f(li, 'rip').checked);
  const offered = new Set(rows.filter(li => 'guess' in li.dataset)); // labels nobody has changed
  const offer = (li, kind, rip, why) => { f(li, 'kind').value = kind; f(li, 'kind').onchange(); f(li, 'rip').checked = rip; $('[data-why]', li).textContent = why; };
  const box = $('[data-ident-box]', form), search = wireIdentity(form, rows.map(li => +li.dataset.dur), x => {
    // The offered labels were for a show: the movie is among those titles.
    if (x.kind !== 'movie' || hasMain()) return;
    const free = rows.filter(li => offered.has(li) && /episode|extra/.test(f(li, 'kind').value));
    const same = longest(free.filter(li => fits('movie', x.runtime, +li.dataset.dur))), movie = same || longest(free);
    if (!movie) return;
    for (const li of free) if (li !== movie && f(li, 'kind').value === 'episode') offer(li, 'extra', false, 'Not selected');
    offer(movie, 'main', true, same ? 'Length matches' : 'Longest title');
  }, box.open);
  let searched = box.open;
  box.addEventListener('toggle', () => { if (box.open && !searched) { searched = true; search(); } });
  for (const li of rows) {
    const kind = f(li, 'kind');
    li.addEventListener('change', () => offered.delete(li));
    kind.onchange = () => {
      const k = kind.value;
      f(li, 'rip').disabled = k === 'skip'; if (k === 'skip') f(li, 'rip').checked = false;
      $('[data-ep]', li).hidden = k !== 'episode'; f(li, 'category').hidden = k !== 'extra';
      f(li, 'name').hidden = k === 'skip'; f(li, 'name').placeholder = NAME_HINT[k];
    };
  }
  wireOfficial(form, j, li => f(li, 'kind').value === 'episode' ? { season: +f(li, 'season').value, episode: +f(li, 'episode').value } : null);
  wirePlay(form, j, () => officialHTML, () => form.dispatchEvent(new Event('input')));
  const show = () => {
    const on = rows.filter(li => f(li, 'rip').checked && !f(li, 'rip').disabled), size = on.reduce((n, li) => n + +li.dataset.size, 0), id = readIdentity(form);
    $('[data-head]', form).textContent = [plural(on.length, 'title'), fmtBytes(size)].filter(Boolean).join(', ');
    $('[data-files]', form).innerHTML = on.map(li => {
      const k = f(li, 'kind').value, name = f(li, 'name').value.trim();
      const what = k === 'main' ? [filmName(id), name].filter(Boolean).join(', ') : k === 'episode' ? `S${pad(f(li, 'season').value)}E${pad(f(li, 'episode').value || 0)}${name ? ' ' + name : ''}` : name || `Title ${li.dataset.title}`;
      return `<li><span>${esc(what || `Title ${li.dataset.title}`)}</span><span class="dim">${esc(k === 'extra' ? f(li, 'category').selectedOptions[0].text : k === 'main' ? 'Movie' : f(li, 'kind').selectedOptions[0].text)}</span></li>`;
    }).join('');
    const eps = on.filter(li => f(li, 'kind').value === 'episode' && +f(li, 'episode').value).map(li => +f(li, 'episode').value), twice = eps.find((c, i) => eps.indexOf(c) !== i);
    $('[data-twice]', form).textContent = twice ? `Episode ${twice} is selected twice.` : '';
    const go = $('[data-decide="rip"]', form);
    if (!('busy' in go.dataset)) go.disabled = !on.length || !!twice;
  };
  form.addEventListener('input', show); form.addEventListener('change', show); show();
  const labels = () => rows.map(li => {
    const kind = f(li, 'kind').value;
    return { title_id: +li.dataset.title, kind, name: f(li, 'name').value.trim(), category: kind === 'extra' ? f(li, 'category').value : '',
      season: kind === 'episode' ? +f(li, 'season').value : 0, episode: kind === 'episode' ? +f(li, 'episode').value : 0, rip: f(li, 'rip').checked && !f(li, 'rip').disabled };
  });
  const decide = async (action, btn) => {
    if (action === 'eject' && !await ask('Eject without ripping?', 'No titles will be ripped.', 'Eject')) return;
    const id = readIdentity(form), body = { action, labels: labels() }, movie = longest(rows);
    if (action === 'rip' && id.kind === 'movie' && movie && !hasMain()) {
      const state = f(movie, 'rip').checked ? `is labeled ${f(movie, 'kind').selectedOptions[0].text}` : 'is not selected';
      if (!await ask('No main movie selected', `Title ${movie.dataset.title}, ${fmtDur(movie.dataset.dur * 1e9)}, ${state}.`, 'Rip without main movie')) return;
    }
    if (id.title) body.identity = id;
    during(btn, 'Sending…', async () => {
      await post(jobURL(j.id, '/labels'), body);
      toast({ rip: 'Rip started', contribute: 'Reading disc for TheDiscDB', eject: 'Ejecting' }[action]);
      refresh();
    });
  };
  form.onsubmit = e => { e.preventDefault(); decide('rip', $('[data-decide="rip"]', form)); };
  $$('[data-decide]', form).forEach(b => { if (b.dataset.decide !== 'rip') b.onclick = () => decide(b.dataset.decide, b); });
};

// ---- adding a disc to TheDiscDB ----

const discdb = (j, f) => {
  const u = rest => jobURL(j.id, rest), steps = [];
  if (f?.kept) steps.push(`<div class="steps" data-key="folder"><h3>Disc folder</h3>
    <p>On thediscdb.com, go to Contribute, Add Disc, and select the folder <code>${esc(f.name)}</code> (it contains <code>BDMV</code>).</p>
    ${f.nas ? `<p>Location: <code>${esc(f.nas)}</code></p>` : ''}
    <div class="actions">${f.nas ? '<button data-do="folder-remove">Remove from library</button>' : '<button class="primary" data-do="folder-nas">Copy to library</button>'}
      <a class="btn" href="${u('/disc-folder.zip')}" download>Download zip</a></div>
    <p class="small soft">Video files are empty placeholders. The zip is about ${esc(fmtBytes(f.bytes * 0.0013) || '1 MB')} and unpacks to ${esc(fmtBytes(f.bytes))}. Delete the folder after submitting.</p></div>`);
  if (f?.log) steps.push(`<div class="steps" data-key="log"><h3>MakeMKV log</h3>
    <p>Paste the <code>makemkvcon</code> command from thediscdb.com to upload the saved log.</p>
    <div class="actions"><input id="log-url" class="grow" type="text" placeholder="https://thediscdb.com/api/contribute/…/logs" aria-label="Command or address from thediscdb.com" autocomplete="off">
      <button class="primary" data-do="log-send">Send log</button><a class="btn" href="${u('/makemkv-log?download=1')}" download>Download log</a></div>
    <p id="log-status" data-keep data-key="log-status" role="status"></p></div>`);
  if (f?.reading) steps.push('<p data-key="reading"><strong>Reading disc…</strong> Ejects when done.</p>');
  else if (f && (!f.kept || !f.log)) steps.push(f.waiting
    ? '<div class="steps" data-key="wait"><p><strong>Insert the disc.</strong> It will be read, not ripped.</p><button data-do="folder-cancel">Cancel</button></div>'
    : `<div class="steps" data-key="read"><p>${f.kept ? 'MakeMKV log' : 'Disc folder and MakeMKV log'} not saved. Read them from the disc without ripping.</p><button data-do="folder-read">Read from disc</button></div>`);
  return `<details class="panel" data-key="discdb"><summary>TheDiscDB<span class="soft">${j.hash_matched ? 'disc listed' : j.catalog ? 'titles listed' : 'not listed'}</span></summary>
    <div class="steps"><div class="actions">
      <a class="btn" href="https://thediscdb.com/contribute" target="_blank" rel="noopener">Open thediscdb.com</a>
      <a class="btn" href="${u('/manifest')}" download>Download manifest</a>
      <a class="btn" href="${u('/contribution')}" target="_blank">Title list</a></div>
    <p class="small soft">Upload the manifest on the Disc Manifest tab, then enter the title list.</p></div>
    ${steps.join('')}</details>`;
};

// TheDiscDB's log step shows a command; its address is all that is needed.
const logURL = text => (String(text).match(/https:\/\/thediscdb\.com\/api\/contribute\/[A-Za-z0-9_-]+\/discs\/[A-Za-z0-9_-]+\/logs/) || [])[0];
const sendLog = (id, btn) => {
  const out = $('#log-status'), url = logURL($('#log-url').value);
  if (!url) { out.textContent = 'Invalid command. Expected an address like https://thediscdb.com/api/contribute/…/logs'; return; }
  during(btn, 'Sending…', async () => {
    try {
      const r = await post(jobURL(id, '/makemkv-log/send'), { url });
      out.textContent = r.ok ? 'Log accepted' : `TheDiscDB returned ${r.status}${r.answer ? ': ' + r.answer : ''}`;
    } catch (e) {
      if (e.status !== 502) { out.textContent = `Upload failed: ${e.message}. Download the log and upload it manually.`; return; }
      // The ripper cannot reach the site; the browser may. It cannot see the
      // answer, because TheDiscDB does not let other sites read it.
      try {
        const log = await fetch(jobURL(id, '/makemkv-log')).then(r => { if (!r.ok) throw new Error('log not available'); return r.text(); });
        await fetch(url, { method: 'POST', mode: 'no-cors', headers: { 'Content-Type': 'text/plain' }, body: log });
        out.textContent = 'Sent from your browser. Check thediscdb.com for the result.';
      } catch (e2) {
        out.textContent = `Upload failed: ${e2.message}. Download the log and upload it manually.`;
      }
    }
  });
};

// ---- the page ----

const titlesHTML = (j, missing) => {
  const picks = Object.fromEntries(picksOf(j).map(p => [p.title.id, p])), outs = outputsOf(j);
  const skips = Object.fromEntries((j.selection?.skipped || []).map(s => [s.title_id, s]));
  // Records without a scan still know what was picked.
  const titles = (j.titles || []).length ? j.titles : picksOf(j).map(p => ({ id: p.title.id, duration: p.title.duration, chapters: p.title.chapters, size_bytes: p.title.size_bytes, source: p.title.source_file }));
  const row = t => {
    const p = picks[t.id], o = outs[t.id], skip = skips[t.id];
    const state = !p ? `<span class="soft">Not ripped${skip ? ': ' + esc(skip.reason) : ''}</span>`
      : `<strong>${esc(pickCode(p, isMovie(j)))}${p.episode || p.extra ? ' ' + esc(pickName(p, j)) : p.edition ? ', ' + esc(p.edition) : ''}</strong><br><span class="small soft">${esc(cap(p.reason))}</span>`;
    const file = !o ? '' : `<code>${esc(o.path)}</code><br>${missing.includes(t.id) ? '<span class="small care">File not found</span>' : `<span class="small ${/^Not /.test(fileState(j, o)) ? 'care' : 'good'}">${esc(fileState(j, o))}</span>`}${o.ripped_as ? `<span class="small soft">, ripped as ${esc(o.ripped_as)}</span>` : ''}`;
    return `<tr data-key="${t.id}"><td>${state}</td><td class="num">${esc(fmtDur(t.duration))}</td><td class="num">${esc(t.size || fmtBytes(t.size_bytes))}</td>
      <td class="small soft">Title ${t.id}, <code>${esc(t.source || '')}</code><br>${plural(t.chapters || 0, 'chapter')}${t.audio != null ? `, ${t.audio} audio, ${plural(t.subtitles || 0, 'subtitle')}` : ''}${t.video ? ', ' + esc(t.video) : ''}</td><td>${file}</td></tr>`;
  };
  const table = (key, name, list, open) => `<details class="panel"${fold(key, open)}><summary><h2>${name}</h2>${list.length ? `<span class="soft">${list.length}</span>` : ''}</summary>
        <div class="scroll"><table><thead><tr><th scope="col">Title</th><th scope="col">Length</th><th scope="col">Size</th><th scope="col">Source</th><th scope="col">File</th></tr></thead><tbody>${list.map(row).join('') || '<tr><td colspan="5" class="soft">Not scanned yet</td></tr>'}</tbody></table></div></details>`;
  const ripped = titles.filter(t => picks[t.id]), rest = titles.filter(t => !picks[t.id]);
  return ripped.length && rest.length ? table('disc-titles', 'Titles', ripped, true) + table('disc-rest', 'Not ripped', rest, false) : table('disc-titles', 'Titles', titles, true);
};

export const load = async id => {
  const j = await get(jobURL(id));
  const quiet = p => p.catch(() => null);
  const [folder, files, missing] = await Promise.all([quiet(get(jobURL(id, '/disc-folder'))), quiet(get(jobURL(id, '/files'))),
    j.stage === 'review' || reviewable(j) ? quiet(get(jobURL(id, '/missing'), limit(8000))) : null]);
  return { id, job: j, folder, files, missing: missing?.titles || [] };
};

// The titles whose files can still be reached, to look at and to play.
const picturesOf = (j, missing) => {
  const outs = outputsOf(j), list = picksOf(j).filter(p => outs[p.title.id] && !missing.includes(p.title.id) && outs[p.title.id].import !== 'imported' && !kept(outs[p.title.id]));
  return list.length ? `<details class="panel" data-play-root${fold('disc-preview', list.length <= FEW)}><summary><h2>Preview</h2><span class="soft">${list.length}</span></summary><ul class="title-list seen">${list.map(p => { const id = p.title.id, dur = outs[id].duration || p.title.duration; return `<li data-key="pic-${id}" data-keep data-title="${id}" data-dur="${secs(dur)}"><div class="name"><strong>${esc([pickCode(p, isMovie(j)), pickName(p, j)].filter((x, i, a) => x && a.indexOf(x) === i).join(' '))}</strong><span class="small soft">${esc(fmtDur(dur))}</span></div><div class="does">${playButton(id)}</div><div class="pics">${stillsHTML(j, id, dur, [1, 2, 3, 4])}</div><div data-player></div></li>`; }).join('')}</ul></details>` : '';
};

const logHTML = j => `<section class="glass log" data-key="log"><h2>Log</h2>${(j.log || []).length ? `<ol tabindex="0" aria-label="Log">${j.log.map((l, i) => `<li data-key="l${i}"><span class="dim">${esc(new Date(l.time).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }))}</span><span>${esc(cap(l.message))}</span></li>`).join('')}</ol>` : '<p class="dim">Log cleared on restart</p>'}</section>`;

export const render = (d, s) => {
  const j = d.job, live = !terminal(j.stage), o = live ? { mark: 'active', text: stageText(j) } : outcome(j);
  const open = s.status.reviews.includes(j.id), again = !open && reviewable(j), review = open || (again && reviewing.has(j.id)), labelling = j.stage === 'labelling', files = d.files?.files || [], name = nameOf(s, j.drive), pct = shareOf(j), at = live && readyAt(j);
  const facts = [['Disc label', j.label], ['Disc type', j.disc_type], ['Catalog', j.catalog], ['TheDiscDB match', j.hash_matched ? 'Content hash' : j.content_hash ? 'None' : ''],
    ['Content hash', j.content_hash], ['Fingerprint', j.fingerprint], ['Backup', j.backup?.path], ['Drive', [name !== j.drive && name, j.drive].filter(Boolean).join(', ')], ['Started', fmtWhen(j.started_at)], ['Duration', j.elapsed && fmtElapsed(j.elapsed)]].filter(f => f[1]);
  const state = live ? `${o.text}${j.ejected ? '' : `, ${name}`}${pct > 0 && pct < 100 ? `, ${Math.floor(pct)}%` : ''}${at ? `, done at ${clock(at).text}` : ''}` : o.text;
  // A movie that will not be joined here any more: that failed, or its set was removed.
  const set = waitingPart(j) && (s.status.film_sets.find(f => f.id === j.part.set) || { id: j.part.set, title: j.identity?.title, year: j.identity?.year, error: 'removed' });
  const actions = [
    j.retry_delivery || (j.stage === 'failed' && s.history.some(h => h.id === j.id && h.retry_delivery)) ? `<button class="you" data-do="redeliver" data-id="${esc(j.id)}">Retry copy</button>` : '',
    j.stage === 'done' && contested(j).length ? `<button class="you" data-do="library" data-id="${esc(j.id)}">${chooseText(j)}</button>` : '',
    importFailed(j) && failure(j) !== 'library' ? `<button class="you" data-do="retry-import" data-id="${esc(j.id)}">Retry import</button>` : '',
    again && !review ? `<button${j.stage === 'discarded' ? ' class="you"' : ''} data-do="review">${j.stage === 'discarded' ? 'Review' : 'Edit titles'}</button>` : '',
    canRetitle(j) && !again ? `<button data-do="title" data-id="${esc(j.id)}">Change title</button>` : '',
    j.stage === 'done' && !j.contribute && j.fingerprint ? `<button data-do="forget" data-fp="${esc(j.fingerprint)}">Allow re-rip</button>` : '',
    set && set.error && !set.joining ? doneButton(set, !!set.in_radarr) : '',
    j.part ? '<a class="btn" href="#/sets">Show all discs</a>' : '',
    review ? '' : clearButton(s.history.find(h => h.id === j.id && h.stage === j.stage) || j, s),
    live && !j.ejected ? `<button class="danger" data-do="cancel" data-id="${esc(j.id)}" data-name="${esc(heading(j))}">Cancel</button>` : ''].join('');
  const title = open || (review && j.stage === 'discarded') ? 'Review disc' : review ? 'Edit titles' : labelling ? `Label titles: ${heading(j)}` : heading(j);
  const lead = review ? `Disc label: ${j.label || 'none'}. Not imported yet.` : labelling ? `${name}. Disc label: ${j.label || 'none'}.` : state;
  return `<div class="stack disc-page" data-key="disc-${esc(j.id)}">
    <div class="dischead" data-key="head"><div class="stack-s"><a href="${open || labelling ? '#/' : '#/discs'}">${open || labelling ? 'Back to Drives' : 'Back to Shelf'}</a><h1 class="h1s">${esc(title)}</h1>
      <p class="lead ${review || labelling ? '' : { warn: 'care', failed: 'bad', done: 'good' }[o.mark] || ''}">${esc(lead)}</p>
      ${verification(j) ? `<p class="soft">${esc(verification(j))}</p>` : ''}
      ${actions ? `<div class="actions">${actions}</div>` : ''}</div>${j.stage === 'ripping' ? soFarHTML(j) : ''}</div>
    ${j.pending_title ? `<p class="note-box info">Will be imported as ${esc(j.pending_title)}</p>` : ''}
    ${j.error ? `<p class="note-box bad">${esc(cap(j.error))}</p>` : ''}
    ${(j.warnings || []).map(w => `<p class="note-box">${esc(cap(w))}</p>`).join('')}
    ${review ? reviewForm(j, s.status.pictures, d.missing || [], open) : ''}
    ${labelling ? labelForm(j, s.status.previews) : ''}
    <div class="room" data-key="about"><div class="decks">
      ${labelling ? '' : titlesHTML(j, d.missing || [])}
      ${s.status.pictures && !review && !labelling ? picturesOf(j, d.missing || []) : ''}
      ${terminal(j.stage) || j.ejected ? discdb(j, d.folder) : ''}
      <details class="panel" data-key="facts"><summary>Details</summary><dl class="facts">${facts.map(([k, v]) => `<dt>${esc(k)}</dt><dd>${k === 'Content hash' ? `<code>${esc(v)}</code> <button class="plain" data-do="copy" data-copy="${esc(v)}">Copy</button>` : esc(v)}</dd>`).join('')}</dl></details>
      ${files.length ? `<details class="panel" data-key="files"><summary>Disc files<span class="soft">${plural(files.length, 'file')}, ${esc(fmtBytes(files.reduce((n, f) => n + f.size, 0)))}</span></summary>
        <div class="scroll"><table><tbody>${files.map(f => `<tr><td><code>${esc(f.path)}</code></td><td class="num">${esc(fmtBytes(f.size) || '0 MB')}</td></tr>`).join('')}</tbody></table></div></details>` : ''}
    </div><div class="side">${logHTML(j)}</div></div>
  </div>`;
};

// wire connects the forms once they are on the page.
export const wire = (root, d, refresh) => {
  const seen = $('[data-play-root]', root);
  if (seen && !seen.wired) { seen.wired = true; wirePlay(seen, d.job); }
  const form = $('[data-form]', root);
  if (!form || form.dataset.wired) return;
  form.dataset.wired = '1';
  (form.dataset.form === 'review' ? wireReview : wireLabels)(form, d.job, refresh);
};

export const actions = {
  review: (b, d, refresh) => { reviewing.add(d.id); refresh(); },
  'log-send': (b, d) => sendLog(d.id, b),
  'folder-nas': (b, d, refresh) => during(b, 'Copying…', async () => { await post(jobURL(d.id, '/disc-folder/nas')); toast('Copied to library'); refresh(); }),
  'folder-remove': (b, d, refresh) => during(b, 'Removing…', async () => { await api('DELETE', jobURL(d.id, '/disc-folder/nas')); toast('Removed'); refresh(); }),
  'folder-read': (b, d, refresh) => during(b, '', async () => { await post(jobURL(d.id, '/disc-folder/read')); refresh(); }),
  'folder-cancel': (b, d, refresh) => during(b, '', async () => { await api('DELETE', jobURL(d.id, '/disc-folder/read')); refresh(); }),
  copy: b => navigator.clipboard?.writeText(b.dataset.copy).then(() => toast('Copied'), () => toast('Copy failed', true)) ?? toast('Copy failed', true),
};
