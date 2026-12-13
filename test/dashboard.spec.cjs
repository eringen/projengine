const {test,expect}=require('@playwright/test');
const fs=require('node:fs/promises');
const os=require('node:os');
const path=require('node:path');
const net=require('node:net');
const {spawn,execFileSync}=require('node:child_process');
let dir,server,base,configDir;
const password='browser-test-admin-password-not-for-production';
const task=(id,title,owner='alex')=>`---\nid: "${id}"\ntitle: "${title}"\narea: "code"\nsystem: "demo"\nowner: "${owner}"\ncreated: "2026-12-13"\nupdated: "2026-12-13"\n---\n## Outcome\nFollow project activity\n## Context\nBrowser fixture\n## Scope\nTest scope\n## Approach\nBuild\n## Completion checks\nCheck live behavior\n## Handoff\n**Initial handoff**\n## Result\nDelivered\n## Evidence\nVerified\n`;
test.beforeAll(async()=>{
 dir=await fs.mkdtemp(path.join(os.tmpdir(),'projengine-test-'));
 for(const s of ['inbox','ready','active','done'])await fs.mkdir(path.join(dir,'tasks',s),{recursive:true});
 const socket=net.createServer();await new Promise(resolve=>socket.listen(0,'127.0.0.1',resolve));const port=socket.address().port;await new Promise(resolve=>socket.close(resolve));
 await fs.writeFile(path.join(dir,'tasks','active','live.md'),task('live','Live task'));
 await fs.writeFile(path.join(dir,'tasks','ready','next.md'),task('next','Next task','sam'));
 await fs.writeFile(path.join(dir,'README.md'),'# Workspace guide\n\nOriginal text.\n');
 await fs.writeFile(path.join(dir,'preferences.md'),'# Preferences\n\nKeep commits focused.\n');
 await fs.writeFile(path.join(dir,'HANDOFF.md'),'# Agent handoff\n\nThis is a generated record.\n');
 await fs.mkdir(path.join(dir,'workflows'));
 await fs.writeFile(path.join(dir,'workflows','execute.md'),'# Execute\n\nClaim work before editing.\n');
 execFileSync('git',['-C',dir,'init','-q']);execFileSync('git',['-C',dir,'add','.']);
 configDir=await fs.mkdtemp(path.join(os.tmpdir(),'projengine-admin-test-'));
 await fs.writeFile(path.join(configDir,'password'),password,{mode:0o600});
 await fs.writeFile(path.join(configDir,'session'),'browser-test-session-secret-separate-long-enough',{mode:0o600});
 base=`http://127.0.0.1:${port}`;
 server=spawn('./bin/projengine',['-workspace',dir,'-listen',`127.0.0.1:${port}`,'-admin-password-file',path.join(configDir,'password'),'-session-secret-file',path.join(configDir,'session'),'-backup-dir',path.join(configDir,'backups'),'-workspace-lock',path.join(configDir,'workspace.lock'),'-sync-status-file',path.join(configDir,'sync-status.json')],{stdio:'ignore'});
 await expect.poll(async()=>{try{return(await fetch(base+'/healthz/')).status}catch{return 0}}).toBe(200);
});
test.beforeEach(async()=>{await fs.writeFile(path.join(configDir,'sync-status.json'),JSON.stringify({state:'current',checkedAt:new Date().toISOString()}));});
test.afterAll(async()=>{if(server&&server.exitCode===null){server.kill('SIGTERM');await new Promise(resolve=>server.once('exit',resolve));}if(dir)await fs.rm(dir,{recursive:true,force:true});if(configDir)await fs.rm(configDir,{recursive:true,force:true});});
test('navigation, filters, Markdown details, keyed live updates and recovery',async({page})=>{
 const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.goto(base);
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
 await page.waitForTimeout(2600);
 await expect(page.getByRole('searchbox')).toBeFocused();
 await expect(page.getByRole('searchbox')).toHaveValue('Live task');
 await page.locator('.task-card').evaluate(el=>{el.identity='preserved'});
 await fs.writeFile(path.join(dir,'tasks','active','live.md'),task('live','Live task').replace('Initial handoff','Updated handoff'));
 await page.locator('.task-card').click();
 await expect(page.getByRole('dialog')).toBeVisible();
 await expect(page.locator('.prose strong')).toHaveText('Updated handoff',{timeout:8000});
 expect(await page.locator('.task-card').evaluate(el=>el.identity)).toBe('preserved');
 await page.keyboard.press('Escape');
 await expect(page.getByRole('dialog')).toHaveCount(0);
 await page.locator('.clear-filter').click();
 await expect(page.locator('.task-card')).toHaveCount(2);
 await fs.rename(path.join(dir,'tasks','active','live.md'),path.join(dir,'tasks','done','live.md'));
 await expect(page.locator('[data-morph-key="column-done"] .task-card')).toContainText('Live task',{timeout:8000});
 await page.locator('nav a[data-view="projects"]').click();
 await expect(page.locator('.project-card')).toContainText('1 of 2 tasks complete');
 await page.goBack();await expect(page.locator('.board')).toBeVisible();
 await fs.rename(path.join(dir,'tasks'),path.join(dir,'tasks-offline'));
 await expect(page.locator('.warnings')).toContainText('last readable snapshot',{timeout:8000});
 await expect(page.locator('#connection')).toContainText('Source unavailable');
 await fs.rename(path.join(dir,'tasks-offline'),path.join(dir,'tasks'));
 await expect(page.locator('#connection')).toContainText('Live updates',{timeout:8000});
 expect(errors).toEqual([]);
 await page.screenshot({path:'test-results/desktop.png',fullPage:true});
});
test('mobile layout and keyboard-accessible details',async({page})=>{
 await page.setViewportSize({width:390,height:844});await page.goto(base+'/?view=board');
 await expect(page.locator('.board')).toBeVisible();
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.locator('.task-card').first().click();await expect(page.getByRole('dialog')).toBeVisible();
 await expect(page.getByRole('dialog')).toBeFocused();
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.screenshot({path:'test-results/mobile.png'});
 await page.getByRole('link',{name:'Close task details',exact:true}).last().click();
 await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('workflow links and authenticated Markdown editing preserve drafts and conflicts',async({page})=>{
 const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.goto(base);await page.locator('nav a[data-view="workflow"]').click();
 await expect(page.getByRole('img',{name:'Workspace task workflow'})).toBeVisible();
 await page.getByRole('link',{name:'Active tasks',exact:true}).click();
 await expect(page.locator('#state-filter')).toHaveValue('active');
 await page.locator('nav a[data-view="documents"]').click();
 await expect(page.getByLabel('Admin password')).toBeVisible();
 await page.getByLabel('Admin password').fill(password);await page.getByRole('button',{name:'Sign in →'}).click();
 await page.locator('.document-list a').filter({hasText:'README.md'}).click();
 const source=page.locator('#markdown-source');await expect(source).toContainText('Original text.');
 await source.fill('# Workspace guide\n\n**Edited in browser.**\n');
 await page.getByRole('button',{name:'Refresh preview'}).click();await expect(page.locator('#markdown-preview strong')).toHaveText('Edited in browser.');
 await page.waitForTimeout(2500);await expect(source).toHaveValue('# Workspace guide\n\n**Edited in browser.**\n');
 await page.getByRole('button',{name:'Save changes'}).click();await expect(page.locator('#save-status')).toContainText('Saved to Workspace');
 expect(await fs.readFile(path.join(dir,'README.md'),'utf8')).toContain('Edited in browser.');
 expect((await fs.readdir(path.join(configDir,'backups'))).length).toBe(1);
 await source.fill('# Unsaved local draft\n');
 await fs.writeFile(path.join(dir,'README.md'),'# Changed by an agent\n');
 await page.getByRole('button',{name:'Save changes'}).click();await expect(page.locator('#save-status')).toContainText('changed since you opened');
 await expect(source).toHaveValue('# Unsaved local draft\n');
 expect(await fs.readFile(path.join(dir,'README.md'),'utf8')).toBe('# Changed by an agent\n');
 await page.screenshot({path:'test-results/admin-desktop.png',fullPage:true});
 await page.setViewportSize({width:390,height:844});expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.screenshot({path:'test-results/admin-mobile.png'});
 page.on('dialog',dialog=>dialog.accept());
 await page.getByRole('button',{name:'Sign out',exact:true}).click();await expect(page.getByLabel('Admin password')).toBeVisible();
 expect(errors).toEqual([]);
});

test('editor defaults to human guidance and agent records remain read-only',async({page})=>{
 const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.goto(base+'/admin/');await page.getByLabel('Admin password').fill(password);await page.getByRole('button',{name:'Sign in →'}).click();
 await expect(page.locator('.document-list a')).toHaveCount(3);
 await expect(page.locator('.document-list')).toContainText('Working preferences');
 await expect(page.locator('.document-list')).toContainText('Executing work');
 await expect(page.locator('.document-list')).not.toContainText('HANDOFF.md');
 await page.locator('.document-list a').filter({hasText:'preferences.md'}).click();await expect(page.locator('#editor')).toBeVisible();
 await page.screenshot({path:'test-results/guidance-desktop.png'});
 await page.getByRole('link',{name:/Agent records.*Read-only/}).click();
 await expect(page.locator('.document-list')).toContainText('HANDOFF.md');
 await expect(page.locator('.document-list')).not.toContainText('preferences.md');
 await page.locator('.document-list a').filter({hasText:'HANDOFF.md'}).click();
 await expect(page.locator('#record-view')).toContainText('This is a generated record.');
 await expect(page.locator('#editor')).toHaveCount(0);await expect(page.getByRole('button',{name:'Save changes'})).toHaveCount(0);
 await page.getByText('View Markdown source',{exact:true}).click();await expect(page.locator('.record-source pre')).toContainText('# Agent handoff');
 const blocked=await page.evaluate(async()=>{const response=await fetch('/admin/save/',{method:'POST',headers:{'Accept':'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content},body:new URLSearchParams({file:'HANDOFF.md',content:'# Changed',revision:'forged'})});return {status:response.status,body:await response.json()}});
 expect(blocked.status).toBe(403);expect(blocked.body.error).toContain('read-only');
 expect(await fs.readFile(path.join(dir,'HANDOFF.md'),'utf8')).toContain('This is a generated record.');
 await page.goto(base+'/admin/?file=tasks%2Fready%2Fnext.md&section=guidance');await expect(page.locator('#record-view')).toBeVisible();await expect(page.locator('#editor')).toHaveCount(0);
 await page.goto(base+'/admin/?file=workflows%2Fexecute.md');await expect(page.locator('#editor')).toBeVisible();
 await page.setViewportSize({width:390,height:844});expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
 await page.screenshot({path:'test-results/guidance-mobile.png'});
 expect(errors).toEqual([]);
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
 await page.goto(base+'/?view=board');await page.evaluate(()=>{window.keptBoard=true});
 await expect(page.locator('[data-morph-key="task-next"]')).toBeVisible();
 git(writer,'rm','tasks/ready/next.md');git(writer,'commit','-qm','Remove queued fixture');publish();
 expect((await fs.readFile(notification,'utf8')).trim()).toMatch(/^[0-9a-f]{40}$/);
 sync();await expect(page.locator('[data-morph-key="task-next"]')).toHaveCount(0,{timeout:6000});
 await expect(page.locator('[data-morph-key="column-ready"]')).toContainText('Nothing here yet.');
 await expect(page.locator('#connection')).toContainText('Live updates');
 const readme=await fs.readFile(path.join(dir,'README.md'),'utf8');await fs.appendFile(path.join(dir,'README.md'),'\nUnsaved human draft\n');
 await fs.mkdir(path.join(writer,'tasks','ready'),{recursive:true});await fs.writeFile(path.join(writer,'tasks','ready','incoming.md'),task('incoming','Incoming task'));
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
 await page.goto(base);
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

 // Keyboard switching on the selector (typeahead works across macOS and Linux Chrome)
 await select.focus();
 await page.keyboard.type('s');
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');

 // Survives reload and live morphs without losing filter value or selector focus
 await page.reload();
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');
 await expect(select).toHaveValue('solarized-light');
 await page.getByRole('searchbox').fill('Live');
 await select.focus();
 await page.waitForTimeout(2200);
 await expect(select).toBeFocused();
 await expect(page.getByRole('searchbox')).toHaveValue('Live');
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');

 // Survives dashboard -> admin navigation and preserves unsaved editor draft on theme switch
 await page.locator('nav a[data-view="documents"]').click();
 await expect(page.locator('html')).toHaveAttribute('data-theme','solarized-light');
 await expect(select).toHaveValue('solarized-light');
 await page.getByLabel('Admin password').fill(password);
 await page.getByRole('button',{name:'Sign in →'}).click();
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
 // 1. Invalid stored theme falls back to default
 const page1=await context.newPage();
 const errors1=[];page1.on('pageerror',e=>errors1.push(e.message));
 await page1.addInitScript(()=>{localStorage.setItem('projengine-theme','nonexistent-theme');});
 await page1.goto(base);
 await expect(page1.locator('html')).toHaveAttribute('data-theme','default');
 await expect(page1.locator('#theme-select')).toHaveValue('default');
 expect(errors1).toEqual([]);
 await page1.close();

 // 2. Throwing storage APIs do not break initial load or in-page switching
 const page2=await context.newPage();
 const errors2=[];page2.on('pageerror',e=>errors2.push(e.message));
 await page2.addInitScript(()=>{
  Storage.prototype.getItem=()=>{throw new DOMException('Blocked','SecurityError');};
  Storage.prototype.setItem=()=>{throw new DOMException('Blocked','SecurityError');};
 });
 await page2.goto(base);
 await expect(page2.locator('html')).toHaveAttribute('data-theme','default');
 await page2.locator('#theme-select').selectOption('solarized-light');
 await expect(page2.locator('html')).toHaveAttribute('data-theme','solarized-light');
 expect(await page2.evaluate(()=>document.documentElement.style.colorScheme)).toBe('light');
 expect(errors2).toEqual([]);
 await page2.close();
});

test('saved theme applies before first paint on cold throttled dashboard and admin loads',async({context})=>{
 const seed=await context.newPage();
 await seed.goto(base);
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
    checkBoundary('#admin-password',3.0),
    checkBoundary('#document-query',3.0),
    checkBoundary('#markdown-source',3.0),
    checkBoundary('.secondary-button',3.0),
   ].filter(Boolean);
  });
 };

 const summary={};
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

  // Narrow 390px mobile checks (no horizontal overflow, unclipped selector)
  await page.setViewportSize({width:390,height:844});
  await page.goto(base+'/?view=board');
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  const box=await page.locator('#theme-select').boundingBox();
  expect(box && box.x>=0 && box.x+box.width<=390 && box.width>=60 && box.height>=20).toBe(true);
  await page.screenshot({path:`test-results/theme-${id}-board-mobile.png`});

  // Admin login page check at 390px (blur autofocused password field to test unfocused boundary)
  await page.goto(base+'/admin/');
  await expect(page.locator('html')).toHaveAttribute('data-theme',id);
  await page.evaluate(()=>{if(document.activeElement) document.activeElement.blur();});
  expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  const adminBox=await page.locator('#theme-select').boundingBox();
  expect(adminBox && adminBox.x>=0 && adminBox.x+adminBox.width<=390).toBe(true);
  const adminChecks=await measureContrast();
  for(const item of adminChecks) expect(item.ratio,`${id} admin ${item.sel}`).toBeGreaterThanOrEqual(item.min);
  if(id==='default'||id==='solarized-light'){
   await page.screenshot({path:`test-results/theme-${id}-admin-mobile.png`});
  }
  summary[id]={overview:overviewChecks,workflow:workflowChecks,admin:adminChecks};
 }

 // Authenticated admin editor checks (search placeholder + textarea/button boundaries across all 4 themes)
 await page.setViewportSize({width:1440,height:1000});
 await page.goto(base+'/admin/');
 await page.getByLabel('Admin password').fill(password);
 await page.getByRole('button',{name:'Sign in →'}).click();
 await page.locator('.document-list a').filter({hasText:'README.md'}).click();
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

 // Theme-switch frame contrast check: no mixed-theme low-contrast frames on primary buttons
 await page.goto(base+'/admin/');
 await page.getByRole('button',{name:'Sign out',exact:true}).click();
 await expect(page.getByLabel('Admin password')).toBeVisible();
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
 console.log('THEME_CONTRAST_SUMMARY',JSON.stringify(summary));
});
