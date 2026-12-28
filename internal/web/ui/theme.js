// The players are black unless a person picked the silver ones.
(() => {
  const root = document.documentElement;
  let theme = 'dark';
  try { if (localStorage.getItem('theme') === 'light') theme = 'light'; } catch { /* private window */ }
  const set = t => {
    root.dataset.theme = theme = t;
    const btn = document.getElementById('theme');
    if (btn) btn.textContent = t === 'dark' ? 'Light' : 'Dark';
  };
  set(theme);
  document.addEventListener('DOMContentLoaded', () => {
    set(theme);
    document.getElementById('theme').onclick = () => {
      set(theme === 'dark' ? 'light' : 'dark');
      try { localStorage.setItem('theme', theme); } catch { /* private window */ }
    };
  });
})();
