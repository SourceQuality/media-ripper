// Starts the page: routes, the loop that keeps it current, and the buttons.
import { $, $$, esc, api, get, limit, post, untilDone, jobURL, morph, toast, ask, during, terminal, shareOf, heading, importing, held, cap, plural, fmtBytes } from './lib.js';
import * as now from './now.js';
import * as discs from './discs.js';
import * as sets from './sets.js';
import * as checklist from './checklist.js';
import * as discPage from './disc.js';
import * as settings from './settings.js';
import { openTitle } from './identity.js';
import { chooseFile } from './library.js';
import { watchLive, onScreen, tune } from './pictures.js';
import { lost } from './art.js';
import { start } from './lcd.js';
import { folded } from './folds.js';

const view = $('#view');
// What the server said last. all: running discs, then the saved history.
const s = { status: null, history: [], all: [], jobs: [], stats: null, series: null, boxsets: null, checklist: null, checklistError: '' };
let page = { name: '', id: '' }, detail = null;

const route = () => {
  const [name = '', ...rest] = location.hash.replace(/^#\/?/, '').split('/');
  const id = decodeURIComponent(rest.join('/'));
  // Addresses from before the redesign: #drives, #review, #boxsets, #recent.
  if (name === 'boxsets') return { name: 'sets', id: '' };
  if (name === 'recent') return { name: 'discs', id: '' };
  return { name: ['discs', 'checklist', 'sets', 'settings'].includes(name) ? name : 'now', id };
};

// skin is the module of the theme, but for LCD: how it draws the Drives page
// and the shelf from their models. theme is from theme.js.
let skin = null;
const skins = {};
const show = html => { morph(view, html); start(); };
const draw = () => {
  if (!s.status || page.name === 'settings') return;
  if (page.name === 'now') show(skin ? skin.home(now.model(s)) : now.render(s));
  else if (page.name === 'sets') show(sets.render(s, draw));
  else if (page.name === 'checklist') show(checklist.render(s));
  else if (page.id) {
    if (detail?.id !== page.id) { show('<p class="soft" data-key="loading">Loading…</p>'); return; }
    show(detail.job ? discPage.render(detail, s) : `<div data-key="gone" class="stack"><p><a href="#/discs">Back to Shelf</a></p><p class="panel quiet">${detail.error === 'not found' ? 'Disc not found' : 'Could not load disc. Retrying…'}</p></div>`);
    if (detail.job) discPage.wire(view, detail, reload);
  } else show(skin ? skin.shelf(discs.model(s)) : discs.render(s));
};

const chrome = () => {
  const shown = ['discs', 'sets', 'checklist'].includes(page.name) ? 'shelf' : page.name;
  $$('.bar nav a').forEach(a => a.dataset.page === shown ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current'));
  const n = s.status ? now.needs(s).length : 0;
  $('#needs-count').hidden = !n; $('#needs-count').textContent = n;
  $('#unsaved').hidden = !settings.dirty();
  if (s.status) settings.show(s.status);
  // The drives page shows the drives themselves.
  const strip = $('#strip');
  strip.hidden = !s.status?.drives.length || page.name === 'now';
  if (!strip.hidden) morph(strip, now.strip(s));
  const live = s.jobs.find(j => j.stage === 'ripping' && shareOf(j) !== null);
  document.title = live ? `${Math.floor(shareOf(live))}% ${heading(live)}` : n ? `(${n}) Media Ripper` : 'Media Ripper';
};

// ---- keeping current ----

let timer, historyKey = null, historyAt = 0, setsAt = 0, setsFor = '', listAt = 0, running = false, again = false, misses = 0;
const loadHistory = async () => {
  const [h, st, se] = await Promise.all([get('/api/history?limit=1000'), get('/api/stats').catch(() => s.stats), get('/api/series').catch(() => s.series)]);
  s.history = h || []; s.stats = st; s.series = se; historyAt = Date.now();
};
const refresh = async force => {
  if (running) { again ||= !!force; return; }
  running = true;
  clearTimeout(timer);
  try {
    const st = await get('/api/status?lean=1', limit(15000));
    s.status = st;
    started ||= st.started;
    if (started !== st.started && !editing()) { location.reload(); return; }
    s.jobs = [...st.drives.map(d => d.job), ...(st.finishing || [])].filter(j => j && !terminal(j.stage));
    // The saved history is read again when it changes, a disc ends or a person acts.
    const key = JSON.stringify([st.history, st.drives.map(d => [d.job?.id, terminal(d.job?.stage || '') && d.job.stage]), (st.finishing || []).map(j => j.id), st.reviews, st.film_sets.map(f => [f.id, f.updated_at])]);
    if (force || key !== historyKey || Date.now() - historyAt > 300000) { await loadHistory(); historyKey = key; }
    s.all = [...s.jobs, ...s.history.filter(h => !s.jobs.some(j => j.id === h.id))];
    now.follow(s, draw);
    // Match disc year goes by the disc on the television, else by one on its way.
    if (!editing()) theme.follow((onScreen(s)?.job || s.jobs.find(j => j.identity?.year))?.identity?.year);
    if (page.name === 'discs' && page.id) await loadDetail(force);
    // The Drives page wants them for a disc of a season, whose display has the
    // others, and again when one of those is done.
    const disc = page.name === 'now' && now.seasonDisc(s), season = disc && `${disc} ${st.history}`;
    if (page.name === 'sets' ? force || Date.now() - setsAt > 30000 : season && season !== setsFor) {
      setsAt = Date.now(); setsFor = season || setsFor;
      get('/api/boxsets').then(b => { s.boxsets = b || []; draw(); }, () => { s.boxsets ??= []; setTimeout(() => { setsFor = ''; }, 30000); });
    }
    // The sheet and the libraries can take a while; the page does not wait.
    if (page.name === 'checklist' && (force || Date.now() - listAt > 60000)) loadList().catch(e => { s.checklistError = e.message; draw(); });
    misses = 0;
    const ending = [st.restart, st.update].some(x => x?.state === 'restarting');
    if (ending) morph($('#offline'), '<span>Restarting…</span>');
    $('#offline').hidden = !ending;
  } catch (e) {
    if (++misses > 1) {
      // Saved settings can give the page another address, from the next restart on.
      const url = s.status?.next_url;
      morph($('#offline'), `<span>${esc(e.message)} Reconnecting…</span> ${url ? `<a href="${esc(url + location.hash)}">Open ${esc(url.replace('?http', ''))}</a>` : '<button class="plain" data-do="reload">Reload</button>'}`);
      $('#offline').hidden = false;
      if (url && !editing() && await answers(url)) { location.href = url + location.hash; return; }
    }
  }
  running = false;
  draw(); chrome();
  if (s.status?.pictures) watchLive(s, page, draw);
  if (again) { again = false; refresh(true); return; }
  timer = setTimeout(refresh, document.hidden ? 10000 : 2000);
};
// Opened after HTTPS was switched off: the browser may have kept a redirect
// to https for the plain address. Loading that anew replaces it.
if (location.protocol === 'http:' && location.search === '?http') {
  fetch('/', { cache: 'reload' }).then(() => history.replaceState(null, '', '/' + location.hash), () => {});
}
const reload = () => refresh(true);
const answers = url => fetch(url, { mode: 'no-cors', cache: 'no-store', signal: limit(2000) }).then(() => true, () => false);
// After a restart the page is loaded again, but not under a person's hands.
let started = '';
const editing = () => settings.dirty() || (page.name === 'discs' && page.id) || sets.unsaved(s)
  || !!$('dialog[open], [data-busy], main :is(input, textarea, select, video):focus') || $$('input[data-pw], [data-token="value"]').some(x => x.value || x.textContent);
const loadList = async fresh => {
  listAt = Date.now();
  s.checklist = await get('/api/checklist' + (fresh === true ? '?fresh=1' : ''));
  s.checklistError = '';
  draw();
};

// A finished disc is loaded again when the history changes: its record may be
// gone. One being worked on is kept current.
let detailAt = 0, detailOf = '';
const loadDetail = async force => {
  const id = page.id, j = detail?.id === id && detail.job;
  const live = j && (!terminal(j.stage) || detail.folder?.waiting || detail.folder?.reading);
  const history = s.status.history;
  if (j && !force && !live && history === detailOf) return;
  if (live && !force && Date.now() - detailAt < 3000) return;
  detailAt = Date.now();
  try {
    const d = await discPage.load(id);
    if (page.id === id) { detail = d; detailOf = history; }
  } catch (e) {
    if (e.offline) throw e;
    if (page.id === id && (!j || e.status === 404)) detail = { id, error: e.message };
  }
};

const go = () => {
  const next = route(), changed = next.name !== page.name || (next.id !== page.id && next.name !== 'settings');
  const leaving = page.name === 'settings' && next.name !== 'settings';
  if (leaving) settings.leave(view);
  page = next;
  if (next.name === 'settings') settings.enter(view, next.id, chrome);
  // The link may have changed in Settings; the old list is not shown for a new one.
  else if (changed) { if (leaving || !s.checklist?.set) { s.checklist = null; s.checklistError = ''; } view.replaceChildren(); draw(); refresh(next.name === 'sets' || next.name === 'checklist'); }
  chrome();
  if (changed && s.status) { window.scrollTo(0, 0); view.focus({ preventScroll: true }); }
};

// ---- buttons ----

const drive = (b, what, body) => post(`/api/drives/${encodeURIComponent(b.dataset.drive.replace('/dev/', ''))}/${what}`, body);
const sayImported = j => {
  const outs = j.outputs || [], left = outs.find(o => /^not /.test(o.import || '') && !held(o)) || outs.find(held);
  toast(j.running ? importing(j) : !left ? 'Imported' : held(left) ? cap(left.import) : 'Import failed: ' + left.import.replace(/^not (imported|placed): /, ''), !j.running && !!left);
};
const film = (b, rest = '') => `/api/film-sets/${encodeURIComponent(b.dataset.id)}${rest}`;
const actions = {
  eject: b => during(b, 'Opening…', async () => { await drive(b, 'eject'); reload(); }),
  rescan: b => during(b, 'Starting…', async () => { await drive(b, 'rescan'); reload(); }),
  display: () => { now.nextScreen(); draw(); },
  tune: b => { tune(b.dataset.drive); draw(); watchLive(s, page, draw); },
  cancel: async b => {
    if (!await ask(`Cancel ${b.dataset.name}?`, 'The disc stays in the drive. Finished titles are kept.', 'Cancel rip', true, 'Keep ripping')) return;
    during(b, 'Cancelling…', async () => { await post(jobURL(b.dataset.id, '/cancel')); toast('Cancelled'); reload(); });
  },
  'retry-import': b => during(b, 'Importing…', async () => { sayImported(await post(jobURL(b.dataset.id, '/retry-import'))); reload(); }),
  library: b => during(b, '', async () => chooseFile(await get(jobURL(b.dataset.id)), sayImported, reload)),
  'check-imports': b => during(b, 'Checking…', async () => {
    const r = await untilDone('POST', '/api/imports/check'), unsure = r.unread + r.unknown, said = [r.imported && `${r.imported} imported`, r.in_library && `${r.in_library} already in library`, r.incomplete && `${r.incomplete} incomplete in library`, r.missing && `${r.missing} not found`, unsure > 0 && `${unsure} not checked: ${r.error}`].filter(Boolean);
    toast(said.join(', ') || 'Nothing to check', unsure > 0);
    reload();
  }),
  'delete-staged': async b => {
    const n = +b.dataset.files, size = fmtBytes(+b.dataset.bytes);
    if (!await ask(`Delete ${plural(n, 'staged copy', 'staged copies')}?`, `Deletes files that Radarr and Sonarr already have${size ? ` and frees ${size}` : ''}. This cannot be undone.`, 'Delete', true)) return;
    during(b, 'Deleting…', async () => {
      const r = await untilDone('DELETE', '/api/imports/staged');
      toast([r.files && `${plural(r.files, 'copy', 'copies')} deleted`, r.kept && `${r.kept} kept: ${r.error}`].filter(Boolean).join(', ') || 'Nothing to delete', r.kept > 0);
      reload();
    });
  },
  redeliver: b => during(b, 'Starting…', async () => { await post(jobURL(b.dataset.id, '/retry-delivery')); toast('Copy started'); reload(); }),
  title: b => during(b, '', async () => openTitle(await get(jobURL(b.dataset.id)), reload)),
  forget: async b => {
    if (!await ask('Allow re-rip?', 'The disc will be ripped the next time it is inserted. Existing files are kept.', 'Allow re-rip')) return;
    during(b, '', async () => { await post('/api/discs/forget', { fingerprint: b.dataset.fp }); toast('Re-rip allowed'); });
  },
  install: b => during(b, '', async () => { const u = await post('/api/update/install'); s.status.update = u; draw(); }),
  reload: () => location.reload(),
  filter: b => { discs.view.filter = b.dataset.filter; discs.view.shown = 60; draw(); },
  'season-pick': b => { const f = b.closest('form'); $('input', f).value = b.dataset.ep; sets.view.next[sets.keyOf(f.dataset.series, f.dataset.n)] = +b.dataset.ep; draw(); },
  'show-failed': b => { Object.assign(discs.view, { filter: b.dataset.filter, text: '', shown: 60 }); location.hash = '#/discs'; },
  more: () => { discs.view.shown += 60; draw(); },
  'film-finish': async b => {
    if (b.dataset.ask && !await ask('Finish with missing discs?', b.dataset.ask, 'Finish movie')) return;
    during(b, 'Starting…', async () => { await post(film(b, '/finish')); toast('Joining discs'); reload(); });
  },
  'film-more': b => during(b, '', async () => { await post(film(b, '/discs'), { total: +b.dataset.total }); reload(); }),
  'film-done': async b => {
    const { name, has } = b.dataset;
    if (!await ask(`Mark ${name} as done?`, `${has ? `In Radarr: ${has}.` : 'The discs will not be joined.'} Ripped discs in the staging folder are kept. This cannot be undone.`, 'Mark as done')) return;
    during(b, '', async () => { const r = await post(film(b, '/done')); toast(`Marked as done${r.folder ? `. Files: ${r.folder}` : ''}`); reload(); });
  },
  'film-forget': async b => {
    if (!await ask(`Remove ${b.dataset.name}?`, 'The discs will not be joined. Files stay in the staging folder. This cannot be undone.', 'Remove', true)) return;
    during(b, '', async () => { const r = await api('DELETE', film(b)); toast(`Removed. Files: ${r.folder}`); reload(); });
  },
  'season-reset': b => { const f = b.closest('form'); during(b, '', async () => { await post('/api/series/reset', { series: f.dataset.series, season: +f.dataset.n }); delete sets.view.next[sets.keyOf(f.dataset.series, f.dataset.n)]; $('input', f).value = 1; toast('Next disc starts at episode 1'); reload(); }); },
};

document.addEventListener('click', e => {
  const b = e.target.closest('[data-do]');
  if (!b) return;
  const name = b.dataset.do;
  if (actions[name]) actions[name](b);
  else if (skin?.actions?.[name]) { skin.actions[name](b); draw(); }
  else if (discs.actions[name]) discs.actions[name](b, s, reload);
  else if (checklist.actions[name]) checklist.actions[name](b, s, loadList, draw);
  else if (discPage.actions[name]) discPage.actions[name](b, detail, reload);
});
// Some themes show one disc of the shelf beside the others. There a click on
// another one shows that, and a second click opens its page.
document.addEventListener('click', e => {
  const a = e.target.closest('a[data-pick]'), side = $('[data-picked]');
  if (!a || !side || side.dataset.picked === a.dataset.pick || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const box = side.getBoundingClientRect();
  if (!box.height || box.bottom < 80 || box.top > innerHeight - 80) return;
  e.preventDefault();
  discs.view.pick = a.dataset.pick;
  draw();
});
document.addEventListener('input', e => {
  if (e.target.id === 'find-disc') { discs.view.text = e.target.value; discs.view.shown = 60; draw(); }
  const f = e.target.closest?.('[data-season]');
  if (f) { sets.view.next[sets.keyOf(f.dataset.series, f.dataset.n)] = +e.target.value; draw(); }
  if (e.target.id === 'find-row') { checklist.view.text = e.target.value; checklist.view.shown = {}; draw(); }
  if (e.target.id === 'row-format') { checklist.view.format = e.target.value; checklist.view.shown = {}; draw(); }
});
// What to do with the next disc. Labelling is what a manual ripper does anyway.
document.addEventListener('change', e => {
  const x = e.target.closest('[data-change="next"]');
  if (!x) return;
  const mode = 'manual' in x.dataset && x.value === 'label' ? '' : x.value;
  x.blur();
  drive(x, 'next', { mode }).then(reload, err => { toast(err.message, true); reload(); });
});
document.addEventListener('submit', e => {
  const f = e.target.closest('[data-season]');
  if (!f) return;
  e.preventDefault();
  const next = +$('input', f).value;
  during($('button[type=submit]', f), 'Saving…', async () => { await post('/api/series/next', { series: f.dataset.series, season: +f.dataset.n, next }); delete sets.view.next[sets.keyOf(f.dataset.series, f.dataset.n)]; toast(`Next disc starts at episode ${next}`); reload(); });
});
document.addEventListener('toggle', e => {
  const d = e.target;
  if (d.matches?.('.asks')) now.fold(!d.open);
  if (!d.dataset?.fold) return;
  folded(d.dataset.fold, d.open);
  // Nothing plays on where nobody sees it.
  if (!d.open) $('[data-shut]', d)?.click();
}, true);
// A picture that cannot be made says so instead of showing a broken one.
document.addEventListener('error', e => {
  const img = e.target;
  if (img.matches?.('.art img')) { lost(img.getAttribute('src')); img.remove(); return; }
  if (!img.matches?.('.stills img, .frame img, .tv img')) return;
  if (img.closest('.stills figure')) img.closest('figure').remove();
  else img.replaceWith(Object.assign(document.createElement('em'), { textContent: 'No picture' }));
}, true);

window.addEventListener('hashchange', go);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
window.addEventListener('beforeunload', e => { if (settings.dirty()) e.preventDefault(); });

get('/api/auth/status').then(a => {
  if (!a.enabled || !a.signed_in || a.user === 'api') return;
  const b = $('#sign-out');
  b.hidden = false; b.title = 'Signed in as ' + a.user;
  b.onclick = () => post('/api/auth/logout').then(() => { now.signedOut(); location.href = '/login.html?bye'; }, e => toast(e.message, true));
}).catch(() => {});

theme.ready = async n => { if (n !== 'lcd') skins[n] ||= await import(`./themes/${n}.js`); };
theme.changed = () => { skin = skins[theme.name] || null; if (page.name === 'now' || page.name === 'discs' && !page.id) view.replaceChildren(); draw(); };
theme.failed = () => toast('Theme not loaded', true);

show('<p class="soft" data-key="loading">Loading…</p>');
theme.ready(theme.name).then(() => { skin = skins[theme.name] || null; }, () => theme.fallBack()).finally(() => { go(); refresh(); });
