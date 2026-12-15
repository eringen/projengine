const {test,expect}=require('@playwright/test');
const fs=require('node:fs/promises');
const os=require('node:os');
const path=require('node:path');
const net=require('node:net');
const {spawn,execFileSync}=require('node:child_process');

let dir,server,base,configDir;
const adminUser='admin';
const password='browser-test-admin-password-not-for-production';

const task=(id,title,owner='alex',system='demo')=>`---
id: "${id}"
title: "${title}"
area: "code"
system: "${system}"
owner: "${owner}"
created: "2026-12-13"
updated: "2026-12-13"
---

## Outcome

Follow project activity for ${title}.

## Context

Browser fixture.

## Scope

Test scope.

## Approach

Build cleanly.

## Completion checks

Check live behavior.

## Handoff

**Initial handoff**

## Result

Delivered.

## Evidence

Verified.
`;

async function getFreePort(){
 const socket=net.createServer();
 await new Promise(resolve=>socket.listen(0,'127.0.0.1',resolve));
 const port=socket.address().port;
 await new Promise(resolve=>socket.close(resolve));
 return port;
}

async function loginAs(page,username=adminUser,pwd=password,targetUrl=base){
 await page.goto(targetUrl);
 if(await page.locator('#login-username').isVisible()){
  await page.locator('#login-username').fill(username);
  await page.locator('#login-password').fill(pwd);
  await page.getByRole('button',{name:'Sign in →'}).click();
 }
 await expect(page.locator('.topbar')).toBeVisible();
 await expect(page.locator('#login-username')).toHaveCount(0);
}

test.beforeAll(async()=>{
 dir=await fs.mkdtemp(path.join(os.tmpdir(),'projengine-test-'));
 for(const s of ['inbox','ready','active','done'])await fs.mkdir(path.join(dir,'tasks',s),{recursive:true});
 const port=await getFreePort();
 await fs.writeFile(path.join(dir,'tasks','active','live.md'),task('live','Live task','alex','demo'));
 await fs.writeFile(path.join(dir,'tasks','ready','next.md'),task('next','Next task','sam','demo'));
 await fs.writeFile(path.join(dir,'README.md'),'# Workspace guide\n\nOriginal text.\n');
 await fs.writeFile(path.join(dir,'preferences.md'),'# Preferences\n\nKeep commits focused.\n');
 await fs.writeFile(path.join(dir,'HANDOFF.md'),'# Agent handoff\n\nThis is a generated record.\n');
 await fs.writeFile(path.join(dir,'.gitignore'),'.projengine.lock\n');
 await fs.mkdir(path.join(dir,'workflows'));
 await fs.writeFile(path.join(dir,'workflows','execute.md'),'# Execute\n\nClaim work before editing.\n');
 execFileSync('git',['-C',dir,'init','-q']);
 execFileSync('git',['-C',dir,'add','.']);
 configDir=await fs.mkdtemp(path.join(os.tmpdir(),'projengine-admin-test-'));
 await fs.writeFile(path.join(configDir,'password'),password,{mode:0o600});
 await fs.writeFile(path.join(configDir,'session'),'browser-test-session-secret-separate-long-enough',{mode:0o600});
 base=`http://127.0.0.1:${port}`;
 // The watcher reads its first status before the first test starts.
 await fs.writeFile(path.join(configDir,'sync-status.json'),JSON.stringify({state:'current',checkedAt:new Date().toISOString()}));
 server=spawn('./bin/projengine',[
  '-workspace',dir,
  '-listen',`127.0.0.1:${port}`,
  '-auth-db',path.join(configDir,'auth.db'),
  '-admin-password-file',path.join(configDir,'password'),
  '-session-secret-file',path.join(configDir,'session'),
  '-backup-dir',path.join(configDir,'backups'),
  '-workspace-lock',path.join(configDir,'workspace.lock'),
  '-sync-status-file',path.join(configDir,'sync-status.json'),
 ],{stdio:'ignore'});
 await expect.poll(async()=>{try{return(await fetch(base+'/healthz/')).status}catch{return 0}}).toBe(200);
});

test.beforeEach(async()=>{
 await fs.writeFile(path.join(configDir,'sync-status.json'),JSON.stringify({state:'current',checkedAt:new Date().toISOString()}));
});

test.afterAll(async()=>{
 if(server&&server.exitCode===null){
  server.kill('SIGTERM');
  await new Promise(resolve=>server.once('exit',resolve));
 }
 if(dir)await fs.rm(dir,{recursive:true,force:true});
 if(configDir)await fs.rm(configDir,{recursive:true,force:true});
});

test('signed-out protection, login, navigation, filters, Markdown details, keyed live updates and recovery',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 await page.addInitScript(()=>{document.addEventListener('securitypolicyviolation',e=>window.__csp=(window.__csp||[]).concat(e.violatedDirective));});

 // Signed-out visitors are redirected to /login/ and APIs return 401.
 await page.goto(base);
 await expect(page).toHaveURL(/\/login\//);
 await expect(page.locator('#login-username')).toBeVisible();
 await expect(page.locator('.task-card')).toHaveCount(0);
 const unauthApi=await page.evaluate(async()=>({
  view:(await fetch('/api/view/')).status,
  snap:(await fetch('/api/snapshot/')).status,
  health:(await fetch('/healthz/')).status,
 }));
 expect(unauthApi).toEqual({view:401,snap:401,health:200});

 // Sign in as admin.
 await page.locator('#login-username').fill(adminUser);
 await page.locator('#login-password').fill(password);
 await page.getByRole('button',{name:'Sign in →'}).click();
 await expect(page.locator('.task-card')).toHaveCount(2);
 await expect(page.locator('.focus-list .task-card').first()).toContainText('Live task');
 await expect(page.locator('.overview-layout .section-heading .count')).toHaveText('2');
 await expect(page.locator('#connection')).toContainText('Live updates');

 await page.locator('nav a[data-view="board"]').click();
 await expect(page.locator('.board')).toBeVisible();
 await page.locator('#owner-filter').selectOption('sam');
 await expect(page.locator('.task-card')).toHaveCount(1);
 await expect(page.locator('.task-card')).toContainText('Next task');
 await page.locator('.clear-filter').click();
 await expect(page.locator('.task-card')).toHaveCount(2);
 await page.getByRole('searchbox').fill('Live task');
 await expect(page.locator('.task-card')).toHaveCount(1);
 await page.waitForTimeout(1600);
 await expect(page.getByRole('searchbox')).toBeFocused();
 await expect(page.getByRole('searchbox')).toHaveValue('Live task');

 // Keyed DOM preservation across external task edit via WebSocket update.
 await page.locator('.task-card').evaluate(el=>{el.identity='preserved'});
 await fs.writeFile(path.join(dir,'tasks','active','live.md'),task('live','Live task','alex','demo').replace('Initial handoff','Updated handoff'));
 await page.locator('.task-card').click();
 await expect(page.getByRole('dialog')).toBeVisible();
 await expect(page.locator('.prose strong')).toHaveText('Updated handoff',{timeout:8000});
 expect(await page.locator('.task-card').evaluate(el=>el.identity)).toBe('preserved');
 await page.keyboard.press('Escape');
 await expect(page.getByRole('dialog')).toHaveCount(0);
 await page.locator('.clear-filter').click();
 await expect(page.locator('.task-card')).toHaveCount(2);

 // External CLI-style move reaches board over WebSocket.
 await fs.rename(path.join(dir,'tasks','active','live.md'),path.join(dir,'tasks','done','live.md'));
 await expect(page.locator('[data-morph-key="column-done"] .task-card')).toContainText('Live task',{timeout:8000});
 await page.locator('nav a[data-view="projects"]').click();
 await expect(page.locator('.project-card')).toContainText('1 of 2 tasks complete');
 await page.goBack();
 await expect(page.locator('.board')).toBeVisible();

 // Source offline and recovery.
 await fs.rename(path.join(dir,'tasks'),path.join(dir,'tasks-offline'));
 await expect(page.locator('.warnings')).toContainText('last readable snapshot',{timeout:8000});
 await expect(page.locator('#connection')).toContainText('Source unavailable');
 await fs.rename(path.join(dir,'tasks-offline'),path.join(dir,'tasks'));
 await expect(page.locator('#connection')).toContainText('Live updates',{timeout:8000});

 // Restore live.md back to active for subsequent tests.
 await fs.rename(path.join(dir,'tasks','done','live.md'),path.join(dir,'tasks','active','live.md'));
 await expect(page.locator('[data-morph-key="column-active"] .task-card')).toContainText('Live task',{timeout:8000});

 expect(errors).toEqual([]);
 expect(await page.evaluate(()=>window.__csp||[])).toEqual([]);
 await page.screenshot({path:'test-results/desktop.png',fullPage:true});
});

test('mobile layout and keyboard-accessible details',async({page})=>{
 await page.setViewportSize({width:390,height:844});
 await page.goto(base+'/login/');
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await loginAs(page,adminUser,password,base+'/?view=board');
 await expect(page.locator('.board')).toBeVisible();
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.locator('.task-card').first().click();
 await expect(page.getByRole('dialog')).toBeVisible();
 await expect(page.getByRole('dialog')).toBeFocused();
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.screenshot({path:'test-results/mobile.png'});
 await page.getByRole('link',{name:'Close task details',exact:true}).last().click();
 await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('workflow links and authenticated Markdown editing preserve drafts and conflicts',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 await loginAs(page);
 await page.locator('nav a[data-view="workflow"]').click();
 await expect(page.getByRole('img',{name:'Workspace task workflow'})).toBeVisible();
 await page.getByRole('link',{name:'Active tasks',exact:true}).click();
 await expect(page.locator('#state-filter')).toHaveValue('active');
 await page.locator('nav a[data-view="documents"]').click();
 await page.locator('.document-list a').filter({hasText:'README.md'}).click();
 const source=page.locator('#markdown-source');
 await expect(source).toContainText('Original text.');
 await source.fill('# Workspace guide\n\n**Edited in browser.**\n');
 await page.getByRole('button',{name:'Refresh preview'}).click();
 await expect(page.locator('#markdown-preview strong')).toHaveText('Edited in browser.');
 await page.waitForTimeout(1600);
 await expect(source).toHaveValue('# Workspace guide\n\n**Edited in browser.**\n');
 await page.getByRole('button',{name:'Save changes'}).click();
 await expect(page.locator('#save-status')).toContainText('Saved to Workspace');
 expect(await fs.readFile(path.join(dir,'README.md'),'utf8')).toContain('Edited in browser.');
 expect((await fs.readdir(path.join(configDir,'backups'))).length).toBeGreaterThanOrEqual(1);
 await source.fill('# Unsaved local draft\n');
 await fs.writeFile(path.join(dir,'README.md'),'# Changed by an agent\n');
 await page.getByRole('button',{name:'Save changes'}).click();
 await expect(page.locator('#save-status')).toContainText('changed since you opened');
 await expect(source).toHaveValue('# Unsaved local draft\n');
 expect(await fs.readFile(path.join(dir,'README.md'),'utf8')).toBe('# Changed by an agent\n');
 await page.screenshot({path:'test-results/admin-desktop.png',fullPage:true});
 await page.setViewportSize({width:390,height:844});
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.screenshot({path:'test-results/admin-mobile.png'});
 page.on('dialog',dialog=>dialog.accept());
 await page.getByRole('button',{name:'Sign out',exact:true}).click();
 await expect(page.locator('#login-username')).toBeVisible();
 expect(errors).toEqual([]);
});

test('editor defaults to human guidance and agent records remain read-only',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 await loginAs(page,adminUser,password,base+'/admin/');
 await expect(page.locator('.document-list a')).toHaveCount(3);
 await expect(page.locator('.document-list')).toContainText('Working preferences');
 await expect(page.locator('.document-list')).toContainText('Executing work');
 await expect(page.locator('.document-list')).not.toContainText('HANDOFF.md');
 await page.locator('.document-list a').filter({hasText:'preferences.md'}).click();
 await expect(page.locator('#editor')).toBeVisible();
 await page.screenshot({path:'test-results/guidance-desktop.png'});
 await page.getByRole('link',{name:/Agent records.*Read-only/}).click();
 await expect(page.locator('.document-list')).toContainText('HANDOFF.md');
 await expect(page.locator('.document-list')).not.toContainText('preferences.md');
 await page.locator('.document-list a').filter({hasText:'HANDOFF.md'}).click();
 await expect(page.locator('#record-view')).toContainText('This is a generated record.');
 await expect(page.locator('#editor')).toHaveCount(0);
 await expect(page.getByRole('button',{name:'Save changes'})).toHaveCount(0);
 await page.getByText('View Markdown source',{exact:true}).click();
 await expect(page.locator('.record-source pre')).toContainText('# Agent handoff');
 const blocked=await page.evaluate(async()=>{
  const response=await fetch('/admin/save/',{
   method:'POST',
   headers:{'Accept':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content},
   body:new URLSearchParams({file:'HANDOFF.md',content:'# Changed',revision:'forged'}),
  });
  return {status:response.status,body:await response.json()};
 });
 expect(blocked.status).toBe(403);
 expect(blocked.body.error).toContain('read-only');
 expect(await fs.readFile(path.join(dir,'HANDOFF.md'),'utf8')).toContain('This is a generated record.');
 await page.goto(base+'/admin/?file=tasks%2Fready%2Fnext.md&section=guidance');
 await expect(page.locator('#record-view')).toBeVisible();
 await expect(page.locator('#editor')).toHaveCount(0);
 await page.goto(base+'/admin/?file=workflows%2Fexecute.md');
 await expect(page.locator('#editor')).toBeVisible();
 await page.setViewportSize({width:390,height:844});
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.screenshot({path:'test-results/guidance-mobile.png'});
 expect(errors).toEqual([]);
});

