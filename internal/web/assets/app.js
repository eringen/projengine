/* ProjEngine: TalkDOM owns requests and keyed DOM updates. */
(() => {
  'use strict';
  document.documentElement.classList.add('js');
  const workspace = document.querySelector('#workspace');
  const connection = document.querySelector('#connection');
  const error = document.querySelector('#connection-error');
  let timer, focusedDialog, returnFocus;
  function sync() {
    const content = workspace.querySelector('.workspace-content');
    if (!content) return;
    document.querySelectorAll('[data-view][href]').forEach(link => {
      const active = link.dataset.view === content.dataset.view;
      link.classList.toggle('selected', active);
      if (active) link.setAttribute('aria-current', 'page'); else link.removeAttribute('aria-current');
    });
    document.querySelector('#breadcrumb').textContent = ({overview:'Overview',board:'Task board',projects:'Projects',activity:'Activity',workflow:'Workflow'})[content.dataset.view];
    const online = content.dataset.available === 'true';
    const pending = Boolean(content.dataset.syncState && content.dataset.syncState !== 'current');
    connection.classList.toggle('offline', !online);
    connection.classList.toggle('waiting', online && pending);
    connection.lastChild.textContent = !online ? ' Source unavailable' : pending ? ' Updates waiting' : ' Live updates';
    error.hidden = true;
    const dialog = workspace.querySelector('.detail-panel');
    if (dialog && focusedDialog !== dialog) {
      returnFocus = document.activeElement;
      dialog.focus({preventScroll:true});
    } else if (!dialog && focusedDialog && returnFocus?.isConnected) returnFocus.focus({preventScroll:true});
    focusedDialog = dialog;
    document.body.classList.toggle('dialog-open', Boolean(dialog));
  }
  async function refresh(el) {
    if (document.hidden) return;
    try {
      await talkDOM.deliver(el, 'get:apply:', ['/api/view/' + location.search, 'morph']);
      sync();
    } catch (e) {
      if (e.name !== 'AbortError') {
        connection.classList.add('offline');
        connection.lastChild.textContent = ' Reconnecting';
        error.hidden = false;
      }
      throw e;
    }
  }
  talkDOM.config.strictApply = true;
  talkDOM.methods['refresh:'] = refresh;
  talkDOM.methods['open:'] = (el, path) => {
    const url = new URL(path, location.origin);
    if (url.origin !== location.origin || url.pathname !== '/') return Promise.reject(new Error('Invalid navigation'));
    clearTimeout(timer);
    if (url.href !== location.href) history.pushState({}, '', url);
    return refresh(el);
  };
  function applyFilters(form) {
    const query = new URLSearchParams(new FormData(form));
    for (const [key,value] of Array.from(query)) if (!value) query.delete(key);
    history.replaceState({}, '', '/?' + query);
    refresh(workspace).catch(() => {});
  }
  document.addEventListener('submit', event => {
    if (event.target.id !== 'filters') return;
    event.preventDefault();clearTimeout(timer);applyFilters(event.target);
  });
  document.addEventListener('input', event => {
    if (event.target.closest('#filters') && event.target.name === 'q') {
      clearTimeout(timer);timer=setTimeout(() => applyFilters(event.target.form),250);
    }
  });
  document.addEventListener('change', event => {
    if (event.target.closest('#filters') && event.target.tagName === 'SELECT') {
      clearTimeout(timer);applyFilters(event.target.form);
    }
  });
  window.addEventListener('popstate', () => refresh(workspace).catch(() => {}));
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(workspace).catch(() => {}); });
  document.addEventListener('keydown', event => {
    const dialog=workspace.querySelector('.detail-panel');
    if (!dialog) return;
    if (event.key === 'Escape') { event.preventDefault();dialog.querySelector('.close-button').click(); }
    if (event.key === 'Tab') {
      const elements=Array.from(dialog.querySelectorAll('a[href],button,input,select,textarea,[tabindex="0"]'));
      const first=elements[0],last=elements.at(-1);
      if (event.shiftKey && (document.activeElement === first || document.activeElement === dialog)) { event.preventDefault();last?.focus(); }
      else if (!event.shiftKey && document.activeElement === last) { event.preventDefault();first?.focus(); }
    }
  });
  sync();
})();
