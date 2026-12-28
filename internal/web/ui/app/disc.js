// One disc: what it is, what came of it, and everything a person can do
// about it, from checking its titles to adding it to TheDiscDB.
import { $, $$, esc, get, post, api, jobURL, discFor, heading, outcome, verified, verification, terminal, isMovie, isTV, picksOf, pickCode, pickName, importFailed, canRetitle, waitingPart, fmtDur, fmtBytes, fmtWhen, fmtElapsed, plural, cap, toast, ask, during, dialog } from './lib.js';
import { identityHTML, readIdentity, wireIdentity, kindOf } from './identity.js';
import { stageText } from './now.js';

// ---- checking a disc held before import ----

const reviewForm = j => {
  const tv = !isMovie(j), outs = Object.fromEntries((j.outputs || []).map(o => [o.title_id, o]));
  const film = j.identity?.runtime || 0, main = picksOf(j).filter(p => !p.extra);
  const short = !tv && !j.part && film > 0 && main.length === 1 && main[0].title.duration < film * .8;
  const numbered = !tv && !j.part && !short && /(^|[ _.-])(disc|disk|dvd|bd|d)[ _.-]*0*[1-9]\d?($|[ _.-])/i.test(j.label || '');
  return `<form class="panel" data-keep data-key="review-${esc(j.id)}" data-form="review">
    <h2>Check the titles</h2>
    <p>Media Ripper is not sure about this disc, so nothing has been imported. Correct what is wrong, then import it. It remembers your answer for this disc.</p>
    ${short ? `<p class="note-box">This title runs ${esc(fmtDur(main[0].title.duration))}, but the movie is listed at ${esc(fmtDur(film))}. If the rest is on another disc, tick “This movie is split over several discs”.</p>` : ''}
    ${numbered ? `<p class="note-box">The label (${esc(j.label)}) says this is one of several discs. Its length fits the listed movie, but a longer cut can be split into halves that long. If the movie goes on on another disc, tick “This movie is split over several discs”.</p>` : ''}
    ${identityHTML(j, 'rev')}
    <h3>${picksOf(j).length === 1 ? 'The title it ripped' : 'The titles it ripped'}</h3>
    <ul class="keep-list">${picksOf(j).map(p => `<li data-title="${p.title.id}">
      <label class="check"><input type="checkbox" data-r="keep" checked> Title ${p.title.id}</label>
      <span class="soft">${esc(fmtDur(p.title.duration))}</span><span class="soft">${esc(fmtBytes(outs[p.title.id]?.size || p.title.size_bytes))}</span>
      <label class="check" data-tv${tv ? '' : ' hidden'}>Episode <input type="number" min="1" data-r="ep" value="${p.episode || ''}"></label>
      <span class="grow soft">${esc(p.episode_title || p.title.source_file || '')}</span></li>`).join('')}</ul>
    <p class="small soft">Unticked titles are not imported. Their files stay in the staging folder.</p>
    <div class="actions"><button class="primary" data-r="approve">Import</button><button type="button" data-r="discard">Discard</button></div>
  </form>`;
};

const wireReview = (form, j, refresh) => {
  wireIdentity(form);
  form.onsubmit = e => {
    e.preventDefault();
    const id = readIdentity(form), tv = id.kind === 'tv', episodes = {};
    for (const li of $$('[data-title]', form)) if ($('[data-r="keep"]', li).checked) episodes[li.dataset.title] = tv ? parseInt($('[data-r="ep"]', li).value, 10) || 0 : 0;
    during($('[data-r="approve"]', form), 'Importing… this can take a minute', async () => {
      const r = await post(`/api/reviews/${encodeURIComponent(j.id)}/approve`, { ...id, episodes });
      const warn = r.warnings || [];
      toast(warn.length ? 'Imported, but: ' + warn.join('; ') : waitingPart(r) ? `Kept as disc ${r.part.number} of ${r.part.total}. Put in the next disc.` : 'Imported.', warn.length > 0);
      refresh();
    });
  };
  $('[data-r="discard"]', form).onclick = async e => {
    const btn = e.currentTarget;
    if (!await ask('Discard this disc?', 'It leaves this list and is not imported. Its files stay in the staging folder.', 'Discard', true)) return;
    during(btn, 'Discarding…', async () => { await post(`/api/reviews/${encodeURIComponent(j.id)}/discard`); toast('Discarded. The files are still in the staging folder.'); refresh(); });
  };
};