test('create task, drag-and-drop move, keyboard quick move, edit modal, and 409/423 draft preservation',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 await loginAs(page,adminUser,password,base+'/?view=board');

 // 1. Create a new task via modal (gets auto-generated unique tsk-... ID).
 await page.locator('[data-open-create]').click();
 await expect(page.locator('#create-task-form')).toBeVisible();
 await page.locator('#create-task-title').fill('Browser created task');
 await page.locator('#create-task-system').fill('alpha');
 await page.getByLabel('Create a separate project').check();
 await page.locator('#create-sec-outcome').fill('Deliver a board-created task.');
 await page.locator('#create-sec-approach').fill('Create in browser and move across columns.');
 await page.locator('#create-sec-completion-checks').fill('Verify card moves and persists.');
 await page.getByRole('button',{name:'Create task',exact:true}).click();
 await expect(page.locator('#create-task-form')).toHaveCount(0);

 const createdCard=page.locator('[data-column-state="inbox"] .task-card').filter({hasText:'Browser created task'});
 await expect(createdCard).toBeVisible();
 const taskId=await createdCard.getAttribute('data-task-id');
 expect(taskId).toMatch(/^tsk-[a-z0-9]+$/);

 // Reload confirms persistence.
 await page.reload();
 const reloadedCard=page.locator(`[data-column-state="inbox"] .task-card[data-task-id="${taskId}"]`);
 await expect(reloadedCard).toBeVisible();

 // 2. Drag-and-drop from inbox -> ready.
 await reloadedCard.dragTo(page.locator('[data-column-state="ready"]'));
 await expect(page.locator(`[data-column-state="ready"] .task-card[data-task-id="${taskId}"]`)).toBeVisible({timeout:5000});
 await expect(page.locator(`[data-column-state="inbox"] .task-card[data-task-id="${taskId}"]`)).toHaveCount(0);

 // 3. Keyboard/mobile quick-move inside detail dialog: ready -> active.
 await page.locator(`.task-card[data-task-id="${taskId}"]`).click();
 await expect(page.locator('.detail-panel')).toBeVisible();
 await page.locator('.quick-move-btn[data-quick-move="active"]').click();
 await expect(page.locator(`[data-column-state="active"] .task-card[data-task-id="${taskId}"]`)).toBeVisible({timeout:5000});
 await expect(page.locator('.detail-meta')).toContainText('admin');

 // 4. Structured edit modal: edit title + add Result/Evidence + save.
 await page.locator(`[data-open-edit="${taskId}"]`).click();
 await expect(page.locator('#edit-task-form')).toBeVisible();
 await page.locator('#edit-task-title').fill('Browser edited task');
 await page.locator('#edit-sec-result').fill('Edited cleanly in modal.');
 await page.locator('#edit-sec-evidence').fill('Playwright verified.');
 await page.screenshot({path:'test-results/task-edit-modal.png'});
 await page.getByRole('button',{name:'Save task'}).click();
 await expect(page.locator('#edit-task-form')).toHaveCount(0);
 await expect(page.locator('#detail-title')).toHaveText('Browser edited task');

 // 5. 409 conflict draft preservation (same-day move without changing bytes or external edit).
 await page.locator(`[data-open-edit="${taskId}"]`).click();
 await expect(page.locator('#edit-task-form')).toBeVisible();
 await page.locator('#edit-sec-handoff').fill('Draft that must survive conflict');
 // External edit on disk changes revision before user clicks Save.
 const activeFile=path.join(dir,'tasks','active',`${taskId}.md`);
 const diskText=await fs.readFile(activeFile,'utf8');
 await fs.writeFile(activeFile,diskText.replace('Edited cleanly in modal.','Changed externally on disk.'));
 await page.getByRole('button',{name:'Save task'}).click();
 await expect(page.locator('#edit-task-form .save-status')).toContainText('changed since you opened');
 await expect(page.locator('#edit-sec-handoff')).toHaveValue('Draft that must survive conflict');

 // 6. 423 lock draft preservation: hold queue lock externally and try saving.
 await page.locator('#edit-task-form button:has-text("Reload latest")').click();
 await expect(page.locator('#edit-sec-result')).toHaveValue('Changed externally on disk.');
 await page.locator('#edit-sec-handoff').fill('Draft that must survive lock');
 const lockScript=`import fcntl,sys,time\nf=open(sys.argv[1],'a')\nfcntl.flock(f,fcntl.LOCK_EX)\nprint('LOCKED',flush=True)\ntime.sleep(10)\n`;
 const locker=spawn('python3',['-c',lockScript,path.join(dir,'.projengine.lock')],{stdio:['ignore','pipe','pipe']});
 await new Promise(resolve=>locker.stdout.once('data',resolve));
 try{
  await page.getByRole('button',{name:'Save task'}).click();
  await expect(page.locator('#edit-task-form .save-status')).toContainText('holds the workspace lock');
  await expect(page.locator('#edit-sec-handoff')).toHaveValue('Draft that must survive lock');
 }finally{
  locker.kill('SIGTERM');
  await new Promise(resolve=>locker.once('exit',resolve));
 }

 // Close edit modal and clean up created task so later fixture counts stay predictable.
 await page.keyboard.press('Escape');
 await expect(page.locator('#edit-task-form')).toHaveCount(0);
 await fs.rm(activeFile,{force:true});
 expect(errors).toEqual([]);
});

test('title-only edit preserves bundled and custom areas byte-for-byte on desktop and mobile',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 const srcPath=path.join('examples','workspace','tasks','ready','search-shortcuts.md');
 const dstPath=path.join(dir,'tasks','ready','search-shortcuts.md');
 const customPath=path.join(dir,'tasks','ready','custom-area-task.md');
 const originalBytes=await fs.readFile(srcPath,'utf8');
 const customOriginal=originalBytes
  .replace('id: "search-shortcuts"','id: "custom-area-task"')
  .replace('title: "Add search shortcuts"','title: "Custom area card"')
  .replace('area: "product"','area: "field-research"');
 await fs.writeFile(dstPath,originalBytes);
 await fs.writeFile(customPath,customOriginal);
 try{
  await loginAs(page,adminUser,password,base+'/?view=board');
  // 1. Bundled search-shortcuts.md (area: "product"): title-only edit changes ONLY title and updated date!
  await expect(page.locator('.task-card[data-task-id="search-shortcuts"]')).toBeVisible({timeout:6000});
  await page.locator('.task-card[data-task-id="search-shortcuts"]').click();
  await page.locator('[data-open-edit="search-shortcuts"]').click();
  await expect(page.locator('#edit-task-area')).toHaveValue('product');
  await page.locator('#edit-task-title').fill('Add keyboard search shortcuts');
  await page.getByRole('button',{name:'Save task'}).click();
  await expect(page.locator('#edit-task-form')).toHaveCount(0);
  await page.reload();
  await expect(page.locator('#detail-title')).toHaveText('Add keyboard search shortcuts');

  const afterBytes=await fs.readFile(dstPath,'utf8');
  const now=new Date();
  const today=`${now.getFullYear()}-${String(now.getMonth()+1).padStart(2,'0')}-${String(now.getDate()).padStart(2,'0')}`;
  const expectedBytes=originalBytes
   .replace('title: "Add search shortcuts"','title: "Add keyboard search shortcuts"')
   .replace(/updated: "[^"]+"/,`updated: "${today}"`);
  expect(afterBytes).toBe(expectedBytes);

  // 2. Custom area ("field-research") on 390px mobile: title-only preserves area, explicit edit updates it!
  await page.setViewportSize({width:390,height:844});
  await page.goto(base+'/?view=board&task=custom-area-task');
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  await page.locator('[data-open-edit="custom-area-task"]').click();
  await expect(page.locator('#edit-task-area')).toHaveValue('field-research');
  await page.locator('#edit-task-title').fill('Custom area card renamed');
  await page.getByRole('button',{name:'Save task'}).click();
  await expect(page.locator('#edit-task-form')).toHaveCount(0);
  const afterCustomTitle=await fs.readFile(customPath,'utf8');
  expect(afterCustomTitle).toContain('area: "field-research"');
  expect(afterCustomTitle).toContain('title: "Custom area card renamed"');

  // Explicit area change persists after reload.
  await page.locator('[data-open-edit="custom-area-task"]').click();
  await page.locator('#edit-task-area').fill('hardware-lab');
  await page.getByRole('button',{name:'Save task'}).click();
  await expect(page.locator('#edit-task-form')).toHaveCount(0);
  await page.reload();
  await page.locator('[data-open-edit="custom-area-task"]').click();
  await expect(page.locator('#edit-task-area')).toHaveValue('hardware-lab');
  expect(await fs.readFile(customPath,'utf8')).toContain('area: "hardware-lab"');
  await page.keyboard.press('Escape');

  // 3. New task modal still defaults to "code".
  await page.goto(base+'/?view=board');
  await page.locator('[data-open-create]').click();
  await expect(page.locator('#create-task-area')).toHaveValue('code');
  await page.keyboard.press('Escape');
  expect(errors).toEqual([]);
 }finally{
  await fs.rm(dstPath,{force:true});
  await fs.rm(customPath,{force:true});
 }
});

