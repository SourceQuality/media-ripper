// Starts the page: routes, the loop that keeps it current, and the buttons.
import { $, $$, api, get, post, jobURL, morph, toast, ask, during, terminal, shareOf, heading } from './lib.js';
import * as now from './now.js';
import * as discs from './discs.js';
import * as sets from './sets.js';
import * as checklist from './checklist.js';
import * as discPage from './disc.js';
import * as settings from './settings.js';
import { openTitle } from './identity.js';
import { watchLive } from './pictures.js';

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

const show = html => morph(view, html);
const draw = () => {
  if (!s.status || page.name === 'settings') return;
  if (page.name === 'now') show(now.render(s));
  else if (page.name === 'sets') show(sets.render(s));
  else if (page.name === 'checklist') show(checklist.render(s));
  else if (page.id) {
    if (detail?.id !== page.id) { show('<p class="soft" data-key="loading">Loading the disc…</p>'); return; }
    show(detail.job ? discPage.render(detail, s) : `<div data-key="gone" class="stack"><p><a href="#/discs">All discs</a></p><p class="panel quiet">${detail.error === 'not found' ? 'There is no record of this disc.' : 'This disc could not be loaded. It is tried again in a moment.'}</p></div>`);
    if (detail.job) discPage.wire(view, detail, reload);
  } else show(discs.render(s));
};

