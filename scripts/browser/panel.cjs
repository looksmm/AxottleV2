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
  '/api/v1/franchises': {
    project: 'p',
    canBill: true,
    zones: {},
    icons: {},
    nodes: [{ ID: 'dedicated', Name: 'Bots-01', Ready: true, Bots: true }],
    connections: [{ id: 'rw', name: 'Remnawave' }],
    items: [
      {
        ID: 'studio',
        Bound: true,
        HasToken: true,
        Last: new Date().toISOString(),
        Published: 1,
        Revision: 1,
        Running: true,
        Username: 'nord_bot',
        Draft: {
          Name: 'Nordline',
          Domain: 'sub.nordline.example',
          Node: 'dedicated',
          Logo: '',
          Support: 'https://support.example',
          External: 'members',
          Connection: 'rw',
          Plans: [
            {
              Name: 'Стандарт',
              Stars: 0,
              Kopecks: 50000,
              Days: 30,
              Devices: 3,
              GB: 100,
              ExtraGB: 0,
              Squads: ['basic'],
              Extra: [],
            },
          ],
          Business: {
            Partner: '123456789',
            Rate: 3000,
            Hold: 7,
            Floor: 40000,
            Budget: 200000,
            MaxDiscount: 15,
            PromoPercent: 10,
            PromoUses: 20,
            Promo: 'NORD',
            Theme: 'north',
            Accent: '',
          },
          Screens: {},
          Icons: {},
        },
      },
    ],
  },
  '/api/v1/franchises/catalog': {
    project: 'p',
    catalog: {
      External: [{ uuid: 'members', name: 'Nordline' }],
      Internal: [{ uuid: 'basic', name: 'Основной' }],
    },
  },
  '/api/v1/franchises/business': {
    project: 'p',
    summary: {
      ID: 'studio',
      Merchants: [],
      Clients: 34,
      Active: 20,
      NewClients: 8,
      FirstOrders: 5,
      RUB: 835000,
      XTR: 210,
      Balances: [
        {
          Currency: 'RUB',
          Available: 250500,
          Waiting: 0,
          Earned: 250500,
          Reserved: 0,
          Paid: 0,
          Beneficiary: '123456789',
        },
      ],
      Payouts: [],
    },
  },
  '/api/v1/franchises/report': {
    project: 'p',
    report: {
      Days: Array.from({ length: 30 }, (_, i) => ({
        Day: new Date(Date.UTC(2026, 10, 21 + i)).toISOString().slice(0, 10),
        New: i % 4 === 0 ? 1 : 0,
        Stars: i === 22 ? 210 : 0,
        RUB: i % 2 === 0 ? 50000 : i === 29 ? 85000 : 0,
        Orders: 0,
        Trials: 0,
      })),
      Orders: [
        {
          ID: 'sample',
          Chat: 123123,
          Plan: 'Стандарт',
          Amount: 45000,
          Currency: 'RUB',
          Provider: 'Cardlink',
          Status: 'delivered',
          Returned: 10000,
          At: '2026-12-19T13:00:00Z',
        },
      ],
      Clients: 34,
    },
  },
  '/api/v1/subscription-page/remnawave': { project_id: 'p', connections: [] },
  '/api/v1/nodes/install/relay-status': status,
};
(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({ locale: 'ru-RU', viewport: { width: 1440, height: 960 } });
    const errors = [],
      writes = [],
      merchantPosts = [];
    page.on('pageerror', (e) => {
      errors.push(e.message);
      console.error(e.message, e.stack?.slice(0, 450));
    });
    page.on('console', message => {
      if (message.type() === 'error' && /Content Security Policy/i.test(message.text())) {
        errors.push(message.text().slice(0, 240));
      }
    });
    page.setDefaultTimeout(5000);
    await page.context().addCookies([{ url: base, name: 'axo_authed', value: '1' }]);
    await page.addInitScript(() => {
      if (window !== window.top) return;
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
      if (nativeFranchises && k === '/api/v1/franchises/merchant') {
        const { ID, Token, Provider, Enabled, Shop, Project, Revision } = r.request().postDataJSON();
        const ok =
          Token === 'dummy-sandbox-key' &&
          Project === 'p' &&
          ID === 'studio' &&
          Revision === 1 &&
          !Enabled &&
          !Shop &&
          Provider === 'rollypay';
        if (!ok) return r.fulfill({ status: 422, json: { error: 'Некорректная касса' } });
        merchantPosts.push(Provider);
        fixtures['/api/v1/franchises/business'].summary.Merchants = [{ Provider, Shop, Enabled }];
        fixtures['/api/v1/franchises'].items[0].Revision++;
        return r.fulfill({ json: { project: 'p', accepted: true } });
      }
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
        await page.screenshot({
          animations: 'disabled',
          path: process.env.AXOTTLE_CAPTURE + '/' + key + '.png',
        });
    }
    const nativeFranchises = process.env.AXOTTLE_NATIVE_FRANCHISES === '1';
    // Current exports load page-specific modules instead of the legacy global
    // Flow script. Exercise actual React hydration and the page-level CSP.
    if (process.env.AXOTTLE_PANEL_FIXTURE === 'embedded') {
      fixtures['/api/v1/core/presentation'] = {
        name: 'AxottleV2', language: 'ru', timezone: 'UTC', workspace_tools: 'enabled',
      };
      for (const [route, selector] of [
        ['login', '#username'],
        ['setup', '[role=dialog]'],
        ['new/statuspage', 'axottle-statuspage[data-project="p"]'],
        ['new/subscription-page', 'axottle-subpage[data-project="p"]'],
        ['new/franchises', '[data-franchises]'],
        ['new/nodes', '.core-shell'],
      ]) {
        fixtures['/api/v1/setup/status'].setup_complete = route !== 'setup';
        const response = await page.goto(base + '/' + route);
        assert.equal(response.status(), 200, route);
        const policies = await response.headerValues('content-security-policy');
        assert(policies.some(policy => /script-src 'self' 'sha256-/.test(policy) &&
          !policy.split('script-src ')[1].split(';')[0].includes("'unsafe-inline'")), route);
        await page.locator(selector).first().waitFor();
        if (route === 'login') {
          await btn('Switch to English').click();
          await page.getByText('Sign in to AxottleV2').waitFor();
          await btn('Переключить на русский').click();
        } else if (route === 'new/statuspage' || route === 'new/subscription-page') {
          await page.waitForFunction(tag => !!customElements.get(tag), selector.split('[')[0]);
        } else if (route === 'new/nodes') {
          await btn('Добавить ноду').click();
          await modal.waitFor();
        }
        await page.setViewportSize({ width: 390, height: 844 });
        await page.evaluate(() => document.fonts.ready);
        assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), route);
        await page.setViewportSize({ width: 1440, height: 960 });
        assert.deepEqual(errors, [], route + ' script errors');
      }
      assert.deepEqual(writes, []);
      return;
    }
    for (const [route, tag] of nativeFranchises
      ? [['franchises', '[data-franchises]']]
      : [
          ['statuspage', 'axottle-statuspage'],
          ['geo-assets', 'axottle-geo-assets'],
          ['subscription-page', 'axottle-subpage'],
          ['franchises', 'axottle-franchises'],
          ['nodes/wl?tab=services', '[data-relay-services]'],
        ]) {
      await page.goto(base + '/new/' + route);
      await page.waitForTimeout(520);
      if (!nativeFranchises)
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
      if (nativeFranchises) {
        assert(
          await page.evaluate(() =>
            window.changes.every((stack) => stack.includes('/axottle-assets/flow-tools.js?')),
          ),
        );
      }
      // The legacy base app has its own session guard. No fork asset may replace it.
      if (!nativeFranchises)
        assert(
          await page.evaluate(() => window.changes.every((stack) => stack.includes('/chunks/app/layout-'))),
        );
      await capture(route.split('/')[0]);
      if (nativeFranchises) {
        await btn('Новая франшиза').click();
        await page.locator('[name=franchiseName]').fill('Пример');
        assert(
          await page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))),
        );
        page.once('dialog', (d) => d.accept());
        await btn('Все франшизы').click();
        await btn('Nordline').click();
        await page.locator('[name=franchiseName]').waitFor();
        await page.locator('[title*=" клиентов · "]').first().waitFor();
        await capture('franchise-Обзор');
        for (const name of ['Тарифы', 'Выплаты', 'Домен и сайт', 'Telegram', 'Ноды', 'История', 'Кассы']) {
          const nav = btn(name, page.locator(tag));
          await nav.click();
          assert.equal(await nav.getAttribute('aria-pressed'), 'true');
          await page.mouse.move(0, 0);
          if (name === 'Домен и сайт') {
            const preview = page.frameLocator('iframe[title="Предпросмотр страницы подписки"]');
            await preview.locator('#horizon[aria-busy=false]').waitFor();
            assert.equal(await preview.locator('#brand').textContent(), 'Nordline');
          }
          await capture('franchise-' + name);
        }
        const tokens = page.locator('[data-franchises] input[type=password][name=token]');
        await tokens.last().waitFor();
        assert.equal(await tokens.count(), 3);
        await tokens.first().fill('dummy-sandbox-key');
        await btn('Тарифы', page.locator(tag)).click();
        await btn('Кассы', page.locator(tag)).click();
        assert.equal(await tokens.first().inputValue(), '');
        await tokens.nth(1).fill('dummy-sandbox-key');
        await page.getByRole('button', { name: 'Сохранить кассу' }).nth(1).click();
        await page.getByRole('button', { name: 'Проверить сохранённый ключ' }).waitFor();
        assert.equal(await tokens.nth(1).inputValue(), '');
        assert.deepEqual(merchantPosts, ['rollypay']);
        assert(!(await page.content()).includes('dummy-sandbox-key'));
        assert(
          !(await page.evaluate(() =>
            performance.getEntriesByType('resource').some((r) => r.name.endsWith('/franchises.js')),
          )),
        );
      }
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
    if (nativeFranchises) {
      assert.deepEqual(errors, []);
      assert.deepEqual(writes, []);
      return;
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