test('move-only user claims via drag-and-drop and releases/completes via keyboard controls without edit rights',async({browser})=>{
 const adminCtx=await browser.newContext();
 const moverCtx=await browser.newContext();
 const adminPage=await adminCtx.newPage();
 const moverPage=await moverCtx.newPage();
 const errors=[];
 adminPage.on('pageerror',e=>errors.push('admin: '+e.message));
 moverPage.on('pageerror',e=>errors.push('mover: '+e.message));

 const cardPath=path.join(dir,'tasks','ready','move-only-card.md');
 const activeCardPath=path.join(dir,'tasks','active','move-only-card.md');
 const doneCardPath=path.join(dir,'tasks','done','move-only-card.md');
 await fs.writeFile(cardPath,task('move-only-card','Move only card','','gamma'));
 try{
  await loginAs(adminPage,adminUser,password,base+'/admin/?section=team');
  await adminPage.locator('form[action="/admin/users/create/"] input[name="username"]').fill('mover');
  await adminPage.locator('form[action="/admin/users/create/"] input[name="display_name"]').fill('Mover');
  await adminPage.locator('form[action="/admin/users/create/"] input[name="password"]').fill('mover-browser-pass-1');
  await adminPage.locator('form[action="/admin/users/create/"] button[type="submit"]').click();
  await expect(adminPage.locator('[data-user-row="mover"]')).toBeVisible();

  await adminPage.locator('form[action="/admin/teams/create/"] input[name="name"]').fill('Gamma Movers');
  await adminPage.locator('form[action="/admin/teams/create/"] button[type="submit"]').click();
  const teamCard=adminPage.locator('[data-team-card="Gamma Movers"]');
  const moverOpt=await teamCard.locator('select[name="user_id"] option').filter({hasText:'mover'}).getAttribute('value');
  await teamCard.locator('select[name="user_id"]').selectOption(moverOpt);
  await teamCard.getByRole('button',{name:'Add member'}).click();
  await teamCard.locator('input[name="project"]').fill('gamma');
  // Grant View + Move ONLY (explicitly leave Edit tasks unchecked).
  await teamCard.locator('input[name="can_move_tasks"]').check();
  await teamCard.getByRole('button',{name:'Save grant'}).click();
  await expect(teamCard.locator('.grant-row')).toContainText('view · move');

  await loginAs(moverPage,'mover','mover-browser-pass-1',base+'/?view=board');
  await expect(moverPage.locator('[data-open-create]')).toHaveCount(0);
  const readyCard=moverPage.locator('[data-column-state="ready"] .task-card[data-task-id="move-only-card"]');
  await expect(readyCard).toBeVisible();
  await expect(readyCard).toHaveAttribute('draggable','true');

  // 1. Claim Ready -> Active via HTML5 drag-and-drop.
  await readyCard.dragTo(moverPage.locator('[data-column-state="active"]'));
  const activeCard=moverPage.locator('[data-column-state="active"] .task-card[data-task-id="move-only-card"]');
  await expect(activeCard).toBeVisible({timeout:5000});
  await expect(activeCard.locator('.task-owner a')).toHaveText('Mover');
  await expect(activeCard).toHaveAttribute('data-task-owner','mover');

  // An editor adds a manual wait while this move-only user owns the slot.
  const wait='unblock_owner: "mover"\nunblock_action: "Review the brief"\n';
  const activeText=await fs.readFile(activeCardPath,'utf8');
  await fs.writeFile(activeCardPath,activeText.replace('---\n','---\n'+wait));
  await expect(activeCard).toContainText('Review the brief');
  await expect(moverPage.locator('.queue-tabs a').filter({hasText:'For you'}).locator('span')).toHaveText('1');

  // 2. Open detail dialog -> NO Edit task button, release Active -> Ready via keyboard Enter on quick-move.
  await activeCard.click();
  await expect(moverPage.locator('.detail-panel')).toBeVisible();
  await expect(moverPage.locator('[data-open-edit]')).toHaveCount(0);
  const toReady=moverPage.locator('.quick-move-btn[data-quick-move="ready"]');
  await toReady.focus();
  await moverPage.keyboard.press('Enter');
  await expect(moverPage.locator('[data-column-state="ready"] .task-card[data-task-id="move-only-card"]')).toBeVisible({timeout:5000});
  await expect(moverPage.locator('.detail-meta')).toContainText('Unassigned');

  await expect(moverPage.locator('[data-release-edit]')).toHaveCount(0);
  const parked=await fs.readFile(cardPath,'utf8');
  expect(parked).toContain(wait);
  const watch=await adminCtx.newPage();
  await watch.goto(base+'/?view=board&attention=all');
  const assigned=watch.locator('.queue-row[data-task-id="move-only-card"]');
  await expect(assigned).toContainText('@mover');
  await teamCard.getByRole('button',{name:'Remove mover'}).click();
  await expect(assigned).toContainText('Unblock owner unavailable');
  expect(await fs.readFile(cardPath,'utf8')).toBe(parked);
  await teamCard.locator('select[name="user_id"]').selectOption(moverOpt);
  await teamCard.getByRole('button',{name:'Add member'}).click();
  await expect(assigned).toContainText('@mover');
  await watch.close();
  await moverPage.goto(base+'/?view=board&task=move-only-card');
  await expect(moverPage.locator('[data-quick-move="active"]')).toBeDisabled();
  await fs.writeFile(cardPath,parked.replace(wait,''));
  await expect(moverPage.locator('[data-quick-move="active"]')).toBeEnabled();

  // 3. Re-claim Ready -> Active and complete Active -> Done via keyboard quick-move (owner retained).
  const toActive=moverPage.locator('.quick-move-btn[data-quick-move="active"]');
  await toActive.focus();
  await moverPage.keyboard.press('Enter');
  await expect(moverPage.locator('[data-column-state="active"] .task-card[data-task-id="move-only-card"]')).toBeVisible({timeout:5000});
  const toDone=moverPage.locator('.quick-move-btn[data-quick-move="done"]');
  await toDone.focus();
  await moverPage.keyboard.press('Enter');
  await expect(moverPage.locator('[data-column-state="done"] .task-card[data-task-id="move-only-card"]')).toBeVisible({timeout:5000});
  await expect(moverPage.locator('.detail-meta')).toContainText('mover');

  // Clean up mover & Gamma Movers.
  await adminPage.locator('[data-user-row="mover"] form[action="/admin/users/delete/"] button').click();
  await adminPage.locator('[data-team-card="Gamma Movers"] form[action="/admin/teams/delete/"] button').click();
  expect(errors).toEqual([]);
 }finally{
  await fs.rm(cardPath,{force:true});
  await fs.rm(activeCardPath,{force:true});
  await fs.rm(doneCardPath,{force:true});
  await adminCtx.close();
  await moverCtx.close();
 }
});

test('teams, visibility scoping, instruction grants, two-session WebSocket timing, and session expiry mid-edit',async({browser})=>{
 const adminCtx=await browser.newContext();
 const aliceCtx=await browser.newContext();
 const adminPage=await adminCtx.newPage();
 const alicePage=await aliceCtx.newPage();
 const errors=[];
 adminPage.on('pageerror',e=>errors.push('admin: '+e.message));
 alicePage.on('pageerror',e=>errors.push('alice: '+e.message));

 // Add a hidden secret project task on disk.
 const secretPath=path.join(dir,'tasks','ready','secret-proj-task.md');
 await fs.writeFile(secretPath,task('secret-proj-task','Secret project item','','secret'));

 try{
  await loginAs(adminPage,adminUser,password,base+'/admin/?section=team');
  await expect(adminPage.locator('.team-admin-grid')).toBeVisible();

  // Create alice via Teams & users UI.
  await adminPage.locator('form[action="/admin/users/create/"] input[name="username"]').fill('alice');
  await adminPage.locator('form[action="/admin/users/create/"] input[name="display_name"]').fill('Alice');
  await adminPage.locator('form[action="/admin/users/create/"] input[name="password"]').fill('alice-browser-pass-1');
  await adminPage.locator('form[action="/admin/users/create/"] button[type="submit"]').click();
  await expect(adminPage.locator('[data-user-row="alice"]')).toBeVisible();

  // Create team Demo Team, add alice, grant demo (view+edit+move).
  await adminPage.locator('form[action="/admin/teams/create/"] input[name="name"]').fill('Demo Team');
  await adminPage.locator('form[action="/admin/teams/create/"] button[type="submit"]').click();
  const teamCard=adminPage.locator('[data-team-card="Demo Team"]');
  await expect(teamCard).toBeVisible();
  const aliceOption=await teamCard.locator('select[name="user_id"] option').filter({hasText:'alice'}).getAttribute('value');
  await teamCard.locator('select[name="user_id"]').selectOption(aliceOption);
  await teamCard.getByRole('button',{name:'Add member'}).click();
  await expect(teamCard.locator('.member-chip')).toContainText('alice');
  await teamCard.locator('input[name="project"]').fill('demo');
  await teamCard.locator('input[name="can_edit_tasks"]').check();
  await teamCard.locator('input[name="can_move_tasks"]').check();
  await teamCard.getByRole('button',{name:'Save grant'}).click();
  await expect(teamCard.locator('.grant-row')).toContainText('demo');
  await adminPage.screenshot({path:'test-results/team-admin-desktop.png',fullPage:true});

  // Alice signs in on board -> sees demo tasks, NOT secret task.
  await loginAs(alicePage,'alice','alice-browser-pass-1',base+'/?view=board');
  await expect(alicePage.locator('[data-task-id="live"]')).toBeVisible();
  await expect(alicePage.locator('[data-task-id="secret-proj-task"]')).toHaveCount(0);
  await expect(alicePage.locator('#connection')).toContainText('Live updates');

  // Verify instruction editing grant & immediate revocation through UI.
  await alicePage.goto(base+'/admin/?file=README.md');
  await expect(alicePage.locator('#editor')).toHaveCount(0);
  await expect(alicePage.locator('.record-notice')).toContainText('read-only access to instructions');

  const aliceRow=adminPage.locator('[data-user-row="alice"]');
  await aliceRow.locator('input[name="can_edit_instructions"]').check();
  await aliceRow.getByRole('button',{name:'Save user'}).click();
  await expect(adminPage.locator('.save-status')).toContainText('Updated permissions for alice');

  await alicePage.reload();
  await expect(alicePage.locator('#editor')).toBeVisible();
  await alicePage.locator('#markdown-source').fill('# Draft before revoke\n');
  await aliceRow.locator('input[name="can_edit_instructions"]').uncheck();
  await aliceRow.getByRole('button',{name:'Save user'}).click();
  await alicePage.getByRole('button',{name:'Save changes'}).click();
  await expect(alicePage.locator('#save-status')).toContainText('do not have permission');
  await expect(alicePage.locator('#markdown-source')).toHaveValue('# Draft before revoke\n');

  // Navigate both sessions to the board for two-session live WebSocket responsiveness test.
  await adminPage.goto(base+'/?view=board');
  await expect(adminPage.locator('#connection')).toContainText('Live updates');
  await alicePage.goto(base+'/?view=board');
  await expect(alicePage.locator('#connection')).toContainText('Live updates');
  await alicePage.waitForTimeout(300);

  // Confirm ZERO idle /api/view/ polling while WebSocket is connected.
  const aliceViewRequests=[];
  alicePage.on('request',req=>{if(req.url().includes('/api/view/'))aliceViewRequests.push(req.url());});
  await alicePage.waitForTimeout(2400);
  expect(aliceViewRequests.length).toBe(0);

  // Hidden project change by admin generates ZERO /api/view/ refreshes on Alice's session.
  await adminPage.locator('[data-task-id="secret-proj-task"]').click();
  await adminPage.locator('[data-open-edit="secret-proj-task"]').click();
  await adminPage.locator('#edit-task-title').fill('Secret item updated');
  await adminPage.getByRole('button',{name:'Save task'}).click();
  await expect(adminPage.locator('#edit-task-form')).toHaveCount(0);
  await alicePage.waitForTimeout(600);
  expect(aliceViewRequests.length).toBe(0);
  await adminPage.keyboard.press('Escape');

  // Measure two-session save-to-render time for a visible demo task!
  await adminPage.locator('[data-task-id="next"]').click();
  await adminPage.locator('[data-open-edit="next"]').click();
  await adminPage.locator('#edit-task-title').fill('Next task live WS');
  const t0=Date.now();
  await adminPage.getByRole('button',{name:'Save task'}).click();
  await expect(adminPage.locator('.task-card[data-task-id="next"] h3')).toHaveText('Next task live WS',{timeout:3000});
  const writerMs=Date.now()-t0;
  await expect(alicePage.locator('.task-card[data-task-id="next"] h3')).toHaveText('Next task live WS',{timeout:3000});
  const viewerMs=Date.now()-t0;
  console.log('WS_LATENCY_MS',JSON.stringify({writerMs,viewerMs,aliceFetches:aliceViewRequests.length}));
  expect(writerMs).toBeLessThan(2000);
  expect(viewerMs).toBeLessThan(2500);
  expect(aliceViewRequests.length).toBeGreaterThanOrEqual(1);

  // Session expiry mid-edit: Alice opens edit modal with unsaved draft, Admin disables Alice ->
  // WS closes 4401, #session-expired appears, draft is kept intact, zero login HTML in #workspace, zero reconnect loop!
  await alicePage.locator('[data-task-id="next"]').click();
  await alicePage.locator('[data-open-edit="next"]').click();
  await expect(alicePage.locator('#edit-task-form')).toBeVisible();
  await alicePage.locator('#edit-sec-handoff').fill('Unsaved draft surviving expiry');

  const postRevokeWS=[];
  alicePage.on('websocket',ws=>postRevokeWS.push(ws.url()));
  const countBeforeRevoke=aliceViewRequests.length;

  await adminPage.goto(base+'/admin/?section=team');
  const row=adminPage.locator('[data-user-row="alice"]');
  await row.locator('input[name="disabled"]').check();
  await row.getByRole('button',{name:'Save user'}).click();

  await expect(alicePage.locator('#session-expired')).toBeVisible({timeout:5000});
  await expect(alicePage.locator('#edit-sec-handoff')).toHaveValue('Unsaved draft surviving expiry');
  expect(await alicePage.locator('#workspace').innerHTML()).not.toContain('id="login-username"');
  await alicePage.waitForTimeout(2500);
  expect(postRevokeWS.length).toBe(0);
  expect(aliceViewRequests.length).toBe(countBeforeRevoke);

  // Clean up alice & Demo Team, restore next task title.
  await adminPage.locator('[data-user-row="alice"] form[action="/admin/users/delete/"] button').click();
  await adminPage.locator('[data-team-card="Demo Team"] form[action="/admin/teams/delete/"] button').click();
  await fs.writeFile(path.join(dir,'tasks','ready','next.md'),task('next','Next task','sam','demo'));
  expect(errors).toEqual([]);
 }finally{
  await fs.rm(secretPath,{force:true});
  await adminCtx.close();
  await aliceCtx.close();
 }
});