// ---- labelling a disc that waits in the drive ----

const KINDS = [['main', 'Main feature'], ['episode', 'Episode'], ['extra', 'Extra'], ['trailer', 'Trailer'], ['skip', 'Nothing worth keeping']];
const NAME_HINT = { main: 'Cut, such as Extended (optional)', episode: 'Episode title (optional)', extra: 'Name, such as The Making of', trailer: 'Name, such as Theatrical trailer', skip: '' };
const CATEGORIES = [['featurette', 'Featurette'], ['behind-the-scenes', 'Behind the scenes'], ['deleted-scene', 'Deleted scene'], ['interview', 'Interview'], ['scene', 'Scene'], ['short', 'Short'], ['other', 'Other']];
const options = (list, cur) => list.map(([v, n]) => `<option value="${v}"${v === cur ? ' selected' : ''}>${esc(n)}</option>`).join('');

const labelForm = (j, previews) => {
  const titles = Object.fromEntries((j.titles || []).map(t => [t.id, t]));
  return `<form class="panel" data-keep data-key="label-${esc(j.id)}" data-form="label">
    <h2>Label the titles</h2>
    <p>The disc waits in the drive. Say what each title is and tick the ones to rip. Extras and trailers go next to the movie or show, in the folders Plex and Jellyfin read.</p>
    ${identityHTML(j, 'lab')}
    ${previews ? '' : '<p class="small soft">There are no stills or previews because ffmpeg on this machine cannot read Blu-rays (it needs libbluray).</p>'}
    <ul class="label-list">${(j.labels || []).map(l => {
      const t = titles[l.title_id] || {}, playable = previews && /\.mpls$/i.test(t.source || ''), uhd = /2160|3840/.test(t.video || '');
      return `<li data-title="${l.title_id}">
        <div class="thumb">${playable ? `<img loading="lazy" alt="Still from title ${l.title_id}" src="${jobURL(j.id, `/titles/${l.title_id}/thumb`)}">` : 'No still'}</div>
        <div><strong>Title ${l.title_id}, ${esc(fmtDur(l.duration))}</strong><p class="small soft">${esc([t.size, t.video, t.source].filter(Boolean).join(', '))}</p>
          ${l.guess ? `<p class="small soft">Guess: ${esc(l.guess)}</p>` : ''}
          ${playable ? (uhd ? '<p class="small soft">4K plays as stills only</p>' : `<button type="button" class="plain" data-play="${l.title_id}" data-dur="${Math.round((l.duration || 0) / 1e9)}">Play preview</button>`) : ''}</div>
        <div class="what"><select data-f="kind" aria-label="What title ${l.title_id} is">${options(KINDS, l.kind)}</select>
          <span data-ep class="actions"${l.kind === 'episode' ? '' : ' hidden'}>Season <input data-f="season" type="number" min="1" value="${l.season || j.identity?.season || 1}" aria-label="Season"> episode <input data-f="episode" type="number" min="1" value="${l.episode || ''}" aria-label="Episode"></span>
          <select data-f="category" aria-label="Kind of extra"${l.kind === 'extra' ? '' : ' hidden'}>${options(CATEGORIES, l.category || 'featurette')}</select>
          <input data-f="name" type="text" value="${esc(l.name || '')}" placeholder="${esc(NAME_HINT[l.kind] || '')}" aria-label="Name"${l.kind === 'skip' ? ' hidden' : ''}></div>
        <label class="check"><input data-f="rip" type="checkbox"${l.rip ? ' checked' : ''}${l.kind === 'skip' ? ' disabled' : ''}> Rip</label></li>`;
    }).join('')}</ul>
    <div class="actions"><button class="primary" data-decide="rip">Rip ticked titles</button><button type="button" data-decide="contribute">Only keep it for TheDiscDB</button><button type="button" data-decide="eject">Eject without ripping</button></div>
  </form>`;
};

