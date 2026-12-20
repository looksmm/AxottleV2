/* Only for a disposable database. Never calls Apply or any agent operations. */
const { chromium } = require('playwright');
const fs = require('node:fs'),
  assert = require('node:assert/strict');
const baseURL = process.env.AXOTTLE_TEST_ORIGIN;
assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(baseURL));
async function test() {
  const b = await chromium.launch();
  try {
    const c = await b.newContext({ baseURL, viewport: { width: 1440, height: 940 } });
    const headers = { Origin: baseURL, Referer: baseURL + '/' };
    const call = async (path, data, method = data ? 'POST' : 'GET') =>
      c.request.fetch('/api/v1/' + path, { method, headers, data });
    const api = async (...args) => {
      const r = await call(...args);
      assert.ok(r.ok(), args[0] + r.status());
      return r.json();
    };
    await api('auth/login', {
      username: process.env.AXOTTLE_TEST_USER,
      password: fs.readFileSync(process.env.AXOTTLE_TEST_PASSWORD_FILE, 'utf8').trim(),
    });
    await c.route('**/*', (r) => (new URL(r.request().url()).origin === baseURL ? r.continue() : r.abort()));
    await api('projects', { name: 'Another ' + Date.now() });
    const id = (await api('projects')).projects[0].id;
    headers['X-Axottle-Project'] = id;
    await c.addInitScript((id) => sessionStorage.setItem('axo.workspace', id), id);
    const a = await c.newPage(),
      errors = [];
    a.setDefaultTimeout(4500);
    a.on('pageerror', (e) => {
      errors.push(e.message);
      console.error(e.message.slice(0, 160));
    });
    a.on('response', (r) => {
      if (r.status() >= 400) errors.push([r.status(), new URL(r.url()).pathname]);
    });
    const button = (name) => a.getByRole('button', { name, exact: true }).first();
    const visit = async (n) => {
      await a.goto('/new/' + n);
      await a.locator('main').waitFor();
      await a.waitForTimeout(500);
    };

    // A previous bookmark must not probe unavailable archive APIs in embedded mode.
    const archiveURL = '**/api/v1/projects/*/flow-archives';
    const bridgeURL = '**/api/v1/projects/*/bridge-connection';
    const modeURL = '**/api/v1/core/presentation';
    const requests = [];
    for (const [pattern, json] of [[archiveURL, { flows: [] }], [bridgeURL, { origin: '' }]]) {
      await a.route(pattern, (r) => {
        requests.push(pattern);
        return r.fulfill({ json });
      });
    }
    await a.goto('/new/flows');
    await a.waitForURL(/\/new\/connection-units\/?$/);
    assert.deepEqual(requests, []);
    let retry = false;
    await a.route(modeURL, (r) => {
      if (!retry) return r.fulfill({ status: 503, json: { error: 'unavailable' } });
      return r.fulfill({ json: { name: 'Axottle', language: 'ru', timezone: 'UTC', flow_archives: 'enabled' } });
    });
    await a.setViewportSize({ width: 360, height: 800 });
    await visit('flows');
    await button('Повторить').waitFor();
    assert.deepEqual(errors.splice(0), [[503, '/api/v1/core/presentation']]);
    assert.deepEqual(requests, []);
    retry = true;
    await button('Повторить').click();
    await a.locator('main').getByText('Архив Flow', { exact: true }).first().waitFor();
    await a.locator('#flow-name').waitFor();
    await a.waitForLoadState('networkidle');
    assert.deepEqual(requests.sort(), [archiveURL, bridgeURL].sort());
    for (const pattern of [archiveURL, bridgeURL, modeURL]) await a.unroute(pattern);
    console.log('Flow bookmark, archive enabled and retry after 503 OK');
    await a.setViewportSize({ width: 1440, height: 940 });

    await a.route('**/api/v1/subscription-page/server*', (r) =>
      r.fulfill({ json: { project_id: id, connection_id: 'test', server: null } }),
    );
    await a.route('**/api/v1/subscription-page/remnawave*', (r) =>
      r.fulfill({
        json: {
          project_id: id,
          connection_id: 'test',
          page_id: 'sample',
          deploy: true,
          pages: [{ uuid: 'sample', name: 'Sample' }],
          connections: [{ id: 'test', name: 'Test' }],
          name: 'Sample',
          revision: 1,
          settings: { brand: 'Test', support: 'https://example.org/', apps: { ios: [] } },
        },
      }),
    );
    const example = {
      id: 'check',
      project_id: id,
      name: 'Check health',
      status: 'applied',
      active_version_id: 'v',
      work_state: 'applied',
    };
    const listing = /\/api\/v1\/connection-units\/?(?:\?.*)?$/;
    const health = /\/api\/v1\/health\/connection-units\/analytics\/?(?:\?.*)?$/;
    await a.route(listing, (r) => r.fulfill({ json: { items: [example] } }));
    let current = 'normal';
    await a.route(health, (r) =>
      r.fulfill({
        json: {
          generated_at: new Date(Date.now() - (current === 'old' ? 180000 : 0)).toISOString(),
          items: [
            {
              flow_id: 'check',
              active_version_id: 'v',
              capacity:
                current === 'full'
                  ? {
                      status: 'critical',
                      freshness: 'fresh',
                      code: 'capacity_critical',
                      max_utilization_resource: 'disk',
                      max_utilization_percent: 95,
                    }
                  : null,
              tunnel: {
                status: 'ok',
                code: 'tunnel_ok',
                freshness: 'fresh',
                successful: 1,
                failed: 0,
                checks: [{ name: 'entry', status: 'ok', latency_ms: 25 }],
              },
            },
          ],
        },
      }),
    );
    await a.route('**/api/v1/health/connection-units/check/diagnostics', (r) =>
      r.fulfill({
        json: {
          probes: [
            { id: 12, checked_at: new Date().toISOString(), status: 'ok', details: { path: 'entry' } },
            {
              id: 11,
              checked_at: new Date(Date.now() - 60000).toISOString(),
              status: 'failed',
              error_code: 'ws_response_timeout',
              details: {
                path: 'r_sample',
                site_http: 200,
                timing: { entry_family: 'ipv6', phase: 'tls', connect_ms: 0, tls_ms: 430 },
              },
            },
          ],
        },
      }),
    );
    await visit('connection-units/verification');
    const group = a.getByRole('group', { name: 'Состояние Flow' });
    const filter = (pattern) => group.getByRole('button', { name: pattern });
    await filter(/Сбои\s*0/).waitFor();
    await a.getByText('Check health', { exact: true }).click();
    await a.getByText('Последние проверки маршрутов', { exact: true }).click();
    await a.getByText(/TLS установлен/).waitFor();
    assert.equal(await a.getByText(/Главная страница.*HTTP 200/).count(), 1);
    await a.getByText(/Вход IPv6.*TLS в туннеле 430 мс .*обрыв/).waitFor();
    const refresh = async (value) => {
      current = value;
      await a.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    };
    await refresh('full');
    await filter(/Сбои\s*1/).click();
    await a.getByRole('button', { name: /Ресурсы.*Диск.*95%/ }).waitFor();
    await refresh('old');
    await a.getByText(/Сводка устарела/).waitFor();
    await filter(/Без замера\s*1/).click();
    await a.getByText('Check health', { exact: true }).waitFor();
    await a.unroute(health);
    await a.unroute(listing);
    console.log('Flow history, live overview, disk warning and expired snapshot OK');
    const nodesLink = a.locator('a[href="/new/nodes"]').first();
    for (const [section, selector] of [
      ['statuspage', 'axottle-statuspage input[name=brand]'],
      ['franchises', 'axottle-franchises input[data-k=Name], [data-franchises] input[name=franchiseName]'],
      ['subscription-page', 'axottle-subpage input[name=brand]'],
    ]) {
      await visit(section);
      if (section === 'franchises') await button(/^(Создать франшизу|Новая франшиза)$/).click();
      const input = a.locator(selector).first();
      await input.fill('kept until consent');
      assert.ok(
        await a.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))),
      );
      if (section === 'statuspage') {
        const projectBox = a.getByLabel('Текущий проект', { exact: true });
        await projectBox.click();
        await a.getByRole('option').last().click();
        await button('Остаться').click();
        assert.equal(await input.inputValue(), 'kept until consent');
        assert.equal(await a.evaluate(() => sessionStorage.getItem('axo.workspace')), id);
      }
      await nodesLink.click();
      await button('Остаться').click();
      assert.equal(await input.inputValue(), 'kept until consent');
      await nodesLink.click();
      await button('Уйти без сохранения').click();
      await a.waitForURL(/\/new\/nodes\/?$/);
      console.log(section, 'unsaved form guard OK');
    }
    await a.route('**/api/v1/audit-log', (r) =>
      r.fulfill({
        json: {
          entries: ['ok', 'failed', null].map((status, i) => ({
            id: i,
            actor_id: 'tester',
            status,
            action: 'settings.updated',
            summary: 'Fixture',
            created_at: new Date().toISOString(),
          })),
        },
      }),
    );
    for (const width of [360, 1440]) {
      await a.setViewportSize({ width, height: 860 });
      await visit('audit-log');
      const q = a.getByLabel('Поиск в журнале');
      for (const query of ['Изменены настройки', 'Settings changed', 'settings.updated', 'tester']) {
        await q.fill(query);
        const rows = a.locator('main tbody tr');
        assert.equal(await rows.count(), 3);
        for (const label of ['Ошибка', 'Успешно', 'Неизвестно'])
          assert.ok((await rows.allTextContents()).some((v) => v.includes(label)));
      }
      await q.fill('no-results');
      await a.getByText('Нет совпадений среди последних событий').waitFor();
      console.log('audit', width, 'OK');
    }
    const node = (
      await api('nodes', {
        name: 'Probe ' + Date.now(),
        ip: '192.0.2.99',
        management_mode: 'axottle_managed',
        country_code: 'DE',
      })
    ).id;
    let providerWrites = 0;
    a.on('request', (req) => {
      if (req.url().includes('/health/external-providers') && req.method() !== 'GET') providerWrites++;
    });
    for (const width of [390, 1440]) {
      await a.setViewportSize({ width, height: 844 });
      await visit('settings?tab=probes');
      const agents = button('Агенты Axottle');
      const response = a.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/health/availability');
      await agents.click();
      const entry = (await (await response).json()).nodes.find((n) => n.id === node);
      assert.equal(entry.has_agent, false);
      assert.equal(Object.hasOwn(entry, 'agent_id'), false);
      const link = a.locator('a[href="/new/nodes/' + node + '?tab=monitoring"]');
      await link.waitFor();
      await link.locator('..').getByText('Агент отсутствует', { exact: true }).waitFor();
      assert.equal(await a.getByText('Обновите агент', { exact: true }).count(), 0);
      assert.ok((await a.evaluate(() => document.documentElement.scrollWidth)) <= width + 1);
      const dir = process.env.AXOTTLE_TEST_SHOTS;
      if (dir) await a.screenshot({ path: dir + '/probes-agents-' + width + '.png' });
      for (const provider of ['IWTSY', 'LatencyLab']) {
        await button(provider).click();
        await link.waitFor({ state: 'detached' });
        await agents.click();
        await link.waitFor();
      }
      console.log('Probe provider tabs', width, 'OK');
    }
    assert.equal(providerWrites, 0);
    let relay = 0;
    await a.route('**/api/v1/nodes/install/relay-status', (r) => {
      relay++;
      return r.fulfill({
        json: {
          state: 'verified',
          observation: 'pending',
          backend: 'nginx',
          listen_ip: '192.0.2.99',
          port: 443,
          limit: 64,
          target_ip: '192.0.2.1',
          target_id: 'bridge',
          server_name: 'example.test',
          updated_at: new Date().toISOString(),
        },
      });
    });
    for (const width of [360, 1440]) {
      await a.setViewportSize({ width, height: 860 });
      await visit('nodes/' + node + '?tab=relay');
      assert.equal(await a.getByRole('tab', { name: 'Ретранслятор' }).count(), 0);
      assert.equal(relay, 0);
    }
    const card = '**/api/v1/nodes/' + node + '?view=directory';
    let paired = false;
    await a.route(card, async (r) => {
      const response = await r.fetch();
      const raw = await response.json();
      return r.fulfill({
        response,
        json: {
          ...raw,
          node_type: 'relay',
          status: 'active',
          directory: {
            ...raw.directory,
            relay: paired ? { target: 'bridge', port: 443, state: 'verified' } : null,
          },
        },
      });
    });
    await visit('nodes/' + node + '?tab=relay');
    await a.getByText('Пара ещё не настроена').waitFor();
    assert.equal(relay, 0);
    paired = true;
    await visit('nodes/' + node + '?tab=relay');
    await a.getByText(/Служба настроена.*Nginx Stream/).waitFor();
    assert.equal(relay, 1);
    await a.unroute(card);
    console.log('Unpaired and configured relay states OK');
    let count = 0;
    await a.route('**/api/v1/nodes/' + node + '/agent/tasks/tk_previous?view=summary', (r) =>
      r.fulfill({
        json: {
          node_id: node,
          id: 'tk_previous',
          kind: 'decoy.install',
          status: ++count === 1 ? 'running' : 'failed',
          created_at: new Date().toISOString(),
          error_message: count > 1 ? 'Проверить шаблон' : '',
        },
      }),
    );
    await visit('nodes/' + node + '?tab=tasks&task=tk_previous');
    await a.getByText('Проверить шаблон', { exact: true }).waitFor({ timeout: 9500 });
    assert.equal(count, 2);
    console.log('exact task, relay tab guard OK');
    let siteReads = 0;
    await a.route('**/api/v1/nodes/' + node + '/selfsteal', (r) => {
      siteReads++;
      if (siteReads === 2) return r.fulfill({ status: 503, json: { error: 'temporary' } });
      return r.fulfill({
        json: {
          deployment: {
            deploy_status: siteReads === 1 ? 'installing' : 'deployed',
            updated_at: new Date().toISOString(),
            metadata: { last_task_id: 'tk_previous' },
          },
          validation: {},
        },
      });
    });
    await visit('nodes/' + node + '?tab=site');
    await a.getByText(/Ожидаем подтверждения агента/).waitFor();
    await a.getByText(/Не удалось обновить состояние сайта/).waitFor({ timeout: 8000 });
    await a.getByText(/Сайт установлен/).waitFor({ timeout: 8000 });
    assert.equal(siteReads, 3);
    assert.deepEqual(errors.splice(0), [[503, '/api/v1/nodes/' + node + '/selfsteal']]);
    console.log('site status resumed after 503');
    let polls = 0,
      posts = 0;
    await a.route('**/api/v1/agent/update-rollouts*', (r) => {
      if (r.request().method() !== 'GET') posts++;
      const running = ++polls === 1;
      return r.fulfill({
        json: {
          target_version: 'test',
          candidates: { [node]: { eligible: false, message: 'Агент не в сети' } },
          checked_at: new Date().toISOString(),
          items: [
            {
              id: 'r',
              created_at: new Date().toISOString(),
              status: running ? 'canary' : 'failed',
              target_version: 'test',
              nodes: [
                {
                  node_id: node,
                  node_name: 'Example',
                  ordinal: 1,
                  phase: 'canary',
                  status: running ? 'in_progress' : 'failed',
                  reason: running ? '' : 'no update confirmation within one hour',
                },
                {
                  node_id: 'second',
                  ordinal: 2,
                  phase: 'rolling',
                  status: running ? 'waiting' : 'blocked',
                  reason: running ? '' : 'stopped after failure',
                },
              ],
            },
          ],
        },
      });
    });
    await visit('agent-updates');
    await a.getByText(/За час обновление/).waitFor({ timeout: 10000 });
    await a.getByText(/Остановлено после сбоя/).waitFor();
    assert.equal(posts, 0);
    assert.equal(polls, 2);
    console.log('rollout failure, blocked queue, no extra commands OK');
    assert.deepEqual(errors, []);
  } finally {
    await b.close();
  }
}
test().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