test('delayed stale response cannot overwrite newer board state and published-repo explicit Publish recovers from rejected push',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));

 // Part A: Delayed older /api/view/ response must never overwrite a newer rendered response.
 await loginAs(page,adminUser,password,base+'/?view=board');
 await expect(page.locator('#connection')).toContainText('Live updates');
 await page.waitForTimeout(200);
 let releaseFirst,markFirstSeen,markSecondDone;
 const firstHeld=new Promise(resolve=>{releaseFirst=resolve;});
 const firstSeen=new Promise(resolve=>{markFirstSeen=resolve;});
 const secondDone=new Promise(resolve=>{markSecondDone=resolve;});
 await page.route('**/api/view/**',async route=>{
  const u=route.request().url();
  if(u.includes('owner=sam')){
   const resp=await route.fetch();
   const body=await resp.text();
   markFirstSeen();
   await firstHeld;
   await route.fulfill({response:resp,body:body.replace('Next task','STALE OLD TITLE')});
   return;
  }
  await route.continue();
  if(!u.includes('owner='))markSecondDone();
 });
 // Trigger first (delayed) refresh with owner=sam, then trigger newer refresh with owner="".
 await page.locator('#owner-filter').selectOption('sam');
 await firstSeen;
 await page.locator('#owner-filter').selectOption('');
 await secondDone;
 await expect(page.locator('[data-task-id="live"]')).toBeVisible();
 releaseFirst();
 await page.waitForTimeout(400);
 await expect(page.locator('#workspace')).not.toContainText('STALE OLD TITLE');
 await expect(page.locator('.task-card[data-task-id="next"] h3')).toHaveText('Next task');
 await page.unroute('**/api/view/**');

 // Part B: Dedicated --published-repo instance verifying pending banner, unrelated draft preservation, explicit Publish, and rejected push recovery!
 const pubRoot=await fs.mkdtemp(path.join(os.tmpdir(),'projengine-pub-browser-'));
 const git=(repo,...args)=>execFileSync('git',['-C',repo,...args],{stdio:'pipe'});
 const ident=repo=>{git(repo,'config','user.name','Fixture');git(repo,'config','user.email','fixture@example.invalid');git(repo,'config','commit.gpgsign','false');};
 const bare=path.join(pubRoot,'origin.git');
 const checkout=path.join(pubRoot,'checkout');
 const writer=path.join(pubRoot,'writer');
 const pubCfg=path.join(pubRoot,'cfg');
 await fs.mkdir(pubCfg,{recursive:true});
 await fs.mkdir(checkout,{recursive:true});
 for(const s of ['inbox','ready','active','done'])await fs.mkdir(path.join(checkout,'tasks',s),{recursive:true});
 await fs.writeFile(path.join(checkout,'README.md'),'# Published fixture\n');
 await fs.writeFile(path.join(checkout,'tasks','ready','pub-task.md'),task('pub-task','Published task','','demo'));
 git(checkout,'init','-q');ident(checkout);git(checkout,'branch','-M','main');git(checkout,'add','-A');git(checkout,'commit','-qm','Initial');
 execFileSync('git',['clone','--bare',checkout,bare],{stdio:'pipe'});
 git(checkout,'remote','add','origin',bare);
 execFileSync('git',['clone',bare,writer],{stdio:'pipe'});ident(writer);

 await fs.writeFile(path.join(pubCfg,'password'),password,{mode:0o600});
 await fs.writeFile(path.join(pubCfg,'session'),'published-test-session-secret-separate-long-enough',{mode:0o600});
 const pubPort=await getFreePort();
 const pubBase=`http://127.0.0.1:${pubPort}`;
 const pubSrv=spawn('./bin/projengine',[
  '-workspace',checkout,
  '-published-repo',bare,
  '-published-branch','main',
  '-listen',`127.0.0.1:${pubPort}`,
  '-auth-db',path.join(pubCfg,'auth.db'),
  '-admin-password-file',path.join(pubCfg,'password'),
  '-session-secret-file',path.join(pubCfg,'session'),
  '-backup-dir',path.join(pubCfg,'backups'),
  '-workspace-lock',path.join(pubCfg,'workspace.lock'),
 ],{stdio:'ignore'});
 try{
  await expect.poll(async()=>{try{return(await fetch(pubBase+'/healthz/')).status}catch{return 0}}).toBe(200);
  await loginAs(page,adminUser,password,pubBase+'/?view=board');
  await expect(page.locator('.publish-banner')).toHaveCount(0);

  // Add an unrelated local draft in README.md that MUST survive Publish untouched.
  await fs.writeFile(path.join(checkout,'README.md'),'# Published fixture\n\nUnrelated local draft\n');

  // Create a task in UI -> pending banner appears, published board does not yet show it until Publish!
  await page.locator('[data-open-create]').click();
  await page.locator('#create-task-title').fill('Pending publish item');
  await page.locator('#create-task-system').fill('demo');
  await page.locator('#create-sec-outcome').fill('Publish cleanly.');
  await page.getByRole('button',{name:'Create task',exact:true}).click();
  await expect(page.locator('.publish-banner')).toBeVisible({timeout:5000});
  await expect(page.locator('.publish-banner')).toContainText('1 local task change pending publication');
  await page.screenshot({path:'test-results/publish-pending.png'});

  // Click Publish changes -> banner clears, new task appears on published board, README draft untouched!
  await page.locator('[data-publish-tasks]').click();
  await expect(page.locator('.publish-banner')).toHaveCount(0,{timeout:8000});
  await expect(page.locator('.task-card').filter({hasText:'Pending publish item'})).toBeVisible({timeout:8000});
  expect(await fs.readFile(path.join(checkout,'README.md'),'utf8')).toContain('Unrelated local draft');

  // Rejected push recovery: pull published commit into writer, advance bare origin, create another local task, click Publish -> clear conflict without losing local edit!
  git(writer,'pull','--ff-only','origin','main');
  await fs.writeFile(path.join(writer,'README.md'),'# Advanced upstream\n');
  git(writer,'add','README.md');git(writer,'commit','-qm','Upstream advance');git(writer,'push','origin','main');
  await page.locator('[data-open-create]').click();
  await page.locator('#create-task-title').fill('Local edit hitting conflict');
  await page.locator('#create-task-system').fill('demo');
  await page.getByRole('button',{name:'Create task',exact:true}).click();
  await expect(page.locator('.publish-banner')).toBeVisible({timeout:5000});
  // CheckoutBehind disables button once detected OR clicking Publish rejects cleanly if raced.
  const publishBtn=page.locator('[data-publish-tasks]');
  if(await publishBtn.isEnabled()){
   await publishBtn.click();
   await expect(page.locator('#board-feedback')).toContainText(/behind|conflict|sync/i,{timeout:6000});
  }else{
   await expect(page.locator('.publish-banner')).toContainText('behind the published branch');
  }
  // Local task file is still preserved safely in checkout/tasks/inbox!
  const inboxFiles=await fs.readdir(path.join(checkout,'tasks','inbox'));
  expect(inboxFiles.length).toBeGreaterThanOrEqual(2);
  expect(errors).toEqual([]);
 }finally{
  if(pubSrv.exitCode===null){pubSrv.kill('SIGTERM');await new Promise(resolve=>pubSrv.once('exit',resolve));}
  await fs.rm(pubRoot,{recursive:true,force:true});
 }
});

