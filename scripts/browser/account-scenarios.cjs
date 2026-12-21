'use strict';
const assert = require('node:assert/strict');
const { checkActions, checkSheet } = require('./action-layout.cjs');

function accountScenarios(page, fixtures, op) {
  const root = '/api/v1/';
  const auth = root + 'workspace/telegram', general = root + 'settings/general';
  const users = root + 'auth/accounts', sessions = root + 'auth/sessions';
  const totp = root + 'auth/totp', me = root + 'auth/me';
  function prepare() {
    const owner = { ...op, has_password: true, display_name: 'Алексей',
      created_at: '2026-03-10T09:00:00Z', auth_methods: { password: true, totp: false } };
    const member = (id, username, display_name, status, permissions) => ({
      id, username, display_name, status, permissions, role: 'operator', project_ids: ['p'],
      has_password: true, is_bootstrap_superuser: false, auth_methods: { password: true, totp: id === 'm1' },
    });
    fixtures[me] = { ...owner, user: owner, admin: owner, authenticated: true };
    fixtures[users] = { accounts: [owner,
      member('m1', 'marina', 'Марина Волкова', 'active', ['nodes.view', 'health.view']),
      member('m2', 'oleg', 'Дежурный оператор', 'disabled', ['nodes.view']),
    ] };
    fixtures[root + 'auth/permissions'] = { is_bootstrap_superuser: true, permissions: owner.permissions,
      groups: [{ key: 'nodes', permissions: ['nodes.view', 'nodes.edit'] }, { key: 'health', permissions: ['health.view'] }] };
    fixtures[auth] = { enabled: true, client_id: '123456789', configured: true, can_manage: true,
      callback: 'https://panel.example.test/api/v1/workspace/telegram/callback', linked: false };
    fixtures[totp] = { enabled: false, pending: false };
    fixtures[sessions] = { total: 2, items: [true, false].map((current, i) => ({
      current, started_at: new Date(Date.now() - (1 + i) * 3600000).toISOString(),
      expires_at: new Date(Date.now() + (7 - i) * 86400000).toISOString(),
    })) };
    fixtures[general] = { settings: { 'panel.name': 'AxottleV2', 'panel.language': 'ru', 'panel.timezone': 'Europe/Moscow' } };
    Object.assign(fixtures[root + 'panel/security'].settings, { protection_paused: false, fail2ban_enabled: true });
  }

  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true });
  const locate = selector => page.locator(selector);

  async function checkLayout(label, width) {
    await checkActions(page, 'account-' + label);
    // Let ResizeObserver reveal the selected tab after a locale or width change.
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    const problems = await page.evaluate(() => {
      const bad = [];
      const targets = [];
      const root = document.querySelector('[role=dialog]') || document.querySelector('main') || document.body;
      const scrollable = new Set();
      for (const strip of root.querySelectorAll('.sc-tabs')) {
        if (!strip.clientWidth || strip.scrollWidth <= strip.clientWidth) continue;
        const bounds = strip.getBoundingClientRect();
        if (bounds.left < -1 || bounds.right > innerWidth + 1 ||
            !['auto', 'scroll'].includes(getComputedStyle(strip).overflowX)) bad.push('tab strip outside');
        for (const tab of strip.querySelectorAll('[role=tab]')) {
          const r = tab.getBoundingClientRect();
          const start = r.left - bounds.left + strip.scrollLeft;
          if (start < -1 || start + r.width > strip.scrollWidth + 1 || r.width > strip.clientWidth ||
              tab.scrollWidth > tab.clientWidth + 2) bad.push(tab.innerText + ' unreachable');
          if (tab.getAttribute('aria-selected') === 'true' &&
              (r.left < bounds.left - 1 || r.right > bounds.right + 1)) bad.push(tab.innerText + ' selection clipped');
          scrollable.add(tab);
        }
      }
      for (const el of root.querySelectorAll('button,a,input,h3,code,[data-account-id],form')) {
        if (scrollable.has(el)) continue;
        const rect = el.getBoundingClientRect();
        if (!rect.width || !rect.height || rect.x > innerWidth || rect.right <= 0 ||
            el.closest('[aria-hidden=true]')) continue;
        const id = (el.getAttribute('aria-label') || el.id || el.innerText || el.tagName).slice(0, 40);
        if (rect.left < -1 || rect.right > innerWidth + 1 ||
            (el.tagName !== 'INPUT' && el.scrollWidth > el.clientWidth + 2 && el.clientWidth))
          bad.push(id + ' outside');
        if (el.matches('button,a')) {
          for (const [other, r] of targets) {
            const x = Math.max(r.left - rect.right, rect.left - r.right);
            const y = Math.max(r.top - rect.bottom, rect.top - r.bottom);
            if (Math.max(x,y) < 7.8 && !el.closest('nav') && !el.closest('[role=tablist]'))
              bad.push(other + ' / ' + id + ' gap ' + Math.max(x,y));
          }
          targets.push([id, rect]);
        }
      }
      if (document.documentElement.scrollWidth > innerWidth + 1) bad.push('page');
      return bad;
    });
    assert.deepEqual(problems, [], label + ' at ' + width);
  }

  async function screens(navigate, base, capture) {
    for (const [label, route, selector] of [
      ['general', 'settings', '[data-general-panel][data-state=ready]'],
      ['auth', 'settings?tab=auth', '#signin-secret'],
      ['profile', 'profile', '[data-account-sessions] [data-current=false]'],
      ['accounts', 'accounts', '[data-account-id=m1]'],
    ]) {
      for (const theme of ['light', 'dark']) {
        await page.evaluate(m => localStorage.setItem('axo-new-mode', m), theme);
        await navigate(base + '/new/' + route);
        await locate(selector).waitFor();
        await locate('html[data-axo-mode=' + theme + ']').waitFor({ state: 'attached' });
        await page.evaluate(() => document.fonts.ready);
        for (const width of [1440,390,320]) {
          await page.setViewportSize({ width, height: width === 1440 ? 960 : 830 });
          await page.evaluate(() => { window.scrollTo(0,0); });
          await page.waitForTimeout(140);
          await checkLayout(label, width);
          await capture('access-' + label + '-' + theme + '-' + width);
          if (width === 320) {
            await button('Switch to English').click();
            await button('Переключить на русский').waitFor();
            await checkLayout(label + ' en ' + theme, width);
            await button('Переключить на русский').click();
            await button('Switch to English').waitFor();
          }
          if (width === 320 && theme === 'dark') {
            const extra = { general: '[data-general-panel]', auth: '[data-provider-login]', profile: '[data-account-sessions]' }[label];
            if (extra) {
              await locate(extra).evaluate(el => el.scrollIntoView({ block: 'start' }));
              await capture('detail-' + label);
            }
          }
        }
      }
    }
  }

  async function directory(capture) {
    const saves = [];
    await page.route('**/api/v1/auth/accounts**', async r => {
      const req = r.request();
      if (req.method() === 'GET') return r.fallback();
      const id = new URL(req.url()).pathname.split('/').pop();
      if (req.method() === 'DELETE') {
        saves.push({ id });
        fixtures[users].accounts = fixtures[users].accounts.filter(a => a.id !== id);
        return r.fulfill({ json: { status: 'account deleted' } });
      }
      const fields = req.postDataJSON();
      const row = fixtures[users].accounts.find(a => a.id === id);
      if (req.method() === 'PATCH') {
        saves.push({ id, fields });
        Object.assign(row, fields);
        return r.fulfill({ json: row });
      }
      const { password, ...values } = fields;
      assert(password);
      const created = { ...values, status: 'active', is_bootstrap_superuser: false, id: 'm3', role: 'operator' };
      saves.push({ id: 'm3', fields: values });
      fixtures[users].accounts.push(created);
      return r.fulfill({ status: 201, json: created });
    });
    const search = locate('[data-account-search]');
    await search.fill('марина');
    assert.equal(await locate('[data-account-id]').count(), 1);
    await search.fill('');
    assert.equal(await locate('[data-account-id=u] [data-action=delete]').count(), 0);
    const next = () => locate('[data-next]').click();
    const modal = locate('[data-account-dialog]');
    await locate('[data-account-id=m1] [data-action=edit]').click();
    await locate('#account-name').fill('Марина');
    await next();
    await locate('[data-step=access]').waitFor();
    await page.waitForTimeout(350);
    await checkLayout('editor', 320);
    // Geometry alone misses a split word on a narrow sheet footer.
    assert(await locate('[data-next]').evaluate(el => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return range.getBoundingClientRect().height <= parseFloat(getComputedStyle(el).lineHeight) + 1;
    }), 'review action fits one line');
    await capture('detail-accounts');
    await next();
    await next();
    await modal.waitFor({ state: 'detached' });
    assert.deepEqual(saves, [{ id: 'm1', fields: { display_name: 'Марина' } }]);
    // A user or password manager may focus the login before the dialog's
    // initial requestAnimationFrame. Initial focus must never steal it back.
    await page.evaluate(() => {
      const observer = new MutationObserver(() => {
        const input = document.getElementById('account-login');
        if (input) {
          observer.disconnect();
          input.focus();
        }
      });
      observer.observe(document.body, { childList: true, subtree: true });
    });
    await locate('[data-action=add]').click();
    await locate('#account-login').waitFor();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.equal(await page.evaluate(() => document.activeElement?.id), 'account-login', 'dialog stole assigned focus');
    await locate('#account-name').fill('Тестовый пользователь');
    await locate('#account-login').fill('operator3');
    await locate('#account-password').fill('example-local-password');
    await checkSheet(page, 'account-create', '[data-account-dialog]');
    await next();
    await locate('[data-project=p] input').check();
    await locate('[data-grant="nodes.view"] input').check();
    await next();
    await next();
    await locate('[data-account-id=m3]').waitFor();
    assert.deepEqual(saves[1].fields.permissions, ['nodes.view']);
    assert.deepEqual(saves[1].fields.project_ids, ['p']);
    await locate('[data-account-id=m3] [data-action=delete]').click();
    await locate('#account-delete').fill('mismatch');
    assert(await locate('[data-next]').isDisabled());
    await locate('#account-delete').fill('operator3');
    await checkSheet(page, 'account-delete', '[data-account-dialog]');
    await next();
    await locate('[data-account-id=m3]').waitFor({ state: 'detached' });
    assert.deepEqual(saves[2], { id: 'm3' });
    await locate('[data-account-id=m1] [data-action=edit]').click();
    await locate('#account-name').fill('Несохранённое имя');
    await next();
    await next();
    await page.route('**/api/v1/auth/permissions', r => r.fulfill({ status: 403, json: {} }));
    await next();
    await locate('[data-accounts=denied]').waitFor();
    assert.equal(await locate('[data-account-id]').count(), 0);
    assert.equal(await modal.count(), 0);
    assert.equal(saves.length, 3);
    await page.unroute('**/api/v1/auth/permissions');
    await page.unroute('**/api/v1/auth/accounts**');
  }

  async function preferences(navigate, base) {
    await navigate(base + '/new/settings');
    const panel = locate('[data-general-panel]');
    const name = locate('#panel-name');
    await locate('[data-general-panel][data-state=ready]').waitFor();
    await name.fill('Я'.repeat(61));
    assert(await button('Сохранить', panel).isDisabled());
    await name.fill('Мой проект');
    const sent = [];
    await page.route('**/api/v1/settings/general', r => {
      if (r.request().method() === 'GET') return r.fallback();
      const body = r.request().postDataJSON();
      sent.push(body);
      if (sent.length === 1) {
        fixtures[general].settings['panel.name'] = 'Версия коллеги';
        return r.fulfill({ status: 409, json: { error: 'conflict' } });
      }
      Object.assign(fixtures[general].settings, body.settings);
      return r.fulfill({ json: fixtures[general] });
    });
    await page.getByRole('tab', { name: 'Вход', exact: true }).click();
    await locate('#signin-client').waitFor();
    await page.getByRole('tab', { name: 'Общие', exact: true }).click();
    await locate('[data-general-panel][data-state=draft]').waitFor();
    assert.equal(await name.inputValue(), 'Мой проект');
    await button('Сохранить', panel).click();
    await locate('[data-conflict="panel.name"]').waitFor();
    await checkActions(page, 'general-conflict');
    await button('Оставить моё', panel).click();
    assert.equal(sent.length, 1);
    await button('Сохранить', panel).click();
    await locate('[data-general-panel][data-state=saved]').waitFor();
    assert.deepEqual(sent, ['AxottleV2', 'Версия коллеги'].map(previous => ({
      settings: { 'panel.name': 'Мой проект' }, expected: { 'panel.name': previous },
    })));
    await page.unroute('**/api/v1/settings/general');
  }

  async function signIn(navigate, base) {
    const reads = [];
    const read = req => {
      if ([general, root + 'panel/security'].includes(new URL(req.url()).pathname)) reads.push(req.method());
    };
    page.on('request', read);
    const original = { ...fixtures[auth] };
    const screen = locate('[data-engine-screen=auth]');
    const ready = locate('[data-sign-in=ready]');
    await navigate(base + '/new/settings?telegram=linked');
    await screen.getByRole('alert').waitFor();
    assert.match(await screen.getByRole('alert').innerText(), /не удалось/);
    const url = new URL(page.url());
    assert.equal(url.searchParams.get('tab'), 'auth');
    assert(!url.searchParams.has('telegram'));
    fixtures[auth].linked = true;
    await navigate(base + '/new/settings?telegram=linked');
    await screen.getByText('Telegram привязан.', { exact: true }).waitFor();
    const writes = [];
    await page.route('**/api/v1/workspace/telegram**', r => {
      const req = r.request();
      if (req.method() === 'GET') return r.fallback();
      const path = new URL(req.url()).pathname;
      const { password, totp_code, ...fields } = req.postDataJSON();
      assert(password && typeof totp_code === 'string');
      writes.push({ path, fields });
      if (path === auth + '/unlink') {
        fixtures[auth].linked = false;
        return r.fulfill({ json: { linked: false } });
      }
      fixtures[auth].enabled = fields.enabled;
      return r.fulfill({ json: fixtures[auth] });
    });
    const modal = page.getByRole('dialog');
    const confirm = async () => {
      await locate('#signin-password').fill('local-example');
      await button('Подтвердить', modal).click();
      await modal.waitFor({ state: 'detached' });
    };
    await button('Отвязать Telegram').click();
    await locate('#signin-password').fill('local-example');
    await checkSheet(page, 'sign-in-unlink', '[data-signin-confirm]');
    await button('Отмена', modal).click();
    await modal.waitFor({ state: 'detached' });
    assert.equal(writes.length, 0);
    await button('Отвязать Telegram').click();
    assert.equal(await locate('#signin-password').inputValue(), '');
    await confirm();
    await button('Привязать Telegram').waitFor();
    await button('Отключить вход').click();
    await confirm();
    await locate('[data-provider-login=off]').waitFor();
    await button('Включить вход').click();
    await confirm();
    await locate('[data-provider-login=on]').waitFor();
    assert.deepEqual(writes, [{ path: auth + '/unlink', fields: {} }, { path: auth, fields: { enabled: false } },
      { path: auth, fields: { enabled: true, client_id: original.client_id, client_secret: '' } }]);
    await locate('#signin-client').fill('987654321');
    assert(await button('Сохранить настройки', screen).isDisabled());
    assert.equal(await button('Отключить вход').count(), 0);
    await locate('#signin-secret').fill('local-not-a-credential');
    await button('Сохранить настройки', screen).click();
    fixtures[auth].can_manage = false;
    await confirm();
    await ready.waitFor();
    assert.equal(await locate('#signin-secret').count(), 0);
    assert.equal(writes.length, 3);
    await page.unroute('**/api/v1/workspace/telegram**');
    fixtures[auth] = original;
    await navigate(base + '/new/settings?telegram=error');
    await screen.getByRole('alert').waitFor();
    await screen.locator('a[href="/new/settings?tab=telegram"]').click();
    await locate('.tg-form').waitFor();
    await navigate(base + '/new/settings?tab=updates');
    await page.getByRole('tab', { name: 'Обновления', selected: true }).waitFor();
    assert.deepEqual(reads, []);
    page.off('request', read);
  }

  async function profile(navigate, base) {
    const received = [];
    await page.route('**/api/v1/auth/**', r => {
      const req = r.request();
      if (req.method() === 'GET') return r.fallback();
      const path = new URL(req.url()).pathname;
      const fields = req.postDataJSON();
      received.push(path);
      if (path === root + 'auth/change-password') {
        assert(fields.old_password && fields.new_password);
        fixtures[sessions] = { total: 1, items: fixtures[sessions].items.filter(s => s.current) };
        return r.fulfill({ json: { status: 'password changed' } });
      }
      assert(fields.password);
      if (path === totp + '/setup') {
        fixtures[totp] = { enabled: false, pending: true };
        const secret = 'A'.repeat(32);
        return r.fulfill({ json: { secret, uri: 'otpauth://totp/Axottle:root?algorithm=SHA1&digits=6&issuer=Axottle&period=30&secret=' + secret } });
      }
      assert.equal(fields.code, '123456');
      const enabled = req.method() === 'POST';
      fixtures[totp] = { enabled, pending: false };
      return r.fulfill({ json: { status: enabled ? 'enabled' : 'disabled' } });
    });
    await navigate(base + '/new/profile');
    const change = button('Изменить пароль', locate('[data-password-form]'));
    await locate('#old-password').fill('example-previous');
    await locate('#new-password').fill('example-local-new');
    await locate('#repeat-password').fill('different');
    await change.click();
    assert.equal(received.length, 0);
    await locate('#old-password').fill('example-previous');
    await locate('#new-password').fill('example-local-new');
    await locate('#repeat-password').fill('example-local-new');
    await change.click();
    await locate('[data-account-sessions] li[data-current=false]').waitFor({ state: 'detached' });
    assert.equal(await locate('#new-password').inputValue(), '');
    await button('Настроить защиту').click();
    await locate('#enroll-password').fill('example-local-new');
    await button('Продолжить').click();
    await locate('#enroll-code').fill('123456');
    await checkActions(page, 'profile-enroll');
    await button('Подтвердить и включить').click();
    await locate('[data-account-totp][data-state=enabled]').waitFor();
    await button('Отключить защиту').click();
    await locate('#disable-password').fill('example-local-new');
    await locate('#mfa-code').fill('123456');
    await checkActions(page, 'profile-disable');
    await button('Подтвердить отключение').click();
    await locate('[data-account-totp][data-state=off]').waitFor();
    assert.deepEqual(received, [root + 'auth/change-password', totp + '/setup', totp + '/confirm', totp]);
    await page.unroute('**/api/v1/auth/**');
  }

  async function run(navigate, base, capture) {
    prepare();
    await screens(navigate, base, capture);
    await directory(capture);
    await preferences(navigate, base);
    await signIn(navigate, base);
    await profile(navigate, base);
  }
  return { prepare, run };
}
module.exports = { accountScenarios };
