'use strict';
// node scripts/browser/node-list-loading.cjs [path/to/static/export]
// Offline cold navigations. All API responses are synthetic, with a fixed delay on the list read.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const path = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const root = path.resolve(process.argv[2] || path.join(__dirname, '../../bin/team-web/out'));
const origin = 'https://panel.test';
const lag = 120;
const samples = 5;

function content(screen, monitoring, count) {
  const now = new Date().toISOString();
  const rows = Array.from({ length: count }, (_, i) => ({
    id: 'n-' + i,
    project_id: 'p',
    name: 'Node ' + i,
    ip: '192.0.2.' + (i + 1),
    management_mode: 'axottle_managed',
    status: 'active',
    agent_status: 'online',
    node_type: 'worker',
    directory: {
      as_of: now,
      heartbeat_at: now,
      has_agent: true,
      metrics: { measured_at: now, received_at: now, cpu: 17, memory: 30, disk: 50 },
    },
    availability:
      monitoring && i === 0
        ? { status: 'incident', updated_at: now, expires_at: new Date(Date.now() + 90000).toISOString() }
        : undefined,
  }));
  if (screen === 'nodes') return { items: rows };
  return {
    project: 'p',
    now,
    scheduler: true,
    https: true,
    peers: true,
    pair: true,
    days: 30,
    confirm: 3,
    recover: 3,
    nodes: rows.map(({ id, name, ip, management_mode }) => ({
      id,
      name,
      ip,
      management_mode,
      updated_at: now,
      has_agent: true,
      supported: true,
      capable: true,
      live: true,
      signal: { status: 'ok' },
    })),
  };
}

async function scenario(browser, screen, monitoring, slow = false) {
  const context = await browser.newContext({
    offline: true,
    serviceWorkers: 'block',
    viewport: { width: 1440, height: 940 },
  });
  const page = await context.newPage();
  page.setDefaultTimeout(4500);
  const nodes = screen === 'nodes',
    allowed = nodes || monitoring,
    count = nodes ? 100 : 24;
  const selector = nodes ? '[data-node-directory] button[data-agentless]' : '.av-node';
  const list = nodes ? '/api/v1/nodes' : '/api/v1/health/availability';
  const op = {
    username: 'reader',
    id: 'u',
    is_admin: false,
    is_bootstrap_superuser: false,
    global_projects: false,
    permissions: ['nodes.view', ...(monitoring ? ['health.view'] : [])],
    project_ids: ['p'],
    role: 'operator',
    language: 'ru',
    status: 'active',
  };
  const projects = [{ id: 'p', name: 'Sandbox', is_default: true, enabled: true }];
  const fixtures = {
    '/api/v1/core/presentation': {
      name: 'AxottleV2',
      language: 'ru',
      timezone: 'UTC',
      workspace_tools: 'enabled',
    },
    '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
    '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
  };
  const calls = [],
    faults = [];
  page.on('pageerror', (e) => faults.push(e.message));
  const first = Promise.withResolvers(),
    second = Promise.withResolvers();
  await context.route('**/*', async (r) => {
    const url = new URL(r.request().url()),
      p = url.pathname;
    if (url.origin !== origin || r.request().method() !== 'GET') return r.abort();
    if (p === '/new/' + screen) return r.fulfill({ path: path.join(root, p + '.html') });
    if (p.startsWith('/_next/static/')) return r.fulfill({ path: path.join(root, p) });
    if (!p.startsWith('/api/')) return r.fulfill({ status: 404 });
    if (p === '/api/v1/nodes' || p === '/api/v1/health/availability') {
      calls.push(p + url.search);
      if (p !== list || (nodes && url.searchParams.get('view') !== 'directory') || !allowed) {
        faults.push(p + url.search);
        return r.fulfill({ status: 403, json: {} });
      }
      if (slow && calls.length === 1) {
        await first.promise;
        return r.fulfill({ status: 503, json: {} });
      }
      if (slow) await second.promise;
      else await delay(lag);
      return r.fulfill({ json: content(screen, monitoring, count) });
    }
    return r.fulfill({ json: fixtures[p] || {} });
  });
  try {
    await page.goto(origin + '/new/' + screen, { waitUntil: 'domcontentloaded' });
    if (!allowed) {
      await page
        .getByText(/Нужны права на просмотр нод|You need permission to view nodes/)
        .first()
        .waitFor();
      assert.deepEqual(calls, []);
      assert.deepEqual(faults, []);
      return;
    }
    let pending;
    if (slow) {
      const waiting = page
        .locator(nodes ? '[data-node-directory]' : '.av-root')
        .getByText(/Загружаем данные|Получаем результаты|Loading data|Loading results/)
        .first();
      await waiting.waitFor();
      await delay(350);
      assert.equal(calls.length, 1);
      assert.equal(await waiting.isVisible(), true);
      assert.equal(await page.locator(selector).count(), 0);
      first.resolve();
      const retry = page.getByRole('button', { name: /^(Повторить|Retry)$/ }).first();
      await retry.click();
      await delay(300);
      pending = await waiting.isVisible();
      if ((await retry.isVisible()) && (await retry.isEnabled())) await retry.click();
      await delay(150);
      second.resolve();
    }
    await page.waitForFunction(
      ({ selector, count }) => document.querySelectorAll(selector).length === count,
      { selector, count },
    );
    const ms = await page.evaluate(
      () =>
        new Promise((r) =>
          requestAnimationFrame(() => requestAnimationFrame(() => r(Math.round(performance.now())))),
        ),
    );
    assert.deepEqual(faults, []);
    if (nodes)
      assert.equal(await page.locator('[data-node-availability="incident"]').count(), monitoring ? 1 : 0);
    if (slow) console.log({ screen, monitoring, requestCount: calls.length, pending });
    assert.equal(calls.length, slow ? 2 : 1);
    if (slow) assert.equal(pending, true, 'Retry must indicate that the request is pending');
    return ms;
  } catch (error) {
    console.error({ screen, monitoring, calls, faults });
    throw error;
  } finally {
    first.resolve();
    second.resolve();
    await context.close();
  }
}

(async () => {
  const browser = await chromium.launch();
  try {
    await scenario(browser, 'health', false);
    const cases = [
      ['nodes', false],
      ['nodes', true],
      ['health', true],
    ];
    const times = cases.map(() => []);
    for (let i = 0; i <= samples; i++)
      for (const [j, test] of cases.entries()) {
        const ms = await scenario(browser, ...test);
        if (i) times[j].push(ms);
      }
    for (const [j, [screen, monitoring]] of cases.entries()) {
      const ms = times[j].sort((a, b) => a - b);
      console.log({ screen, monitoring, lag, ms, median: ms[Math.floor(ms.length / 2)] });
    }
    const errors = [];
    for (const test of cases)
      try {
        await scenario(browser, ...test, true);
      } catch (e) {
        errors.push(e);
      }
    if (errors.length) throw new AggregateError(errors, 'Slow response checks failed');
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
