'use strict';
const assert = require('node:assert/strict');

const availabilityPath = '/api/v1/health/availability';
const settingsPath = '/api/v1/health/settings';

function sample(mode = 'list') {
  const now = new Date().toISOString();
  const at = Math.floor(Date.now() / 1000) - 25;
  const report = {
    project: 'p', now, scheduler: true, peers: true, https: true, pair: true, days: 30, confirm: 3, recover: 3,
    names: { wl: 'Amsterdam', de: 'Frankfurt', fi: 'Helsinki', nl: 'Rotterdam' },
  };
  const failed = {
    id: 'wl', name: 'Amsterdam', host: 'ams.example.org', management_mode: 'axottle_managed',
    supported: true, has_agent: true, live: true, capable: true, stale: false, paused: false, relay: null,
    updated_at: now, signal: { status: 'incident', since: at - 90 }, incident_sources: ['xray'],
  };
  if (mode === 'list') {
    const normal = { ...failed, signal: { status: 'ok' }, incident_sources: [] };
    report.nodes = [
      { ...failed, incident_sources: ['xray', 'de'], recovering_sources: [],
        path_counts: { expires_at: new Date(Date.now() + 175000).toISOString(),
          peers: { ok: 12, total: 13 }, core: { ok: 1, total: 1 }, xray: { ok: 23, total: 24 } } },
      { ...normal, id: 'it', name: 'Milan', host: 'mil.example.org' },
      { ...normal, id: 'de', name: 'Frankfurt', host: 'fra.example.org', signal: { status: 'partial' },
        expires_at: new Date(Date.now()+175000).toISOString(), partial_sources:['wl'] },
      { ...failed, id: 'br', name: 'Brussels', host: 'br.example.org', incident_sources: ['de'] },
      { ...normal, id: 'fi', name: 'Helsinki', host: 'hel.example.org', relay: { port: 4443 }, stale: true, live: false,
        updated_at: new Date(Date.now() - 600000).toISOString(), signal: { status: 'unknown' } },
      { ...normal, id: 'nl', name: 'Rotterdam', host: 'rtm.example.org', paused: true, signal: { status: 'unknown' } },
    ];
    return report;
  }
  const independent = mode === 'agentless';
  const core = { at, ok: 1, total: 1, code: 'ok', http: 403 };
  const xray = { at, ok: 0, total: 1, code: 'tunnel', alarm: true, flows: 1 };
  const daily = Array.from({ length: 7 }, (_, i) => ({
    source: 'xray', day: Math.floor(at / 86400) - i, ok: 200 - (i === 0 ? 50 : i * 2), total: 200,
  }));
  report.nodes = [{
    ...failed, management_mode: independent ? 'agentless' : 'axottle_managed',
    has_agent: !independent, capable: !independent, live: !independent, ip: '192.0.2.4',
    peer_ids: independent ? [] : ['de'], sources: { core, xray },
    history: [{ ...xray, source: 'xray' }, { ...core, source: 'core' }], daily,
  }];
  return report;
}

function prepare(fixtures) {
  fixtures[availabilityPath] = sample();
  fixtures['/api/v1/health/notification-mutes'] = {
    project: 'p', node_id: 'wl', now: new Date().toISOString(), ready: true, can_manage: true,
    options: [{ source: 'iwtsy', port: 443 }], rules: [],
  };
  fixtures[settingsPath] = {
    can_manage: true, revision: 'initial', scheduler_enabled: true, node_reachability_interval: 60,
    node_service_interval: 120, unit_synthetic_interval: 300, metrics_retention_days: 7,
    notification_channels: ['audit_log', 'panel'], https_enabled: false, peer_checks_enabled: false,
    socket_check_enabled: false, https_interval: 120, peer_interval: 300, path_failures: 3,
    path_recoveries: 3, path_repeat_enabled: false, path_delta: 10, path_history_days: 30,
  };
  const at = new Date().toISOString();
  fixtures[settingsPath + '/runtime'] = {
    now: at,
    watch: { at, fresh: true, status: { scheduler_enabled: true, count: 4, ok: 3, failed: 1, pending: 1,
      at_reach: at, at_service: at, telegram: 'disabled' } },
    tunnels: { at, fresh: true, status: { scheduler_enabled: true, count: 5, ok: 5, failed: 0, pending: 0, at_tunnel: at } },
  };
}

