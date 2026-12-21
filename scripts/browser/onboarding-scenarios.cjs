'use strict';
const assert = require('node:assert/strict');
const { checkActions } = require('./action-layout.cjs');

const api = '/api/v1/';
const audit = api + 'audit-log';
const setup = api + 'setup/status';
const tg = api + 'workspace/telegram/';
const status = complete => ({ setup_complete: complete, admin_created: complete, has_admin: complete,
  needs_setup: !complete, sealed: complete });

function examples() {
  const events = [
    ['auth.sessions.revoked', 'owner', 'admin', 'Марина Волкова', 'Завершены другие сеансы аккаунта', 'ok'],
    ['auth.account.updated', 'owner', 'admin', 'Сменный оператор', 'Изменены права в проекте Sandbox', 'success'],
    ['security.check.requested', 'monitor', 'node', 'Amsterdam', 'Нет ответа от службы проверки', 'failed'],
    ['auth.account.created', 'owner', 'admin', 'Марина Волкова', '', 'ok'],
    ['node.updated', 'operator', 'node', 'Helsinki', 'Изменение не разрешено', 'denied'],
    ['settings.updated', 'owner', 'settings', 'Настройки панели', 'Изменено название панели', ''],
  ];
  return Array.from({ length: 60 }, (_, i) => {
    const [action, actor_id, resource_type, resource_name, summary, outcome] = events[i % events.length];
    return { id: 150 - i, action, actor_type: 'admin', actor_id, resource_type, resource_id: 'id-' + (150-i),
      resource_name, project_id: i%3===0 ? 'p' : '', category: 'panel', summary, status: outcome, created_at: new Date(Date.UTC(2026, 11, 20, 10, 54-i)).toISOString() };
  });
}