const openPlayer = (j, tid, dur) => {
  const at = [0, .25, .5, .75].map(f => Math.floor(dur * f));
  const d = dialog(`<h2>Title ${esc(tid)}</h2><video controls autoplay playsinline></video>
    <div class="actions"><span class="soft">Start at</span>${at.map(s => `<button data-at="${s}">${fmtDur(s * 1e9)}</button>`).join('')}<span class="grow"></span><button data-close>Close</button></div>`, 'player');
  const video = $('video', d), play = s => { video.src = jobURL(j.id, `/titles/${tid}/preview?start=${s}`); };
  video.onerror = () => { if (video.getAttribute('src')) toast('The preview could not be played.', true); };
  $$('[data-at]', d).forEach(b => b.onclick = () => play(b.dataset.at));
  // Letting go of the stream frees the drive for the next one.
  d.addEventListener('close', () => { video.removeAttribute('src'); video.load(); });
  play(0);
};

const wireLabels = (form, j, refresh) => {
  wireIdentity(form);
  $$('[data-title]', form).forEach(li => {
    const f = n => $(`[data-f="${n}"]`, li), kind = f('kind');
    kind.onchange = () => {
      const k = kind.value;
      f('rip').disabled = k === 'skip'; if (k === 'skip') f('rip').checked = false;
      $('[data-ep]', li).hidden = k !== 'episode'; f('category').hidden = k !== 'extra';
      f('name').hidden = k === 'skip'; f('name').placeholder = NAME_HINT[k];
    };
  });
  $$('[data-play]', form).forEach(b => b.onclick = () => openPlayer(j, b.dataset.play, +b.dataset.dur));
  const labels = () => $$('[data-title]', form).map(li => {
    const f = n => $(`[data-f="${n}"]`, li), kind = f('kind').value;
    return { title_id: +li.dataset.title, kind, name: f('name').value.trim(), category: kind === 'extra' ? f('category').value : '',
      season: kind === 'episode' ? +f('season').value : 0, episode: kind === 'episode' ? +f('episode').value : 0, rip: f('rip').checked && !f('rip').disabled };
  });
  const decide = async (action, btn) => {
    if (action === 'eject' && !await ask('Eject without ripping?', 'Nothing is ripped from this disc.', 'Eject')) return;
    const id = readIdentity(form), body = { action, labels: labels() };
    if (id.title) body.identity = id;
    during(btn, 'Sending…', async () => {
      await post(jobURL(j.id, '/labels'), body);
      toast({ rip: 'Ripping the ticked titles.', contribute: 'Reading the disc for TheDiscDB.', eject: 'Ejecting the disc.' }[action]);
      refresh();
    });
  };
  form.onsubmit = e => { e.preventDefault(); decide('rip', $('[data-decide="rip"]', form)); };
  $$('[data-decide]', form).forEach(b => { if (b.dataset.decide !== 'rip') b.onclick = () => decide(b.dataset.decide, b); });
};

// ---- adding a disc to TheDiscDB ----

