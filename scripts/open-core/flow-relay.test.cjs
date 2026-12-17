const fs = require('fs'),
  path = require('path'),
  assert = require('node:assert/strict');
const { test } = require('node:test');
const os = require('node:os');
const { migrate } = require('./flow-relay.cjs');

const {
  blocks,
  visibleBlocks,
  addBlock,
  removePair,
} = require('../../web/admin/components/new/flow-studio/blocks.ts');
const scope = {
  pool: false,
  poolTypes: new Set(['transit_node', 'route_rule']),
  standalone: false,
  readOnly: false,
  canSelectRelay: true,
};
const make = { id: () => 'new-id', edge: (source, target) => ({ id: source + '>' + target, source, target }) };
const node = (id, blockType, payload = {}) => ({ id, position: { x: 0, y: 0 }, data: { blockType, payload } });
const sample = {
  nodes: [
    node('root', 'gateway_root'),
    node('e', 'entry_node', { assigned_node_ids: ['ru'] }),
    node('z', 'internet'),
  ],
  edges: [make.edge('root', 'e'), make.edge('e', 'z')],
};
const insert = (key, edit, options = {}, graph = sample) =>
  addBlock(graph, { ...scope, ...options }, key, { x: 300, y: 0 }, make, (k) => k, edit);
const pair = { target_id: 'ru', relay_id: 'wl', expected_id: '', backend: 'nginx' };

test('The catalog defines all Flow presets and creates fresh data and appropriate links', () => {
  const keys = visibleBlocks(scope).map((b) => b.key);
  assert.deepEqual(keys, [
    'entry_node',
    'transit_node',
    'external_ingress',
    'l4_relay',
    'tcp_relay_nginx',
    'tcp_relay_systemd',
    'external_transit_node',
    'warp',
    'external_proxy',
    'blackhole',
    'openflux',
  ]);
  const before = structuredClone(sample);
  for (const item of blocks.filter((b) => !b.poolOnly)) {
    const edit = item.backend ? { ...pair, backend: item.backend } : undefined;
    const a = insert(item.key, edit),
      b = insert(item.key, edit);
    assert.equal(a.node.data.blockType, item.type || item.key);
    assert.equal(a.graph.nodes.length, 4);
    assert.notEqual(a.node.data.payload, b.node.data.payload);
    assert.equal(a.openEditor, !!item.openEditor);
    if (item.connect === 'internet') assert.equal(a.graph.edges.at(-1).target, 'z');
    if (item.connect === 'gateway') assert.equal(a.graph.edges.at(-1).source, 'root');
  }
  assert.deepEqual(insert('l4_relay').node.data.payload, { haproxy_resource_id: '' });
  assert.deepEqual(sample, before);
});

test('Neither a click nor forged drag data can add protected blocks or bypass scope', () => {
  for (const key of [
    '__proto__',
    'internet',
    'gateway',
    'gateway_root',
    'pool_output',
    'route_rule',
    'tcp_relay',
    'tcp_relay_nginx',
  ])
    assert.equal(insert(key), null);
  for (const item of blocks) assert.equal(insert(item.key, undefined, { readOnly: true }), null);
  assert.equal(insert('entry_node', undefined, { standalone: true }), null);
  assert.equal(insert('tcp_relay_nginx', pair, { canSelectRelay: false }), null);
  assert.equal(insert('tcp_relay_nginx', pair, { readOnly: true }), null);
  assert.equal(insert('tcp_relay_nginx', pair, { pool: true, poolTypes: new Set(['tcp_relay_nginx']) }), null);
  const pool = { pool: true };
  assert.deepEqual(
    visibleBlocks({ ...scope, ...pool }).map((b) => b.key),
    ['transit_node', 'route_rule'],
  );
  const g = { nodes: [node('root', 'gateway_root'), node('out', 'pool_output')], edges: [] };
  const transit = insert('transit_node', undefined, pool, g);
  assert.deepEqual(
    transit.graph.edges.map((e) => e.id),
    ['root>new-id', 'new-id>out'],
  );
  assert.equal(insert('route_rule', undefined, pool, g).node.data.payload.priority, 100);
});

