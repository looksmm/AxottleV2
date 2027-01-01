'use strict';
const { chromium, firefox, webkit } = require('playwright');
const assert = require('node:assert/strict');
const { protectionScenarios } = require('./protection-scenarios.cjs');
const { onboardingScenarios, setupStatus } = require('./onboarding-scenarios.cjs');
const { workspaceScenarios } = require('./workspace-scenarios.cjs');
const { editorScenarios, routingSnapshot } = require('./editor-scenarios.cjs');
const { franchiseScenarios } = require('./franchise-scenarios.cjs');
const { accountWorkflows } = require('./account-workflows.cjs');
const { accountScenarios } = require('./account-scenarios.cjs');
const { settingsScenarios } = require('./settings-scenarios.cjs');
const { availabilityScenarios } = require('./availability-scenarios.cjs');
const { eventScenarios } = require('./event-scenarios.cjs');
const { securityScenarios } = require('./security-scenarios.cjs');
const { infrastructureScenarios } = require('./infrastructure-scenarios.cjs');
const { settingsWorkflows } = require('./settings-workflows.cjs');
const { managementScenarios } = require('./management-scenarios.cjs');
const { nodeScenarios } = require('./node-scenarios.cjs');
const { subscriptionWizard } = require('./subscription-wizard.cjs');
const { checkActions, checkSheet, verifyActions } = require('./action-layout.cjs');
const { graphScenarios } = require('./graph-scenarios.cjs');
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
  updated_at: '2026-01-01T12:00:00Z',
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
const minute = Math.floor(Date.now() / 60000) * 60;
const groupWindow = (requests, received_bytes, sent_bytes, extra = {}) => ({
  requests, received_bytes, sent_bytes,
  denied: 0, not_found: 0, too_large: 0, errors: 0, limited: 0,
  by_source: 0, by_rate: 0, by_concurrency: 0, by_handler: 0,
  ...extra,
});
const traffic = {
  at: minute, protection_paused: false, partial: false,
  since: minute - 3600,
  peak_rps: 43,
  active: 7,
  signals: ['limited'],
  last_minute: {
    requests: 768,
    limited: 126,
    denied: 18,
    not_found: 27,
    errors: 2,
    too_large: 1,
    received_bytes: 3500800,
    sent_bytes: 15831040,
  },
  trend: [190, 235, 260, 184, 158, 230, 212, 350, 380, 495, 560, 1036, 1280, 920, 768].map((requests, i) => ({
    requests,
    at: minute - (14 - i) * 60,
    limited: [103, 200, 150, 126][i - 11] || 0,
    received_bytes: i === 14 ? 3500800 : requests * (i === 10 ? 12000 : 3100),
  })),
  groups: [
    ['login', 1, 10, 8, 198, 62, 1, groupWindow(96, 92000, 215000, {
      limited: 32, by_source: 28, by_rate: 4, denied: 14, too_large: 1,
    })],
    ['api', 60, 180, 192, 2180, 390, 3, groupWindow(258, 2800000, 9000000, {
      limited: 71, by_source: 26, by_rate: 20, by_concurrency: 20, by_handler: 5, denied: 4, errors: 2,
    })],
    ['web', 100, 300, 256, 3310, 127, 2, groupWindow(304, 500000, 6200000, {
      limited: 23, by_source: 18, by_handler: 5, not_found: 27,
    })],
    ['health', 20, 90, 96, 330, 0, 0, groupWindow(21, 2000, 50000)],
    ['monitor', 2, 6, 8, 45, 0, 1, groupWindow(5, 800, 66000)],
    ['services', 0, 0, 0, 1203, 0, 0, groupWindow(84, 106000, 300040)],
  ].map(([name, per_second, burst, max_active, requests, limited, active, last_minute]) => ({
    name,
    per_second,
    burst,
    max_active,
    active,
    last_minute,
    requests,
    limited,
  })),
  sources: [
    { id: '361ff2b1d430', requests: 1368, limited: 518, denied: 11, not_found: 24 },
    { id: 'cf830a5f498a', requests: 963, limited: 12, denied: 4, not_found: 0 },
  ],
};
const fixtures = {
  '/api/v1/panel/security': {
    at: minute, storage_ok: true, notification: 'ready', ssh_guard: 'active',
    ssh: { at: minute, partial: false, failed: 31, accepted: 2, sources: 7, peak: 12, fail2ban: true, crowdsec: false },
    metrics: { cpu_percent: 28, ram_percent: 48, disk_percent: 35, rx_bytes_sec: 1530000, tx_bytes_sec: 921600 },
    settings: { revision: 1, login_rps: 1, api_rps: 60, web_rps: 100, ssh_threshold: 10,
      login_threshold: 10, denied_threshold: 20, limited_threshold: 1, telegram: true, protection_paused: false },
    events: [{ kind: 'ssh', start: minute - 120, last: minute, active: true, peak: 31, delivered: false }],
    history: [{at: minute, requests: 2300, limited: 10, denied: 25, errors: 3}],
  },
  '/api/v1/panel/traffic': traffic,
  '/api/v1/security/overview': {
    project: 'p',
    can_view: true,
    now: new Date().toISOString(),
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
  '/api/v1/engine/capabilities': { node_wizard: true },
  '/api/v1/settings/general': { settings: {} },
  '/api/v1/panel/version': {
    current: { current_version: 'dev', stamped: false, blocked_reason: 'Тестовая сборка' },
    build: { dist: 'linux-amd64', commit: 'a'.repeat(40) },
  },
  '/api/v1/panel/upgrade/status': { status: 'unavailable', can_trigger: false },
  '/api/v1/nodes': { nodes: [node], items: [node] },
  '/api/v1/nodes/wl': node,
  '/api/v1/nodes/wl/events': { events: [] },
  '/api/v1/nodes/wl/agent/tasks': { tasks: [] },
  '/api/v1/nodes/wl/domains': { domains: [{ id: 'd', domain: node.domain, cert_not_after: '2027-01-03T11:23:34Z' }] },
  '/api/v1/nodes/wl/network': { node_id: 'wl', primary_ip: node.ip, addresses: [{ ip: node.ip, iface: 'eth0', present: true, prefix_len: 24 }] },
  '/api/v1/nodes/wl/selfsteal': { validation: { domain: node.domain, dns_resolves: true, ssl_valid: true, can_enable: false }, deployment: null },
  '/api/v1/decoy/templates': { templates: [] },
  '/api/v1/engine/backups': { profiles: [], runs: [] },
  '/api/v1/connection-units/verification': { flows: [], can_check: true },
  '/api/v1/health/connection-units/analytics': { items: [], generated_at: new Date().toISOString() },
  '/api/v1/connection-units/haproxy-park/resources': { resources: [] },
  '/api/v1/connection-units/proxy-park/items': { items: [] },
  '/api/v1/connection-units/proxy-park/groups': { groups: [] },
  '/api/v1/connection-units/resource-park/usage': { links: [] },
  '/api/v1/nodes/wl/agent/services': { services: [], items: [] },
  '/api/v1/workspace/telegram/status': { enabled: true },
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
  '/api/v1/geo-assets/direct': routingSnapshot(),
  '/api/v1/franchises': {
    project: 'p',
    canBill: true,
    defaults: require('../../internal/franchise/defaults.json'),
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
              Kopecks: 100000,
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
            Rate: 5000,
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
          Earned: 290500,
          Reserved: 40000,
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
  const engine = process.env.AXOTTLE_TEST_BROWSER || 'chromium';
  const launchers = { chromium, firefox, webkit };
  assert(Object.hasOwn(launchers, engine), 'Unknown browser ' + engine);
  const browser = await launchers[engine].launch();
  try {
    const page = await browser.newPage({ locale: 'ru-RU', viewport: { width: 1440, height: 960 } });
    const errors = [],
      writes = [],
      merchantPosts = [];
    const nodes = nodeScenarios(page, fixtures, node);
    const protectionChecks = protectionScenarios(page, fixtures, traffic);
    const accountChecks = accountScenarios(page, fixtures, op);
    const monitoringSettings = settingsScenarios(page, fixtures);
    const availability = availabilityScenarios(page, fixtures);
    const eventChecks = eventScenarios(page, fixtures);
    const securityChecks = securityScenarios(page, fixtures);
    page.on('pageerror', (e) => {
      errors.push(e.message);
      console.error(e.message, e.stack?.slice(0, 450));
    });
    page.on('console', (message) => {
      if (message.type() === 'error' && /Content Security Policy/i.test(message.text())) {
        errors.push(message.text().slice(0, 240));
      }
    });
    page.setDefaultTimeout(engine === 'chromium' ? 5000 : 10000);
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
    let unavailable = '';
    let revocations = 0;
    await page.route('**/*', async (r) => {
      const u = new URL(r.request().url()),
        k = u.pathname;
      if (u.origin !== base) return r.abort();
      if (!k.startsWith('/api/')) return r.continue();
      if (k === '/api/v1/auth/sessions/others' && r.request().method() === 'DELETE') {
        const list = fixtures['/api/v1/auth/sessions'];
        assert.equal(list.items.length, 2);
        list.items = list.items.filter(s => s.current);
        list.total = 1;
        revocations++;
        return r.fulfill({ json: { revoked: 1 } });
      }
      if (k === unavailable)
        return r.fulfill({ status: 503, json: { error: 'Сервис временно недоступен' } });
      if (k === '/api/v1/panel/security' && r.request().method() === 'GET') {
        // Keep live fixtures fresh even on slow browser runners. Explicit
        // historical timestamps model a stopped collector.
        const v = fixtures[k];
        if (v.at === minute) {
          const at = Math.floor(Date.now() / 1000);
          const ssh = v.ssh?.at === minute ? { ...v.ssh, at } : v.ssh;
          return r.fulfill({ json: { ...v, at, ssh } });
        }
      }
      if (k === '/api/v1/panel/security' && r.request().method() === 'PATCH') {
        const { revision, enabled, fail2ban_enabled } = r.request().postDataJSON();
        const v = fixtures[k];
        assert.equal(revision, v.settings.revision);
        if (typeof fail2ban_enabled === 'boolean') {
          assert.equal(enabled, undefined);
          v.settings = { ...v.settings, revision: revision + 1, fail2ban_enabled };
          v.ssh_guard = fail2ban_enabled ? 'optin_on' : 'optin_off';
          return r.fulfill({ json: v });
        }
        assert.equal(typeof enabled, 'boolean');
        v.settings = { ...v.settings, revision: revision + 1, protection_paused: !enabled };
        v.ssh_guard = enabled ? 'active' : 'paused';
        return r.fulfill({ json: v });
      }
      if (k === '/api/v1/panel/security' && r.request().method() === 'PUT') {
        const next = r.request().postDataJSON();
        assert.equal(next.ssh_threshold, 12);
        assert.equal(next.revision, 1);
        fixtures[k].settings = { ...next, revision: 2 };
        return r.fulfill({ json: fixtures[k] });
      }
      if (k === '/api/v1/franchises/status') {
        assert.equal(r.request().headers()['x-axottle-project'], 'p');
        assert.equal(r.request().method(), 'GET');
        const { project, canBill, nodes, items } = fixtures['/api/v1/franchises'];
        const status = items.map(({ ID, Revision, Running, Published, Last, Fault='', Deleting=false }) =>
          ({ ID, Revision, Running, Published, Last, Fault, Deleting }));
        return r.fulfill({ json: { project, canBill, nodes, items:status, now:new Date().toISOString() } });
      }
      if (k === '/api/v1/franchises/overview') {
        assert.equal(r.request().headers()['x-axottle-project'], 'p');
        assert.equal(r.request().method(), 'GET');
        const { Merchants, Payouts, ...metrics } = fixtures['/api/v1/franchises/business'].summary;
        const summaries = fixtures['/api/v1/franchises'].items.map(({ ID }) => ({
          ...metrics, ID, Pending: ID === 'studio' ? Payouts.filter(p => p.State === 'reserved').length : 0,
        }));
        return r.fulfill({ json: { project: 'p', canBill: true, summaries } });
      }
      if (k === '/api/v1/franchises/payouts') {
        assert.equal(r.request().headers()['x-axottle-project'], 'p');
        const payouts = fixtures[k];
        const Items = fixtures['/api/v1/franchises'].items.length && payouts.State === u.searchParams.get('state') ? [payouts] : [];
        return r.fulfill({ json: { project: 'p', payouts: { Items, Pending: fixtures['/api/v1/franchises'].items.length && payouts.State === 'reserved' ? 1 : 0, Total: Items.length } } });
      }
      if (k === '/api/v1/franchises/settle') {
        assert.deepEqual(r.request().postDataJSON(), { ID: 'studio', Payment: 'p1', Revision: 1, Project: 'p' });
        const item = fixtures['/api/v1/franchises/payouts'];
        assert.equal(item.State, 'reserved');
        item.State = 'paid';
        const summary = fixtures['/api/v1/franchises/business'].summary;
        summary.Payouts[0].State = 'paid';
        summary.Balances[0].Reserved -= item.Amount;
        summary.Balances[0].Paid += item.Amount;
        return r.fulfill({ json: { project: 'p', accepted: true } });
      }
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
      if (k === '/api/v1/panel/traffic') return r.fulfill({ json: protectionChecks.traffic() });
      if (k === '/api/v1/abuse/incidents/case-1/close') return eventChecks.close(r);
      if (k === '/api/v1/security/recovery') return protectionChecks.save(r);
      if (k === '/api/v1/security/readiness' && r.request().method() === 'POST') return protectionChecks.inspect(r);
      if (k === '/api/v1/security/schedule') return securityChecks.save(r);
      if (k === '/api/v1/nodes/wl/agent-mode') return nodes.changeMode(r);
      if (k === '/api/v1/nodes/install/standby') {
        assert.deepEqual(r.request().postDataJSON(), {});
        return r.fulfill({ json: { nodes: [], resumable: [] } });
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
    if (nativeFranchises || process.env.AXOTTLE_PANEL_FIXTURE === 'embedded') {
      fixtures['/api/v1/franchises/business'].summary.Payouts = [
        {
          ID: 'p1',
          Beneficiary: '123456789',
          Contact: '@example_user',
          State: 'reserved',
          Amount: 40000,
          Currency: 'RUB',
          Created: new Date().toISOString(),
          Reference: 'tg-test',
        },
      ];
      fixtures['/api/v1/franchises/payouts'] = {
        ...fixtures['/api/v1/franchises/business'].summary.Payouts[0],
        Name: 'Nordline', Bot: 'nord_bot', Service: 'studio', Revision: 1,
      };
    }
    // Current exports load page-specific modules instead of the legacy global
    // Flow script. Exercise actual React hydration and the page-level CSP.
    if (process.env.AXOTTLE_PANEL_FIXTURE === 'embedded') {
      fixtures['/api/v1/core/presentation'] = {
        name: 'AxottleV2',
        language: 'ru',
        timezone: 'UTC',
        workspace_tools: 'enabled',
      };
      const country = async () => {
        await btn('Страна', modal).click();
        const search = page.getByPlaceholder('Название или код');
        await search.fill('Нидерланды');
        await page.getByRole('option', { name: 'Нидерланды · NL' }).click();
        assert.equal(await modal.locator('input[name=country]').inputValue(), 'NL');
        await btn('Страна', modal).click();
        await search.fill('Нигер');
        await page.getByRole('option', { name: 'Нигер · NE', exact: true }).waitFor();
        await search.fill('');
        await page.getByRole('option', { name: 'Автоматически по IP' }).click();
        assert.equal(await modal.locator('input[name=country]').inputValue(), '');
      };
      // Check hit areas, not just text. Treat a shared edge as zero
      // separation, even when controls do not overlap.
      async function controlGap(controls, minimum, name) {
        const gaps = await controls.evaluateAll(async (els) => {
          // A sheet may still be scaling into view. Wait for its finite
          // transitions before comparing rendered distances with CSS pixels.
          const containers = new Set();
          for (const el of els) {
            for (let n = el; n && !containers.has(n); n = n.parentElement) containers.add(n);
          }
          const animations = [...containers].flatMap(n => n.getAnimations()).filter(a =>
            a.playState === 'running' && Number.isFinite(a.effect?.getComputedTiming().endTime),
          );
          await Promise.allSettled(animations.map(a => a.finished));
          const boxes = els.filter(el => el.offsetWidth && el.offsetHeight).map(el => el.getBoundingClientRect());
          return boxes.slice(1).map((b, i) => {
            const a = boxes[i];
            return Math.max(b.top - a.bottom, a.top - b.bottom, b.left - a.right, a.left - b.right);
          });
        });
        assert(gaps.length && gaps.every(gap => gap >= minimum - 0.1), name + ' · ' + gaps);
      }
      async function navigate(url) {
        // WebKit reports canceled Next.js prefetches as page errors when
        // the test replaces the document before the read has settled.
        if (engine === 'webkit') {
          // The editor replaces an opaque sandbox when it saves. WebKit
          // can withhold networkidle after the old frame has detached even
          // when the new document finished. Wait for its actual render.
          const sample = page.locator('[data-primary-preview] iframe[src="/axottle-assets/subscription-preview.html"]');
          if (await sample.count()) {
            await sample.contentFrame().locator('#horizon[aria-busy=false]').waitFor({ state: 'attached' });
          } else {
            await page.waitForLoadState('networkidle');
          }
        }
        return url ? page.goto(url) : page.reload();
      }
      if (process.env.AXOTTLE_TEST_TRANSPORT_ONLY === '1') {
        await require('./transport-scenarios.cjs').transportScenarios(page, fixtures, navigate, base, capture);
        verifyActions(page);
        assert.deepEqual(errors, []);
        return;
      }
      for (const [route, selector] of [
        ['login', '#username'],
        ['setup', '[data-setup=token]'],
        ['new/statuspage', 'axottle-statuspage[data-project="p"]'],
        ['new/subscription-page', 'axottle-subpage[data-project="p"]'],
        ['new/franchises', '[data-franchises]'],
        ['new/security', '[role=tablist]'],
        ['new/settings', '#panel-name'],
        ['new/nodes', '.core-shell'],
        ['new/nodes/wl', '[aria-label="Все разделы"]'],
      ]) {
        fixtures['/api/v1/setup/status'] = setupStatus(route !== 'setup');
        const response = await navigate(base + '/' + route);
        assert.equal(response.status(), 200, route);
        const policies = await response.headerValues('content-security-policy');
        assert(
          policies.some(
            (policy) =>
              /script-src 'self' 'sha256-/.test(policy) &&
              !policy.split('script-src ')[1].split(';')[0].includes("'unsafe-inline'"),
          ),
          route,
        );
        await page.locator(selector).first().waitFor();
        if (route === 'login') {
          await btn('Switch to English').click();
          await page.getByText('Sign in to AxottleV2').waitFor();
          await btn('Переключить на русский').click();
        } else if (route === 'new/statuspage' || route === 'new/subscription-page') {
          await page.waitForFunction((tag) => !!customElements.get(tag), selector.split('[')[0]);
        } else if (route === 'new/franchises') {
          await franchiseScenarios(page, fixtures, navigate, base, capture, controlGap, path => { unavailable = path; });
        } else if (route === 'new/security') {
          const server = page.getByRole('tab', { name: 'Сервер и SSH' });
          await server.click();
          await page.waitForURL(/tab=server/);
          await navigate();
          const defense = page.locator('[data-defense]');
          await defense.getByText('Fail2Ban · работает').waitFor();
          const chart = defense.getByRole('group', { name: 'Динамика запросов' });
          assert.equal(await chart.getByRole('button').count(), 24);
          await defense.getByText(/Частые отказы SSH/).waitFor();
          await capture('server');
          await btn('30 дней', defense).click();
          await defense.getByText(/1 \/ 720/).waitFor();
          assert.equal(await chart.getByRole('button').count(), 30);
          await page.setViewportSize({ width: 320, height: 780 });
          await page.evaluate(() => document.fonts.ready);
          await capture('server-mobile');
          await defense.getByText('Лимиты и оповещения').click();
          assert(await defense.evaluate((n) => n.scrollWidth <= n.clientWidth + 1), 'server at 320px');
          const threshold = defense.getByRole('spinbutton', { name: 'Отказы SSH за 5 минут' });
          await threshold.fill('12');
          // Server data and the project overview use independent permissions
          // and endpoints. A broken overview must not reset a server form.
          for (const status of [503, 200]) {
            unavailable = status === 503 ? '/api/v1/security/overview' : '';
            const read = page.waitForResponse(r =>
              new URL(r.url()).pathname === '/api/v1/security/overview' && r.status() === status,
            );
            await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
            await (await read).finished();
            await page.evaluate(() => new Promise(resolve =>
              requestAnimationFrame(() => requestAnimationFrame(resolve)),
            ));
            assert.equal(await threshold.inputValue(), '12', 'SSH draft after overview ' + status);
            assert(await threshold.isVisible(), 'SSH editor collapsed on project refresh');
            assert.equal(await chart.getByRole('button').count(), 30, 'period reset on project refresh');
          }
          await btn('Сохранить', defense).click();
          await defense.getByText('Настройки сохранены').waitFor();
          await page.setViewportSize({ width: 1440, height: 960 });
          await navigate();
          await defense.getByText('Лимиты и оповещения').click();
          assert.equal(await threshold.inputValue(), '12');
          const frozen = fixtures['/api/v1/panel/security'];
          frozen.at = frozen.ssh.at = minute - 600;
          frozen.ssh.failed = 0;
          await btn('Обновить сервер', defense).click();
          await defense.getByText('Замер Core устарел').waitFor();
          await defense.getByText('Нет свежих данных').waitFor();
          assert.equal(await defense.getByText('Отказы ниже порога').count(), 0);
          frozen.at = minute;
          frozen.ssh = null;
          await btn('Обновить сервер', defense).click();
          await defense.getByText('Замер Core устарел').waitFor({ state: 'hidden' });
          await defense.getByText('Нет свежих данных').waitFor();
          const tab = page.getByRole('tab', { name: 'Трафик панели' });
          await tab.click();
          await page.getByText('Стоит проверить активность').waitFor();
          await page.waitForURL(/tab=traffic/);
          await navigate();
          await page.locator('[data-panel-traffic]').waitFor();
          const report = page.locator('[data-panel-traffic]');
          await report.getByText('361ff2b1d430').waitFor();
          assert.equal(await report.getByRole('img').count(), 15);
          await capture('traffic-alert');
          await page.setViewportSize({ width: 320, height: 780 });
          await page.evaluate(() => document.fonts.ready);
          assert(await report.evaluate((n) => n.scrollWidth <= n.clientWidth + 1), 'traffic view at 320px');
          await capture('traffic-narrow');
          await page.setViewportSize({ width: 1440, height: 960 });
          fixtures['/api/v1/panel/traffic'] = {
            ...traffic,
            signals: [],
            last_minute: { ...traffic.last_minute, limited: 0 },
            groups: traffic.groups.map((group) => ({
              ...group,
              last_minute: { ...group.last_minute, limited: 0, by_source: 0, by_rate: 0, by_concurrency: 0, by_handler: 0 },
            })),
          };
          await btn('Обновить трафик').click();
          await report.locator('[data-traffic-state=quiet]').waitFor();
          const me = fixtures['/api/v1/auth/me'];
          fixtures['/api/v1/auth/me'] = { ...me, is_bootstrap_superuser: false };
          await navigate();
          await page.getByRole('tab', { name: 'Ноды', exact: true }).waitFor();
          assert.equal(await tab.count(), 0);
          assert.equal(await server.count(), 0);
          assert.equal(await defense.count(), 0);
          assert.equal(await report.count(), 0);
          fixtures['/api/v1/auth/me'] = me;
          await navigate();
          await report.waitFor();
        } else if (route === 'new/settings') {
          const protection = page.getByRole('switch', { name: 'Автоматическая защита' });
          const card = page.locator('[data-protection]');
          const security = fixtures['/api/v1/panel/security'];
          security.ssh = { at: minute, partial: false, failed: 0, accepted: 0, sources: 0, peak: 0, fail2ban: true, crowdsec: false };
          await navigate();
          await card.getByText('Правило включено').waitFor();
          assert.equal(await protection.getAttribute('aria-checked'), 'true');
          await capture('protection');
          await protection.click();
          await btn('Отмена',card).click();
          assert.equal(security.settings.revision, 2);
          await page.setViewportSize({ width: 320, height: 780 });
          await protection.click();
          await btn('Приостановить',card).waitFor();
          assert(await card.evaluate((n) => n.scrollWidth <= n.clientWidth + 1), 'pause view at 320px');
          await capture('protection-mobile');
          await btn('Приостановить',card).click();
          await card.getByText('Правило на паузе').waitFor();
          await navigate();
          await protection.waitFor();
          assert.equal(await protection.getAttribute('aria-checked'), 'false');
          await protection.click();
          await card.getByText('Правило включено').waitFor();
          assert.equal(security.settings.ssh_threshold, 12);
          security.ssh_guard = 'optin_off';
          await navigate();
          const sshToggle = card.getByRole('switch', { name: 'Fail2Ban · SSH' });
          await sshToggle.waitFor();
          assert.equal(await sshToggle.getAttribute('aria-checked'), 'false');
          await sshToggle.click();
          await btn('Включить Fail2Ban',card).waitFor();
          await checkActions(page, 'settings-ssh-confirm', '[data-protection]');
          assert(await card.evaluate((n) => n.scrollWidth <= n.clientWidth + 1), 'SSH switch at 320px');
          await btn('Отмена',card).click();
          assert.equal(await sshToggle.getAttribute('aria-checked'), 'false');
          await sshToggle.click();
          await btn('Включить Fail2Ban',card).click();
          await card.getByText('Правило включено').waitFor();
          await sshToggle.click();
          await btn('Выключить Fail2Ban',card).click();
          await card.locator('[aria-label="Fail2Ban · SSH"][aria-checked="false"]').waitFor();
          assert.equal(await protection.getAttribute('aria-checked'), 'true');
          await capture('fail2ban-mobile');
          await page.setViewportSize({ width: 1440, height: 960 });
          const owner = fixtures['/api/v1/auth/me'];
          fixtures['/api/v1/auth/me'] = { ...owner, is_bootstrap_superuser: false };
          await navigate();
          await page.locator('#panel-name').waitFor();
          assert.equal(await card.count(), 0);
          fixtures['/api/v1/auth/me'] = owner;
          await navigate();
          await protection.waitFor();
          await page.getByRole('tab', { name: 'Обновления' }).click();
          await page.getByText('Тестовая сборка').waitFor();
          await navigate();
          await page.getByText('Тестовая сборка').waitFor();
          assert.equal(await btn('Установить').count(), 0);
          await capture('updates-dev');
          for (const width of [320,390]) {
            await page.setViewportSize({ width, height: 820 });
            assert(await page.locator('[data-updates]').evaluate((n) => n.scrollWidth <= n.clientWidth + 1), 'update card width');
            await capture('updates-dev-' + width);
          }
          await page.setViewportSize({ width: 1440, height: 960 });
          unavailable = '/api/v1/panel/version';
          await navigate();
          await btn('Повторить').first().waitFor();
          assert.equal(await btn('Установить').count(), 0);
          unavailable = '';
          await btn('Повторить').first().click();
          await page.getByText('Тестовая сборка').waitFor();
          fixtures['/api/v1/panel/version'] = {
            current: {
              current_version: '1.0.0',
              latest_version: '1.1.0',
              stamped: true,
              update_available: true,
              can_apply: true,
            },
          };
          fixtures['/api/v1/panel/upgrade/status'] = { can_trigger: true, status: '', target_version: '1.1.0' };
          await navigate();
          await page.getByText('Доступно обновление').waitFor();
          await capture('updates-ready');
          await btn('Установить').click();
          await page.locator('[data-upgrade-confirm="1.1.0"]').getByRole('button', { name: 'Отмена' }).click();
          assert(!writes.length, 'dismissed confirmation sent an upgrade request');
        } else if (route === 'new/nodes') {
          await btn('Установить по SSH').click();
          await modal.waitFor();
          await country();
          const choices = modal.locator('button[aria-pressed]');
          const layout = () =>
            choices.evaluateAll((items) =>
              items.map((b) => [b.offsetLeft, b.offsetTop, b.offsetWidth, b.offsetHeight]),
            );
          await page.evaluate(() => document.fonts.ready);
          const initial = await layout();
          assert(
            initial.length >= 4 && initial.every((x) => x[2] === initial[0][2]),
            JSON.stringify(initial),
          );
          await choices.filter({ hasText: 'Только боты' }).first().click();
          assert.deepEqual(await layout(), initial);
          await checkSheet(page, 'install', '[data-axo-wizard]');
          await capture('install');
          await page.setViewportSize({ width: 390, height: 844 });
          await choices.nth(1).evaluate((b) => b.scrollIntoView({ block: 'center' }));
          await capture('mobile-install');
          assert(
            await choices.evaluateAll((nodes) => nodes.every((b) => b.scrollWidth <= b.clientWidth + 1)),
          );

          await page.keyboard.press('Escape');
          await modal.waitFor({state: 'hidden'});
          await page.setViewportSize({ width: 1440, height: 960 });
          await btn('Switch to English').click();
          await btn('Install via SSH').click();
          await choices.first().waitFor();
          await checkSheet(page, 'install-en', '[data-axo-wizard]');
          await page.keyboard.press('Escape');
          await modal.waitFor({state: 'hidden'});
          await btn('Переключить на русский').click();
          await btn('Добавить ноду').click();
          await modal.waitFor();
          await country();
          await checkSheet(page, 'node-create', '[data-node-create]');
          await subscriptionWizard(page, fixtures, capture);
        } else if (route === 'new/nodes/wl') {
          await controlGap(page.locator('main button[aria-label^="Скопировать "]'), 8, 'Copy address and domain');
          await btn('Все разделы').click();
          await modal.waitFor();
          const left = await modal
            .locator('button > svg:first-child + span')
            .evaluateAll((nodes) => nodes.map((n) => Math.round(n.getBoundingClientRect().left)));
          assert(left.length >= 5 && new Set(left).size === 1, 'Misaligned menu ' + left);
          await checkSheet(page, 'node-sections', '[data-node-menu]');
        }
        await capture(route.split('/').at(-1));
        await page.setViewportSize({ width: 390, height: 844 });
        await page.evaluate(() => document.fonts.ready);
        if (route === 'new/nodes/wl')
          await controlGap(modal.locator('button:has(> svg:first-child + span)'), 6, 'Mobile node sections');
        await capture('mobile-' + route.split('/').at(-1));
        assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), route);
        await page.setViewportSize({ width: 320, height: 780 });
        assert(
          await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1),
          '320px ' + route,
        );
        await page.setViewportSize({ width: 1440, height: 960 });
        assert.deepEqual(errors, [], route + ' script errors');
      }
      // Exercise the real Next exports. All responses are local, including
      // optional features which the server can hide for individual projects.
      Object.assign(fixtures, {
        '/api/v1/audit-log': { entries: [] },
        '/api/v1/workspace/checklist': {
          steps: [
            { id: 'nodes', done: true },
            { id: 'flows', done: false },
          ],
        },
        '/api/v1/workspace/keys': { keys: [] },
        '/api/v1/workspace/archives': { archives: [], can_create: true, can_restore: true },
        '/api/v1/workspace/fleet': { nodes: [], history: [], ready: true },
        '/api/v1/remnawave/connections': { connections: [], can_manage: true },
        '/api/v1/agent/update-rollouts': { items: [], candidates: {} },
        '/api/v1/connection-units': { items: [] },
        '/api/v1/node-groups': { items: [] },
        '/api/v1/connection-units/studio': {
          id: 'studio',
          project_id: 'p',
          name: 'North',
          draft_version_id: 'v1',
        },
        '/api/v1/connection-units/studio/graph': { version_id: 'v1', nodes: [], edges: [] },
        '/api/v1/node-groups/central': {
          id: 'central',
          project_id: 'p',
          name: 'Central',
          graph: { nodes: [], edges: [] },
        },
        '/api/v1/projects/p/flow-archives': { flows: [] },
        '/api/v1/projects/p/bridge-hosts': { hosts: [] },
      });
      fixtures['/api/v1/core/presentation'].flow_archives = 'enabled';
      nodes.prepare();
      availability.prepare();
      Object.assign(fixtures, {
        '/api/v1/security/readiness': protectionChecks.readiness,
        '/api/v1/abuse/incidents': { items: [] },
        '/api/v1/abuse/signals': { items: [] },
        '/api/v1/abuse/summary': { open_incidents: 0, signals_24h: 0 },
        '/api/v1/abuse/runtime': { nodes: [] },
        '/api/v1/abuse/service-identities': { items: [] },
        '/api/v1/abuse/qos-overrides': { items: [] },
      });
      accountChecks.prepare();
      const checkWidths = async (label, selector = '[data-section-art]') => {
        await page.locator(selector).first().waitFor();
        await page.evaluate(() => document.fonts.ready);
        for (const width of [1440, 390, 320]) {
          await page.setViewportSize({ width, height: width === 1440 ? 960 : 830 });
          await page.evaluate(
            () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
          );
          const defects = await page.evaluate(() => {
            const issues = [];
            if (document.documentElement.scrollWidth > innerWidth + 1) issues.push('page overflow');
            for (const el of document.querySelectorAll(
              '[data-section-art], [data-section-art] button, main nav button, main nav a, ' +
                '#node-details, #node-details button, .sc-nodes, .sc-node, .sc-result, .sc-finding, .sc-nodes button',
            )) {
              if (el.clientWidth && el.scrollWidth > el.clientWidth + 2)
                issues.push(
                  el.textContent.slice(0, 40) + ' overflows by ' + (el.scrollWidth - el.clientWidth),
                );
            }
            const containers = document.querySelectorAll(
              '[data-section-art], main nav, #node-details, .sc-nodes',
            );
            for (const group of containers) {
              const targets = [...group.querySelectorAll('button,a')].filter(
                (el) => el.offsetWidth && el.offsetHeight,
              );
              for (let i = 0; i < targets.length; i++) {
                const a = targets[i].getBoundingClientRect();
                for (const target of targets.slice(i + 1)) {
                  const b = target.getBoundingClientRect();
                  if (
                    Math.min(a.right, b.right) - Math.max(a.left, b.left) > 1 &&
                    Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 1
                  )
                    issues.push(targets[i].innerText + ' intersects ' + target.innerText);
                }
              }
            }
            return issues;
          });
          if (label === 'sessions') await page.locator(selector).scrollIntoViewIfNeeded();
          await nodes.checkLayout(label, selector, width);
          await securityChecks.checkLayout(label, width);
          await eventChecks.layout(label, selector, width);
          await protectionChecks.layout(label, selector, width);
          await monitoringSettings.layout(label, selector, width);
          await availability.layout(label, selector, width);
          // The canvas and its floating controls have a separate graph scenario.
          if (selector !== '.core-editor-tools') await checkActions(page, label);
          await capture('design-' + label + '-' + width);
          assert.deepEqual(defects, [], label + ' at ' + width);
          assert.deepEqual(errors, [], label + ' script errors');
        }
        await page.setViewportSize({ width: 1440, height: 960 });
      };
      for (const route of [
        '',
        'projects',
        'profile',
        'accounts',
        'audit-log',
        'geo-assets',
        'connections',
        'mcp',
        'backups',
        'health',
        'agent-updates',
        'connection-units',
        'node-groups',
        'connection-units/verification',
        'haproxy',
        'flows',
        'connection-units/studio',
        'node-groups/central',
        'enrollment',
        'nodes',
        'nodes/wl',
        'franchises',
        'security',
        'settings',
        'statuspage',
        'subscription-page',
      ]) {
        const label = route.replaceAll('/', '-') || 'overview';
        const response = await navigate(base + '/new' + (route ? '/' + route : ''));
        assert.equal(response.status(), 200, route);
        await page.waitForLoadState('domcontentloaded');
        const selector =
          route === 'subscription-page' || route === 'statuspage' ? '[data-editor-page] h1' :
          route.endsWith('/studio') || route.endsWith('/central')
            ? '.core-editor-tools'
            : '[data-section-art]';
        await page
          .locator(selector)
          .first()
          .waitFor()
          .catch(async (err) => {
            throw Error(label + ': ' + (await page.locator('body').innerText()).slice(-320) + ' ' + err);
          });
        await checkWidths(label, selector);
        if (route === 'health') await availability.list(checkWidths);
        if (route === 'profile') {
          const sessions = page.locator('[data-account-sessions]');
          await sessions.getByText('Другой сеанс', { exact: true }).waitFor();
          await sessions.scrollIntoViewIfNeeded();
          await checkWidths('sessions', '[data-account-sessions]');
          const closeOthers = btn('Завершить другие сеансы', sessions);
          await closeOthers.click();
          const revoke = page.locator('[data-session-revoke]');
          await revoke.locator('[data-action=cancel]').click();
          await revoke.waitFor({ state: 'detached' });
          assert.equal(revocations, 0);
          await closeOthers.click();
          await revoke.locator('[data-action=confirm]').click();
          await closeOthers.waitFor({ state: 'detached' });
          await sessions.getByText('Этот сеанс', { exact: true }).waitFor();
          assert.equal(revocations, 1);
          assert.equal(await sessions.getByText('Другой сеанс', { exact: true }).count(), 0);
        }
        if (route === 'settings') {
          monitoringSettings.prepare();
          for (const name of ['Health', 'Anti Abuse', 'Probe-провайдеры', 'Telegram', 'Вход']) {
            await page.getByRole('tab', { name, exact: true }).click();
            await checkWidths('settings-' + name);
            if (name === 'Health') await availability.policy(checkWidths);
            await monitoringSettings.test(name, checkWidths);
          }
          await page.getByRole('tab', { name: 'Обновления' }).click();
          const saved = fixtures['/api/v1/panel/version'];
          fixtures['/api/v1/panel/version'] = {};
          // Keep the response open until hydration and the loading state are visible.
          let release;
          const delayed = new Promise((resolve) => {
            release = resolve;
          });
          await page.route(
            '**/api/v1/panel/version*',
            async (r) => {
              await delayed;
              await r.fallback();
            },
            { times: 1 },
          );
          try {
            await navigate();
            await page.getByText('Загружаем данные…', { exact: true }).first().waitFor();
            assert.equal(await btn('Установить').count(), 0);
          } finally {
            release();
          }
          await page.getByText('Панель не вернула сведения о версии.').waitFor();
          fixtures['/api/v1/panel/version'] = saved;
          await btn('Повторить').first().click();
          await page.locator('[data-updates]').waitFor();
          await monitoringSettings.roles(navigate, base);
        }
        if (route === 'nodes') await nodes.checkList(navigate, checkWidths);
        if (route === 'nodes/wl') {
          const key = '/api/v1/nodes/wl';
          await nodes.checkDetail(key, navigate, checkWidths);
          await availability.independent(checkWidths);
          fixtures[key] = { ...node, management_mode: 'axottle_managed', agent_status: 'offline' };
          fixtures[key + '/recipes/latest'] = {
            recipe: {
              status: 'running',
              steps: [{ type: 'remnanode.install', title: 'Remnanode', status: 'running' }],
            },
          };
          await navigate();
          await page.getByText('Агент · Нет связи', { exact: true }).waitFor();
          await page.getByText('Установка · в процессе', { exact: true }).waitFor();
          await checkWidths('node-offline');
          const now = new Date().toISOString();
          fixtures[key] = {
            ...fixtures[key],
            agent_status: 'online',
            directory: { as_of: now, heartbeat_at: now },
          };
          await navigate();
          await page.getByText('Агент · В сети', { exact: true }).waitFor();
          await page.getByText('Сверьте состояние Remnanode', { exact: false }).waitFor();
          fixtures[key] = node;
          delete fixtures[key + '/recipes/latest'];
          await navigate();
          for (const [tab, title] of [
            ['monitoring', 'Доступность'],
            ['metrics', 'Нагрузка'],
            ['services', 'Службы'],
            ['network', 'Сеть'],
            ['domains', 'Домены и TLS'],
            ['events', 'События'],
            ['agent', 'Агент'],
            ['tasks', 'Задачи'],
            ['site', 'SelfSteal'],
            ['warp', 'WARP'],
            ['relay', 'Ретранслятор'],
          ]) {
            await btn('Все разделы').click();
            await modal.getByRole('button', { name: title, exact: true }).click();
            await page.getByRole('tab', { name: title, selected: true, exact: true }).waitFor();
            if (tab === 'monitoring') {
              await page.locator('.av-target[data-mode=axottle_managed]').waitFor();
              await availability.scope(checkWidths);
            }
            await checkWidths('node-' + tab);
          }
        }
        if (route === 'security') {
          await nodes.checkSecurity(checkWidths);
          await securityChecks.checkRecovery(navigate, checkWidths);
          await protectionChecks.checkRepair(navigate, checkWidths);
          eventChecks.prepare();
          await navigate();
          for (const [tab, name] of [
            ['server', 'Сервер и SSH'],
            ['traffic', 'Трафик панели'],
            ['readiness', 'Готовность'],
            ['egress', 'Egress Guard'],
            ['cases', 'Инциденты'],
            ['signals', 'Сигналы'],
            ['infra', 'Инфраструктура'],
            ['policy', 'Настройки'],
          ]) {
            await page.getByRole('tab', { name, exact: !['egress', 'cases'].includes(tab) }).click();
            await page.waitForURL(new RegExp('tab=' + tab));
            await checkWidths('security-' + tab);
            await eventChecks.check(tab, checkWidths, navigate);
            if (tab === 'traffic') await protectionChecks.checkTraffic(navigate, checkWidths);
            if (tab === 'readiness') await protectionChecks.checkReadiness(checkWidths);
            if (tab === 'server') await securityChecks.checkPausedServer(navigate, checkWidths);
            if (tab === 'policy') await securityChecks.checkPolicy(navigate, checkWidths);
          }
        }
        if (route === 'geo-assets') {
          await page.locator('[data-routing-tab=geo]').click();
          await checkWidths('geo-database', '[data-routing=ready]');
        }
        if (route === 'franchises') {
          await btn('Переключить тему').click();
          await btn('Мятная палитра').click();
          await checkWidths('franchises-mint-dark');
          await btn('Мятная палитра').click();
          await btn('Переключить тему').click();
        }
      }
      await graphScenarios(page, fixtures, navigate, base, capture);
      await accountChecks.run(navigate, base, capture);
      await onboardingScenarios(page, fixtures).run(navigate, base, capture);
      await workspaceScenarios(page, fixtures, op).run(navigate, base, capture);
      await editorScenarios(page, fixtures, op, navigate, base, capture);
      await infrastructureScenarios(page, fixtures, node, navigate, base, capture);
      availability.prepare();
      eventChecks.prepare();
      await managementScenarios(page, fixtures, navigate, base, capture);
      accountChecks.prepare();
      availability.prepare();
      monitoringSettings.prepare();
      await settingsWorkflows(page, fixtures, navigate, base, capture);
      accountChecks.prepare();
      await accountWorkflows(page, fixtures, navigate, base, capture);
      assert.deepEqual(errors, []);
      assert.deepEqual(writes, []);
      verifyActions(page);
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
        page.once('dialog', d => d.accept());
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
