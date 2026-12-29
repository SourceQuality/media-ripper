// A disc with episodes both with and without their intro. The library keeps one
// file per episode, so the version is chosen for each.
import { $, $$, esc, post, jobURL, dialog, during, toast, contested, keepable, fileName, heading, picksOf, plural, fmtBytes, fmtDur, libraryText, versionsOf } from './lib.js';

// A size stays on one line.
const text = x => esc(x).replace(/ ([KMGT]?B)\b/g, '&nbsp;$1');
const WITH = 'With intro', WITHOUT = 'Without intro';
// versionOf says which version a title's name is about, as TheDiscDB writes it.
const versionOf = p => {
  const name = p.episode_title || '', intro = String.raw`( the| an)? ?(intro|opening|theme)\b`;
  if (new RegExp(String.raw`\b(no|without|w/o|minus)${intro}`, 'i').test(name)) return WITHOUT;
  return new RegExp(String.raw`(\b(with|incl(uding|udes|\.)?)|w/)${intro}`, 'i').test(name) ? WITH : '';
};

// chooseVersions does what a person chooses, as chooseFile of library.js.
export const chooseVersions = (j, imported, done) => {
  const outs = contested(j), files = outs.flatMap(o => o.library), episodes = {};
  const pick = o => picksOf(j).find(p => p.title.id === o.title_id && !p.extra);
  const about = o => [versionOf(pick(o)) || pick(o).episode_title, fmtDur(pick(o).title.duration), fmtBytes(o.size)].filter(Boolean).join(', ');
  for (const o of outs) (episodes[fileName(j, o)] ||= []).push(o);
  // Of each episode the library's file comes first, then the rips. The first
  // may be this disc's as well. If it is off, not whole or not checked, choosing
  // it leaves the rips waiting.
  const rows = Object.entries(episodes).map(([code, rips]) => {
    const { library } = rips[0], own = versionsOf(j, rips[0]).find(v => library.some(f => f.size === v.size)), off = !rips.every(keepable);
    return { code, options: [
      { off, size: library.reduce((n, f) => n + (f.on_disk || f.size), 0), version: own ? versionOf(pick(own)) : '', text: own ? [about(own), off && (library.some(f => f.unread) ? 'not checked' : 'incomplete')].filter(Boolean).join(', ') : libraryText(rips[0]) },
      ...rips.map(o => ({ title: o.title_id, size: o.size, version: versionOf(pick(o)), text: about(o) })),
    ] };
  });
  const radio = (r, x, n) => `<label class="check"><input type="radio" name="${esc(r.code)}" value="${n}"${n ? '' : ' checked'}> ${text(x.text)}</label>`;
  const both = [WITH, WITHOUT].filter(v => rows.some(r => r.options.some(x => x.version === v)));
  const why = [...new Set(files.filter(f => f.unread).map(f => f.unread_why || ''))].filter(Boolean).join('; ');
  const d = dialog(`<h2>Two versions per episode</h2>
    <p>${esc(heading(j))}. The library keeps one file per episode.</p>
    ${both.length > 1 ? `<div class="actions" role="group" aria-label="All episodes">${both.map(v => `<button data-version="${v}">${v}</button>`).join('')}</div>` : ''}
    <div class="scroll"><table><thead><tr><th scope="col">Episode</th><th scope="col">Library file</th><th scope="col">New rip</th></tr></thead><tbody>${rows.map(r => `<tr><th scope="row">${esc(r.code)}</th><td>${radio(r, r.options[0], 0)}</td><td>${r.options.slice(1).map((x, n) => radio(r, x, n + 1)).join('')}</td></tr>`).join('')}</tbody></table></div>
    ${files.some(f => f.unread) ? `<p class="note-box">Library files not checked${why ? `: ${esc(why)}` : ''}</p>` : ''}
    <p data-sum role="status"></p>
    <div class="actions end"><button data-close>Cancel</button><button class="primary" data-apply>Apply</button></div>`);
  const input = (r, n) => $$('input', d).find(x => x.name === r.code && +x.value === n);
  const chosen = r => r.options.findIndex((x, n) => input(r, n).checked);
  const count = (name, some) => some.length && `${plural(some.length, name)} (${fmtBytes(some.reduce((n, x) => n + x.size, 0))})`;
  const sum = list => [count('library file', list.filter(x => !('title' in x))), count('new rip', list.filter(x => 'title' in x))].filter(Boolean).join(', ');
  const show = () => {
    const stay = rows.map(r => r.options[chosen(r)]), waits = r => r.options[0].off && !chosen(r);
    const go = rows.filter(r => !waits(r)).flatMap(r => r.options.filter((x, n) => n !== chosen(r))), wait = rows.filter(waits).flatMap(r => r.options.slice(1));
    $('[data-sum]', d).innerHTML = `<b class="good">Keep:</b> ${text(sum(stay))}<br><b class="bad">Delete:</b> ${text(sum(go) || 'nothing')}${wait.length ? `<br><b>Not imported:</b> ${text(sum(wait))}` : ''}`;
    $('[data-apply]', d).disabled = rows.every(waits);
  };
  d.addEventListener('change', show);
  for (const b of $$('[data-version]', d)) {
    b.addEventListener('click', () => {
      for (const r of rows) {
        const n = r.options.findIndex(x => x.version === b.dataset.version);
        if (n >= 0) input(r, n).checked = true;
      }
      show();
    });
  }
  show();
  $('[data-apply]', d).addEventListener('click', async e => {
    const titles = rows.map(r => r.options[chosen(r)].title).filter(id => id !== undefined);
    $$('button, input', d).forEach(x => { x.disabled = true; });
    const r = await during(e.currentTarget, titles.length ? 'Importing…' : 'Deleting…', () => post(jobURL(j.id, '/choose-files'), { library: files, titles }));
    d.close();
    if (r && titles.length) imported(r);
    else if (r) toast(r.running ? 'Deleting' : `${plural(rows.filter(r => !r.options[0].off).length, 'library file')} kept`);
    done();
  });
};