test('WebSocket outage reconnects with persistent session, catches missed changes, and leaves no duplicate subscription or lingering poller',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'projengine-ws-recover-'));
 const wsDir=path.join(root,'ws');
 const cfgDir=path.join(root,'cfg');
 for(const s of ['inbox','ready','active','done'])await fs.mkdir(path.join(wsDir,'tasks',s),{recursive:true});
 await fs.mkdir(cfgDir,{recursive:true});
 await fs.writeFile(path.join(wsDir,'tasks','ready','rec.md'),task('rec','Before outage','','demo'));
 await fs.writeFile(path.join(cfgDir,'password'),password,{mode:0o600});
 await fs.writeFile(path.join(cfgDir,'session'),'ws-recover-session-secret-separate-long-enough',{mode:0o600});
 const port=await getFreePort();
 const wsBase=`http://127.0.0.1:${port}`;
 const startSrv=()=>spawn('./bin/projengine',[
  '-workspace',wsDir,
  '-listen',`127.0.0.1:${port}`,
  '-auth-db',path.join(cfgDir,'auth.db'),
  '-admin-password-file',path.join(cfgDir,'password'),
  '-session-secret-file',path.join(cfgDir,'session'),
  '-backup-dir',path.join(cfgDir,'backups'),
  '-workspace-lock',path.join(cfgDir,'workspace.lock'),
 ],{stdio:'ignore'});
 let srv=startSrv();
 try{
  await expect.poll(async()=>{try{return(await fetch(wsBase+'/healthz/')).status}catch{return 0}}).toBe(200);
  await loginAs(page,adminUser,password,wsBase+'/?view=board');
  await expect(page.locator('#connection')).toContainText('Live updates');
  await expect(page.locator('.task-card[data-task-id="rec"] h3')).toHaveText('Before outage');

  // Drop server/socket, edit task while offline, restart server on same port with same auth.db.
  srv.kill('SIGTERM');
  await new Promise(resolve=>srv.once('exit',resolve));
  await expect(page.locator('#connection')).toContainText('Reconnecting',{timeout:5000});
  await fs.writeFile(path.join(wsDir,'tasks','ready','rec.md'),task('rec','Changed during outage','','demo'));
  srv=startSrv();
  await expect.poll(async()=>{try{return(await fetch(wsBase+'/healthz/')).status}catch{return 0}}).toBe(200);

  // Page reconnects with same SQLite session and catches up without reload!
  await expect(page.locator('.task-card[data-task-id="rec"] h3')).toHaveText('Changed during outage',{timeout:10000});
  await expect(page.locator('#connection')).toContainText('Live updates',{timeout:10000});

  // Verify exactly 1 WS connection with 1 receiver and ZERO lingering fallback polling.
  const connSummary=await page.evaluate(()=>talkDOM.ws.connections);
  const urls=Object.keys(connSummary);
  expect(urls.length).toBe(1);
  expect(connSummary[urls[0]].receivers).toBe(1);
  expect(connSummary[urls[0]].state).toBe(1);
  await page.waitForTimeout(300);
  const idleFetches=[];
  page.on('request',req=>{if(req.url().includes('/api/view/'))idleFetches.push(req.url());});
  await page.waitForTimeout(2400);
  expect(idleFetches.length).toBe(0);
  expect(errors).toEqual([]);
 }finally{
  if(srv&&srv.exitCode===null){srv.kill('SIGTERM');await new Promise(resolve=>srv.once('exit',resolve));}
  await fs.rm(root,{recursive:true,force:true});
 }
});

test('pushed task deletions and blocked updates reach the board without reloading',async({page})=>{
 const git=(repo,...args)=>execFileSync('git',['-C',repo,...args],{stdio:'pipe'});
 const identity=repo=>{git(repo,'config','user.name','Browser fixture');git(repo,'config','user.email','fixture@example.invalid');git(repo,'config','commit.gpgsign','false')};
 identity(dir);git(dir,'branch','-M','main');git(dir,'add','-A');git(dir,'commit','-qm','Browser fixture');
 const origin=path.join(configDir,'origin.git'),writer=path.join(configDir,'writer');
 execFileSync('git',['clone','--bare',dir,origin],{stdio:'pipe'});git(dir,'remote','add','origin',origin);
 execFileSync('git',['clone',origin,writer],{stdio:'pipe'});identity(writer);
 const notification=path.join(configDir,'sync-request');
 await fs.mkdir(path.dirname(notification),{recursive:true});
 await fs.copyFile('deploy/post-receive',path.join(origin,'hooks','post-receive'));await fs.chmod(path.join(origin,'hooks','post-receive'),0o755);
 git(origin,'config','projengine.notifyFile',notification);git(origin,'config','projengine.branch','main');
 const publish=()=>execFileSync('git',['-C',writer,'push','origin','main'],{stdio:'pipe',env:{...process.env,HOME:configDir}});
 const sync=()=>execFileSync('python3',['deploy/sync-workspace.py','--checkout',dir,'--origin',origin,'--lock',path.join(configDir,'workspace.lock'),'--status',path.join(configDir,'sync-status.json')],{stdio:'pipe',env:{...process.env,PYTHONDONTWRITEBYTECODE:'1'}});
 await loginAs(page,adminUser,password,base+'/?view=board');
 await page.evaluate(()=>{window.keptBoard=true});
 await expect(page.locator('[data-morph-key="task-next"]')).toBeVisible();
 git(writer,'rm','tasks/ready/next.md');git(writer,'commit','-qm','Remove queued fixture');publish();
 expect((await fs.readFile(notification,'utf8')).trim()).toMatch(/^[0-9a-f]{40}$/);
 sync();
 await expect(page.locator('[data-morph-key="task-next"]')).toHaveCount(0,{timeout:6000});
 await expect(page.locator('[data-morph-key="column-ready"]')).toContainText('Nothing here yet.');
 await expect(page.locator('#connection')).toContainText('Live updates');
 const readme=await fs.readFile(path.join(dir,'README.md'),'utf8');
 await fs.appendFile(path.join(dir,'README.md'),'\nUnsaved human draft\n');
 await fs.mkdir(path.join(writer,'tasks','ready'),{recursive:true});
 await fs.writeFile(path.join(writer,'tasks','ready','incoming.md'),task('incoming','Incoming task'));
 git(writer,'add','-A');git(writer,'commit','-qm','Add incoming fixture');publish();sync();
 await expect(page.locator('.warnings')).toContainText('workspace has local edits',{timeout:6000});
 await expect(page.locator('#connection')).toContainText('Updates waiting');
 await expect(page.locator('[data-morph-key="task-incoming"]')).toHaveCount(0);
 expect(await fs.readFile(path.join(dir,'README.md'),'utf8')).toContain('Unsaved human draft');
 await page.screenshot({path:'test-results/sync-waiting.png'});
 await fs.writeFile(path.join(dir,'README.md'),readme);sync();
 await expect(page.locator('[data-morph-key="task-incoming"]')).toBeVisible({timeout:6000});
 await expect(page.locator('#connection')).toContainText('Live updates');
 expect(await page.evaluate(()=>window.keptBoard)).toBe(true);
});

test('colour themes switch cleanly, survive reloads, morphs, navigation, and editor drafts',async({page})=>{
 const errors=[];
 page.on('pageerror',e=>errors.push(e.message));
 await page.addInitScript(()=>{document.addEventListener('securitypolicyviolation',e=>window.__csp=(window.__csp||[]).concat(e.violatedDirective));});
 await loginAs(page);
 const select=page.locator('#theme-select');
 await expect(select).toBeVisible();
 await expect(select).toHaveValue('default');
 await expect(page.locator('html')).toHaveAttribute('data-theme','default');

 const expected={default:'dark',nord:'dark','solarized-light':'light',adwaita:'light'};
 for(const [id,scheme] of Object.entries(expected)){
  await select.selectOption(id);
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  expect(await page.evaluate(()=>document.documentElement.style.colorScheme)).toBe(scheme);
  expect(await page.evaluate(()=>localStorage.getItem('projengine-theme'))).toBe(id);
 }

 await select.focus();
 await page.keyboard.type('s');
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');

 await page.reload();
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');
 await expect(select).toHaveValue('solarized-light');
 await page.getByRole('searchbox').fill('Live');
 await select.focus();
 await page.waitForTimeout(1500);
 await expect(select).toBeFocused();
 await expect(page.getByRole('searchbox')).toHaveValue('Live');
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');

 await page.locator('nav a[data-view="documents"]').click();
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');
 await expect(select).toHaveValue('solarized-light');
 await page.locator('.document-list a').filter({hasText:'README.md'}).click();
 const source=page.locator('#markdown-source');
 await source.fill('# Draft preserved across theme switches\n');
 await expect(page.locator('#draft-status')).toHaveText('Unsaved changes');
 await select.selectOption('nord');
 await expect(page.locator('html')).toHaveAttribute('data-theme','nord');
 await expect(source).toHaveValue('# Draft preserved across theme switches\n');
 await expect(page.locator('#draft-status')).toHaveText('Unsaved changes');
 await select.selectOption('adwaita');
 await expect(page.locator('html')).toHaveAttribute('data-theme','adwaita');
 await expect(source).toHaveValue('# Draft preserved across theme switches\n');

 expect(errors).toEqual([]);
 expect(await page.evaluate(()=>window.__csp||[])).toEqual([]);
});

test('invalid and blocked localStorage fall back safely without breaking theme switching',async({context})=>{
 const page1=await context.newPage();
 const errors1=[];page1.on('pageerror',e=>errors1.push(e.message));
 await page1.addInitScript(()=>{localStorage.setItem('projengine-theme','nonexistent-theme');});
 await page1.goto(base+'/login/');
 await expect(page1.locator('html')).toHaveAttribute('data-theme','default');
 await expect(page1.locator('#theme-select')).toHaveValue('default');
 expect(errors1).toEqual([]);
 await page1.close();

 const page2=await context.newPage();
 const errors2=[];page2.on('pageerror',e=>errors2.push(e.message));
 await page2.addInitScript(()=>{
  Storage.prototype.getItem=()=>{throw new DOMException('Blocked','SecurityError');};
  Storage.prototype.setItem=()=>{throw new DOMException('Blocked','SecurityError');};
 });
 await page2.goto(base+'/login/');
 await expect(page2.locator('html')).toHaveAttribute('data-theme','default');
 await page2.locator('#theme-select').selectOption('solarized-light');
 await expect(page2.locator('html')).toHaveAttribute('data-theme','solarized-light');
 expect(await page2.evaluate(()=>document.documentElement.style.colorScheme)).toBe('light');
 expect(errors2).toEqual([]);
 await page2.close();
});

test('saved theme applies before first paint on cold throttled login, dashboard, and admin loads',async({context})=>{
 const seed=await context.newPage();
 await loginAs(seed);
 await seed.evaluate(()=>localStorage.setItem('projengine-theme','solarized-light'));
 await seed.close();

 for(const target of [{name:'dashboard',url:base},{name:'admin',url:base+'/admin/'}]){
  const page=await context.newPage();
  const errors=[];page.on('pageerror',e=>errors.push(e.message));
  const cdp=await context.newCDPSession(page);
  await cdp.send('Network.enable');
  await cdp.send('Network.emulateNetworkConditions',{offline:false,latency:120,downloadThroughput:200000,uploadThroughput:200000});
  await page.addInitScript(()=>{
   window.__paintTrace=[];
   const mo=new MutationObserver(()=>{
    if(document.body && !window.__sawBody){
     window.__sawBody=true;
     window.__paintTrace.push({stage:'body-added',theme:document.documentElement.getAttribute('data-theme'),scheme:document.documentElement.style.colorScheme});
     mo.disconnect();
    }
   });
   mo.observe(document,{childList:true,subtree:true});
   document.addEventListener('DOMContentLoaded',()=>{
    window.__paintTrace.push({stage:'domcontentloaded',theme:document.documentElement.getAttribute('data-theme'),scheme:document.documentElement.style.colorScheme,bg:getComputedStyle(document.body).backgroundColor});
   });
   requestAnimationFrame(()=>{
    window.__paintTrace.push({stage:'raf',theme:document.documentElement.getAttribute('data-theme'),scheme:document.documentElement.style.colorScheme,bg:document.body?getComputedStyle(document.body).backgroundColor:''});
   });
  });
  await page.goto(target.url,{waitUntil:'load'});
  await page.waitForTimeout(100);
  const trace=await page.evaluate(()=>window.__paintTrace);
  expect(trace.length).toBeGreaterThanOrEqual(2);
  for(const entry of trace){
   expect(entry.theme).toBe('solarized-light');
   expect(entry.scheme).toBe('light');
   if(entry.bg) expect(entry.bg).toBe('rgb(253, 246, 227)');
  }
  await page.screenshot({path:`test-results/cold-load-${target.name}-solarized.png`});
  expect(errors).toEqual([]);
  await page.close();
 }
});