const discdb = (j, f) => {
  const u = rest => jobURL(j.id, rest), steps = [];
  if (f?.kept) steps.push(`<div class="steps" data-key="folder"><h3>The disc folder</h3>
    <p>On thediscdb.com, Contribute and then Add Disc asks you to select the disc’s root folder. Pick the folder named <code>${esc(f.name)}</code>, the one that holds <code>BDMV</code>.</p>
    ${f.nas ? `<p>It is in your library: <code>${esc(f.nas)}</code></p>` : ''}
    <div class="actions">${f.nas ? '<button data-do="folder-remove">Remove it from the library</button>' : '<button class="primary" data-do="folder-nas">Put the folder in the library</button>'}
      <a class="btn" href="${u('/disc-folder.zip')}" download>Download as zip</a></div>
    <p class="small soft">In the library it takes almost no space. The zip is about ${esc(fmtBytes(f.bytes * 0.0013) || '1 MB')} to download, but its video files are placeholders that unpack to ${esc(fmtBytes(f.bytes))} of zeros, so delete the folder when the disc is added.</p></div>`);
  if (f?.log) steps.push(`<div class="steps" data-key="log"><h3>The MakeMKV log</h3>
    <p>When thediscdb.com shows a command that starts with <code>makemkvcon</code>, paste it here. Media Ripper sends the log it kept and shows the answer.</p>
    <div class="actions"><input id="log-url" class="grow" type="text" placeholder="https://thediscdb.com/api/contribute/…/logs" aria-label="Command or address from thediscdb.com" autocomplete="off">
      <button class="primary" data-do="log-send">Send log</button><a class="btn" href="${u('/makemkv-log?download=1')}" download>Download log</a></div>
    <p id="log-status" data-keep data-key="log-status" role="status"></p></div>`);
  if (f?.reading) steps.push('<p data-key="reading"><strong>Reading the disc.</strong> This takes a minute or two, and the disc is ejected when it is done.</p>');
  else if (f && (!f.kept || !f.log)) steps.push(f.waiting
    ? '<div class="steps" data-key="wait"><p><strong>Put the disc in the drive now.</strong> It is read, not ripped, and ejected after a minute or two.</p><button data-do="folder-cancel">Cancel</button></div>'
    : `<div class="steps" data-key="read"><p>${f.kept ? 'The MakeMKV log was' : 'The disc’s small files and MakeMKV log were'} not kept. Media Ripper can read them from the disc without ripping it again.</p><button data-do="folder-read">Read from disc</button></div>`);
  return `<details class="panel" data-key="discdb"><summary>Add this disc to TheDiscDB<span class="soft">${j.hash_matched ? 'it is already there' : j.catalog ? 'its titles are already there' : 'so others get its titles right'}</span></summary>
    <div class="steps"><div class="actions">
      <a class="btn" href="https://thediscdb.com/contribute" target="_blank" rel="noopener">Open thediscdb.com</a>
      <a class="btn" href="${u('/manifest')}" download>Download disc manifest</a>
      <a class="btn" href="${u('/contribution')}" target="_blank">Show title list</a></div>
    <p class="small soft">Upload the manifest on its Disc Manifest tab, and enter the title list once the files are imported.</p></div>
    ${steps.join('')}</details>`;
};

// TheDiscDB's log step shows a command; its address is all that is needed.
const logURL = text => (String(text).match(/https:\/\/thediscdb\.com\/api\/contribute\/[A-Za-z0-9_-]+\/discs\/[A-Za-z0-9_-]+\/logs/) || [])[0];
const sendLog = (id, btn) => {
  const out = $('#log-status'), url = logURL($('#log-url').value);
  if (!url) { out.textContent = 'Paste the command or address that thediscdb.com shows. It holds https://thediscdb.com/api/contribute/ and ends in /logs.'; return; }
  during(btn, 'Sending…', async () => {
    try {
      const r = await post(jobURL(id, '/makemkv-log/send'), { url });
      out.textContent = r.ok ? 'TheDiscDB accepted the log. Its page should move to the next step.' : `TheDiscDB answered ${r.status}${r.answer ? ': ' + r.answer : ''}`;
    } catch (e) {
      if (e.status !== 502) { out.textContent = `Not sent: ${e.message}. Download the log and upload it on the site instead.`; return; }
      // The ripper cannot reach the site; the browser may. It cannot see the
      // answer, because TheDiscDB does not let other sites read it.
      try {
        const log = await fetch(jobURL(id, '/makemkv-log')).then(r => { if (!r.ok) throw new Error('the log is not available'); return r.text(); });
        await fetch(url, { method: 'POST', mode: 'no-cors', headers: { 'Content-Type': 'text/plain' }, body: log });
        out.textContent = 'Media Ripper could not reach thediscdb.com, so your browser sent the log. Check that the site moved to the next step.';
      } catch (e2) {
        out.textContent = `Not sent: ${e2.message}. Download the log and upload it on the site instead.`;
      }
    }
  });
};

// ---- the page ----

