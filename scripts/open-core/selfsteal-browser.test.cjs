const { test } = require('node:test');
const { migrate } = require('./selfsteal.cjs');
const { migrate: actions } = require('./selfsteal-actions.cjs');
const fs = require('fs'),
  p = require('path'),
  assert = require('node:assert/strict');
const root = process.env.AXOTTLE_UI_150_FIXTURE;
test(
  'SelfSteal deploys after retry, reports the correct failed removal and refreshes the list',
  { skip: !root || !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const { chromium } = require('playwright');
    const tmp = fs.mkdtempSync(p.join(require('os').tmpdir(), 'axo-selfsteal-'));
    const ui = p.join(tmp, 'ui');
    t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
    migrate(root, p.join(tmp, 'initial'));
    actions(p.join(tmp, 'initial'), ui);
    let b = await chromium.launch({ headless: true }),
      page = await b.newPage({ locale: 'ru-RU', viewport: { width: 1360, height: 940 } });
    page.setDefaultTimeout(6000);
    const op = {
      username: 'root',
      id: 'u',
      is_admin: true,
      is_bootstrap_superuser: true,
      global_projects: true,
      permissions: ['global.admin', '*'],
      project_ids: ['p'],
      role: 'admin',
      language: 'ru',
      status: 'active',
    };
    const projects = [{ id: 'p', name: 'Sandbox', is_default: true, enabled: true }];
    const err = [];
    let ready = false,
      installed = false,
      denied = true;
    const confirmed = [];
    page.on('dialog', async (d) => {
      confirmed.push(d.message());
      await d.accept();
    });
    const sent = [];
    page.on('pageerror', (e) => {
      err.push(e.message);
    });
    await page.context().addCookies([{ url: 'https://test.invalid/', name: 'axo_authed', value: '1' }]);
    await page.route('**/*', async (r) => {
      const u = new URL(r.request().url()),
        k = u.pathname;
      if (u.hostname !== 'test.invalid') return r.abort();
      if (k.startsWith('/api/')) {
        const templates = [
          { id: 'empty', slug: 'empty', status: 'disabled', name: 'Old' },
          { id: 'ink', slug: 'inkdown', name: 'Inkdown', status: 'available', category: 'utility', tags: [] },
        ];
        const node = {
          id: 'n',
          name: 'RU-test',
          domain: 'site.example.org',
          ip: '5.6.7.8',
          status: 'active',
        };
        if (k.endsWith('/n/selfsteal') && r.request().method() === 'POST') {
          installed = true;
          sent.push(r.request().postDataJSON());
          return r.fulfill({ json: { ok: true } });
        }
        if (k.endsWith('/n/selfsteal') && !ready)
          return r.fulfill({ status: 503, json: { error: 'unavailable' } });
        if (k === '/api/v1/decoy/deployments/site' && r.request().method() === 'DELETE') {
          if (denied)
            return r.fulfill({
              status: 409,
              json: {
                error: 'Агент запретил удаление этого сайта. Проверьте allow_remove.',
                task_id: 'tk_remove',
              },
            });
          installed = false;
          return r.fulfill({ json: { ok: true, id: 'site', task_id: 'tk_done' } });
        }
        const deployments = installed
          ? [
              {
                id: 'site',
                node_id: 'n',
                domain: node.domain,
                template_id: 'ink',
                template: templates[1],
                enabled: true,
                web_server: 'nginx',
                deploy_status: 'deployed',
                last_deployed_at: '2026-12-14T06:12:58Z',
                metadata: {
                  local_tls: true,
                  active_version: 'v1',
                  last_task_id: 'tk_install',
                  last_task_kind: 'decoy.install',
                  last_task_status: 'succeeded',
                },
              },
            ]
          : [];
        const fixtures = {
          '/api/v1/decoy/templates': { templates, items: templates },
          '/api/v1/decoy/deployments': { deployments, items: deployments },
          '/api/v1/nodes/n/selfsteal': {
            validation: {
              node_id: 'n',
              node_name: 'RU-test',
              domain: node.domain,
              agent_online: true,
              agent_status: 'online',
              domain_bound: true,
              dns_resolves: true,
              ssl_valid: true,
              cert_days_left: 40,
              cert_not_after: '2027-01-08T00:00:00Z',
              can_enable: true,
              reasons: [],
            },
            deployment: deployments[0] || null,
          },

          '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
          '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
          '/api/v1/nodes': { nodes: [node], items: [node] },
          '/api/v1/setup/status': {
            setup_complete: true,
            admin_created: true,
            has_admin: true,
            sealed: true,
            needs_setup: false,
            initialized: true,
            completed: true,
            setup_required: false,
          },
          '/api/v1/core/status': { status: 'ok', native_engine: true },
        };
        return r.fulfill({ json: fixtures[k] || {} });
      }
      let f = p.join(ui, k);
      if (!fs.existsSync(f) || fs.statSync(f).isDirectory()) f += '.html';
      if (fs.existsSync(f)) return r.fulfill({ path: f });
      return r.fulfill({ status: 404, body: '' });
    });
    try {
      await page.goto('https://test.invalid/new/selfsteal');
      const click = (s) => page.getByText(s, { exact: true }).last().click();

      await click('Установить на ноду');
      await click('Выберите ноду');
      await click('RU-test');
      await page.getByText('Повторить', { exact: true }).waitFor();
      const submit = page.getByText('Установить SelfSteal на эту ноду', { exact: true });
      assert(await submit.isDisabled());
      ready = true;
      await click('Повторить');
      await page.getByText('Шаблон ещё не установлен', { exact: true }).waitFor();
      assert(await submit.isEnabled());
      assert.equal(await page.getByText('Проверяем…', { exact: true }).count(), 0);
      await submit.click();
      await submit.waitFor({ state: 'hidden' });
      assert.deepEqual(sent, [{ template_id: 'ink' }]);
      await page.getByText('site.example.org', { exact: true }).waitFor();
      await page.getByText('Установлен', { exact: true }).waitFor();
      await page.getByText('Переустановить', { exact: true }).waitFor();
      await page.getByText(/по локальному HTTPS на порту 8443/).waitFor();
      const remove = page.getByTitle('Удалить', { exact: true }).last();
      await remove.click();
      await page.getByText('tk_remove', { exact: true }).waitFor();
      assert.equal(await page.getByText('tk_install', { exact: true }).count(), 0);
      assert.match(await page.locator('body').innerText(), /allow_remove/);
      assert.match(confirmed[0], /REALITY/);
      await page.keyboard.press('Escape');
      denied = false;
      await remove.click();
      await page.getByText('site.example.org', { exact: true }).waitFor({ state: 'hidden' });
      assert.equal(confirmed.length, 2);
      assert.deepEqual(err, []);
    } finally {
      await b.close();
    }
  },
);