test('all four themes meet contrast targets and fit desktop and 390px mobile views',async({page})=>{
 const themes=['default','nord','solarized-light','adwaita'];
 const measureContrast=async()=>{
  return page.evaluate(()=>{
   const parse=s=>{
    const m=s&&s.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([0-9.]+))?\)/);
    return m?[+m[1],+m[2],+m[3],m[4]===undefined?1:+m[4]]:null;
   };
   const blend=(fg,bg)=>[
    fg[0]*fg[3]+bg[0]*(1-fg[3]),
    fg[1]*fg[3]+bg[1]*(1-fg[3]),
    fg[2]*fg[3]+bg[2]*(1-fg[3]),
    1,
   ];
   const lum=([r,g,b])=>{
    const f=v=>{const c=v/255;return c<=0.03928?c/12.92:Math.pow((c+0.055)/1.055,2.4);};
    return 0.2126*f(r)+0.7152*f(g)+0.0722*f(b);
   };
   const ratio=(c1,c2)=>{const l1=lum(c1),l2=lum(c2);return (Math.max(l1,l2)+0.05)/(Math.min(l1,l2)+0.05);};
   const effectiveBg=el=>{
    const layers=[];
    let cur=el;
    while(cur && cur.nodeType===1){
     const bg=parse(getComputedStyle(cur).backgroundColor);
     if(bg && bg[3]>0) layers.push(bg);
     cur=cur.parentElement;
    }
    const rootBg=parse(getComputedStyle(document.documentElement).backgroundColor)||[0,0,0,1];
    let acc=[rootBg[0],rootBg[1],rootBg[2],1];
    for(let i=layers.length-1;i>=0;i--) acc=blend(layers[i],acc);
    return acc;
   };
   const check=(sel,min,prop='color',bgOverride=null)=>{
    const el=document.querySelector(sel);
    if(!el) return null;
    const style=getComputedStyle(el);
    const fg=parse(prop==='fill'?style.fill:style.color);
    let bg=effectiveBg(el);
    if(bgOverride){
     const ov=document.querySelector(bgOverride);
     const ovFill=ov&&parse(getComputedStyle(ov).fill);
     if(ovFill) bg=ovFill[3]<1?blend(ovFill,bg):ovFill;
    }
    if(!fg) return null;
    const blendedFg=fg[3]<1?blend(fg,bg):fg;
    const r=Math.round(ratio(blendedFg,bg)*100)/100;
    return {sel,min,ratio:r};
   };
   const checkPlaceholder=(sel,min)=>{
    const el=document.querySelector(sel);
    if(!el) return null;
    const ps=getComputedStyle(el,'::placeholder');
    const fg=parse(ps.color);
    if(!fg) return null;
    const op=parseFloat(ps.opacity);
    const alpha=(isNaN(op)?1:op)*fg[3];
    const bg=effectiveBg(el);
    const blendedFg=alpha<1?blend([fg[0],fg[1],fg[2],alpha],bg):fg;
    const r=Math.round(ratio(blendedFg,bg)*100)/100;
    return {sel:sel+'::placeholder',min,ratio:r};
   };
   const checkBoundary=(sel,min)=>{
    const el=document.querySelector(sel);
    if(!el || !el.parentElement) return null;
    const bc=parse(getComputedStyle(el).borderTopColor);
    if(!bc || bc[3]===0) return null;
    const parentBg=effectiveBg(el.parentElement);
    const blended=bc[3]<1?blend(bc,parentBg):bc;
    const r=Math.round(ratio(blended,parentBg)*100)/100;
    return {sel:sel+'[border]',min,ratio:r};
   };
   return [
    check('h1',3.0),
    check('.intro',4.5),
    check('.task-card h3',4.5),
    check('.task-card p',4.5),
    check('.task-card-bottom',4.5),
    check('.pill.active',4.5),
    check('.pill.ready',4.5),
    check('.connection',4.5),
    check('.user-badge',4.5),
    check('.text-link',4.5),
    check('.panel-note',4.5),
    check('.flow-name',4.5,'fill','.flow-box'),
    check('.flow-count',3.0,'fill','.flow-box'),
    check('.flow-hint',4.5,'fill','.flow-box'),
    check('.diagram-caption',4.5,'fill'),
    check('.primary-button',4.5),
    check('.secondary-button',4.5),
    checkPlaceholder('.search input',4.5),
    checkPlaceholder('#document-query',4.5),
    checkBoundary('#theme-select',3.0),
    checkBoundary('.search',3.0),
    checkBoundary('.filters select',3.0),
    checkBoundary('#login-username',3.0),
    checkBoundary('#login-password',3.0),
    checkBoundary('#document-query',3.0),
    checkBoundary('#markdown-source',3.0),
    checkBoundary('.secondary-button',3.0),
   ].filter(Boolean);
  });
 };

 const summary={};
 // Check signed-out /login/ page across all 4 themes at desktop and 390px mobile.
 for(const id of themes){
  await page.setViewportSize({width:390,height:844});
  await page.goto(base+'/login/');
  await page.locator('#theme-select').selectOption(id);
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  await page.evaluate(()=>{if(document.activeElement) document.activeElement.blur();});
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  const loginChecks=await measureContrast();
  for(const item of loginChecks) expect(item.ratio,`${id} login ${item.sel}`).toBeGreaterThanOrEqual(item.min);
  summary[id]={login:loginChecks};
  if(id==='default'||id==='solarized-light'){
   await page.screenshot({path:`test-results/theme-${id}-login-mobile.png`});
  }
 }

 // Theme-switch frame contrast check on /login/ primary button.
 for(const [from,to] of [['default','adwaita'],['adwaita','default'],['nord','solarized-light']]){
  await page.locator('#theme-select').selectOption(from);
  await expect(page.locator('html')).toHaveAttribute('data-theme',from);
  const frames=await page.evaluate(async next=>{
   const parse=s=>{const m=s&&s.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([0-9.]+))?\)/);return m?[+m[1],+m[2],+m[3],m[4]===undefined?1:+m[4]]:null;};
   const lum=([r,g,b])=>{const f=v=>{const c=v/255;return c<=0.03928?c/12.92:Math.pow((c+0.055)/1.055,2.4);};return 0.2126*f(r)+0.7152*f(g)+0.0722*f(b);};
   const ratio=(c1,c2)=>{const l1=lum(c1),l2=lum(c2);return Math.round(((Math.max(l1,l2)+0.05)/(Math.min(l1,l2)+0.05))*100)/100;};
   const btn=document.querySelector('.primary-button');
   const sample=()=>{const st=getComputedStyle(btn);return ratio(parse(st.color),parse(st.backgroundColor));};
   const sel=document.querySelector('#theme-select');
   sel.value=next;
   sel.dispatchEvent(new Event('change',{bubbles:true}));
   const out=[sample()];
   await new Promise(r=>requestAnimationFrame(()=>r()));
   out.push(sample());
   for(const ms of [25,70,150]){
    await new Promise(r=>setTimeout(r,ms));
    out.push(sample());
   }
   return out;
  },to);
  for(const r of frames) expect(r,`${from}->${to} button frame contrast`).toBeGreaterThanOrEqual(4.5);
 }

 // Now sign in and check overview, workflow, board mobile, teams admin, and editor across all 4 themes!
 await loginAs(page);
 for(const id of themes){
  await page.setViewportSize({width:1440,height:1000});
  await page.goto(base);
  await page.locator('#theme-select').selectOption(id);
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  const overviewChecks=await measureContrast();
  for(const item of overviewChecks) expect(item.ratio,`${id} overview ${item.sel}`).toBeGreaterThanOrEqual(item.min);
  await page.screenshot({path:`test-results/theme-${id}-overview-desktop.png`});

  await page.locator('nav a[data-view="workflow"]').click();
  await expect(page.getByRole('img',{name:'Workspace task workflow'})).toBeVisible();
  const workflowChecks=await measureContrast();
  for(const item of workflowChecks) expect(item.ratio,`${id} workflow ${item.sel}`).toBeGreaterThanOrEqual(item.min);
  await page.screenshot({path:`test-results/theme-${id}-workflow-desktop.png`});

  // Narrow 390px mobile board check (no horizontal overflow, unclipped selector).
  await page.setViewportSize({width:390,height:844});
  await page.goto(base+'/?view=board');
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  const box=await page.locator('#theme-select').boundingBox();
  expect(box && box.x>=0 && box.x+box.width<=390 && box.width>=60 && box.height>=20).toBe(true);
  await page.screenshot({path:`test-results/theme-${id}-board-mobile.png`});

  // Teams & users page check at 390px and 1440px.
  await page.goto(base+'/admin/?section=team');
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  const teamChecks=await measureContrast();
  for(const item of teamChecks) expect(item.ratio,`${id} team ${item.sel}`).toBeGreaterThanOrEqual(item.min);

  summary[id]={...summary[id],overview:overviewChecks,workflow:workflowChecks,team:teamChecks};
 }

 await page.setViewportSize({width:1440,height:1000});
 await page.goto(base+'/admin/?file=README.md');
 await expect(page.locator('#markdown-source')).toBeVisible();
 for(const id of themes){
  await page.locator('#theme-select').selectOption(id);
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  const editorChecks=await measureContrast();
  for(const item of editorChecks) expect(item.ratio,`${id} editor ${item.sel}`).toBeGreaterThanOrEqual(item.min);
  summary[id].editor=editorChecks;
  if(id==='nord'){
   await page.setViewportSize({width:390,height:844});
   expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
   await page.screenshot({path:'test-results/theme-nord-editor-mobile.png'});
   await page.setViewportSize({width:1440,height:1000});
  }
 }
 console.log('THEME_CONTRAST_SUMMARY',JSON.stringify(summary));
});

test('Ready to start keeps search and task selection through history, reload and live claims',async({page})=>{
 const file=(state,id)=>path.join(dir,'tasks',state,id+'.md');
 const row=page.locator('.queue-row[data-task-id="queue-item"]');
 await fs.writeFile(file('ready','queue-item'),task('queue-item','Check eligibility','','queue-demo'));
 try {
  await loginAs(page);
  await page.locator('.stat').filter({hasText:'Ready to start'}).click();
  await expect(row).toBeVisible();
  await page.getByRole('searchbox').fill('eligibility');
  await expect(page).toHaveURL(/q=eligibility/);
  await expect(page).toHaveURL(/claimable=1/);
  await row.locator('a').click();
  await expect(page.locator('#detail-title')).toHaveText('Check eligibility');
  await page.reload();
  await expect(page.locator('#detail-title')).toHaveText('Check eligibility');
  await page.goBack();
  await expect(page.locator('#detail-title')).toHaveCount(0);
  await fs.writeFile(file('active','queue-other'),task('queue-other','Hidden by search','alex','queue-demo'));
  await expect(row).toHaveCount(0);
  await page.getByText('All Ready ↗').click();
  await expect(page).toHaveURL(/state=ready/);
  await expect(page.locator('[data-task-id="queue-item"] .task-hint')).toContainText('queue-other');
  await page.locator('#state-filter').selectOption('claimable');
  await expect(page).toHaveURL(/claimable=1/);
  await fs.unlink(file('active','queue-other'));
  await expect(row).toBeVisible();
  await page.setViewportSize({width:390,height:844});
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBeTruthy();
  await row.getByRole('button').click();
  await expect(row).toHaveCount(0);
  expect(await fs.readFile(file('active','queue-item'),'utf8')).toContain('owner: "admin"');
 } finally {
  for(const [state,id] of [['ready','queue-item'],['active','queue-item'],['active','queue-other']])
   await fs.rm(file(state,id),{force:true});
 }
});

