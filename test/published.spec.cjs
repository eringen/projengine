const {test, expect} = require('@playwright/test');
const fs = require('node:fs/promises');
const os = require('node:os');
const path = require('node:path');
const net = require('node:net');
const {spawn, execFileSync} = require('node:child_process');

test('published board and open details follow pushes while the checkout is locked', async ({page, context}) => {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), 'projengine-published-'));
  const writer = path.join(root, 'writer'), repo = path.join(root, 'origin.git'), checkout = path.join(root, 'checkout');
  const lock = path.join(root, 'workspace.lock'), status = path.join(root, 'sync.json');
  const git = (dir, ...args) => execFileSync('git', ['-C', dir, ...args], {encoding:'utf8', stdio:'pipe'}).trim();
  const publish = message => { git(writer, 'add', '-A'); git(writer, 'commit', '-qm', message); git(writer, 'push', '-q', 'origin', 'main'); return git(writer, 'rev-parse', 'HEAD'); };
  const sync = () => execFileSync('python3', ['deploy/sync-workspace.py', '--checkout', checkout, '--origin', repo, '--lock', lock, '--status', status], {stdio:'pipe'});
  const task = (id, handoff) => `---\nid: "${id}"\ntitle: "Published ${id}"\narea: "code"\nsystem: "demo"\nowner: "alex"\ncreated: "2026-12-13"\nupdated: "2026-12-13"\n---\n## Outcome\nFollow pushes\n## Context\nFixture\n## Scope\nFixture\n## Approach\nBuild\n## Completion checks\nVerify\n## Handoff\n${handoff}\n## Result\n\n## Evidence\n`;
  let server, holder;
  const stop = async process => { if (process && process.exitCode === null) { const exited = new Promise(resolve => process.once('exit', resolve)); process.kill('SIGTERM'); await exited; } };
  try {
    await fs.mkdir(path.join(writer, 'tasks', 'active'), {recursive:true});
    await fs.writeFile(path.join(writer, 'tasks', 'active', 'live.md'), task('live', 'Original handoff'));
    await fs.writeFile(path.join(writer, 'README.md'), '# Guidance\n');
    await fs.writeFile(path.join(writer, '.gitignore'), '.projengine.lock\n');
    git(writer, 'init', '-q', '-b', 'main');
    for (const [key,value] of Object.entries({'user.name':'Browser fixture','user.email':'fixture@example.invalid','commit.gpgsign':'false'})) git(writer, 'config', key, value);
    git(writer, 'add', '.'); git(writer, 'commit', '-qm', 'initial fixture');
    git(writer, 'clone', '--bare', writer, repo); git(writer, 'remote', 'add', 'origin', repo); git(writer, 'clone', repo, checkout);
    const oldHead = git(checkout, 'rev-parse', 'HEAD');
    const password = 'published-browser-fixture-password';
    await fs.writeFile(path.join(root, 'password'), password, {mode:0o600});
    await fs.writeFile(path.join(root, 'session'), 'published-browser-fixture-session-secret-long-enough', {mode:0o600});
    sync();
    const socket = net.createServer();
    await new Promise(resolve => socket.listen(0, '127.0.0.1', resolve));
    const port = socket.address().port;
    await new Promise(resolve => socket.close(resolve));
    const base = `http://127.0.0.1:${port}`;
    const key = path.join(root, 'web-signing');
    execFileSync('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-f', key]);
    server = spawn('./bin/projengine', ['-auto-publish-key', key, '-workspace', checkout, '-published-repo', repo, '-listen', `127.0.0.1:${port}`, '-auth-db', path.join(root, 'auth.db'), '-workspace-lock', lock, '-sync-status-file', status, '-admin-password-file', path.join(root, 'password'), '-session-secret-file', path.join(root, 'session'), '-backup-dir', path.join(root, 'backups')], {stdio:'ignore'});
    await expect.poll(async () => { try { return (await fetch(base+'/healthz/')).status; } catch { return 0; } }).toBe(200);
    const errors = []; page.on('pageerror', error => errors.push(error.message));
    await page.goto(base+'/?view=board');
    await page.locator('#login-username').fill('admin');
    await page.locator('#login-password').fill(password);
    await page.getByRole('button', {name:'Sign in →'}).click();
    await page.evaluate(() => { window.keptPublishedBoard = true; });
    await expect(page.locator('.source-stamp')).toContainText('Published tasks');
    await page.locator('[data-morph-key="task-live"]').click();
    await expect(page.getByRole('dialog')).toContainText('Original handoff');
    const admin = await context.newPage();
    await admin.goto(base+'/admin/?file=README.md');
    await expect(admin.locator('#editor')).toBeVisible();
    // A real flock protects the checkout exactly as a long-running worker does.
    holder = spawn('python3', ['-u', '-c', 'import fcntl,sys; f=open(sys.argv[1],"a"); fcntl.flock(f,fcntl.LOCK_EX); print("locked",flush=True); sys.stdin.read()', lock], {stdio:['pipe','pipe','pipe']});
    await new Promise((resolve,reject) => { holder.stdout.once('data', resolve); holder.once('error', reject); holder.once('exit', () => reject(new Error('lock holder exited'))); });
    await fs.writeFile(path.join(writer, 'tasks', 'active', 'live.md'), task('live', 'Handoff pushed during work'));
    await fs.mkdir(path.join(writer, 'tasks', 'inbox'));
    await fs.writeFile(path.join(writer, 'tasks', 'inbox', 'new.md'), task('new', 'New queued item'));
    const commit = publish('publish while locked'); sync();
    expect(JSON.parse(await fs.readFile(status, 'utf8')).state).toBe('busy');
    await expect(page.getByRole('dialog')).toContainText('Handoff pushed during work', {timeout:8000});
    await expect(page.locator('[data-morph-key="task-new"]')).toBeVisible();
    await expect(page.locator('#connection')).toContainText('Live updates');
    // The published commit can reach the watcher before sync writes its status.
    await expect.poll(() => page.evaluate(() => fetch('/api/snapshot/').then(r => r.json())))
      .toMatchObject({publishedCommit:commit, checkoutSyncState:'busy'});
    expect(git(checkout, 'rev-parse', 'HEAD')).toBe(oldHead);
    expect(await fs.readFile(path.join(checkout, 'tasks', 'active', 'live.md'), 'utf8')).toContain('Original handoff');
    const save = async file => admin.evaluate(async file => {
      const form = document.querySelector('#editor');
      const response = await fetch('/admin/save/', {method:'POST', headers:{Accept:'application/json','X-CSRF-Token':document.querySelector('meta[name="csrf-token"]').content}, body:new URLSearchParams({file, revision:form.elements.revision.value, content:form.elements.content.value})});
      return response.status;
    }, file);
    expect(await save('README.md')).toBe(423);
    expect(await save('tasks/active/live.md')).toBe(403);
    git(writer, 'rm', 'tasks/active/live.md'); publish('remove finished fixture'); sync();
    await expect(page.locator('[data-morph-key="task-live"]')).toHaveCount(0, {timeout:8000});
    await expect(page.getByRole('dialog')).toHaveCount(0);
    expect(await page.evaluate(() => window.keptPublishedBoard)).toBe(true);
    expect(git(checkout, 'rev-parse', 'HEAD')).toBe(oldHead);
    await expect(page.locator('[data-morph-key="checkout-behind"]')).toBeVisible();
    await stop(holder); holder = null; sync();
    await expect(page.locator('[data-morph-key="checkout-behind"]')).toHaveCount(0);
    expect(git(checkout, 'rev-parse', 'HEAD')).toBe(git(repo, 'rev-parse', 'main'));
    expect(await save('README.md')).toBe(200);
    expect(git(checkout, 'status', '--porcelain')).toBe('');
    expect(errors).toEqual([]);
    await page.screenshot({path:'test-results/published-while-locked.png', fullPage:true});
    // One save publishes a signed task and updates a second open board.
    await admin.goto(base+'/?view=board');
    await expect(admin.locator('#connection')).toContainText('Live updates');
    await page.locator('[data-open-create]').click();
    await page.locator('#create-task-title').fill('Signed browser task');
    await page.locator('#create-task-system').fill('demo');
    const saved = page.waitForResponse(r => r.url() === base+'/api/tasks/' && r.request().method() === 'POST');
    await page.getByRole('button',{name:'Create task',exact:true}).click();
    const data = await (await saved).json();
    expect(data.commit).toBe(git(repo, 'rev-parse', 'main'));
    expect(data.publishStatus.pendingCount).toBe(0);
    for (const tab of [page, admin]) {
      await expect(tab.locator('[data-morph-key="task-'+data.id+'"]')).toContainText('Signed browser task');
      await expect(tab.locator('.publish-banner')).toHaveCount(0);
    }
    sync();
    expect(git(checkout,'rev-parse','origin/main')).toBe(data.commit);
    expect(git(checkout,'status','--porcelain')).toBe('');
    expect(errors).toEqual([]);
    await admin.close();
  } finally {
    await stop(holder); await stop(server);
    await fs.rm(root, {recursive:true, force:true});
  }
});
