// Lists that fold. Each says itself whether it starts open; what a person
// opened or closed instead is remembered by this browser.
import { esc } from './lib.js';

// A list this short starts open: folded it would hardly be shorter.
export const FEW = 3;

const KEPT = 200;
let chosen = new Map();
// Another tab may have changed it.
const read = () => { try { chosen = new Map(JSON.parse(localStorage.getItem('mr-folds') || '[]')); } catch { /* private window */ } };
read();
const starts = {};
const isOpen = key => chosen.get(key) ?? starts[key];

// fold is the attributes of a <details>. key names the list, open is how it starts.
export const fold = (key, open) => { starts[key] = open; return ` data-key="${esc(key)}" data-fold="${esc(key)}"${isOpen(key) ? ' open' : ''}`; };

// folded is told how a list stands now. Browsers also say so of a list that
// is new on the page, which is no choice.
export const folded = (key, open) => {
  if (open === isOpen(key)) return;
  read();
  chosen.delete(key);
  if (open !== starts[key]) chosen.set(key, open);
  // Discs come and go; the choices for the oldest are let go.
  for (const old of [...chosen.keys()].filter(k => k.startsWith('titles-')).slice(0, -KEPT)) chosen.delete(old);
  try { localStorage.setItem('mr-folds', JSON.stringify([...chosen])); } catch { /* private window */ }
};