const titleRows = j => {
  const picks = Object.fromEntries(picksOf(j).map(p => [p.title.id, p])), outs = Object.fromEntries((j.outputs || []).map(o => [o.title_id, o]));
  const skips = Object.fromEntries((j.selection?.skipped || []).map(s => [s.title_id, s]));
  // Records without a scan still know what was picked.
  const titles = (j.titles || []).length ? j.titles : picksOf(j).map(p => ({ id: p.title.id, duration: p.title.duration, chapters: p.title.chapters, size_bytes: p.title.size_bytes, source: p.title.source_file }));
  const ripped = t => picks[t.id] ? 0 : 1;
  return [...titles].sort((a, b) => ripped(a) - ripped(b)).map(t => {
    const p = picks[t.id], o = outs[t.id], skip = skips[t.id];
    const state = !p ? `<span class="soft">Left out${skip ? ': ' + esc(skip.reason.replace(/^left out /, '')) : ''}</span>`
      : `<strong>${esc(pickCode(p, isMovie(j)))}${p.episode || p.extra ? ' ' + esc(pickName(p, j)) : ''}</strong><br><span class="small soft">${esc(cap(p.reason))}</span>`;
    const file = !o ? '' : `<code>${esc(o.path)}</code><br><span class="small ${/^not /.test(o.import || '') ? 'care' : 'good'}">${esc(cap(o.import || 'delivered'))}</span>${o.ripped_as ? `<span class="small soft">, ripped as ${esc(o.ripped_as)}</span>` : ''}`;
    return `<tr data-key="${t.id}"><td>${state}</td><td class="num">${esc(fmtDur(t.duration))}</td><td class="num">${esc(t.size || fmtBytes(t.size_bytes))}</td>
      <td class="small soft">Title ${t.id}, <code>${esc(t.source || '')}</code><br>${plural(t.chapters || 0, 'chapter')}${t.audio != null ? `, ${t.audio} audio, ${plural(t.subtitles || 0, 'subtitle')}` : ''}${t.video ? ', ' + esc(t.video) : ''}</td><td>${file}</td></tr>`;
  }).join('');
};

export const load = async id => {
  const j = await get(jobURL(id));
  const quiet = p => p.catch(() => null);
  const [folder, files] = await Promise.all([quiet(get(jobURL(id, '/disc-folder'))), quiet(get(jobURL(id, '/files')))]);
  return { id, job: j, folder, files };
};