const chrome = () => {
  $$('.bar nav a').forEach(a => a.dataset.page === page.name ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current'));
  const n = s.status ? now.needs(s).length : 0;
  $('#needs-count').hidden = !n; $('#needs-count').textContent = n;
  $('#unsaved').hidden = !settings.dirty();
  const live = s.jobs.find(j => j.stage === 'ripping' && shareOf(j) !== null);
  document.title = live ? `${Math.floor(shareOf(live))}% ${heading(live)}` : n ? `(${n}) Media Ripper` : 'Media Ripper';
};

// ---- keeping current ----

let timer, historyKey = null, historyAt = 0, setsAt = 0, listAt = 0, running = false, again = false, misses = 0;
const loadHistory = async () => {
  const [h, st, se] = await Promise.all([get('/api/history?limit=1000'), get('/api/stats').catch(() => s.stats), get('/api/series').catch(() => s.series)]);
  s.history = h || []; s.stats = st; s.series = se; historyAt = Date.now();
};
const refresh = async force => {
  if (running) { again ||= !!force; return; }
  running = true;
  clearTimeout(timer);
  try {
    const st = await get('/api/status?lean=1');
    s.status = st;
    s.jobs = [...st.drives.map(d => d.job), ...(st.finishing || [])].filter(j => j && !terminal(j.stage));
    // The saved history is read again when a disc ends or a person acts.
    const key = JSON.stringify([st.drives.map(d => [d.job?.id, terminal(d.job?.stage || '') && d.job.stage]), (st.finishing || []).map(j => j.id), st.reviews, st.film_sets.map(f => [f.id, f.updated_at])]);
    if (force || key !== historyKey || Date.now() - historyAt > 300000) { await loadHistory(); historyKey = key; }
    s.all = [...s.jobs, ...s.history.filter(h => !s.jobs.some(j => j.id === h.id))];
    if (page.name === 'discs' && page.id) await loadDetail(force);
    if (page.name === 'sets' && (force || Date.now() - setsAt > 30000)) {
      setsAt = Date.now();
      get('/api/boxsets').then(b => { s.boxsets = b || []; draw(); }, () => { s.boxsets ??= []; });
    }
    // The sheet and the libraries can take a while; the page does not wait.
    if (page.name === 'checklist' && (force || Date.now() - listAt > 60000)) loadList().catch(e => { s.checklistError = e.message; draw(); });
    misses = 0; $('#offline').hidden = true;
  } catch (e) {
    if (++misses > 1) { $('#offline').textContent = `${e.message} What you see is from before.`; $('#offline').hidden = false; }
  }
  running = false;
  draw(); chrome();
  if (s.status?.pictures) watchLive(page.name === 'now' && !document.hidden ? s.status.drives.map(d => d.job).filter(Boolean) : [], draw);
  if (again) { again = false; refresh(true); return; }
  timer = setTimeout(refresh, document.hidden ? 10000 : 2000);
};
const reload = () => refresh(true);
const loadList = async fresh => {
  listAt = Date.now();
  s.checklist = await get('/api/checklist' + (fresh === true ? '?fresh=1' : ''));
  s.checklistError = '';
  draw();
};

// A finished disc is loaded once; one being worked on is kept current.
let detailAt = 0;
const loadDetail = async force => {
  const id = page.id, j = detail?.id === id && detail.job;
  const live = j && (!terminal(j.stage) || detail.folder?.waiting || detail.folder?.reading);
  if (j && !force && !live) return;
  if (j && !force && Date.now() - detailAt < 3000) return;
  detailAt = Date.now();
  try {
    const d = await discPage.load(id);
    if (page.id === id) detail = d;
  } catch (e) {
    if (e.offline) throw e;
    if (page.id === id && !j) detail = { id, error: e.message };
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
const film = (b, rest = '') => `/api/film-sets/${encodeURIComponent(b.dataset.id)}${rest}`;
const actions = {
  eject: b => during(b, 'Opening…', async () => { await drive(b, 'eject'); reload(); }),
  rescan: b => during(b, 'Starting…', async () => { await drive(b, 'rescan'); reload(); }),
  next: b => during(b, '', async () => { await drive(b, 'next', { mode: b.dataset.mode }); reload(); }),
  cancel: async b => {
    if (!await ask(`Cancel ${b.dataset.name}?`, 'The disc stays in the drive. Titles that are already ripped are kept for the next try.', 'Cancel this disc', true)) return;
    during(b, 'Cancelling…', async () => { await post(jobURL(b.dataset.id, '/cancel')); toast('Cancelled. The disc is still in the drive.'); reload(); });
  },
  'retry-import': b => during(b, 'Importing…', async () => {
    const j = await post(jobURL(b.dataset.id, '/retry-import'));
    const left = (j.outputs || []).find(o => /^not /.test(o.import || ''));
    toast(left ? 'Still not imported: ' + left.import.replace(/^not (imported|placed): /, '') : 'Imported.', !!left);
    reload();
  }),
  redeliver: b => during(b, 'Starting…', async () => { await post(jobURL(b.dataset.id, '/retry-delivery')); toast('Copying from the kept rip. The disc is not needed.'); reload(); }),
  title: b => during(b, '', async () => openTitle(await get(jobURL(b.dataset.id)), reload)),
  forget: async b => {
    if (!await ask('Rip this disc again?', 'Media Ripper skips discs it has ripped before. It will rip this one the next time you put it in. Files that are already in your library stay.', 'Rip it again next time')) return;
    during(b, '', async () => { await post('/api/discs/forget', { fingerprint: b.dataset.fp }); toast('It is ripped again the next time you put it in.'); });
  },
  filter: b => { discs.view.filter = b.dataset.filter; discs.view.shown = 60; draw(); },
  more: () => { discs.view.shown += 60; draw(); },
  'film-finish': async b => {
    if (b.dataset.ask && !await ask('Finish with the discs that are there?', b.dataset.ask, 'Finish the film')) return;
    during(b, 'Starting…', async () => { await post(film(b, '/finish')); toast('Putting the film together.'); reload(); });
  },
  'film-more': b => during(b, '', async () => { await post(film(b, '/discs'), { total: +b.dataset.total }); reload(); }),
  'film-forget': async b => {
    if (!await ask(`Stop waiting for ${b.dataset.name}?`, 'Its ripped discs stay in the staging folder and are not joined. This cannot be undone here.', 'Stop waiting', true)) return;
    during(b, '', async () => { const r = await api('DELETE', film(b)); toast(`The files are in ${r.folder}.`); reload(); });
  },
  'season-reset': b => { const f = b.closest('form'); during(b, '', async () => { await post('/api/series/reset', { series: f.dataset.series, season: +f.dataset.n }); toast('The next disc starts at episode 1.'); reload(); }); },
};

document.addEventListener('click', e => {
  const b = e.target.closest('[data-do]');
  if (!b) return;
  const name = b.dataset.do;
  if (actions[name]) actions[name](b);
  else if (checklist.actions[name]) checklist.actions[name](b, s, loadList, draw);
  else if (discPage.actions[name]) discPage.actions[name](b, detail, reload);
});
document.addEventListener('input', e => {
  if (e.target.id === 'find-disc') { discs.view.text = e.target.value; discs.view.shown = 60; draw(); }
  if (e.target.id === 'find-row') { checklist.view.text = e.target.value; checklist.view.shown = 60; draw(); }
  if (e.target.id === 'row-format') { checklist.view.format = e.target.value; checklist.view.shown = 60; draw(); }
});
document.addEventListener('submit', e => {
  const f = e.target.closest('[data-season]');
  if (!f) return;
  e.preventDefault();
  const next = +$('input', f).value;
  during($('button:not([type])', f), 'Saving…', async () => { await post('/api/series/next', { series: f.dataset.series, season: +f.dataset.n, next }); toast(`The next disc starts with episode ${next}.`); reload(); });
});
// A still that cannot be made says so instead of showing a broken picture.
document.addEventListener('error', e => { if (e.target.matches?.('.thumb img')) e.target.replaceWith(e.target.closest('[data-official]') ? 'No picture' : 'No still'); }, true);

window.addEventListener('hashchange', go);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
window.addEventListener('beforeunload', e => { if (settings.dirty()) e.preventDefault(); });

get('/api/auth/status').then(a => {
  if (!a.enabled || !a.signed_in || a.user === 'api') return;
  const b = $('#sign-out');
  b.hidden = false; b.title = 'Signed in as ' + a.user;
  b.onclick = () => post('/api/auth/logout').then(() => { location.href = '/login.html'; }, e => toast(e.message, true));
}).catch(() => {});

show('<p class="soft" data-key="loading">Loading…</p>');
go();
refresh();
