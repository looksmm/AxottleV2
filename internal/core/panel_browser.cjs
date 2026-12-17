'use strict';
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const base = process.argv[2];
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
  id: 'wl',
  name: 'Relay-1',
  node_type: 'relay',
  ip: '192.0.2.4',
  domain: 'relay.example.org',
  project_id: 'p',
  status: 'active',
};
const status = {
  state: 'verified',
  node_id: 'wl',
  target_id: 'ru',
  listen_ip: node.ip,
  target_ip: '192.0.2.7',
  server_name: 'bridge.example.org',
  port: 443,
  limit: 256,
  backend: 'nginx',
  client_address: node.domain,
  domains: [node.domain],
  updated_at: '2026-01-01T00:00:00Z',
  can_site: true,
};
const probe = {
  state: { policy: { targets: [], enabled: false, interval: 360 }, revision: 1, readings: {} },
};
const fixtures = {
  '/api/v1/security/overview': {
    project: 'p',
    can_view: true,
    schedule: { revision: 'sc1', minutes: 30 },
    nodes: [],
  },
  '/api/v1/health/external-providers': {
    project: 'p',
    nodes: [],
    probes: { latencylab: probe, iwtsy: probe },
    can_manage: true,
  },
  '/api/v1/abuse/policy': { monitor: { enabled: false }, recommended: {}, revision: 'v2', can_manage: true },
  '/api/v1/health/settings': { can_manage: true, notification_channels: [], revision: 'v2' },
  '/api/v1/notifications/telegram': {
    project: 'p',
    installed: true,
    scoped: true,
    revision: 'v1',
    routes: { enabled: true },
    sources: {},
    worker: {},
    watch: {},
    attempts: [],
    recipients: [],
    can_manage: true,
    configured: true,
  },
  '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
  '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
  '/api/v1/nodes': { nodes: [node], items: [node] },
  '/api/v1/nodes/wl': node,
  '/api/v1/nodes/wl/agent/services': { services: [], items: [] },
  '/api/v1/setup/status': {
    setup_complete: true,
    admin_created: true,
    has_admin: true,
    sealed: false,
    needs_setup: false,
    initialized: true,
    completed: true,
    setup_required: false,
  },
  '/api/v1/core/status': { status: 'ok', native_engine: true },
  '/api/v1/statuspage/page': {
    project_id: 'p',
    draft: { brand: 'Sandbox', countries: ['nl'], period: 30 },
    slug: 'lab',
    version: 1,
    options: { countries: ['de', 'nl', 'us', 'ee', 'pl'] },
    access: { edit: true, publish: true },
  },
  '/api/v1/geo-assets/direct': {
    project_id: 'p',
    manage: true,
    assign: true,
    profile: { name: 'Demo', domain_strategy: 'IPIfNonMatch' },
    policy: { tag: 'inline' },
    routing: { allowed: true, connections: [] },
    recommended: {},
  },
  '/api/v1/franchises': { project: 'p', items: [], connections: [], nodes: [] },
  '/api/v1/subscription-page/remnawave': { project_id: 'p', connections: [] },
  '/api/v1/nodes/install/relay-status': status,
};
(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({ locale: 'ru-RU', viewport: { width: 1440, height: 960 } });
    const errors = [],
      writes = [];
    page.on('pageerror', (e) => {
      errors.push(e.message);
      console.error(e.message, e.stack?.slice(0, 450));
    });
    page.setDefaultTimeout(3500);
    await page.context().addCookies([{ url: base, name: 'axo_authed', value: '1' }]);
    await page.addInitScript(() => {
      window.changes = [];
      let f = window.fetch;
      Object.defineProperty(window, 'fetch', {
        configurable: true,
        get: () => f,
        set: (x) => {
          window.changes.push(new Error().stack.slice(0, 240));
          f = x;
        },
      });
      sessionStorage.setItem('axo.workspace', 'p');
    });
    await page.route('**/*', async (r) => {
      const u = new URL(r.request().url()),
        k = u.pathname;
      if (u.origin !== base) return r.abort();
      if (!k.startsWith('/api/')) return r.continue();
      if (k.includes('/install/relay-')) {
        assert.equal(r.request().headers()['x-axottle-project'], 'p');
        if (!k.endsWith('status')) {
          const b = r.request().postDataJSON();
          writes.push(b);
          if (k.endsWith('relay-site')) {
            status.site = b.page.site;
            return r.fulfill({ json: { ok: true } });
          }
          if (k.endsWith('relay-switch')) {
            status.backend = b.backend;
            status.can_site = b.backend === 'nginx';
            return r.fulfill({ json: { ok: true } });
          }
          if (k.endsWith('relay-remove'))
            return r.fulfill({ status: 409, json: { error: 'Есть связанные Flow' } });
        }
      } else if (r.request().method() !== 'GET') writes.push(k);
      return r.fulfill({ json: fixtures[k] || {} });
    });
    const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true });
    const modal = page.getByRole('dialog').first();
    async function capture(key) {
      if (process.env.AXOTTLE_CAPTURE)
        await page.screenshot({ path: process.env.AXOTTLE_CAPTURE + '/' + key + '.png' });
    }
    for (const [route, tag] of [
      ['statuspage', 'axottle-statuspage'],
      ['geo-assets', 'axottle-geo-assets'],
      ['subscription-page', 'axottle-subpage'],
      ['franchises', 'axottle-franchises'],
      ['nodes/wl?tab=services', '[data-relay-services]'],
    ]) {
      await page.goto(base + '/new/' + route);
      await page.waitForTimeout(520);
      assert(
        await page.evaluate(
          () =>
            performance
              .getEntriesByType('resource')
              .filter((r) => r.name.endsWith('/axottle-assets/flow-tools.js')).length === 1,
        ),
        route + ' API module',
      );
      await page.locator(tag).waitFor();
      // The base app has its own session guard. No fork asset may replace it.
      assert(
        await page.evaluate(() => window.changes.every((stack) => stack.includes('/chunks/app/layout-'))),
      );
      await capture(route.split('/')[0]);
      if (route === 'statuspage') {
        await page.locator('.countries .country-flag svg').nth(4).waitFor({ state: 'attached' });
        assert.equal(await page.locator('.countries .country-flag svg').count(), 5);
        await btn('Опубликовать').click();
        await btn('Опубликовать страницу', modal).waitFor();
        await btn('Отмена', modal).click();
        await modal.waitFor({ state: 'hidden' });
      }
      await page.setViewportSize({ width: 390, height: 844 });
      await page.waitForTimeout(300);
      await capture('mobile-' + route.split('/')[0]);
      const overflow = await page.locator(tag).evaluate((el) => el.scrollWidth - el.clientWidth);
      assert(overflow <= 1, route + ' overflow ' + overflow);
      await page.setViewportSize({ width: 1440, height: 960 });
      if (route === 'statuspage') {
        await btn('Опубликовать').click();
        await btn('Опубликовать страницу', modal).waitFor();
        await page.evaluate(() => {
          let load;
          window.webpackChunk_N_E.push([[987653], {}, (r) => (load = r)]);
          sessionStorage.setItem('axo.workspace', 'p2');
          load(0x97e4).Iu('p2');
        });
        await page.locator('axottle-statuspage[data-project="p2"]').waitFor();
        await modal.waitFor({ state: 'hidden' });
        assert(!writes.some((k) => String(k).includes('/statuspage/')));
      }
    }
    const box = page.locator('[data-relay-services]');
    await box.getByText('relay.example.org:443', { exact: true }).waitFor();
    await btn('Включить сайт', box).click();
    await btn('Отмена', modal).click();
    await modal.waitFor({ state: 'hidden' });
    assert.deepEqual(
      writes.filter((w) => typeof w === 'object'),
      [],
    );
    await btn('Включить сайт', box).click();
    await btn('Опубликовать сайт', modal).click();
    await btn('Отключить сайт', box).waitFor();
    assert.deepEqual(writes.at(-1), {
      node_id: 'wl',
      expected_updated_at: status.updated_at,
      page: {
        enabled: true,
        expected_updated_at: status.updated_at,
        site: { domain: node.domain, template: 'inkdown', unknown: 'reject' },
      },
    });
    assert.equal(await btn('Переключить службу', box).count(), 0);
    await btn('Отключить сайт', box).click();
    await btn('Отключить сайт', modal).click();
    await btn('Включить сайт', box).waitFor();
    assert.equal(writes.at(-1).page.site, null);
    await box.locator('[aria-label="Служба TCP"]').first().click();
    await page.getByText('systemd-socket-proxyd', { exact: true }).last().click();
    await btn('Переключить службу', box).click();
    await btn('Переключить службу', modal).click();
    await box.getByText(/Служба настроена · systemd/).waitFor();
    assert.equal(writes.at(-1).backend, 'systemd');
    await btn('Отключить ретранслятор', box).click();
    await btn('Отключить ретранслятор', modal).click();
    await box.getByText('Есть связанные Flow').waitFor();
    await btn('Обновить статус', box).click();
    await box.getByText('relay.example.org:443', { exact: true }).waitFor();
    for (const [path, selector] of [
      ['settings?tab=telegram', '.tg-form'],
      ['settings?tab=health', '.hp-form'],
      ['settings?tab=antiabuse', '.aa-form'],
      ['settings?tab=providers', '.pr-form'],
      ['abuse', '.sc-stack'],
      ['nodes', '[role=dialog]'],
    ]) {
      await page.goto(base + '/new/' + path);
      if (path === 'nodes') {
        await btn('Добавить ноду').click();
      }
      await page.locator(selector).first().waitFor();
      if (path.includes('telegram')) {
        await btn('Отключить бота').click();
        await modal.waitFor();
        await btn('Отмена', modal).click();
      }
      if (path.includes('providers')) await btn('IWTSY').click();
      await page.waitForTimeout(230);
      await capture('check-' + path.split('=').at(-1));
      await page.setViewportSize({ width: 390, height: 844 });
      await page.waitForTimeout(270);
      await capture('narrow-' + path.split('=').at(-1));
      const overflow = await page
        .locator(selector)
        .first()
        .evaluate((el) => el.scrollWidth - el.clientWidth);
      assert(overflow <= 1, path + ' overflow ' + overflow);
      await page.setViewportSize({ width: 1440, height: 960 });
    }
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