export const render = (d, s) => {
  const j = d.job, o = terminal(j.stage) ? outcome(j) : { mark: 'active', text: stageText(j) };
  const review = s.status.reviews.includes(j.id), files = d.files?.files || [];
  const facts = [['Disc label', j.label], ['Kind of disc', j.disc_type], ['Titles from', j.catalog], ['Exact disc', j.hash_matched ? 'Known to TheDiscDB by its content hash' : j.content_hash ? 'Not known to TheDiscDB' : ''],
    ['Content hash', j.content_hash], ['Fingerprint', j.fingerprint], ['Full copy', j.backup?.path], ['Drive', j.drive], ['Started', fmtWhen(j.started_at)], ['Took', j.elapsed && fmtElapsed(j.elapsed)]].filter(f => f[1]);
  return `<div class="stack" data-key="disc-${esc(j.id)}">
    <p><a href="#/discs">All discs</a></p>
    <section class="dischead" data-key="head">${discFor(j)}<div><h1>${esc(heading(j))}</h1>
      <p class="${{ warn: 'care', failed: 'bad', done: 'good' }[o.mark] || ''}">${esc(o.text)}</p>
      ${verification(j) ? `<p class="soft small">${esc(verification(j))}</p>` : ''}
      <div class="actions">
        ${j.retry_delivery || (j.stage === 'failed' && s.history.some(h => h.id === j.id && h.retry_delivery)) ? `<button class="primary" data-do="redeliver" data-id="${esc(j.id)}">Retry delivery</button>` : ''}
        ${importFailed(j) ? `<button class="primary" data-do="retry-import" data-id="${esc(j.id)}">Retry import</button>` : ''}
        ${canRetitle(j) ? `<button data-do="title" data-id="${esc(j.id)}">Change title</button>` : ''}
        ${j.stage === 'done' && !j.contribute && j.fingerprint ? `<button data-do="forget" data-fp="${esc(j.fingerprint)}">Rip it again next time</button>` : ''}
        ${!terminal(j.stage) && !j.ejected ? `<button class="danger" data-do="cancel" data-id="${esc(j.id)}" data-name="${esc(heading(j))}">Cancel</button>` : ''}
        ${j.part ? '<a class="btn" href="#/sets">See the film’s discs</a>' : ''}
      </div></div></section>
    ${j.pending_title ? `<p class="note-box info">It goes into your library as ${esc(j.pending_title)} once the copying is done.</p>` : ''}
    ${j.error ? `<p class="note-box bad">${esc(cap(j.error))}</p>` : ''}
    ${(j.warnings || []).map(w => `<p class="note-box">${esc(cap(w))}</p>`).join('')}
    ${review ? reviewForm(j) : ''}
    ${j.stage === 'labelling' ? labelForm(j, s.status.previews) : ''}
    ${j.stage === 'labelling' ? '' : `<section class="panel" data-key="titles"><h2>Titles on the disc</h2>
      <div class="scroll"><table><thead><tr><th>What it is</th><th>Length</th><th>Size</th><th>On the disc</th><th>File</th></tr></thead><tbody>${titleRows(j) || '<tr><td colspan="5" class="soft">The disc has not been scanned yet.</td></tr>'}</tbody></table></div></section>`}
    ${terminal(j.stage) || j.ejected ? discdb(j, d.folder) : ''}
    <details class="panel" data-key="facts"><summary>Technical details</summary><dl class="facts">${facts.map(([k, v]) => `<dt>${esc(k)}</dt><dd>${k === 'Content hash' ? `<code>${esc(v)}</code> <button class="plain" data-do="copy" data-copy="${esc(v)}">Copy</button>` : esc(v)}</dd>`).join('')}</dl></details>
    ${files.length ? `<details class="panel" data-key="files"><summary>Files on the disc<span class="soft">${plural(files.length, 'file')}, ${esc(fmtBytes(files.reduce((n, f) => n + f.size, 0)))}</span></summary>
      <div class="scroll"><table><tbody>${files.map(f => `<tr><td><code>${esc(f.path)}</code></td><td class="num">${esc(fmtBytes(f.size) || '0 MB')}</td></tr>`).join('')}</tbody></table></div></details>` : ''}
    <details class="panel" data-key="steps"><summary>Log</summary>${(j.log || []).length ? `<pre>${esc(j.log.map(l => `${new Date(l.time).toLocaleTimeString()}  ${l.message}`).join('\n'))}</pre>` : '<p class="soft">The step-by-step log is not kept after a restart.</p>'}</details>
  </div>`;
};

// wire connects the forms once they are on the page.
export const wire = (root, d, refresh) => {
  const form = $('[data-form]', root);
  if (!form || form.dataset.wired) return;
  form.dataset.wired = '1';
  (form.dataset.form === 'review' ? wireReview : wireLabels)(form, d.job, refresh);
};

export const actions = {
  'log-send': (b, d) => sendLog(d.id, b),
  'folder-nas': (b, d, refresh) => during(b, 'Writing… this can take a few minutes', async () => { await post(jobURL(d.id, '/disc-folder/nas')); toast('The folder is in your library.'); refresh(); }),
  'folder-remove': (b, d, refresh) => during(b, 'Removing…', async () => { await api('DELETE', jobURL(d.id, '/disc-folder/nas')); toast('The folder is removed.'); refresh(); }),
  'folder-read': (b, d, refresh) => during(b, '', async () => { await post(jobURL(d.id, '/disc-folder/read')); refresh(); }),
  'folder-cancel': (b, d, refresh) => during(b, '', async () => { await api('DELETE', jobURL(d.id, '/disc-folder/read')); refresh(); }),
  copy: b => navigator.clipboard?.writeText(b.dataset.copy).then(() => toast('Copied.'), () => toast('Select the text to copy it.', true)) ?? toast('Select the text to copy it.', true),
};
