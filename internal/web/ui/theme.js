// The themes, by decade, and the menu that picks one. A theme is a stylesheet
// in themes/ and, but for LCD, a module in app/themes/ for the Drives page and
// the shelf. Each has a dark and a light finish.
const theme = (() => {
  const THEMES = [['hifi', 'Hi-Fi', '1970s'], ['vcr', 'VCR', '1980s'], ['lcd', 'LCD', '1990s'], ['video-store', 'Video store', '1990s'], ['dvd', 'DVD menu', '2000'], ['xmb', 'XMB', '2006'], ['media-center', 'Media center', '2008'], ['streaming', 'Streaming', 'Today'], ['auto', 'Match disc year', 'Auto']];
  // The last year each theme stands for when it follows the disc.
  const YEARS = [[1979, 'hifi'], [1989, 'vcr'], [1999, 'lcd'], [2005, 'dvd'], [2007, 'xmb'], [2012, 'media-center'], [Infinity, 'streaming']];
  const root = document.documentElement, known = n => THEMES.some(t => t[0] === n);
  const read = (key, or) => { try { return localStorage.getItem(key) || or; } catch { return or; /* private window */ } };
  const keep = (key, value) => { try { localStorage.setItem(key, value); } catch { /* private window */ } };
  const css = n => `themes/${n}.css`;

  let pick = read('mr-theme', 'lcd'), finish = read('theme', 'dark') === 'light' ? 'light' : 'dark', wear = '', want = '', open = false;
  if (!known(pick)) pick = 'lcd';
  // What Match disc year showed last, for when nothing is in the drives.
  const lastAuto = () => { const n = read('mr-theme-auto', 'lcd'); return n !== 'auto' && known(n) ? n : 'lcd'; };

  const dress = n => {
    root.classList.remove(`t-${wear}`);
    root.classList.add(`t-${n}`);
    root.dataset.theme = wear = n;
  };
  const shine = f => { root.dataset.finish = finish = f; };
  // The page being loaded waits for its stylesheet.
  shine(finish);
  dress(pick === 'auto' ? lastAuto() : pick);
  document.write(`<link rel="stylesheet" id="theme-css" href="${css(wear)}">`);

  // change puts on another theme once its stylesheet and module are here.
  const change = async n => {
    want = n;
    if (n === wear) return;
    const old = document.getElementById('theme-css'), link = Object.assign(document.createElement('link'), { rel: 'stylesheet', media: 'not all' });
    const styles = new Promise((yes, no) => { link.onload = yes; link.onerror = () => no(new Error('Theme not loaded')); });
    link.href = css(n);
    old.after(link);
    try { await Promise.all([styles, api.ready(n)]); } catch (e) { link.remove(); if (want === n) want = wear; throw e; }
    if (want !== n || wear === n) { link.remove(); return; }
    link.media = 'all'; link.id = 'theme-css'; old.remove();
    dress(n); draw();
    api.changed();
  };
  const choose = async n => {
    const before = pick;
    pick = n; draw();
    try { await change(n === 'auto' ? lastAuto() : n); keep('mr-theme', n); } catch { if (pick === n) { pick = before; draw(); } api.failed(); }
  };
  let auto = lastAuto();
  const api = {
    get name() { return wear; }, get finish() { return finish; },
    // Set by the page: ready loads the module of a theme, changed draws anew.
    ready: async () => {}, changed: () => {}, failed: () => {},
    // follow gives the year of the disc at hand to Match disc year.
    follow: year => {
      if (!year) return;
      const n = YEARS.find(y => year <= y[0])[1];
      if (n !== auto) keep('mr-theme-auto', auto = n);
      if (pick === 'auto' && n !== (want || wear)) change(n).catch(() => {});
    },
    fallBack: () => change('lcd'),
  };

  // ---- the menu ----

  let box;
  const draw = () => {
    if (!box) return;
    const at = THEMES.find(t => t[0] === pick);
    box.querySelector('.now').textContent = at[1];
    box.querySelectorAll('[data-theme-pick]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.themePick === pick)));
    box.querySelectorAll('[data-finish-pick]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.finishPick === finish)));
  };
  const show = on => {
    open = on;
    box.querySelector('.menu').hidden = !on;
    box.querySelector('.pick').setAttribute('aria-expanded', String(on));
  };
  document.addEventListener('DOMContentLoaded', () => {
    box = document.getElementById('theme');
    box.innerHTML = `<button type="button" class="pick" aria-expanded="false" aria-controls="theme-menu"><span><span class="wide">Theme: </span><span class="now"></span></span><svg aria-hidden="true" viewBox="0 0 10 6" width="10" height="6"><path d="M1 1l4 4 4-4" fill="none" stroke="currentColor" stroke-width="1.6"/></svg></button>
      <div class="menu" id="theme-menu" hidden><ul aria-label="Theme">${THEMES.map(([n, name, era]) => `<li><button type="button" data-theme-pick="${n}"><span>${name}</span><span class="era">${era}</span></button></li>`).join('')}</ul>
      <div class="finish" role="group" aria-label="Appearance"><button type="button" data-finish-pick="dark">Dark</button><button type="button" data-finish-pick="light">Light</button></div></div>`;
    draw();
    const button = box.querySelector('.pick');
    button.onclick = () => { show(!open); if (open) box.querySelector('[data-theme-pick][aria-pressed="true"]').focus(); };
    box.addEventListener('click', e => {
      const b = e.target.closest('[data-theme-pick], [data-finish-pick]');
      if (!b) return;
      if (b.dataset.finishPick) { shine(b.dataset.finishPick); keep('theme', finish); draw(); return; }
      choose(b.dataset.themePick);
      show(false); button.focus();
    });
    box.addEventListener('keydown', e => {
      if (!open) return;
      if (e.key === 'Escape') { show(false); button.focus(); return; }
      const all = [...box.querySelectorAll('.menu button')], i = all.indexOf(document.activeElement), to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: all.length - 1 }[e.key];
      if (to === undefined) return;
      e.preventDefault();
      all[(to + all.length) % all.length].focus();
    });
    document.addEventListener('pointerdown', e => { if (open && !box.contains(e.target)) show(false); });
    box.addEventListener('focusout', e => { if (open && e.relatedTarget && !box.contains(e.relatedTarget)) show(false); });
  });
  return api;
})();
