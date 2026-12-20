'use strict';
const assert = require('node:assert/strict');

const abuse = '/api/v1/abuse/policy';
const runtime = '/api/v1/abuse/runtime';
const telegram = '/api/v1/notifications/telegram';
const probes = '/api/v1/health/external-providers';

function prepare(fixtures) {
  const stamp = new Date().toISOString();
  const now = Math.floor(Date.now() / 1000);
  const monitor = {
    enabled: true, telegram_alerts_enabled: true, detector_interval_sec: 60, evidence_retention_days: 30,
    peak_mbps: 200, sustained_mbps: 100, connections_enabled: true, connection_count: 50000,
    unique_ports: 500, udp_dest_fanout: 1000, smtp_count: 50,
  };
  fixtures[abuse] = {
    monitor, recommended: { ...monitor }, revision: 'v1', mode: 'report_only', can_manage: true, can_review: true,
  };
  fixtures[runtime] = {
    revision: 'v1', now: stamp, at: stamp, telegram_ready: true,
    nodes: [
      { id: 'a', name: 'Amsterdam', project: 'p', online: true, paused: false, rates: true, window: true,
        peak_mbps: 224, mean_mbps: 55, snapshot: 'ok',
        counts: { tcp_udp_count: 412, udp_dest_fanout: 3, smtp_count: 0, unique_ports: 44 } },
      { id: 'b', name: 'Frankfurt', project: 'p', online: false, paused: false, snapshot: 'offline' },
    ],
  };
  fixtures[telegram] = {
    project: 'p', revision: 'v1', now: stamp, can_manage: true, configured: true,
    count: 2, username: 'sandbox_alerts_bot', verified: stamp,
    routes: { enabled: true, health: true, abuse: true, latencylab: false, iwtsy: true },
    sources: { health: true, abuse: true, latencylab: true, iwtsy: true },
    watch: { at: stamp, fresh: true, applied: true, state: 'configured', abuse: true, probes: false },
    recipients: [{ chat: '-100001', topic: '13' }, { chat: '-100002', topic: '' }],
    attempts: [
      { at: stamp, recipient: 1, test: true, result: 'ok' },
      { at: stamp, recipient: 2, test: false, result: 'chat_rejected' },
    ],
  };
  const nodes = [
    { id: 'a', name: 'Amsterdam', address: 'ams.example.org' },
    { id: 'b', name: 'Frankfurt', address: 'fra.example.org' },
  ];
  fixtures[probes] = {
    project: 'p', now, scheduler: true, telegram: true, can_manage: true, nodes,
    probes: {
      latencylab: { key_set: true, used: 3, state: {
        revision: 'r1', blocked_until: 0,
        policy: { enabled: true, consent: true, telegram: false, daily: 20, interval: 120,
          targets: [{ node_id: 'a', address: nodes[0].address, port: 443 }] },
        readings: { 'a:443': { status: 'partial', ok: 1, total: 2, at: now, fresh: now, last: 'partial',
          failures: 2, alert: true, next: now + 7200, sites: [{ name: 'Paris', ok: true }, { name: 'Berlin', ok: false }] } },
      } },
      iwtsy: { key_set: false, used: 0, state: {
        revision: 'r2', blocked_until: 0, readings: {},
        policy: { enabled: false, consent: false, telegram: true, daily: 0, interval: 360, targets: [] },
      } },
    },
  };
}

