// A rip that the library already has a file for: the choice between the two.
import { $, $$, esc, post, jobURL, dialog, during, toast, isTV, contested, keepable, allCutOff, fileName, plural, fmtBytes, libraryText } from './lib.js';

// chooseFile shows both files of each title of a disc and does what a person
// chooses. imported tells how an import went, done redraws the page.
export const chooseFile = (j, imported, done) => {
  const outs = contested(j), keep = outs.filter(keepable);
  if (!outs.length) { done(); return; }
  const app = isTV(j) ? 'Sonarr' : 'Radarr', many = list => list.length > 1 ? 's' : '', s = many(outs), k = many(keep), files = outs.flatMap(o => o.library), unread = files.filter(f => f.unread), size = keep.reduce((n, o) => n + (o.size || 0), 0);
  const rows = outs.map(o => `<tr><th scope="row">${esc(fileName(j, o))}</th><td>${esc([o.quality, fmtBytes(o.size)].filter(Boolean).join(', '))}</td><td>${esc(libraryText(o))}</td></tr>`).join('');
  const d = dialog(`<h2>${allCutOff(outs) ? 'Incomplete' : 'Already'} in library</h2>
    <div class="scroll"><table><thead><tr><th scope="col">Title</th><th scope="col">Rip</th><th scope="col">${app}</th></tr></thead><tbody>${rows}</tbody></table></div>
    ${unread.length ? `<p>Could not check whether ${app}'s file${many(unread)} ${many(unread) ? 'are' : 'is'} complete.</p>` : ''}
    ${keep.length ? `<p><strong>Keep library file${k}:</strong> deletes ${keep.length < outs.length ? `${plural(keep.length, 'rip')}` : `the rip${k}`} from the staging folder${size ? ` and frees ${esc(fmtBytes(size))}` : ''}.</p>` : ''}
    <p><strong>Replace library file${s}:</strong> imports the rip${s}. ${app} deletes its file${s}.</p>
    <div class="actions end"><button data-close>Cancel</button>${keep.length ? `<button class="danger" data-keep-library>Keep library file${k}</button>` : ''}<button class="danger" data-replace>Replace library file${s}</button></div>`);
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