test('Replacing or removing a pair preserves unrelated links and checks the expected binding', () => {
  const first = insert('tcp_relay_nginx', pair);
  assert.equal(insert('tcp_relay_systemd', pair), null);
  assert.equal(insert('tcp_relay_nginx', pair, {}, first.graph), null);
  const edit = { ...pair, relay_id: 'second', expected_id: 'wl', backend: 'systemd' };
  const second = insert('tcp_relay_systemd', edit, {}, first.graph);
  assert.equal(second.node.id, first.node.id);
  assert.deepEqual(second.node.position, first.node.position);
  assert.equal(removePair(second.graph, { ...edit, remove: true }, make), null);
  const restored = removePair(second.graph, { ...edit, remove: true, expected_id: 'second' }, make);
  assert.deepEqual(restored.edges.map((e) => [e.source, e.target]).sort(), [
    ['e', 'z'],
    ['root', 'e'],
  ]);
  assert.equal(restored.edges.find((e) => e.source === 'root').data.locked, true);
});
const fixture = process.env.AXOTTLE_UI_185_FIXTURE;
test(
  'Native Flow palette saves real nodes and edges, including roundtrip, conflict and removal',
  { skip: !fixture || !process.env.AXOTTLE_TEST_BROWSER },
  async (t) => {
    const { chromium } = require('playwright');
    const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'relay-'));
    t.after(() => fs.rmSync(temp, { recursive: true, force: true }));
    const ui = path.join(temp, 'ui');
    migrate(fixture, ui);
    const chunks = path.join(ui, '_next/static/chunks');
    const js = fs.readFileSync(
      path.join(
        chunks,
        fs.readdirSync(chunks).find((n) => n.startsWith('8944.')),
      ),
      'utf8',
    );
    assert.doesNotMatch(js, /relayStudio\.|_0x574f92|_0x23f35f|_0x850d6c/);
    assert.match(js, /data-flow-palette/);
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
    const unit = {
      id: 'one',
      project_id: 'p',
      name: 'Маршрут',
      mode: 'standalone',
      status: 'applied',
      work_state: 'applied',
      active_version_id: 'a',
      draft_version_id: 'd',
      node_count: 1,
    };
    const graph = {
      blocks: [
        { id: 'g', type: 'gateway_root', position_x: 0, position_y: 110, data: {} },
        {
          id: 'e',
          type: 'entry_node',
          position_x: 290,
          position_y: 110,
          data: { name: 'RU-5', assigned_node_ids: ['ru'] },
        },
        { id: 'z', type: 'internet', position_x: 620, position_y: 110, data: {} },
      ],
      edges: [
        { id: 'ge', source_block_id: 'g', target_block_id: 'e', condition: {} },
        { id: 'ez', source_block_id: 'e', target_block_id: 'z', condition: {} },
      ],
      layout: {},
    };
    graph.blocks.push({
      id: 'r',
      type: 'tcp_relay',
      position_x: 145,
      position_y: -40,
      data: { relay_id: 'wl', target_id: 'ru', backend: 'nginx' },
    });
    graph.edges[0].target_block_id = 'r';
    graph.edges.push({ id: 're', source_block_id: 'r', target_block_id: 'e', condition: {} });
    const cfg = {
      flow_id: 'one',
      mode: 'inject_hosts_relays',
      tcp_relays: {},
      relay_options: [
        {
          id: 'wl',
          target_id: 'ru',
          name: 'WL-2',
          bridge: 'RU-5',
          backend: 'nginx',
          listen_ip: '192.0.2.4',
          port: 443,
          server_name: 'test.example',
        },
        {
          id: 'wl3',
          target_id: 'ru',
          name: 'WL-3',
          bridge: 'RU-5',
          backend: 'systemd',
          listen_ip: '192.0.2.8',
          port: 443,
          server_name: 'test.example',
        },
      ],
    };
    const writes = [],
      errors = [],
      otherWrites = [];
    let conflict = false;
    const browser = await chromium.launch();
    try {
      const page = await browser.newPage({ locale: 'ru-RU', viewport: { width: 1440, height: 960 } });
      page.setDefaultTimeout(4500);
      page.on('pageerror', (e) => {
        errors.push(e.message);
      });
      await page.context().addCookies([{ url: 'https://test.invalid/', name: 'axo_authed', value: '1' }]);
      await page.addInitScript(() => sessionStorage.setItem('axo.workspace', 'p'));
      await page.route('**/*', async (r) => {
        const u = new URL(r.request().url()),
          k = u.pathname;
        if (u.host !== 'test.invalid') return r.abort();
        if (k.startsWith('/api/')) {
          if (r.request().method() !== 'GET' && k.startsWith('/api/v1/connection-units/')) {
            if (!k.endsWith('/graph')) otherWrites.push(k);
            else {
              assert.equal(r.request().method(), 'PUT');
              const doc = r.request().postDataJSON();
              if (conflict) return r.fulfill({ status: 409, json: { error: 'Вход изменился' } });
              assert.equal(doc.relay_graph_version, 1);
              writes.push(doc);
              Object.assign(graph, doc);
            }
          }
          const fixtures = {
            '/api/v1/node-groups/p1': {
              id: 'p1',
              project_id: 'p',
              name: 'Pool',
              type: 'transit_pool',
              revision: 'a',
              policy: { strategy: 'leastPing' },
              members: [],
              graph: { blocks: [], edges: [], layout: {} },
              flow_usage_count: 2,
            },
            '/api/v1/node-groups/p1/graph': { blocks: [], edges: [], layout: {} },
            '/api/v1/node-groups': { groups: [] },
            '/api/v1/connection-units/one': unit,
            '/api/v1/connection-units/one/graph': graph,
            '/api/v1/connection-units/one/configurator': cfg,
            '/api/v1/connection-units': { units: [unit] },
            '/api/v1/auth/me': { ...op, user: op, admin: op, authenticated: true },
            '/api/v1/projects': { projects, items: projects, current_project_id: 'p' },
            '/api/v1/nodes': { nodes: [], items: [] },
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
          };
          return r.fulfill({ json: fixtures[k] || {} });
        }
        const f = path.join(ui, k.startsWith('/new/connection-units/') ? '/new/connection-units/_.html' : k);
        if (fs.existsSync(f) && fs.statSync(f).isFile()) return r.fulfill({ path: f });
        return r.fulfill({ status: 404, body: '' });
      });
      const url = 'https://test.invalid/new/connection-units/one?tab=canvas';
      const button = (name, root = page) => root.getByRole('button', { name, exact: true });
      const card = page.locator('[data-axo-relay=ru]');
      const canvas = page.locator('.react-flow__pane').first();
      const check = async (text) => {
        await card.filter({ hasText: text }).waitFor();
      };
      const drag = async (name) => {
        await button(name).dragTo(canvas, { targetPosition: { x: 50, y: 50 } });
        await button('Отмена').waitFor();
      };
      const cancel = async () => {
        await button('Отмена').click();
        await button('Отмена').waitFor({ state: 'hidden' });
      };
      await page.goto(url);
      await check('WL-2 → RU-5');
      assert.equal(await page.evaluate(() => window.axottleRelayPalette), true);
      assert.equal(
        await page.locator('[data-onboarding="canvas.palette.l4_relay"]+button').innerText(),
        'Nginx Stream',
      );
      assert.equal(await button('systemd').getAttribute('draggable'), 'true');
      const palette = page.locator('[data-flow-palette="axottle"]');
      assert.equal(await palette.count(), 1);
      assert.equal(await palette.locator('button[data-onboarding]').count(), 11);
      assert.equal(await palette.locator('[data-onboarding="canvas.palette.entry_node"]').isDisabled(), true);
      const verify = (backend, id) => {
        const relay = graph.blocks.find((b) => b.type === 'tcp_relay');
        assert.equal(graph.blocks.length, id ? 4 : 3);
        assert.equal(graph.edges.length, id ? 3 : 2);
        const links = graph.edges.map((e) => e.source_block_id + '>' + e.target_block_id).sort();
        if (id) {
          assert.equal(relay.data.backend, backend);
          assert.equal(relay.data.relay_id, id);
          assert.equal(relay.data.target_id, 'ru');
          assert.deepEqual(links, ['g>' + relay.id, relay.id + '>e', 'e>z'].sort());
        } else assert.deepEqual(links, ['e>z', 'g>e']);
      };
      assert.equal(await page.locator('.react-flow__node').count(), 4);
      assert.equal(await page.locator('.react-flow__edge').count(), 3);
      assert.equal(await page.locator('.react-flow__node[data-id="r"] .react-flow__handle').count(), 2);
      await drag('systemd');
      await cancel();
      assert.deepEqual(writes, []);
      await card.click();
      await button('Убрать из Flow').click();
      await button('Убрать').click();
      await card.waitFor({ state: 'detached' });
      verify(null, null);
      await drag('Nginx Stream');
      await button('Добавить').click();
      await check('WL-2 → RU-5');
      await page.reload();
      await check('WL-2 → RU-5');
      await button('systemd').click();
      await button('Заменить').click();
      await check('WL-3 → RU-5');
      assert.equal(writes.length, 3);
      verify('systemd', 'wl3');
      const saved = writes[1].blocks.find((b) => b.type === 'tcp_relay');
      assert.equal(graph.blocks.find((b) => b.type === 'tcp_relay').id, saved.id);
      assert.equal(saved.data.backend, 'nginx');
      assert.equal(await page.locator('.react-flow__edge').count(), 3);
      conflict = true;
      await button('Nginx Stream').click();
      await button('Заменить').click();
      await page.getByText(/Схема не сохранена/).waitFor();
      await cancel();
      await check('WL-3 → RU-5');
      conflict = false;
      cfg.relay_options = [];
      await page.reload();
      await page.getByText('Ретранслятор недоступен').waitFor();
      await card.click();
      await page.getByText(/Нет проверенных пар/).waitFor();
      await cancel();
      graph.blocks[1].data.assigned_node_ids = ['other'];
      await page.reload();
      await button('Без входа · wl3').click();
      await button('Убрать из Flow').click();
      await button('Убрать').click();
      await button('Без входа · wl3').waitFor({ state: 'detached' });
      assert.deepEqual(cfg.tcp_relays, {});
      assert.ok(!graph.blocks.some((n) => n.type === 'tcp_relay'));
      await page.setViewportSize({ width: 390, height: 844 });
      await page.reload();
      await button('Nginx Stream').first().click();
      await page.getByText(/Нет проверенных пар/).waitFor();
      await cancel();
      await page.setViewportSize({ width: 1440, height: 960 });
      await page.reload();
      await button('systemd').waitFor();
      const savedGraph = () =>
        page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/graph'));
      await Promise.all([
        savedGraph(),
        button('HAProxy', palette).dragTo(canvas, { targetPosition: { x: 115, y: 145 } }),
      ]);
      assert.equal(graph.blocks.filter((b) => b.type === 'l4_relay').length, 1);
      assert.equal(graph.blocks.find((b) => b.type === 'l4_relay').data.haproxy_resource_id, '');
      await Promise.all([savedGraph(), palette.locator('[data-onboarding="canvas.palette.blackhole"]').click()]);
      assert.equal(graph.blocks.find((b) => b.type === 'blackhole').data.response_type, 'none');
      assert.equal(graph.blocks.filter((b) => b.type === 'l4_relay').length, 1);
      delete cfg.tcp_relays;
      await page.reload();
      await button('HAProxy').waitFor();
      await button('Nginx Stream').waitFor({ state: 'detached' });
      await page.goto('https://test.invalid/new/connection-units/p1?kind=transit_pool');
      await page.locator('[data-onboarding^="canvas.palette."]').first().waitFor();
      assert.equal(await button('systemd').count(), 0);
      assert.deepEqual(errors, []);
      assert.deepEqual(otherWrites, []);
    } finally {
      await browser.close();
    }
  },
);
