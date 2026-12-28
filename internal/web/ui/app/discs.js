// Every disc that went through, with search.
import { esc, heading, plural, needsYou, fmtBytes, terminal } from './lib.js';
import { discRow } from './now.js';

const FILTERS = [['all', 'All', () => true], ['needs', 'Needs you', needsYou], ['done', 'Ripped', j => j.stage === 'done'], ['failed', 'Failed', j => j.stage === 'failed'], ['other', 'Skipped or cancelled', j => j.stage === 'skipped' || j.stage === 'cancelled']];
export const view = { text: '', filter: 'all', shown: 60 };

export const render = s => {
  const q = view.text.trim().toLowerCase();
  const test = FILTERS.find(f => f[0] === view.filter)[2];
  const rows = s.all.filter(j => test(j) && (!q || [heading(j), j.label, ...(j.selection?.picks || []).map(p => p.episode_title)].some(x => (x || '').toLowerCase().includes(q))));
  const st = s.stats;
  const ripped = st ? (st.discs.done || 0) + (st.discs.review || 0) : 0;
  return `<div class="stack" data-key="discs">
    <div class="pagehead"><h1>Discs</h1>${ripped ? `<p class="soft">${plural(ripped, 'disc')} ripped, ${fmtBytes(st.bytes)} and ${Math.round(st.video_seconds / 3600)} hours of video${st.busy_seconds > 0 ? `, at ${(st.bytes / st.busy_seconds / 1e6).toFixed(0)} MB/s from start to finish` : ''}. ${st.verified} verified, ${plural(st.imported, 'title')} imported.</p>` : ''}</div>
    <div class="filters"><input type="search" id="find-disc" placeholder="Search by title, episode or disc label" aria-label="Search discs">
      <span class="choice" role="group" aria-label="Show">${FILTERS.map(([v, n]) => `<button data-do="filter" data-filter="${v}" aria-pressed="${v === view.filter}">${n}</button>`).join('')}</span></div>
    ${rows.length ? `<ul class="rows">${rows.slice(0, view.shown).map(j => discRow(j, s)).join('')}</ul>` : `<p class="panel quiet">${s.all.length ? 'No disc matches. If you are checking whether to rip one, it has not been ripped yet.' : 'No disc has been ripped yet. Put one in the drive to start.'}</p>`}
    ${rows.length > view.shown ? `<div class="actions"><button data-do="more">Show ${Math.min(60, rows.length - view.shown)} more of ${rows.length}</button></div>` : ''}
  </div>`;
};