function settingsScenarios(page, fixtures) {
  const button = (name, root = page) => root.getByRole('button', { name, exact: true });
  const panels = { 'Anti Abuse': 'aa', 'Probe-провайдеры': 'pr', Telegram: 'tg' };

  async function layout(label, selector, width) {
    if (!label.startsWith('monitor-settings-')) return;
    await page.locator(selector).first().evaluate(n => {
      n.scrollIntoView({ block: 'start' });
      window.scrollBy(0, -16);
    });
    const issues = await page.evaluate(() => {
      const bad = [];
      const cards = '.aa-card,.aa-setting,.aa-node,.aa-changes,.tg-card,.tg-chat,.tg-source,.pr-card,.pr-node,.pr-result';
      const roots = '.tg-form,.aa-form,.aa-actions,.pr-form,[role=dialog]';
      for (const n of document.querySelectorAll(roots + ',' + cards)) {
        if (n.clientWidth && n.scrollWidth > n.clientWidth + 2)
          bad.push(n.className + ' overflow ' + (n.scrollWidth - n.clientWidth));
      }
      for (const root of document.querySelectorAll(roots)) {
        const controls = [...root.querySelectorAll('button,a,input,select,summary')].filter(n =>
          n.offsetWidth > 2 && n.offsetHeight > 2 && n.getBoundingClientRect().height > 0);
        for (const [i, elem] of controls.entries()) {
          const a = elem.getBoundingClientRect();
          for (const other of controls.slice(i + 1)) {
            if (elem.contains(other) || other.contains(elem)) continue;
            const b = other.getBoundingClientRect();
            const space = Math.max(a.left - b.right, b.left - a.right, a.top - b.bottom, b.top - a.bottom);
            const buttons = elem.tagName === 'BUTTON' && other.tagName === 'BUTTON';
            if (space < (buttons ? 7.9 : -1))
              bad.push([elem.innerText, other.innerText, space]);
          }
        }
      }
      for (const site of document.querySelectorAll('.pr-site')) {
        if (!site.getBoundingClientRect().height) continue;
        const [label, state] = [...site.children].map(n => n.getBoundingClientRect());
        if (!label || !state || Math.max(state.left - label.right, state.top - label.bottom) < 11.9)
          bad.push('carrier and status need 12 px');
      }
      return bad;
    });
    assert.deepEqual(issues, [], label + ' at ' + width);
  }

  async function test(name, widths) {
    const key = panels[name];
    if (!key) return;
    const root = page.locator('.' + key + '-form');
    const check = (id, selector) => widths('monitor-settings-' + id, selector);
    const themes = async selector => {
      await check(key, selector);
      await button('Переключить тему').click();
      await check(key + '-dark', selector);
      await button('Переключить тему').click();
    };
    const path = { aa: abuse, tg: telegram, pr: probes }[key];
    const original = fixtures[path];
    const pattern = '**' + path + '**';
    const writes = [];
    const intercept = async route => {
      const req = route.request();
      if (req.method() === 'GET') return route.fallback();
      const p = req.postDataJSON();
      writes.push(p);
      if (req.method() !== 'PATCH' || new URL(req.url()).pathname !== path)
        return route.fulfill({ status: 405, json: { error: 'Unexpected write' } });
      if (key === 'aa') {
        if (writes.length === 1) {
          fixtures[path] = { ...original, revision: 'v2', monitor: { ...original.monitor, unique_ports: 650 } };
          return route.fulfill({ status: 409, json: { error: 'conflict' } });
        }
        fixtures[path] = { ...fixtures[path], revision: 'v3', monitor: { ...fixtures[path].monitor, ...p.monitor } };
      } else if (key === 'pr') {
        const provider = structuredClone(original);
        provider.probes[p.kind].state.revision = 'r3';
        provider.probes[p.kind].state.policy = p.policy;
        fixtures[path] = provider;
      } else {
        fixtures[path] = { ...original, now: new Date().toISOString(), revision: 'v2', routes: p.routes,
          recipients: p.recipients, watch: { ...original.watch, applied: false }, attempts: [] };
      }
      return route.fulfill({ json: fixtures[path] });
    };
    await page.route(pattern, intercept);
    try {
      if (key === 'aa') {
        await root.locator('.aa-report[data-state=fresh] .aa-node[data-node-id=a][data-state=hit]').waitFor();
        await themes('.aa-report');
        assert.equal(await root.locator('.aa-review a[href*="tab=cases"]').count(), 1);
        const field = root.locator('[data-field=peak_mbps] input');
        await field.fill('321');
        await root.locator('.aa-changes').waitFor();
        await check('aa-draft', '.aa-policy');
        await button('Сохранить', page.locator('.aa-actions')).click();
        await button('Применить к новой версии').click();
        assert.equal(await field.inputValue(), '321');
        assert.equal(await root.locator('[data-field=unique_ports] input').inputValue(), '650');
        await button('Сохранить', page.locator('.aa-actions')).click();
        await root.locator('.aa-feedback[role=status]').waitFor();
        assert.deepEqual(writes, [{ revision: 'v1', monitor: { peak_mbps: 321 } },
          { revision: 'v2', monitor: { peak_mbps: 321 } }]);
      } else if (key === 'pr') {
        const source = title => button(title, root.locator('.pr-tabs')).click();
        await source('LatencyLab');
        const lab = root.locator('[data-kind=latencylab]');
        await themes('[data-kind=latencylab] .pr-summary');
        await lab.locator('.pr-result summary').first().click();
        await check('pr-details', '[data-kind=latencylab] .pr-results');
        const search = lab.locator('input[type=search]');
        await search.fill('Frankfurt');
        await lab.locator('.pr-node[data-node-id=b] [role=switch]').click();
        const ports = lab.locator('.pr-node[data-node-id=b] input').first();
        const save = button('Сохранить', lab);
        await ports.fill('443,443');
        assert(await save.isDisabled());
        await ports.fill('443,8443');
        await source('IWTSY');
        assert.equal(new URL(page.url()).searchParams.get('provider'), 'iwtsy');
        await root.locator('[data-kind=iwtsy]').waitFor();
        await source('LatencyLab');
        assert.equal(await ports.inputValue(), '443,8443');
        await save.click();
        await button('Отменить', lab).waitFor({ state: 'hidden' });
        assert.equal(writes.length, 1);
        const [request] = writes;
        assert.equal(request.project, 'p');
        assert.equal(request.revision, 'r1');
        assert.equal(request.kind, 'latencylab');
        assert(!request.api_key && !request.remove_key);
        assert.deepEqual(request.policy.targets.map(v => v.port), [443, 443, 8443]);
      } else {
        await root.locator('.tg-summary[data-state=partial]').waitFor();
        assert.equal(await root.locator('[data-source=iwtsy] a').getAttribute('href'), '/new/settings?tab=probes&provider=iwtsy');
        await themes('.tg-summary');
        assert.equal(await root.locator('.tg-chat').count(), 2);
        await root.locator('.tg-history [data-result=chat_rejected]').waitFor();
        await check('tg-history', '.tg-history');
        await button('Отключить бота', root).click();
        await button('Отмена', page.getByRole('dialog')).click();
        assert.equal(writes.length, 0);
        const sender = root.locator('[data-source=latencylab] [role=switch]');
        await sender.click();
        await page.locator('.tg-form[data-telegram=draft]').waitFor();
        await button('Сохранить', root.locator('.tg-save')).click();
        await page.locator('.tg-form[data-telegram=ready]').waitFor();
        assert.equal(writes.length, 1);
        assert.equal(writes[0].revision, 'v1');
        assert.equal(writes[0].project, 'p');
        assert(!writes[0].token && !writes[0].remove);
        assert.equal(writes[0].routes.latencylab, true);
        assert.deepEqual(writes[0].recipients, original.recipients);
      }
    } finally {
      await page.unroute(pattern, intercept);
      fixtures[path] = original;
    }
  }

  async function roles(navigate, base) {
    const me = '/api/v1/auth/me';
    const overview = '/api/v1/security/overview';
    const saved = { [me]: fixtures[me], [overview]: fixtures[overview], [abuse]: fixtures[abuse], [probes]: fixtures[probes] };
    const grant = (...permissions) => {
      const session = { ...saved[me].user, permissions, global_projects: false, is_bootstrap_superuser: false };
      fixtures[me] = { ...session, user: session, admin: session, authenticated: true };
    };
    const nav = target => page.locator('nav a[href^="/new/' + target + '"]');
    try {
      grant('abuse.view');
      fixtures[abuse] = { ...fixtures[abuse], can_manage: false };
      fixtures[overview] = { project: 'p', can_view: false, can_check: false, abuse: true,
        can_manage_incidents: false, now: new Date().toISOString() };
      await navigate(base + '/new/settings?tab=antiabuse');
      await page.locator('.aa-form[data-abuse=readonly]').waitFor();
      assert.equal(await page.locator('.aa-actions button').count(), 0);
      assert.equal(await page.locator('.aa-form a[href*="tab=telegram"]').count(), 0);
      assert.equal(await nav('health').count(), 0);
      assert(await nav('security').count());
      assert(await nav('settings').count());
      await page.locator('.aa-review a[href*="tab=cases"]').click();
      await page.getByRole('tab', { name: /Инциденты/, selected: true }).waitFor();
      assert.equal(await page.locator('.sc-nodes').count(), 0);

      grant('nodes.view', 'health.view');
      fixtures[probes] = { ...fixtures[probes], can_manage: false };
      await navigate(base + '/new/settings?tab=providers&provider=iwtsy');
      await page.locator('.pr-editor[data-kind=iwtsy]').waitFor();
      assert.equal(await page.locator('.pr-form a[href*="tab=telegram"]').count(), 0);
      assert.equal(await nav('security').count(), 0);
      assert(await nav('health').count());
      assert.equal(await page.locator('.pr-actions').count(), 0);
      await navigate();
      await page.locator('.pr-editor[data-kind=iwtsy]').waitFor();
      await page.getByRole('tab', { name: 'Health', exact: true }).click();
      await page.locator('.hp-form').waitFor();
      assert(!new URL(page.url()).searchParams.has('provider'));
    } finally {
      Object.assign(fixtures, saved);
    }
  }

  return { prepare: () => prepare(fixtures), layout, test, roles };
}

module.exports = { settingsScenarios };
