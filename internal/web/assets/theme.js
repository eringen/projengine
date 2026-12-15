/* ProjEngine theme restoration and switcher (MIT License, Copyright (c) 2026 Eringen). */
(() => {
  'use strict';
  // Both workspace and administration pages offer sign out.
  document.addEventListener('submit',event=>{
    if (!event.target.matches('[action="/logout/"]') || !document.body.dataset.profile) return;
    const prefix='projengine:'+document.body.dataset.profile+':';
    try {
      for (const key of Object.keys(localStorage)) if (key.startsWith(prefix)) localStorage.removeItem(key);
    } catch {}
  });
  const STORAGE_KEY = 'projengine-theme';
  const THEMES = {
    default: 'dark',
    nord: 'dark',
    'solarized-light': 'light',
    adwaita: 'light',
  };
  const normalize = value => (Object.prototype.hasOwnProperty.call(THEMES, value) ? value : 'default');
  const readStored = () => {
    try { return normalize(window.localStorage.getItem(STORAGE_KEY)); }
    catch { return 'default'; }
  };
  const writeStored = theme => {
    try { window.localStorage.setItem(STORAGE_KEY, theme); }
    catch { /* Keep current-page switching working when storage is blocked. */ }
  };
  const syncSelectors = theme => {
    document.querySelectorAll('[data-theme-select]').forEach(select => {
      if (select.value !== theme) select.value = theme;
    });
  };
  const apply = (theme, persist) => {
    const id = normalize(theme);
    const scheme = THEMES[id];
    const root = document.documentElement;
    root.setAttribute('data-theme', id);
    root.style.colorScheme = scheme;
    const meta = document.querySelector('meta[name="color-scheme"]');
    if (meta) meta.setAttribute('content', scheme);
    syncSelectors(id);
    if (persist) writeStored(id);
    return id;
  };

  let current = apply(readStored(), false);

  const bind = () => syncSelectors(current);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', bind, { once: true });
  else bind();

  document.addEventListener('change', event => {
    if (!event.target || !event.target.matches || !event.target.matches('[data-theme-select]')) return;
    current = apply(event.target.value, true);
  });

  window.addEventListener('storage', event => {
    if (event.key === STORAGE_KEY) current = apply(event.newValue, false);
  });
})();