test('release with handoff, shared attention and manual wait clearing',async({page,context})=>{
 const file=(state,id)=>path.join(dir,'tasks',state,id+'.md');
 const other=await context.newPage();
 await fs.writeFile(file('active','guide'),task('guide','Guide','admin','help'));
 await fs.writeFile(file('ready','lookup'),task('lookup','Lookup','','help'));
 try {
  await loginAs(page);
  await other.goto(base+'/?view=board&attention=mine');
  await page.goto(base+'/?view=board&task=guide');
  await page.locator('[data-release-edit]').click();
  await expect(page.locator('#edit-sec-handoff')).toBeFocused();
  await page.locator('#edit-sec-handoff').fill('Parked to make room');
  await page.locator('.metadata-fields summary').click();
  await page.locator('#metadata-blocked_by').fill('lookup');
  await page.locator('#metadata-priority').selectOption('high');
  await page.locator('#metadata-unblock_owner').fill('admin');
  await page.locator('#metadata-unblock_action').fill('Review draft');
  await page.getByRole('button',{name:'Save handoff and release claim'}).click();
  const row=other.locator('.queue-row[data-task-id="guide"]');
  await expect(row).toContainText('Waiting for lookup');
  await expect(row).toContainText('Review draft');
  await expect(other.locator('.queue-tabs [aria-current] span')).toHaveText('1');
  const saved=await fs.readFile(file('ready','guide'),'utf8');
  expect(saved).toContain('owner: ""');
  expect(saved).toContain('Parked to make room');
  await page.goto(base+'/?view=board&claimable=1');
  await expect(page.locator('.queue-row[data-task-id="lookup"]')).toHaveCount(1);
  await expect(page.locator('.queue-row[data-task-id="guide"]')).toHaveCount(0);
  await fs.rename(file('ready','lookup'),file('done','lookup'));
  await expect(row).not.toContainText('Waiting for lookup');
  await expect(row).toContainText('Review draft');
  await row.locator('a').click();
  await other.locator('[data-open-edit]').click();
  await other.getByRole('button',{name:'Clear manual wait'}).click();
  await other.getByRole('button',{name:'Save task'}).click();
  await expect(page.locator('.queue-row[data-task-id="guide"]')).toHaveCount(1);
  await expect(row).toHaveCount(0);
  await fs.rename(file('done','lookup'),file('inbox','lookup'));
  await expect(page.locator('.queue-row[data-task-id="guide"]')).toHaveCount(0);
  await expect(other.locator('.queue-tabs a').filter({hasText:'Attention'}).locator('span')).toHaveText('1');
 } finally {
  await other.close();
  for (const state of ['inbox','ready','active','done']) for (const id of ['guide','lookup']) await fs.rm(file(state,id),{force:true});
 }
});

test('keyboard, list trees, unread tasks and trusted draft recovery across themes',async({page})=>{
 test.setTimeout(90000);
 const child=path.join(dir,'tasks','ready','leaf.md');
 await fs.writeFile(child,task('leaf','Child draft','','demo').replace('area:','parent: "live"\npriority: "urgent"\narea:'));
 try {
  await loginAs(page,adminUser,password,base+'/?view=board');
  await expect(page.locator('[data-task-id="leaf"] .unread')).toBeVisible();
  await page.keyboard.press('/');
  await expect(page.locator('#filters [name=q]')).toBeFocused();
  await page.keyboard.type('c?');
  await expect(page.locator('dialog,.task-modal')).toHaveCount(0);
  await page.locator('[name=q]').fill('');
  await page.locator('h1').click();
  await page.keyboard.press('?');
  await expect(page.locator('.commands')).toContainText('Keyboard shortcuts');
  await page.keyboard.press('Escape');
  await page.keyboard.press('Control+k');
  await page.locator('.commands input').fill('chdr');
  await page.keyboard.press('Enter');
  await expect(page.locator('.detail-panel')).toHaveAttribute('data-task-id','leaf');
  await expect(page.locator('#recent-tasks')).toContainText('Child draft');
  await page.keyboard.press('Escape');
  await expect(page.locator('.detail-panel')).toHaveCount(0);
  await page.keyboard.press('Meta+k');
  await page.locator('.commands input').fill('task list');
  await page.keyboard.press('Enter');
  await expect(page.locator('h1')).toHaveText('Task list');
  for (const [key,value] of Object.entries({group:'parent',sort:'priority',dir:'asc',updated:'custom'})) {
   await page.locator('#list-tools [name='+key+']').selectOption(value);
   await expect(page).toHaveURL(new RegExp(key+'='+value));
  }
  await page.locator('#list-tools [name=from]').fill('2026-12-01');
  await expect(page).toHaveURL(/from=2026-12-01/);
  await page.reload();
  await expect(page.locator('#list-tools [name=group]')).toHaveValue('parent');
  const row=page.locator('.list-line[data-task-id="leaf"]');
  await expect(row).toBeVisible();
  await expect(row.locator('.unread')).toHaveCount(0);
  await page.locator('[data-task-id="live"] .tree-toggle').click();
  await expect(row).toBeHidden();
  await page.locator('[data-task-id="live"] .tree-toggle').click();
  await expect(row).toBeVisible();
  await page.keyboard.press('c');
  await page.locator('[data-recover]').check();
  await page.locator('#create-task-title').fill('Recovered from reload');
  page.once('dialog',d=>d.accept());
  await page.reload();
  await page.keyboard.press('c');
  await expect(page.locator('#create-task-title')).toHaveValue('Recovered from reload');
  await page.locator('[data-recover]').uncheck();
  await page.keyboard.press('Escape');
  for (const width of [1440,390]) {
   await page.setViewportSize({width,height:900});
   for (const theme of ['default','nord','solarized-light','adwaita']) {
    await page.locator('[data-theme-select]').selectOption(theme);
    await expect(row).toBeVisible();
    expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
   }
  }
 } finally {await fs.rm(child,{force:true});}
});

test('tracked templates, deliverables and activity on a phone',async({page})=>{
 const templates=path.join(dir,'templates','tasks');
 await fs.mkdir(templates,{recursive:true});
 const file=path.join(templates,'release.md');
 await fs.copyFile('examples/workspace/templates/tasks/release.md',file);
 execFileSync('git',['-C',dir,'add','templates/tasks/release.md']);
 await page.setViewportSize({width:390,height:900});
 await loginAs(page);
 await page.keyboard.press('c');
 await page.getByLabel('Task template').selectOption('release');
 await page.getByLabel('version',{exact:true}).fill('v2');
 await page.getByRole('button',{name:'Apply template'}).click();
 await expect(page.locator('#create-sec-outcome')).toHaveValue(/Release v2 on \d{4}-\d\d-\d\d/);
 await page.keyboard.press('Escape');
 for (const view of ['activity','activity&tab=timeline','deliverables']){
  await page.goto(base+'/?view='+view);
  await expect(page.locator('h1')).toHaveText(view==='deliverables'?'Deliverables':view.includes('timeline')?'Activity Time claimed · 7 days':'Activity');
  expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
 }
});

test('filtered titles follow live navigation, search, projects and reset',async({page})=>{
 const project='checkout-and-notification-service';
 const file=path.join(dir,'tasks','ready','title-test.md');
 const write=title=>fs.writeFile(file,task('title-test',title,'sam',project));
 await write('Verify heading');
 try {
  await loginAs(page,adminUser,password,base+'/?project=demo&view=board');
  const heading=page.locator('.coast h1');
  const validate=async title=>{
   await expect(heading).toHaveAttribute('data-heading',title);
   await expect(page.locator('#breadcrumb')).toHaveText(title);
   await expect.poll(()=>page.title()).toBe(title+' · Workspace · ProjEngine');
  };
  await validate('demo · Task board');
  await expect(heading.locator('.project-name')).toHaveText('demo');
  await page.locator('#project-filter').selectOption(project);
  await page.locator('#owner-filter').selectOption('sam');
  await page.locator('#state-filter').selectOption('ready');
  await page.locator('[name=q]').fill('Verify');
  const title=project+' · Task board · Ready · Owner sam · Search “Verify”';
  await validate(title);
  await expect(heading.locator('.filter-summary')).toHaveText('Ready · Owner sam · Search “Verify”');
  await write('Verify live heading');
  await expect(page.locator('.task-card h3')).toHaveText('Verify live heading');
  await validate(title);
  await page.reload();
  await validate(title);
  await page.setViewportSize({width:390,height:844});
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  await page.locator('.queue-tabs a').filter({hasText:'List'}).click();
  await validate(title.replace('Task board','Task list'));
  await page.goBack();
  await validate(title);
  await page.locator('.clear-filter').click();
  await validate('Task board');
  await expect(heading).toHaveText('Task board');
  await page.goto(base+'/?view=activity&project=demo&actor=alex&action=edit&from=2026-01-01');
  await validate('demo · Activity · Actor alex · Action edit · From 2026-01-01');
  await page.goto(base+'/?view=deliverables&project=demo&kind=pr&stack=next');
  await validate('demo · Deliverables · Task next · Type pr');
  await page.goto(base+'/admin/?q=readme');
  await expect(page.locator('h1')).toContainText('Search “readme”');
  await expect(page).toHaveTitle(/Search “readme”/);
 } finally {await fs.rm(file,{force:true});}
});

test('16-bit pixel assets, geometry, reduced motion, and compact views stay unified',async({page})=>{
 for (const [asset,type] of [['/public/icons.svg','image/svg+xml'],['/public/coast-full.png','image/png']]) {
  const res=await fetch(base+asset);
  expect(res.status,asset).toBe(200);
  expect(res.headers.get('content-type')||'',asset).toContain(type);
 }
 await page.setViewportSize({width:1440,height:900});
 await page.goto(base+'/login/');
 expect(await page.evaluate(()=>getComputedStyle(document.querySelector('.login-coast'),'::before').backgroundImage)).toContain('coast-full.png');

 await loginAs(page);
 await page.goto(base+'/?view=board');
 await expect(page.locator('.page-heading.coast.coast-compact')).toBeVisible();
 await expect(page.locator('.sidebar nav .nav-icon').first()).toBeVisible();
 expect(await page.evaluate(()=>getComputedStyle(document.querySelector('.task-card')).borderRadius)).toBe('2px');

 await page.keyboard.press('Control+k');
 await expect(page.locator('.commands')).toBeVisible();
 expect(await page.evaluate(()=>getComputedStyle(document.querySelector('.commands')).borderRadius)).toBe('2px');
 await page.keyboard.press('Escape');

 await page.goto(base+'/?view=projects');
 const progress=page.locator('.pixel-progress[role="progressbar"]').first();
 await expect(progress).toBeVisible();
 await expect(progress).toHaveAttribute('aria-valuenow',/^\d+$/);

 await page.goto(base+'/?view=workflow');
 await expect(page.locator('.workflow-diagram svg rect.flow-box').first()).toHaveAttribute('rx','2');

 await page.goto(base+'/admin/?section=team');
 await expect(page.locator('.page-heading.coast.coast-compact')).toBeVisible();
 expect(await page.evaluate(()=>getComputedStyle(document.querySelector('.user-row')).borderRadius)).toBe('2px');

 await page.emulateMedia({reducedMotion:'reduce'});
 expect(await page.evaluate(()=>getComputedStyle(document.querySelector('.coast'),'::after').animationName)).toBe('none');
 await page.emulateMedia({reducedMotion:'no-preference'});

 await page.setViewportSize({width:390,height:844});
 for (const route of ['/?view=board','/?view=projects','/?view=workflow','/admin/?section=team']) {
  await page.goto(base+route);
  expect(await page.evaluate(()=>getComputedStyle(document.querySelector('.coast'),'::before').backgroundImage),route).toContain('coast-full.png');
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),route).toBe(true);
 }
});

