// Things that take more than one disc: films split over discs, box sets, and
// TV seasons numbered from disc to disc.
import { esc, disc, plural, listWords, fmtDur, fmtWhen, fmtBytes, filmName } from './lib.js';

const film = f => `<section class="panel film" data-key="${esc(f.id)}">
  <div class="pagehead"><h2>${esc(filmName(f))}</h2><span class="soft">${Object.keys(f.parts).length} of ${plural(f.total, 'disc')} ripped</span></div>
  ${f.error ? `<p class="note-box bad">The discs could not be put together: ${esc(f.error)}</p>` : ''}
  <ul class="discs">${f.discs.map(d => d.part
    ? `<li><a href="#/discs/${encodeURIComponent(d.part.job_id)}">${disc(1, 'done')}<strong>Disc ${d.number}</strong><span class="soft">${esc(fmtDur(d.part.duration))}, ${esc(fmtBytes(d.part.size))}</span></a></li>`
    : `<li>${disc(0, 'missing')}<strong>Disc ${d.number}</strong><span class="soft">Put it in next</span></li>`).join('')}</ul>
  ${f.joining ? '<p>The discs are being put together now. The film goes into your library when that is done.</p>' : `
  <div class="actions">
    ${f.error || !f.missing.length ? `<button class="primary" data-do="film-finish" data-id="${esc(f.id)}">Try again</button>` : `<button data-do="film-finish" data-id="${esc(f.id)}" data-ask="${esc(`Only ${plural(Object.keys(f.parts).length, 'disc')} of ${filmName(f)} will be in the finished film.`)}">Finish without disc ${esc(listWords(f.missing))}</button>`}
    <button data-do="film-more" data-id="${esc(f.id)}" data-total="${f.total + 1}">It has another disc</button>
    <button class="plain" data-do="film-forget" data-id="${esc(f.id)}" data-name="${esc(filmName(f))}">Stop waiting</button>
  </div>`}
</section>`;

const boxSet = b => `<section class="panel" data-key="${esc(b.kind + b.title + b.release)}">
  <div class="pagehead"><h2>${esc(filmName(b))}</h2><span class="soft">${b.total ? `${b.ripped} of ${plural(b.total, 'disc')} ripped` : `${plural(b.ripped, 'disc')} ripped`}</span></div>
  <p class="soft">${esc(b.release_name)}</p>
  ${(b.groups || []).map(g => `<div class="group"><h3>${esc(g.name)}</h3><ul class="discs">${g.discs.map(d => {
    const inner = `${disc(d.ripped ? 1 : 0, d.ripped ? 'done' : 'missing')}<span>${esc(d.short)}</span>`;
    return `<li title="${esc(d.name)}${d.ripped ? ', ripped ' + esc(fmtWhen(d.at)) : ', not ripped yet'}">${d.ripped && d.job_id ? `<a href="#/discs/${encodeURIComponent(d.job_id)}" aria-label="${esc(d.name)}">${inner}</a>` : inner}</li>`;
  }).join('')}</ul></div>`).join('')}
</section>`;

export const render = s => {
  const films = s.status.film_sets, seasons = s.series || [];
  // The record knows a series by its TMDB number; the discs know its name.
  const names = {};
  for (const j of s.all) if (j.identity?.kind === 'tv') { names[`tmdb:${j.identity.tmdb_id}`] ??= j.identity.title; }
  return `<div class="stack" data-key="sets">
    <h1>Sets</h1>
    <h2 data-key="hf">Films on several discs</h2>
    ${films.length ? films.map(film).join('') : '<p class="panel quiet" data-key="nf">No film is waiting for another disc. When a disc holds only part of a film, it waits here until the other discs are ripped, and then they are joined. If one is not recognised, open the disc and use “Change title”.</p>'}
    <h2 data-key="hb">Box sets</h2>
    ${s.boxsets === null ? '<p class="soft" data-key="lb">Loading box sets…</p>' : s.boxsets.length ? s.boxsets.map(boxSet).join('') : '<p class="panel quiet" data-key="nb">Discs that TheDiscDB knows show up here with the rest of their set.</p>'}
    <h2 data-key="hs">TV seasons</h2>
    ${seasons.length ? `<section class="panel" data-key="seasons"><p class="soft">Discs that TheDiscDB does not know are numbered from where the season’s last disc stopped. Change the number if you put a disc in out of order.</p>
      <div class="scroll"><table><thead><tr><th>Season</th><th>Last disc</th><th>The next disc starts with episode</th></tr></thead><tbody>
      ${seasons.map(p => `<tr data-key="${esc(p.series + '|' + p.season)}"><td>${esc(names[p.series] || p.series)}, season ${p.season}</td><td class="soft">${p.last_disc ? `Disc ${p.last_disc}, ` : ''}${esc(fmtWhen(p.updated_at))}</td>
        <td><form class="actions" data-season data-series="${esc(p.series)}" data-n="${p.season}"><input type="number" min="1" value="${p.next_episode}" aria-label="Next episode"><button>Save</button>${p.next_episode > 1 ? '<button type="button" data-do="season-reset">Start over at 1</button>' : ''}</form></td></tr>`).join('')}
      </tbody></table></div></section>` : '<p class="panel quiet" data-key="ns">Seasons you are ripping show up here with the episode the next disc starts with.</p>'}
  </div>`;
};
