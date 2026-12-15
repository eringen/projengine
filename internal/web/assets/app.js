/* ProjEngine: TalkDOM owns WebSocket updates and keyed DOM morphs. */
(() => {
  'use strict';
  document.documentElement.classList.add('js');

  const workspace = document.querySelector('#workspace');
  const connection = document.querySelector('#connection');
  const connError = document.querySelector('#connection-error');
  const sessionExpiredBanner = document.querySelector('#session-expired');
  const wsSignal = document.querySelector('#ws-signal');
  const modalHost = document.querySelector('#task-modal-host');
  if (!workspace || !connection) return;

  const TRANSITIONS = {
    inbox: ['ready'],
    ready: ['inbox', 'active'],
    active: ['inbox', 'ready', 'done'],
    done: ['inbox'],
  };
  const SECTIONS = ['Outcome', 'Context', 'Scope', 'Approach', 'Completion checks', 'Handoff', 'Result', 'Evidence'];
  const AREAS = ['code', 'product', 'infra', 'home', 'ops', 'docs', 'research', 'planning'];

  const wsURL = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/ws/?revision=' +
    encodeURIComponent(workspace.querySelector('.workspace-content')?.dataset.revision || '');

  let filterTimer = null;
  let focusedDialog = null;
  let returnFocus = null;
  let wsConnected = false;
  let wsHadOpen = false;
  let authExpired = false;
  let fallbackTimer = null;
  let connectWatchdog = null;
  let pendingRefresh = false;
  let wsRefreshInFlight = false;
  let requestSeq = 0;
  let appliedSeq = 0;
  let isDragging = false;
  let dragTask = null;
  let modalOpen = false;
  let modalDirty = false;
  let modalReturnFocus = null;
  let lastFeedback = null;

  function csrfToken() {
    const meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? meta.getAttribute('content') || '' : '';
  }

  function showFeedback(text, isError) {
    lastFeedback = text ? { text, isError: Boolean(isError) } : null;
    applyFeedback();
  }

  function applyFeedback() {
    const bar = workspace.querySelector('#board-feedback');
    const detailStatus = workspace.querySelector('#detail-status');
    if (bar) {
      if (lastFeedback && lastFeedback.text) {
        bar.textContent = lastFeedback.text;
        bar.classList.toggle('has-error', lastFeedback.isError);
        bar.hidden = false;
      } else {
        bar.textContent = '';
        bar.classList.remove('has-error');
        bar.hidden = true;
      }
    }
    if (detailStatus && lastFeedback && lastFeedback.text) {
      detailStatus.textContent = lastFeedback.text;
      detailStatus.classList.toggle('has-error', lastFeedback.isError);
    }
  }

  function setConnectionStatus(mode, text) {
    connection.classList.toggle('offline', mode === 'offline');
    connection.classList.toggle('waiting', mode === 'waiting');
    connection.lastChild.textContent = ' ' + text;
  }

  function stopFallbackPolling() {
    if (fallbackTimer) {
      clearInterval(fallbackTimer);
      fallbackTimer = null;
    }
  }

  function startFallbackPolling() {
    if (authExpired || wsConnected || fallbackTimer) return;
    fallbackTimer = setInterval(() => {
      if (authExpired || wsConnected || document.hidden) return;
      refresh(workspace, { fromWS: true }).catch(() => {});
    }, 1000);
  }

  function handleAuthExpired() {
    if (authExpired) return;
    authExpired = true;
    cleanStorage(true);
    wsConnected = false;
    stopFallbackPolling();
    if (connectWatchdog) {
      clearTimeout(connectWatchdog);
      connectWatchdog = null;
    }
    if (wsSignal) {
      wsSignal.setAttribute('receiver', 'ws-signal');
    }
    if (window.talkDOM && talkDOM.ws) {
      talkDOM.ws.disconnect(wsURL);
    }
    if (connError) connError.hidden = true;
    if (sessionExpiredBanner) sessionExpiredBanner.hidden = false;
    setConnectionStatus('offline', 'Session expired');
  }

  function sync() {
    const content = workspace.querySelector('.workspace-content');
    if (!content) return;
    if (content.dataset.profile !== document.body.dataset.profile) {
      handleAuthExpired();
      return;
    }
    const section = content.dataset.view === 'list' ? 'board' : content.dataset.view;
    document.querySelectorAll('[data-view][href]').forEach(link => {
      const active = link.dataset.view === section;
      link.classList.toggle('selected', active);
      if (active) link.setAttribute('aria-current', 'page'); else link.removeAttribute('aria-current');
    });
    const heading = content.querySelector('h1[data-heading]');
    if (heading) {
      document.querySelector('#breadcrumb').textContent = heading.dataset.heading;
      document.title = heading.dataset.windowTitle;
    }
    if (!authExpired) {
      const online = content.dataset.available === 'true';
      const pending = Boolean(content.dataset.syncState && content.dataset.syncState !== 'current');
      if (!online) {
        setConnectionStatus('offline', 'Source unavailable');
      } else if (!wsConnected && wsHadOpen) {
        setConnectionStatus('offline', 'Reconnecting');
      } else if (pending) {
        setConnectionStatus('waiting', 'Updates waiting');
      } else {
        setConnectionStatus('live', 'Live updates');
      }
      if (wsConnected && connError) connError.hidden = true;
    }
    applyFeedback();
    syncTree();
    syncPersonal(content);
    syncFollows(content);

    const dialog = workspace.querySelector('.detail-panel');
    if (!modalOpen) {
      if (dialog && focusedDialog !== dialog) {
        returnFocus = document.activeElement;
        dialog.focus({ preventScroll: true });
      } else if (!dialog && focusedDialog && returnFocus?.isConnected) {
        returnFocus.focus({ preventScroll: true });
      }
    }
    focusedDialog = dialog;
    document.body.classList.toggle('dialog-open', Boolean(dialog || modalOpen));
  }

  async function refresh(el, opts = {}) {
    const target = el || workspace;
    const force = Boolean(opts.force);
    const fromWS = Boolean(opts.fromWS);
    if (authExpired) return;
    // The pending search submits a fresh view. An earlier live morph must
    // not replace its value when focus moves to another control.
    if ((document.hidden || filterTimer !== null) && !force) return;
    if ((isDragging || modalDirty) && !force) {
      pendingRefresh = true;
      return;
    }
    if (fromWS && wsRefreshInFlight) {
      pendingRefresh = true;
      return;
    }
    const seq = ++requestSeq;
    if (fromWS) wsRefreshInFlight = true;
    try {
      const requested = location.search;
      const response = await fetch('/api/view/' + requested, {
        credentials: 'same-origin',
        headers: { 'X-Requested-With': 'TalkDOM' },
      });
      if (response.status === 401) {
        handleAuthExpired();
        return;
      }
      if (!response.ok) {
        throw new Error('HTTP ' + response.status);
      }
      const html = await response.text();
      if (authExpired || seq <= appliedSeq || requested !== location.search || filterTimer !== null) return;
      if ((isDragging || modalDirty) && !force) {
        pendingRefresh = true;
        return;
      }
      if (!html.includes('workspace-content')) {
        handleAuthExpired();
        return;
      }
      appliedSeq = seq;
      await talkDOM.deliver(target, 'apply:', [html, 'morph']);
      if (connError && !authExpired) connError.hidden = true;
      sync();
    } catch (e) {
      if (e.name !== 'AbortError' && !authExpired) {
        setConnectionStatus('offline', 'Reconnecting');
        if (connError) connError.hidden = false;
      }
      throw e;
    } finally {
      if (fromWS) wsRefreshInFlight = false;
      if (pendingRefresh && !authExpired && !isDragging && !modalDirty && !wsRefreshInFlight) {
        pendingRefresh = false;
        refresh(workspace, { fromWS: true }).catch(() => {});
      }
    }
  }

  function flushPendingRefresh() {
    if (pendingRefresh && !authExpired && !isDragging && !modalDirty) {
      pendingRefresh = false;
      refresh(workspace, { fromWS: true }).catch(() => {});
    }
  }

  // Configure TalkDOM safely before attaching WebSocket receivers.
  talkDOM.config.strictApply = true;
  talkDOM.config.allowServerTriggers = false;
  talkDOM.methods['refresh:'] = el => refresh(el, { force: true });
  talkDOM.methods['open:'] = (el, path) => {
    const url = new URL(path, location.origin);
    if (url.origin !== location.origin || url.pathname !== '/') {
      return Promise.reject(new Error('Invalid navigation'));
    }
    clearTimeout(filterTimer);
    filterTimer = null;
    if (url.href !== location.href) history.pushState({}, '', url);
    return refresh(el, { force: true });
  };

  // Attach live WebSocket updates via TalkDOM's websocket extension.
  if (wsSignal) {
    wsSignal.addEventListener('talkdom:ws:open', () => {
      if (authExpired) {
        handleAuthExpired();
        return;
      }
      const reconnecting = wsHadOpen;
      wsConnected = true;
      wsHadOpen = true;
      if (connectWatchdog) {
        clearTimeout(connectWatchdog);
        connectWatchdog = null;
      }
      stopFallbackPolling();
      if (connError) connError.hidden = true;
      sync();
      if (reconnecting) {
        refresh(workspace, { fromWS: true }).catch(() => {});
      }
    });

    wsSignal.addEventListener('talkdom:ws:close', event => {
      wsConnected = false;
      const code = event.detail && event.detail.code;
      if (code === 4401 || code === 4403) {
        handleAuthExpired();
        return;
      }
      if (!authExpired) {
        setConnectionStatus('offline', 'Reconnecting');
        if (connError) connError.hidden = false;
        startFallbackPolling();
      }
    });

    wsSignal.addEventListener('talkdom:done', () => {
      if (authExpired) return;
      refresh(workspace, { fromWS: true }).catch(() => {});
    });

    // Fallback watchdog if initial WS upgrade cannot complete.
    connectWatchdog = setTimeout(() => {
      if (!wsConnected && !authExpired) {
        startFallbackPolling();
      }
    }, 3000);

    wsSignal.setAttribute('receiver', 'ws-signal ws: ' + wsURL);
  }

  // Filters & navigation
  const collapsed = new Set();
  let listToolsOpen = false;
  function syncTree() {
    workspace.querySelector('.list-toggle')?.setAttribute('aria-expanded', String(listToolsOpen));
    workspace.querySelectorAll('[data-fold]').forEach(group => {
      group.open = !collapsed.has(group.dataset.fold);
      let hiddenBelow = Infinity;
      group.querySelectorAll('.list-line').forEach(row => {
        const depth = Number(row.dataset.depth);
        row.hidden = depth > hiddenBelow;
        if (row.hidden) return;
        const folded = collapsed.has('task-' + row.dataset.taskId);
        hiddenBelow = folded ? depth : Infinity;
        const toggle = row.querySelector('.tree-toggle');
        if (toggle) {
          toggle.setAttribute('aria-expanded', String(!folded));
          toggle.textContent = folded ? '▸' : '▾';
        }
      });
    });
  }
  workspace.addEventListener('click', event => {
    const options = event.target.closest('.list-toggle');
    if (options) {
      listToolsOpen = !listToolsOpen;
      options.setAttribute('aria-expanded', String(listToolsOpen));
      return;
    }
    const toggle = event.target.closest('.tree-toggle, [data-fold] > summary');
    if (!toggle) return;
    event.preventDefault();
    const key = toggle.parentNode.dataset.fold || 'task-' + toggle.parentNode.dataset.taskId;
    if (collapsed.has(key)) collapsed.delete(key); else collapsed.add(key);
    syncTree();
  });

  function applyFilters() {
    clearTimeout(filterTimer);
    filterTimer = null;
    const form = workspace.querySelector('#filters');
    if (!form) return;
    const query = new URLSearchParams(new FormData(form));
    for (const select of form.querySelectorAll('#project-filter,#owner-filter')) {
      const key = select.selectedOptions[0]?.dataset.param;
      if (key && key !== select.name) {
        query.delete(select.name);
        query.set(key, select.value);
      }
    }
    if (query.get('view')==='following' && new URLSearchParams(location.search).get('unread')==='1') query.set('unread','1');
    const options = document.querySelector('#list-tools');
    if (options) for (const [name,value] of new FormData(options)) query.set(name, value);
    if (query.get('updated') !== 'custom') {query.delete('from'); query.delete('to');}
    for (const [key, value] of Array.from(query)) if (!value) query.delete(key);
    if (query.get('state') === 'claimable') {
      query.delete('state');
      query.set('view', 'board');
      query.set('claimable', '1');
    }
    if (query.get('state')?.startsWith('attention-')) {
      query.set('attention', query.get('state').slice('attention-'.length));
      query.delete('state');
      query.set('view', 'board');
    }
    const qs = query.toString();
    history.replaceState({}, '', qs ? '/?' + qs : '/');
    refresh(workspace, { force: true }).catch(() => {});
  }

  document.addEventListener('submit', event => {
    if (!event.target.matches('#filters,#list-tools')) return;
    event.preventDefault();
    applyFilters();
  });
  document.addEventListener('input', event => {
    if (event.target.closest('#filters') && event.target.name === 'q') {
      clearTimeout(filterTimer);
      filterTimer = setTimeout(applyFilters, 250);
    }
  });
  document.addEventListener('change', event => {
    if ((event.target.closest('#list-tools') && event.target.tagName!=='BUTTON') || (event.target.closest('#filters') && event.target.tagName === 'SELECT')) {
      applyFilters();
    }
  });
  window.addEventListener('popstate', () => refresh(workspace, { force: true }).catch(() => {}));
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && !authExpired) refresh(workspace, { fromWS: true }).catch(() => {});
  });
  window.addEventListener('beforeunload', event => {
    if (modalOpen && modalDirty) {
      event.preventDefault();
      event.returnValue = '';
    }
  });

  // Helper to construct DOM nodes safely without innerHTML.
  function el(tag, attrs, children) {
    const node = document.createElement(tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (v === undefined || v === null || v === false) continue;
        if (k === 'className') node.className = v;
        else if (k === 'text') node.textContent = v;
        else if (k === 'value') node.value = v;
        else if (k === 'checked') node.checked = Boolean(v);
        else if (k === 'selected') node.selected = Boolean(v);
        else if (k === 'disabled') node.disabled = Boolean(v);
        else if (k === 'required') node.required = Boolean(v);
        else if (k.startsWith('on') && typeof v === 'function') node.addEventListener(k.slice(2).toLowerCase(), v);
        else node.setAttribute(k, String(v));
      }
    }
    if (children) {
      for (const child of Array.isArray(children) ? children : [children]) {
        if (child === null || child === undefined || child === false) continue;
        node.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
      }
    }
    return node;
  }

  function closeTaskModal() {
    if (!modalHost) return;
    modalHost.replaceChildren();
    modalOpen = false;
    modalDirty = false;
    document.body.classList.toggle('dialog-open', Boolean(workspace.querySelector('.detail-panel')));
    if (modalReturnFocus && modalReturnFocus.isConnected) {
      modalReturnFocus.focus({ preventScroll: true });
    }
    modalReturnFocus = null;
    flushPendingRefresh();
  }

  async function postForm(url, params) {
    const response = await fetch(url, {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Accept': 'application/json',
        'Content-Type': 'application/x-www-form-urlencoded;charset=UTF-8',
        'X-CSRF-Token': csrfToken(),
      },
      body: params.toString(),
    });
    let payload = null;
    if ((response.headers.get('content-type') || '').includes('application/json')) {
      try { payload = await response.json(); } catch {}
    }
    if (response.status === 401) {
      handleAuthExpired();
    }
    if (!response.ok && payload?.nextStep) payload.error += ' ' + payload.nextStep;
    return { response, payload };
  }

  let manageOpen = false;
  let findFollow = '';
  function filterSubjects(input) {
    const choices = workspace.querySelectorAll('.follow-choice');
    let shown = 0;
    for (const choice of choices) {
      choice.hidden = !choice.querySelector('.subject-link').textContent.toLowerCase().includes(input.value.trim().toLowerCase());
      if (!choice.hidden) shown++;
    }
    workspace.querySelector('[data-no-subjects]').hidden = !choices.length || shown > 0;
  }
  function syncFollows(content) {
    const count = document.getElementById('follow-count');
    const unread = Math.max(0,Number(content.dataset.unread));
    count.textContent = unread;
    count.hidden = !unread;
    const manager = content.querySelector('[data-manage-follows]');
    if (!manager) {
      manageOpen = false;
      findFollow = '';
      return;
    }
    if (manageOpen) manager.open = true;
    const input = manager.querySelector('[data-find-follow]');
    input.value = findFollow;
    filterSubjects(input);
  }
  workspace.addEventListener('input', e => {
    if (e.target.matches('[data-find-follow]')) {
      findFollow = e.target.value;
      filterSubjects(e.target);
    }
  });
  workspace.addEventListener('toggle', e => {
    if (e.target.matches('[data-manage-follows]')) manageOpen = e.target.open;
  },true);
  workspace.addEventListener('submit', e => {
    const select = e.target.querySelector('[data-project-choice]');
    if (select) select.name = select.selectedOptions[0]?.dataset.param || 'project';
  });
  workspace.addEventListener('click', async e => {
    const button = e.target.closest('[data-follow]');
    if (!button || button.disabled) return;
    const subject = button.dataset.follow;
    const follow = button.getAttribute('aria-pressed') === 'true' ? '0' : '1';
    button.disabled = true;
    if (button.closest('[data-manage-follows]')) manageOpen = true;
    try {
      const {response} = await postForm('/api/follows/',new URLSearchParams({subject,follow}));
      if (!response.ok) throw new Error();
      if (!wsConnected) await refresh(workspace,{force:true});
    } catch {
      showFeedback('Could not change this follow. Check your connection and access.',true);
    } finally {
      button.disabled = false;
    }
  });

  // Project directory proposals stay local until reviewed in Git.
  function clearProposal(form) {
    form.querySelector('[data-review-status]').textContent = '';
    form.querySelector('[data-proposal]').hidden = true;
    delete form.preview;
  }
  for (const type of ['input','reset']) workspace.addEventListener(type,event=>{
    const form = event.target.closest('form[data-directory]');
    if (form) clearProposal(form);
  });
  workspace.addEventListener('submit',event=>{
    const form = event.target;
    if (!form.matches('[data-directory]')) return;
    event.preventDefault();
    clearProposal(form);
    const message = form.querySelector('[data-review-status]');
    const selected = Array.from(form.querySelectorAll('input[name=system]:checked'));
    const systems = selected.map(el=>el.value);
    const total = selected.reduce((sum,el)=>sum+Number(el.dataset.total),0);
    const doc = JSON.parse(form.dataset.directory);
    const groups = doc.projects ||= [];
    const target = groups.find(g=>g.id===form.elements.target.value);
    const separate = event.submitter?.value==='separate';
    const name = form.elements.label.value.trim();
    if (!systems.length) {
      message.textContent = 'Select at least one system to preview.';
      return;
    }
    if (systems.some(id=>groups.some(g=>g.id===id || g.systems.includes(id)) || !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(id))) {
      message.textContent = 'A system has a conflicting ID. Review the directory in Git.';
      return;
    }
    if (separate) {
      for (const id of systems) groups.push({id,name:id,systems:[id]});
    } else if (target) {
      target.systems.push(...systems);
    } else {
      if (!name || new TextEncoder().encode(name).length>160) {
        message.textContent = 'Choose an existing group or enter a short display name.';
        return;
      }
      if (groups.some(g=>g.name.toLowerCase()===name.toLowerCase())) {
        message.textContent = 'That name exists. Choose the existing group above.';
        return;
      }
      groups.push({id:systems[0],name,systems});
    }
    form.preview = JSON.stringify(doc,null,2)+'\n';
    message.textContent = (separate?'Keep separate':(target?.name||name))+' · '+systems.join(', ')+' · '+total+' selected tasks';
    form.querySelector('[data-proposal]').hidden = false;
  });
  workspace.addEventListener('click',event=>{
    const form = event.target.closest('[data-download-directory]')?.form;
    if (!form?.preview) return;
    const url = URL.createObjectURL(new Blob([form.preview],{type:'application/json'}));
    el('a',{href:url,download:'projengine.json'}).click();
    setTimeout(()=>URL.revokeObjectURL(url),1000);
  });

  function editorChoices() {
    return JSON.parse(workspace.querySelector('.workspace-content').dataset.editor);
  }

  function buildProjectField(projects, currentValue, isAdmin, inputId) {
    const choices = editorChoices().Projects || [];
    const names = new Map(choices.map(p=>[p.ID,p]));
    const ids = [...new Set([...projects,...names.keys(),currentValue].filter(v=>v && v!=='*'))];
    const label = id => names.get(id)?.Label && names.get(id).Label!==id ? names.get(id).Label+' · '+id : id;
    if (!isAdmin && !projects.includes('*')) {
      return el('select',{id:inputId,name:'system',required:true},[
        ...(!currentValue?[el('option',{value:'',text:'Choose project'})]:[]),
        ...ids.map(id=>el('option',{value:id,text:label(id),selected:id===currentValue})),
      ]);
    }

    const listId = inputId+'-list';
    const datalist = el('datalist',{id:listId},ids.map(id=>el('option',{value:id,label:label(id)})));
    const input = el('input',{id:inputId,name:'system',type:'text',required:true,value:currentValue,
      placeholder:'Find a project or enter a new ID',list:listId,autocomplete:'off'});
    const note = el('small',{className:'project-advice','aria-live':'polite'});
    const confirm = el('input',{type:'checkbox',value:'1',name:'new_project'});
    const consent = el('label',{className:'draft-option'},[confirm,'Create a separate project']);
    const normalize = value=>value.trim().toLowerCase().replace(/[ _-]/g,'');
    function suggest() {
      const value = input.value.trim();
      const key = normalize(value);
      const matches = choices.filter(p=>[p.ID,p.Label,p.Group,...(p.Aliases||[])].some(v=>v && normalize(v)===key));
      const existing = ids.includes(value);
      const unknown = value && !existing && !matches.length;
      confirm.checked = false;
      confirm.disabled = !unknown;
      confirm.required = Boolean(unknown);
      consent.hidden = !unknown;
      note.replaceChildren();
      if (existing) {
        if (label(value)!==value) note.textContent = label(value);
        return;
      }
      if (!key) return;
      const similar = matches.length ? matches : choices.filter(p=>[p.ID,p.Label,p.Group,...(p.Aliases||[])]
        .some(v=>v && (normalize(v).includes(key)||key.includes(normalize(v)))));
      if (similar.length) {
        note.append('Use existing ');
        for (const p of similar.slice(0,5)) {
          note.append(el('button',{type:'button',className:'text-link',text:label(p.ID),onClick:()=>{
            input.value=p.ID;
            input.dispatchEvent(new Event('input',{bubbles:true}));
            input.focus();
          }}));
        }
      } else if (unknown) note.textContent='New ID · lowercase letters, numbers and hyphens';
    }
    input.addEventListener('input',suggest);
    suggest();
    return el('div',{className:'field-control'},[input,datalist,note,consent]);
  }

  function projectControl(id,field) {
    return el('div',{className:'project-control'},[el('label',{for:id,text:'Project / system'}),field]);
  }

  function buildAreaField(currentValue, inputId) {
    const listId = inputId + '-list';
    const suggestions = AREAS.slice();
    if (currentValue && !suggestions.includes(currentValue)) {
      suggestions.unshift(currentValue);
    }
    const datalist = el('datalist', { id: listId }, suggestions.map(a => el('option', { value: a })));
    const input = el('input', {
      id: inputId, name: 'area', type: 'text', required: true,
      value: currentValue || '', placeholder: 'code',
      list: listId, autocomplete: 'off',
    });
    return { field: el('div', { className: 'field-control' }, [input, datalist]), input };
  }

  function taskMetadata(task = {}) {
    const fields = [
      ['priority', 'Priority', ['normal', 'low', 'high', 'urgent']],
      ['mode', 'Work mode', ['execute', 'plan', 'research']],
      ['parent', 'Parent task ID'],
      ['tags', 'Tags', null, 'docs, design'],
      ['blocked_by', 'Prerequisite IDs', null, 'task-a, task-b'],
      ['unblock_owner', 'Waiting on', null, 'Account username'],
      ['unblock_action', 'Requested action', null, 'What should they do?'],
      ['blocked_reason', 'Reason for the wait'],
      ['blocked_since', 'Waiting since'],
    ];
    const controls = fields.map(([name, label, options, placeholder]) => {
      const value = Array.isArray(task[name]) ? task[name].join(', ') : task[name] || '';
      const props = { id: 'metadata-' + name, name, 'data-original': value, placeholder };
      const control = options
        ? el('select', props, ['', ...options].map(v => el('option', { value: v, selected: v === value, text: v || 'Unset' })))
        : name === 'unblock_action'
          ? el('textarea', { ...props, rows: 2, value, maxlength: 2000 })
          : el('input', { ...props, type: name === 'blocked_since' ? 'date' : 'text', value });
      return el('label', { for: props.id }, [el('span', { text: label }), control]);
    });
    const clear = el('button', { type: 'button', className: 'secondary-button', text: 'Clear manual wait', onClick: () => {
      for (const name of ['unblock_owner', 'unblock_action', 'blocked_reason', 'blocked_since']) {
        document.getElementById('metadata-' + name).value = '';
      }
      modalDirty = true;
    }});
    const details = el('details', { className: 'metadata-fields', open: !!(task.unblock_owner || task.blocked_by?.length) }, [
      el('summary', { text: 'Priority, links and waits' }),
      el('p', { className: 'muted', text: 'Use IDs from this project. A manual wait needs both a username and a requested action.' }),
      el('div', { className: 'task-form-grid' }, [...controls, clear]),
    ]);
    details.addEventListener('change', () => { modalDirty = true; });
    return details;
  }

  async function offerTemplates(form) {
    let templates;
    try {
      const response=await fetch('/api/templates/',{credentials:'same-origin'});
      if (!response.ok) return;
      templates=await response.json();
    } catch {return;}
    if (!form.isConnected || !Object.keys(templates).length) return;
    const select=el('select',{'aria-label':'Task template'},[
      el('option',{value:'',text:'Choose a template…'}),
      ...Object.keys(templates).map(name=>el('option',{value:name,text:name}))
    ]);
    const inputs=el('div',{className:'tools'});
    const control=el('div',{},[el('label',{},['Template',select]),inputs]);
    form.querySelector('.task-form-grid').after(control);
    select.addEventListener('change',()=>{
      inputs.replaceChildren();
      if (!select.value) return;
      const sections=templates[select.value];
      const pattern=/\{\{([A-Za-z][A-Za-z0-9_]*)\}\}/g;
      const variables=new Map();
      for (const text of Object.values(sections)) for (const [,key] of text.matchAll(pattern)) {
        if (key==='date' || variables.has(key)) continue;
        const input=el('input',{type:'text',maxlength:200});
        variables.set(key,input);
        inputs.append(el('label',{},[key,input]));
      }
      inputs.append(el('button',{type:'button',className:'secondary-button',text:'Apply template',onClick:()=>{
        for (const input of variables.values()) if (!input.value.trim()) {input.focus();return;}
        const fields=Object.entries(sections).filter(([key,value])=>value && form.elements['section_'+key]);
        if (fields.some(([key])=>form.elements['section_'+key].value.trim()) && !confirm('Replace the matching section text with the template?')) return;
        const today=new Date();
        const date=new Date(today.getTime()-today.getTimezoneOffset()*60000).toISOString().slice(0,10);
        for (const [key,value] of fields) {
          const field=form.elements['section_'+key];
          field.value=value.replace(pattern,(_,k)=>k==='date'?date:variables.get(k).value);
          field.dispatchEvent(new Event('input',{bubbles:true}));
        }
      }}));
    });
  }

  async function openCreateModal() {
    if (!modalHost || modalOpen || authExpired) return;
    // Recheck live edit access before restoring private create text.
    if (stored('trusted',false) && stored('draft:new',null)) {
      try {await refresh(workspace,{force:true});} catch {return;}
      if (authExpired || modalOpen || !workspace.querySelector('[data-open-create]')) return;
    }
    const content = workspace.querySelector('.workspace-content');
    const isAdmin = content && content.dataset.isAdmin === 'true';
    const projects = (content?.dataset.editableProjects || '').split(',').filter(Boolean);
    const defaults = stored('defaults',{});
    const params = new URLSearchParams(location.search);
    const group = params.get('collection');
    const members = (editorChoices().Projects||[]).filter(p=>group && p.Group===group);
    const selected = params.get('project');
    const defaultProject = group ? (members.find(p=>p.Default)?.ID || (members.length===1 ? members[0].ID : ''))
      : selected ? (projects.includes(selected)?selected:'')
      : projects.includes(defaults.system) ? defaults.system : projects.length===1 ? projects[0] : '';

    modalReturnFocus = document.activeElement;
    modalOpen = true;
    modalDirty = false;
    document.body.classList.add('dialog-open');

    const statusBox = el('div', { className: 'save-status', role: 'status', 'aria-live': 'polite' });
    const titleInput = el('input', { id: 'create-task-title', name: 'title', type: 'text', required: true, placeholder: 'Short imperative title' });
    const { field: areaField } = buildAreaField(defaults.area || 'code', 'create-task-area');
    const projectField = buildProjectField(projects, defaultProject, isAdmin, 'create-task-system');

    const sectionFields = SECTIONS.map(name => {
      const id = 'create-sec-' + name.toLowerCase().replace(/\s+/g, '-');
      return el('label', { className: 'task-section-field', for: id }, [
        el('span', { text: name }),
        el('textarea', { id, name: 'section_' + name, rows: 3, placeholder: name + '…' }),
      ]);
    });

    const submitBtn = el('button', { type: 'submit', className: 'primary-button', text: 'Create task' });
    const cancelBtn = el('button', { type: 'button', className: 'secondary-button', text: 'Cancel', onClick: closeTaskModal });

    const form = el('form', { className: 'task-modal-form', id: 'create-task-form' }, [
      el('div', { className: 'task-form-grid' }, [
        el('label', { className: 'task-field-full', for: 'create-task-title' }, [el('span', { text: 'Title' }), titleInput]),
        projectControl('create-task-system',projectField),
        el('label', { for: 'create-task-area' }, [el('span', { text: 'Area' }), areaField]),
      ]),
      taskMetadata(),
      ...sectionFields,
      statusBox,
      el('div', { className: 'task-modal-actions' }, [cancelBtn, submitBtn]),
    ]);

    const saved = enableDrafts(form,'new',projects,isAdmin || projects.includes('*'));
    form.addEventListener('submit', async event => {
      event.preventDefault();
      submitBtn.disabled = true;
      statusBox.classList.remove('has-error');
      statusBox.textContent = 'Creating task…';
      try {
        const params = new URLSearchParams(new FormData(form));
        const { response, payload } = await postForm('/api/tasks/', params);
        if (!response.ok) {
          statusBox.classList.add('has-error');
          statusBox.textContent = payload?.error || (response.status === 401
            ? 'Session expired. Sign in again in another tab; your draft is kept.'
            : 'Could not create task.');
          submitBtn.disabled = false;
          return;
        }
        saved();
        closeTaskModal();
        showSaveResult(payload, 'Created task ' + payload.id + ' in inbox.');
        refresh(workspace, { force: true }).catch(() => {});
      } catch {
        statusBox.classList.add('has-error');
        statusBox.textContent = 'Cannot reach the server. Your draft is kept.';
        submitBtn.disabled = false;
      }
    });

    const dialog = el('section', {
      className: 'task-modal', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'task-modal-title', tabindex: '-1',
    }, [
      el('header', { className: 'task-modal-header' }, [
        el('div', {}, [
          el('p', { className: 'eyebrow', text: 'NEW TASK · INBOX' }),
          el('h2', { id: 'task-modal-title', text: 'Create a task' }),
        ]),
        el('button', { type: 'button', className: 'close-button', 'aria-label': 'Close create task dialog', text: '×', onClick: closeTaskModal }),
      ]),
      form,
    ]);

    const overlay = el('div', { className: 'task-modal-overlay' }, [
      el('div', { className: 'task-modal-backdrop', onClick: () => { if (!modalDirty) closeTaskModal(); } }),
      dialog,
    ]);

    modalHost.replaceChildren(overlay);
    offerTemplates(form);
    titleInput.focus({ preventScroll: true });
  }

  async function openEditModal(taskID, options = {}) {
    if (!modalHost || !taskID || authExpired) return;
    modalReturnFocus = document.activeElement;
    modalOpen = true;
    modalDirty = false;
    document.body.classList.add('dialog-open');

    const loadingDialog = el('section', { className: 'task-modal', role: 'dialog', 'aria-modal': 'true', tabindex: '-1' }, [
      el('p', { className: 'intro', text: 'Loading task…' }),
    ]);
    modalHost.replaceChildren(el('div', { className: 'task-modal-overlay' }, [
      el('div', { className: 'task-modal-backdrop', onClick: closeTaskModal }),
      loadingDialog,
    ]));

    let data;
    try {
      const resp = await fetch('/api/tasks/?id=' + encodeURIComponent(taskID), { credentials: 'same-origin' });
      if (resp.status === 401) {
        closeTaskModal();
        handleAuthExpired();
        return;
      }
      data = await resp.json();
      if (!resp.ok) {
        closeTaskModal();
        showFeedback(data?.error || 'Could not load task for editing.', true);
        return;
      }
      if (data.profile !== document.body.dataset.profile) {
        closeTaskModal();
        handleAuthExpired();
        return;
      }
      if (!data.canEdit) {
        closeTaskModal();
        showFeedback(options.notice || 'You do not have permission to edit this task.', true);
        return;
      }
    } catch {
      closeTaskModal();
      showFeedback('Could not reach the server to load this task.', true);
      return;
    }

    const task = data.task;
    const raw = data.rawSections || {};
    const targetState = options.targetState || data.state;
    const stateOptions = [data.state, ...(data.allowedTransitions || [])];
    const projects = data.editableProjects || [task.system];

    const statusBox = el('div', {
      className: 'save-status' + (options.notice ? ' has-error' : ''),
      role: 'status', 'aria-live': 'polite',
      text: options.notice || '',
    });

    const origTitle = task.title || '';
    const origArea = task.area || '';
    const origSystem = task.system || '';
    const origOwner = task.owner || '';

    const titleInput = el('input', { id: 'edit-task-title', name: 'title', type: 'text', required: true, value: origTitle });
    const { field: areaField, input: areaInput } = buildAreaField(origArea, 'edit-task-area');
    const projectField = buildProjectField(projects, origSystem, Boolean(data.isAdmin), 'edit-task-system');
    const stateSelect = el('select', { id: 'edit-task-state', name: 'target_state', disabled: !data.canMove },
      stateOptions.map(st => el('option', { value: st, text: st, selected: st === targetState }))
    );
    const ownerDefault = targetState === data.state ? origOwner : targetState === 'ready' || targetState === 'inbox' ? '' :
      (targetState === 'active' && !origOwner) ? (data.actor || '') : origOwner;
    const ownerInput = el('input', {
      id: 'edit-task-owner', name: 'owner', type: 'text', value: ownerDefault,
      placeholder: 'Unassigned', list: 'eligible-owners', autocomplete:'off',
      disabled: !data.canTransferOwner,
    });

    const ownerField = el('div',{className:'project-control'},[
      el('label',{for:'edit-task-owner',text:'Assignee'}),ownerInput,
      el('datalist',{id:'eligible-owners'},(editorChoices().Users||[]).map(u=>el('option',{value:u.ID,label:u.Label}))),
    ]);
    if (data.canTransferOwner) ownerField.append(el('button',{type:'button',className:'text-link',text:'Assign to me',onClick:()=>{
      ownerInput.value=data.actor;
      ownerInput.dispatchEvent(new Event('input',{bubbles:true}));
    }}));
    stateSelect.addEventListener('change', () => {
      modalDirty = true;
      if (stateSelect.value === 'ready' || stateSelect.value === 'inbox') ownerInput.value = '';
      if (stateSelect.value === 'active' && !ownerInput.value.trim()) {
        ownerInput.value = data.actor || '';
      }
    });

    const sectionInputs = {};
    const sectionFields = SECTIONS.map(name => {
      const id = 'edit-sec-' + name.toLowerCase().replace(/\s+/g, '-');
      const textarea = el('textarea', { id, name: 'section_' + name, rows: 3 });
      textarea.value = raw[name] || '';
      sectionInputs[name] = textarea;
      return el('label', { className: 'task-section-field', for: id }, [
        el('span', { text: name }),
        textarea,
      ]);
    });

    const submitBtn = el('button', { type: 'submit', className: 'primary-button', text: options.handoff ? 'Save handoff and release claim' : 'Save task' });
    const reloadBtn = el('button', {
      type: 'button', className: 'secondary-button', text: 'Reload latest', hidden: true,
      onClick: () => openEditModal(taskID),
    });
    const cancelBtn = el('button', { type: 'button', className: 'secondary-button', text: 'Cancel', onClick: closeTaskModal });

    const form = el('form', { className: 'task-modal-form', id: 'edit-task-form' }, [
      el('input', { type: 'hidden', name: 'id', value: task.id }),
      el('input', { type: 'hidden', name: 'expected_state', value: data.state }),
      el('input', { type: 'hidden', name: 'expected_revision', value: data.revision }),
      el('div', { className: 'task-form-grid' }, [
        el('label', { className: 'task-field-full', for: 'edit-task-title' }, [el('span', { text: 'Title' }), titleInput]),
        projectControl('edit-task-system',projectField),
        el('label', { for: 'edit-task-area' }, [el('span', { text: 'Area' }), areaField]),
        el('label', { for: 'edit-task-state' }, [el('span', { text: 'State' }), stateSelect]),
        ownerField,
      ]),
      taskMetadata(task),
      ...sectionFields,
      statusBox,
      el('div', { className: 'task-modal-actions' }, [reloadBtn, cancelBtn, submitBtn]),
    ]);

    if (options.targetState && options.targetState !== data.state) {
      modalDirty = true;
    }
    const saved = enableDrafts(form,[task.id,data.state,data.revision,options.targetState || 'edit'].join(':'),projects,data.isAdmin || projects.includes('*'));
    form.addEventListener('submit', async event => {
      event.preventDefault();
      submitBtn.disabled = true;
      reloadBtn.hidden = true;
      statusBox.classList.remove('has-error');
      statusBox.textContent = 'Saving changes…';
      try {
        const params = new URLSearchParams();
        params.set('id', task.id);
        for (const field of form.querySelectorAll('[data-original]')) {
          if (field.value !== field.dataset.original) params.set(field.name, field.value);
        }
        params.set('expected_state', data.state);
        params.set('expected_revision', data.revision);
        params.set('target_state', stateSelect.disabled ? data.state : stateSelect.value);
        if (titleInput.value !== origTitle) {
          params.set('title', titleInput.value);
        }
        if (areaInput.value !== origArea) {
          params.set('area', areaInput.value);
        }
        const sysEl = form.elements.system;
        if (sysEl && sysEl.value !== origSystem) {
          params.set('system', sysEl.value);
          if (form.elements.new_project?.checked) params.set('new_project','1');
        }
        if (!ownerInput.disabled && ownerInput.value !== origOwner) {
          params.set('owner', ownerInput.value);
        }
        for (const name of SECTIONS) {
          const val = sectionInputs[name].value;
          if (val !== (raw[name] || '')) {
            params.set('section_' + name, val);
          }
        }
        const { response, payload } = await postForm('/api/tasks/edit/', params);
        if (!response.ok) {
          statusBox.classList.add('has-error');
          statusBox.textContent = payload?.error || (response.status === 401
            ? 'Session expired. Sign in again in another tab; your draft is kept.'
            : 'Save failed. Your draft is kept.');
          if (response.status === 409) reloadBtn.hidden = false;
          submitBtn.disabled = false;
          return;
        }
        saved();
        closeTaskModal();
        showSaveResult(payload, 'Saved task ' + payload.id + '.');
        refresh(workspace, { force: true }).catch(() => {});
      } catch {
        statusBox.classList.add('has-error');
        statusBox.textContent = 'Cannot reach the server. Your draft is kept.';
        submitBtn.disabled = false;
      }
    });

    const dialog = el('section', {
      className: 'task-modal', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'task-modal-title', tabindex: '-1',
    }, [
      el('header', { className: 'task-modal-header' }, [
        el('div', {}, [
          el('p', { className: 'eyebrow', text: 'EDIT TASK · ' + task.id }),
          el('h2', { id: 'task-modal-title', text: task.title || task.id }),
        ]),
        el('button', { type: 'button', className: 'close-button', 'aria-label': 'Close edit task dialog', text: '×', onClick: closeTaskModal }),
      ]),
      form,
    ]);

    const overlay = el('div', { className: 'task-modal-overlay' }, [
      el('div', { className: 'task-modal-backdrop', onClick: () => { if (!modalDirty) closeTaskModal(); } }),
      dialog,
    ]);

    modalHost.replaceChildren(overlay);
    if (options.handoff) {
      sectionInputs.Handoff.focus();
      sectionInputs.Handoff.scrollIntoView({block: 'center'});
    } else {
      titleInput.focus({ preventScroll: true });
    }
  }

  function showSaveResult(payload, message) {
    if (payload.publishWarning) {
      showFeedback(payload.publishWarning, true);
      return;
    }
    showFeedback(message + (payload.commit ? ' Published.' : ''), false);
  }

  async function performMove(task, targetState) {
    if (!task || !task.id || !targetState || task.state === targetState) return;
    const params = new URLSearchParams({
      id: task.id,
      expected_state: task.state,
      expected_revision: task.revision,
      target_state: targetState,
    });
    showFeedback('Moving ' + task.id + ' to ' + targetState + '…', false);
    try {
      const { response, payload } = await postForm('/api/tasks/move/', params);
      if (response.status === 422) {
        showFeedback(payload?.error || 'Complete required fields before moving this task.', true);
        openEditModal(task.id, { targetState, notice: payload?.error || 'Complete required fields to move to ' + targetState + '.' });
        return;
      }
      if (!response.ok) {
        showFeedback(payload?.error || 'Could not move task.', true);
        if (response.status === 409) refresh(workspace, { force: true }).catch(() => {});
        return;
      }
      showSaveResult(payload, 'Moved ' + task.id + ' to ' + targetState + '.');
      refresh(workspace, { force: true }).catch(() => {});
    } catch {
      showFeedback('Cannot reach the server to move this task.', true);
    }
  }

  async function performPublish(button) {
    if (button) button.disabled = true;
    showFeedback('Publishing local task changes…', false);
    try {
      const { response, payload } = await postForm('/api/publish/', new URLSearchParams());
      if (!response.ok) {
        if (button) button.disabled = false;
        showFeedback(payload?.error || 'Publish failed.', true);
        return;
      }
      const shortSha = (payload?.commit || '').slice(0, 7);
      showFeedback('Published task changes' + (shortSha ? ' (' + shortSha + ')' : '') + '.', false);
      refresh(workspace, { force: true }).catch(() => {});
    } catch {
      if (button) button.disabled = false;
      showFeedback('Cannot reach the server to publish changes.', true);
    }
  }

  // Drag-and-drop card moves on the task board.
  function clearDragState(flush) {
    isDragging = false;
    dragTask = null;
    workspace.querySelectorAll('.task-card.dragging').forEach(el => el.classList.remove('dragging'));
    workspace.querySelectorAll('.column.drop-valid, .column.drop-over').forEach(el => {
      el.classList.remove('drop-valid', 'drop-over');
    });
    if (flush) flushPendingRefresh();
  }

  workspace.addEventListener('dragstart', event => {
    const card = event.target.closest('.task-card[draggable="true"]');
    if (!card || !card.closest('.board')) return;
    isDragging = true;
    dragTask = {
      id: card.dataset.taskId || '',
      state: card.dataset.taskState || '',
      revision: card.dataset.taskRevision || '',
      system: card.dataset.taskSystem || '',
      owner: card.dataset.taskOwner || '',
    };
    card.classList.add('dragging');
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = 'move';
      event.dataTransfer.setData('text/plain', dragTask.id);
    }
    const valid = TRANSITIONS[dragTask.state] || [];
    workspace.querySelectorAll('.column[data-column-state]').forEach(col => {
      if (valid.includes(col.dataset.columnState)) {
        col.classList.add('drop-valid');
      }
    });
  });

  workspace.addEventListener('dragover', event => {
    if (!dragTask) return;
    const col = event.target.closest('.column[data-column-state]');
    if (!col) return;
    const valid = TRANSITIONS[dragTask.state] || [];
    if (!valid.includes(col.dataset.columnState)) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    col.classList.add('drop-over');
  });

  workspace.addEventListener('dragleave', event => {
    const col = event.target.closest('.column[data-column-state]');
    if (!col) return;
    if (!col.contains(event.relatedTarget)) {
      col.classList.remove('drop-over');
    }
  });

  workspace.addEventListener('drop', event => {
    if (!dragTask) return;
    const col = event.target.closest('.column[data-column-state]');
    if (!col) return;
    const valid = TRANSITIONS[dragTask.state] || [];
    const targetState = col.dataset.columnState;
    if (!valid.includes(targetState)) return;
    event.preventDefault();
    const task = dragTask;
    clearDragState(false);
    performMove(task, targetState);
  });

  workspace.addEventListener('dragend', () => {
    if (isDragging) clearDragState(true);
  });

  // Delegated clicks for Create, Edit, Quick Move, Publish.
  document.addEventListener('click', event => {
    const createBtn = event.target.closest('[data-open-create]');
    if (createBtn) {
      event.preventDefault();
      openCreateModal();
      return;
    }
    const release = event.target.closest('[data-release-edit]');
    if (release) {
      openEditModal(release.dataset.releaseEdit, { targetState: 'ready', handoff: true });
      return;
    }
    const editBtn = event.target.closest('[data-open-edit]');
    if (editBtn) {
      event.preventDefault();
      openEditModal(editBtn.dataset.openEdit);
      return;
    }
    const moveBtn = event.target.closest('[data-quick-move]');
    if (moveBtn) {
      event.preventDefault();
      performMove({
        id: moveBtn.dataset.taskId || '',
        state: moveBtn.dataset.taskState || '',
        revision: moveBtn.dataset.taskRevision || '',
      }, moveBtn.dataset.quickMove);
      return;
    }
    const pubBtn = event.target.closest('[data-publish-tasks]');
    if (pubBtn) {
      event.preventDefault();
      performPublish(pubBtn);
    }
  });

  // Keyboard navigation & focus trapping for task modal and detail dialog.
  document.addEventListener('keydown', event => {
    const activeModal = modalOpen && modalHost ? modalHost.querySelector('.task-modal') : null;
    if (activeModal) {
      if (event.key === 'Escape') {
        event.preventDefault();
        closeTaskModal();
        return;
      }
      if (event.key === 'Tab') {
        const elements = Array.from(activeModal.querySelectorAll('a[href],button:not([disabled]),input:not([disabled]):not([type="hidden"]),select:not([disabled]),textarea:not([disabled]),[tabindex="0"]'));
        const first = elements[0], last = elements.at(-1);
        if (event.shiftKey && (document.activeElement === first || document.activeElement === activeModal)) {
          event.preventDefault(); last?.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
          event.preventDefault(); first?.focus();
        }
      }
      return;
    }
    const dialog = workspace.querySelector('.detail-panel');
    if (!dialog) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      dialog.querySelector('.close-button')?.click();
    }
    if (event.key === 'Tab') {
      const elements = Array.from(dialog.querySelectorAll('a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex="0"]'));
      const first = elements[0], last = elements.at(-1);
      if (event.shiftKey && (document.activeElement === first || document.activeElement === dialog)) {
        event.preventDefault(); last?.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault(); first?.focus();
      }
    }
  });

  const scope = 'projengine:' + document.body.dataset.profile + ':';
  function stored(name, fallback) {
    try {return JSON.parse(localStorage.getItem(scope+name)) ?? fallback;} catch {return fallback;}
  }
  function remember(name, value) {
    try {
      if (value == null) localStorage.removeItem(scope+name);
      else localStorage.setItem(scope+name,JSON.stringify(value));
      return true;
    } catch {return false;}
  }
  function cleanStorage(all=false) {
    try {
      for (const key of Object.keys(localStorage)) {
        if (!key.startsWith(scope)) continue;
        const name = key.slice(scope.length);
        if (all || (name.startsWith('draft:') && !(stored(name,{}).expires > Date.now()))) remember(name,null);
      }
    } catch {}
  }
  cleanStorage();
  let opened = '';
  function syncPersonal(content) {
    document.querySelector('#waiting-count').textContent=content.dataset.waiting;
    const tasks = new Map(visibleTasks().map(([id,title])=>[id,title]));
    const detail = workspace.querySelector('.detail-panel');
    const id = detail?.dataset.taskId;
    let recent = stored('recent',[]);
    recent = Array.isArray(recent) ? recent.filter(item=>tasks.has(item)) : [];
    if (id) {
      recent = [id,...recent.filter(item=>item!==id)].slice(0,5);
      const version = detail.dataset.taskState+':'+detail.dataset.taskRevision;
      if (opened !== id+version) {
        opened = id+version;
        postForm('/api/opened/', new URLSearchParams({id,version})).then(({response})=>{
          if (!response.ok) opened='';
        }).catch(()=>{opened='';});
      }
      workspace.querySelectorAll('[data-task-id="'+CSS.escape(id)+'"] .unread').forEach(dot=>dot.remove());
    } else opened='';
    const box = document.querySelector('#recent-tasks');
    box.replaceChildren();
    if (recent.length) box.append(el('p',{className:'nav-label',text:'RECENT'}));
    for (const item of recent) {
      const path='/?view=board&task='+encodeURIComponent(item);
      box.append(el('a',{href:path,text:tasks.get(item),onClick:e=>{
        if (!e.metaKey && !e.ctrlKey) {e.preventDefault();go(path);}
      }}));
    }
    remember('recent',recent);
  }

  function enableDrafts(form, base, projects, allowAny) {
    const key='draft:'+base;
    const trusted=el('input',{type:'checkbox',checked:stored('trusted',false),'data-recover':'true'});
    const label=el('label',{className:'draft-option'},[trusted,'Recover drafts on this device for 24 hours']);
    form.prepend(label);
    const cancel=form.querySelector('.task-modal-actions button[type=button]:not([hidden])');
    cancel?.addEventListener('click',()=>remember(key,null));
    const fields=Array.from(form.elements).filter(f=>f.name && !f.disabled && f.type!=='hidden');
    function persist(){
      if (!trusted.checked || authExpired || !stored('trusted',false)) return;
      const values=Object.fromEntries(fields.map(f=>[f.name,f.value]));
      if (!remember(key,{values,expires:Date.now()+86400000})) {
        trusted.checked=false;
        label.append(' · Storage unavailable');
      }
    }
    trusted.addEventListener('change',()=>{
      remember('trusted',trusted.checked);
      if (trusted.checked) persist();
      else {
        try {
          for (const k of Object.keys(localStorage)) if (k.startsWith(scope+'draft:')) localStorage.removeItem(k);
        } catch {}
      }
    });
    const draft=stored(key,null);
    if (trusted.checked && draft?.expires>Date.now() && draft.values && (allowAny || projects.includes(draft.values.system))) {
      for (const f of fields) if (typeof draft.values[f.name]==='string') f.value=draft.values[f.name];
      form.elements.system?.dispatchEvent(new Event('input'));
      label.append(' · Draft restored');
      modalDirty=true;
    } else remember(key,null);
    form.addEventListener('input',event=>{if (event.target!==trusted) {modalDirty=true;persist();}});
    form.addEventListener('change',persist);
    return () => {
      remember(key,null);
      if (base==='new') remember('defaults',{system:form.elements.system.value,area:form.elements.area.value});
    };
  }

  document.addEventListener('submit', async event=>{
    const form=event.target;
    if (!form.matches('[data-key-form]')) return;
    event.preventDefault();
    const button=form.querySelector('button');
    button.disabled=true;
    try {
      const {response,payload}=await postForm('/api/keys/',new URLSearchParams(new FormData(form)));
      if (!response.ok) {showFeedback(payload?.error || 'Token request failed.',true);return;}
      if (payload.token) {
        const dialog=el('dialog',{className:'commands','aria-label':'New API token'});
        dialog.append(el('section',{},[
          el('h2',{text:'Copy your token now'}),
          el('p',{text:'It will only be displayed once. Keep it private.'}),
          el('input',{type:'text',readonly:'readonly',value:payload.token,'aria-label':'Token',autocomplete:'off'}),
          el('button',{type:'button',className:'secondary-button',text:'Close',onClick:()=>dialog.close()})
        ]));
        dialog.addEventListener('close',()=>dialog.remove());
        document.body.append(dialog);
        dialog.showModal();
        dialog.querySelector('input').select();
      } else showFeedback('Token revoked.',false);
      await refresh(workspace,{force:true});
    } catch {showFeedback('Check token status before retrying.',true);}
    finally {button.disabled=false;}
  });

  function rank(value, query) {
    const text = value.toLowerCase();
    if (text === query) return 0;
    if (text.startsWith(query)) return 1;
    if (text.includes(query)) return 2;
    let pos = -1;
    for (const char of query) {
      pos = text.indexOf(char, pos + 1);
      if (pos < 0) return Infinity;
    }
    return 3;
  }

  function go(path) {
    talkDOM.methods['open:'](workspace, path).catch(() => {});
  }

  function commands(help = false) {
    if (modalOpen || authExpired || document.querySelector('dialog[open],.detail-panel')) return;
    const dialog = el('dialog', {className:'commands', 'aria-label':help ? 'Keyboard shortcuts' : 'Commands'});
    dialog.addEventListener('close', () => dialog.remove());
    dialog.addEventListener('click', e => {if (e.target === dialog) dialog.close();});
    const box = el('section');
    dialog.append(box);
    document.body.append(dialog);
    if (help) {
      box.append(el('h2',{text:'Keyboard shortcuts'}));
      for (const [key,label] of [['⌘ K / Ctrl K','Find a task, project or command'],['C','New task'],['/','Search tasks'],['?','Keyboard shortcuts'],['Esc','Close']]) {
        box.append(el('p',{},[el('kbd',{text:key}),label]));
      }
      box.append(el('button',{className:'secondary-button',text:'Close',onClick:()=>dialog.close()}));
      dialog.showModal();
      return;
    }
    const input = el('input',{type:'search',placeholder:'Jump to a task, project or command…','aria-label':'Find command',autocomplete:'off'});
    const list = el('div', {className:'command-list'});
    box.append(input,list);
    const items = [];
    const add = (kind,label,run,id='') => items.push({kind,label,run,id});
    for (const [label,path] of Object.entries({
      Overview:'/', Following:'/?view=following', 'Task board':'/?view=board', 'Task list':'/?view=list', Projects:'/?view=projects',
      Attention:'/?view=board&attention=all', 'For you':'/?view=board&attention=mine',
      'Ready to start':'/?view=board&claimable=1', Activity:'/?view=activity',Deliverables:'/?view=deliverables',Workflow:'/?view=workflow'
    })) add('View',label,()=>go(path));
    if (document.querySelector('[data-open-create]')) add('Action','New task',openCreateModal);
    add('Action','Switch theme',()=>{
      const select = document.querySelector('[data-theme-select]');
      select.selectedIndex = (select.selectedIndex + 1) % select.length;
      select.dispatchEvent(new Event('change',{bubbles:true}));
    });
    if (document.querySelector('[data-publish-tasks]')) add('Action','Publish changes',()=>document.querySelector('[data-publish-tasks]')?.click());
    if (document.querySelector('a[href="/?view=keys"]')) add('View','API tokens',()=>go('/?view=keys'));
    add('Help','Keyboard shortcuts',()=>commands(true));
    const tasks = visibleTasks();
    const choices = workspace.querySelectorAll('#project-filter [data-param],#owner-filter [data-param]');
    for (const item of choices) {
      const param = item.dataset.param;
      add(['owner','assignee'].includes(param)?'Assignee':'Project',item.textContent,
        ()=>go('/?view=board&'+param+'='+encodeURIComponent(item.value)),item.value);
    }
    if (!choices.length) for (const name of new Set(tasks.map(t => t[2]))) add('Project',name,()=>go('/?view=board&project='+encodeURIComponent(name)));
    const recent = stored('recent',[]);
    for (const [id,title] of tasks) {
      if (Array.isArray(recent) && recent.includes(id)) add('Recent',title,()=>go('/?view=board&task='+encodeURIComponent(id)),id);
    }
    for (const [id,title] of tasks) if (!Array.isArray(recent) || !recent.includes(id)) add('Task',title,()=>go('/?view=board&task='+encodeURIComponent(id)),id);
    let current = 0;
    function select(index) {
      if (!list.children.length) return;
      current = (index + list.children.length) % list.children.length;
      for (const [i,button] of Array.from(list.children).entries()) button.classList.toggle('chosen',i === current);
      list.children[current].scrollIntoView({block:'nearest'});
    }
    function update() {
      const query = input.value.trim().toLowerCase();
      const results = items.map(item=>({...item,score:Math.min(rank(item.label,query),item.id ? rank(item.id,query) : Infinity)}))
        .filter(item=>Number.isFinite(item.score)).sort((a,b)=>a.score-b.score).slice(0,50);
      list.replaceChildren(...results.map(item=>el('button',{type:'button',onClick:()=>{dialog.close(); item.run();}},
        [el('small',{text:item.kind}),item.label])));
      if (!results.length) list.textContent='No matches';
      select(0);
    }
    input.addEventListener('input',update);
    input.addEventListener('keydown',e=>{
      if (e.key==='Enter') {e.preventDefault();list.children[current]?.click();}
      if (e.key==='ArrowDown' || e.key==='ArrowUp') {e.preventDefault(); select(current+(e.key==='ArrowDown'?1:-1));}
    });
    dialog.showModal();
    update();
    input.focus();
  }

  function visibleTasks() {
    return JSON.parse(workspace.querySelector('[data-index]')?.dataset.index || '[]');
  }

  document.addEventListener('click',event=>{if (event.target.closest('[data-commands]')) commands();});
  document.addEventListener('keydown',event=>{
    if (event.defaultPrevented || event.repeat || event.isComposing || event.altKey || modalOpen || authExpired ||
        event.target.closest('input,textarea,select,[contenteditable]') || document.querySelector('dialog[open],.detail-panel')) return;
    const key=event.key.toLowerCase();
    if (event.metaKey || event.ctrlKey) {
      if (key==='k') {event.preventDefault(); commands();}
      return;
    }
    if (key==='?') commands(true);
    else if (key==='c' && document.querySelector('[data-open-create]')) openCreateModal();
    else if (key==='/') {
      const input = workspace.querySelector('[name=q]');
      if (input) input.focus(); else talkDOM.methods['open:'](workspace,'/?view=board').then(()=>workspace.querySelector('[name=q]')?.focus());
    } else return;
    event.preventDefault();
  });

  sync();
})();
