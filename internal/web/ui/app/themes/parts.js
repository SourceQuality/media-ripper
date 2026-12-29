// Pieces the themes share for the Drives page and the shelf. How they look is
// up to each theme's own module and stylesheet.
import { esc } from '../lib.js';
import { clock, inTime } from '../display.js';
import { fold } from '../folds.js';

export const CHEVRON = '<svg class="chev" aria-hidden="true" viewBox="0 0 10 6" width="14" height="9"><path d="M1 1l4 4 4-4" fill="none" stroke="currentColor" stroke-width="1.6"/></svg>';
// doneAt is when a rip will be finished, as [Done at 5:15 PM, in 20 min].
export const doneAt = v => v.at ? [`${v.at[0]} ${clock(v.at[1]).text}`, inTime(v.at[1])] : null;
export const whole = pct => pct == null ? null : Math.floor(Math.min(100, Math.max(0, pct)));
// said is what a display says below its title: the first line, then the rest.
export const said = (v, rest = 'rest') => v.lines.filter(Boolean).map((l, i) => `<p${i ? ` class="${rest}"` : ''}>${esc(l)}</p>`).join('');
// asks is Needs attention. A person's folding it is kept (main.js, .asks).
export const asks = (m, cls, item, summary = '') => m.needs.length ? `<details class="asks ${cls}" data-key="needs"${m.folded ? '' : ' open'}><summary>${summary}<h2>Needs attention</h2><span class="count">${m.needs.length}</span>${CHEVRON}</summary><ul>${m.needs.map(n => `<li data-key="${esc(n.key)}">${item(n)}</li>`).join('')}</ul></details>` : '';
// rolled is Recent, which folds: its heading in the theme's own class, and the list.
export const rolled = (cls, list, between = '') => `<details class="rolled"${fold('recent', true)}><summary class="${cls}"><h2>Recent</h2><a href="#/discs">View all</a>${CHEVRON}</summary>${between}${list}</details>`;
export const ask = n => `<div><h3>${esc(n.what)}</h3>${n.more ? `<p>${esc(n.more)}</p>` : ''}</div>${n.action ? `<div class="actions">${n.action}</div>` : ''}`;
// setDots is a set of discs: which are ripped, and which one this is.
export const setDots = set => set ? `<span class="setdots" aria-hidden="true">${set.discs.map((on, i) => `<i class="${i === set.at ? 'at' : on ? 'on' : ''}">${i + 1}</i>`).join('')}</span>` : '';
export const progress = (name, pct) => pct == null ? '' : ` role="progressbar" aria-label="${esc(name)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${whole(pct)}"`;
// facts are what the shelf knows of a disc besides its name and state.
export const facts = r => [['Disc', r.types], ['Size', r.size], ['Date', r.when]].filter(f => f[1]);
