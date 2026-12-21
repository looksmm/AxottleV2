'use strict';
// HTTPS is terminated by httptest. Keep every navigation, script and API
// request on that single listener. No credentials from the environment.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');

(async () => {
  const base = process.argv[2];
  assert.match(base, /^https:\/\/127\.0\.0\.1:\d+$/);
  const browser = await chromium.launch();
  const errors = [];
  const failures = [];
  let phase = 'login';
  try {
    async function login(username, password) {
      const page = await browser.newPage({ locale: 'ru-RU', ignoreHTTPSErrors: true });
      page.setDefaultTimeout(7500);
      page.on('pageerror', e => errors.push(e.name));
      page.on('response', r => {
        if (r.status() >= 400) failures.push(r.status() + ' ' + new URL(r.url()).pathname);
      });
      await page.route('**/*', r => new URL(r.request().url()).origin === base ? r.continue() : r.abort());
      await page.goto(base + '/login/');
      await page.locator('#username').fill(username);
      await page.locator('#password').fill(password);
      await page.locator('form button[type=submit]').click();
      await page.waitForURL(/\/new\/?$/);
      return page;
    }
    const owner = await login('owner', 'workspace-test-pass');
    const locate = selector => owner.locator(selector);
    const go = path => owner.goto(base + '/new/' + path);
    phase = 'general preferences';
    await go('settings');
    await locate('[data-general-panel][data-state=ready]').waitFor();
    await locate('#panel-name').fill('Рабочая панель');
    await locate('[data-general-panel] button[type=submit]').click();
    await locate('[data-general-panel][data-state=saved]').waitFor();
    await owner.reload();
    await locate('[data-general-panel][data-state=ready]').waitFor();
    assert.equal(await locate('#panel-name').inputValue(), 'Рабочая панель');
    phase = 'sign-in';
    await go('settings?tab=auth');
    await locate('[data-provider-login=off] #signin-client').waitFor();
    phase = 'create user';
    await go('accounts');
    await locate('[data-accounts=ready] [data-action=add]').click();
    await locate('#account-name').fill('Редактор');
    await locate('#account-login').fill('qa_editor');
    await locate('#account-password').fill('local-editor-placeholder');
    const next = () => locate('[data-next]').click();
    await next();
    await locate('[data-project=p] input').check();
    await locate('[data-grant="nodes.view"] input').check();
    await next();
    await next();
    const row = locate('[data-account-id]').filter({ hasText: 'qa_editor' });
    await row.waitFor();
    phase = 'edit display name';
    await row.locator('[data-action=edit]').click();
    await locate('#account-name').fill('Сменный оператор');
    await next();
    await next();
    await next();
    await row.getByText('Сменный оператор', { exact: true }).waitFor();
    phase = 'operator sign-in';
    const member = await login('qa_editor', 'local-editor-placeholder');
    await member.goto(base + '/new/settings?tab=auth');
    await member.locator('[data-binding=unlinked]').waitFor();
    assert.equal(await member.locator('[data-provider-login]').count(), 0);
    assert.equal(await member.locator('a[href="/new/accounts"]').count(), 0);
    phase = 'profile';
    await member.goto(base + '/new/profile');
    await member.locator('[data-account-totp][data-state=off]').waitFor();
    await member.locator('[data-account-sessions] li[data-current=true]').waitFor();
    const form = member.locator('[data-password-form]');
    await form.locator('#old-password').fill('local-editor-placeholder');
    await form.locator('#new-password').fill('local-new-placeholder');
    await form.locator('#repeat-password').fill('local-new-placeholder');
    const saved = member.waitForResponse(r => r.url().endsWith('/api/v1/auth/change-password'));
    await form.locator('button[type=submit]').click();
    assert.equal((await saved).status(), 200);
    await member.reload();
    await member.locator('[data-account-totp][data-state=off]').waitFor();
    phase = 'second session';
    const other = await login('qa_editor', 'local-new-placeholder');
    await member.reload();
    const list = member.locator('[data-account-sessions]');
    await list.locator('li[data-current=false]').waitFor();
    member.once('dialog', d => d.accept());
    await list.getByRole('button', { name: 'Завершить другие сеансы' }).click();
    await list.locator('li[data-current=false]').waitFor({ state: 'detached' });
    assert.equal((await other.request.get(base + '/api/v1/auth/me')).status(), 401);
    assert.equal((await member.request.get(base + '/api/v1/auth/me')).status(), 200);
    phase = 'delete user';
    await row.locator('[data-action=delete]').click();
    await locate('#account-delete').fill('qa_editor');
    await next();
    await row.waitFor({ state: 'detached' });
    assert.equal((await member.request.get(base + '/api/v1/auth/me')).status(), 401);
    assert.deepEqual(errors, []);
  } catch (e) {
    console.error('Failed at', phase, 'HTTP errors', failures);
    throw e;
  } finally {
    await browser.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