function availabilityScenarios(page, fixtures) {
  async function themes(label, selector, checkWidths) {
    await checkWidths(label, selector);
    const toggle = page.getByRole('button', { name: 'Переключить тему', exact: true });
    await toggle.click();
    await checkWidths(label + '-dark', selector);
    await toggle.click();
  }

  async function layout(label, selector, width) {
    if (!label.startsWith('availability-')) return;
    const target = page.locator(selector).first();
    if (width === 1440 && label.startsWith('availability-monitor')) await page.evaluate(() => window.scrollTo(0, 0));
    else await target.evaluate(el => {
      el.scrollIntoView({ block: 'start' });
      window.scrollBy(0, -16);
    });
    const defects = await page.evaluate(() => {
      const issues = [];
      const boxes = '.av-root, .av-card, .av-node, .av-chart, .av-source, .hp-field, .hp-card, .hp-worker, .hp-footer';
      for (const el of document.querySelectorAll(boxes)) {
        if (el.clientWidth && el.scrollWidth > el.clientWidth + 2)
          issues.push(el.className + ' overflows by ' + (el.scrollWidth - el.clientWidth));
      }
      const buttons = [...document.querySelectorAll('.hp-actions button, .av-stats button, .av-group button, .av-origin-list button')]
        .filter(el => el.offsetWidth && el.offsetHeight);
      for (let i = 0; i < buttons.length; i++) {
        const a = buttons[i].getBoundingClientRect();
        for (const other of buttons.slice(i + 1)) {
          const b = other.getBoundingClientRect();
          if (Math.max(a.left - b.right, b.left - a.right, a.top - b.bottom, b.top - a.bottom) < 7.9)
            issues.push(buttons[i].innerText + ' touches ' + other.innerText);
        }
      }
      return issues;
    });
    assert.deepEqual(defects, [], label + ' at ' + width);
  }

  async function list(checkWidths) {
    await page.locator('.av-node[data-node-id="wl"][data-state="incident"]').waitFor();
    await page.locator('.av-node[data-node-id="de"][data-state="partial"]').waitFor();
    assert.equal(await page.locator('.av-node').count(), 6);
    await themes('availability-monitor', '.av-overview', checkWidths);
    const origin = page.locator('.av-origin-list button[data-origin="de"]');
    await origin.click();
    assert.deepEqual(await page.locator('.av-node').evaluateAll(nodes => nodes.map(n => n.dataset.nodeId)), ['wl', 'br']);
    assert.match(await page.locator('.av-outcomes').innerText(), /12 \/ 13/);
    await origin.click();
    await page.locator('.av-stats button[data-state="incident"]').click();
    assert.equal(await page.locator('.av-node').count(), 2);
    const node = page.locator('.av-node[data-node-id="wl"]');
    const link = name => node.getByRole('link', { name, exact: true }).getAttribute('href');
    assert.equal(await link('Проверки и история · Amsterdam'), '/new/nodes/wl?tab=monitoring');
    assert.equal(await link('Паузы Telegram · Amsterdam'), '/new/nodes/wl?tab=monitoring#telegram-pauses');
    await page.locator('.av-search input').fill('Helsinki');
    await page.getByText('Нет совпадений.', { exact: false }).waitFor();
    await page.locator('.av-root').getByRole('button', { name: 'Сбросить' }).click();
    await page.locator('.av-node[data-node-id="de"]').waitFor();
  }

  async function independent(checkWidths) {
    fixtures[availabilityPath] = sample('agentless');
    const requests = [];
    const watch = r => {
      const url = new URL(r.url());
      if (url.pathname.startsWith('/api/')) requests.push([r.method(), url.pathname + url.search]);
    };
    page.on('request', watch);
    try {
      await page.getByRole('button', { name: 'Все разделы', exact: true }).click();
      await page.getByRole('dialog').getByRole('button', { name: 'Доступность', exact: true }).click();
      await page.locator('.av-target[data-mode="agentless"] .av-source[data-source="xray"]').waitFor();
      await page.locator('#telegram-pauses').getByText('Пауз нет.', { exact: false }).waitFor();
      await page.locator('.av-source[data-source=core]').getByText('Есть ответ', { exact: true }).waitFor();
      const report = page.waitForEvent('download');
      await page.getByRole('button', { name: 'Отчёт для хостера' }).click();
      const download = await report;
      assert.equal(download.suggestedFilename(), 'HTTPS-ams.example.org.txt');
      const body = await require('node:fs/promises').readFile(await download.path(), 'utf8');
      assert.match(body, /HTTP 403/);
      assert.doesNotMatch(body, /Xray|Frankfurt|Сбой туннеля/i);
      await download.delete();
      await page.locator('.av-recent > summary').click();
      await page.locator('.av-recent li').first().waitFor();
      await themes('availability-independent', '.av-target', checkWidths);
      await themes('availability-history', '.av-history', checkWidths);
      const recent = page.locator('.av-recent');
      await recent.locator('.av-history-source').selectOption('xray');
      await recent.locator('.av-history-outcome').selectOption('failed');
      assert.equal(await recent.locator('li').count(), 1);
      await recent.locator('.av-history-source').selectOption('core');
      assert.equal(await recent.locator('li').count(), 0);
      await recent.locator('.av-clear-history').click();
      assert.equal(await recent.locator('li').count(), 2);
      assert.equal(await page.locator('.av-peers').count(), 0);
      assert.equal(await page.locator('[data-availability-scope]').count(), 0);
      assert(requests.some(([method, path]) => method === 'GET' && path.includes('/health/availability?node_id=wl')));
      assert.deepEqual(requests.filter(([method, path]) =>
        method !== 'GET' || /\/nodes\/wl\/(?:agent|recipes|tasks|services)/.test(path)), []);
    } finally {
      page.off('request', watch);
    }
    fixtures[availabilityPath] = sample('managed');
    await page.getByRole('tab', { name: 'Обзор', exact: true }).click();
    await page.waitForURL(/tab=overview/);
  }

  async function scope(checkWidths) {
    const pattern = '**/api/v1/health/availability-scope*';
    const writes = [];
    const record = {
      project: 'p', node_id: 'wl', can_manage: true, revision: 0,
      policy: { mode: 'all', countries: [], overrides: {} },
      peers: [
        { id: 'fi', country: 'FI', name: 'Helsinki' },
        { id: 'de', country: 'DE', name: 'Frankfurt' },
        { id: 'nl', country: 'NL', name: 'Rotterdam' },
      ],
    };
    const respond = async route => {
      const request = route.request();
      if (request.method() === 'POST') {
        const body = request.postDataJSON();
        writes.push(body);
        record.revision++;
        record.policy = body.policy;
      } else {
        assert.equal(new URL(request.url()).searchParams.get('node_id'), 'wl');
      }
      await route.fulfill({ json: record });
    };
    await page.route(pattern, respond);
    try {
      const editor = page.locator('[data-availability-scope]');
      const click = name => editor.getByRole('button', { name, exact: true }).click();
      await click('Настроить');
      await click('Выбранные страны');
      await click('Финляндия');
      await click('Правило для Rotterdam');
      await page.getByRole('option', { name: 'Только статистика', exact: true }).click();
      await themes('availability-scope', '[data-availability-scope]', checkWidths);
      await click('Сохранить');
      await editor.getByText('Сохранено.', { exact: false }).waitFor();
      assert.deepEqual(writes, [{
        project: 'p', node_id: 'wl', revision: 0,
        policy: { mode: 'selected', countries: ['DE','NL'], overrides: { nl: 'statistics' } },
      }]);
      await click('Настроить');
      await editor.getByRole('button', { name: 'Финляндия', pressed: false }).waitFor();
      await click('Отмена');
      assert.equal(writes.length, 1);
    } finally {
      await page.unroute(pattern, respond);
    }
  }

  async function policy(checkWidths) {
    const ready = state => page.locator('.hp-form[data-health="' + state + '"]').waitFor();
    const action = name => page.locator('.hp-footer').getByRole('button', { name }).click();
    const change = key => page.locator('.hp-field[data-field="' + key + '"] [role=switch]').click();
    await ready('ready');
    await page.locator('.hp-worker[data-worker=watch][data-state=attention]').waitFor();
    await themes('availability-policy', '.hp-form', checkWidths);
    await change('scheduler_enabled');
    await ready('draft');
    await page.getByText('Расписание включено', { exact: true }).waitFor();
    await page.locator('.hp-field[data-field=scheduler_enabled] .hp-diff').waitFor();
    await checkWidths('availability-draft', '.hp-card[data-group=schedule]');
    await action('Отменить');
    await ready('ready');
    const original = fixtures[settingsPath];
    const patches = [];
    const pattern = '**' + settingsPath;
    const conflict = async route => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      const patch = route.request().postDataJSON();
      patches.push(patch);
      if (patches.length === 1) {
        fixtures[settingsPath] = { ...original, revision: 'v2', metrics_retention_days: 14 };
        return route.fulfill({ status: 409, json: { error: 'conflict' } });
      }
      fixtures[settingsPath] = { ...fixtures[settingsPath], ...patch, revision: 'v3' };
      return route.fulfill({ json: fixtures[settingsPath] });
    };
    await page.route(pattern, conflict);
    try {
      await change('path_repeat_enabled');
      await action('Сохранить');
      await ready('conflict');
      const reapply = page.getByRole('button', { name: 'Перенести правки' });
      await reapply.waitFor();
      await checkWidths('availability-conflict', '.hp-feedback');
      await reapply.click();
      await ready('draft');
      assert.equal(patches.length, 1);
      await action('Сохранить');
      await page.locator('.hp-footer').getByText('Сохранено', { exact: true }).waitFor();
      assert.deepEqual(patches, [
        { revision: 'initial', path_repeat_enabled: true },
        { revision: 'v2', path_repeat_enabled: true },
      ]);
      assert.equal(fixtures[settingsPath].metrics_retention_days, 14);
    } finally {
      await page.unroute(pattern, conflict);
      fixtures[settingsPath] = original;
    }
  }

  return { prepare: () => prepare(fixtures), list, independent, scope, policy, layout };
}

module.exports = { availabilityScenarios };
