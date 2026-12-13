(() => {
  'use strict';
  const form = document.querySelector('#editor');
  if (!form) return;
  const source = form.elements.content;
  const revision = form.elements.revision;
  const status = document.querySelector('#save-status');
  const draft = document.querySelector('#draft-status');
  const button = document.querySelector('#save-document');
  let baseline = form.dataset.unsaved === 'true' ? null : source.value, saving = false;
  const update = () => {
    const dirty = source.value !== baseline;
    draft.textContent = dirty ? 'Unsaved changes' : 'Saved version';
    draft.classList.toggle('dirty', dirty);
    button.disabled = saving || !dirty;
  };
  const message = (text, error) => {
    status.textContent = text;
    status.classList.toggle('has-error', Boolean(error));
  };
  source.addEventListener('input', update);
  window.addEventListener('beforeunload', event => {
    if (source.value !== baseline) { event.preventDefault(); event.returnValue = ''; }
  });
  talkDOM.methods['save:'] = async () => {
    if (saving || source.value === baseline) return;
    const submitted = source.value;
    saving = true; update(); message('Saving…');
    try {
      const response = await fetch('/admin/save/', {
        method:'POST', credentials:'same-origin',
        headers:{'Accept':'application/json','X-CSRF-Token':form.elements._csrf.value},
        body:new URLSearchParams(new FormData(form))
      });
      let result;
      if ((response.headers.get('content-type') || '').includes('application/json')) result = await response.json();
      if (!response.ok) {
        const fallback = response.status === 403 || response.status === 401
          ? 'Session expired or submission rejected. Sign in again in another tab, then save. Your draft is kept.'
          : response.status === 413 ? 'The document is too large to submit. Your draft is kept.' : 'Save failed. Your draft is kept; try again.';
        message(result?.error || fallback, true);
      } else {
        revision.value = result.revision;
        baseline = submitted;
        message(result.message);
      }
    } catch { message('Cannot reach the server. Your draft is kept; try again.', true); }
    finally { saving = false; update(); }
  };
  document.addEventListener('talkdom:error', event => {
    if (event.detail?.receiver === 'preview') message('Preview could not be refreshed. Your source is unchanged. Check the connection or sign in again.', true);
  });
  update();
})();
