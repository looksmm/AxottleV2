const fs = require('fs'),
  p = require('path'),
  assert = require('node:assert/strict');
const { test } = require('node:test');
const { migrate } = require('./flow-actions.cjs');
const os = require('node:os');
const fixture = process.env.AXOTTLE_UI_BASE || process.env.AXOTTLE_UI_170_FIXTURE;
test(
  'Flow Studio actions in the exported panel',
  { skip: !fixture || !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const { chromium } = require('playwright');
    const root = fs.mkdtempSync(p.join(os.tmpdir(), 'axo-browser-'));
    t.after(() => fs.rmSync(root, { recursive: true, force: true }));
    const ui = p.join(root, 'ui');
    if (process.env.AXOTTLE_UI_BASE) require('./flow-relay.cjs').migrate(fixture,ui);
    else migrate(fixture, ui);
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
    const seen = [],
      err = [];

    let groups = [
      {
        id: 'p1',
        name: 'Poland',
        type: 'transit_pool',
        revision: 'a',
        policy: { strategy: 'leastPing' },
        member_count: 2,
        eligible_count: 2,
        flow_usage_count: 1,
      },
      {
        id: 'p2',
        name: 'Spare',
        type: 'transit_pool',
        revision: 'b',
        policy: { strategy: 'leastPing' },
        member_count: 0,
        eligible_count: 0,
        flow_usage_count: 0,
      },
    ];
    let units = [
      {
        id: 'u1',
        name: 'Варшава',
        status: 'applied',
        work_state: 'applied',
        active_version_id: 'a',
        node_count: 2,
        mode: 'standalone',
      },
      { id: 'u2', name: 'Spare', status: 'draft', mode: 'standalone' },
    ];
    const writes = [];
    page.on('pageerror', (e) => {
      err.push(e.message);
    });
    await page.context().addCookies([{ url: 'https://test.invalid/', name: 'axo_authed', value: '1' }]);
    await page.addInitScript(() => sessionStorage.setItem('axo.workspace','p'));
    await page.route('**/*', async (r) => {
      const u = new URL(r.request().url()),
        k = u.pathname;
      if (u.hostname !== 'test.invalid') return r.abort();
      if (k==='/axottle-assets/flow-tools.js') return r.fulfill({
        contentType:'text/javascript',
        body:process.env.AXOTTLE_CLIENT_MODULE ? fs.readFileSync(process.env.AXOTTLE_CLIENT_MODULE) : 'export const panelFetch=window.fetch.bind(window);',
      });
      if (k.startsWith('/api/')) {
        seen.push(k);

        if (r.request().method() !== 'GET' && /^\/api\/v1\/(connection-units|node-groups)\//.test(k)) {
          const method = r.request().method();
          writes.push([method, k, u.searchParams.get('revision')]);
          if (method === 'PATCH') {
            const body = r.request().postDataJSON();
            assert.deepEqual(body, { name: 'Warsaw', revision: 'a' });
            groups[0].name = body.name;
            return r.fulfill({ json: groups[0] });
          }
          if (k.includes('node-groups')) groups = groups.slice(0, 1);
          else units = units.filter((x) => !k.endsWith('/' + x.id));
          return r.fulfill({ json: { ok: true } });
        }
        const fixtures = {
          '/api/v1/node-groups': { groups },
          '/api/v1/connection-units': { units },
          '/api/v1/connection-units/u1/delete-preview': {
            name: 'Варшава',
            revision: 'one',
            applied: true,
            account: 'account1',
            hosts: [{ name: 'host-1', id: 'h' }],
            templates: [{ id: 't', name: 'T1' }],
            profiles: [{ id: 'e', name: 'entry' }],
          },
          '/api/v1/connection-units/u2/delete-preview': { name: 'Spare', revision: 'two', applied: false },
          '/api/v1/health/connection-units': { rows: [] },
          '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
          '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
          '/api/v1/nodes': { nodes: [], items: [] },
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
      const tab = async (id) => page.goto('https://test.invalid/new/connection-units?section=' + id);
      const button = (name) => page.getByRole('button', { name, exact: true });
      await tab('transit');
      await button('Переименовать Poland').waitFor();
      assert(await button('Удалить внутреннюю точку Poland').isDisabled());
      await button('Переименовать Poland').click();
      const input = page.getByRole('textbox', { name: 'Название', exact: true });
      await input.fill('  ');
      assert(await button('Сохранить').isDisabled());
      await input.fill(' Warsaw ');
      await button('Сохранить').click();
      await button('Переименовать Warsaw').waitFor();
      await button('Удалить внутреннюю точку Spare').click();
      await button('Удалить').click();
      await button('Удалить внутреннюю точку Spare').waitFor({ state: 'detached' });
      await tab('flows');
      await button('Удалить Flow Варшава').waitFor();
      assert.equal(await page.locator('a button[aria-label^="Удалить Flow"]').count(), 0);
      await button('Удалить Flow Варшава').click();
      await page.getByText('Хосты · 1', { exact: true }).click();
      await page.getByText('host-1', { exact: true }).waitFor();
      assert(await button('Удалить').isDisabled());
      await button('Отмена').click();
      assert.equal(writes.length, 2);
      await page.setViewportSize({ width: 390, height: 844 });
      await button('Удалить Flow Варшава').click();
      await page.getByRole('textbox', { name: 'Название Flow', exact: true }).fill('Варшава');
      await button('Удалить').click();
      await button('Удалить Flow Варшава').waitFor({ state: 'detached' });
      await button('Удалить Flow Spare').click();
      await button('Удалить').click();
      await button('Удалить Flow Spare').waitFor({ state: 'detached' });
      assert.deepEqual(writes, [
        ['PATCH', '/api/v1/node-groups/p1', null],
        ['DELETE', '/api/v1/node-groups/p2', 'b'],
        ['DELETE', '/api/v1/connection-units/u1', 'one'],
        ['DELETE', '/api/v1/connection-units/u2', 'two'],
      ]);
      assert.deepEqual(err, []);
    } catch (e) {
      console.error(err, seen.slice(-14), (await page.locator('body').innerText()).slice(-800));
      throw e;
    } finally {
      await b.close();
    }
  },
);
