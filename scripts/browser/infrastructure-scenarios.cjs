'use strict';
const assert = require('node:assert/strict');
const { checkActions, checkSheet } = require('./action-layout.cjs');

// All writes below are intercepted in this page, including cloud-init and restore.
async function infrastructureScenarios(page, fixtures, node, navigate, base, capture) {
  const button = (name, root = page) => root.getByRole('button', { name, exact: true });
  const locate = (selector) => page.locator(selector).first();
  const go = async (route, selector) => {
    await navigate(base + '/new/' + route);
    await locate(selector)
      .waitFor()
      .catch(async (e) => {
        throw Error(route + ' ' + (await locate('main').innerText()).slice(-400) + ' ' + e);
      });
  };
  const modal = page.getByRole('dialog').first();
  const at = new Date().toISOString(),
    later = new Date(Date.now() + 3600000).toISOString();
  const current = { ...node, management_mode: 'axottle_managed', agent_status: 'online', updated_at: at };
  const passive = {
    ...node,
    id: 'wl2',
    name: 'WL-2',
    management_mode: 'agentless',
    agent_status: 'agentless',
  };
  const incoming = { ...node, id: 'new', name: 'NL-3', status: 'planned', management_mode: 'unmanaged' };
  const link = {
    id: 'rw',
    name: 'Nordlink',
    project_id: 'p',
    api_url: 'https://example.invalid',
    status: 'connected',
    revision: '8',
    last_test_at: at,
    last_sync_at: at,
  };
  const inspect = {
    connection_id: 'rw',
    revision: '8:2',
    enabled: true,
    hours: 24,
    partial: true,
    interval: 6,
    attempt: at,
    synced: at,
    active: at,
    next: later,
    actions: ['schedule', 'sync', 'logs', 'backup', 'restore'],
    service: 'north',
    state: 'running',
    source: 'source',
    target: 'sandbox',
    archives: ['snapshot.db'],
  };
  const target = 'looksmm-123456789012';
  const pool = {
    id: 'central',
    project_id: 'p',
    name: 'Central',
    flow_usage_count: 0,
    balancer_usage_count: 0,
    members: [{ node_id: 'wl2', node_name: 'WL-2', enabled: true, agent_status: 'agentless' }],
  };
  const data = {
    nodes: { items: [current, passive, incoming], nodes: [current, passive, incoming] },
    'nodes/wl': current,
    'nodes/wl/removal': {
      id: node.id,
      name: node.name,
      address: node.ip,
      domain: node.domain,
      agent: true,
      blockers: [],
      remote_id: 'remote',
      remote_name: 'Remote',
      remote_address: node.ip,
      remote_blocker: '',
      profile_hosts: 0,
    },
    'workspace/fleet': { ready: true, nodes: [incoming, passive], history: [] },
    'agent/update-rollouts': {
      items: [],
      target_version: target,
      candidates: { wl: { eligible: true, agent_status: 'online', version: 'looksmm-111111111111' } },
    },
    'workspace/keys': {
      keys: [{ id: 'one', label: 'Inventory', expires_at: later, created_at: at, last_used_at: at }],
    },
    'workspace/archives': {
      archives: [{ id: 'copy', created_at: at, size_bytes: 12500000 }],
      can_create: true,
      can_restore: true,
    },
    'engine/backups': {
      profiles: [{ id: 'profile', name: 'Sandbox', target_type: 'local', encrypted: true }],
      runs: [{ id: 'last', profile_id: 'profile', size_bytes: 1500000, status: 'succeeded', created_at: at }],
    },
    'remnawave/connections': { connections: [link], can_manage: true },
    'remnawave/connections/rw/overview': {
      connection_id: 'rw',
      project_id: 'p',
      revision: '8',
      snapshot_nodes: 2,
      can_remove: false,
      users_at: at,
      total_users: 45,
      dependencies: { nodes: 2, flows: 1, agents: 1, services: 0, pages: 0, backups: 1 },
    },
    'remnawave/connections/rw/inspector': inspect,
    'connection-units': { items: [] },
    'node-groups': { items: [pool] },
    'projects/p/flow-archives': {
      flows: [
        { id: 'flow_1', name: 'North', revision: 2, revisions: [2, 1], blocks: 3, edges: 2, saved_at: at },
      ],
    },
  };
  const writes = [];
  const firstSync = Promise.withResolvers();
  let connectionStatus = 200,
    syncs = 0,
    tests = 0;
  function recordAttempt(status, synced = false) {
    link.revision = String(Number(link.revision) + 1);
    link.status = status;
    link.last_test_at = new Date().toISOString();
    if (synced) link.last_sync_at = link.last_test_at;
    data['remnawave/connections/rw/overview'].revision = link.revision;
    inspect.revision = link.revision + ':2';
  }
  let denied = false,
    outage = false;
  async function route(r) {
    const req = r.request(),
      path = new URL(req.url()).pathname.slice('/api/v1/'.length),
      method = req.method();
    if (method === 'GET') {
      if (path === 'remnawave/connections' && connectionStatus !== 200)
        return r.fulfill({ status: connectionStatus, json: { error: 'private text' } });
      if (outage && path === 'remnawave/connections/rw/inspector')
        return r.fulfill({ status: 503, json: {} });
      if (denied && path === 'workspace/keys')
        return r.fulfill({ status: 403, json: { error: 'private text' } });
      return Object.hasOwn(data, path) ? r.fulfill({ json: data[path] }) : r.fallback();
    }
    const body = req.postDataJSON();
    writes.push(method + ' ' + path);
    if (!path.startsWith('workspace/archives')) assert.equal(req.headers()['x-axottle-project'], 'p');
    if (path === 'workspace/keys' && method === 'POST') {
      assert.equal(body.days, 30);
      const key = { id: 'newkey', label: body.label, created_at: at, expires_at: later };
      data[path].keys.push(key);
      return r.fulfill({ status: 201, json: { ...key, token: 'one-time-test-value' } });
    }
    if (path === 'workspace/keys/newkey' && method === 'DELETE') {
      data['workspace/keys'].keys.pop();
      return r.fulfill({ json: { revoked: true } });
    }
    if (path === 'workspace/archives/copy/restore') {
      assert.equal(body.confirm, 'copy');
      assert(!req.headers()['x-axottle-project']);
      data['workspace/archives'].archives[0].restored_db = 'archive_copy';
      return r.fulfill({ status: 201, json: { database: 'archive_copy' } });
    }
    if (path === 'remnawave/connections/rw/test') {
      assert.deepEqual(body, {});
      if (++tests === 2) {
        recordAttempt('error');
        return r.fulfill({
          json: {
            ok: false,
            revision: link.revision,
            status: 'error',
            code: 'remnawave.unauthorized',
            error: 'private text',
          },
        });
      }
      recordAttempt('connected');
      return r.fulfill({ json: { ok: true, revision: link.revision, status: 'connected' } });
    }
    if (path === 'remnawave/connections/rw/sync') {
      assert.deepEqual(body, {});
      if (++syncs === 1) {
        await firstSync.promise;
        recordAttempt('error');
        return r.fulfill({
          status: 502,
          json: {
            ok: false,
            status: 'partial',
            revision: link.revision,
            code: 'remnawave.invalid_response',
            failed_resources: ['/api/config-profiles'],
            connection_id: 'rw',
            nodes_count: 7,
            squads_count: 0,
            snapshot_saved: false,
            synced_at: link.last_sync_at,
            error: 'private text',
          },
        });
      }
      if (syncs === 2) {
        recordAttempt('connected', true);
        data['remnawave/connections/rw/overview'].snapshot_nodes = 7;
        connectionStatus = 503;
        return r.fulfill({
          json: {
            ok: true,
            status: 'connected',
            revision: link.revision,
            failed_resources: [],
            connection_id: 'rw',
            nodes_count: 7,
            config_profiles_count: 3,
            squads_count: 0,
            snapshot_saved: true,
            synced_at: link.last_sync_at,
          },
        });
      }
      return r.fulfill({ status: 504, json: { error: 'private text' } });
    }
    if (path === 'remnawave/connections/rw/inspector') {
      assert.equal(body.revision, inspect.revision);
      assert.equal(body.action, 'schedule');
      assert.equal(body.hours, 12);
      inspect.hours = 12;
      return r.fulfill({ json: { ok: true } });
    }
    if (path === 'nodes/wl' && method === 'PATCH') {
      assert.deepEqual(body, { expected_updated_at: at, notes: 'Не потерять' });
      data[path] = { ...current, city: 'Utrecht', updated_at: later };
      return r.fulfill({ status: 409, json: { code: 'node_conflict' } });
    }
    if (path === 'projects/p/flow-archives') {
      assert.equal(req.headers()['x-axottle-base-revision'], '0');
      // WebKit exposes a file-backed POST without bytes in Playwright. Check
      // the selected file and headers there, the intercepted body elsewhere.
      assert.equal(req.headers()['content-type'], 'application/json');
      const uploaded =
        body === null && process.env.AXOTTLE_TEST_BROWSER === 'webkit'
          ? await locate('#flow-file').evaluate(async (input) => JSON.parse(await input.files[0].text()))
          : body;
      assert.deepEqual(uploaded, { blocks: [], edges: [] });
      if (writes.filter((w) => w.endsWith('flow-archives')).length === 1)
        return r.fulfill({ status: 504, json: {} });
      data[path].flows.unshift({
        id: 'flow_2',
        name: 'South',
        revision: 1,
        revisions: [1],
        blocks: 0,
        edges: 0,
        saved_at: at,
      });
      return r.fulfill({ status: 201, json: { id: 'flow_2', revision: 1 } });
    }
    if (path === 'workspace/fleet') {
      data[path].nodes = [passive];
      data[path].history = [{ batch_id: 'batch', name: incoming.name, expires_at: later }];
      assert.deepEqual(body.node_ids, ['new']);
      return r.fulfill({
        status: 201,
        json: {
          batch_id: 'batch',
          expires_at: later,
          files: [{ node_id: 'new', name: 'NL-3', cloud_init: '#cloud-config\n# example' }],
        },
      });
    }
    return r.fulfill({ status: 400, json: {} });
  }
  async function widths(label, selector) {
    const group = locate(selector);
    await group.waitFor();
    await page.evaluate(() => document.fonts.ready);
    const isDialog = await group.evaluate((el) => !!el.closest('[role=dialog]'));
    async function layout(width, mode) {
      await page.setViewportSize({ width, height: width === 1440 ? 960 : 840 });
      await group.evaluate(async (el) => {
        const ready = async () => {
          await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
          const animations = el
            .getAnimations({ subtree: true })
            .filter((a) => a.playState === 'running' && a.effect.getTiming().iterations !== Infinity);
          await Promise.allSettled(animations.map((a) => a.finished));
        };
        // Some WebKit transitions are paused when sheets are resized.
        await Promise.race([ready(), new Promise((resolve) => setTimeout(resolve, 500))]);
      });
      const issues = await group.evaluate((el) => {
        const buttons = [...el.querySelectorAll('button')].filter((n) => n.offsetWidth && n.offsetHeight);
        const bad = buttons.filter((b) => b.scrollWidth > b.clientWidth + 2).map((b) => b.innerText);
        for (const [i, b] of buttons.entries())
          for (const c of buttons.slice(i + 1)) {
            const a = b.getBoundingClientRect(),
              z = c.getBoundingClientRect();
            if (
              Math.min(a.right, z.right) - Math.max(a.left, z.left) > 1 &&
              Math.min(a.bottom, z.bottom) - Math.max(a.top, z.top) > 1
            )
              bad.push(b.innerText + ' + ' + c.innerText);
          }
        for (const label of el.querySelectorAll('label')) {
          if (label.offsetWidth > 0 && label.offsetWidth < 42 && label.innerText.length > 12)
            bad.push('squeezed label ' + label.innerText);
        }
        if (document.documentElement.scrollWidth > innerWidth + 1 || el.scrollWidth > el.clientWidth + 2)
          bad.push('overflow');
        return bad;
      });
      if (label === 'inspector' || label === 'settings' || label === 'connection-partial')
        await group.evaluate((el) => el.scrollIntoView({ block: 'start' }));
      await checkActions(page, 'infra-' + label, selector);
      if ([1440, 390, 320].includes(width)) await capture('infra-' + label + mode + '-' + width);
      assert.deepEqual(issues, [], label + mode + ' @ ' + width);
    }
    for (const width of [1440, 1088, 768, 390, 320]) await layout(width, '');
    if (!isDialog) {
      await button('Переключить тему').click();
      await page.locator('html[data-axo-mode=dark]').waitFor({ state: 'attached' });
      for (const width of [1440, 390, 320]) await layout(width, '-dark');
      await button('Switch to English').click();
      await button('Переключить на русский').waitFor();
      for (const width of [1440, 768, 320]) await layout(width, '-en');
      await button('Переключить на русский').click();
      await button('Переключить тему').click();
      await page.locator('html[data-axo-mode=light]').waitFor({ state: 'attached' });
    }
    await page.setViewportSize({ width: 1440, height: 960 });
  }
  const matcher = base + '/api/v1/**';
  await page.route(matcher, route);
  if (page.url() !== 'about:blank') await page.evaluate(() => localStorage.setItem('axo-new-mode', 'light'));
  try {
    await go('mcp', '[data-record-id=one]');
    await widths('mcp', '[data-engine-screen=mcp]');
    await button('Создать ключ').click();
    await modal.locator('input[name=label]').fill('QA');
    await modal.locator('input[name=password]').fill('fixture');
    await checkSheet(page, 'mcp-create');
    await button('Подтвердить', modal).click();
    await locate('[data-key-once]').waitFor();
    await button('Скрыть', modal).click();
    await button('Отозвать ключ', locate('[data-record-id=newkey]')).click();
    await button('Подтвердить', modal).click();
    await locate('[data-record-id=newkey]').waitFor({ state: 'detached' });
    assert(!(await page.getByText('one-time-test-value').count()));
    denied = true;
    await button('Обновить', locate('[data-engine-screen=mcp]')).click();
    await locate('[data-engine-screen=mcp] [role=alert]').waitFor();
    assert.equal(await page.locator('[data-record-id]').count(), 0);
    assert.equal(await page.getByText('private text').count(), 0);
    await go('backups', '[data-engine-screen=backup-history] dl');
    await widths('backups', '[data-engine-screen=backups]');
    await button('Восстановить копию').click();
    await widths('restore', '[data-access-action=restore]');
    await modal.locator('input[name=password]').fill('fixture');
    await button('Подтвердить', modal).click();
    await page.getByText(/Копия базы.*archive_copy/).waitFor();
    await go('connections', '[data-connection-uses]');
    await widths('connection', '[data-engine-screen=connections]');
    assert.equal(await button('Удалить подключение').count(), 0);
    await button('Инспектор Remnawave').click();
    const hours = locate('[data-inspector] input[type=number]');
    const interval = page.locator('[data-inspector] input[type=number]').nth(1);
    const partialUsers = page.locator('[data-inspector] input[type=checkbox]').nth(1);
    await interval.fill('0');
    await locate('[data-inspector] [role=alert]').waitFor();
    assert(await button('Сохранить расписание').isDisabled());
    await partialUsers.uncheck();
    assert.equal(await interval.count(), 0);
    assert(await button('Сохранить расписание').isEnabled());
    await partialUsers.check();
    assert.equal(await interval.inputValue(), '6');
    assert(await button('Сохранить расписание').isDisabled());
    await hours.fill('12');
    outage = true;
    await button('Обновить инспектор').click();
    await locate('[data-inspector] [role=alert]').waitFor();
    outage = false;
    await button('Инспектор Remnawave').click();
    assert.equal(await hours.inputValue(), '12');
    await locate('[data-inspector]').evaluate((el) => el.scrollIntoView());
    await widths('inspector', '[data-inspector]');
    await button('Сохранить расписание').click();
    await checkSheet(page, 'inspector-confirm');
    await button('Подтвердить', modal).click();
    await page.getByText('Операция завершена', { exact: true }).waitFor();
    await hours.fill('18');
    await button('Проверить API').click();
    await locate('[data-inspector] [role=alert]').waitFor();
    assert.equal(await hours.inputValue(), '18');
    assert(await button('Сохранить расписание').isDisabled());
    await button('Сбросить черновик').click();
    assert.equal(await hours.inputValue(), '12');
    const root = locate('[data-engine-screen=connections]');
    const refresh = button('Обновить', root);
    const sync = button('Синхронизировать', root);
    const test = button('Проверить API', root);
    await locate('[data-connection-result=test][data-outcome=connected]').waitFor();
    await test.click();
    await locate('[data-connection-result=test][data-outcome=error]')
      .getByText(/отклонил запрос/)
      .waitFor();
    const requested = page.waitForRequest((r) => new URL(r.url()).pathname.endsWith('/rw/sync'));
    await sync.click();
    await requested;
    try {
      assert((await test.isDisabled()) && (await sync.isDisabled()) && (await refresh.isDisabled()));
    } finally {
      firstSync.resolve();
    }
    const partial = locate('[data-connection-result=sync][data-outcome=partial]');
    await partial.waitFor();
    assert.deepEqual(await partial.locator('dd').allInnerTexts(), ['7', 'Недоступно', '0']);
    assert.match(await partial.innerText(), /Снимок нод не изменён/);
    assert.equal(await root.locator('[data-section-art] dd').first().innerText(), '2');
    assert.doesNotMatch(await root.innerText(), /private text|\/api\/config-profiles/);
    await widths('connection-partial', '[data-connection-result=sync]');
    await sync.click();
    await locate(
      '[data-connection-stale=true] [data-connection-result=sync][data-outcome=connected]',
    ).waitFor();
    assert.equal(await sync.count(), 0);
    connectionStatus = 200;
    await refresh.click();
    await sync.waitFor();
    assert.equal(await root.locator('[data-section-art] dd').first().innerText(), '7');
    await sync.click();
    await locate('[data-connection-stale=true] [role=alert]').waitFor();
    assert.equal(await sync.count(), 0);
    assert.equal(await root.locator('[data-connection-result]').count(), 0);
    connectionStatus = 403;
    await refresh.click();
    await root.getByText(/Доступ закрыт/).waitFor();
    assert.doesNotMatch(await root.innerText(), /Nordlink|example.invalid|private text/);
    connectionStatus = 200;
    await go('nodes/wl?tab=settings', '[data-node-settings]');
    await locate('input[name=notes],textarea[name=notes]').fill('Не потерять');
    await button('Сохранить параметры').click();
    await locate('[data-node-settings] [role=alert]').waitFor();
    assert.equal(await locate('input[name=notes],textarea[name=notes]').inputValue(), 'Не потерять');
    await widths('settings', '[data-node-settings]');
    assert(await button('Удалить ноду').first().isDisabled());
    await button('Сверить с сервером').click();
    await button('Перенести правки').click();
    assert.equal(await locate('input[name=city]').inputValue(), 'Utrecht');
    assert.equal(await locate('input[name=notes],textarea[name=notes]').inputValue(), 'Не потерять');
    page.once('dialog', (d) => d.accept());
    await button('Сбросить').click();
    await button('Удалить ноду').first().click();
    await modal.getByText('Только из AxottleV2', { exact: true }).waitFor();
    await widths('remove', '[data-node-removal]');
    await page.keyboard.press('Escape');
    await go('agent-updates', '[data-agent-id=wl] input');
    assert.equal(await page.locator('[data-agent-id=wl2]').count(), 0);
    await locate('[data-agent-id=wl] input').check();
    await button('Обновить выбранных (1)').click();
    await widths('rollout', '[data-agent-updates]');
    await go('enrollment', '[data-fleet-id=new]');
    assert.equal(await page.locator('[data-fleet-id=wl2]').count(), 0);
    await locate('[data-fleet-id=new] input').check();
    await button('Подготовить cloud-init').click();
    await widths('fleet', '[data-cloud-init]');
    await locate('[data-fleet-confirm] input[name=password]').fill('fixture');
    await button('Подтвердить', locate('[data-fleet-confirm]')).click();
    await locate('[data-fleet-files]').waitFor();
    await checkSheet(page, 'fleet-files', '[data-cloud-init]');
    await button('Скрыть файлы').click();
    await go('node-groups?show=central', '#config-central');
    const card = locate('#config-central');
    await card
      .getByText(/Без агента/)
      .first()
      .waitFor();
    assert.doesNotMatch(await card.innerText(), /Нет связи|0\s*\/\s*1/);
    await widths('pool', '[data-config-board]');
    await go('flows', '[data-flow-id=flow_1]');
    await widths('archive', '[data-flow-archive]');
    await locate('#flow-file').setInputFiles({
      name: 'South.json',
      mimeType: 'application/json',
      buffer: Buffer.from(JSON.stringify({ blocks: [], edges: [] })),
    });
    assert.equal(await locate('#flow-name').inputValue(), 'South');
    await button('Импортировать').click();
    await button('Сверить версии').waitFor();
    assert(await button('Импортировать').isDisabled());
    await button('Сверить версии').click();
    await button('Импортировать').click();
    await locate('[data-flow-id=flow_2]').waitFor();
    assert.deepEqual(writes, [
      'POST workspace/keys',
      'DELETE workspace/keys/newkey',
      'POST workspace/archives/copy/restore',
      'POST remnawave/connections/rw/inspector',
      'POST remnawave/connections/rw/test',
      'POST remnawave/connections/rw/test',
      'POST remnawave/connections/rw/sync',
      'POST remnawave/connections/rw/sync',
      'POST remnawave/connections/rw/sync',
      'PATCH nodes/wl',
      'POST workspace/fleet',
      'POST projects/p/flow-archives',
      'POST projects/p/flow-archives',
    ]);
  } finally {
    await page.unroute(matcher, route);
  }
}
module.exports = { infrastructureScenarios };
