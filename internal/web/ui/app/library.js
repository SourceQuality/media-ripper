// A rip that the library already has a file for: the choice between the two.
// They have one name each, here and elsewhere: the new rip and the library file.
import { $, $$, esc, post, jobURL, dialog, during, toast, contested, keepable, allCutOff, fileName, isTV, plural, fmtBytes, ripText, libraryText, hasVersions } from './lib.js';
import { chooseVersions } from './versions.js';

// chooseFile shows both files of each title of a disc and does what a person
// chooses. imported tells how an import went, done redraws the page.
export const chooseFile = (j, imported, done) => {
  const outs = contested(j), keep = outs.filter(keepable), files = outs.flatMap(o => o.library);
  if (!outs.length) { done(); return; }
  if (hasVersions(j)) { chooseVersions(j, imported, done); return; }
  const why = [...new Set(files.filter(f => f.unread).map(f => f.unread_why || ''))].filter(Boolean).join('; ');
  const sum = (list, sizes) => { const n = list.flatMap(sizes).reduce((a, b) => a + (b || 0), 0); return n ? `, ${fmtBytes(n)}` : ''; };
  const which = o => outs.length > 1 ? `${fileName(j, o)}, ` : ''; // of several titles
  const rips = list => list.length > 1 ? `${plural(list.length, 'new rip')}${sum(list, o => o.size)}` : `new rip, ${which(list[0])}${ripText(list[0], j)}`;
  const theirs = list => list.length > 1 ? `${plural(list.flatMap(o => o.library).length, 'library file')}${sum(list, o => o.library.map(f => f.on_disk || f.size))}` : `library file, ${which(list[0])}${libraryText(list[0])}`;
  const text = x => esc(x).replace(/ ([KMGT]?B)\b/g, '&nbsp;$1');
  const option = (key, name, stays, goes) => `<button data-${key}><strong>${name}</strong><span><b class="good">Keep:</b> ${text(stays)}</span><span><b class="bad">Delete:</b> ${text(goes)}</span></button>`;
  const many = list => list.length > 1 ? 's' : '', one = outs.length === 1;
  const rows = outs.map(o => `<tr><th scope="row">${esc(fileName(j, o))}</th><td>${esc(ripText(o, j))}</td><td>${esc(libraryText(o))}</td></tr>`).join('');
  const d = dialog(`<h2>${allCutOff(outs) ? 'Incomplete' : 'Already'} in library</h2>
    ${one ? `<p>${esc([isTV(j) && j.identity?.title, fileName(j, outs[0])].filter(Boolean).join(' '))}</p>` : `<div class="scroll"><table><thead><tr><th scope="col">Title</th><th scope="col">New rip</th><th scope="col">Library file</th></tr></thead><tbody>${rows}</tbody></table></div>`}
    ${files.some(f => f.unread) ? `<p class="note-box">Library file${many(files.filter(f => f.unread))} not checked${why ? `: ${esc(why)}` : ''}</p>` : ''}
    <div class="options">${keep.length ? option('keep-library', `Keep library file${many(keep)}`, theirs(keep), rips(keep)) : ''}${option('replace', `Replace library file${many(outs)}`, rips(outs), theirs(outs))}</div>
    <div class="actions end"><button data-close>Cancel</button></div>`);
  // The choice is about the files shown here. If they have changed since, it is
  // refused and the page is read again.
  const choose = (sel, busy, path, then) => $(sel, d)?.addEventListener('click', async e => {
    $$('button', d).forEach(x => { x.disabled = true; });
    const r = await during(e.currentTarget, busy, () => post(jobURL(j.id, path), { library: files }));
    d.close();
    if (r) then(r);
    done();
  });
  choose('[data-keep-library]', 'Deleting…', '/keep-library', r => toast(r.running ? 'Deleting' : `${plural(keep.length, 'library file')} kept`));
  choose('[data-replace]', 'Importing…', '/replace-library', imported);
};
