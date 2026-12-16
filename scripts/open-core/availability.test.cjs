'use strict';
const { test } = require('node:test');
const fs = require('node:fs'),
  path = require('node:path'),
  assert = require('node:assert/strict');
const { migrate } = require('./availability.cjs');
const root = process.env.AXOTTLE_UI_161_FIXTURE;
test(
  'availability report, project settings and Flow integration in the served export',
  { skip: !root || !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const { chromium } = require('playwright');
    const tmp = fs.mkdtempSync(path.join(require('os').tmpdir(), 'axo-availability-')),
      ui = path.join(tmp, 'ui');
    t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
    migrate(root, ui);
    const b = await chromium.launch({ headless: true });
    t.after(() => b.close());
    const page = await b.newPage({ locale: 'ru-RU', viewport: { width: 1360, height: 940 } });
    page.setDefaultTimeout(4600);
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
    const node = {
      id: 'n',
      name: 'RU-test',
      domain: 'site.example.org',
      ip: '192.0.2.3',
      status: 'active',
      management_mode: 'axottle_managed',
    };
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    await page.context().addCookies([{ url: 'https://test.invalid/', name: 'axo_authed', value: '1' }]);
    const pol = {
      revision: '1',
      can_manage: true,
      node_service_interval: 120,
      node_reachability_interval: 60,
      unit_synthetic_interval: 300,
      notification_channels: ['telegram', 'panel'],
      metrics_retention_days: 7,
      scheduler_enabled: true,
      https_enabled: true,
      peer_checks_enabled: true,
      socket_check_enabled: true,
      path_failures: 3,
      path_recoveries: 3,
      path_repeat_enabled: false,
      path_delta: 10,
      https_interval: 120,
      peer_interval: 300,
      path_history_days: 30,
    };
    const at = Math.floor(Date.now() / 1000),
      v = {
        code: 'tls_timeout',
        sent: 400,
        tcp_ms: 45,
        at,
        total: 1,
        ok: 0,
        evidence: 'zero',
        client: '203.0.113.1:19871',
      };
    const view = {
      project: 'p',
      scheduler: true,
      https: true,
      peers: true,
      now: new Date().toISOString(),
      names: { n: 'RU-test', p: 'Second' },
      nodes: [
        {
          ...node,
          host: node.domain,
          supported: true,
          capable: true,
          live: true,
          sources: {
            core: v,
            xray: { code: 'tunnel', at, total: 19, ok: 0, flows: 4 },
            p: { ...v, code: 'ok', http: 200, tls_ms: 10, ok: 1 },
          },
          signal: { status: 'incident' },
          daily: [{ day: Math.floor(at / 86400), source: 'core', ok: 1, total: 4 }],
          history: [{ source: 'core', ...v }],
        },
      ],
      days: 30,
    };
    const writes = [];
    await page.route('**/*', async (r) => {
      const u = new URL(r.request().url()),
        k = u.pathname;
      if (u.hostname !== 'test.invalid') return r.abort();
      if (k.startsWith('/api/')) {
        const f = {
          '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
          '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
          '/api/v1/nodes': { nodes: [node], items: [node] },
          '/api/v1/nodes/n': { ...node, node },
          '/api/v1/nodes/n/agent': { agent: { status: 'online' } },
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
          '/api/v1/health/availability': view,
          '/api/v1/health/settings': pol,
          '/api/v1/health/external-providers': {
            project: 'p',
            scheduler: true,
            probes: Object.fromEntries(
              ['latencylab', 'iwtsy'].map((k) => [
                k,
                { state: { policy: { targets: [], interval: 360, daily: 5 }, readings: {} } },
              ]),
            ),
            nodes: [],
          },
        };
        if (r.request().method() === 'PATCH' && k.endsWith('/health/settings')) {
          const patch = r.request().postDataJSON();
          writes.push(patch);
          Object.assign(pol, patch);
        }
        return r.fulfill({ json: f[k] || {} });
      }
      let file = path.join(ui, k === '/new/nodes/n' ? 'new/nodes/_.html' : k);
      if (!fs.existsSync(file) || fs.statSync(file).isDirectory()) file += '.html';
      return fs.existsSync(file) ? r.fulfill({ path: file }) : r.fulfill({ status: 404, body: '' });
    });
    try {
      await page.goto('https://test.invalid/new/nodes/n?tab=availability');
      await page.getByText('Тайм-аут TLS').first().waitFor();
      await page.getByText('Second').first().waitFor();
      const download = page.waitForEvent('download');
      await page.getByText('Отчёт для хостера').first().click();
      const body = fs.readFileSync(await (await download).path(), 'utf8');
      assert.match(body, /0 входящих байт/);
      assert.doesNotMatch(body, /Xray|Second/);
      await page.setViewportSize({ width: 390, height: 844 });
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 2));
      await page.setViewportSize({ width: 1280, height: 840 });
      await page.goto('https://test.invalid/new/settings?tab=health');
      const input = page.getByText('HTTPS с панели', { exact: true }).first();
      await input.waitFor();
      const repeat = page.getByRole('switch', { name: 'Повторять при изменении доступности' });
      const threshold = page.getByText('Порог повторного оповещения', { exact: true }).first();
      await repeat.waitFor();
      assert.equal(await threshold.count(), 0);
      const toggleRepeat = () => repeat.click();
      await toggleRepeat();
      await threshold.waitFor();
      await page.getByText('Сохранить', { exact: true }).last().click();
      await page.waitForTimeout(300);
      assert.deepEqual(writes.splice(0), [{ revision: '1', path_repeat_enabled: true }]);
      await toggleRepeat();
      await threshold.waitFor({ state: 'detached' });
      await page.getByText('Сохранить', { exact: true }).last().click();
      await page.waitForTimeout(300);
      assert.deepEqual(writes.splice(0), [{ revision: '1', path_repeat_enabled: false }]);
      await page.reload();
      await repeat.waitFor();
      assert.equal(await threshold.count(), 0);
      await page.getByRole('switch', { name: 'HTTPS с панели', exact: true }).click();
      await page.getByText('Сохранить', { exact: true }).last().click();
      await page.waitForTimeout(300);
      assert.deepEqual(writes, [{ revision: '1', https_enabled: false }]);
      await page
        .getByText(/Probe.*провайдер|провайдер.*Probe/i)
        .first()
        .click();
      await page.getByRole('button', { name: 'Агенты Axottle' }).click();
      await page.locator('a[href$="n?tab=availability"]').first().waitFor();
      assert.deepEqual(errors, []);
    } catch (e) {
      console.error(errors, (await page.locator('body').innerText()).slice(-980));
      throw e;
    }
  },
);