function onboardingScenarios(page, fixtures) {
  const locate = selector => page.locator(selector);
  const button = name => page.getByRole('button', { name, exact: true });
  const click = selector => locate(selector).click();
  const wait = selector => locate(selector).waitFor();
  const submit = () => click('form button[type=submit]');
  const rows = examples();
  let auditStatus = 200;

  async function feed(r) {
    const params = new URL(r.request().url()).searchParams;
    if (auditStatus !== 200) return r.fulfill({ status: auditStatus, json: { error: 'unavailable' } });
    assert.equal(params.get('view'), 'feed');
    const before = Number(params.get('before_id') || Infinity);
    const limit = Number(params.get('limit'));
    const project = params.get('project_id') || '';
    const term = (params.get('q') || '').toLowerCase();
    const actions = params.getAll('action_alias');
    const outcome = params.get('outcome');
    const matches = rows.filter(e => {
      const result = ['success','ok'].includes(e.status) ? 'ok' : e.status ? 'failed' : 'unknown';
      if ((project && e.project_id !== project) || e.id >= before || (outcome && outcome !== result)) return false;
      return actions.includes(e.action) || [e.action, e.actor_id, e.summary, e.resource_name, e.resource_id]
        .some(value => value.toLowerCase().includes(term));
    });
    const entries = matches.slice(0, limit).map(e => ({ ...e, id: String(e.id) }));
    const more = matches.length > limit;
    return r.fulfill({ json: { entries, scope_project_id: project, limit, has_more: more, next_before: more ? entries.at(-1).id : '' } });
  }

  async function layout(label) {
    await checkActions(page, label, '[data-access-scene], [data-audit]');
    const issues = await page.evaluate(() => {
      const issues = [], buttons = [];
      const root = document.querySelector('[data-access-scene], [data-audit]');
      const header = root.querySelector('header');
      if (root.hasAttribute('data-access-scene') && header.getBoundingClientRect().top > 48)
        issues.push('header displaced by background');
      if (document.documentElement.scrollWidth > innerWidth + 1) issues.push('page');
      for (const el of root.querySelectorAll('button, a, input, summary, h1, p, time, [data-entry-result]')) {
        // Firefox can retain the previous layout box inside collapsed details.
        if (el.closest('details:not([open])') && !el.closest('summary')) continue;
        const rect = el.getBoundingClientRect();
        if (!rect.width || !rect.height) continue;
        const id = (el.getAttribute('aria-label') || el.textContent || el.tagName).trim().slice(0, 40);
        if (rect.left < -1 || rect.right > innerWidth + 1 ||
            (el.clientWidth && !el.matches('input') && el.scrollWidth > el.clientWidth + 2)) issues.push(id);
        if (!el.matches('button, a')) continue;
        for (const [other, r] of buttons) {
          const gap = Math.max(r.left - rect.right, rect.left - r.right, r.top - rect.bottom, rect.top - r.bottom);
          if (gap < 7.8) issues.push(other + ' / ' + id + ' gap ' + gap);
        }
        buttons.push([id,rect]);
      }
      return issues;
    });
    assert.deepEqual(issues, [], label);
  }

  async function screens(navigate, base, capture) {
    for (const [label, url, selector] of [
      ['audit', '/new/audit-log', '[data-audit=ready][data-audit-mode=feed]'],
      ['login', '/login/', '[data-login-telegram]'],
      ['setup', '/setup/', '[data-setup=token]'],
    ]) {
      fixtures[setup] = status(label !== 'setup');
      for (const theme of ['light', 'dark']) {
        await page.evaluate(m => localStorage.setItem('axo-new-mode', m), theme);
        await navigate(base + url);
        await wait(selector);
        await locate('html[data-axo-mode=' + theme + ']').waitFor({ state: 'attached' });
        await page.evaluate(() => document.fonts.ready);
        for (const width of [1440,390,320]) {
          const key = 'entry-' + label + '-' + theme + '-' + width;
          await page.setViewportSize({ width, height: width === 1440 ? 960 : 830 });
          await page.evaluate(() => window.scrollTo(0,0));
          await page.waitForTimeout(140);
          await layout(key);
          await capture(key);
          if (width !== 320) continue;
          await button('Switch to English').click();
          await button('Переключить на русский').waitFor();
          await layout(key + '-en');
          if (label !== 'audit') {
            await click('[data-access-mode]');
            const [temp, saved] = await page.evaluate(() =>
              [document.documentElement.dataset.axoMode, localStorage.getItem('axo-new-mode')]);
            assert.notEqual(temp, theme);
            assert.equal(saved, theme);
            await click('[data-access-mode]');
          }
          await button('Переключить на русский').click();
          await button('Switch to English').waitFor();
        }
      }
    }
  }

  async function journal(navigate, base, capture) {
    fixtures[setup] = status(true);
    await navigate(base + '/new/audit-log');
    const action = name => click('[data-audit] [data-action=' + name + ']');
    const first = id => wait('[data-audit=ready] [data-entry-id="' + id + '"]');
    const ids = () => locate('[data-entry-id]').evaluateAll(list => list.map(el => Number(el.dataset.entryId)));
    await first(150);
    assert.equal((await ids()).length, 25);
    rows.unshift({ ...rows[0], id: 151 });
    await action('next');
    await first(125);
    assert.deepEqual(await ids(), Array.from({length: 25}, (_,i) => 125-i));
    await action('prev');
    await first(151);
    await click('[data-outcome=failed]');
    await first(92);
    assert.equal(await locate('[data-entry-result=failed]').count(), 20);
    const expanded = locate('[data-entry-id] summary').first();
    await expanded.click();
    await expanded.evaluate(el => el.scrollIntoView({ block: 'center' }));
    await layout('expanded event');
    await capture('detail-audit');
    await action('clear');
    await first(151);
    for (const term of ['Создан пользователь', 'User created']) {
      await locate('[data-audit-search]').fill(term);
      await locate('[data-audit-search]').press('Enter');
      await first(93);
      assert.equal((await ids()).length, 10);
    }
    await action('clear');
    await first(151);
    await click('[data-audit-scope=current]');
    await first(93);
    assert.equal((await ids()).length, 21);
    assert.equal(await locate('[data-entry-id]:not([data-entry-project=p])').count(), 0);
    await locate('[data-entry-id="93"] summary').click();
    await locate('[data-entry-id="93"] [data-audit-related=action]').click();
    await first(93);
    await wait('[data-audit=ready]');
    assert.equal((await ids()).length, 10);
    assert.equal(await locate('[data-audit-search]').inputValue(), 'auth.account.created');
    assert.equal(await locate('[data-audit-scope=current]').getAttribute('aria-pressed'), 'true');
    await capture('detail-journal-scope');
    auditStatus = 503;
    await action('refresh');
    await wait('[data-audit] [data-action=retry]');
    auditStatus = 200;
    await action('retry');
    await first(93);
    auditStatus = 403;
    await action('refresh');
    await wait('[data-audit=denied]');
    assert.equal((await ids()).length, 0);
    assert.equal(await locate('[data-audit-search]').count(), 0);
  }

  async function signIn(navigate, base, capture) {
    const password = 'sign-in-test-only ';
    const login = api + 'auth/login';
    const fields = [];
    await page.route(base + login, r => {
      const body = r.request().postDataJSON();
      fields.push(body);
      if (!body.totp_code) return r.fulfill({ status: 401, json: { code: 'TOTP_REQUIRED' } });
      return r.fulfill({ json: { expires_at: new Date(Date.now()+3600000).toISOString() } });
    });
    await page.route(base + setup, r => r.fulfill({ status: 503, json: {} }), { times: 1 });
    await navigate(base + '/login/');
    await wait('[data-stage=unavailable]');
    await button('Повторить проверку').click();
    await locate('#username').fill(' owner ');
    await locate('#password').fill(password);
    await submit();
    await wait('#totp');
    await layout('password challenge');
    await capture('detail-login');
    await button('Вернуться к входу').click();
    await wait('#password');
    assert.equal(await locate('#password').inputValue(), '');
    await locate('#username').fill('owner');
    await locate('#password').fill(password);
    await submit();
    const checklist = api + 'workspace/checklist';
    fixtures[checklist] = {};
    await locate('#totp').fill('1234567');
    await submit();
    assert.equal(fields.length, 2);
    await locate('#totp').fill('123 456');
    await wait('[data-login-code-state=complete]');
    await submit();
    await page.waitForURL(/\/new\/?$/);
    const error = locate('[role=alert]').filter({ hasText: 'Не удалось прочитать шаги' });
    await error.waitFor();
    fixtures[checklist] = { steps: [{ id: 'nodes', done: true }, { id: 'totp', done: true }] };
    await error.getByRole('button', { name: 'Повторить' }).click();
    await wait('[data-engine-screen=checklist] summary');
    const credentials = { username: 'owner', password };
    assert.deepEqual(fields, [credentials, credentials, { ...credentials, totp_code: '123456' }]);
    await page.unroute(base + login);

    const messages = [];
    await page.route(base + tg + 'finish', r => {
      const body = r.request().postDataJSON();
      messages.push(body);
      return r.fulfill({ json: body.totp_code ? { ok: true } : { totp_required: true } });
    });
    await navigate(base + '/login/?telegram=finish');
    await locate('#telegram-totp').fill('123456');
    assert.equal(await locate('#password').count(), 0);
    await submit();
    await page.waitForURL(/\/new\/?$/);
    assert.deepEqual(messages, [{ totp_code: '' }, { totp_code: '123456' }]);
    await page.unroute(base + tg + 'finish');
  }

  async function bootstrap(navigate, base, capture) {
    fixtures[setup] = { ...status(false), sealed: true };
    await navigate(base + '/setup/');
    await wait('[data-setup=sealed]');
    assert.equal(await locate('form').count(), 0);
    fixtures[setup] = status(false);
    await button('Проверить состояние').click();
    const key = 'aB7C'.repeat(16);
    const pass = 'setup-fixture-only';
    await locate('#setup-token').fill(key);
    await wait('[data-setup-key-state=valid]');
    await submit();
    await locate('#setup-user').fill('owner');
    await submit();
    await locate('#setup-password').fill(pass);
    await locate('#setup-repeat').fill(pass + 'x');
    await submit();
    await wait('#setup-error');
    await locate('#setup-repeat').fill(pass);
    await wait('[data-setup-password-state=valid]');
    await wait('[data-setup-match=match]');
    await submit();
    await wait('[data-setup=review]');
    await layout('setup review');
    assert.equal(await locate('[data-setup] input').count(), 0);
    const stored = await page.evaluate(() => JSON.stringify([localStorage,sessionStorage,document.body.innerText]));
    assert(!stored.includes(pass) && !stored.includes(key));
    await capture('detail-setup');
    await click('[data-setup-edit-user]');
    assert.equal(await locate('#setup-user').inputValue(), 'owner');
    await submit();
    assert.equal(await locate('#setup-password').inputValue(), '');
    assert.equal(await locate('#setup-repeat').inputValue(), '');
    await locate('#setup-password').fill(pass);
    await locate('#setup-repeat').fill(pass);
    await submit();
    await wait('[data-setup=review]');

    // The server might have committed the first owner before losing the response.
    let writes = 0;
    const admin = base + api + 'setup/admin';
    await page.route(admin, r => {
      writes++;
      assert.equal(r.request().headers()['x-axottle-setup-token'], key);
      assert.deepEqual(r.request().postDataJSON(), { username: 'owner', password: pass });
      return r.fulfill({ status: 503, json: {} });
    });
    await page.route(base + setup, r => r.fulfill({ status: 503, json: {} }), { times: 1 });
    await button('Создать владельца').click();
    await wait('[data-setup=unknown]');
    assert.equal(await locate('[data-setup] form').count(), 0);
    fixtures[setup] = status(true);
    await button('Проверить состояние').click();
    await wait('#username');
    assert.equal(writes, 1);
    await page.unroute(admin);
  }

  async function run(navigate, base, capture) {
    const path = base + audit + '**';
    await page.route(path, feed);
    await screens(navigate, base, capture);
    await journal(navigate, base, capture);
    await page.unroute(path);
    await signIn(navigate, base, capture);
    await bootstrap(navigate, base, capture);
  }
  return { run };
}
module.exports = { onboardingScenarios, setupStatus: status };