test('narrow boards fit, keep the stage filter and put matching cards first',async({page})=>{
 await loginAs(page,adminUser,password,base+'/?view=board&project=demo&state=ready');
 const title='demo · Task board · Ready';
 const queues=page.getByRole('group',{name:'Work queues'});
 await queues.getByText('List',{exact:true}).click();
 await expect(page.locator('.list-panel')).toBeVisible();
 await expect(page.locator('nav [data-view=board]')).toHaveAttribute('aria-current','page');
 await queues.getByText('Board',{exact:true}).click();
 await expect(page.locator('.coast h1')).toHaveAttribute('data-heading',title);
 for (const width of [320,360,390,520,820,1024]){
  await page.setViewportSize({width,height:844});
  const layout=await page.evaluate(()=>{
   const top=selector=>document.querySelector(selector).getBoundingClientRect().top;
   return {
    width:document.documentElement.scrollWidth,
    statsFit:[...document.querySelectorAll('.stat')].every(stat=>stat.scrollWidth<=stat.clientWidth),
    stageFirst:top('[data-column-state=ready]')<=top('[data-column-state=inbox]'),
    navSize:parseFloat(getComputedStyle(document.querySelector('.sidebar nav a')).fontSize),
    bar:document.querySelector('.topbar').offsetHeight,
   };
  });
  expect(layout.width).toBeLessThanOrEqual(width);
  expect(layout.statsFit).toBe(true);
  expect(layout.stageFirst).toBe(true);
  expect(layout.navSize).toBeGreaterThan(0);
  expect(layout.bar).toBeLessThan(110);
 }
});

test('the mobile workflow exposes all four stages without horizontal scrolling',async({page})=>{
 await page.setViewportSize({width:320,height:844});
 await loginAs(page,adminUser,password,base+'/?view=workflow');
 const steps=page.getByRole('list',{name:'Task stages'}).getByRole('link');
 await expect(steps).toHaveCount(4);
 await expect(page.locator('.workflow-diagram')).toBeHidden();
 // Workspace warnings above the diagram can push it below the fold.
 await page.locator('.workflow-steps').scrollIntoViewIfNeeded();
 expect(await page.evaluate(()=>window.scrollX)).toBe(0);
 for(const [index,state] of ['inbox','ready','active','done'].entries()){
  await expect(steps.nth(index)).toBeInViewport({ratio:1});
  await expect(steps.nth(index)).toHaveAttribute('href','/?view=board&state='+state);
 }
 await steps.nth(2).click();
 await expect(page.locator('#state-filter')).toHaveValue('active');
 await expect(page.locator('.selected-stage')).toHaveAttribute('data-column-state','active');
});

test('mobile list controls stay open through filtering and adapt to desktop',async({page})=>{
 await page.setViewportSize({width:390,height:844});
 await loginAs(page,adminUser,password,base+'/?view=list');
 const toggle=page.locator('.list-toggle');
 const tools=page.locator('#list-tools');
 await expect(tools).toBeHidden();
 await toggle.click();
 await tools.locator('[name=updated]').selectOption('custom');
 await expect(tools.locator('[name=from]')).toBeVisible();
 await expect(toggle).toHaveAttribute('aria-expanded','true');
 await toggle.click();
 await expect(tools).toBeHidden();
 await page.setViewportSize({width:1280,height:900});
 await expect(toggle).toBeHidden();
 await expect(tools).toBeVisible();
 await expect(tools.locator('[name=updated]')).toHaveValue('custom');
});

test('follow projects and people without setup, then group live work across sessions',async({page,browser})=>{
 const config=path.join(dir,'projengine.json');
 const files=['stall','stage','other'].map(id=>path.join(dir,'tasks','done','fair-'+id+'.md'));
 const second=await browser.newPage();
 const url=base+'/?view=following';
 try {
  await fs.writeFile(files[0],task('fair-stall','Book stalls','clerk-1','stalls'));
  await fs.writeFile(files[1],task('fair-stage','Build stage','river','stage'));
  await fs.writeFile(files[2],task('fair-other','Bake bread','clerk-2','bread'));
  await loginAs(page,adminUser,password,base+'/?view=board');
  const card=page.locator('.task-card[data-task-id=fair-stall]');
  await card.locator('.project-tag a').click();
  await expect(page).toHaveURL(/project=stalls/);
  const button=page.locator('.follow-selection button');
  await button.click();
  await expect(button).toHaveAttribute('aria-pressed','true');
  await page.locator('[data-view=following]').click();
  await expect(page.locator('.follow-row')).toHaveCount(1);
  await page.locator('.follow-title').click();
  const unfollow=page.locator('.detail-meta [data-follow="project:stalls"]');
  await unfollow.click();
  await expect(unfollow).toHaveAttribute('aria-pressed','false');
  await page.keyboard.press('Escape');
  await expect(page.locator('.follow-row')).toHaveCount(0);
  await fs.writeFile(config,JSON.stringify({version:1,projects:[{id:'fair',name:'Book Fair',systems:['stalls','stage'],aliases:['Festival'],default:'stalls'}],assignees:[{id:'desk',name:'Office',prefixes:['clerk-']}]}));
  const manager=page.locator('.follow-manager');
  await expect(manager).toContainText('Book Fair');
  await loginAs(second,adminUser,password,url);
  await manager.locator('[data-find-follow]').fill('book');
  const choice=manager.locator('[data-follow="collection:fair"]');
  await choice.click();
  await expect(second.locator('.follow-row')).toHaveCount(2);
  await manager.locator('[data-find-follow]').fill('office');
  await manager.locator('[data-follow="assignee:desk"]').click();
  await expect(second.locator('.follow-row')).toHaveCount(3);
  await expect(second.locator('[data-task-id="fair-stall"]')).toContainText('Project + assignee');
  await expect(second.locator('#follow-count')).toHaveText('2');
  await second.locator('.follow-panel').getByText('Unread',{exact:true}).click();
  await expect(second.locator('.follow-row')).toHaveCount(2);
  await page.locator('[data-task-id=fair-stage] .follow-title').click();
  await expect(second.locator('.follow-row')).toHaveCount(1);
  await page.keyboard.press('Escape');
  await page.goto(url);
  await page.locator('#project-filter').selectOption('fair');
  await expect(page).toHaveURL(/collection=fair/);
  await page.locator('#owner-filter').selectOption('desk');
  await expect(page.locator('.follow-row')).toHaveCount(1);
  await expect(page.locator('h1')).toContainText('Book Fair');
  await expect(page.locator('h1')).toContainText('Office');
  await fs.writeFile(files[1],task('fair-stage','Build stage','clerk-3','stage'));
  await expect(page.locator('.follow-row')).toHaveCount(2);
  await expect(second.locator('.follow-row')).toHaveCount(2);
  await page.goto(url);
  for(const width of [1440,390,320]){
   await page.setViewportSize({width,height:860});
   expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
   await page.screenshot({path:'test-results/following-'+width+'.png'});
  }
  await page.locator('.follow-manager summary').click();
  await page.locator('[data-follow="collection:fair"]').click();
  await expect(page.locator('[data-follow="collection:fair"]')).toHaveAttribute('aria-pressed','false');
  await page.locator('[data-follow="assignee:desk"]').click();
  await expect(second.locator('.follow-row')).toHaveCount(0);
 } finally {
  await second.close();
  for(const file of [config,...files]) await fs.rm(file,{force:true});
 }
});

test('an incoming morph cannot erase a pending search after focus moves',async({page})=>{
 await loginAs(page);
 const box=page.getByRole('searchbox');
 await box.fill('Live');
 await page.locator('#theme-select').focus();
 await page.evaluate(()=>talkDOM.methods['refresh:'](document.querySelector('#workspace')));
 await expect(page).toHaveURL(/q=Live/);
 await expect(box).toHaveValue('Live');
 await expect(page.locator('#theme-select')).toBeFocused();
});

test('a friendly project defaults to its intended system and suggests reuse on capture',async({page})=>{
 const config=path.join(dir,'projengine.json');
 const cfg={version:1,projects:[{id:'library',name:'Library Week',systems:['demo','archive'],default:'demo',aliases:['Readathon']}]};
 try{
  await fs.writeFile(config,JSON.stringify(cfg));
  await loginAs(page,adminUser,password,base+'/?view=board&collection=library');
  await expect(page.locator('h1')).toContainText('Library Week');
  await page.locator('[data-open-create]').click();
  const field=page.locator('#create-task-system');
  await expect(field).toHaveValue('demo');
  await field.fill('Readathon');
  await expect(page.locator('.project-advice')).toContainText('Library Week · demo');
  await expect(page.getByLabel('Create a separate project')).toBeHidden();
  await field.fill('new-independent-event');
  await expect(page.getByLabel('Create a separate project')).toBeVisible();
  await field.fill('LibraryWeek');
  await page.locator('.project-advice button').filter({hasText:'demo'}).click();
  await expect(field).toHaveValue('demo');
  await page.keyboard.press('Escape');
 }finally{await fs.rm(config,{force:true});}
});

test('project organization previews group and separate choices without touching task files',async({page})=>{
 const cfg=path.join(dir,'projengine.json');
 const errors=[];
 page.on('pageerror',error=>errors.push(error.message));
 const file=path.join(dir,'tasks','ready','reading-room.md');
 const before=task('reading-room','Open the reading room','','library-events');
 await fs.writeFile(file,before);
 try{
  await loginAs(page,adminUser,password,base+'/?view=projects');
  const review=page.locator('.directory-review');
  await expect(review.locator('[value=library-events]')).toBeAttached();
  await review.locator('summary').click();
  await review.locator('[value=library-events]').check();
  await review.locator('[name=label]').fill('Reading room');
  await review.getByRole('button',{name:'Group',exact:true}).click();
  await expect(review.locator('[data-review-status]')).toContainText('Reading room · library-events');
  const pending=page.waitForEvent('download');
  await review.getByRole('button',{name:/Download/}).click();
  const download=await pending;
  expect(download.suggestedFilename()).toBe('projengine.json');
  const proposed=JSON.parse(await fs.readFile(await download.path(),'utf8'));
  expect(proposed.projects).toContainEqual({id:'library-events',name:'Reading room',systems:['library-events']});
  await review.getByRole('button',{name:'Keep separate'}).click();
  await expect(review.locator('[data-review-status]')).toContainText('Keep separate');
  await review.getByRole('button',{name:'Skip'}).click();
  await expect(review.locator('[data-proposal]')).toBeHidden();
  expect(await fs.readFile(file,'utf8')).toBe(before);
  await expect(fs.stat(cfg)).rejects.toMatchObject({code:'ENOENT'});
  await page.locator('[data-view=following]').click();
  await expect(page.locator('[data-manage-follows]')).toBeVisible();
  await page.locator('[data-view=projects]').click();
  await expect(review).toBeVisible();
  expect(errors).toEqual([]);
 }finally{await fs.rm(file,{force:true});}
});
